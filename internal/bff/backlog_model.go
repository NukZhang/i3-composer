package bff

import (
	"context"
	"errors"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
)

type bffBacklogModel struct{ s *Server }

func (s *Server) BacklogModel() domain.BacklogModel {
	if s == nil || s.WorkerModel == nil {
		return nil
	}
	return bffBacklogModel{s}
}

func (m bffBacklogModel) ModelName() string { return m.s.WorkerModel.Name() }

// 与 BeginWorkerStage 共用同一并发池，Activity 不可重复占槽。
func (bffBacklogModel) ManagesWorkerStage() bool { return true }

func (m bffBacklogModel) GeneratePlan(ctx context.Context, unit, id string, sources []domain.BacklogSource) (domain.BacklogAIResult[domain.BacklogPlan], error) {
	return completeBacklog(ctx, m.s, "x-ba", unit, id, sources, nil, func(raw []byte) (domain.BacklogPlan, error) {
		return domain.ParseAndValidateLLMBacklogPlan(raw, sources)
	})
}
func (m bffBacklogModel) GenerateChecks(ctx context.Context, unit, id string, sources []domain.BacklogSource, p domain.BacklogPlan) (domain.BacklogAIResult[domain.BacklogChecks], error) {
	return completeBacklog(ctx, m.s, "x-qa", unit, id, sources, &p, func(raw []byte) (domain.BacklogChecks, error) {
		return domain.ParseAndValidateLLMBacklogChecks(raw, sources, p)
	})
}

func completeBacklog[T any](ctx context.Context, s *Server, worker, unit, id string, sources []domain.BacklogSource, plan *domain.BacklogPlan, parse func([]byte) (T, error)) (result domain.BacklogAIResult[T], err error) {
	rt, release, err := s.prepareWorkerRun(ctx, worker, unit, id, "Backlog 智能拆解", domain.BacklogPromptVersion)
	if err != nil {
		return result, err
	}
	defer func() { release(err == nil, result.Tokens) }()
	model := rt.Model
	if model == nil {
		model = s.WorkerModel
	}
	if model == nil {
		return result, errors.New("未配置模型")
	}
	system, user := domain.BacklogAIPrompt(sources, plan)
	system = appendWorkerPromptExtra(system, rt.SystemPromptExtra)
	task := user
	for attempt := 1; attempt <= 3; attempt++ {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		result.Attempts = attempt
		zero, one := 0.0, 1.0
		seed := designStageSeed(user, unit, worker, 0, attempt, domain.BacklogPromptVersion)
		comp, callErr := model.CompleteWithOptions(ctx, system, task, agentexec.CompletionOptions{MaxTokens: 16384, Temperature: &zero, TopP: &one, Seed: &seed})
		result.Tokens += comp.Tokens
		switch {
		case errors.Is(callErr, agentexec.ErrOutputTruncated):
			var cli *agentexec.CLIOutputTruncatedError
			var httpErr *agentexec.OutputTruncatedError
			if comp.Tokens == 0 {
				if errors.As(callErr, &cli) {
					result.Tokens += cli.Tokens
				}
				if errors.As(callErr, &httpErr) {
					result.Tokens += httpErr.Tokens
				}
			}
			err = errors.New("模型输出截断，请精简内容")
		case callErr != nil:
			if attempt == 3 || !agentexec.IsRetryableModelError(callErr) {
				return result, errors.New("Backlog 模型调用失败")
			}
			if err = waitDesignRetryBackoff(ctx, designTransientRetryWait); err != nil {
				return result, err
			}
			continue
		default:
			result.Output, err = parse([]byte(strings.TrimSpace(domain.UnwrapMarkdownFence(comp.Text))))
			if err == nil {
				result.Model = comp.Model
				if result.Model == "" {
					result.Model = model.Name()
				}
				return result, nil
			}
		}
		task = user + "\n请重新输出完整 JSON。上次错误：" + err.Error()
	}
	return result, err
}
