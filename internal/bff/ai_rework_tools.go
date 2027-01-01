package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 本文件实现 AI 研发自动整改的 Tool Calling 局部精准编辑闭环自愈 Agent（#IL281G）：
//   - 在纯内存沙箱工作区 reworkWorkspace 内隔离原始快照与工作副本，绝不污染原提交；
//   - 注册 8 项受控工具：list_files / search_code / read_file_lines / edit_file / write_file / revert_file / validate_migrations / run_tests；
//   - 工具循环结束后由 BFF 服务端复核真实编译/测试结果，绝不轻信模型口头声明通过。
//
// 所有新增类型、变量与函数统一以 rework 为前缀，避免与包内并行模块命名冲突。

const (
	reworkToolMaxSteps           = 32 // 旧版读写提示窗口，实际循环预算由 reworkSteps 配置
	reworkToolMaxTokens          = 8192
	reworkMaxReadLines           = 400
	reworkMaxSearchMatches       = 40
	reworkSearchLineMaxRunes     = 240
	reworkPreloadExpandLines     = 60
	reworkPreloadMaxLinesPerFile = 260
	reworkPreloadMaxRunes        = 18000
	reworkStepHintReadOnlyAt     = 6
	reworkStepHintRunTestsAt     = reworkToolMaxSteps - 8
)

var reworkBlockerLineRangeRe = regexp.MustCompile(`(?i)L?(\d+)(?:\s*[-–~]\s*L?(\d+))?`)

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
	maxRounds          int
	execPlan           *domain.ExecutionPlan
	baseFiles          map[string]string
	workingFiles       map[string]string
	touchedFiles       map[string]bool
	protectedFiles     map[string]bool
	allowed            domain.DepAllowed
	currentStep        int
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
		maxRounds:      maxAutoReworkRounds,
		execPlan:       execPlan,
		baseFiles:      baseCopy,
		workingFiles:   workCopy,
		touchedFiles:   map[string]bool{},
		protectedFiles: reworkProtectedFilesForStack(stack),
	}
}

