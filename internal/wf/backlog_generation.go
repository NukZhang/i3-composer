package wf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/dapr/durabletask-go/workflow"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	actBacklogPlan   = "i3-backlog-pa-v1"
	actBacklogChecks = "i3-backlog-da-v1"
	actBacklogFinish = "i3-backlog-finish-v1"
	// 待确认项是确定性计算，单独一个活动：它要读锁定原文与两侧草稿，
	// 与生成阶段分开登记，重跑时哪一步失败一目了然（#159）。
	actBacklogConflicts = "i3-backlog-conflicts-v1"

	// 每个角色的结构化输出要经过 Dapr。留足两个阶段及 JSON 信封的大小余量。
	backlogStageLimit = 768 << 10
)

type BacklogGenerationInput struct {
	Request store.BacklogGenerationRequest `json:"request"`
	Ledger  string                         `json:"ledger"`
}

type backlogChecksInput struct {
	BacklogGenerationInput
	Plan domain.BacklogPlan `json:"plan"`
}

type backlogConflictsInput struct {
	BacklogGenerationInput
	Plan   domain.BacklogPlan   `json:"plan"`
	Checks domain.BacklogChecks `json:"checks"`
}

type backlogFinishInput struct {
	BacklogGenerationInput
	Result store.BacklogGenerationResult `json:"result"`
}

func LegacyBacklogGenerationWorkflowName(base string) string { return base + "-backlog-v1" }

func BacklogGenerationWorkflowName(base string) string { return base + "-backlog-v2" }

func BacklogGeneration(ctx *workflow.WorkflowContext) (any, error) {
	var in BacklogGenerationInput
	if err := ctx.GetInput(&in); err != nil {
		return nil, err
	}
	if in.Request.ID != ctx.ID() {
		return nil, errors.New("Backlog 生成缺少已预约的实例号")
	}
	result := store.BacklogGenerationResult{}
	var plan domain.BacklogPlan
	if err := ctx.CallActivity(actBacklogPlan, workflow.WithActivityInput(in), workflow.WithActivityRetryPolicy(retry)).Await(&plan); err != nil {
		result.Error = "PA Agent 未能从锁定输入生成 Story 与 Task"
	} else {
		var checks domain.BacklogChecks
		input := backlogChecksInput{BacklogGenerationInput: in, Plan: plan}
		if err := ctx.CallActivity(actBacklogChecks, workflow.WithActivityInput(input), workflow.WithActivityRetryPolicy(retry)).Await(&checks); err != nil {
			result.Error = "DA Agent 未能从锁定输入生成 Test List"
		} else {
			var conflicts []domain.BacklogConflict
			input := backlogConflictsInput{BacklogGenerationInput: in, Plan: plan, Checks: checks}
			// 待确认项算不出来也照样出草稿：少列冲突不改变草稿内容，
			// 但页面会少一张要人处理的清单，所以失败原因要跟着草稿走（见下）。
			if err := ctx.CallActivity(actBacklogConflicts, workflow.WithActivityInput(input), workflow.WithActivityRetryPolicy(retry)).Await(&conflicts); err != nil {
				conflicts = nil
			}
			draft := domain.AssembleBacklogDraft(plan, checks)
			draft.Conflicts = conflicts
			result.Draft = &draft
			result.Workers = []string{"PA", "DA"}
		}
	}
	input := backlogFinishInput{BacklogGenerationInput: in, Result: result}
	var done StepResult
	err := ctx.CallActivity(actBacklogFinish, workflow.WithActivityInput(input), workflow.WithActivityRetryPolicy(retry)).Await(&done)
	return done, err
}

func (a *Activities) backlogSources(ctx context.Context, in BacklogGenerationInput) ([]domain.BacklogSource, error) {
	if a.D.BacklogSources == nil {
		return nil, errors.New("Backlog 锁定原文读取未接入")
	}
	return a.D.BacklogSources(ctx, a.logOf(Input{Ledger: in.Ledger}), in.Request)
}

func (a *Activities) planBacklog(ctx context.Context, in BacklogGenerationInput) (domain.BacklogPlan, error) {
	sources, err := a.backlogSources(ctx, in)
	if err != nil {
		return domain.BacklogPlan{}, err
	}
	return a.generatePlan(ctx, in, sources)
}

func (a *Activities) checkBacklog(ctx context.Context, in backlogChecksInput) (domain.BacklogChecks, error) {
	sources, err := a.backlogSources(ctx, in.BacklogGenerationInput)
	if err != nil {
		return domain.BacklogChecks{}, err
	}
	return a.generateChecks(ctx, in, sources)
}

// 生产适配器自己解析员工配置并占槽；其他端口与确定性阶段沿用 Activity 钩子。
func (a *Activities) backlogWorker(ctx context.Context, in BacklogGenerationInput, worker, stage string, ai bool) (func(bool, int), error) {
	if m, ok := a.D.BacklogModel.(interface{ ManagesWorkerStage() bool }); ai && ok && m.ManagesWorkerStage() {
		return func(bool, int) {}, nil
	}
	return a.beginWorkerStage(ctx, worker, in.Request.UnitID, in.Request.ID, stage, "Backlog 生成")
}

