package store

import (
	"reflect"
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func newBacklogStageRetryLedger(t *testing.T, stage string, shared bool) *backlogRuntimeRetryLedger {
	t.Helper()
	run := backlogCommitRun()
	run.Environment = "test"
	run.IncludedStoryIDs = []string{"ST-001"}
	run.TaskContract = NewBacklogCodeTask([]string{"AC-001 passes"})
	run.TaskContractVersion = BacklogTaskContractV1
	l := &backlogRuntimeRetryLedger{t: t, run: run, registryLog: "units"}
	if shared {
		l.registryLog = run.UnitID
	}
	request := l.append(FactBacklogRunRequested, BacklogRunReservation{
		BacklogRunRequest: run.BacklogRunRequest, Contract: &domain.BacklogRunContract{
			Stories: []domain.BacklogRunStoryContract{{StoryID: "ST-001", Actions: []string{"register"}}},
		},
	})
	l.prove(FactBacklogRunGuard, request)
	l.append(FactBacklogRunStarted, map[string]string{"id": run.ID})
	failure := BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{
		ID: run.ID, Stage: stage, Error: "fixture failure",
	}}
	for _, step := range []string{"generate", "check", "tests", "commit"} {
		if step == stage {
			break
		}
		switch step {
		case "generate":
			l.append(FactBacklogRunWorkspace, BacklogRunWorkspaceRecord{ID: run.ID, BacklogRunWorkspace: *run.Workspace})
		case "check":
			l.append(FactBacklogSourceCheck, BacklogSourceReportRecord{ID: run.ID, BacklogSourceReport: *run.SourceCheck})
		case "tests":
			l.append(FactBacklogTestReport, BacklogTestReportRecord{ID: run.ID, BacklogTestReport: *run.TestReport})
		case "commit":
			commit, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, backlogCommitTestArtifact())
			if err != nil {
				t.Fatal(err)
			}
			l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunCommitted, commit))
			failure.Commit, failure.AtomicCommit = commit.Artifact.BundleDigest, commit.Number
		}
	}
	l.failure = failure
	l.previous = l.append(FactBacklogRunFinished, failure)
	return l
}

func appendBacklogStageRetry(l *backlogRuntimeRetryLedger, child, stage string, sequence int) Fact {
	return l.append(FactBacklogRunRetry, BacklogRunRetryRecord{
		ID: child, ParentRunID: l.run.ID, PreviousFinishedSeq: sequence, Stage: stage,
	})
}

