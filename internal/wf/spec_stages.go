package wf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// SpecKitStageTimeout 约束单次轻量 Spec Kit 阶段调用外部大模型的最长等待时间，避免卡死工作流活动。
// SpecKitReviewTimeout 专用于多步查证式 AI 代码评审（Tool Calling），避免因 45s 过短被跳过（#IL281F）。
var (
	SpecKitStageTimeout  = 45 * time.Second
	SpecKitReviewTimeout = 120 * time.Second
)

// SpecKitOutput 是直通工作流中单阶段 Spec Kit（Specify / Plan / Review）的结构化产出。
// 仅在真实调用大模型成功时填写 Model / Tokens / Ms 并置 Kind="ai"；
// 未配置模型或外部模型失败时走确定性基线模板，显式置 Kind="system"、Model=""，绝不伪造模型元信息。
type SpecKitOutput struct {
	Kind      string
	Text      string
	Questions []string
	Model     string
	Tokens    int
	Ms        int64
	RequestID string
}

// ErrWorkerDisabled 表示目标平台员工已在 Agent 工厂停用，调用方应清晰阻断对应流水线阶段（#IL2BZ4）。
var ErrWorkerDisabled = errors.New("平台员工已停用")

// SpecKitRunner 为直通工作流解耦上下文装配与大模型推演，由 BFF / 主装配层实现并注入 wf.Deps（#IL2326）。
type SpecKitRunner interface {
	GenerateSpec(ctx context.Context, pbc, itemID string, v *store.View) (SpecKitOutput, error)
	GeneratePlan(ctx context.Context, pbc, itemID string, v *store.View) (SpecKitOutput, error)
	GenerateReview(ctx context.Context, pbc, itemID string, v *store.View) (SpecKitOutput, error)
}

// WorkerStageHook 是 SpecKitRunner 可选实现的阶段平台员工归口回调（#IL2BZ4）。
// 实现该接口后，工作流在澄清、生成源码、测试、构建产物与部署等阶段自动校验目标员工启用状态、
// 申请动态并发槽位并向 Agent 工厂上报实时活跃任务。
type WorkerStageHook interface {
	BeginWorkerStage(ctx context.Context, agentID, unit, storyID, stage, detail string) (finish func(success bool, tokens int), err error)
}

func (a *Activities) beginWorkerStage(ctx context.Context, agentID, unit, storyID, stage, detail string) (func(bool, int), error) {
	noop := func(bool, int) {}
	if a == nil || a.D.SpecKit == nil {
		return noop, nil
	}
	hook, ok := a.D.SpecKit.(WorkerStageHook)
	if !ok || hook == nil {
		return noop, nil
	}
	finish, err := hook.BeginWorkerStage(ctx, agentID, unit, storyID, stage, detail)
	if err != nil {
		return noop, err
	}
	if finish == nil {
		return noop, nil
	}
	return finish, nil
}

// ensureDeliveryStart 在首步 Spec 活动落盘前先完成与 GenArtifacts 一致的启动凭据认领，
// 防止 Dapr 抢先调度 SpecSpecify 写入 item.note 后破坏 RecordOrdinaryStart 的 AfterSeq 检查。
func (a *Activities) ensureDeliveryStart(ctx context.Context, log *store.Store, in Input, v *store.View, facts []store.Fact) (*store.View, []store.Fact, string, error) {
	if start := in.OrdinaryStart; start != nil {
		claimed, err := RecordOrdinaryStart(ctx, log, v, in)
		if errors.Is(err, ErrOrdinaryStartConflict) || errors.Is(err, store.ErrSnapshotChanged) {
			return nil, nil, "普通交付没有取得当前账本的启动凭据", nil
		}
		if err != nil {
			return nil, nil, "", err
		}
		if !claimed {
			return nil, nil, "普通交付没有取得当前账本的启动凭据", nil
		}
		facts, err = log.Load(ctx, in.PBC)
		if err != nil {
			return nil, nil, "", err
		}
		v, err = store.Project(in.PBC, facts)
		if err != nil {
			return nil, nil, "", err
		}
		it := v.Items[in.ItemID]
		if it == nil || it.Run != "running" || CheckOrdinarySpecRun(v, it) != nil {
			return nil, nil, "普通交付的启动凭据已失效", nil
		}
		return v, facts, "", nil
	}
	if start := in.RepairStart; start != nil && !store.HasOp(facts, start.OpID) {
		ok, err := RecordRepairStart(ctx, log, v, in)
		if err != nil {
			return nil, nil, "", err
		}
		if !ok {
			return nil, nil, "关联验收已通过或修复项已不可用", nil
		}
		facts, err = log.Load(ctx, in.PBC)
		if err != nil {
			return nil, nil, "", err
		}
		v, err = store.Project(in.PBC, facts)
		if err != nil {
			return nil, nil, "", err
		}
	}
	return v, facts, "", nil
}

