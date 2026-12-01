package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactBacklogGenerationRequested = "backlog.generation.requested"
	FactBacklogGenerationGuard     = "backlog.generation.guard"
	FactBacklogGenerationFinished  = "backlog.generation.finished"

	BacklogGenerationQueued    = "queued"
	BacklogGenerationGenerated = "generated"
	BacklogGenerationFailed    = "failed"

	BacklogGenerationTrackedWorkflow = 2
)

type BacklogGenerationRequest struct {
	ID              string `json:"id"`
	ProjectID       string `json:"projectId"`
	UnitID          string `json:"unitId"`
	RegistrySeq     int    `json:"registrySeq"`
	SnapshotSeq     int    `json:"snapshotSeq"`
	SnapshotHash    string `json:"snapshotHash"`
	WorkflowVersion int    `json:"workflowVersion,omitempty"`
	RetryOf         string `json:"retryOf,omitempty"`
}

type BacklogGenerationResult struct {
	ID      string               `json:"id"`
	Draft   *domain.BacklogDraft `json:"draft,omitempty"`
	Workers []string             `json:"workers,omitempty"`
	Error   string               `json:"error,omitempty"`
	Stage   string               `json:"stage,omitempty"`
}

type BacklogGeneration struct {
	BacklogGenerationRequest
	By        string
	At        string
	Status    string
	Draft     *domain.BacklogDraft
	Workers   []string
	Error     string
	Stage     string
	RootID    string
	Attempt   int
	Retried   bool
	StartedAt string
	Progress  *BacklogGenerationProgress

	progressOrder int
}

// ProjectBacklogGenerations 仅投影同项目中两条账本都确认的预约。一次半提交
// 即使落在 PBC 账本，也不能驱动 Agent 或给前端报为已预约。
func ProjectBacklogGenerations(project, unit, registryLog string, registryFacts, unitFacts []Fact) ([]BacklogGeneration, error) {
	guards, err := backlogAppendProofs(unit, registryLog, FactBacklogGenerationGuard, registryFacts)
	if err != nil {
		return nil, err
	}
	var jobs []BacklogGeneration
	index := map[string]int{}
	for _, fact := range unitFacts {
		switch fact.Type {
		case FactBacklogGenerationRequested:
			if registryLog != unit && !guards[AppendProof{Ledger: unit, Seq: fact.Seq, Hash: fact.Hash}] {
				continue
			}
			var request BacklogGenerationRequest
			if err := json.Unmarshal(fact.Payload, &request); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			if _, exists := index[request.ID]; exists || request.ProjectID != project || request.UnitID != unit || request.ID == "" {
				continue
			}
			job := BacklogGeneration{
				BacklogGenerationRequest: request,
				By:                       fact.Actor, At: fact.At, Status: BacklogGenerationQueued,
				RootID: request.ID, Attempt: 1,
			}
			if request.RetryOf != "" {
				parentIndex, ok := index[request.RetryOf]
				if !ok || !validBacklogRetry(jobs[parentIndex], request) {
					continue
				}
				parent := &jobs[parentIndex]
				parent.Retried = true
				job.RootID, job.Attempt = parent.RootID, parent.Attempt+1
			}
			index[request.ID] = len(jobs)
			jobs = append(jobs, job)

		case FactBacklogGenerationProgressed:
			var event backlogGenerationProgressEvent
			if err := json.Unmarshal(fact.Payload, &event); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			if i, ok := index[event.ID]; ok {
				jobs[i].applyProgress(event, fact.At)
			}

		case FactBacklogGenerationFinished:
			var result BacklogGenerationResult
			if err := json.Unmarshal(fact.Payload, &result); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			i, ok := index[result.ID]
			if !ok || jobs[i].Status != BacklogGenerationQueued {
				continue
			}
			applyBacklogGenerationResult(&jobs[i], result)
		}
	}
	slices.Reverse(jobs)
	return jobs, nil
}

func validBacklogRetry(parent BacklogGeneration, request BacklogGenerationRequest) bool {
	// 一次失败只能派生一个子尝试。原登记和锁定凭据决定了可回读的输入。
	return parent.Status == BacklogGenerationFailed && !parent.Retried &&
		parent.RegistrySeq == request.RegistrySeq && parent.SnapshotSeq == request.SnapshotSeq &&
		parent.SnapshotHash == request.SnapshotHash
}

func applyBacklogGenerationResult(job *BacklogGeneration, result BacklogGenerationResult) {
	if result.Draft != nil && result.Error == "" {
		job.Status, job.Draft, job.Workers = BacklogGenerationGenerated, result.Draft, result.Workers
	} else {
		job.Status, job.Error, job.Stage = BacklogGenerationFailed, result.Error, result.Stage
	}
}

// FinishBacklogGeneration 保留首个完成结果。Dapr 活动可能重放，账本已有终态时
// 直接复用，避免因超时重试覆盖原草稿或再写入一份结果。
func (s *Store) FinishBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest, result BacklogGenerationResult) (BacklogGeneration, error) {
	for range 6 {
		job, seq, err := s.loadBacklogGeneration(ctx, registryLog, request)
		if err != nil {
			return BacklogGeneration{}, err
		}
		if job.Status != BacklogGenerationQueued {
			return job, nil
		}

		result.ID = request.ID
		fact, err := s.AppendOp(ctx, request.UnitID, request.ID+"/finish", FactBacklogGenerationFinished, "i3-backlog", result,
			AppendCondition{AfterSeq: seq})
		if errors.Is(err, ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return BacklogGeneration{}, err
		}
		var written BacklogGenerationResult
		if err := json.Unmarshal(fact.Payload, &written); err != nil {
			return BacklogGeneration{}, err
		}
		applyBacklogGenerationResult(&job, written)
		return job, nil
	}
	return BacklogGeneration{}, ErrAppendBusy
}

func (s *Store) loadBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest) (BacklogGeneration, int, error) {
	registry, err := s.Load(ctx, registryLog)
	if err != nil {
		return BacklogGeneration{}, 0, err
	}
	facts := registry
	if request.UnitID != registryLog {
		facts, err = s.Load(ctx, request.UnitID)
		if err != nil {
			return BacklogGeneration{}, 0, err
		}
	}
	jobs, err := ProjectBacklogGenerations(request.ProjectID, request.UnitID, registryLog, registry, facts)
	if err != nil {
		return BacklogGeneration{}, 0, err
	}
	for _, job := range jobs {
		if job.BacklogGenerationRequest == request {
			return job, len(facts), nil
		}
	}
	return BacklogGeneration{}, 0, errors.New("找不到已预约的 Backlog 生成任务")
}