func TestBacklogStageRetryRetainsVerifiedPrefix(t *testing.T) {
	stages := []string{"generate", "check", "tests", "commit", "build"}
	for i, stage := range stages {
		t.Run(stage, func(t *testing.T) {
			l := newBacklogStageRetryLedger(t, stage, false)
			parent := l.project(l.run.ID)
			plan := parent.RetryPlan()
			if plan == nil || plan.Stage != stage || !slices.Equal(plan.Retained, stages[:i]) {
				t.Fatalf("retry plan = %+v, want stage=%s retained=%v", plan, stage, stages[:i])
			}
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "child", stage, l.previous.Seq))
			child := l.project("child")
			request := parent.BacklogRunRequest
			request.ID = child.ID
			if child.Status != "queued" || child.RetryParentID != parent.ID || child.RetryStage != stage ||
				!reflect.DeepEqual(child.BacklogRunRequest, request) || !reflect.DeepEqual(child.Contract, parent.Contract) ||
				child.Result != nil || child.BuildEvidence != nil || child.PreviewTarget != "" || len(child.Manual) != 0 {
				t.Fatalf("unexpected retry child: %+v", child)
			}
			projectedParent := l.project(parent.ID)
			if projectedParent.Status != parent.Status || projectedParent.FinishedSeq != l.previous.Seq ||
				!reflect.DeepEqual(projectedParent.Result, parent.Result) || projectedParent.RetryRunID != child.ID ||
				projectedParent.RetryPlan() != nil || !reflect.DeepEqual(projectedParent.Timeline(), parent.Timeline()) {
				t.Fatalf("retry changed original failure: %+v", projectedParent)
			}
			if !reflect.DeepEqual(child.Workspace, parent.Workspace) || !reflect.DeepEqual(child.SourceCheck, parent.SourceCheck) ||
				!reflect.DeepEqual(child.TestReport, parent.TestReport) || !reflect.DeepEqual(child.CommitEvidence, parent.CommitEvidence) ||
				child.CommitSeq != parent.CommitSeq {
				t.Fatal("retry did not retain the verified prefix and original commit provenance")
			}
			l.append(FactBacklogRunStarted, map[string]string{"id": child.ID})
			started := l.project(child.ID)
			if started.Status != "running" {
				t.Fatalf("child did not start: %s", started.Status)
			}
			for _, step := range plan.Retained {
				if !reflect.DeepEqual(started.timelineSteps[step], parent.timelineSteps[step]) {
					t.Errorf("start overwrote retained %s timeline", step)
				}
			}
			if stage == "tests" {
				l.append(FactBacklogTestReport, BacklogTestReportRecord{ID: child.ID, BacklogTestReport: *l.run.TestReport})
				tested := l.project(child.ID)
				if !tested.StagePassed("tests") || tested.TestReport == nil || l.project(parent.ID).TestReport != nil {
					t.Fatalf("retained check did not allow a new child test report: %+v", tested)
				}
			}
			if stage == "build" {
				artifact := BacklogBuildArtifact{
					BinaryDigest: testCommitSHA('7'), ImageRef: testCommitSHA('8'),
					ImageDigest: testCommitSHA('8'), LogDigest: testCommitSHA('9'),
				}
				build, err := NewBacklogRunBuild(started, artifact)
				if err != nil || build.ID != child.ID || build.CommitNumber != parent.CommitEvidence.Number {
					t.Fatalf("child cannot build from retained commit: %+v, %v", build, err)
				}
				l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunImageBuilt, build))
				got := l.project(child.ID)
				if got.BuildEvidence == nil || got.BuildEvidence.ID != child.ID || got.CommitEvidence.ID != parent.ID {
					t.Fatalf("child's new build lost source commit provenance: %+v", got)
				}
			}
		})
	}
}

func TestBacklogStageRetryRequiresGuardSequenceAndSingleChild(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "separate ledgers"
		if shared {
			name = "shared ledger"
		}
		t.Run(name, func(t *testing.T) {
			l := newBacklogStageRetryLedger(t, "commit", shared)
			originalSeq := l.previous.Seq
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "wrong-seq", "commit", originalSeq-1))
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "wrong-stage", "tests", originalSeq))
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, l.run.ID, "commit", originalSeq))
			other := l.run.BacklogRunRequest
			other.ID = "active"
			reservation := l.append(FactBacklogRunRequested, BacklogRunReservation{
				BacklogRunRequest: other, Contract: &domain.BacklogRunContract{},
			})
			l.prove(FactBacklogRunGuard, reservation)
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "blocked-queued", "commit", originalSeq))
			l.append(FactBacklogRunStarted, map[string]string{"id": other.ID})
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "blocked-running", "commit", originalSeq))
			l.append(FactBacklogRunFinished, BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{
				ID: other.ID, Stage: "workflow", Error: "ended",
			}})
			retry := appendBacklogStageRetry(l, "child", "commit", originalSeq)
			if got := l.project(l.run.ID); got.RetryRunID != "" {
				t.Fatalf("invalid or unguarded retry linked a child: %s", got.RetryRunID)
			}
			l.prove(FactBacklogRunVersionGuard, retry)
			l.append(FactBacklogRunFinished, BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{
				ID: "child", Stage: "workflow", Error: "ended before dispatch",
			}})
			l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "duplicate", "commit", originalSeq))
			runs, err := ProjectBacklogRuns(l.run.ProjectID, l.run.UnitID, l.registryLog, l.proofs, l.facts)
			if err != nil || len(runs) != 3 || runs[0].ID != "child" || l.project(l.run.ID).RetryRunID != "child" {
				t.Fatalf("guarded replay should create one child: %+v, %v", runs, err)
			}
		})
	}
}

