package wf

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dapr/durabletask-go/workflow"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	actBacklogTrackedPlan   = "i3-backlog-pa-v2"
	actBacklogTrackedChecks = "i3-backlog-da-v2"

	backlogProgressWriteError = "i3-backlog:progress-write"
	backlogSourceReadError    = "i3-backlog:source-read"

	backlogPlanFailure   = "PA Agent 未能从锁定输入生成 Story 与 Task"
	backlogChecksFailure = "DA Agent 未能从锁定输入生成 Test List"
)

type backlogStageResult[T any] struct {
	Output T      `json:"output"`
	Reason string `json:"reason,omitempty"`
}

func trackedBacklogGeneration(ctx *workflow.WorkflowContext) (any, error) {
	var in BacklogGenerationInput
	if err := ctx.GetInput(&in); err != nil {
		return nil, err
	}
	if in.Request.ID != ctx.ID() {
		return nil, errors.New("Backlog 生成缺少已预约的实例号")
	}

	result := store.BacklogGenerationResult{}
	var plan backlogStageResult[domain.BacklogPlan]
	if err := ctx.CallActivity(actBacklogTrackedPlan, workflow.WithActivityInput(in), workflow.WithActivityRetryPolicy(retry)).Await(&plan); err != nil {
		plan.Reason = backlogActivityFailureReason(err, backlogPlanFailure)
	}
	if plan.Reason != "" {
		result.Error, result.Stage = plan.Reason, store.BacklogStagePlan
	} else {
		var checks backlogStageResult[domain.BacklogChecks]
		input := backlogChecksInput{BacklogGenerationInput: in, Plan: plan.Output}
		if err := ctx.CallActivity(actBacklogTrackedChecks, workflow.WithActivityInput(input), workflow.WithActivityRetryPolicy(retry)).Await(&checks); err != nil {
			checks.Reason = backlogActivityFailureReason(err, backlogChecksFailure)
		}
		if checks.Reason != "" {
			result.Error, result.Stage = checks.Reason, store.BacklogStageChecks
		} else {
			var conflicts []domain.BacklogConflict
			input := backlogConflictsInput{BacklogGenerationInput: in, Plan: plan.Output, Checks: checks.Output}
			// 待确认项算不出来不改变草稿内容，只是少一张要人处理的清单：
			// 不把整次生成判失败，草稿照常交付（#159）。
			if err := ctx.CallActivity(actBacklogConflicts, workflow.WithActivityInput(input), workflow.WithActivityRetryPolicy(retry)).Await(&conflicts); err != nil {
				conflicts = nil
			}
			draft := domain.AssembleBacklogDraft(plan.Output, checks.Output)
			draft.Conflicts = conflicts
			result.Draft, result.Workers = &draft, []string{"PA", "DA"}
		}
	}

	input := backlogFinishInput{BacklogGenerationInput: in, Result: result}
	var done StepResult
	err := ctx.CallActivity(actBacklogFinish, workflow.WithActivityInput(input), workflow.WithActivityRetryPolicy(retry)).Await(&done)
	return done, err
}

func (a *Activities) trackedBacklogPlan(ctx context.Context, in BacklogGenerationInput) (backlogStageResult[domain.BacklogPlan], error) {
	return runBacklogStage(ctx, a, in, store.BacklogStagePlan, backlogPlanFailure, func(sources []domain.BacklogSource) (domain.BacklogPlan, error) {
		return a.generatePlan(ctx, in, sources)
	},
		func(plan domain.BacklogPlan) []store.BacklogGenerationArtifact {
			return []store.BacklogGenerationArtifact{{Kind: "stories", Count: len(plan.Stories)}, {Kind: "tasks", Count: len(plan.Tasks)}}
		})
}

func (a *Activities) trackedBacklogChecks(ctx context.Context, in backlogChecksInput) (backlogStageResult[domain.BacklogChecks], error) {
	return runBacklogStage(ctx, a, in.BacklogGenerationInput, store.BacklogStageChecks, backlogChecksFailure,
		func(sources []domain.BacklogSource) (domain.BacklogChecks, error) {
			return a.generateChecks(ctx, in, sources)
		},
		func(checks domain.BacklogChecks) []store.BacklogGenerationArtifact {
			return []store.BacklogGenerationArtifact{{Kind: "tests", Count: len(checks.Tests)}}
		})
}

func runBacklogStage[T any](ctx context.Context, a *Activities, in BacklogGenerationInput, stage, fallback string,
	generate func([]domain.BacklogSource) (T, error), artifacts func(T) []store.BacklogGenerationArtifact) (backlogStageResult[T], error) {
	// 活动写的是工作项那本账；单元登记在主账本上（见 store.RegistryFacts），
	// 要按登记那本账来判预约、写进度——拿本账名去读主账本，预约的凭据就对不上，
	// 收尾时报「找不到已预约的生成任务」（#161 验收在隔离实例上遇过）。
	// 预约按登记（主账本）判，进度写回工作项自己那本账（log）。
	log := a.logOf(Input{Ledger: in.Ledger})
	var result backlogStageResult[T]
	if err := log.Shared().RecordBacklogGenerationProgressOn(ctx, log, "units", in.Request, stage); err != nil {
		return result, fmt.Errorf("%s: %w", backlogProgressWriteError, err)
	}
	sources, err := a.backlogSources(ctx, in)
	if err != nil {
		return result, fmt.Errorf("%s: %w", backlogSourceReadError, err)
	}
	output, err := generate(sources)
	if err != nil {
		result.Reason = backlogFailureReason(err, fallback)
		return result, nil
	}
	result.Output = output
	if err := checkBacklogStageSize(result); err != nil {
		return backlogStageResult[T]{Reason: "锁定输入生成的草稿超过单阶段大小上限"}, nil
	}
	// 瞬时读取和写入错误由 Dapr 重试。确定的原文问题由工作流记录为该尝试的终态。
	if err := log.RecordBacklogGenerationProgress(ctx, store.UnitsLog, in.Request, stage, artifacts(output)...); err != nil {
		return result, fmt.Errorf("%s: %w", backlogProgressWriteError, err)
	}
	return result, nil
}

func backlogActivityFailureReason(err error, fallback string) string {
	// 当前 SDK 的 Await 只保留文字。读取固定的活动错误标记，用户结果不携带原始 Dapr 或账本消息。
	message := strings.TrimPrefix(err.Error(), "task failed with an error: ")
	switch {
	case strings.HasPrefix(message, backlogProgressWriteError+": "):
		return "未能将生成进度写入账本"
	case strings.HasPrefix(message, backlogSourceReadError+": "):
		return "未能读取锁定输入"
	default:
		return fallback
	}
}

func backlogFailureReason(err error, fallback string) string {
	for _, safe := range []error{errBacklogModelCall, errBacklogModelEvidence} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	var duplicate *domain.BacklogDuplicateIDError
	if errors.As(err, &duplicate) {
		switch duplicate.Kind {
		case string(domain.PRD):
			return fmt.Sprintf("锁定的 PRD 中有重复的 Story 编号（第 %d 行）", duplicate.Line)
		case string(domain.AT):
			return fmt.Sprintf("锁定的 AT 中有重复的验收编号（第 %d 行）", duplicate.Line)
		}
	}
	return fallback
}
