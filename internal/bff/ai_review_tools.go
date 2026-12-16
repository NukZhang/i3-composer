package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件实现查证式 AI 代码评审的多语言符号大纲与只读 Tool Calling 工具集（#IL281F）。
// 所有符号以 review / buildRepoSymbolOutline / runAIReviewWithTools 为前缀，避免与并行整改工具撞名。

const (
	reviewToolMaxSteps        = 6
	reviewToolMaxTokens       = 4096
	reviewSearchMaxMatches    = 40
	reviewReadMaxLines        = 220
	reviewOutlineMaxPerFile   = 18
	reviewPassedTestsMaxShown = 40
)

var (
	reviewGoPkgRe       = regexp.MustCompile(`^\s*package\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reviewGoFuncRe      = regexp.MustCompile(`^\s*func\s+(?:\([^)]+\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\([^)]*\)`)
	reviewGoTypeRe      = regexp.MustCompile(`^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s+(?:struct|interface)\b`)
	reviewGoRouteRe     = regexp.MustCompile(`(?:HandleFunc|Handle|GET|POST|PUT|DELETE|PATCH)\s*\(\s*["']([^"']+/[^"']*)["']`)
	reviewJSFuncRe      = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	reviewJSArrowRe     = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>`)
	reviewJSClassRe     = regexp.MustCompile(`^\s*(?:export\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reviewJavaAnnoRe    = regexp.MustCompile(`^\s*@((?:RestController|Controller|Service|Repository|(?:Request|Get|Post|Put|Delete|Patch)Mapping)(?:\([^)]*\))?)`)
	reviewJavaTypeRe    = regexp.MustCompile(`^\s*(?:public|protected)\s+(?:static\s+|final\s+|abstract\s+)*(?:class|interface|record|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reviewJavaMethodRe  = regexp.MustCompile(`^\s*(?:public|protected)\s+(?:static\s+|final\s+|synchronized\s+)*[A-Za-z0-9_<>\[\],?. ]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)`)
	reviewSQLCreateRe   = regexp.MustCompile(`(?i)^\s*CREATE\s+(?:TABLE|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
	reviewJavaControlKw = map[string]bool{
		"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true, "new": true,
	}
)

// reviewResolveCodeSnapshot 严格优先对齐 HEAD 提交锁定的 CODE 版本，保证评审与当前测试 commit 一致；
// 尚无提交或锁定版本缺失时兜底取最新 CODE 草稿（#IL281F）。
func reviewResolveCodeSnapshot(v *store.View) (domain.Version, string, bool) {
	if v == nil {
		return domain.Version{}, "", false
	}
	var headNo string
	if len(v.Commits) > 0 {
		headNo = v.Commits[0].No
		if codeVerNo := strings.TrimSpace(v.Commits[0].Tree[domain.Code]); codeVerNo != "" {
			if ver, ok := domain.Find(v.Versions, domain.Code, codeVerNo); ok && len(ver.Files) > 0 {
				return ver, headNo, true
			}
		}
	}
	if vs := v.Versions[domain.Code]; len(vs) > 0 {
		return vs[len(vs)-1], headNo, true
	}
	return domain.Version{}, headNo, false
}

// buildRepoSymbolOutline 零外部依赖扫描多语言源码（Go/JS/TS/Vue/Java/SQL），
// 生成带行号的紧凑符号索引，供 ai_plan / ai_review / verify_ai 在低上下文预算下掌握全仓全貌（#IL281F）。
func buildRepoSymbolOutline(files map[string]string, maxRunes int) string {
	if len(files) == 0 || maxRunes <= 0 {
		return ""
	}
	paths := slices.Sorted(maps.Keys(files))
	var b strings.Builder
	used := 0
	omitted := 0
	for _, p := range paths {
		if isReviewNoiseFile(p) || p == "frontend/index.html" {
			continue
		}
		content := files[p]
		if strings.TrimSpace(content) == "" {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
		syms := reviewExtractFileSymbols(p, lines)
		var entry string
		if len(syms) > 0 {
			entry = fmt.Sprintf("- %s (%d行): %s\n", p, len(lines), strings.Join(syms, "; "))
		} else {
			entry = fmt.Sprintf("- %s (%d行)\n", p, len(lines))
		}
		entryRunes := len([]rune(entry))
		if used+entryRunes > maxRunes {
			omitted++
			continue
		}
		b.WriteString(entry)
		used += entryRunes
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "…（其余 %d 个文件可通过 list_files / search_code 查阅）\n", omitted)
	}
	return strings.TrimSpace(b.String())
}

func reviewExtractFileSymbols(filePath string, lines []string) []string {
	ext := strings.ToLower(path.Ext(filePath))
	var out []string
	seen := map[string]bool{}
	add := func(lineNo int, label string) {
		if len(out) >= reviewOutlineMaxPerFile {
			return
		}
		label = strings.TrimSpace(label)
		if label == "" {
			return
		}
		if rs := []rune(label); len(rs) > 72 {
			label = string(rs[:72]) + "…"
		}
		key := fmt.Sprintf("%d:%s", lineNo, label)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, fmt.Sprintf("L%d %s", lineNo, label))
	}

	switch ext {
	case ".go":
		for i, ln := range lines {
			lineNo := i + 1
			switch {
			case reviewGoPkgRe.MatchString(ln):
				if m := reviewGoPkgRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "package "+m[1])
				}
			case reviewGoTypeRe.MatchString(ln):
				if m := reviewGoTypeRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "type "+m[1])
				}
			case reviewGoFuncRe.MatchString(ln):
				sig := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ln), "{"))
				add(lineNo, sig)
			}
			if m := reviewGoRouteRe.FindStringSubmatch(ln); len(m) >= 2 {
				add(lineNo, "route "+m[1])
			}
			if len(out) >= reviewOutlineMaxPerFile {
				break
			}
		}

	case ".js", ".ts", ".mjs", ".cjs", ".vue":
		for i, ln := range lines {
			lineNo := i + 1
			switch {
			case reviewJSFuncRe.MatchString(ln):
				if m := reviewJSFuncRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "function "+m[1]+"()")
				}
			case reviewJSArrowRe.MatchString(ln):
				if m := reviewJSArrowRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "const "+m[1]+" = () =>")
				}
			case reviewJSClassRe.MatchString(ln):
				if m := reviewJSClassRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "class "+m[1])
				}
			}
			if len(out) >= reviewOutlineMaxPerFile {
				break
			}
		}

	case ".java":
		for i, ln := range lines {
			lineNo := i + 1
			switch {
			case reviewJavaAnnoRe.MatchString(ln):
				if m := reviewJavaAnnoRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "@"+m[1])
				}
			case reviewJavaTypeRe.MatchString(ln):
				if m := reviewJavaTypeRe.FindStringSubmatch(ln); len(m) >= 2 {
					add(lineNo, "type "+m[1])
				}
			case reviewJavaMethodRe.MatchString(ln):
				if m := reviewJavaMethodRe.FindStringSubmatch(ln); len(m) >= 2 && !reviewJavaControlKw[m[1]] {
					add(lineNo, "method "+m[1]+"()")
				}
			}
			if len(out) >= reviewOutlineMaxPerFile {
				break
			}
		}

	case ".sql":
		for i, ln := range lines {
			if m := reviewSQLCreateRe.FindStringSubmatch(ln); len(m) >= 2 {
				add(i+1, "CREATE "+m[1])
			}
			if len(out) >= reviewOutlineMaxPerFile {
				break
			}
		}
	}
	return out
}

