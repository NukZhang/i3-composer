package store

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogWorktreeClaimBindsProjectUnitJobAndAttempt(t *testing.T) {
	ctx := t.Context()
	log, actualHead := dispatchAcceptanceStore(t)
	scope := createDispatchScope(t, log)
	run := backlogCommitRun()
	run.ProjectID = scope.ProjectID
	request := domain.DispatchRequest{ID: "verify", UnitID: run.UnitID, GoalID: scope.GoalID,
		Stage: "verify", AgentID: "x-qa", SessionID: "test-worker"}
	if _, err := log.RequestDispatch(ctx, scope, request); err != nil {
		t.Fatal(err)
	}
	claim := domain.DispatchClaim{DispatchID: request.ID, JobID: run.ID, WorktreeID: "owned-worktree", BaseSHA: actualHead}
	for name, alter := range map[string]func(*BacklogRun){
		"project": func(r *BacklogRun) { r.ProjectID = "other" },
		"unit":    func(r *BacklogRun) { r.UnitID = "other" },
		"job":     func(r *BacklogRun) { r.ID = "other-job" },
		"retry":   func(r *BacklogRun) { r.RuntimeAttemptID = "other-attempt" },
	} {
		t.Run(name, func(t *testing.T) {
			wrong := run
			alter(&wrong)
			if _, err := log.ClaimBacklogWorktree(ctx, wrong, scope, claim); !errors.Is(err, ErrBacklogWorktreeClaim) {
				t.Fatalf("错配领取应被拒绝：%v", err)
			}
		})
	}
	unauthorized := scope
	unauthorized.OwnerDigest = testCommitSHA('0')
	if _, err := log.ClaimBacklogWorktree(ctx, run, unauthorized, claim); !errors.Is(err, ErrDispatchForbidden) {
		t.Fatalf("错误主体应被拒绝：%v", err)
	}
	facts, err := log.Load(ctx, DispatchLedger(scope.GoalID))
	if err != nil || len(facts) != 1 {
		t.Fatalf("被拒时不能写入领取事实：%+v, %v", facts, err)
	}
	receipt, err := log.ClaimBacklogWorktree(ctx, run, scope, claim)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.ClaimBacklogWorktree(ctx, run, scope, claim); !errors.Is(err, ErrBacklogWorktreeClaim) {
		t.Fatalf("重放同一领取不能再次放行：%v", err)
	}
	run.TestReport.TestCommand, run.TestReport.TestCommandOutcome = "go test -json ./...", "passed"
	other := run
	other.Workspace = &BacklogRunWorkspace{Digest: testCommitSHA('0'), Generator: run.Workspace.Generator}
	wrongReport := *run.TestReport
	wrongReport.WorkspaceDigest = other.Workspace.Digest
	if _, err := log.AppendBacklogTestReport(ctx, other, wrongReport, 0, &receipt); !errors.Is(err, ErrBacklogWorktreeClaim) {
		t.Fatalf("不能在其他工作区使用回执：%v", err)
	}
	other = run
	other.ID = "other-job"
	if _, err := log.AppendBacklogTestReport(ctx, other, *run.TestReport, 0, &receipt); !errors.Is(err, ErrBacklogWorktreeClaim) {
		t.Fatalf("不能在同工作区的其他作业使用回执：%v", err)
	}
	fact, err := log.AppendBacklogTestReport(ctx, run, *run.TestReport, 0, &receipt)
	if err != nil {
		t.Fatal(err)
	}
	var recorded BacklogTestReportRecord
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil || recorded.Worktree == nil ||
		!recorded.Worktree.matches(run) || recorded.Worktree.BaseSHA != actualHead ||
		recorded.Worktree.ClaimHash != receipt.claim.Fact.Hash || recorded.Worktree.ClaimSeq != receipt.claim.Fact.Seq {
		t.Fatalf("测试事实应留有可重放的私有领取关联：%+v, %v", recorded.Worktree, err)
	}
}