func TestBacklogStageRetryUsesEarliestVerifiedFailure(t *testing.T) {
	l := newBacklogStageRetryLedger(t, "build", false)
	parent := l.project(l.run.ID)
	for _, tc := range []struct {
		name string
		edit func(*BacklogRun)
		want string
	}{
		{"workflow fallback", func(r *BacklogRun) { r.Result.Stage = "workflow" }, "build"},
		{"workflow without a failure reason", func(r *BacklogRun) { r.Result.Stage, r.Result.Error = "workflow", "" }, ""},
		{"wrong workspace digest", func(r *BacklogRun) { r.Workspace.Digest = "unknown" }, "generate"},
		{"foreign check report", func(r *BacklogRun) { r.SourceCheck.WorkspaceDigest = testCommitSHA('a') }, "check"},
		{"foreign test report", func(r *BacklogRun) { r.TestReport.GenerationID = "elsewhere" }, "tests"},
		{"unverified test log", func(r *BacklogRun) { r.TestReport.LogDigest = "unknown" }, "tests"},
		{"legacy commit digest only", func(r *BacklogRun) { r.CommitEvidence = nil }, "commit"},
		{"different result commit", func(r *BacklogRun) { r.Result.Commit = testCommitSHA('a') }, "commit"},
		{"runtime stays in place", func(r *BacklogRun) { r.Result.Stage = "runtime" }, ""},
		{"unknown workflow stage", func(r *BacklogRun) { r.Result.Stage = "legacy-stage" }, ""},
		{"legacy contract", func(r *BacklogRun) { r.TaskContract, r.TaskContractVersion = nil, 0 }, ""},
		{"missing service contract", func(r *BacklogRun) { r.Contract = nil }, ""},
		{"production environment", func(r *BacklogRun) { r.Environment = "prod" }, ""},
		{"passed run", func(r *BacklogRun) { r.Status = "passed" }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := parent
			workspace, check, report, result := *parent.Workspace, *parent.SourceCheck, *parent.TestReport, *parent.Result
			run.Workspace, run.SourceCheck, run.TestReport, run.Result = &workspace, &check, &report, &result
			tc.edit(&run)
			got := run.RetryPlan()
			if tc.want == "" && got != nil || tc.want != "" && (got == nil || got.Stage != tc.want) {
				t.Fatalf("plan = %+v, want stage %q", got, tc.want)
			}
		})
	}
}

func TestBacklogStageRetryCanRecoverAfterDispatchFailureBeforeStart(t *testing.T) {
	l := newBacklogStageRetryLedger(t, "check", false)
	l.prove(FactBacklogRunVersionGuard, appendBacklogStageRetry(l, "interrupted-child", "check", l.previous.Seq))
	failed := l.append(FactBacklogRunFinished, BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{
		ID: "interrupted-child", Stage: "workflow", Error: "启动前工作流失败",
	}})
	child := l.project("interrupted-child")
	plan := child.RetryPlan()
	if child.StartedAt != "" || plan == nil || plan.Stage != "check" || !slices.Equal(plan.Retained, []string{"generate"}) {
		t.Fatalf("启动前失败仍应可从未完成节点重试：%+v，计划 %+v", child, plan)
	}
	l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunRetry, BacklogRunRetryRecord{
		ID: "resumed-child", ParentRunID: child.ID, PreviousFinishedSeq: failed.Seq, Stage: plan.Stage,
	}))
	if resumed := l.project("resumed-child"); resumed.Status != "queued" || resumed.Workspace == nil ||
		resumed.Workspace.Digest != child.Workspace.Digest || resumed.SourceCheck != nil {
		t.Fatalf("重试不应丢失可验证的工作区或跳过检查：%+v", resumed)
	}
}