func reviewToolDefs() []agentexec.ToolDef {
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	integer := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	return []agentexec.ToolDef{
		{
			Name:        "list_files",
			Description: "列出当前受审代码快照中的文件路径、行数与字节数，支持可选 prefix 前缀过滤。",
			Parameters: obj(map[string]any{
				"prefix": str("可选路径前缀，例如 internal/ 或 web/"),
			}),
		},
		{
			Name:        "search_code",
			Description: "在当前受审代码快照中按关键词或子串（大小写不敏感）全文检索代码，返回命中的 file:line: content（最多 40 条）。怀疑函数、字段或空态逻辑缺失时必须先调用本工具查证。",
			Parameters: obj(map[string]any{
				"query":       str("要检索的符号名、关键词或代码片段，例如 renderEmpty 或 libraryTotal"),
				"path_prefix": str("可选路径前缀过滤，例如 web/ 或 internal/server/"),
			}, "query"),
		},
		{
			Name:        "read_file_lines",
			Description: "按行号范围读取受审代码快照中指定文件的真实源码（单次上限 220 行，带 L0001 行号前缀）。",
			Parameters: obj(map[string]any{
				"path":       str("相对文件路径，例如 web/app.js 或 internal/server/server.go"),
				"start_line": integer("起始行号（从 1 开始，默认 1）"),
				"end_line":   integer("结束行号（含，默认 start_line+219，单次最多返回 220 行）"),
			}, "path"),
		},
		{
			Name:        "get_test_evidence",
			Description: "获取当前提交的真实自动测试证据（commit、通过数/总数、沙箱、已通过单测函数清单与失败用例列表）。当前处于第 5/7 步（测试后、构建产物前），评审核心依据为真实源码与当前提交单测证据。",
			Parameters:  obj(map[string]any{}),
		},
	}
}