// SpecSpecify 执行直通交付的 STEP 1（Specify 规格）：
// 已有开工前手动生成的 spec.md 则直接复用不覆盖；否则调用 SpecKitRunner（失败或未配置时走确定性基线模板）
// 并将真实产出以幂等 OpID 落盘为 FactItemNote（action="ai_specify", stage="specify"）。
func (a *Activities) SpecSpecify(ctx context.Context, in StepInput) (StepResult, error) {
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	v, facts, blockReason, err := a.ensureDeliveryStart(ctx, log, in.Input, v, facts)
	if err != nil {
		return StepResult{}, err
	}
	if blockReason != "" {
		return StepResult{OK: false, Step: in.Step, Detail: blockReason}, nil
	}
	if store.HasOp(facts, in.OpID) {
		return StepResult{OK: true, Step: in.Step, Detail: "spec.md 已落账（幂等跳过）"}, nil
	}
	it := v.Items[in.ItemID]
	if it == nil {
		return StepResult{OK: false, Step: in.Step, Detail: "找不到工作项 " + in.ItemID}, nil
	}
	if hasExistingSpecNote(it.Notes, "ai_specify") {
		return StepResult{OK: true, Step: in.Step, Detail: "复用已生成的 spec.md"}, nil
	}

	var (
		out      SpecKitOutput
		fallback string
	)
	if a.D.SpecKit != nil {
		sctx, cancel := context.WithTimeout(ctx, SpecKitStageTimeout)
		res, runErr := a.D.SpecKit.GenerateSpec(sctx, in.PBC, in.ItemID, v)
		cancel()
		if errors.Is(runErr, ErrWorkerDisabled) {
			return StepResult{OK: false, Step: in.Step, Detail: runErr.Error()}, nil
		}
		if runErr == nil && strings.TrimSpace(res.Text) != "" {
			out = res
		} else if runErr != nil {
			fallback = runErr.Error()
		}
	}
	if strings.TrimSpace(out.Text) == "" {
		out = SpecKitOutput{
			Kind: "system",
			Text: buildDeterministicSpecMarkdown(v, it, fallback),
		}
	}

	note := buildSpecStageNote(in.ItemID, "ai_specify", "specify", out)
	if _, err := log.AppendOp(ctx, in.PBC, in.OpID, store.FactItemNote, specStageActor(note), note); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "specify", "action": "ai_specify",
	})
	return StepResult{OK: true, Step: in.Step, Detail: "spec.md 已生成"}, nil
}

