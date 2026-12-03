package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogCommitTreeBindsManifestAndLockedInputs(t *testing.T) {
	run := backlogCommitRun()
	artifact := backlogCommitTestArtifact()
	first, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact)
	if err != nil {
		t.Fatal(err)
	}
	if first.Number != first.TreeSHA || first.Artifact.CommitID != artifact.CommitID ||
		first.WorkspaceDigest != run.Workspace.Digest || first.SnapshotHash != run.SnapshotHash ||
		len(first.Changes) != len(artifact.Files)+len(run.Inputs) {
		t.Fatalf("提交缺少树、证据或首次清单：%+v", first)
	}
	slices.Reverse(run.Inputs)
	slices.Reverse(artifact.Files)
	replayed, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact)
	if err != nil || replayed.TreeSHA != first.TreeSHA {
		t.Fatalf("同一树应可重放：%+v，%v", replayed, err)
	}
	run.Inputs[0].Digest = testCommitSHA('a')
	modified, err := NewBacklogRunCommit(run, BacklogCommitBaseline{Number: first.Number, Commit: &first}, artifact)
	if err != nil || modified.Number == first.Number || modified.BaseNumber != first.Number || len(modified.Changes) != 1 ||
		modified.Changes[0].Kind != "input" || modified.Changes[0].Change != "modified" {
		t.Fatalf("固定输入变化应产生新树和可追溯的变更：%+v，%v", modified, err)
	}
}

func TestBacklogCommitRejectsMissingTestsAndReferences(t *testing.T) {
	run := backlogCommitRun()
	artifact := backlogCommitTestArtifact()
	run.TestReport.WorkspaceDigest = testCommitSHA('9')
	if _, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact); err == nil {
		t.Fatal("其他工作区的报告不能提交")
	}
	run = backlogCommitRun()
	run.Inputs[0].SourceHash = ""
	if _, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact); err == nil {
		t.Fatal("缺少来源的输入不能进入提交树")
	}
	run = backlogCommitRun()
	artifact.Files[1].Path = artifact.Files[0].Path
	if _, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact); err == nil {
		t.Fatal("重复路径不能进入提交树")
	}
}

func backlogCommitRun() BacklogRun {
	pins := make([]BacklogInputPin, 0, 5)
	for i, kind := range []string{"brd", "prd", "ad", "at", "proto"} {
		pins = append(pins, BacklogInputPin{Kind: kind, Version: "1", Format: "markdown", Digest: testCommitSHA('e'), SourceSeq: i + 1, SourceHash: testCommitSHA('d')})
	}
	return BacklogRun{
		BacklogRunRequest: BacklogRunRequest{ID: "r", ProjectID: "p", UnitID: "u", RegistrySeq: 1, GenerationID: "g", ConfirmationSeq: 12, SnapshotSeq: 11,
			SnapshotHash: testCommitSHA('b'), Inputs: pins, AutomaticTestIDs: []string{"AC-001"}},
		Status: "running", Workspace: &BacklogRunWorkspace{Digest: testCommitSHA('c'), Generator: "rules"},
		SourceCheck: &BacklogSourceReport{WorkspaceDigest: testCommitSHA('c'),
			Steps: []BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}},
		TestReport: &BacklogTestReport{WorkspaceDigest: testCommitSHA('c'), GenerationID: "g", ConfirmationSeq: 12,
			ExecutedAt: "now", TestCodeDigest: testCommitSHA('e'), LogDigest: testCommitSHA('f'), Passed: 1,
			Cases: []BacklogTestCase{{TestID: "AC-001", Status: "passed"}}},
	}
}

func backlogCommitTestArtifact() BacklogCommitArtifact {
	return BacklogCommitArtifact{CommitID: strings.Repeat("1", 40), CodeTreeSHA: strings.Repeat("2", 40),
		BundleDigest: testCommitSHA('3'), Files: []BacklogCommitFile{{Path: "go.mod", Digest: testCommitSHA('4')},
			{Path: "cmd/service/main.go", Digest: testCommitSHA('5')}}}
}

func testCommitSHA(value rune) string { return "sha256:" + strings.Repeat(string(value), 64) }

func TestBacklogCommitFactRequiresFullAndFirstEvidence(t *testing.T) {
	run := backlogCommitRun()
	commit, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, backlogCommitTestArtifact())
	if err != nil {
		t.Fatal(err)
	}
	forged := commit
	forged.Artifact.Files = slices.Clone(forged.Artifact.Files)
	forged.Artifact.Files[0].Digest = testCommitSHA('0')
	for _, tc := range []struct {
		seq     int
		payload BacklogRunCommit
		wantSeq int
	}{
		{20, forged, 0},
		{21, commit, 21},
		{22, forged, 21},
		{23, commit, 21},
	} {
		if err := run.applyCommit(factOf(t, tc.seq, FactBacklogRunCommitted, tc.payload), BacklogCommitBaseline{}); err != nil {
			t.Fatal(err)
		}
		if run.CommitSeq != tc.wantSeq || (tc.wantSeq != 0) != run.StagePassed("commit") {
			t.Fatalf("提交进度和树必须一次落账、幂等重放：%+v", run)
		}
	}
	if digest := run.StageEvidence("commit"); digest != commit.Artifact.BundleDigest {
		t.Fatalf("后续构建须绑定原提交制品：%s", digest)
	}
}

