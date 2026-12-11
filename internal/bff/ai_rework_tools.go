package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 本文件实现 AI 研发自动整改的 Tool Calling 局部精准编辑闭环自愈 Agent（#IL281G）：
//   - 在纯内存沙箱工作区 reworkWorkspace 内隔离原始快照与工作副本，绝不污染原提交；
//   - 注册 7 项受控工具：list_files / search_code / read_file_lines / edit_file / write_file / revert_file / run_tests；
//   - 工具循环结束后由 BFF 服务端复核真实编译/测试结果，绝不轻信模型口头声明通过。
//
// 所有新增类型、变量与函数统一以 rework 为前缀，避免与包内并行模块命名冲突。

const (
	reworkToolMaxSteps       = 14
	reworkToolMaxTokens      = 8192
	reworkMaxReadLines       = 250
	reworkMaxSearchMatches   = 40
	reworkSearchLineMaxRunes = 240
)

// reworkPipeTestHook 仅供单测替换沙箱测试执行器；生产环境恒为 nil，直接调用 s.Pipe.Test。
var reworkPipeTestHook func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error)

func reworkHasPipeTest(s *Server) bool {
	return reworkPipeTestHook != nil || (s != nil && s.Pipe != nil)
}

func reworkRunPipeTest(ctx context.Context, s *Server, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error) {
	if reworkPipeTestHook != nil {
		return reworkPipeTestHook(ctx, pbc, commit, kind, files, execPlan)
	}
	if s == nil || s.Pipe == nil {
		return wf.TestOut{}, nil
	}
	if execPlan != nil {
		return s.Pipe.Test(ctx, pbc, commit, kind, files, execPlan)
	}
	return s.Pipe.Test(ctx, pbc, commit, kind, files)
}

// reworkWorkspace 是纯内存整改沙箱工作区，持有只读原始快照、可变工作副本、受保护文件规则与执行方案。
type reworkWorkspace struct {
	srv                *Server
	pbc                string
	itemID             string
	unitKind           domain.UnitKind
	stack              string
	round              int
	execPlan           *domain.ExecutionPlan
	baseFiles          map[string]string
	workingFiles       map[string]string
	touchedFiles       map[string]bool
	protectedFiles     map[string]bool
	testRuns           int
	lastTestPassed     bool
	dirtySinceLastTest bool
	lastTestOut        wf.TestOut
	lastTestErr        string
}

func reworkNewWorkspace(s *Server, pbc, itemID string, kind domain.UnitKind, stack string, round int, baseFiles map[string]string, execPlan *domain.ExecutionPlan) *reworkWorkspace {
	baseCopy := make(map[string]string, len(baseFiles))
	maps.Copy(baseCopy, baseFiles)
	workCopy := make(map[string]string, len(baseFiles))
	maps.Copy(workCopy, baseFiles)
	return &reworkWorkspace{
		srv:            s,
		pbc:            pbc,
		itemID:         itemID,
		unitKind:       kind,
		stack:          stack,
		round:          round,
		execPlan:       execPlan,
		baseFiles:      baseCopy,
		workingFiles:   workCopy,
		touchedFiles:   map[string]bool{},
		protectedFiles: reworkProtectedFilesForStack(stack),
	}
}

func (ws *reworkWorkspace) isProtected(cleanPath string) bool {
	if !ws.protectedFiles[cleanPath] {
		return false
	}
	orig, ok := ws.baseFiles[cleanPath]
	return ok && strings.TrimSpace(orig) != ""
}

func (ws *reworkWorkspace) changedPaths() []string {
	return reworkDiffPaths(ws.baseFiles, ws.workingFiles)
}

func (ws *reworkWorkspace) snapshotWorkingFiles() map[string]string {
	snap := make(map[string]string, len(ws.workingFiles))
	maps.Copy(snap, ws.workingFiles)
	return snap
}

func reworkMarshalJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func reworkToolDefs() []agentexec.ToolDef {
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{
			"type":       "object",
			"properties": props,
		}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	strProp := func(desc string) map[string]any {
		return map[string]any{"type": "string", "description": desc}
	}
	intProp := func(desc string) map[string]any {
		return map[string]any{"type": "integer", "description": desc}
	}
	return []agentexec.ToolDef{
		{
			Name:        "list_files",
			Description: "列出当前整改工作区中的文件清单、各自总行数与修改状态，可按路径前缀过滤。",
			Parameters: obj(map[string]any{
				"prefix": strProp("可选路径前缀过滤，例如 internal/ 或 src/"),
			}),
		},
		{
			Name:        "search_code",
			Description: "在工作区代码中执行大小写不敏感全文检索，返回 file:line: content（上限 40 条）。",
			Parameters: obj(map[string]any{
				"query":       strProp("检索关键词或标识符（必填）"),
				"path_prefix": strProp("可选路径前缀过滤"),
			}, "query"),
		},
		{
			Name:        "read_file_lines",
			Description: "按行号区间读取目标文件源码（带 L0001: 行号前缀，单次上限 250 行）。修改任何文件前请先调用本工具确认真实代码行。",
			Parameters: obj(map[string]any{
				"path":       strProp("文件相对路径"),
				"start_line": intProp("起始行号（1-based，默认 1）"),
				"end_line":   intProp("结束行号（含，单次最多读取 250 行）"),
			}, "path"),
		},
		{
			Name:        "edit_file",
			Description: "对已存在文件执行精确唯一字符串局部替换（首选改码工具）。old_string 必须在目标文件中精确唯一出现 1 次；若 0 次或多次匹配将拒绝修改并提示相近行号。",
			Parameters: obj(map[string]any{
				"path":       strProp("目标文件相对路径"),
				"old_string": strProp("目标文件中原有的精确代码片段（需包含足够上下文以唯一命中）"),
				"new_string": strProp("替换后的新代码片段"),
			}, "path", "old_string", "new_string"),
		},
		{
			Name:        "write_file",
			Description: "创建新文件或覆写小文件。若覆写已存在且原行数超过 80 行的文件且新行数不足原行数 60%，将被防缩水护栏拒绝，此时必须改用 edit_file。",
			Parameters: obj(map[string]any{
				"path":    strProp("文件相对路径"),
				"content": strProp("完整文件内容"),
			}, "path", "content"),
		},
		{
			Name:        "revert_file",
			Description: "一键回滚单个文件至本轮整改前的原始快照（若是本轮新建文件则直接删除）。改坏文件时可随时安全回退。",
			Parameters: obj(map[string]any{
				"path": strProp("要回滚的文件相对路径"),
			}, "path"),
		},
		{
			Name:        "run_tests",
			Description: "在真实沙箱中编译并运行当前工作区的全部单元测试，返回结构化 JSON {ok, pass, total, failures, errorLines}（完整保留 file:line:col 编译器报错与断言失败行）。每次改完代码必须调用本工具验证直到 ok=true。",
			Parameters:  obj(map[string]any{}),
		},
	}
}

