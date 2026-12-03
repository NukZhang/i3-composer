package bff

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type backlogRunValidity struct {
	Status        string   `json:"status"`
	Reason        string   `json:"reason,omitempty"`
	ChangedInputs []string `json:"changedInputs,omitempty"`
	Rerun         []string `json:"rerun,omitempty"`
}

type backlogRunEvidence struct {
	registrySeq int
	jobs        []store.BacklogGeneration
	snapshots   []backlogSnapshotSummary
	runs        []store.BacklogRun
}

func (s *Server) backlogRunEvidence(scope backlogScope, runs []store.BacklogRun) backlogRunEvidence {
	if runs == nil {
		runs, _ = scope.runs()
	}
	jobs, _ := scope.generations()
	preflight, _, err := s.evaluateBacklogInputs(scope)
	if err != nil {
		// 输入重放失败时，已有的版本变更证据仍可用，不能从部分输入断言当前。
		preflight.Snapshots = nil
	}
	return backlogRunEvidence{registrySeq: scope.unit.RegistrySeq, jobs: jobs, snapshots: preflight.Snapshots, runs: runs}
}

func (e backlogRunEvidence) validity(run *store.BacklogRun) backlogRunValidity {
	unknown := backlogRunValidity{Status: store.BacklogInputsUnknown, Reason: "判不了是否为当前版本，请核对输入与代码证据"}
	if run.RegistrySeq <= 0 || e.registrySeq <= 0 {
		return unknown
	}
	if run.RegistrySeq != e.registrySeq {
		return changedBacklogRun("单元登记已变化，此处继续展示原执行", nil, "lock-inputs", "generate-backlog", "confirm-backlog", "workspace")
	}
	var latest *store.BacklogGeneration
	var confirmed, backlogChanged bool
	for i := range e.jobs {
		job := &e.jobs[i]
		if job.RegistrySeq != e.registrySeq {
			continue
		}
		if latest == nil {
			latest = job
		}
		if job.Confirmed > run.ConfirmationSeq || (job.ID == run.GenerationID && job.Revision > run.ConfirmationSeq) {
			backlogChanged = true
		}
		if job.ID == run.GenerationID && job.Confirmed == run.ConfirmationSeq && job.ConfirmedDraft != nil &&
			job.SnapshotSeq == run.SnapshotSeq && job.SnapshotHash == run.SnapshotHash {
			confirmed = true
		}
	}
	replacementConfirmed := latest != nil && latest.Confirmed > run.ConfirmationSeq && e.hasCurrentConfirmation(latest)
	var inputsCurrent bool
	for _, snapshot := range e.snapshots {
		if snapshot.Seq != run.SnapshotSeq || snapshot.Hash != run.SnapshotHash {
			continue
		}
		if snapshot.Freshness == store.BacklogInputsChanged {
			first := []string{"lock-inputs", "generate-backlog", "confirm-backlog", "workspace"}
			if replacementConfirmed {
				first = []string{"workspace"}
			}
			return changedBacklogRun("锁定的输入已变化，此处继续展示原执行", snapshot.Changed, first...)
		}
		inputsCurrent = snapshot.Freshness == store.BacklogInputsCurrent
		break
	}
	if backlogChanged {
		first := []string{"confirm-backlog", "workspace"}
		if replacementConfirmed {
			first = []string{"workspace"}
		}
		return changedBacklogRun("Backlog 已有后续版本，此处继续展示原执行", nil, first...)
	}
	for _, newer := range e.runs {
		if newer.ID == run.ID {
			if confirmed && inputsCurrent {
				return backlogRunValidity{Status: store.BacklogInputsCurrent}
			}
			break
		}
		if newer.RegistrySeq != run.RegistrySeq || newer.Environment != run.Environment ||
			newer.Workspace == nil || newer.Workspace.Digest == "" {
			continue
		}
		if run.Workspace == nil || run.Workspace.Digest == "" {
			unknown.Reason = "同一环境已有后续工作区，判不了原执行的代码是否仍为当前版本"
			return unknown
		}
		if newer.Workspace.Digest != run.Workspace.Digest {
			return changedBacklogRun("此环境已有后续代码工作区，此处继续展示原执行", nil)
		}
	}
	return unknown
}

// 只有最新 Backlog 的确认仍绑定当前输入时，才跳过已经完成的上游步骤。
func (e backlogRunEvidence) hasCurrentConfirmation(job *store.BacklogGeneration) bool {
	locked := job.ConfirmedSnapshot
	if job.ConfirmedDraft == nil || job.Revision > job.Confirmed || locked == nil ||
		locked.Seq != job.SnapshotSeq || locked.Hash != job.SnapshotHash {
		return false
	}
	return slices.ContainsFunc(e.snapshots, func(snapshot backlogSnapshotSummary) bool {
		return snapshot.Seq == locked.Seq && snapshot.Hash == locked.Hash && snapshot.Freshness == store.BacklogInputsCurrent
	})
}

func changedBacklogRun(reason string, inputs []string, first ...string) backlogRunValidity {
	return backlogRunValidity{
		Status: store.BacklogInputsChanged, Reason: reason, ChangedInputs: inputs,
		Rerun: append(first, "source-check", "tests", "commit", "build", "runtime", "preview"),
	}
}

type backlogRunView struct {
	store.BacklogRun
	Validity *backlogRunValidity `json:"validity,omitempty"`
}

func (e backlogRunEvidence) view(run store.BacklogRun) backlogRunView {
	view := backlogRunView{BacklogRun: run}
	validity := e.validity(&run)
	view.Validity = &validity
	return view
}

// CheckBacklogRunCurrent 每次进入会生成制品或启动实例的节点前，从该轮自己的账本回读。
func (s *Server) CheckBacklogRunCurrent(ctx context.Context, log *store.Store, run store.BacklogRun) (store.AppendCondition, error) {
	scope, err := loadBacklogScopeFor(ctx, log, run.ProjectID, run.UnitID)
	if errors.Is(err, errNotFound) {
		return store.AppendCondition{}, fmt.Errorf("%w：当前项目已无原 PBC 登记", wf.ErrBacklogRunStale)
	}
	if err != nil {
		return store.AppendCondition{}, err
	}
	runs, err := scope.runs()
	if err != nil {
		return store.AppendCondition{}, err
	}
	for _, current := range runs {
		if current.ID != run.ID {
			continue
		}
		if current.Result != nil || current.RuntimeAttemptID != run.RuntimeAttemptID {
			return store.AppendCondition{}, store.ErrSnapshotChanged
		}
		state := s.backlogRunEvidence(scope, runs).validity(&current)
		switch state.Status {
		case store.BacklogInputsUnknown:
			return store.AppendCondition{}, fmt.Errorf("%w：%s", wf.ErrBacklogRunUnverified, state.Reason)
		case store.BacklogInputsChanged:
			return store.AppendCondition{}, fmt.Errorf("%w：%s", wf.ErrBacklogRunStale, state.Reason)
		}
		return store.AppendCondition{AfterSeq: len(scope.unitFacts),
			Guard: &store.AppendGuard{Ledger: scope.registryLedger, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogRunVersionGuard}}, nil
	}
	return store.AppendCondition{}, fmt.Errorf("%w：判不了当前执行预约", wf.ErrBacklogRunStale)
}