// SpecClarify 执行直通交付的 STEP 2（Clarify 澄清）：
//   - 若无待澄清问题：落 clarify_check（口径核查无阻塞，直通放行）；
//   - 若存在待澄清问题且已有用户回答：直接复用；
//   - 若存在未答复问题：fast 模式自动采纳推荐默认方案并落 clarify_auto_resolved；guided 模式暂停受阻等待人工拍板。
func (a *Activities) SpecClarify(ctx context.Context, in StepInput) (StepResult, error) {
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	if store.HasOp(facts, in.OpID) {
		return StepResult{OK: true, Step: in.Step, Detail: "澄清阶段已落账（幂等跳过）"}, nil
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	it := v.Items[in.ItemID]
	if it == nil {
		return StepResult{OK: false, Step: in.Step, Detail: "找不到工作项 " + in.ItemID}, nil
	}

	questions, answered := latestSpecClarifyState(it.Notes)
	if answered {
		return StepResult{OK: true, Step: in.Step, Detail: "复用已有澄清决策"}, nil
	}
	finishStage, stageErr := a.beginWorkerStage(ctx, "x-ba", in.PBC, in.ItemID, "Clarify 澄清核查", in.Title)
	if stageErr != nil {
		if errors.Is(stageErr, ErrWorkerDisabled) {
			return StepResult{OK: false, Step: in.Step, Detail: stageErr.Error()}, nil
		}
		return StepResult{}, stageErr
	}
	clarifyOK := false
	defer func() { finishStage(clarifyOK, 0) }()
	if len(questions) == 0 {
		note := store.ItemNote{
			ID:     in.ItemID,
			Kind:   "system",
			Action: "clarify_check",
			Stage:  "clarify",
			Text:   "直通口径核查通过：本工作项 `spec.md` 未提出阻塞性待澄清问题，已按单元 PRD / AD / AT 与工作项验收口径直接放行进入方案规划。",
			By:     "i3-pipeline",
		}
		if _, err := log.AppendOp(ctx, in.PBC, in.OpID, store.FactItemNote, "i3-pipeline", note); err != nil {
			return StepResult{}, err
		}
		a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
			"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "clarify", "action": "clarify_check",
		})
		clarifyOK = true
		return StepResult{OK: true, Step: in.Step, Detail: "口径核查无阻塞"}, nil
	}

	if strings.EqualFold(strings.TrimSpace(in.Mode), "guided") {
		return StepResult{
			OK:     false,
			Step:   in.Step,
			Detail: fmt.Sprintf("介入模式存在 %d 项待澄清问题，请先在 STEP 2 完成业务拍板后再重新发起", len(questions)),
		}, nil
	}

	note := store.ItemNote{
		ID:     in.ItemID,
		Kind:   "system",
		Action: "clarify_auto_resolved",
		Stage:  "clarify",
		Text:   buildFastClarifyAutoResolveMarkdown(questions),
		By:     "i3-pipeline",
	}
	if _, err := log.AppendOp(ctx, in.PBC, in.OpID, store.FactItemNote, "i3-pipeline", note); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "clarify", "action": "clarify_auto_resolved",
	})
	clarifyOK = true
	return StepResult{OK: true, Step: in.Step, Detail: fmt.Sprintf("直通自动采纳 %d 项推荐方案", len(questions))}, nil
}

// SpecPlan 执行直通交付的 STEP 3（Plan & Tasks 方案与任务）：
// 已有最新有效 plan.md（晚于最新 spec.md 与澄清决议）则直接复用；否则生成并落盘 FactItemNote（action="ai_plan", stage="plan"）。
func (a *Activities) SpecPlan(ctx context.Context, in StepInput) (StepResult, error) {
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	if store.HasOp(facts, in.OpID) {
		return StepResult{OK: true, Step: in.Step, Detail: "plan.md 已落账（幂等跳过）"}, nil
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	it := v.Items[in.ItemID]
	if it == nil {
		return StepResult{OK: false, Step: in.Step, Detail: "找不到工作项 " + in.ItemID}, nil
	}
	if hasValidPlanAfterLatestSpec(it.Notes) {
		return StepResult{OK: true, Step: in.Step, Detail: "复用已生成的 plan.md"}, nil
	}

	var (
		out      SpecKitOutput
		fallback string
	)
	if a.D.SpecKit != nil {
		sctx, cancel := context.WithTimeout(ctx, SpecKitStageTimeout)
		res, runErr := a.D.SpecKit.GeneratePlan(sctx, in.PBC, in.ItemID, v)
		cancel()
		if errors.Is(runErr, ErrWorkerDisabled) {
			return StepResult{OK: false, Step: in.Step, Detail: runErr.Error()}, nil
		}
		if runErr == nil && strings.TrimSpace(res.Text) != "" {
			out = res
		} else if runErr != nil {
			fallback = runErr.Error()
		}
	}
	if strings.TrimSpace(out.Text) == "" {
		out = SpecKitOutput{
			Kind: "system",
			Text: buildDeterministicPlanMarkdown(v, it, fallback),
		}
	}

	note := buildSpecStageNote(in.ItemID, "ai_plan", "plan", out)
	if _, err := log.AppendOp(ctx, in.PBC, in.OpID, store.FactItemNote, specStageActor(note), note); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "plan", "action": "ai_plan",
	})
	return StepResult{OK: true, Step: in.Step, Detail: "plan.md 已生成"}, nil
}

