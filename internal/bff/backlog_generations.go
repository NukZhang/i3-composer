package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type backlogGenerationSummary struct {
	ID           string `json:"id"`
	SnapshotSeq  int    `json:"snapshotSeq"`
	SnapshotHash string `json:"snapshotHash"`
	Status       string `json:"status"`
	By           string `json:"by"`
	At           string `json:"at"`
	StoryCount   int    `json:"storyCount"`
	TaskCount    int    `json:"taskCount"`
	TestCount    int    `json:"testCount"`
	Error        string `json:"error,omitempty"`
}

func summarizeBacklogGeneration(job store.BacklogGeneration) backlogGenerationSummary {
	summary := backlogGenerationSummary{
		ID: job.ID, SnapshotSeq: job.SnapshotSeq, SnapshotHash: job.SnapshotHash, Status: job.Status,
		By: job.By, At: job.At, Error: job.Error,
	}
	if job.Draft != nil {
		summary.StoryCount, summary.TaskCount, summary.TestCount = len(job.Draft.Stories), len(job.Draft.Tasks), len(job.Draft.Tests)
	}
	return summary
}

func (scope backlogScope) generations() ([]store.BacklogGeneration, error) {
	return store.ProjectBacklogGenerations(scope.unit.Proj, scope.unit.ID, unitsLog, scope.registryFacts, scope.unitFacts)
}

func (s *Server) backlogGenerations(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	out := make([]backlogGenerationSummary, 0, len(jobs))
	statusReads, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	for _, job := range jobs {
		out = append(out, summarizeBacklogGeneration(s.reconcileBacklogGeneration(r.Context(), statusReads, job)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"generations": out})
	return nil
}

func (s *Server) backlogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == r.PathValue("generationID") })
	if i < 0 {
		return fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	job := s.reconcileBacklogGeneration(r.Context(), r.Context(), jobs[i])
	writeJSON(w, http.StatusOK, struct {
		backlogGenerationSummary
		Draft   *domain.BacklogDraft `json:"draft,omitempty"`
		Workers []string             `json:"workers,omitempty"`
	}{summarizeBacklogGeneration(job), job.Draft, job.Workers})
	return nil
}

