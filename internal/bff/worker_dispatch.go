package bff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// ErrWorkerDisabled 复用 wf.ErrWorkerDisabled，确保 BFF 与工作流活动间 errors.Is 跨包一致（#IL2BZ4）。
var ErrWorkerDisabled = wf.ErrWorkerDisabled

var platformWorkerNames = map[string]string{
	"x-ba":        "X-业务分析工程师",
	"x-ui":        "X-原型工程师",
	"x-architect": "X-系统架构师",
	"x-fe":        "X-全栈工程师",
	"x-reviewer":  "X-代码评审官",
	"x-qa":        "X-测试工程师",
	"x-ops":       "X-运维工程师",
}

func platformWorkerDisplayName(agentID string) string {
	id := strings.TrimSpace(agentID)
	if name, ok := platformWorkerNames[id]; ok {
		return name
	}
	return id
}

// workerDisabledError 构造受控的平台员工停用错误：同时包装 errBadRequest 与 ErrWorkerDisabled，
// 携带员工名称/ID、当前阶段与启用指引，便于 HTTP 层返回 4xx 且工作流层清晰阻断。
func workerDisabledError(agentID, stage string) error {
	id := strings.TrimSpace(agentID)
	name := platformWorkerDisplayName(id)
	stage = strings.TrimSpace(stage)
	if stage != "" {
		return fmt.Errorf("%w：%w：平台员工 %s（%s）当前已停用，无法执行「%s」，请前往 Agent 工厂启用后重试",
			errBadRequest, ErrWorkerDisabled, name, id, stage)
	}
	return fmt.Errorf("%w：%w：平台员工 %s（%s）当前已停用，请前往 Agent 工厂启用后重试",
		errBadRequest, ErrWorkerDisabled, name, id)
}

// ensureWorkerEnabled 读取平台员工最新配置并校验启用状态，不申请并发槽位也不登记活跃任务。
// 适合在启动异步协程或校验模型网关可用性前做快速前置拦截，避免未真正执行时污染统计。
func (s *Server) ensureWorkerEnabled(ctx context.Context, agentID, stage string) (WorkerRuntime, error) {
	if s == nil {
		return WorkerRuntime{}, errors.New("服务实例未初始化")
	}
	rt, err := s.ResolveWorkerRuntime(ctx, agentID)
	if err != nil {
		return WorkerRuntime{}, err
	}
	if !rt.Enabled {
		return rt, workerDisabledError(agentID, stage)
	}
	return rt, nil
}

// prepareWorkerRun 是交付流水线按平台员工归口调度的统一入口（#IL2BZ4）：
//  1. 解析目标员工最新配置与覆盖模型；
//  2. 若员工已停用，立即返回受控错误（不申请槽位、不登记活跃任务、不 panic）；
//  3. 申请该员工独立的动态并发槽位（尊重 ctx 取消）；
//  4. 登记实时活跃任务并广播 worker.activity SSE；
//  5. 返回经 sync.Once 保护的 finish(success, tokens)，确保最多且必定释放一次槽位与记账。
//
// 防死锁约定：严禁在同一调用栈内对同一个 agentID 嵌套二次调用 prepareWorkerRun；
// 不同 agentID（如 x-ops 内调 x-fe、x-fe 释放后触发 x-reviewer）各自持有独立信号量，天然无死锁。
func (s *Server) prepareWorkerRun(
	ctx context.Context,
	agentID, unit, storyID, stage, detail string,
) (WorkerRuntime, func(success bool, tokens int), error) {
	noop := func(bool, int) {}
	if s == nil {
		return WorkerRuntime{}, noop, errors.New("服务实例未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rt, err := s.ResolveWorkerRuntime(ctx, agentID)
	if err != nil {
		return WorkerRuntime{}, noop, err
	}
	if !rt.Enabled {
		return rt, noop, workerDisabledError(agentID, stage)
	}
	releaseSlot, err := s.AcquireWorkerSlot(ctx, agentID, rt.Config.MaxConcurrency)
	if err != nil {
		return rt, noop, err
	}
	endTask := s.BeginWorkerTask(agentID, unit, storyID, stage, truncateWorkerDetail(detail), rt.EffectiveModel)
	var once sync.Once
	finish := func(success bool, tokens int) {
		once.Do(func() {
			// 先收尾活跃任务与累计统计，再释放并发槽位唤醒排队任务，保证观测一致性。
			endTask(success, tokens)
			releaseSlot()
		})
	}
	return rt, finish, nil
}

// appendWorkerPromptExtra 将平台员工的补充系统指令以清晰标题追加到系统提示词末尾。
func appendWorkerPromptExtra(basePrompt, extra string) string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return basePrompt
	}
	basePrompt = strings.TrimRight(basePrompt, "\n")
	if basePrompt == "" {
		return "## 平台员工补充指令\n" + extra
	}
	return basePrompt + "\n\n## 平台员工补充指令\n" + extra
}