func reviewListFiles(files map[string]string, prefix string) (string, error) {
	prefix = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(prefix, "\\", "/")), "./")
	type fileEntry struct {
		Path  string `json:"path"`
		Lines int    `json:"lines"`
		Bytes int    `json:"bytes"`
	}
	paths := slices.Sorted(maps.Keys(files))
	var items []fileEntry
	for _, p := range paths {
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		if prefix == "" && isReviewNoiseFile(p) {
			continue
		}
		c := files[p]
		lineCount := 0
		if c != "" {
			lineCount = strings.Count(c, "\n") + 1
		}
		items = append(items, fileEntry{Path: p, Lines: lineCount, Bytes: len(c)})
	}
	b, err := json.Marshal(map[string]any{
		"ok":    true,
		"total": len(items),
		"files": items,
	})
	return string(b), err
}

func reviewSearchCode(files map[string]string, query, pathPrefix string) (string, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return "", errors.New("search_code 需要非空的 query 参数")
	}
	qLower := strings.ToLower(q)
	pathPrefix = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(pathPrefix, "\\", "/")), "./")
	paths := slices.Sorted(maps.Keys(files))

	var matches []string
	total := 0
	for _, p := range paths {
		if pathPrefix != "" && !strings.HasPrefix(p, pathPrefix) {
			continue
		}
		if pathPrefix == "" && isReviewNoiseFile(p) {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(files[p], "\r\n", "\n"), "\n")
		for idx, ln := range lines {
			if strings.Contains(strings.ToLower(ln), qLower) {
				total++
				if len(matches) < reviewSearchMaxMatches {
					trimmed := strings.TrimSpace(ln)
					if rs := []rune(trimmed); len(rs) > 180 {
						trimmed = string(rs[:180]) + "…"
					}
					matches = append(matches, fmt.Sprintf("%s:%d: %s", p, idx+1, trimmed))
				}
			}
		}
	}
	b, err := json.Marshal(map[string]any{
		"ok":           true,
		"query":        q,
		"totalMatches": total,
		"truncated":    total > len(matches),
		"matches":      matches,
	})
	return string(b), err
}

func reviewReadFileLines(files map[string]string, filePath string, startLine, endLine int) (string, error) {
	p := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(filePath, "\\", "/")), "./")
	p = path.Clean(p)
	content, ok := files[p]
	if !ok {
		return "", fmt.Errorf("受审代码快照中不存在文件 %q，请先调用 list_files 核对路径", p)
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	total := len(lines)
	if startLine <= 0 {
		startLine = 1
	}
	if startLine > total {
		startLine = total
	}
	if endLine <= 0 || endLine < startLine {
		endLine = startLine + reviewReadMaxLines - 1
	}
	if endLine-startLine+1 > reviewReadMaxLines {
		endLine = startLine + reviewReadMaxLines - 1
	}
	if endLine > total {
		endLine = total
	}
	var body strings.Builder
	for i := startLine; i <= endLine; i++ {
		fmt.Fprintf(&body, "L%04d: %s\n", i, lines[i-1])
	}
	b, err := json.Marshal(map[string]any{
		"ok":         true,
		"path":       p,
		"totalLines": total,
		"startLine":  startLine,
		"endLine":    endLine,
		"hasMore":    endLine < total,
		"content":    strings.TrimRight(body.String(), "\n"),
	})
	return string(b), err
}