func TestBacklogStageRetryUnavailableDigestOverride(t *testing.T) {
	for _, tc := range []struct {
		stage   string
		prefix  []string
		digests func(BacklogRun) (exact, other string)
	}{
		{stage: "generate", digests: func(run BacklogRun) (string, string) {
			return run.Workspace.Digest, run.TestReport.LogDigest
		}},
		{stage: "tests", prefix: []string{"generate", "check"}, digests: func(run BacklogRun) (string, string) {
			return run.TestReport.LogDigest, run.TestReport.TestCodeDigest
		}},
		{stage: "commit", prefix: []string{"generate", "check", "tests"}, digests: func(run BacklogRun) (string, string) {
			return run.CommitEvidence.Artifact.BundleDigest, run.CommitEvidence.TreeSHA
		}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			l := newBacklogStageRetryLedger(t, "build", false)
			parent := l.project(l.run.ID)
			digest, other := tc.digests(parent)
			for _, rejected := range []BacklogRunRetryRecord{
				{ID: "unspecified", Stage: tc.stage},
				{ID: "different-digest", Stage: tc.stage, UnavailableDigest: other},
				{ID: "nonretained-stage", Stage: "build", UnavailableDigest: digest},
				{ID: "no-artifact-stage", Stage: "check", UnavailableDigest: parent.Workspace.Digest},
			} {
				rejected.ParentRunID, rejected.PreviousFinishedSeq = parent.ID, parent.FinishedSeq
				l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunRetry, rejected))
			}
			override := l.append(FactBacklogRunRetry, BacklogRunRetryRecord{
				ID: "child", ParentRunID: parent.ID, PreviousFinishedSeq: parent.FinishedSeq,
				Stage: tc.stage, UnavailableDigest: digest,
			})
			if got := l.project(parent.ID); got.RetryRunID != "" {
				t.Fatalf("invalid or unguarded override queued %s", got.RetryRunID)
			}
			l.prove(FactBacklogRunVersionGuard, override)
			child := l.project("child")
			if child.Status != "queued" || child.RetryStage != tc.stage || child.CommitEvidence != nil || child.CommitSeq != 0 ||
				(child.Workspace != nil) != slices.Contains(tc.prefix, "generate") ||
				(child.SourceCheck != nil) != slices.Contains(tc.prefix, "check") ||
				(child.TestReport != nil) != slices.Contains(tc.prefix, "tests") {
				t.Fatalf("child did not retain exactly %v: %+v", tc.prefix, child)
			}
			for _, stage := range backlogRetryPrefix {
				if slices.Contains(tc.prefix, stage) {
					if !reflect.DeepEqual(child.timelineSteps[stage], parent.timelineSteps[stage]) {
						t.Fatalf("retained timeline changed for %s", stage)
					}
				} else if _, exists := child.timelineSteps[stage]; exists {
					t.Fatalf("dropped timeline retained for %s", stage)
				}
			}
			got := l.project(parent.ID)
			if got.RetryRunID != child.ID || !reflect.DeepEqual(got.Result, parent.Result) ||
				!reflect.DeepEqual(got.Timeline(), parent.Timeline()) {
				t.Fatalf("override changed the original run: %+v", got)
			}

			without := newBacklogStageRetryLedger(t, tc.stage, false)
			without.prove(FactBacklogRunVersionGuard, without.append(FactBacklogRunRetry, BacklogRunRetryRecord{
				ID: "no-evidence", ParentRunID: without.run.ID, PreviousFinishedSeq: without.previous.Seq,
				Stage: tc.stage, UnavailableDigest: digest,
			}))
			if got := without.project(without.run.ID); got.RetryRunID != "" {
				t.Fatalf("override was accepted without retained stage evidence: %+v", got)
			}
		})
	}
}