var (
	errBacklogModelCall     = errors.New("Backlog 模型调用失败或输出未通过校验")
	errBacklogModelEvidence = errors.New("Backlog 模型输出未通过锁定来源与结构校验")
)

func (a *Activities) generatePlan(ctx context.Context, in BacklogGenerationInput, sources []domain.BacklogSource) (out domain.BacklogPlan, err error) {
	legacy, legacyErr := domain.GenerateBacklogPlan(sources)
	template := legacyErr == nil && len(legacy.Stories) > 0
	for _, story := range legacy.Stories {
		if strings.HasPrefix(story.ID, domain.BacklogInferredIDPrefix) {
			template = false
		}
	}
	ai := a.D.BacklogModel != nil && in.Request.Mode != domain.BacklogGenModeDeterministic && (domain.BacklogAD(sources) != nil || !template)
	finish, err := a.backlogWorker(ctx, in, "x-ba", "Backlog 需求生成", ai)
	if err != nil {
		return out, err
	}
	tokens := 0
	defer func() { finish(err == nil, tokens) }()
	if !ai {
		return legacy, legacyErr
	}
	result, err := a.D.BacklogModel.GeneratePlan(ctx, in.Request.UnitID, in.Request.ID, sources)
	tokens = result.Tokens
	if err == nil {
		if valErr := domain.ValidateLLMBacklogPlan(sources, result.Output); valErr != nil {
			slog.Warn("Backlog AI 计划未通过锁定来源校验", "unit", in.Request.UnitID, "generation", in.Request.ID, "tokens", tokens, "err", valErr)
			err = errBacklogModelEvidence
		}
	} else {
		slog.Warn("Backlog AI 计划生成失败", "unit", in.Request.UnitID, "generation", in.Request.ID, "tokens", tokens, "err", err)
		err = errBacklogModelCall
	}
	if err != nil {
		if !template || ctx.Err() != nil {
			return out, err
		}
		legacy.GenerationMode = domain.BacklogGenModeDeterministic
		legacy.FallbackReason = err.Error() + "，已按锁定 PRD 模板生成"
		legacy.Tokens = tokens
		return legacy, nil
	}
	out = result.Output
	out.GenerationMode, out.Model, out.Tokens, out.FallbackReason = domain.BacklogGenModeLLM, result.Model, tokens, ""
	for i := range out.Stories {
		s := &out.Stories[i]
		s.GenerationMode, s.Model, s.Status = out.GenerationMode, out.Model, "draft"
	}
	return out, checkBacklogStageSize(out)
}

func (a *Activities) generateChecks(ctx context.Context, in backlogChecksInput, sources []domain.BacklogSource) (out domain.BacklogChecks, err error) {
	ai := in.Plan.GenerationMode == domain.BacklogGenModeLLM && in.Request.Mode != domain.BacklogGenModeDeterministic
	finish, err := a.backlogWorker(ctx, in.BacklogGenerationInput, "x-qa", "Backlog 验收生成", ai)
	if err != nil {
		return out, err
	}
	tokens := 0
	defer func() { finish(err == nil, tokens) }()
	if !ai {
		return domain.GenerateBacklogChecks(sources, in.Plan)
	}
	if a.D.BacklogModel == nil {
		return out, errors.New("验收阶段缺少模型")
	}
	result, err := a.D.BacklogModel.GenerateChecks(ctx, in.Request.UnitID, in.Request.ID, sources, in.Plan)
	tokens = result.Tokens
	if err == nil {
		if valErr := domain.ValidateLLMBacklogChecks(sources, in.Plan, result.Output); valErr != nil {
			slog.Warn("Backlog AI 验收未通过锁定来源校验", "unit", in.Request.UnitID, "generation", in.Request.ID, "tokens", tokens, "err", valErr)
			err = errBacklogModelEvidence
		}
	} else {
		slog.Warn("Backlog AI 验收生成失败", "unit", in.Request.UnitID, "generation", in.Request.ID, "tokens", tokens, "err", err)
		err = errBacklogModelCall
	}
	if err != nil {
		return out, err
	}
	out = result.Output
	out.CheckTokens = tokens
	return out, checkBacklogStageSize(out)
}

func (a *Activities) detectBacklogConflicts(ctx context.Context, in backlogConflictsInput) ([]domain.BacklogConflict, error) {
	sources, err := a.backlogSources(ctx, in.BacklogGenerationInput)
	if err != nil {
		return nil, err
	}
	return domain.DetectBacklogConflicts(sources, in.Plan, in.Checks)
}

func checkBacklogStageSize(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw) > backlogStageLimit {
		return fmt.Errorf("生成的结构化草稿超过单阶段大小上限 %d 字节", backlogStageLimit)
	}
	return nil
}

func (a *Activities) finishBacklog(ctx context.Context, in backlogFinishInput) (StepResult, error) {
	log := a.logOf(Input{Ledger: in.Ledger})
	// 收尾要用同一个登记账本名：活动拿到的 log 是工作项那本隔离账，
	// "units" 在这本账上另有一份谁的看不着——凭据得对着真登记，重放才认得出来。
	result, err := log.FinishBacklogGeneration(ctx, store.UnitsLog, in.Request, in.Result)
	return StepResult{OK: result.Status == store.BacklogGenerationGenerated, Detail: result.Error}, err
}