// SpecReview 执行测试后、构建产物前的第 5/7 步「AI 代码评审」（#IL2326 / #IL289Z / #IL28MS）：
//   - 进入本活动前，Test 的 item.step.done(step=3, k="test") 已将链路推进至第 5/7 步 review(doing)；
//   - 仅在配置了 SpecKitRunner 时执行模型查证；根据评审结论落 item.step.done(step=4, k="review", st="done"|"blocked"|"skipped")；
//   - 若结论为 changes_requested（存在确凿阻塞缺陷），将 review 步记为 blocked 并返回 OK=false，
//     由 Delivery Fail-Fast 拦截并跳过后续 Build（不浪费产物/镜像构建开销），等待整改复审；
//   - 若模型不可用、超时或结论为 pass / needs_verification，记为 skipped / done 并返回 OK=true，立即推进至第 6/7 步 Build。
func (a *Activities) SpecReview(ctx context.Context, in StepInput) (StepResult, error) {
	log := a.logOf(in.Input)
	step := in.Step
	if step <= 0 {
		step = 4
	}
	reviewBlockDetail := func(summary string) string {
		s := strings.TrimSpace(summary)
		if s == "" {
			return "AI 代码评审未通过（需修改），已拦截构建产物，待整改修复"
		}
		return "AI 代码评审未通过（需修改），已拦截构建产物：" + s
	}
	recordReviewStep := func(st string) {
		p := map[string]any{"id": in.ItemID, "step": step, "k": "review", "st": st, "at": stamp()}
		_, _ = log.AppendOp(ctx, in.PBC, in.OpID+"/done", store.FactItemStepDone, "i3-pipeline", p)
		a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
			"pbc": in.PBC, "item": in.ItemID, "kind": "step", "step": step, "k": "review", "st": st,
		})
	}
	if a.D.SpecKit == nil {
		recordReviewStep("skipped")
		return StepResult{OK: true, Step: step, Detail: "未配置 AI 评审执行器，跳过并继续构建产物"}, nil
	}
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{OK: true, Step: step, Detail: "读取账本失败，跳过可选 AI 评审"}, nil
	}
	if store.HasOp(facts, in.OpID) {
		// 幂等重放：严格按已落账的那条评审事实还原返回结论（避免 changes_requested 重放时误放行 Build）。
		for i := len(facts) - 1; i >= 0; i-- {
			if facts[i].OpID != in.OpID || facts[i].Type != store.FactItemNote {
				continue
			}
			var recorded store.ItemNote
			if json.Unmarshal(facts[i].Payload, &recorded) == nil {
				if recorded.Action == "ai_review_skipped" {
					if !store.HasOp(facts, in.OpID+"/done") {
						recordReviewStep("skipped")
					}
					return StepResult{OK: true, Step: step, Detail: "AI 评审已跳过（幂等）"}, nil
				}
				if recorded.Action == "ai_review" {
					verdict, summary := domain.ParseAIReviewVerdict(recorded.Text)
					if verdict == "changes_requested" {
						if !store.HasOp(facts, in.OpID+"/done") {
							recordReviewStep("blocked")
						}
						return StepResult{OK: false, Step: step, Detail: reviewBlockDetail(summary)}, nil
					}
				}
			}
			break
		}
		if !store.HasOp(facts, in.OpID+"/done") {
			recordReviewStep("done")
		}
		return StepResult{OK: true, Step: step, Detail: "AI 评审已落账（幂等跳过）"}, nil
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil || v.Items[in.ItemID] == nil {
		return StepResult{OK: true, Step: step, Detail: "跳过可选 AI 评审"}, nil
	}

	// 进入 AI 评审阶段立即广播变更，通知前端刷新为第 5/7 步「AI 代码评审」进行中（st: "doing"）。
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "step", "stage": "review",
		"step": step, "k": "review", "st": "doing", "action": "ai_review_started",
	})

	rctx, cancel := context.WithTimeout(ctx, SpecKitReviewTimeout)
	out, runErr := a.D.SpecKit.GenerateReview(rctx, in.PBC, in.ItemID, v)
	cancel()

	if errors.Is(runErr, ErrWorkerDisabled) {
		recordReviewStep("blocked")
		a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
			"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "review",
			"step": step, "k": "review", "st": "blocked", "action": "ai_review_disabled",
		})
		return StepResult{OK: false, Step: step, Detail: runErr.Error()}, nil
	}

	if runErr != nil || out.Kind != "ai" || strings.TrimSpace(out.Text) == "" {
		reason := "当前未配置可用大模型"
		if runErr != nil {
			reason = runErr.Error()
		}
		warnNote := store.ItemNote{
			ID:     in.ItemID,
			Kind:   "system",
			Action: "ai_review_skipped",
			Stage:  "review",
			Text:   fmt.Sprintf("直通自动 AI 代码评审未执行（%s），已按非阻断策略继续推进至构建产物与待打 tag，可在 STEP 4 手动触发 AI 代码评审。", reason),
			By:     "i3-pipeline",
		}
		_, _ = log.AppendOp(ctx, in.PBC, in.OpID, store.FactItemNote, "i3-pipeline", warnNote)
		recordReviewStep("skipped")
		return StepResult{OK: true, Step: step, Detail: "AI 评审已跳过，继续构建产物"}, nil
	}

	note := buildSpecStageNote(in.ItemID, "ai_review", "review", out)
	if _, err := log.AppendOp(ctx, in.PBC, in.OpID, store.FactItemNote, specStageActor(note), note); err != nil {
		recordReviewStep("skipped")
		return StepResult{OK: true, Step: step, Detail: "AI 评审落账异常，继续构建产物"}, nil
	}
	verdict, summary := domain.ParseAIReviewVerdict(out.Text)
	if verdict == "changes_requested" {
		recordReviewStep("blocked")
		a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
			"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "review",
			"step": step, "k": "review", "st": "blocked", "action": "ai_review", "verdict": verdict,
		})
		return StepResult{OK: false, Step: step, Detail: reviewBlockDetail(summary)}, nil
	}
	recordReviewStep("done")
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "spec", "stage": "review",
		"step": step, "k": "review", "st": "done", "action": "ai_review", "verdict": verdict,
	})
	return StepResult{OK: true, Step: step, Detail: "AI 代码评审已通过，进入构建产物"}, nil
}