func TestBacklogCommitUnknownLegacyBaselineIsNotAChangeList(t *testing.T) {
	run := backlogCommitRun()
	artifact := backlogCommitTestArtifact()
	legacy := run
	legacy.ID = "legacy"
	legacy.Status = "passed"
	legacy.CommitSeq = 19
	legacy.Result = &BacklogRunExecution{Commit: artifact.BundleDigest}
	base := LatestBacklogRunCommit([]BacklogRun{legacy}, run.RegistrySeq)
	commit, err := NewBacklogRunCommit(run, base, artifact)
	if err != nil {
		t.Fatal(err)
	}
	if commit.BaseNumber != artifact.BundleDigest || commit.ChangeStatus != "unknown" || len(commit.Changes) != 0 {
		t.Fatalf("旧版只有包摘要时无法声称这些文件是新增：%+v", commit)
	}
}

func TestBacklogCommitReplayUsesLatestAcceptedBaseline(t *testing.T) {
	var facts []Fact
	stamp := func(kind string, payload any) {
		t.Helper()
		facts = append(facts, factOf(t, len(facts)+1, kind, payload))
	}
	one, two := backlogCommitRun(), backlogCommitRun()
	two.ID = "r2"
	seed := func(run BacklogRun) {
		t.Helper()
		stamp(FactBacklogRunRequested, BacklogRunReservation{BacklogRunRequest: run.BacklogRunRequest, Contract: &domain.BacklogRunContract{}})
		stamp(FactBacklogRunStarted, map[string]string{"id": run.ID})
		stamp(FactBacklogRunWorkspace, BacklogRunWorkspaceRecord{ID: run.ID, BacklogRunWorkspace: *run.Workspace})
		stamp(FactBacklogSourceCheck, BacklogSourceReportRecord{ID: run.ID, BacklogSourceReport: *run.SourceCheck})
		stamp(FactBacklogTestReport, BacklogTestReportRecord{ID: run.ID, BacklogTestReport: *run.TestReport})
	}
	seed(one)
	seed(two)
	first, err := NewBacklogRunCommit(one, BacklogCommitBaseline{}, backlogCommitTestArtifact())
	if err != nil {
		t.Fatal(err)
	}
	stale, err := NewBacklogRunCommit(two, BacklogCommitBaseline{}, backlogCommitTestArtifact())
	if err != nil {
		t.Fatal(err)
	}
	guarded := func(record BacklogRunCommit) {
		t.Helper()
		record.VersionGuarded = true
		stamp(FactBacklogRunCommitted, record)
		fact := &facts[len(facts)-1]
		fact.Hash = "proof-" + record.ID
		stamp(FactBacklogRunVersionGuard, AppendProof{Ledger: one.UnitID, Seq: fact.Seq, Hash: fact.Hash})
	}
	guarded(first)
	guarded(stale)
	runs, err := ProjectBacklogRuns(one.ProjectID, one.UnitID, one.UnitID, nil, facts)
	if err != nil || len(runs) != 2 || runs[0].CommitEvidence != nil || runs[1].CommitEvidence == nil {
		t.Fatalf("后落链的请求使用过期变更基线：%+v %v", runs, err)
	}
	retry, err := NewBacklogRunCommit(runs[0], LatestBacklogRunCommit(runs, one.RegistrySeq), backlogCommitTestArtifact())
	if err != nil || retry.BaseNumber != first.Number || retry.ChangeStatus != "compared" || len(retry.Changes) != 0 {
		t.Fatalf("重新核对后应按实际相同的树提交：%+v %v", retry, err)
	}
	retry.VersionGuarded = true
	stamp(FactBacklogRunCommitted, retry)
	retried := &facts[len(facts)-1]
	retried.Hash = "retry-proof"
	retrySeq, retryHash := retried.Seq, retried.Hash
	stamp(FactBacklogRunFinished, BacklogRunResultRecord{
		BacklogRunExecution: BacklogRunExecution{ID: two.ID, Stage: "ready", Commit: retry.Artifact.BundleDigest,
			AtomicCommit: retry.Number, PreviewReady: true, ImageDigest: "image"},
		PreviewTarget: "http://local.test",
	})
	runs, err = ProjectBacklogRuns(one.ProjectID, one.UnitID, one.UnitID, nil, facts)
	if err != nil || runs[0].CommitEvidence != nil || runs[0].StagePassed("commit") || runs[0].Result != nil {
		t.Fatalf("只有单元事实没有登记凭据时，提交和通过节点均不可见：%+v %v", runs, err)
	}
	stamp(FactBacklogRunVersionGuard, AppendProof{Ledger: one.UnitID, Seq: retrySeq, Hash: retryHash})
	runs, err = ProjectBacklogRuns(one.ProjectID, one.UnitID, one.UnitID, nil, facts)
	if err != nil || runs[0].CommitSeq != retrySeq || runs[0].CommitEvidence == nil || runs[0].Status != "passed" {
		t.Fatalf("重试的完整提交应作为同一事实接受：%+v %v", runs, err)
	}
}
