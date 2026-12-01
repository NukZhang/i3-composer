package wf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dapr/durabletask-go/workflow"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	actBacklogPlan   = "i3-backlog-pa-v1"
	actBacklogChecks = "i3-backlog-da-v1"
	actBacklogFinish = "i3-backlog-finish-v1"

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
			draft := domain.AssembleBacklogDraft(plan, checks)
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
	out, err := domain.GenerateBacklogPlan(sources)
	if err != nil {
		return domain.BacklogPlan{}, err
	}
	return out, checkBacklogStageSize(out)
}

func (a *Activities) checkBacklog(ctx context.Context, in backlogChecksInput) (domain.BacklogChecks, error) {
	sources, err := a.backlogSources(ctx, in.BacklogGenerationInput)
	if err != nil {
		return domain.BacklogChecks{}, err
	}
	out, err := domain.GenerateBacklogChecks(sources, in.Plan)
	if err != nil {
		return domain.BacklogChecks{}, err
	}
	return out, checkBacklogStageSize(out)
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
	result, err := log.FinishBacklogGeneration(ctx, "units", in.Request, in.Result)
	return StepResult{OK: result.Status == store.BacklogGenerationGenerated, Detail: result.Error}, err
}
