package bff

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 本文件实现非 Tool Calling 网关降级场景下的局部补丁协议（===PATCH: path===）、
// 全文件兼容协议（===FILE: path===）、大文件防缩水护栏与防毒化回滚循环（#IL281G）。
//
// 所有新增类型与函数统一以 rework 为前缀，避免与包内其他 AI 评审/工具模块命名冲突。

const (
	reworkShrinkMinLines   = 80
	reworkShrinkMinPercent = 60
)

// reworkSearchReplace 描述 ===PATCH: path=== 中的单个精确查找替换块。
type reworkSearchReplace struct {
	Search  string
	Replace string
}

// reworkPatchSet 是单次降级响应解析出的双协议补丁集合：
// 优先应用局部补丁 Patches，同时兼容新建或小文件覆写的 Files。
type reworkPatchSet struct {
	Patches map[string][]reworkSearchReplace
	Files   map[string]string
}

// reworkFallbackResult 汇总降级 4-trial 补丁循环的执行结果。
type reworkFallbackResult struct {
	AcceptedFiles map[string]string
	ChangedPaths  []string
	PreTestOut    wf.TestOut
	LastTestErr   string
	Model         string
	Tokens        int
}

var (
	reworkPatchHeaderRe = regexp.MustCompile(`^===PATCH:\s*([^\r\n=]+?)\s*===\s*$`)
	reworkFileHeaderRe  = regexp.MustCompile(`^===FILE:\s*([^\r\n=]+?)\s*===\s*$`)
	reworkGoPkgHeaderRe = regexp.MustCompile(`^#\s+(\S+)`)
	reworkGoFailPkgRe   = regexp.MustCompile(`^FAIL\s+(\S+)`)
)

// reworkCleanPath 校验并规范化工作区相对路径，拒绝绝对路径、父目录穿越与 .git 目录写入。
func reworkCleanPath(raw string) (string, error) {
	p := strings.TrimSpace(strings.Trim(raw, "`\"' "))
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	clean := path.Clean(p)
	if clean == "" || clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") ||
		strings.Contains(clean, "/../") || clean == ".git" || strings.HasPrefix(clean, ".git/") {
		return "", fmt.Errorf("拒绝非法文件路径 %q", raw)
	}
	return clean, nil
}

// reworkProtectedFilesForStack 返回对应技术栈禁止 AI 自动覆盖的构建清单与基线文件集合。
func reworkProtectedFilesForStack(stack string) map[string]bool {
	protected := map[string]bool{}
	switch stack {
	case unitStackJavaVue:
		protected["backend/pom.xml"] = true
		protected["frontend/package.json"] = true
		protected["frontend/index.html"] = true
		protected[javaSchemaMigrationRunnerPath] = true
	case unitStackTypeScript:
		protected["package.json"] = true
		protected["tsconfig.json"] = true
	default: // unitStackGo
		protected["go.mod"] = true
	}
	return protected
}

func depManifest(stack, p string) bool {
	return stack == unitStackJavaVue && (p == "backend/pom.xml" || p == "frontend/package.json")
}

// 清单在当前副本上只允许追加，校验后仍走统一写入口，保留人工块、大小与迁移保护。
func reworkPutWithDeps(stack string, allow domain.DepAllowed, files map[string]string, p, next string) error {
	if depManifest(stack, p) {
		validate := domain.ValidatePackageJSONWhitelistDiff
		if p == "backend/pom.xml" {
			validate = domain.ValidatePomWhitelistDiff
		}
		if err := validate(files[p], next, allow); err != nil {
			return err
		}
	}
	return reworkPut(files, p, next)
}

func reworkProtectedFile(stack string, protected map[string]bool, base map[string]string, path string) bool {
	if path == migrationLock || depManifest(stack, path) {
		return true
	}
	if _, exists := base[path]; !exists {
		return false
	}
	return migrationDir.MatchString(path) || protected[path] || stack == unitStackJavaVue &&
		(strings.HasPrefix(path, "backend/src/main/resources/db/migration/") || strings.HasSuffix(path, "/SchemaMigrationRunner.java"))
}