func hasExistingSpecNote(notes []store.ItemNote, action string) bool {
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		if (n.Kind == "ai" || n.Kind == "system") && n.Action == action && strings.TrimSpace(n.Text) != "" {
			return true
		}
	}
	return false
}

func latestSpecClarifyState(notes []store.ItemNote) (questions []string, answered bool) {
	lastSpecIdx := -1
	for i, n := range notes {
		if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_specify" && strings.TrimSpace(n.Text) != "" {
			lastSpecIdx = i
			questions = slices.Clone(n.Questions)
		}
	}
	if lastSpecIdx < 0 {
		return nil, false
	}
	for i := lastSpecIdx + 1; i < len(notes); i++ {
		switch notes[i].Action {
		case "clarify_answer", "clarify_auto_resolved", "clarify_check":
			answered = true
		}
	}
	return questions, answered
}

func hasValidPlanAfterLatestSpec(notes []store.ItemNote) bool {
	lastCutoff := -1
	for i, n := range notes {
		if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_specify" && strings.TrimSpace(n.Text) != "" {
			lastCutoff = i
		}
		if n.Action == "clarify_answer" || n.Action == "clarify_auto_resolved" || n.Action == "clarify_check" {
			lastCutoff = i
		}
	}
	for i := lastCutoff + 1; i < len(notes); i++ {
		n := notes[i]
		if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_plan" && strings.TrimSpace(n.Text) != "" {
			return true
		}
	}
	return false
}

func buildSpecStageNote(itemID, action, stage string, out SpecKitOutput) store.ItemNote {
	kind := strings.TrimSpace(out.Kind)
	model := strings.TrimSpace(out.Model)
	if model == "" {
		// 严禁在没有真实模型时标为 ai 或写入伪造的 token/耗时。
		kind = "system"
		out.Tokens = 0
		out.Ms = 0
		out.RequestID = ""
	} else if kind == "" {
		kind = "ai"
	}
	by := model
	if by == "" {
		by = "i3-pipeline"
	}
	return store.ItemNote{
		ID:        itemID,
		Kind:      kind,
		Action:    action,
		Stage:     stage,
		Text:      strings.TrimSpace(out.Text),
		Questions: slices.Clone(out.Questions),
		Model:     model,
		Tokens:    out.Tokens,
		Ms:        out.Ms,
		RequestID: strings.TrimSpace(out.RequestID),
		By:        by,
	}
}

