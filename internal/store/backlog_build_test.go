package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogBuildRequiresAcceptedCommitAndExactPassingTests(t *testing.T) {
	run, artifact := backlogBuildTestRun(t)
	if proof, err := NewBacklogRunBuild(run, artifact); err != nil ||
		proof.CommitNumber != run.CommitEvidence.Number || proof.TestLogDigest != run.TestReport.LogDigest {
		t.Fatalf("镜像证据应绑定通过的同轮代码：%+v %v", proof, err)
	}
	withoutCommit := run
	withoutCommit.CommitEvidence = nil
	foreignReport := *run.TestReport
	foreignReport.WorkspaceDigest = testCommitSHA('a')
	foreign := run
	foreign.TestReport = &foreignReport
	failedReport := *run.TestReport
	failedReport.Failed = 1
	failed := run
	failed.TestReport = &failedReport
	for _, denied := range []BacklogRun{withoutCommit, foreign, failed} {
		if _, err := NewBacklogRunBuild(denied, artifact); err == nil {
			t.Fatal("缺少同轮、同版通过的测试和完整提交时不得接受镜像")
		}
	}
}

func TestBacklogBuildVerifiesFileBytesAgainstCommit(t *testing.T) {
	manifest := BacklogCommitArtifact{Files: []BacklogCommitFile{
		{Path: "go.mod", Digest: artifacts.DigestOf([]byte("module service\n"))},
	}}
	if !manifest.MatchesFiles(map[string]string{"go.mod": "module service\n"}) ||
		manifest.MatchesFiles(map[string]string{"go.mod": "module changed\n"}) ||
		manifest.MatchesFiles(map[string]string{"go.mod": "module service\n", "app.go": "package main"}) {
		t.Fatal("工作区只有与已提交文件清单完全一致时才有构建资格")
	}
}

func backlogBuildTestRun(t *testing.T) (BacklogRun, BacklogBuildArtifact) {
	t.Helper()
	run := backlogCommitRun()
	commit, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, backlogCommitTestArtifact())
	if err != nil {
		t.Fatal(err)
	}
	run.CommitEvidence = &commit
	return run, BacklogBuildArtifact{
		BinaryDigest: testCommitSHA('7'), ImageDigest: testCommitSHA('8'),
		ImageRef: testCommitSHA('8'), LogDigest: testCommitSHA('9'),
	}
}

func TestBacklogBuildRequiresVersionProofBeforeServingTerminal(t *testing.T) {
	run, artifact := backlogBuildTestRun(t)
	run.Workspace.Generator = "rules"
	build, err := NewBacklogRunBuild(run, artifact)
	if err != nil {
		t.Fatal(err)
	}
	var facts []Fact
	put := func(kind string, payload any, hash string) Fact {
		fact := factOf(t, len(facts)+1, kind, payload)
		fact.Hash = hash
		facts = append(facts, fact)
		return fact
	}
	put(FactBacklogRunRequested, BacklogRunReservation{BacklogRunRequest: run.BacklogRunRequest, Contract: &domain.BacklogRunContract{}}, "reservation")
	put(FactBacklogRunStarted, map[string]string{"id": run.ID}, "start")
	put(FactBacklogRunWorkspace, BacklogRunWorkspaceRecord{ID: run.ID, BacklogRunWorkspace: *run.Workspace}, "workspace")
	put(FactBacklogSourceCheck, BacklogSourceReportRecord{ID: run.ID, BacklogSourceReport: *run.SourceCheck}, "check")
	put(FactBacklogTestReport, BacklogTestReportRecord{ID: run.ID, BacklogTestReport: *run.TestReport}, "tests")
	run.CommitEvidence.VersionGuarded = true
	commit := put(FactBacklogRunCommitted, run.CommitEvidence, "commit")
	put(FactBacklogRunVersionGuard, AppendProof{Ledger: run.UnitID, Seq: commit.Seq, Hash: commit.Hash}, "commit-proof")
	image := put(FactBacklogRunImageBuilt, build, "image")
	put(FactBacklogRunFinished, BacklogRunResultRecord{
		BacklogRunExecution: BacklogRunExecution{ID: run.ID, Stage: "ready", Commit: run.CommitEvidence.Artifact.BundleDigest,
			AtomicCommit: run.CommitEvidence.Number, BinaryDigest: artifact.BinaryDigest, BuiltImage: artifact.ImageDigest,
			ImageDigest: artifact.ImageDigest, PreviewReady: true},
		PreviewTarget: "http://local.test",
	}, "result")
	project := func() BacklogRun {
		t.Helper()
		runs, err := ProjectBacklogRuns(run.ProjectID, run.UnitID, run.UnitID, nil, facts)
		if err != nil || len(runs) != 1 {
			t.Fatalf("执行账本重放失败：%+v %v", runs, err)
		}
		return runs[0]
	}
	if got := project(); got.BuildEvidence != nil || got.Result != nil || got.StagePassed("build") {
		t.Fatalf("缺少版本凭据不能显示镜像、构建通过或终态：%+v", got)
	}
	put(FactBacklogRunVersionGuard, AppendProof{Ledger: run.UnitID, Seq: image.Seq, Hash: image.Hash}, "image-proof")
	if got := project(); got.BuildEvidence == nil || got.Result == nil || !got.StagePassed("build") || got.Status != "passed" {
		t.Fatalf("证明完整后应显示本轮镜像与终态：%+v", got)
	}
}