func reviewGetTestEvidence(testView *store.TestResult) (string, error) {
	const stageNote = "当前处于流水线第 5/7 步（测试之后、构建产物之前），评审以真实源码与当前提交单测通过证据为准；当前提交尚未执行下一步构建产物（digest 为空）属正常流程顺序，严禁因此判需修改或判不了"
	if testView == nil {
		b, err := json.Marshal(map[string]any{
			"ok":            true,
			"hasTest":       false,
			"pipelineStage": "after_test_before_build",
			"stageNote":     stageNote,
			"note":          "账本暂无真实自动测试记录，缺少测试证据处请标「判不了」",
		})
		return string(b), err
	}
	passed := testView.Passed
	passedTruncated := false
	if len(passed) > reviewPassedTestsMaxShown {
		passed = passed[:reviewPassedTestsMaxShown]
		passedTruncated = true
	}
	b, err := json.Marshal(map[string]any{
		"ok":              true,
		"hasTest":         true,
		"pipelineStage":   "after_test_before_build",
		"stageNote":       stageNote,
		"commit":          testView.Commit,
		"pass":            testView.Pass,
		"total":           testView.Total,
		"sandbox":         testView.Sandbox,
		"scope":           testView.Scope,
		"passedTotal":     len(testView.Passed),
		"passedTruncated": passedTruncated,
		"passed":          passed,
		"failures":        testView.Failures,
	})
	return string(b), err
}