func specStageActor(n store.ItemNote) string {
	if n.Kind == "ai" && strings.TrimSpace(n.Model) != "" {
		return "ai:" + strings.TrimSpace(n.Model)
	}
	return "i3-pipeline"
}

func buildFastClarifyAutoResolveMarkdown(questions []string) string {
	var b strings.Builder
	b.WriteString("直通模式已自动完成口径收敛：针对 `spec.md` 提出的待澄清问题，按各条推荐默认方案放行进入 STEP 3（验收阶段可在 STEP 2 / STEP 5 复核，如需调整业务口径可新建工作项变更）。\n\n")
	for i, q := range questions {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		fmt.Fprintf(&b, "%d. **Q%d**：%s\n   - **直通自动决议**：采纳上述推荐默认方案并遵循单元 PRD / AD 约束执行。\n", i+1, i+1, q)
	}
	return strings.TrimSpace(b.String())
}

// buildDeterministicSpecMarkdown 在未配置大模型或外部模型不可用时，基于账本中真实存在的工作项输入
// 与单元文档生成结构化 spec.md（Kind="system", Model=""），绝不编造接口路径或测试通过数字。
func buildDeterministicSpecMarkdown(v *store.View, it *store.Item, fallbackReason string) string {
	var b strings.Builder
	b.WriteString("> **生成方式**：确定性基线模板（直通流水线自动落盘，未调用外部大模型")
	if strings.TrimSpace(fallbackReason) != "" {
		fmt.Fprintf(&b, "；模型回退原因：%s", strings.TrimSpace(fallbackReason))
	}
	b.WriteString("）\n\n")

	b.WriteString("## 1. 业务目标、原型入口与范围\n\n")
	fmt.Fprintf(&b, "- **工作项**：`%s` · %s（%s / %s，模式 `%s`）\n", it.ID, strings.TrimSpace(it.Title), it.Kind, it.Type, it.Mode)
	if v != nil && v.Name != "" {
		fmt.Fprintf(&b, "- **所属交付单元**：%s（`%s`）\n", v.Name, v.PBC)
	}
	if len(it.Data) > 0 {
		fmt.Fprintf(&b, "- **声明数据范围**：`%s`\n", strings.Join(it.Data, "`, `"))
	}
	if it.AcceptBy != "" || it.ComplyBy != "" {
		fmt.Fprintf(&b, "- **责任人**：验收人 %s / 合规背责人 %s\n", nonEmptyDash(it.AcceptBy), nonEmptyDash(it.ComplyBy))
	}

	b.WriteString("\n## 2. 验收场景\n\n")
	if len(it.Accept) > 0 {
		for i, a := range it.Accept {
			fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(a))
		}
	} else {
		b.WriteString("- 沿用单元已锁定 PRD / AT 验收标准（本工作项未额外声明独立行内验收口径）。\n")
	}

	b.WriteString("\n## 3. 原型还原与 AD 架构约束\n\n")
	writeArtifactRefSummary(&b, v, domain.PRD, "单元 PRD")
	writeArtifactRefSummary(&b, v, domain.AD, "单元 AD")
	writeArtifactRefSummary(&b, v, domain.AT, "单元 AT")
	writeArtifactRefSummary(&b, v, domain.Proto, "交互原型")
	writeArtifactRefSummary(&b, v, domain.Backlog, "需求池 Backlog")

	b.WriteString("\n## 4. 待澄清问题\n\n")
	b.WriteString("无（本规格由确定性基线模板基于已通过准入的单元文档与工作项输入生成）。\n")
	return strings.TrimSpace(b.String())
}

