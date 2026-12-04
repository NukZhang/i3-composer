package bff

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func (s *Server) retryBacklogRuntime(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	act := ActBacklogRun
	if c.Role.Can(ActBuild) {
		act = ActBuild
	}
	if err := s.requireSignedRole(r, c.Role, act); err != nil {
		return err
	}
	var input struct {
		PreviousFinishedSeq int                `json:"previousFinishedSeq"`
		Opinion             *backlogRunOpinion `json:"opinion"`
	}
	if err := decodeBacklogRunJSON(w, r, &input, 16<<10); err != nil {
		return err
	}
	opinion, err := normalizeBacklogOpinion((*string)(input.Opinion))
	if err != nil {
		return err
	}
	if input.PreviousFinishedSeq < 1 {
		return fmt.Errorf("%w：缺少要重试的启动失败记录", errBadRequest)
	}

	for range 4 {
		scope, run, err := s.loadBacklogRun(r)
		if err != nil {
			return err
		}
		if run.RuntimeRetryFromSeq == input.PreviousFinishedSeq {
			if run.Status == "queued" || run.Status == "running" {
				return s.dispatchBacklogRuntimeRetry(w, r, *run)
			}
			writeJSON(w, http.StatusAccepted, backlogRunForView(*run))
			return nil
		}
		evidence := s.backlogRunEvidence(scope, nil)
		if state := evidence.validity(run); state.Status != store.BacklogInputsCurrent {
			return backlogRunConflict(w, state.Reason)
		}
		if !run.RuntimeRetryable() || run.FinishedSeq != input.PreviousFinishedSeq {
			return backlogRunConflict(w, "启动失败记录已变化，或本轮没有可用于重试的锁定镜像")
		}
		runs, err := scope.runs()
		if err != nil {
			return err
		}
		if active := s.backlogRunEvidence(scope, runs).blockingRun("", 0); active != nil {
			return backlogRunAlreadyActive(w, *active)
		}
		// 同一条失败回执只会产生一个新的 Dapr 实例，实例仍使用原运行及其锁定镜像。
		request := store.BacklogRuntimeRetryRecord{
			ID: run.ID, AttemptID: run.ID + "_runtime_" + strconv.Itoa(run.FinishedSeq),
			PreviousFinishedSeq: run.FinishedSeq, Opinion: opinion,
		}
		_, err = s.Log.Append(r.Context(), run.UnitID, store.FactBacklogRunRuntimeRetry, c.Role.String(), request,
			store.AppendCondition{AfterSeq: len(scope.unitFacts),
				Guard: &store.AppendGuard{Ledger: scope.registryLedger, AfterSeq: len(scope.registryFacts),
					ProofType: store.FactBacklogRunVersionGuard}})
		if err != nil && !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
		// 结果不明或另一请求已接受同一重试时，以回读的事实决定是否派发。
	}
	return backlogRunConflict(w, "账本正在更新，请刷新运行详情后重试")
}

func (s *Server) dispatchBacklogRuntimeRetry(w http.ResponseWriter, r *http.Request, run store.BacklogRun) error {
	scope, current, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if current.RuntimeAttemptID != run.RuntimeAttemptID {
		return backlogRunConflict(w, "启动重试记录已变化，请刷新运行详情")
	}
	if current.Result != nil {
		writeJSON(w, http.StatusAccepted, backlogRunForView(*current))
		return nil
	}
	if state := s.backlogRunEvidence(scope, nil).validity(current); state.Status != store.BacklogInputsCurrent {
		return backlogRunConflict(w, state.Reason)
	}
	if s.StartBacklogRuntimeRetry == nil || run.RuntimeAttemptID == "" {
		return fmt.Errorf("隔离实例工作流暂时不可用")
	}
	in := wf.BacklogRunInput{Ledger: s.Log.Prefix(), ProjectID: run.ProjectID, UnitID: run.UnitID,
		ID: run.ID, RuntimeAttemptID: run.RuntimeAttemptID}
	err = s.StartBacklogRuntimeRetry(r.Context(), wf.BacklogRunWorkflowName(s.wfName()), in)
	if err != nil && !errors.Is(err, dapr.ErrConflict) {
		return err
	}
	writeJSON(w, http.StatusAccepted, backlogRunForView(*current))
	return nil
}
