package store

import (
	"context"
	"errors"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

var ErrBacklogWorktreeClaim = errors.New("worktree 领取与本轮 Backlog 执行不一致")

// BacklogWorktreeReceipt 只由本次受信领取产生，通用领取和重放回执没有这项权限。
type BacklogWorktreeReceipt struct {
	claim           DispatchClaimReceipt
	workspaceDigest string
}

// 同轮测试事实保存核验过的关联，重放无需读取私有账本或依赖领取回执的进程内权限。
// 这部分只在账本内使用，运行详情和审计继续从提交证据读取基线 SHA。
type backlogWorktreeEvidence struct {
	ProjectID       string `json:"projectId"`
	UnitID          string `json:"unitId"`
	RunID           string `json:"runId"`
	AttemptID       string `json:"attemptId"`
	WorkspaceDigest string `json:"workspaceDigest"`
	DispatchLedger  string `json:"dispatchLedger"`
	DispatchID      string `json:"dispatchId"`
	ClaimSeq        int    `json:"claimSeq"`
	ClaimHash       string `json:"claimHash"`
	BaseSHA         string `json:"baseSha"`
}

func (e backlogWorktreeEvidence) matches(run BacklogRun) bool {
	return run.Workspace != nil && run.RuntimeAttemptID == "" && !run.testsInherited &&
		e.ProjectID == run.ProjectID && e.UnitID == run.UnitID && e.RunID == run.ID && e.AttemptID == run.ID &&
		e.WorkspaceDigest == run.Workspace.Digest && strings.HasPrefix(e.DispatchLedger, dispatchLedgerPrefix) &&
		e.DispatchID != "" && e.ClaimSeq > 0 && backlogCommitDigest.MatchString(e.ClaimHash) &&
		backlogGitObjectID.MatchString(e.BaseSHA) && strings.Trim(e.BaseSHA, "0") != ""
}

// ClaimBacklogWorktree 先核对工作身份，再使用私有领取的 CAS 决定是否放行。
func (s *Store) ClaimBacklogWorktree(ctx context.Context, run BacklogRun, scope DispatchScope, claim domain.DispatchClaim) (BacklogWorktreeReceipt, error) {
	if run.Status != "running" || run.Workspace == nil || run.RuntimeAttemptID != "" || run.testsInherited ||
		scope.ProjectID != run.ProjectID || claim.JobID != run.ID || !backlogGitObjectID.MatchString(claim.BaseSHA) {
		return BacklogWorktreeReceipt{}, ErrBacklogWorktreeClaim
	}
	if err := s.authorizeDispatch(ctx, scope); err != nil {
		return BacklogWorktreeReceipt{}, err
	}
	view, _, err := s.loadDispatches(ctx, scope)
	if err != nil {
		return BacklogWorktreeReceipt{}, err
	}
	if record := view.byID[claim.DispatchID]; record == nil || record.UnitID != run.UnitID {
		return BacklogWorktreeReceipt{}, ErrBacklogWorktreeClaim
	}
	receipt, err := s.ClaimDispatch(ctx, scope, claim)
	if err != nil {
		return BacklogWorktreeReceipt{}, err
	}
	if !receipt.Acquired {
		return BacklogWorktreeReceipt{}, ErrBacklogWorktreeClaim
	}
	return BacklogWorktreeReceipt{claim: receipt, workspaceDigest: run.Workspace.Digest}, nil
}

func (s *Store) backlogWorktreeEvidence(ctx context.Context, run BacklogRun, receipt BacklogWorktreeReceipt) (*backlogWorktreeEvidence, error) {
	authority := receipt.claim.authority
	if authority == nil || authority.ledgerPrefix != s.prefix || run.Status != "running" || run.Workspace == nil ||
		run.Workspace.Digest != receipt.workspaceDigest || run.RuntimeAttemptID != "" || run.testsInherited || authority.scope.ProjectID != run.ProjectID {
		return nil, ErrBacklogWorktreeClaim
	}
	if err := s.authorizeDispatch(ctx, authority.scope); err != nil {
		return nil, err
	}
	view, _, err := s.loadDispatches(ctx, authority.scope)
	if err != nil {
		return nil, err
	}
	record := view.byID[authority.dispatchID]
	if record == nil || record.Claim == nil || record.UnitID != run.UnitID ||
		record.claimFact.Hash != authority.claimHash || record.Claim.JobID != run.ID {
		return nil, ErrBacklogWorktreeClaim
	}
	evidence := &backlogWorktreeEvidence{
		ProjectID: run.ProjectID, UnitID: run.UnitID, RunID: run.ID, AttemptID: run.ID,
		WorkspaceDigest: run.Workspace.Digest, DispatchLedger: DispatchLedger(authority.scope.GoalID), DispatchID: record.ID,
		ClaimSeq: record.claimFact.Seq, ClaimHash: record.claimFact.Hash, BaseSHA: record.Claim.BaseSHA,
	}
	if !evidence.matches(run) {
		return nil, ErrBacklogWorktreeClaim
	}
	return evidence, nil
}

// AppendBacklogTestReport 把同轮测试和经受信领取证明的实际基线一次落账。
func (s *Store) AppendBacklogTestReport(ctx context.Context, run BacklogRun, report BacklogTestReport, seq int, receipt *BacklogWorktreeReceipt) (Fact, error) {
	entry := BacklogTestReportRecord{ID: run.ID, BacklogTestReport: report}
	if receipt != nil {
		if run.Workspace == nil || report.WorkspaceDigest != run.Workspace.Digest || report.GenerationID != run.GenerationID ||
			report.ConfirmationSeq != run.ConfirmationSeq || report.TestCommand == "" || !backlogCommitDigest.MatchString(report.LogDigest) {
			return Fact{}, ErrBacklogWorktreeClaim
		}
		var err error
		entry.Worktree, err = s.backlogWorktreeEvidence(ctx, run, *receipt)
		if err != nil {
			return Fact{}, err
		}
	}
	return s.AppendOp(ctx, run.UnitID, run.ID+"/test-report/"+report.WorkspaceDigest, FactBacklogTestReport, "DA", entry,
		AppendCondition{AfterSeq: seq})
}