func reviewDispatchTool(files map[string]string, testView *store.TestResult, call agentexec.ToolCall) (string, error) {
	switch call.Name {
	case "list_files":
		var args struct {
			Prefix string `json:"prefix"`
		}
		if strings.TrimSpace(call.Arguments) != "" {
			_ = json.Unmarshal([]byte(call.Arguments), &args)
		}
		return reviewListFiles(files, args.Prefix)
	case "search_code":
		var args struct {
			Query      string `json:"query"`
			PathPrefix string `json:"path_prefix"`
		}
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return "", fmt.Errorf("解析 search_code 参数失败：%w", err)
		}
		return reviewSearchCode(files, args.Query, args.PathPrefix)
	case "read_file_lines":
		var args struct {
			Path      string `json:"path"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
		}
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return "", fmt.Errorf("解析 read_file_lines 参数失败：%w", err)
		}
		return reviewReadFileLines(files, args.Path, args.StartLine, args.EndLine)
	case "get_test_evidence":
		return reviewGetTestEvidence(testView)
	default:
		return "", fmt.Errorf("未知只读评审工具 %q", call.Name)
	}
}

func reviewShouldFallbackPlainCompletion(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 400") || strings.Contains(msg, "HTTP 422") || strings.Contains(msg, "HTTP 501")
}

func (s *Server) reviewStageKey(pbc, itemID string) string { return pbc + "/" + itemID }

func (s *Server) getReviewState(pbc, itemID string) (bool, string) {
	if s == nil {
		return false, ""
	}
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	stage, ok := s.aiReviewStages[s.reviewStageKey(pbc, itemID)]
	return ok, stage
}

func (s *Server) setReviewStage(pbc, itemID, stage string) {
	if s == nil {
		return
	}
	s.reviewMu.Lock()
	if s.aiReviewStages == nil {
		s.aiReviewStages = map[string]string{}
	}
	s.aiReviewStages[s.reviewStageKey(pbc, itemID)] = stage
	s.reviewMu.Unlock()
	s.NotifyChange(pbc)
}

func (s *Server) clearReviewStage(pbc, itemID string) {
	if s == nil {
		return
	}
	s.reviewMu.Lock()
	delete(s.aiReviewStages, s.reviewStageKey(pbc, itemID))
	s.reviewMu.Unlock()
	s.NotifyChange(pbc)
}

// applyLiveReviewState 在内存检测到 AI 代码评审正在运行时，将投影步骤中 k=="review" 步强制置为 doing，
// 确保工作流自动评审与页面手动「重新 AI 代码评审」期间链路卡片与状态视图实时亮起（#IL289Z）。
func (s *Server) applyLiveReviewState(pbc string, it *store.Item) *store.Item {
	if s == nil || it == nil || len(it.Steps) == 0 {
		return it
	}
	targetPBC := pbc
	if targetPBC == "" {
		targetPBC = it.PBC
	}
	targetID := it.ID
	if it.Kind != "Story" && it.Parent != "" {
		targetID = it.Parent
	}
	running, _ := s.getReviewState(targetPBC, targetID)
	if !running {
		return it
	}
	cp := *it
	cp.Steps = slices.Clone(it.Steps)
	for i := range cp.Steps {
		if cp.Steps[i].K == "review" {
			cp.Steps[i].St = "doing"
			break
		}
	}
	return &cp
}

func formatReviewStepStage(step int, toolNames []string) string {
	if len(toolNames) > 0 {
		return fmt.Sprintf("AI 代码评审第 %d 步：正在查证源码（%s）…", step, strings.Join(toolNames, " / "))
	}
	return fmt.Sprintf("AI 代码评审第 %d 步：正在整理评审结论与证据…", step)
}

// runAIReviewWithTools 执行查证式 AI 代码评审（#IL281F / #IL289Z）：
//   - 通过 RunToolLoopDetailed 赋予评审模型 4 个纯内存只读工具，按需检索并精读源码行，消除长文件截断盲区；
//   - 支持可选 onStep 回调，实时对外推送每一轮工具调用进度；
//   - 上游网关不支持 tools 时平滑回退单次 CompleteWithMaxTokens，保持 100% 兼容。
func runAIReviewWithTools(
	ctx context.Context,
	model *agentexec.ChatModel,
	stack, systemPrompt, userPrompt string,
	files map[string]string,
	testView *store.TestResult,
	onStep ...func(step int, toolNames []string),
) (agentexec.ToolLoopResult, error) {
	if model == nil {
		return agentexec.ToolLoopResult{}, errors.New("尚未配置大模型")
	}
	_ = stack
	var stepHook func(int, []string)
	if len(onStep) > 0 {
		stepHook = onStep[0]
	}
	if len(files) == 0 {
		comp, err := model.CompleteWithMaxTokens(ctx, systemPrompt, userPrompt, reviewToolMaxTokens)
		if err != nil {
			return agentexec.ToolLoopResult{}, err
		}
		return agentexec.ToolLoopResult{
			Text:      comp.Text,
			Model:     comp.Model,
			Tokens:    comp.Tokens,
			Ms:        comp.Ms,
			RequestID: comp.RequestID,
			Steps:     1,
		}, nil
	}

	limit := reviewToolMaxTokens
	if files[codegen.V4Receipt] != "" {
		// V4 同时核对跨层实现与验收证据，原 4096 上限会截断最终裁决。
		limit = 8192
		systemPrompt += "\n本次是 PBC 工程。增量变更查 docs/story-index.json 和 specs 下的 plan.json，并核对历史回归。按验收编号核对源码、权限、迁移和测试。查证时合并同类检索，保留最终输出轮次。区分真实业务证据与合成数据，未实测的外部依赖明确标注。所有必需评审章节保留，结论与依据尽量控制在 1200 字内。"
	}
	res, err := model.RunToolLoopDetailed(ctx, agentexec.ToolLoopConfig{
		Model:        model.Name(),
		SystemPrompt: systemPrompt,
		Input:        userPrompt,
		Tools:        reviewToolDefs(),
		MaxSteps:     reviewToolMaxSteps,
		MaxTokens:    limit,
		OnStep:       stepHook,
		Handler: func(_ context.Context, call agentexec.ToolCall) (string, error) {
			return reviewDispatchTool(files, testView, call)
		},
	})
	if err != nil && reviewShouldFallbackPlainCompletion(err) {
		comp, fbErr := model.CompleteWithMaxTokens(ctx, systemPrompt, userPrompt, limit)
		if fbErr == nil {
			return agentexec.ToolLoopResult{
				Text:      comp.Text,
				Model:     comp.Model,
				Tokens:    comp.Tokens,
				Ms:        comp.Ms,
				RequestID: comp.RequestID,
				Steps:     1,
			}, nil
		}
	}
	return res, err
}
