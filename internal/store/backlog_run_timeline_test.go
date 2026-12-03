package store

import (
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogRunTimelineProjectsAcceptedFacts(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactBacklogRunRequested, BacklogRunReservation{
			BacklogRunRequest: BacklogRunRequest{ID: "run", ProjectID: "p1", UnitID: "fee", GenerationID: "g", ConfirmationSeq: 9},
			Contract:          &domain.BacklogRunContract{},
		}),
		factOf(t, 2, FactBacklogRunStarted, map[string]string{"id": "run"}),
		factOf(t, 3, FactBacklogRunWorkspace, BacklogRunWorkspaceRecord{
			ID: "run", BacklogRunWorkspace: BacklogRunWorkspace{Digest: "workspace", Generator: "Go rules"},
		}),
		factOf(t, 4, "backlog.run.stage.recorded", map[string]string{"id": "elsewhere", "stage": "tests", "state": "running"}),
		factOf(t, 5, "backlog.run.stage.recorded", map[string]string{"id": "run", "stage": "check", "state": "running"}),
		factOf(t, 6, FactBacklogSourceCheck, BacklogSourceReportRecord{
			ID: "run", BacklogSourceReport: BacklogSourceReport{WorkspaceDigest: "other"},
		}),
		factOf(t, 7, FactBacklogSourceCheck, BacklogSourceReportRecord{
			ID: "run", BacklogSourceReport: BacklogSourceReport{WorkspaceDigest: "workspace", Steps: []BacklogSourceCheck{{Command: "list", Error: "检查失败"}}},
		}),
		factOf(t, 8, FactBacklogRunFinished, BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{ID: "run", Stage: "check", Error: "未通过源码检查"}}),
	}
	facts[1].Actor, facts[1].At = "DA", "2026-12-03T00:00:01Z"
	facts[2].At = "2026-12-03T00:00:02Z"
	facts[4].Actor, facts[4].At = "DA", "2026-12-03T00:00:03Z"
	facts[6].At, facts[7].At = "2026-12-03T00:00:04Z", "2026-12-03T00:00:05Z"
	replay := func(n int) BacklogRunTimeline {
		t.Helper()
		runs, err := ProjectBacklogRuns("p1", "fee", "fee", nil, facts[:n])
		if err != nil || len(runs) != 1 {
			t.Fatalf("执行重放失败：%+v, %v", runs, err)
		}
		return runs[0].Timeline()
	}
	live := replay(6)
	generate, check, tests := live.Steps[1], live.Steps[2], live.Steps[3]
	if live.CurrentStep != "check" || generate.State != "passed" || generate.StartedAt != facts[1].At ||
		generate.FinishedAt != facts[2].At || generate.Agent != "Go rules" || check.State != "running" ||
		check.StartedAt != facts[4].At || check.Actor != "DA" || tests.State != "waiting" {
		t.Fatalf("执行进度不能串轮或采用错误工作区证据：%+v", live)
	}
	done := replay(8)
	check = done.Steps[2]
	if done.CurrentStep != "check" || check.State != "failed" || check.FinishedAt != facts[6].At ||
		check.Error == nil || check.Error.Code != "SOURCE_CHECK_FAILED" || check.Error.Summary != "未通过源码检查" ||
		!slices.ContainsFunc(check.Evidence, func(entry BacklogRunTimelineEvidence) bool { return entry.Kind == "source-check" }) {
		t.Fatalf("失败应保留原检查报告与时间：%+v", done)
	}
}

func TestBacklogRunTimelineDoesNotInventLegacyStageTimes(t *testing.T) {
	run := BacklogRun{Status: "passed", FinishedAt: "2026-12-03T00:01:00Z",
		Result: &BacklogRunExecution{Stage: "ready", Commit: "commit", BinaryDigest: "binary", ImageDigest: "image", PreviewReady: true},
	}
	timeline := run.Timeline()
	commit, build, runtime := timeline.Steps[4], timeline.Steps[5], timeline.Steps[6]
	if timeline.CurrentStep != "" || commit.State != "passed" || build.State != "unknown" || runtime.State != "passed" ||
		commit.StartedAt != "" || commit.FinishedAt != "" || build.FinishedAt != "" || runtime.FinishedAt != run.FinishedAt {
		t.Fatalf("旧版证据可以显示制品，不足以补造构建过程：%+v", timeline)
	}
}