func (s *Server) startBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireSignedRole(r, c.Role, ActBacklogGenerate); err != nil {
		return err
	}
	var in struct {
		SnapshotSeq  int    `json:"snapshotSeq"`
		SnapshotHash string `json:"snapshotHash"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.SnapshotSeq < 1 || !backlogDigestPattern.MatchString(in.SnapshotHash) {
		return fmt.Errorf("%w：需要锁定快照的序号和哈希", errBadRequest)
	}

	for range 6 {
		scope, err := s.loadBacklogScope(r)
		if err != nil {
			return err
		}
		jobs, err := scope.generations()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool {
			return job.SnapshotSeq == in.SnapshotSeq && job.SnapshotHash == in.SnapshotHash
		})
		if i >= 0 {
			// 恢复已写入的预约沿用旧快照，新版本只影响下一次创建。
			return s.dispatchBacklogGeneration(w, r, s.reconcileBacklogGeneration(r.Context(), r.Context(), jobs[i]))
		}
		preflight, _, err := s.evaluateBacklogInputs(scope)
		if err != nil {
			return err
		}
		if !preflight.Ready || len(preflight.Snapshots) == 0 {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "五类输入就绪并锁定后才能生成 Backlog"})
			return nil
		}
		snapshot := preflight.Snapshots[0]
		if snapshot.Seq != in.SnapshotSeq || snapshot.Hash != in.SnapshotHash || snapshot.Freshness != store.BacklogInputsCurrent {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "输入快照已变化，请重新核对并锁定"})
			return nil
		}
		// 账本前缀参与摘要，避免不同隔离环境的前缀规范化后发生实例号碰撞。
		key := artifacts.DigestOf([]byte(s.Log.Prefix() + "\x00" + snapshot.Hash))
		id := "backlog_" + strings.ReplaceAll(scope.unit.ID, "-", "_") + "_" + strconv.Itoa(snapshot.Seq) + "_" + key[7:31]
		request := store.BacklogGenerationRequest{
			ID: id, ProjectID: snapshot.ProjectID, UnitID: snapshot.UnitID, RegistrySeq: snapshot.RegistrySeq,
			SnapshotSeq: snapshot.Seq, SnapshotHash: snapshot.Hash,
		}
		if s.StartBacklog == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Backlog 生成服务尚未连接"})
			return nil
		}

		fact, err := s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogGenerationRequested, c.Role.String(), request,
			store.AppendCondition{
				AfterSeq: len(scope.unitFacts),
				Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogGenerationGuard},
			})
		switch {
		case errors.Is(err, store.ErrSnapshotChanged):
			continue
		case errors.Is(err, store.ErrGuardCommitUnknown):
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "暂时无法确认生成任务是否已预约，请刷新后重试", "retryable": true,
			})
			return nil
		case err != nil:
			return err
		}
		job := store.BacklogGeneration{
			BacklogGenerationRequest: request,
			By:                       fact.Actor, At: fact.At, Status: store.BacklogGenerationQueued,
		}
		return s.dispatchBacklogGeneration(w, r, job)
	}
	return store.ErrAppendBusy
}

func (s *Server) dispatchBacklogGeneration(w http.ResponseWriter, r *http.Request, job store.BacklogGeneration) error {
	if job.Status != store.BacklogGenerationQueued {
		writeJSON(w, http.StatusOK, summarizeBacklogGeneration(job))
		return nil
	}
	if s.StartBacklog == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Backlog 生成服务尚未连接"})
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	input := wf.BacklogGenerationInput{Request: job.BacklogGenerationRequest, Ledger: s.Log.Prefix()}
	err := s.StartBacklog(ctx, wf.BacklogGenerationWorkflowName(s.wfName()), input)
	if err != nil && !errors.Is(err, dapr.ErrConflict) {
		// 核对与预约已落账，重发继续使用同一实例号。
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "任务已预约，暂时无法确认生成服务接单，请重发预约", "id": job.ID,
		})
		return nil
	}
	writeJSON(w, http.StatusAccepted, summarizeBacklogGeneration(job))
	return nil
}

func (s *Server) reconcileBacklogGeneration(ctx, statusReads context.Context, job store.BacklogGeneration) store.BacklogGeneration {
	if job.Status != store.BacklogGenerationQueued || s.Dapr == nil || statusReads.Err() != nil {
		return job
	}
	statusCtx, cancel := context.WithTimeout(statusReads, 2*time.Second)
	state, err := s.Dapr.GetWorkflow(statusCtx, s.Comp, job.ID)
	cancel()
	if err != nil || state == nil {
		// 尚未接单或查不到实例时继续保留预约，允许 PA 重发。
		return job
	}
	switch strings.ToUpper(state.RuntimeStatus) {
	case "COMPLETED", "FAILED", "TERMINATED", "CANCELED", "CANCELLED":
		// 正常完成先落账再退出。已确认的终态用请求上下文对账，不占状态查询的时限。
		reconciled, err := s.Log.FinishBacklogGeneration(ctx, unitsLog, job.BacklogGenerationRequest,
			store.BacklogGenerationResult{Error: "生成实例已结束，未能核对草稿结果"})
		if err == nil {
			return reconciled
		}
	}
	return job
}

// BacklogGenerationSources 由两个活动独立回读预约和快照。使用锁定时的登记，
// 让已接单的生成继续按原文工作，即使当前制品后来换版。
func (s *Server) BacklogGenerationSources(ctx context.Context, log *store.Store, request store.BacklogGenerationRequest) ([]domain.BacklogSource, error) {
	registry, err := log.Load(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	facts := registry
	if request.UnitID != unitsLog {
		facts, err = log.Load(ctx, request.UnitID)
		if err != nil {
			return nil, err
		}
	}
	units, err := store.ProjectUnits(store.UpTo(registry, request.RegistrySeq))
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(units.Units, func(unit store.Unit) bool {
		return unit.ID == request.UnitID && unit.Proj == request.ProjectID && unit.RegistrySeq == request.RegistrySeq
	})
	if i < 0 {
		return nil, fmt.Errorf("%w：生成任务缺少锁定时的 PBC 登记", errNotFound)
	}
	scope := backlogScope{registryFacts: registry, unitFacts: facts}
	if err := scope.useRegistration(units.Units[i]); err != nil {
		return nil, err
	}
	jobs, err := scope.generations()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(jobs, func(job store.BacklogGeneration) bool { return job.BacklogGenerationRequest == request }) {
		return nil, fmt.Errorf("%w：关联生成任务未预约成功", errNotFound)
	}

	history, err := scope.snapshots()
	if err != nil {
		return nil, err
	}
	i = slices.IndexFunc(history, func(snapshot store.BacklogSnapshot) bool {
		return snapshot.RegistrySeq == request.RegistrySeq && snapshot.Seq == request.SnapshotSeq && snapshot.Hash == request.SnapshotHash
	})
	if i < 0 {
		return nil, fmt.Errorf("%w：生成任务缺少完整的锁定快照", errNotFound)
	}
	pins := history[i].Pins
	sources := make([]domain.BacklogSource, 0, len(backlogInputKinds))
	for _, kind := range backlogInputKinds {
		i := slices.IndexFunc(pins, func(pin store.BacklogInputPin) bool { return pin.Kind == kind })
		if i < 0 {
			return nil, fmt.Errorf("%w：锁定快照缺少 %s", errNotFound, kind)
		}
		pin := pins[i]
		text, err := s.backlogPinnedSource(scope, pin)
		if err != nil {
			return nil, err
		}
		sources = append(sources, domain.BacklogSource{
			Kind: pin.Kind, Version: pin.Version, Format: pin.Format, Digest: pin.Digest, SourceSeq: pin.SourceSeq, Text: text,
		})
	}
	return sources, nil
}
