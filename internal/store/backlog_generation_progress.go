package store

import (
	"context"
	"errors"
	"fmt"
)

const (
	FactBacklogGenerationProgressed = "backlog.generation.progressed"
	BacklogStagePlan                = "plan"
	BacklogStageChecks              = "checks"
)

type BacklogGenerationArtifact struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

type BacklogGenerationProgress struct {
	Stage     string                      `json:"stage"`
	Agent     string                      `json:"agent"`
	StartedAt string                      `json:"startedAt"`
	Artifacts []BacklogGenerationArtifact `json:"artifacts"`
}

type backlogGenerationProgressEvent struct {
	ID        string                      `json:"id"`
	Stage     string                      `json:"stage"`
	Artifacts []BacklogGenerationArtifact `json:"artifacts,omitempty"`
}

func (e backlogGenerationProgressEvent) order() int {
	for _, artifact := range e.Artifacts {
		if artifact.Count < 0 {
			return 0
		}
	}
	switch e.Stage {
	case BacklogStagePlan:
		if len(e.Artifacts) == 0 {
			return 1
		}
		if len(e.Artifacts) == 2 && e.Artifacts[0].Kind == "stories" && e.Artifacts[1].Kind == "tasks" {
			return 2
		}
	case BacklogStageChecks:
		if len(e.Artifacts) == 0 {
			return 3
		}
		if len(e.Artifacts) == 1 && e.Artifacts[0].Kind == "tests" {
			return 4
		}
	}
	return 0
}

func (job *BacklogGeneration) applyProgress(event backlogGenerationProgressEvent, at string) {
	order := event.order()
	if job.WorkflowVersion != BacklogGenerationTrackedWorkflow ||
		job.Status != BacklogGenerationQueued || order != job.progressOrder+1 {
		return
	}
	switch order {
	case 1:
		job.StartedAt = at
		job.Progress = &BacklogGenerationProgress{
			Stage: event.Stage, Agent: "PA", StartedAt: at, Artifacts: []BacklogGenerationArtifact{},
		}
	case 3:
		job.Progress.Stage, job.Progress.Agent, job.Progress.StartedAt = event.Stage, "DA", at
	default:
		job.Progress.Artifacts = append(job.Progress.Artifacts, event.Artifacts...)
	}
	job.progressOrder = order
}

// RecordBacklogGenerationProgress 用同一次 head CAS 验证阶段和终态。活动重放复用
// 已落链的阶段，生成结果只在规则执行成功之后才作为制品计数落账。
func (s *Store) RecordBacklogGenerationProgress(ctx context.Context, registryLog string, request BacklogGenerationRequest, stage string, artifacts ...BacklogGenerationArtifact) error {
	return s.recordBacklogProgress(ctx, s, registryLog, request, stage, artifacts...)
}

// RecordBacklogGenerationProgressOn 与 RecordBacklogGenerationProgress 相同，只是把进度写到
// units 那本账上：s 是凭据所在的主账本，units 是工作项自己的账。
func (s *Store) RecordBacklogGenerationProgressOn(ctx context.Context, units *Store, registryLog string, request BacklogGenerationRequest, stage string, artifacts ...BacklogGenerationArtifact) error {
	return s.recordBacklogProgress(ctx, units, registryLog, request, stage, artifacts...)
}

// recordBacklogProgress 在 s 上读登记、判预约；进度写到 units 这本账上。
func (s *Store) recordBacklogProgress(ctx context.Context, units *Store, registryLog string, request BacklogGenerationRequest, stage string, artifacts ...BacklogGenerationArtifact) error {
	if request.WorkflowVersion != BacklogGenerationTrackedWorkflow {
		return errors.New("该 Backlog 工作流版本没有执行进度")
	}
	event := backlogGenerationProgressEvent{ID: request.ID, Stage: stage, Artifacts: artifacts}
	order := event.order()
	if order == 0 {
		return errors.New("Backlog 生成进度缺少有效阶段或制品")
	}
	if _, _, err := s.RegistryFacts(ctx, registryLog); err != nil {
		return err
	}
	for range 6 {
		// 预约按登记那本账判；单元事实从 units 这本账读、进度也写回它。
		job, seq, err := loadBacklogGenerationOn(ctx, s, units, registryLog, request)
		if err != nil {
			return err
		}
		if job.Status != BacklogGenerationQueued || job.progressOrder >= order {
			return nil
		}
		if job.progressOrder+1 != order {
			return errors.New("Backlog 生成进度缺少前置阶段")
		}
		op := fmt.Sprintf("%s/progress/%d", request.ID, order)
		// 活动里的追加不带凭据：凭据落在登记账本上，而这里写的是工作项那本账。
		_, err = units.AppendOp(ctx, request.UnitID, op, FactBacklogGenerationProgressed, "i3-backlog", event, AppendCondition{AfterSeq: seq})
		if !errors.Is(err, ErrSnapshotChanged) {
			return err
		}
	}
	return ErrAppendBusy
}