func TestBacklogRunTimelineStopsActiveProjectStepOnWorkflowFailure(t *testing.T) {
	run := BacklogRun{Status: "running"}
	start := factOf(t, 3, "backlog.run.stage.recorded", map[string]string{"id": "run", "stage": "tests", "state": "running"})
	run.Workspace = &BacklogRunWorkspace{Digest: "code"}
	run.SourceCheck = &BacklogSourceReport{Steps: []BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}}
	if err := run.apply(start); err != nil {
		t.Fatal(err)
	}
	run.Result, run.Status = &BacklogRunExecution{Stage: "workflow", Error: "执行器已结束"}, "failed"
	timeline := run.Timeline()
	if timeline.CurrentStep != "workflow" || timeline.Steps[3].State != "unknown" ||
		timeline.Steps[7].Error == nil || timeline.Steps[7].Error.Code != "WORKFLOW_FAILED" {
		t.Fatalf("终态后不可继续显示运行中的步骤：%+v", timeline)
	}
}

func TestBacklogRunTimelinePreservesPassingTestsOnLegacyExecutorFailure(t *testing.T) {
	run := BacklogRun{
		BacklogRunRequest: BacklogRunRequest{ID: "run", AutomaticTestIDs: []string{"AC-001"}, GenerationID: "g", ConfirmationSeq: 1},
		Workspace:         &BacklogRunWorkspace{Digest: "code"}, Status: "running",
		SourceCheck: &BacklogSourceReport{Steps: []BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}},
	}
	report := factOf(t, 8, FactBacklogTestReport, BacklogTestReportRecord{
		ID: "run", BacklogTestReport: BacklogTestReport{GenerationID: "g", ConfirmationSeq: 1, WorkspaceDigest: "code",
			ExecutedAt: "now", TestCodeDigest: "source", LogDigest: "logs", Passed: 2,
			Cases: []BacklogTestCase{{Name: "TestHealth", Status: "passed"}, {TestID: "AC-001", Status: "passed"}}},
	})
	finish := factOf(t, 9, FactBacklogRunFinished, BacklogRunResultRecord{
		BacklogRunExecution: BacklogRunExecution{ID: "run", Stage: "tests", Error: "执行器未接入"},
	})
	for _, fact := range []Fact{report, finish} {
		if err := run.apply(fact); err != nil {
			t.Fatal(err)
		}
	}
	view := run.Timeline()
	if view.CurrentStep != "workflow" || view.Steps[3].State != "passed" || view.Steps[4].State != "waiting" {
		t.Fatalf("执行器故障不能把通过的测试改成失败：%+v", view)
	}
}

func TestBacklogRunTimelineRetainsAcceptedWorkspaceAfterHistoricalReadFailure(t *testing.T) {
	run := BacklogRun{Status: "running"}
	generated := factOf(t, 3, FactBacklogRunWorkspace, BacklogRunWorkspaceRecord{
		ID: "run", BacklogRunWorkspace: BacklogRunWorkspace{Digest: "accepted", Generator: "rules"},
	})
	failed := factOf(t, 4, FactBacklogRunFinished, BacklogRunResultRecord{
		BacklogRunExecution: BacklogRunExecution{ID: "run", Stage: "generate", Error: "读取工作区失败"},
	})
	for _, fact := range []Fact{generated, failed} {
		if err := run.apply(fact); err != nil {
			t.Fatal(err)
		}
	}
	view := run.Timeline()
	workspace := view.Steps[1]
	if view.CurrentStep != "workflow" || workspace.State != "passed" || workspace.Error != nil ||
		!slices.Contains(workspace.Evidence, BacklogRunTimelineEvidence{Kind: "workspace", Value: "accepted"}) {
		t.Fatalf("历史回读失败应保留已核验的生成事实：%+v", view)
	}
}

func TestBacklogVersionCheckpointNeedsBothLedgerProofs(t *testing.T) {
	request := BacklogRunReservation{BacklogRunRequest: BacklogRunRequest{ID: "run", ProjectID: "p", UnitID: "u"},
		Contract: &domain.BacklogRunContract{}}
	reserved := factOf(t, 1, FactBacklogRunRequested, request)
	reserved.Hash = "reservation"
	start := factOf(t, 2, FactBacklogRunStarted, map[string]any{"id": "run", "versionGuarded": true})
	start.Hash = "start"
	proof := factOf(t, 1, FactBacklogRunGuard, AppendProof{Ledger: "u", Seq: 1, Hash: "reservation"})
	runs, err := ProjectBacklogRuns("p", "u", "units", []Fact{proof}, []Fact{reserved, start})
	if err != nil || len(runs) != 1 || runs[0].Status != "queued" {
		t.Fatalf("没有登记账本凭据的启动仍处于排队：%+v，%v", runs, err)
	}
	accepted := factOf(t, 2, FactBacklogRunVersionGuard, AppendProof{Ledger: "u", Seq: 2, Hash: "start"})
	runs, err = ProjectBacklogRuns("p", "u", "units", []Fact{proof, accepted}, []Fact{reserved, start})
	if err != nil || len(runs) != 1 || runs[0].Status != "running" {
		t.Fatalf("有双账本凭据才允许启动：%+v，%v", runs, err)
	}
}