func (ws *reworkWorkspace) dispatchTool(ctx context.Context, call agentexec.ToolCall) (string, error) {
	args := strings.TrimSpace(call.Arguments)
	if args == "" {
		args = "{}"
	}
	switch call.Name {
	case "list_files":
		var in struct {
			Prefix string `json:"prefix"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 list_files 参数失败：%v", err)
		}
		return ws.toolListFiles(in.Prefix), nil

	case "search_code":
		var in struct {
			Query      string `json:"query"`
			PathPrefix string `json:"path_prefix"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 search_code 参数失败：%v", err)
		}
		return ws.toolSearchCode(in.Query, in.PathPrefix)

	case "read_file_lines":
		var in struct {
			Path      string `json:"path"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 read_file_lines 参数失败：%v", err)
		}
		return ws.toolReadFileLines(in.Path, in.StartLine, in.EndLine)

	case "edit_file":
		var in struct {
			Path      string `json:"path"`
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 edit_file 参数失败：%v", err)
		}
		return ws.toolEditFile(in.Path, in.OldString, in.NewString)

	case "write_file":
		var in struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 write_file 参数失败：%v", err)
		}
		return ws.toolWriteFile(in.Path, in.Content)

	case "revert_file":
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 revert_file 参数失败：%v", err)
		}
		return ws.toolRevertFile(in.Path)

	case "run_tests":
		return ws.toolRunTests(ctx)

	default:
		return "", fmt.Errorf("未知工具 %q", call.Name)
	}
}

func (ws *reworkWorkspace) toolListFiles(prefix string) string {
	prefix = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(prefix), "\\", "/"), "./")
	type fileEntry struct {
		Path      string `json:"path"`
		Lines     int    `json:"lines"`
		Bytes     int    `json:"bytes"`
		Modified  bool   `json:"modified,omitempty"`
		Protected bool   `json:"protected,omitempty"`
	}
	paths := slices.Sorted(maps.Keys(ws.workingFiles))
	entries := make([]fileEntry, 0, len(paths))
	for _, p := range paths {
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		content := ws.workingFiles[p]
		orig, existed := ws.baseFiles[p]
		entries = append(entries, fileEntry{
			Path:      p,
			Lines:     reworkCountLines(content),
			Bytes:     len(content),
			Modified:  !existed || orig != content,
			Protected: ws.isProtected(p),
		})
	}
	return reworkMarshalJSON(map[string]any{
		"ok":    true,
		"total": len(entries),
		"files": entries,
	})
}

func (ws *reworkWorkspace) toolSearchCode(query, pathPrefix string) (string, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return "", fmt.Errorf("search_code 的 query 不能为空")
	}
	lowerQ := strings.ToLower(q)
	prefix := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(pathPrefix), "\\", "/"), "./")

	paths := slices.Sorted(maps.Keys(ws.workingFiles))
	matches := make([]string, 0, reworkMaxSearchMatches)
	total := 0
	for _, p := range paths {
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		if isReviewNoiseFile(p) {
			continue
		}
		lines := reworkSplitLines(ws.workingFiles[p])
		for i, ln := range lines {
			if strings.Contains(strings.ToLower(ln), lowerQ) {
				total++
				if len(matches) < reworkMaxSearchMatches {
					matches = append(matches, fmt.Sprintf("%s:%d: %s", p, i+1, truncateRunes(ln, reworkSearchLineMaxRunes)))
				}
			}
		}
	}
	return reworkMarshalJSON(map[string]any{
		"ok":            true,
		"query":         q,
		"total_matches": total,
		"truncated":     total > reworkMaxSearchMatches,
		"matches":       matches,
	}), nil
}

func (ws *reworkWorkspace) toolReadFileLines(rawPath string, startLine, endLine int) (string, error) {
	clean, err := reworkCleanPath(rawPath)
	if err != nil {
		return "", err
	}
	content, ok := ws.workingFiles[clean]
	if !ok {
		return "", fmt.Errorf("文件 %s 不存在，请先调用 list_files 确认路径", clean)
	}
	lines := reworkSplitLines(content)
	total := len(lines)
	if total == 0 {
		return reworkMarshalJSON(map[string]any{
			"ok":          true,
			"path":        clean,
			"start_line":  0,
			"end_line":    0,
			"total_lines": 0,
			"content":     "",
		}), nil
	}
	if startLine <= 0 {
		startLine = 1
	}
	if startLine > total {
		return "", fmt.Errorf("文件 %s 共 %d 行，请求的 start_line=%d 超出范围", clean, total, startLine)
	}
	if endLine <= 0 || endLine < startLine {
		endLine = startLine + reworkMaxReadLines - 1
	}
	truncated := false
	if endLine-startLine+1 > reworkMaxReadLines {
		endLine = startLine + reworkMaxReadLines - 1
		truncated = true
	}
	if endLine > total {
		endLine = total
	}
	var b strings.Builder
	for i := startLine - 1; i < endLine; i++ {
		fmt.Fprintf(&b, "L%04d: %s\n", i+1, lines[i])
	}
	return reworkMarshalJSON(map[string]any{
		"ok":          true,
		"path":        clean,
		"start_line":  startLine,
		"end_line":    endLine,
		"total_lines": total,
		"truncated":   truncated,
		"content":     b.String(),
	}), nil
}

func (ws *reworkWorkspace) toolEditFile(rawPath, oldString, newString string) (string, error) {
	clean, err := reworkCleanPath(rawPath)
	if err != nil {
		return "", err
	}
	if ws.isProtected(clean) {
		return "", fmt.Errorf("受保护的构建清单/基线文件 %s 禁止修改", clean)
	}
	content, ok := ws.workingFiles[clean]
	if !ok {
		return "", fmt.Errorf("文件 %s 不存在；如需新建文件请使用 write_file，如需确认路径请调用 list_files", clean)
	}
	if oldString == "" {
		return "", fmt.Errorf("old_string 不能为空，请先调用 read_file_lines 确认原有代码片段")
	}

	targetOld := oldString
	targetNew := newString
	cnt := strings.Count(content, targetOld)
	if cnt == 0 && strings.Contains(content, "\r\n") && !strings.Contains(targetOld, "\r\n") {
		crlfOld := strings.ReplaceAll(targetOld, "\n", "\r\n")
		if c := strings.Count(content, crlfOld); c > 0 {
			targetOld = crlfOld
			targetNew = strings.ReplaceAll(targetNew, "\n", "\r\n")
			cnt = c
		}
	}
	if cnt == 0 {
		hint := ""
		if nearby := reworkFindNearbyLines(content, oldString, 8); len(nearby) > 0 {
			hint = fmt.Sprintf("（附近相似行位于 %s）", reworkFormatLineNums(nearby))
		}
		return "", fmt.Errorf("未在 %s 中找到精确匹配的 old_string（出现 0 次）%s；请先调用 read_file_lines 读取真实代码行后再精确替换", clean, hint)
	}
	if cnt > 1 {
		locs := reworkFindMatchLines(content, targetOld, 10)
		return "", fmt.Errorf("old_string 在 %s 中匹配到 %d 处（位于 %s），无法唯一替换；请先调用 read_file_lines 并补充更多前后文行以唯一命中", clean, cnt, reworkFormatLineNums(locs))
	}

	updated := strings.Replace(content, targetOld, targetNew, 1)
	if len(updated) > maxAIReworkFileBytes {
		return "", fmt.Errorf("修改后文件 %s 体积超过 256 KiB 上限", clean)
	}
	oldLines := reworkCountLines(content)
	newLines := reworkCountLines(updated)
	ws.workingFiles[clean] = updated
	ws.touchedFiles[clean] = true
	ws.dirtySinceLastTest = true
	ws.lastTestPassed = false

	return reworkMarshalJSON(map[string]any{
		"ok":         true,
		"path":       clean,
		"old_lines":  oldLines,
		"new_lines":  newLines,
		"line_delta": newLines - oldLines,
	}), nil
}

func (ws *reworkWorkspace) toolWriteFile(rawPath, content string) (string, error) {
	const v001Path = "backend/src/main/resources/db/migration/common/V001__init_schema.sql"
	clean, err := reworkCleanPath(rawPath)
	if err != nil {
		return "", err
	}
	if ws.isProtected(clean) {
		return "", fmt.Errorf("受保护的构建清单/基线文件 %s 禁止覆写", clean)
	}
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("write_file 不允许写入空文件 %s", clean)
	}
	if len(content) > maxAIReworkFileBytes {
		return "", fmt.Errorf("文件 %s 体积超过 256 KiB 上限", clean)
	}

	existed := false
	if _, ok := ws.workingFiles[clean]; ok {
		existed = true
	}
	if ws.stack == unitStackJavaVue && clean == v001Path {
		if orig, ok := ws.baseFiles[v001Path]; ok && strings.TrimSpace(orig) != "" {
			content = mergeBaselineSQL(orig, content)
		}
	} else if existed {
		guardRef := ws.workingFiles[clean]
		if baseOrig, ok := ws.baseFiles[clean]; ok && reworkCountLines(baseOrig) > reworkCountLines(guardRef) {
			guardRef = baseOrig
		}
		if err := reworkShrinkGuard(clean, guardRef, content); err != nil {
			return "", err
		}
	}

	ws.workingFiles[clean] = content
	ws.touchedFiles[clean] = true
	ws.dirtySinceLastTest = true
	ws.lastTestPassed = false

	return reworkMarshalJSON(map[string]any{
		"ok":      true,
		"path":    clean,
		"lines":   reworkCountLines(content),
		"created": !existed,
	}), nil
}

func (ws *reworkWorkspace) toolRevertFile(rawPath string) (string, error) {
	clean, err := reworkCleanPath(rawPath)
	if err != nil {
		return "", err
	}
	if orig, ok := ws.baseFiles[clean]; ok {
		ws.workingFiles[clean] = orig
		delete(ws.touchedFiles, clean)
		ws.dirtySinceLastTest = true
		ws.lastTestPassed = false
		return reworkMarshalJSON(map[string]any{
			"ok":     true,
			"path":   clean,
			"action": "reverted",
			"lines":  reworkCountLines(orig),
		}), nil
	}
	if _, ok := ws.workingFiles[clean]; ok {
		delete(ws.workingFiles, clean)
		delete(ws.touchedFiles, clean)
		ws.dirtySinceLastTest = true
		ws.lastTestPassed = false
		return reworkMarshalJSON(map[string]any{
			"ok":     true,
			"path":   clean,
			"action": "deleted",
		}), nil
	}
	return "", fmt.Errorf("文件 %s 不存在且不在原始快照中，无法回滚", clean)
}

func (ws *reworkWorkspace) toolRunTests(ctx context.Context) (string, error) {
	ws.testRuns++
	if !reworkHasPipeTest(ws.srv) {
		ws.lastTestPassed = true
		ws.dirtySinceLastTest = false
		ws.lastTestErr = ""
		return reworkMarshalJSON(map[string]any{
			"ok":         true,
			"pass":       0,
			"total":      0,
			"failures":   []string{},
			"errorLines": "",
			"skipped":    true,
		}), nil
	}
	if ws.srv != nil {
		ws.srv.setReworkStage(ws.pbc, ws.itemID, fmt.Sprintf("第 %d/%d 轮：AI 研发已修改 %d 个文件，正在沙箱真跑编译与单测（第 %d 次）…",
			ws.round, maxAutoReworkRounds, len(ws.changedPaths()), ws.testRuns))
	}
	runTag := fmt.Sprintf("ai-rework-r%d-tool%d", ws.round, ws.testRuns)
	testOut, testErr := reworkRunPipeTest(ctx, ws.srv, ws.pbc, runTag, ws.unitKind, ws.snapshotWorkingFiles(), ws.execPlan)
	ws.lastTestOut = testOut
	ws.dirtySinceLastTest = false
	if testErr == nil {
		ws.lastTestPassed = true
		ws.lastTestErr = ""
		return reworkMarshalJSON(map[string]any{
			"ok":         true,
			"pass":       testOut.Pass,
			"total":      testOut.Total,
			"failures":   []string{},
			"errorLines": "",
		}), nil
	}
	ws.lastTestPassed = false
	rawErr := testOut.Output
	if strings.TrimSpace(rawErr) == "" {
		rawErr = testErr.Error()
	}
	errLines := extractBuildErrorLines(rawErr)
	ws.lastTestErr = errLines
	failures := testOut.Failures
	if failures == nil {
		failures = []string{}
	}
	return reworkMarshalJSON(map[string]any{
		"ok":         false,
		"pass":       testOut.Pass,
		"total":      testOut.Total,
		"failures":   failures,
		"errorLines": errLines,
	}), nil
}

// reworkToolSystemInstruction 生成 Tool Calling 模式的系统提示词，强制执行「定位 → 局部精准编辑 → 沙箱真跑测试 → 绿灯收尾」闭环。
func reworkToolSystemInstruction(stack string) string {
	var stackRules string
	switch stack {
	case unitStackJavaVue:
		stackRules = `技术栈约束（Vue 3 + Java Spring Boot 3 / JDK 21）：
- 严禁修改受保护文件：backend/pom.xml、frontend/index.html、SchemaMigrationRunner.java；
- 离线 Maven 仓库 /app/toolchains/m2 仅预热常用依赖，不得引入新第三方库；
- 使用 jakarta.* 包，使用 NamedParameterJdbcTemplate + TransactionTemplate 操作真实数据库，业务异常统一抛出 ResponseStatusException；
- 新增表 DDL 须兼容 H2 Oracle 模式与 DM8，单测覆盖查询、写入、持久化重查与异常路径。`
	case unitStackTypeScript:
		stackRules = `技术栈约束（Node.js 24 + TypeScript）：
- 严禁修改受保护文件：package.json、tsconfig.json；仅使用 Node.js 24 内置模块与现有依赖；
- 遵循 src/* 分层结构及部署契约（ADDR、listen=、GET /healthz）；
- 补齐或更新 test/*.test.ts（node:test），确保 tsc 编译与 node --test 全部绿灯。`
	default:
		stackRules = `技术栈约束（Go 单模块服务）：
- 严禁修改受保护文件：go.mod；仅使用 Go 标准库与 go.mod 中已有依赖；
- 保持既有公开类型、路由、持久化接口及部署契约（ADDR、listen=、GET /healthz）向后兼容；
- 同步补充或更新 *_test.go 单元测试覆盖修复点与异常边界，确保 go test ./... 全部绿灯。`
	}

	return `你是 i3 交付工作台的 AI 研发自愈工程师（Tool Calling 局部精准编辑模式）。你拥有直接操作隔离内存工作区的受控工具，请严格按四步闭环修复 AI 代码评审指出的阻塞缺陷：

必须严格遵守以下执行纪律：
1. **① 先定位再动手**：严格依据下方评审阻塞项，先用 read_file_lines / search_code / list_files 查看目标文件与上下文真实代码行，严禁凭猜测盲改；只聚焦阻塞项，忽略非阻塞建议与无关文件。
2. **② 局部精准编辑（禁止整文件重写）**：修改已有代码文件时**必须使用 edit_file** 做最小范围的精确唯一替换；仅在新建文件或覆写极小新文件时使用 write_file（大文件覆写若行数骤降超过 40% 会被防缩水护栏拦截）。
3. **③ 真跑测试并自愈**：每次完成编辑后**必须调用 run_tests** 在真实沙箱编译并运行全部测试；若 ok=false，请严格依据 errorLines 中的精确 file:line:col 编译器报错与断言失败行立即调用 read_file_lines + edit_file 定点修复，若某文件改坏可随时调用 revert_file 安全回滚。
4. **④ 绿灯后才结束**：严禁在未调用 run_tests 或 run_tests 返回 ok=false 时口头声称「已修复/测试通过」；只有当 run_tests 返回 ok=true 后才结束工具调用，并用简洁中文总结改动的文件与验证结果。

` + stackRules
}

func (s *Server) reworkBuildToolUserPrompt(ledger *itemStatusLedger, it *store.Item, ws *reworkWorkspace, userInstructions string) string {
	var b strings.Builder
	b.WriteString(s.buildItemPromptContext(ledger, it))
	b.WriteString(reworkFormatReviewBlockers(reworkLatestAIReviewText(it), false))
	if strings.TrimSpace(userInstructions) != "" {
		b.WriteString("\n【用户/评审人额外整改要求】\n")
		b.WriteString(truncateRunes(userInstructions, 600))
		b.WriteString("\n")
	}
	paths := slices.Sorted(maps.Keys(ws.workingFiles))
	b.WriteString("\n【当前工作区文件索引】\n")
	fmt.Fprintf(&b, "识别工程技术栈：%s\n文件总数：%d\n", ws.stack, len(paths))
	for _, p := range paths {
		if isReviewNoiseFile(p) {
			continue
		}
		tag := ""
		if ws.isProtected(p) {
			tag = " [受保护只读]"
		}
		fmt.Fprintf(&b, "- %s (%d 行)%s\n", p, reworkCountLines(ws.workingFiles[p]), tag)
	}
	b.WriteString("\n请立即开始：① 用 read_file_lines / search_code 定位阻塞点 → ② 用 edit_file 局部精准修改 → ③ 调用 run_tests 直到 ok=true。\n")
	return b.String()
}

// reworkAgentRoundResult 汇总单轮 Tool Calling 整改的执行与服务端复核结果。
type reworkAgentRoundResult struct {
	AcceptedFiles  map[string]string
	ChangedPaths   []string
	PreTestOut     wf.TestOut
	LastTestErr    string
	Model          string
	Tokens         int
	Steps          int
	ToolCallsCount int
	UsedTools      bool
	RawText        string
	LoopErr        error
}

// reworkRunAgentRound 执行一轮 Tool Calling 局部精准编辑闭环，并在循环结束后由 BFF 服务端复核最终快照是否真正通过测试。
func (s *Server) reworkRunAgentRound(
	ctx context.Context,
	ledger *itemStatusLedger,
	unit store.Unit,
	it *store.Item,
	stack string,
	round int,
	baseFiles map[string]string,
	execPlan *domain.ExecutionPlan,
	userInstructions string,
) reworkAgentRoundResult {
	ws := reworkNewWorkspace(s, unit.ID, it.ID, domain.ParseKind(unit.Kind), stack, round, baseFiles, execPlan)
	sysPrompt := reworkToolSystemInstruction(stack)
	userPrompt := s.reworkBuildToolUserPrompt(ledger, it, ws, userInstructions)

	loopRes, loopErr := s.WorkerModel.RunToolLoopDetailed(ctx, agentexec.ToolLoopConfig{
		SystemPrompt: sysPrompt,
		Input:        userPrompt,
		Tools:        reworkToolDefs(),
		Handler:      ws.dispatchTool,
		MaxSteps:     reworkToolMaxSteps,
		MaxTokens:    reworkToolMaxTokens,
		OnStep: func(step int, toolNames []string) {
			s.setReworkStage(unit.ID, it.ID, fmt.Sprintf("第 %d/%d 轮：AI 研发 Agent 第 %d 步（%s）…",
				round, maxAutoReworkRounds, step, strings.Join(toolNames, ", ")))
		},
	})

	out := reworkAgentRoundResult{
		Model:          loopRes.Model,
		Tokens:         loopRes.Tokens,
		Steps:          loopRes.Steps,
		ToolCallsCount: loopRes.ToolCallsCount,
		UsedTools:      loopRes.ToolCallsCount > 0,
		RawText:        loopRes.Text,
		LoopErr:        loopErr,
		LastTestErr:    ws.lastTestErr,
	}

	if loopErr != nil {
		if out.LastTestErr == "" {
			out.LastTestErr = fmt.Sprintf("Tool Calling 整改循环中断：%v", loopErr)
		}
		return out
	}

	changed := ws.changedPaths()
	if len(changed) == 0 {
		out.LastTestErr = "AI 研发未对工作区代码作出任何修改"
		return out
	}

	// 硬性服务端复测兜底：绝不轻信模型口头声称通过！
	// 仅当最近一次 run_tests 已经针对完全相同的最终快照返回通过（dirtySinceLastTest==false）时复用该真实结果，
	// 否则由 BFF 服务端亲自再跑一次真实编译与测试。
	finalSnap := ws.snapshotWorkingFiles()
	if reworkHasPipeTest(s) {
		if ws.lastTestPassed && !ws.dirtySinceLastTest {
			out.PreTestOut = ws.lastTestOut
			out.AcceptedFiles = finalSnap
			out.ChangedPaths = changed
			return out
		}
		s.setReworkStage(unit.ID, it.ID, fmt.Sprintf("第 %d/%d 轮：BFF 服务端正在复核最终代码快照（修改 %d 个文件）…",
			round, maxAutoReworkRounds, len(changed)))
		verifyOut, verifyErr := reworkRunPipeTest(ctx, s, unit.ID, fmt.Sprintf("ai-rework-r%d-verify", round), domain.ParseKind(unit.Kind), finalSnap, execPlan)
		if verifyErr != nil {
			rawErr := verifyOut.Output
			if strings.TrimSpace(rawErr) == "" {
				rawErr = verifyErr.Error()
			}
			extracted := extractBuildErrorLines(rawErr)
			if len(verifyOut.Failures) > 0 {
				extracted += "\n失败用例：" + strings.Join(verifyOut.Failures, "；")
			}
			out.LastTestErr = extracted
			out.PreTestOut = verifyOut
			return out
		}
		out.PreTestOut = verifyOut
	}

	out.AcceptedFiles = finalSnap
	out.ChangedPaths = changed
	return out
}