// reviewStrictnessDirective 按 x-reviewer 的 reviewStrictness 配置生成对应的评审严格度指令。
func reviewStrictnessDirective(strictness string) string {
	switch strings.ToLower(strings.TrimSpace(strictness)) {
	case domain.ReviewStrictnessStrict:
		return "## 评审严格度：严格模式（strict）\n" +
			"当前启用严格评审模式：请对越权鉴权、边界空值、异常处理、并发安全、跨版本数据兼容与测试覆盖率执行高标准把关；" +
			"只要存在中高风险缺陷，必须明确列为阻塞项（verdict=changes_requested）要求整改，不得放行。"
	case domain.ReviewStrictnessRelaxed:
		return "## 评审严格度：宽松模式（relaxed）\n" +
			"当前启用宽松评审模式：请聚焦阻断级功能故障、安全漏洞、数据丢失与编译测试失败；" +
			"非阻断的代码风格、命名偏好或次要优化建议请归入非阻塞建议项，不要因此打回。"
	default:
		return "## 评审严格度：标准模式（standard）\n" +
			"当前启用标准均衡评审模式：请平衡业务需求完整性、架构分层合规、持久化安全、异常处理与可维护性，" +
			"对明确功能/架构/持久化缺陷列为阻塞项，对次要优化归入建议项。"
	}
}

func buildReviewerSystemPrompt(basePrompt string, rt WorkerRuntime) string {
	sys := strings.TrimRight(basePrompt, "\n")
	if directive := reviewStrictnessDirective(rt.Config.ReviewStrictness); directive != "" {
		if sys != "" {
			sys += "\n\n" + directive
		} else {
			sys = directive
		}
	}
	return appendWorkerPromptExtra(sys, rt.SystemPromptExtra)
}