// reworkSplitLines 将文本按 LF 拆分为行切片（末尾单独的换行符不计作额外空行）。
func reworkSplitLines(content string) []string {
	if content == "" {
		return nil
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	if strings.HasSuffix(norm, "\n") && len(lines) > 0 {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// reworkCountLines 返回文件的有效行数，供防缩水护栏与 list_files 统一口径。
func reworkCountLines(content string) int {
	return len(reworkSplitLines(content))
}

// reworkShrinkGuard 防止大文件覆写因模型截断或偷懒省略导致既有代码大幅丢失：
// 当原文件超过 80 行且新内容行数不足原文件 60%（骤降 >40%）时直接拒绝。
func reworkShrinkGuard(filePath, origContent, newContent string) error {
	if v := domain.VerifyCustomBlocksPreserved(origContent, newContent); len(v) > 0 {
		return fmt.Errorf("%s HUMAN-CUSTOM %v", filePath, v)
	}
	origLines := reworkCountLines(origContent)
	if origLines <= reworkShrinkMinLines {
		return nil
	}
	newLines := reworkCountLines(newContent)
	if newLines*100 < origLines*reworkShrinkMinPercent {
		return fmt.Errorf("防缩水护栏拦截：文件 %s 原有 %d 行，覆写后仅剩 %d 行（低于 %d%% 阈值），疑似输出截断或删减既有代码；请改用局部精准编辑（edit_file 或 ===PATCH: %s===）",
			filePath, origLines, newLines, reworkShrinkMinPercent, filePath)
	}
	return nil
}

// reworkFindMatchLines 返回 needle 在 content 中每次精确出现对应的 1-based 行号（上限 maxCount）。
func reworkFindMatchLines(content, needle string, maxCount int) []int {
	if needle == "" || maxCount <= 0 {
		return nil
	}
	var out []int
	offset := 0
	for len(out) < maxCount {
		idx := strings.Index(content[offset:], needle)
		if idx < 0 {
			break
		}
		abs := offset + idx
		lineNum := strings.Count(content[:abs], "\n") + 1
		out = append(out, lineNum)
		offset = abs + len(needle)
	}
	return out
}

// reworkFindNearbyLines 在精确匹配失败时，根据 oldString 首条非空特征行反查相近行号，引导模型先 read_file_lines 再修改。
func reworkFindNearbyLines(content, oldString string, maxCount int) []int {
	if maxCount <= 0 {
		return nil
	}
	var anchor string
	for _, ln := range reworkSplitLines(oldString) {
		t := strings.TrimSpace(ln)
		if len([]rune(t)) >= 4 {
			anchor = strings.ToLower(t)
			break
		}
	}
	if anchor == "" {
		return nil
	}
	lines := reworkSplitLines(content)
	var out []int
	for i, ln := range lines {
		if strings.Contains(strings.ToLower(ln), anchor) {
			out = append(out, i+1)
			if len(out) >= maxCount {
				break
			}
		}
	}
	return out
}

func reworkFormatLineNums(nums []int) string {
	parts := make([]string, 0, len(nums))
	for _, n := range nums {
		parts = append(parts, fmt.Sprintf("L%d", n))
	}
	return strings.Join(parts, "、")
}

// reworkParsePatchBlocks 解析 ===PATCH: path=== 区块中的 1..N 个 <<<SEARCH / ======= / >>>REPLACE 局部替换块（#IL286Z）。
// 优先按独立整行 "======="（7 个等号，永不与 JS === 冲突）切分；仅当块内不存在独立行 "=======" 时兼容独立行 "==="。
func reworkParsePatchBlocks(raw string) (map[string][]reworkSearchReplace, error) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	out := map[string][]reworkSearchReplace{}
	var (
		inPatch  bool
		curPath  string
		curHunks []reworkSearchReplace
		inHunk   bool
		hunkBuf  []string
	)
	flushPatch := func() error {
		if !inPatch {
			return nil
		}
		if inHunk {
			return fmt.Errorf("局部补丁 %s 中的 <<<SEARCH / ======= / >>>REPLACE 块未正确闭合", curPath)
		}
		if len(curHunks) == 0 {
			return fmt.Errorf("局部补丁 %s 未包含有效的 <<<SEARCH / ======= / >>>REPLACE 替换块", curPath)
		}
		out[curPath] = append(out[curPath], curHunks...)
		inPatch = false
		curPath = ""
		curHunks = nil
		return nil
	}

	splitHunk := func(buf []string) (string, string, error) {
		sepIdx := -1
		// 1) 首选严格匹配独立整行 "======="（7 个等号）。
		for i, ln := range buf {
			if strings.TrimSpace(ln) == "=======" {
				sepIdx = i
				break
			}
		}
		// 2) 仅当块内不存在独立行 "=======" 时兼容旧格式独立整行 "==="，避免误切 JS 的 items.length === 0。
		if sepIdx < 0 {
			for i, ln := range buf {
				if strings.TrimSpace(ln) == "===" {
					sepIdx = i
					break
				}
			}
		}
		if sepIdx < 0 {
			return "", "", fmt.Errorf("局部补丁 %s 中的 <<<SEARCH / ======= / >>>REPLACE 块缺少独立分隔行 =======", curPath)
		}
		searchText := strings.Join(buf[:sepIdx], "\n")
		replaceText := strings.Join(buf[sepIdx+1:], "\n")
		if strings.TrimSpace(searchText) == "" {
			return "", "", fmt.Errorf("局部补丁 %s 存在空的 <<<SEARCH 匹配段", curPath)
		}
		return searchText, replaceText, nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if m := reworkPatchHeaderRe.FindStringSubmatch(trimmed); len(m) == 2 && !inHunk {
			if err := flushPatch(); err != nil {
				return nil, err
			}
			clean, err := reworkCleanPath(m[1])
			if err != nil {
				return nil, err
			}
			inPatch = true
			curPath = clean
			curHunks = nil
			continue
		}
		if !inPatch {
			continue
		}
		if !inHunk && (trimmed == "===END_PATCH===" || reworkFileHeaderRe.MatchString(trimmed)) {
			if err := flushPatch(); err != nil {
				return nil, err
			}
			continue
		}
		if !inHunk {
			if trimmed == "<<<SEARCH" {
				inHunk = true
				hunkBuf = nil
			}
			continue
		}
		if trimmed == ">>>REPLACE" {
			searchText, replaceText, err := splitHunk(hunkBuf)
			if err != nil {
				return nil, err
			}
			curHunks = append(curHunks, reworkSearchReplace{
				Search:  searchText,
				Replace: replaceText,
			})
			inHunk = false
			hunkBuf = nil
		} else {
			hunkBuf = append(hunkBuf, line)
		}
	}
	if err := flushPatch(); err != nil {
		return nil, err
	}
	return out, nil
}

// reworkParseDualPatches 同时解析局部补丁协议（===PATCH: path===）与兼容全文件协议（===FILE: path===）。
func reworkParseDualPatches(raw string) (reworkPatchSet, error) {
	var set reworkPatchSet
	if strings.Contains(raw, "===PATCH:") {
		patches, err := reworkParsePatchBlocks(raw)
		if err != nil {
			return reworkPatchSet{}, err
		}
		set.Patches = patches
	}
	if strings.Contains(raw, "===FILE:") {
		files, err := parseAIFilePatches(raw)
		if err != nil {
			return reworkPatchSet{}, err
		}
		set.Files = files
	}
	if len(set.Patches) == 0 && len(set.Files) == 0 {
		return reworkPatchSet{}, fmt.Errorf("模型未按 ===PATCH: path===（首选局部替换）或 ===FILE: path=== 格式返回有效代码补丁")
	}
	return set, nil
}

// reworkApplyPatchBlocks 将双协议补丁安全应用到工作副本上（绝不修改传入的 baseFiles / workingFiles）：
//   - 局部补丁要求每个 <<<SEARCH 在目标文件中精确唯一命中；
//   - 全文件覆写复用受保护文件校验及大文件防缩水护栏；
//   - 仅支持在多版本迁移执行器上追加 V00N__*.sql，历史脚本和执行器保留；
//   - 任意校验失败时返回错误，调用方保持原工作副本不受污染。
func reworkApplyPatchBlocks(stack string, baseFiles, workingFiles map[string]string, patchSet reworkPatchSet, policy ...domain.DepAllowed) (candidate map[string]string, applied []string, err error) {
	protected := reworkProtectedFilesForStack(stack)
	var allow domain.DepAllowed
	if len(policy) > 0 {
		allow = policy[0]
	}

	candidate = make(map[string]string, len(workingFiles)+len(patchSet.Files))
	maps.Copy(candidate, workingFiles)
	appliedSet := map[string]bool{}

	// 1) 首选应用 ===PATCH: path=== 局部替换块。
	for _, p := range slices.Sorted(maps.Keys(patchSet.Patches)) {
		if reworkProtectedFile(stack, protected, baseFiles, p) && !(allow != nil && depManifest(stack, p)) {
			continue
		}
		if javaLegacyMigrationBlocks(stack, baseFiles, p) {
			return nil, nil, fmt.Errorf("旧迁移执行器不支持增量版本 %s，请人工确认兼容方案", p)
		}
		cur, exists := candidate[p]
		if !exists {
			return nil, nil, fmt.Errorf("局部补丁目标文件 %s 不存在，请核对路径或改用 ===FILE: %s=== 新建文件", p, p)
		}
		for idx, hunk := range patchSet.Patches[p] {
			search := hunk.Search
			replace := hunk.Replace
			cnt := strings.Count(cur, search)
			if cnt == 0 && strings.Contains(cur, "\r\n") && !strings.Contains(search, "\r\n") {
				crlfSearch := strings.ReplaceAll(search, "\n", "\r\n")
				if c := strings.Count(cur, crlfSearch); c > 0 {
					search = crlfSearch
					replace = strings.ReplaceAll(replace, "\n", "\r\n")
					cnt = c
				}
			}
			if cnt == 0 {
				hint := ""
				if nearby := reworkFindNearbyLines(cur, hunk.Search, 6); len(nearby) > 0 {
					hint = fmt.Sprintf("（相近代码位于 %s）", reworkFormatLineNums(nearby))
				}
				return nil, nil, fmt.Errorf("文件 %s 第 %d 个 <<<SEARCH 块未命中原代码%s，请严格复制现有代码行再生成补丁", p, idx+1, hint)
			}
			if cnt > 1 {
				locs := reworkFindMatchLines(cur, search, 8)
				return nil, nil, fmt.Errorf("文件 %s 第 %d 个 <<<SEARCH 块匹配到 %d 处（%s），请补充更多上下文行以唯一命中", p, idx+1, cnt, reworkFormatLineNums(locs))
			}
			cur = strings.Replace(cur, search, replace, 1)
		}
		if e := reworkPutWithDeps(stack, allow, candidate, p, cur); e != nil {
			return nil, nil, e
		}
		appliedSet[p] = true
	}

	// 2) 兼容应用 ===FILE: path=== 全文件（施加受保护文件校验与大文件防缩水护栏）。
	for _, p := range sortedPatchPaths(patchSet.Files) {
		content := patchSet.Files[p]
		if reworkProtectedFile(stack, protected, baseFiles, p) && !(allow != nil && depManifest(stack, p)) {
			continue
		}
		if javaLegacyMigrationBlocks(stack, baseFiles, p) {
			return nil, nil, fmt.Errorf("旧迁移执行器不支持增量版本 %s，请人工确认兼容方案", p)
		}
		// 对已存在大文件施加防缩水护栏（同时对照基线与当前副本的较大行数，避免逐轮渐进式缩水绕过）。
		guardRef := candidate[p]
		if baseOrig, ok := baseFiles[p]; ok && reworkCountLines(baseOrig) > reworkCountLines(guardRef) {
			guardRef = baseOrig
		}
		if guardRef != "" {
			if guardErr := reworkShrinkGuard(p, guardRef, content); guardErr != nil {
				return nil, nil, guardErr
			}
		}
		if e := reworkPutWithDeps(stack, allow, candidate, p, content); e != nil {
			return nil, nil, e
		}
		appliedSet[p] = true
	}

	applied = slices.Sorted(maps.Keys(appliedSet))
	if len(applied) == 0 {
		return nil, nil, fmt.Errorf("补丁仅命中受保护基线文件，未产生任何有效业务改动")
	}
	return candidate, applied, nil
}

// reworkDiffPaths 计算 candidate 相对于只读 baseFiles 的实际变更路径清单（排序输出）。
func reworkDiffPaths(baseFiles, candidate map[string]string) []string {
	changed := map[string]bool{}
	for p, content := range candidate {
		if orig, ok := baseFiles[p]; !ok || orig != content {
			changed[p] = true
		}
	}
	for p := range baseFiles {
		if _, ok := candidate[p]; !ok {
			changed[p] = true
		}
	}
	return slices.Sorted(maps.Keys(changed))
}

// reworkCountFailedPackages 统计单次编译/测试输出中的失败包数量，供防毒化回滚判断状态是否恶化。
// 编译通过仅单测断言失败时返回 0（优于任何编译失败状态）；无法识别包名时退化为诊断行计数。
func reworkCountFailedPackages(rawErr string) int {
	pkgs := map[string]bool{}
	compileErrLines := 0
	for _, ln := range reworkSplitLines(rawErr) {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if m := reworkGoPkgHeaderRe.FindStringSubmatch(t); len(m) == 2 {
			pkgs[m[1]] = true
			compileErrLines++
			continue
		}
		if m := reworkGoFailPkgRe.FindStringSubmatch(t); len(m) == 2 && strings.Contains(t, "[build failed]") {
			pkgs[m[1]] = true
			compileErrLines++
			continue
		}
		if reworkTSCompileErrRe.MatchString(t) || strings.Contains(t, "COMPILATION ERROR") || strings.Contains(t, ".java:[") {
			compileErrLines++
		}
	}
	if len(pkgs) > 0 {
		return len(pkgs)
	}
	return compileErrLines
}

// reworkRunFallbackPatchLoop 执行非 Tool 网关的降级 4-trial 自愈补丁循环（#IL281G）：
//   - 维护只读 baseFiles 与编译失败包数最少的 lastBestFiles，失败或恶化时自动回滚，绝不毒化原始代码；
//   - 捕获 agentexec.ErrOutputTruncated 后自动收窄范围为第 1 个未解决 blocker 的 1~2 个文件并强制使用 ===PATCH===；
//   - 若 Tool Loop 已在无工具降级下拿回一版文本（initialRawText），优先复用为第 1 次尝试避免重复消耗模型调用。
func (s *Server) reworkRunFallbackPatchLoop(
	ctx context.Context,
	ledger *itemStatusLedger,
	unit store.Unit,
	it *store.Item,
	stack string,
	round int,
	baseFiles map[string]string,
	execPlan *domain.ExecutionPlan,
	userInstructions string,
	initialRawText string,
	initialModel string,
	initialTokens int,
	initialErr string,
) reworkFallbackResult {
	rt, err := s.ResolveWorkerRuntime(ctx, "x-fe")
	if err != nil {
		rt = WorkerRuntime{Model: s.WorkerModel, Enabled: true}
	}
	return s.reworkRunFallbackPatchLoopWithRuntime(
		ctx, ledger, unit, it, stack, round, s.resolveWorkerMaxReworkRounds(ctx),
		baseFiles, execPlan, userInstructions,
		initialRawText, initialModel, initialTokens, initialErr, rt,
	)
}

// reworkRunFallbackPatchLoopWithRuntime 复用外层已申请的 x-fe WorkerRuntime 执行降级补丁循环，
// 生效 x-fe 的覆盖模型、补充提示词与动态修复轮次上限，不嵌套二次申请 x-fe 槽位（#IL2BZ4）。
func (s *Server) reworkRunFallbackPatchLoopWithRuntime(
	ctx context.Context,
	ledger *itemStatusLedger,
	unit store.Unit,
	it *store.Item,
	stack string,
	round, maxRounds int,
	baseFiles map[string]string,
	execPlan *domain.ExecutionPlan,
	userInstructions string,
	initialRawText string,
	initialModel string,
	initialTokens int,
	initialErr string,
	feRT WorkerRuntime,
) reworkFallbackResult {
	if maxRounds <= 0 {
		maxRounds = maxAutoReworkRounds
	}
	callModel := feRT.Model
	if callModel == nil {
		callModel = s.WorkerModel
	}
	sysPrompt := appendWorkerPromptExtra(aiReworkCodingInstructionFor(stack), feRT.SystemPromptExtra)

	var res reworkFallbackResult
	res.Model = initialModel
	res.Tokens = initialTokens
	res.LastTestErr = strings.TrimSpace(initialErr)

	// 严格保护 baseFiles 只读，lastBestFiles 始终是独立副本。
	lastBestFiles := make(map[string]string, len(baseFiles))
	maps.Copy(lastBestFiles, baseFiles)
	lastBestFailPkgs := math.MaxInt
	narrowScope := false

	for trial := 1; trial <= maxCodeSelfHealTrials; trial++ {
		if ctx.Err() != nil {
			res.LastTestErr = fmt.Sprintf("自动整改已取消或超时：%v", ctx.Err())
			return res
		}
		if trial > 1 {
			s.setReworkStage(unit.ID, it.ID, fmt.Sprintf("第 %d/%d 轮：AI 正在根据真实编译/测试报错自动修复（降级补丁第 %d/%d 次）…", round, maxRounds, trial, maxCodeSelfHealTrials))
		}

		var rawReply string
		if trial == 1 && strings.TrimSpace(initialRawText) != "" {
			rawReply = initialRawText
		} else {
			prompt := s.buildAIReworkCodingPromptWithOptions(ledger, it, lastBestFiles, userInstructions, res.LastTestErr, narrowScope)
			comp, err := callModel.CompleteWithMaxTokens(ctx, sysPrompt, prompt, 12288)
			if err != nil {
				if errors.Is(err, agentexec.ErrOutputTruncated) {
					narrowScope = true
					res.LastTestErr = fmt.Sprintf("上一轮输出触及 max_tokens 被截断（%v）。下一轮请严格缩小范围：仅修复第 1 个未解决阻塞项涉及的 1~2 个文件，并且必须使用 ===PATCH: path=== 局部替换协议，严禁整文件重写！", err)
				} else {
					res.LastTestErr = fmt.Sprintf("调用模型生成整改代码失败：%v", err)
				}
				continue
			}
			res.Model = comp.Model
			res.Tokens += comp.Tokens
			rawReply = comp.Text
		}

		patchSet, err := reworkParseDualPatches(rawReply)
		if err != nil {
			res.LastTestErr = fmt.Sprintf("模型输出格式解析失败（已保持上一次最佳代码副本未受污染）：%v", err)
			continue
		}

		candidate, _, err := reworkApplyPatchBlocks(stack, baseFiles, lastBestFiles, patchSet, s.depAllowed(ctx, stack))
		if err != nil {
			res.LastTestErr = fmt.Sprintf("应用代码补丁被拦截（已保持上一次最佳代码副本未受污染）：%v", err)
			continue
		}

		changedPaths := reworkDiffPaths(baseFiles, candidate)
		if len(changedPaths) == 0 {
			res.LastTestErr = "本轮补丁未对任何代码文件产生实质改动，请针对阻塞项提交有效修改。"
			continue
		}

		if reworkHasPipeTest(s) {
			s.setReworkStage(unit.ID, it.ID, fmt.Sprintf("第 %d/%d 轮：AI 已改 %d 个文件，正在沙箱真跑编译与单测…", round, maxRounds, len(changedPaths)))
			testOut, testErr := reworkRunPipeTest(ctx, s, unit.ID, fmt.Sprintf("ai-rework-r%d-t%d", round, trial), domain.ParseKind(unit.Kind), candidate, execPlan)
			if testErr != nil {
				rawErr := testOut.Output
				if strings.TrimSpace(rawErr) == "" {
					rawErr = testErr.Error()
				}
				extracted := extractBuildErrorLines(rawErr)
				if len(testOut.Failures) > 0 {
					extracted += "\n失败用例：" + strings.Join(testOut.Failures, "；")
				}
				failPkgs := reworkCountFailedPackages(rawErr)
				if failPkgs <= lastBestFailPkgs {
					// 仅当编译失败包数未恶化时才推进最佳快照（编译通过仅单测失败 failPkgs==0 视为最优中间态）。
					lastBestFiles = candidate
					lastBestFailPkgs = failPkgs
					res.LastTestErr = extracted
				} else {
					// 编译错误包数恶化：自动回滚至 lastBestFiles，不让破损代码毒化后续尝试。
					res.LastTestErr = fmt.Sprintf("本轮尝试导致编译失败包数恶化（%d > %d），已自动回滚至上一次最佳代码状态，请重新精准修复：\n%s",
						failPkgs, lastBestFailPkgs, extracted)
				}
				_ = s.appendItemNote(ctx, unit.ID, "system", store.ItemNote{
					ID: it.ID, Kind: "system", Action: "ai_rework_progress", Stage: "implement",
					Text: fmt.Sprintf("第 %d 轮降级补丁自测尝试 %d/%d 未通过（改动 %d 个文件），核心报错：%s",
						round, trial, maxCodeSelfHealTrials, len(changedPaths), truncateRunes(res.LastTestErr, 420)),
					By: "system",
				})
				continue
			}
			res.PreTestOut = testOut
		}

		res.AcceptedFiles = candidate
		res.ChangedPaths = changedPaths
		return res
	}
	return res
}