func (ws *reworkWorkspace) isProtected(cleanPath string) bool {
	if ws.allowed != nil && depManifest(ws.stack, cleanPath) {
		return false
	}
	return reworkProtectedFile(ws.stack, ws.protectedFiles, ws.baseFiles, cleanPath)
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

func reworkSteps() int { return reworkLimit("I3_REWORK_MAX_STEPS", 48) }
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
		{Name: "validate_migrations", Description: "只读核验 Flyway 迁移与清单", Parameters: obj(map[string]any{})},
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
			Description: "按行号区间读取目标文件源码（带 L0001: 行号前缀，单次上限 400 行）。阻塞项附近代码已预加载，仅在需要补充上下文时调用本工具。",
			Parameters: obj(map[string]any{
				"path":       strProp("文件相对路径"),
				"start_line": intProp("起始行号（1-based，默认 1）"),
				"end_line":   intProp("结束行号（含，单次最多读取 400 行）"),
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

func (ws *reworkWorkspace) attachStepHint(rawJSON string) string {
	var hint string
	switch {
	case ws.currentStep >= reworkStepHintReadOnlyAt && len(ws.touchedFiles) == 0:
		hint = "你已执行多步只读操作且尚未修改任何文件，请立即调用 edit_file 修复 blocker，避免耗尽步数"
	case ws.currentStep >= reworkStepHintRunTestsAt && !ws.lastTestPassed:
		hint = "剩余步数不多，请尽快调用 run_tests 验证当前修改"
	default:
		return rawJSON
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil || payload == nil {
		return rawJSON
	}
	payload["hint"] = hint
	return reworkMarshalJSON(payload)
}

func (ws *reworkWorkspace) dispatchTool(ctx context.Context, call agentexec.ToolCall) (string, error) {
	args := strings.TrimSpace(call.Arguments)
	if args == "" {
		args = "{}"
	}
	var (
		out string
		err error
	)
	switch call.Name {
	case "list_files":
		var in struct {
			Prefix string `json:"prefix"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 list_files 参数失败：%v", err)
		}
		out = ws.toolListFiles(in.Prefix)

	case "search_code":
		var in struct {
			Query      string `json:"query"`
			PathPrefix string `json:"path_prefix"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 search_code 参数失败：%v", err)
		}
		out, err = ws.toolSearchCode(in.Query, in.PathPrefix)

	case "read_file_lines":
		var in struct {
			Path      string `json:"path"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 read_file_lines 参数失败：%v", err)
		}
		out, err = ws.toolReadFileLines(in.Path, in.StartLine, in.EndLine)

	case "edit_file":
		var in struct {
			Path      string `json:"path"`
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 edit_file 参数失败：%v", err)
		}
		out, err = ws.toolEditFile(in.Path, in.OldString, in.NewString)

	case "write_file":
		var in struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 write_file 参数失败：%v", err)
		}
		out, err = ws.toolWriteFile(in.Path, in.Content)

	case "validate_migrations":
		err = pipeline.CheckStoryMigrations(ctx, ws.workingFiles)
		out = `{"ok":true}`
	case "revert_file":
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", fmt.Errorf("解析 revert_file 参数失败：%v", err)
		}
		out, err = ws.toolRevertFile(in.Path)

	case "run_tests":
		out, err = ws.toolRunTests(ctx)

	default:
		return "", fmt.Errorf("未知工具 %q", call.Name)
	}
	if err != nil {
		return "", err
	}
	return ws.attachStepHint(out), nil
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

	oldLines := reworkCountLines(content)
	newLines := reworkCountLines(updated)
	if e := reworkPutWithDeps(ws.stack, ws.allowed, ws.workingFiles, clean, updated); e != nil {
		return "", e
	}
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

	existed := false
	if _, ok := ws.workingFiles[clean]; ok {
		existed = true
	}
	if javaLegacyMigrationBlocks(ws.stack, ws.baseFiles, clean) {
		return "", fmt.Errorf("旧迁移执行器不支持增量版本 %s，请人工确认兼容方案", clean)
	}
	if existed {
		guardRef := ws.workingFiles[clean]
		if baseOrig, ok := ws.baseFiles[clean]; ok && reworkCountLines(baseOrig) > reworkCountLines(guardRef) {
			guardRef = baseOrig
		}
		if err := reworkShrinkGuard(clean, guardRef, content); err != nil {
			return "", err
		}
	}

	if e := reworkPutWithDeps(ws.stack, ws.allowed, ws.workingFiles, clean, content); e != nil {
		return "", e
	}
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
	if migrationDir.MatchString(clean) || clean == migrationLock || len(domain.VerifyCustomBlocksPreserved(ws.workingFiles[clean], ws.baseFiles[clean])) > 0 {
		return "", fmt.Errorf("禁止回退迁移或人工块 %s", clean)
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
		maxR := ws.maxRounds
		if maxR <= 0 {
			maxR = maxAutoReworkRounds
		}
		ws.srv.setReworkStage(ws.pbc, ws.itemID, fmt.Sprintf("第 %d/%d 轮：AI 研发已修改 %d 个文件，正在沙箱真跑编译与单测（第 %d 次）…",
			ws.round, maxR, len(ws.changedPaths()), ws.testRuns))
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
- 严禁修改 frontend/index.html、SchemaMigrationRunner.java；
- backend/pom.xml 和 frontend/package.json 仅追加已审批且已同步的精确版本，禁止改父 POM、插件或存量依赖；
- 按 docs/prototype/semantic-spec.json 保留主题、路由、筛选、抽屉栈和指标，使用 theme-tokens.css、FilterBar、useDrawerStack 和 MetricValue，G-05 禁止 ?? 0 或 || 0 掩盖断链或缺失；
- V5 工程沿用 MyBatis-Plus 与 XML，通过 SecurityContextHolder.current() 取得身份。PostgreSQL 16+ 的业务表首列 tenant_id，迁移仅追加 database/migrations/{common,postgresql}/，调用 validate_migrations 检查。禁止修改或删除 HUMAN-CUSTOM-START 到 HUMAN-CUSTOM-END 的任何字节。
- 旧工程使用 jakarta.* 包，使用 NamedParameterJdbcTemplate + TransactionTemplate 操作真实数据库，业务异常统一抛出 ResponseStatusException；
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

	return `你是 i3 交付工作台的 AI 研发自愈工程师（Tool Calling 局部精准编辑模式）。你拥有直接操作隔离内存工作区的受控工具，请严格按四步闭环高效修复 AI 代码评审指出的阻塞缺陷：

必须严格遵守以下执行纪律：
1. **① 快读速改（严禁长时间只读空转）**：阻塞项涉及的目标代码行与完整工作区文件清单已预加载在下方【已预加载的阻塞项目标源码】，**最多用 2~4 步补充读文件，随后必须立即调用 edit_file 逐项修复所有 blocker**，严禁连续只读不改耗尽步数；支持单步并行发出多个 read_file_lines 或 edit_file 调用；只聚焦阻塞项，忽略非阻塞建议与无关文件。
2. **② 局部精准编辑（禁止整文件重写）**：修改已有代码文件时**必须使用 edit_file** 做最小范围的精确唯一替换；仅在新建文件或覆写极小新文件时使用 write_file（大文件覆写若行数骤降超过 40% 会被防缩水护栏拦截）。
3. **③ 改完立即真测自愈**：每次完成编辑后**必须立即调用 run_tests** 在真实沙箱编译并运行全部测试；若 ok=false，请严格依据 errorLines 中的精确 file:line:col 编译器报错与断言失败行立即调用 edit_file 定点修复，若某文件改坏可随时调用 revert_file 安全回滚。
4. **④ 绿灯后才结束**：严禁在未调用 run_tests 或 run_tests 返回 ok=false 时口头声称「已修复/测试通过」；只有当 run_tests 返回 ok=true 后才结束工具调用，并用简洁中文总结改动的文件与验证结果。

` + stackRules
}

type reworkLineSpan struct {
	start int
	end   int
}

// reworkParseBlockerLineSpans 解析评审 blocker.Lines 字段中的单行（L123 / 123）或行区间（L281-L292 / 196-226）。
func reworkParseBlockerLineSpans(raw string) []reworkLineSpan {
	matches := reworkBlockerLineRangeRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	spans := make([]reworkLineSpan, 0, len(matches))
	for _, m := range matches {
		s, err1 := strconv.Atoi(m[1])
		if err1 != nil || s <= 0 {
			continue
		}
		e := s
		if m[2] != "" {
			if parsedEnd, err2 := strconv.Atoi(m[2]); err2 == nil && parsedEnd > 0 {
				e = parsedEnd
			}
		}
		if e < s {
			s, e = e, s
		}
		spans = append(spans, reworkLineSpan{start: s, end: e})
	}
	return spans
}

// reworkBuildPreloadedBlockerCode 根据结构化评审 blockers 自动预加载目标文件行号前后各 60 行源码窗口，
// 合并重叠区间并受单文件 260 行与总计 18000 runes 预算约束，避免 Agent 浪费前期步数反复只读（#IL286Z）。
func reworkBuildPreloadedBlockerCode(reviewText string, workingFiles map[string]string) string {
	st := domain.ParseAIReviewStructured(reviewText)
	if len(st.Blockers) == 0 || len(workingFiles) == 0 {
		return ""
	}
	var fileOrder []string
	spansByFile := map[string][]reworkLineSpan{}
	for _, bk := range st.Blockers {
		clean, err := reworkCleanPath(bk.File)
		if err != nil {
			continue
		}
		content, ok := workingFiles[clean]
		if !ok || strings.TrimSpace(content) == "" {
			continue
		}
		total := reworkCountLines(content)
		if total == 0 {
			continue
		}
		rawSpans := reworkParseBlockerLineSpans(bk.Lines)
		if len(rawSpans) == 0 && strings.TrimSpace(bk.Symbol) != "" {
			// 未标行号时尝试按符号名反查首次出现行，避免预加载落空。
			if locs := reworkFindNearbyLines(content, bk.Symbol, 2); len(locs) > 0 {
				for _, ln := range locs {
					rawSpans = append(rawSpans, reworkLineSpan{start: ln, end: ln})
				}
			}
		}
		if len(rawSpans) == 0 {
			rawSpans = []reworkLineSpan{{start: 1, end: min(total, 120)}}
		}
		if _, exists := spansByFile[clean]; !exists {
			fileOrder = append(fileOrder, clean)
		}
		for _, sp := range rawSpans {
			s := max(1, sp.start-reworkPreloadExpandLines)
			e := min(total, sp.end+reworkPreloadExpandLines)
			if s <= e {
				spansByFile[clean] = append(spansByFile[clean], reworkLineSpan{start: s, end: e})
			}
		}
	}
	if len(fileOrder) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n【已预加载的阻塞项目标源码（可直接据此调用 edit_file）】\n")
	budget := reworkPreloadMaxRunes
	writtenAny := false
	for _, p := range fileOrder {
		if budget <= 200 {
			break
		}
		lines := reworkSplitLines(workingFiles[p])
		total := len(lines)
		if total == 0 {
			continue
		}
		spans := spansByFile[p]
		slices.SortFunc(spans, func(a, b reworkLineSpan) int {
			if a.start != b.start {
				return a.start - b.start
			}
			return a.end - b.end
		})
		merged := make([]reworkLineSpan, 0, len(spans))
		for _, sp := range spans {
			if len(merged) == 0 || sp.start > merged[len(merged)-1].end+1 {
				merged = append(merged, sp)
			} else if sp.end > merged[len(merged)-1].end {
				merged[len(merged)-1].end = sp.end
			}
		}

		// 单文件预加载上限 260 行。
		fileLineBudget := reworkPreloadMaxLinesPerFile
		var fileSection strings.Builder
		for _, sp := range merged {
			if fileLineBudget <= 0 || budget <= 120 {
				break
			}
			end := sp.end
			if end-sp.start+1 > fileLineBudget {
				end = sp.start + fileLineBudget - 1
			}
			header := fmt.Sprintf("--- %s（共 %d 行，预加载 L%d-L%d）---\n", p, total, sp.start, end)
			var chunk strings.Builder
			chunk.WriteString(header)
			for ln := sp.start; ln <= end; ln++ {
				fmt.Fprintf(&chunk, "L%04d: %s\n", ln, lines[ln-1])
			}
			seg := chunk.String()
			segRunes := len([]rune(seg))
			if segRunes > budget {
				seg = truncateRunes(seg, budget) + "\n"
				segRunes = budget
			}
			fileSection.WriteString(seg)
			budget -= segRunes
			fileLineBudget -= (end - sp.start + 1)
		}
		if fileSection.Len() > 0 {
			b.WriteString(fileSection.String())
			writtenAny = true
		}
	}
	if !writtenAny {
		return ""
	}
	return b.String()
}

func (s *Server) reworkBuildToolUserPrompt(ledger *itemStatusLedger, it *store.Item, ws *reworkWorkspace, userInstructions string) string {
	var b strings.Builder
	b.WriteString(s.buildItemPromptContext(ledger, it))
	reviewText := reworkLatestAIReviewText(it)
	b.WriteString(reworkFormatReviewBlockers(reviewText, false))
	if strings.TrimSpace(userInstructions) != "" {
		b.WriteString("\n【用户/评审人额外整改要求】\n")
		b.WriteString(truncateRunes(userInstructions, 600))
		b.WriteString("\n")
	}
	paths := slices.Sorted(maps.Keys(ws.workingFiles))
	b.WriteString("\n【当前工作区文件索引（完整路径与行数，无需先调 list_files）】\n")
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
	if preloaded := reworkBuildPreloadedBlockerCode(reviewText, ws.workingFiles); preloaded != "" {
		b.WriteString(preloaded)
	}
	b.WriteString("\n请立即开始：① 对照上方已预加载的目标源码（最多补充 2~4 步 read_file_lines）→ ② 立即调用 edit_file 逐项修复 blocker → ③ 调用 run_tests 直到 ok=true。\n")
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
	rt, err := s.ResolveWorkerRuntime(ctx, "x-fe")
	if err != nil {
		rt = WorkerRuntime{Model: s.WorkerModel, Enabled: true}
	}
	return s.reworkRunAgentRoundWithRuntime(ctx, ledger, unit, it, stack, round, s.resolveWorkerMaxReworkRounds(ctx), baseFiles, execPlan, userInstructions, rt)
}

// reworkRunAgentRoundWithRuntime 复用外层已申请的 x-fe WorkerRuntime 执行单轮 Tool Calling 整改，
// 严禁在内部再次申请 x-fe 槽位以避免同员工重入死锁（#IL2BZ4）。
func (s *Server) reworkRunAgentRoundWithRuntime(
	ctx context.Context,
	ledger *itemStatusLedger,
	unit store.Unit,
	it *store.Item,
	stack string,
	round, maxRounds int,
	baseFiles map[string]string,
	execPlan *domain.ExecutionPlan,
	userInstructions string,
	feRT WorkerRuntime,
) reworkAgentRoundResult {
	if maxRounds <= 0 {
		maxRounds = maxAutoReworkRounds
	}
	ws := reworkNewWorkspace(s, unit.ID, it.ID, domain.ParseKind(unit.Kind), stack, round, baseFiles, execPlan)
	ws.allowed = s.depAllowed(ctx, stack)
	ws.maxRounds = maxRounds
	sysPrompt := appendWorkerPromptExtra(reworkToolSystemInstruction(stack), feRT.SystemPromptExtra)
	userPrompt := s.reworkBuildToolUserPrompt(ledger, it, ws, userInstructions)

	callModel := feRT.Model
	if callModel == nil {
		callModel = s.WorkerModel
	}
	modelName := feRT.Config.ModelOverride
	if modelName == "" && callModel != nil {
		modelName = callModel.Name()
	}

	loopRes, loopErr := callModel.RunToolLoopDetailed(ctx, agentexec.ToolLoopConfig{
		Model:        modelName,
		SystemPrompt: sysPrompt,
		Input:        userPrompt,
		Tools:        reworkToolDefs(),
		Handler:      ws.dispatchTool,
		MaxSteps:     reworkSteps(),
		MaxTokens:    reworkToolMaxTokens,
		OnStep: func(step int, toolNames []string) {
			ws.currentStep = step
			s.setReworkStage(unit.ID, it.ID, fmt.Sprintf("第 %d/%d 轮：AI 研发 Agent 第 %d 步（%s）…",
				round, maxRounds, step, strings.Join(toolNames, ", ")))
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
			round, maxRounds, len(changed)))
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