// resolveWorkerMaxReworkRounds 读取 x-fe 最新配置中的自动修复轮次上限；
// 处于合法范围 1..5 时生效，否则回落系统默认 maxAutoReworkRounds（3）。
func (s *Server) resolveWorkerMaxReworkRounds(ctx context.Context) int {
	if s == nil {
		return maxAutoReworkRounds
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rt, err := s.ResolveWorkerRuntime(ctx, "x-fe")
	if err != nil {
		return maxAutoReworkRounds
	}
	if rt.Config.MaxReworkRounds >= domain.MinWorkerMaxReworkRounds &&
		rt.Config.MaxReworkRounds <= domain.MaxWorkerMaxReworkRounds {
		return rt.Config.MaxReworkRounds
	}
	return maxAutoReworkRounds
}

// runReviewerToolLoop 是所有 AI 代码评审入口（手动触发、工作流直通、自动修复复审）的统一归口执行器：
// 归口 x-reviewer，校验启停、申请并发槽位、注入覆盖模型 + 评审严格度 + 补充提示词，并上报真实 token 消耗。
func (s *Server) runReviewerToolLoop(
	ctx context.Context,
	pbc, itemID, detail, stack, prompt string,
	files map[string]string,
	testView *store.TestResult,
	onStep func(step int, tools []string),
) (agentexec.ToolLoopResult, error) {
	if _, err := s.ensureWorkerEnabled(ctx, "x-reviewer", "AI 代码评审"); err != nil {
		return agentexec.ToolLoopResult{}, err
	}
	if s.WorkerModel == nil {
		return agentexec.ToolLoopResult{}, errSpecKitModelUnavailable
	}
	rt, finish, err := s.prepareWorkerRun(ctx, "x-reviewer", pbc, itemID, "AI 代码评审", detail)
	if err != nil {
		return agentexec.ToolLoopResult{}, err
	}
	var (
		res agentexec.ToolLoopResult
		ok  bool
	)
	defer func() {
		finish(ok, res.Tokens)
	}()

	sysPrompt := buildReviewerSystemPrompt(aiReviewInstructionFor(stack), rt)
	res, err = runAIReviewWithTools(ctx, rt.Model, stack, sysPrompt, prompt, files, testView, onStep)
	if err != nil {
		return res, err
	}
	ok = true
	return res, nil
}

const aiMergeConflictInstruction = `你是 i3 交付工作台的 X-全栈工程师，正在协助 Merge Queue 解决 Git Rebase 合并冲突。
请仔细阅读冲突文件中的 <<<<<<< / ======= / >>>>>>> 标记，在同时保留主干既有变更与当前 Story 新增能力的前提下，输出完整且无冲突标记的合并后文件内容。

输出协议（严格遵守，禁止额外解释混入代码块）：
- 仅针对提供的冲突文件路径，逐个输出完整文件内容：
===FILE: 相对文件路径===
解决冲突后的完整文件内容（严禁残留 <<<<<<<、=======、>>>>>>> 冲突标记）
===END_FILE===
- 严禁修改未列出的文件，严禁删除主干已有业务功能或测试。`

// resolveMergeConflictWithAI 是 Merge Queue 的默认 AI 冲突解决器，归口 x-fe：
// 外层 Merge Queue 持有 x-ops 槽位，本方法独立申请 x-fe 槽位，二者互不嵌套无死锁。
func (s *Server) resolveMergeConflictWithAI(ctx context.Context, req ConflictResolveRequest) error {
	if len(req.Conflicts) == 0 {
		return nil
	}
	if _, err := s.ensureWorkerEnabled(ctx, "x-fe", "AI 冲突修复"); err != nil {
		return err
	}
	if s.WorkerModel == nil {
		return errors.New("尚未配置大模型，无法自动解决 Git 冲突")
	}
	if strings.TrimSpace(req.WorktreePath) == "" {
		return errors.New("缺少 worktree 路径，无法写入冲突修复结果")
	}

	detail := fmt.Sprintf("第 %d 次解决 %s Rebase 冲突（%d 个文件）", req.Attempt, req.Branch, len(req.Conflicts))
	rt, finish, err := s.prepareWorkerRun(ctx, "x-fe", req.UnitID, req.StoryID, "AI 冲突修复", detail)
	if err != nil {
		return err
	}
	var (
		ok     bool
		tokens int
	)
	defer func() {
		finish(ok, tokens)
	}()

	allowed := make(map[string]bool, len(req.Conflicts))
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "交付单元：%s\n工作项：%s\n特性分支：%s\n基线分支：%s\n第 %d 次尝试\n\n请解决以下冲突文件：\n",
		req.UnitID, req.StoryID, req.Branch, req.BaseBranch, req.Attempt)
	for _, cf := range req.Conflicts {
		clean, cleanErr := reworkCleanPath(cf.Path)
		if cleanErr != nil {
			continue
		}
		allowed[clean] = true
		content := cf.Content
		if strings.TrimSpace(content) == "" {
			if raw, readErr := os.ReadFile(filepath.Join(req.WorktreePath, filepath.FromSlash(clean))); readErr == nil {
				content = string(raw)
			}
		}
		fmt.Fprintf(&prompt, "\n--- 冲突文件：%s ---\n%s\n", clean, content)
	}
	if len(allowed) == 0 {
		return errors.New("冲突文件列表为空或路径非法")
	}

	sysPrompt := appendWorkerPromptExtra(aiMergeConflictInstruction, rt.SystemPromptExtra)
	comp, err := rt.Model.CompleteWithMaxTokens(ctx, sysPrompt, prompt.String(), 8192)
	if err != nil {
		return fmt.Errorf("调用 x-fe 模型解决冲突失败：%w", err)
	}
	tokens = comp.Tokens

	resolved, parseErr := parseAIFilePatches(comp.Text)
	if parseErr != nil || len(resolved) == 0 {
		if parseErr != nil {
			return parseErr
		}
		return errors.New("模型未返回 ===FILE: path=== 格式的冲突解决方案")
	}
	worktreeAbs, err := filepath.Abs(req.WorktreePath)
	if err != nil {
		return err
	}
	written := 0
	for rawPath, content := range resolved {
		clean, cleanErr := reworkCleanPath(rawPath)
		if cleanErr != nil || !allowed[clean] {
			continue
		}
		if hasGitConflictMarkers(content) {
			return fmt.Errorf("冲突文件 %s 仍残留 Git 冲突标记", clean)
		}
		fullPath := filepath.Join(worktreeAbs, filepath.FromSlash(clean))
		if !strings.HasPrefix(fullPath, worktreeAbs+string(filepath.Separator)) {
			return fmt.Errorf("冲突文件路径越界：%s", clean)
		}
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			return err
		}
		written++
	}
	if written < len(allowed) {
		return fmt.Errorf("仅解决了 %d/%d 个冲突文件", written, len(allowed))
	}
	ok = true
	return nil
}

func hasGitConflictMarkers(content string) bool {
	for _, ln := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(ln, "<<<<<<<") || strings.HasPrefix(ln, "=======") || strings.HasPrefix(ln, ">>>>>>>") {
			return true
		}
	}
	return false
}
