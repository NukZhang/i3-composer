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
		GenBacklogCode:       func(domain.ServiceSpec) (map[string]string, error) { return files, nil },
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
		got := activities.runBacklogProject(t.Context(), run, nil, report)
		if got.Stage != "check" || got.Error == "" || got.Commit != "" || got.PreviewReady || len(got.PassedTestIDs) != 0 {
			t.Fatalf("检查失败或证据不完整时应停在检查阶段：%+v", got)
		}
	}
}
