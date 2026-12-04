package bff

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) backlogStageRetryPlan(run store.BacklogRun) (plan *store.BacklogRunRetryPlan, unavailable string, err error) {
	plan = run.RetryPlan()
	if plan == nil || len(plan.Retained) == 0 {
		return plan, "", nil
	}
	unavailableStore := errors.New("暂时无法读取保留的制品，请恢复制品仓库后重试")
	if s.Pipe == nil || s.Pipe.Store == nil {
		return plan, "", unavailableStore
	}
	for i, stage := range plan.Retained {
		var digest string
		var readErr error
		switch stage {
		case "generate":
			digest = run.Workspace.Digest
			_, readErr = s.Pipe.LoadBacklogWorkspace(digest)
		case "tests":
			digest = run.TestReport.LogDigest
			_, readErr = s.Pipe.ReadBacklogTestLog(digest)
		case "commit":
			digest = run.CommitEvidence.Artifact.BundleDigest
			_, readErr = s.Pipe.Store.Get(digest)
		}
		if readErr == nil {
			continue
		}
		resume := &store.BacklogRunRetryPlan{Stage: stage, Retained: plan.Retained[:i]}
		if stage == "commit" && errors.Is(readErr, artifacts.ErrDigestMismatch) {
			// 已发布 Git 包摘要不一致时沿用提交拒绝策略，等待恢复制品仓库。
			return resume, "", errors.New("保留的 Git 提交包摘要不一致，请恢复该制品后重试")
		}
		if errors.Is(readErr, fs.ErrNotExist) {
			// 整个仓库不可达时等恢复。只有能确定某份制品缺失才重跑对应节点。
			if _, rootErr := os.Stat(s.Pipe.Store.Root()); rootErr != nil {
				return plan, "", unavailableStore
			}
		} else if !errors.Is(readErr, artifacts.ErrDigestMismatch) && !errors.Is(readErr, pipeline.ErrBacklogWorkspaceInvalid) {
			return plan, "", unavailableStore
		}
		return resume, digest, nil
	}
	return plan, "", nil
}

func (s *Server) retryBacklogRunStage(w http.ResponseWriter, r *http.Request, c reqCtx) error {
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
		return fmt.Errorf("%w：缺少要重试的失败记录", errBadRequest)
	}
	for range 4 {
		scope, parent, err := s.loadBacklogRun(r)
		if err != nil {
			return err
		}
		if parent.FinishedSeq != input.PreviousFinishedSeq {
			return backlogRunConflict(w, "失败记录已变化，请刷新后重新核对失败节点")
		}
		runs, err := scope.runs()
		if err != nil {
			return err
		}
		if parent.RetryRunID != "" {
			for _, child := range runs {
				if child.ID == parent.RetryRunID && child.RetryParentID == parent.ID {
					if child.Status == "queued" && child.RuntimeAttemptID == "" {
						return s.dispatchBacklogRun(w, r, child)
					}
					writeJSON(w, http.StatusAccepted, backlogRunForView(child))
					return nil
				}
			}
			return backlogRunConflict(w, "判不了已有重试的账本证据，请刷新运行记录")
		}
		evidence := s.backlogRunEvidence(scope, runs)
		if state := evidence.validity(parent); state.Status != store.BacklogInputsCurrent {
			return backlogRunConflict(w, state.Reason)
		}
		plan, unavailable, err := s.backlogStageRetryPlan(*parent)
		if err != nil {
			return backlogRunConflict(w, err.Error())
		}
		if plan == nil {
			return backlogRunConflict(w, "本次失败缺少安全重试所需的证据，请查看诊断并核对输入")
		}
		if active := evidence.blockingRun("", 0); active != nil {
			return backlogRunAlreadyActive(w, *active)
		}
		// 失败回执确定子执行号。重新派发只会找到原预约，保留原执行的诊断。
		sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d", parent.ID, parent.FinishedSeq))
		request := store.BacklogRunRetryRecord{
			ID: s.instanceID(fmt.Sprintf("backlog_retry_%x", sum[:16])), ParentRunID: parent.ID,
			PreviousFinishedSeq: parent.FinishedSeq, Stage: plan.Stage, UnavailableDigest: unavailable, Opinion: opinion,
		}
		_, err = s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogRunRetry, c.Role.String(), request,
			store.AppendCondition{AfterSeq: len(scope.unitFacts),
				Guard: &store.AppendGuard{Ledger: scope.registryLedger, AfterSeq: len(scope.registryFacts),
					ProofType: store.FactBacklogRunVersionGuard}})
		if err != nil && !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
	return backlogRunConflict(w, "账本正在更新，请刷新运行详情后重试")
}