// buildDeterministicPlanMarkdown 在未配置大模型或外部模型不可用时，基于已锁定 AD / 子任务 / 澄清记录
// 生成结构化 plan.md & tasks.md（Kind="system", Model=""）。
func buildDeterministicPlanMarkdown(v *store.View, it *store.Item, fallbackReason string) string {
	var b strings.Builder
	b.WriteString("> **生成方式**：确定性基线模板（直通流水线自动落盘，未调用外部大模型")
	if strings.TrimSpace(fallbackReason) != "" {
		fmt.Fprintf(&b, "；模型回退原因：%s", strings.TrimSpace(fallbackReason))
	}
	b.WriteString("）\n\n")

	b.WriteString("## 1. 澄清决议采纳\n\n")
	var clarifyLines []string
	for _, n := range it.Notes {
		if n.Action == "clarify_answer" || n.Action == "clarify_auto_resolved" || n.Action == "clarify_check" {
			clarifyLines = append(clarifyLines, fmt.Sprintf("- [%s] %s", n.Action, firstNonEmptyLine(n.Text)))
		}
	}
	if len(clarifyLines) > 0 {
		b.WriteString(strings.Join(clarifyLines, "\n") + "\n")
	} else {
		b.WriteString("- 口径无阻塞，按工作项准入验收口径与单元文档基线推进。\n")
	}

	b.WriteString("\n## 2. 技术实现与架构约束\n\n")
	if v != nil {
		if vs := v.Versions[domain.AD]; len(vs) > 0 {
			lastAD := vs[len(vs)-1]
			fmt.Fprintf(&b, "- **锁定 AD 版本**：`%s`（来源：%s）\n", lastAD.V, nonEmptyDash(lastAD.Source))
			adMD := domain.EffectiveADMarkdown(lastAD, domain.ADMarkdownMeta{UnitID: v.PBC, UnitName: v.Name})
			if excerpt := summarizeMarkdownExcerpt(adMD, 420); excerpt != "" {
				b.WriteString("\n" + excerpt + "\n")
			}
		} else {
			b.WriteString("- 当前单元尚未登记独立 AD 文档，交付流水线按默认制品链推进。\n")
		}
	}

	b.WriteString("\n## 3. 数据范围与接口约束\n\n")
	if len(it.Data) > 0 {
		fmt.Fprintf(&b, "- 本工作项声明的数据范围：`%s`\n", strings.Join(it.Data, "`, `"))
	} else {
		b.WriteString("- 沿用单元既有数据模型与接口契约。\n")
	}

	b.WriteString("\n## 4. 实施任务与验收清单\n\n")
	var subTasks []*store.Item
	if v != nil {
		for _, id := range slices.Sorted(maps.Keys(v.Items)) {
			child := v.Items[id]
			if child != nil && child.Parent == it.ID && child.Kind != "Story" {
				subTasks = append(subTasks, child)
			}
		}
	}
	if len(subTasks) > 0 {
		for _, t := range subTasks {
			fmt.Fprintf(&b, "- [ ] `%s` %s（%dpt，负责 %s）\n", t.ID, strings.TrimSpace(t.Title), t.PT, nonEmptyDash(t.Owner))
		}
	} else {
		fmt.Fprintf(&b, "- [ ] 完成 `%s` 核心代码实现、自动测试执行、产物构建与待打 tag 验收。\n", it.ID)
	}
	return strings.TrimSpace(b.String())
}

func writeArtifactRefSummary(b *strings.Builder, v *store.View, art domain.Artifact, label string) {
	if v == nil {
		return
	}
	vs := v.Versions[art]
	if len(vs) == 0 {
		fmt.Fprintf(b, "- **%s**：待建\n", label)
		return
	}
	last := vs[len(vs)-1]
	fmt.Fprintf(b, "- **%s**：版本 `%s`（来源：%s，状态 `%s`）\n", label, last.V, nonEmptyDash(last.Source), last.St)
}

func summarizeMarkdownExcerpt(md string, maxRunes int) string {
	var lines []string
	for _, raw := range strings.Split(strings.TrimSpace(md), "\n") {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		lines = append(lines, t)
		if len([]rune(strings.Join(lines, "\n"))) >= maxRunes {
			break
		}
	}
	joined := strings.Join(lines, "\n")
	rs := []rune(joined)
	if len(rs) > maxRunes {
		return string(rs[:maxRunes]) + "…"
	}
	return joined
}

func firstNonEmptyLine(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			rs := []rune(t)
			if len(rs) > 120 {
				return string(rs[:120]) + "…"
			}
			return t
		}
	}
	return "-"
}

func nonEmptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return strings.TrimSpace(s)
}
