package store

import (
	"slices"
	"strings"
	"testing"
)

// ISS-06：提交证据里新增的三项都要能被账本接受与重放，且缺失时不会被
// 回填成假值——空就是空，由门禁判 Unknown。
func TestBacklogCommitCarriesCommandAndTestEvidence(t *testing.T) {
	run := backlogCommitRun()
	artifact := backlogCommitTestArtifact()
	artifact.TestLogDigest = run.TestReport.LogDigest
	run.SourceCheck.Commands = []BacklogCommand{
		{Stage: "list", Command: "go list -deps ./...", Outcome: "passed"},
		{Stage: "vet", Command: "go vet ./...", Outcome: "passed"},
		{Stage: "build", Command: "go list ./cmd/service", Outcome: "passed"},
		{Stage: "build", Command: "go build ./cmd/service", Outcome: "passed"},
	}
	run.TestReport.TestCommand, run.TestReport.TestCommandOutcome = "go test -json ./...", "passed"
	run.worktreeEvidence = &backlogWorktreeEvidence{
		ProjectID: run.ProjectID, UnitID: run.UnitID, RunID: run.ID, AttemptID: run.ID, WorkspaceDigest: run.Workspace.Digest,
		DispatchLedger: DispatchLedger("goal"), DispatchID: "dispatch", ClaimSeq: 2, ClaimHash: testCommitSHA('e'), BaseSHA: artifact.CommitID,
	}
	commit, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact)
	if err != nil {
		t.Fatal(err)
	}
	want := append(slices.Clone(run.SourceCheck.Commands), BacklogCommand{Stage: "test", Command: run.TestReport.TestCommand, Outcome: "passed"})
	if !slices.Equal(commit.Artifact.Commands, want) || commit.Artifact.TestLogDigest != run.TestReport.LogDigest ||
		commit.Artifact.WorktreeBaseSHA != artifact.CommitID {
		t.Fatalf("证据没有进入提交事实：%+v", commit.Artifact)
	}

	// 旧账本形状：三项都为空也能构造，而且不会被补成占位值。
	legacy, err := newBacklogRunCommit(run, BacklogCommitBaseline{}, backlogCommitTestArtifact(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Artifact.Commands != nil || legacy.Artifact.TestLogDigest != "" || legacy.Artifact.WorktreeBaseSHA != "" {
		t.Fatalf("缺失的证据不能被补默认值：%+v", legacy.Artifact)
	}
	if got := legacy.Evidence(); got.TestLogDigest != "" || got.WorktreeBaseSHA != "" || len(got.Commands) != 0 ||
		got.Files != len(legacy.Artifact.Files) || got.ChangeStatus != legacy.ChangeStatus {
		t.Fatalf("投影不能给缺失项造值：%+v", got)
	}

	// 有证据时投影如实带出，命令与测试两项与账本一致。
	if got := commit.Evidence(); len(got.Commands) != 5 || got.Commands[4].Stage != "test" ||
		got.TestLogDigest != run.TestReport.LogDigest || got.WorktreeBaseSHA != artifact.CommitID {
		t.Fatalf("投影与账本不一致：%+v", got)
	}
	// 跨尝试不再使用父作业的证据，拒绝提交带入的真实但异源 SHA。
	child := run
	child.ID = "new-attempt"
	artifact.WorktreeBaseSHA = commit.Artifact.WorktreeBaseSHA
	if _, err := NewBacklogRunCommit(child, BacklogCommitBaseline{}, artifact); err == nil {
		t.Fatal("子尝试不能引用父作业的 SHA")
	}
}

func TestBacklogCommitRejectsInconsistentEvidence(t *testing.T) {
	run := backlogCommitRun()
	for name, edit := range map[string]func(*BacklogCommitArtifact){
		"命令缺阶段": func(a *BacklogCommitArtifact) { a.Commands = []BacklogCommand{{Command: "go build"}} },
		"命令缺正文": func(a *BacklogCommitArtifact) { a.Commands = []BacklogCommand{{Stage: "check"}} },
		"命令异源": func(a *BacklogCommitArtifact) {
			a.Commands = []BacklogCommand{{Stage: "test", Command: "go test -run TestOther ./...", Outcome: "passed"}}
		},
		"测试日志来自别的轮":      func(a *BacklogCommitArtifact) { a.TestLogDigest = testCommitSHA('0') },
		"测试日志格式非法":       func(a *BacklogCommitArtifact) { a.TestLogDigest = "sha256:short" },
		"worktree 基线非对象": func(a *BacklogCommitArtifact) { a.WorktreeBaseSHA = "not-a-sha" },
		"worktree 来源缺失":  func(a *BacklogCommitArtifact) { a.WorktreeBaseSHA = strings.Repeat("7", 40) },
	} {
		t.Run(name, func(t *testing.T) {
			artifact := backlogCommitTestArtifact()
			edit(&artifact)
			if _, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact); err == nil {
				t.Fatal("不自洽的证据不能进入提交事实")
			}
		})
	}
}

func TestBacklogReplayKeepsOldCommitWithoutTrustingMismatchedEvidence(t *testing.T) {
	run := backlogCommitRun()
	artifact := backlogCommitTestArtifact()
	artifact.Commands = []BacklogCommand{{Stage: "test", Command: "go test -run TestOther ./..."}}
	artifact.WorktreeBaseSHA = strings.Repeat("7", 40)
	artifact.TestLogDigest = run.TestReport.LogDigest
	base := BacklogCommitBaseline{}
	legacy, err := newBacklogRunCommit(run, base, artifact, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.applyCommit(factOf(t, 20, FactBacklogRunCommitted, legacy), base); err != nil {
		t.Fatal(err)
	}
	if run.CommitSeq != 20 || run.CommitEvidence.Number != legacy.Number || run.CommitEvidence.Artifact.TestLogDigest != artifact.TestLogDigest ||
		len(run.CommitEvidence.Artifact.Commands) != 0 || run.CommitEvidence.Artifact.WorktreeBaseSHA != "" {
		t.Fatalf("历史提交应继续可读，异源命令与 SHA 不应进入投影：%+v", run.CommitEvidence)
	}
}
