package wf

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogWorkspaceLedgerWriteCanRetry(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "ledger unavailable", http.StatusBadGateway)
	}))
	t.Cleanup(sidecar.Close)
	log := store.New(dapr.New(sidecar.URL), "state")
	files := map[string]string{"go.mod": "module i3/specservice"}
	activities := &Activities{D: Deps{
		GenBacklogCode:       func(domain.BacklogRunContract) (map[string]string, error) { return files, nil },
		SaveBacklogWorkspace: func(map[string]string) (string, error) { return "workspace-digest", nil },
		LoadBacklogWorkspace: func(string) (map[string]string, error) { return files, nil },
		BacklogCodeVersion:   "generator-version",
	}}
	result, _, err := activities.backlogWorkspace(t.Context(), log, store.BacklogRun{
		BacklogRunRequest: store.BacklogRunRequest{ID: "run-1", UnitID: "fee"},
		Contract:          &domain.BacklogRunContract{},
	})
	if result != nil || !errors.Is(err, errBacklogWorkspaceWrite) {
		t.Fatalf("工作区登记暂时失败应让活动重试：%v, %v", result, err)
	}
}

func TestBacklogCheckFailureStopsBeforeTestsAndCommit(t *testing.T) {
	activities := &Activities{}
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "run-1"}}
	for _, report := range []store.BacklogSourceReport{
		{Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet", Error: "main.go:3: static check"}}},
		{Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet"}}},
	} {
		got := activities.runBacklogProject(t.Context(), run, nil, report, store.BacklogTestReport{})
		if got.Stage != "check" || got.Error == "" || got.Commit != "" || got.PreviewReady || len(got.PassedTestIDs) != 0 {
			t.Fatalf("检查失败或证据不完整时应停在检查阶段：%+v", got)
		}
	}
}

func TestBacklogReportCountsMissingAcceptanceSeparatelyFromManual(t *testing.T) {
	run := store.BacklogRun{
		BacklogRunRequest: store.BacklogRunRequest{ID: "run", GenerationID: "g1", ConfirmationSeq: 10,
			AutomaticTestIDs: []string{"AC-001", "AC-002"}, ManualTestIDs: []string{"AC-003"}},
		Contract: &domain.BacklogRunContract{Spec: domain.ServiceSpec{Scenarios: []domain.SpecScenario{{ID: "AC-001", ExpectedStatus: 400}}}},
	}
	report := store.BacklogTestReport{
		ExecutedAt: "2026-12-03T04:00:00Z", TestCodeDigest: "tests", LogDigest: "log",
		Cases: []store.BacklogTestCase{
			{Package: domain.GoSpecModule + "/internal/httpapi", Name: domain.SpecTestName("AC-001"), Status: "failed", LogLine: 6},
			{Package: domain.GoSpecModule + "/internal/httpapi", Name: "TestHealthEndpoint", Status: "passed"},
		},
	}
	bindBacklogTestReport(&report, run, "workspace")
	if report.Successful() || report.Passed != 1 || report.Failed != 1 || report.NotRun != 1 || report.Manual != 1 ||
		report.Cases[0].TestID != "AC-001" || report.Cases[0].ExpectedHTTP != 400 || report.Cases[2].TestID != "AC-002" ||
		report.GenerationID != "g1" || report.ConfirmationSeq != 10 || report.WorkspaceDigest != "workspace" {
		t.Fatalf("报告应区分测试结果和人工项，并保留锁定版本：%+v", report)
	}
}
