package bff

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestDispatchFactsStayPrivate(t *testing.T) {
	model := newSessionDraftModel(t, func(*http.Request, []draftMessage) string { return "synthetic draft" })
	fixture := newSessionPilotFixture(t, model)
	session := sessionPilotGoal(t, fixture.server, "dispatch-privacy")
	scope := store.DispatchScope{
		ProjectID: session.Binding.ProjectID, GoalID: session.Binding.GoalID,
		CoordinatorDispatchID: session.Binding.DispatchID, CoordinatorSessionID: session.ID,
		OwnerDigest: artifacts.DigestOf([]byte("author-1")),
	}
	ledger := store.DispatchLedger(scope.GoalID)
	updates := make(chan string, 4)
	fixture.server.subs[updates] = struct{}{}
	if _, err := fixture.log.RequestDispatch(t.Context(), scope, domain.DispatchRequest{
		ID: "worker", GoalID: scope.GoalID, Stage: "build", AgentID: "x-dev", SessionID: "worker-session",
	}); err != nil {
		t.Fatal(err)
	}
	receipt, err := fixture.log.ClaimDispatch(t.Context(), scope, domain.DispatchClaim{
		DispatchID: "worker", JobID: "job", WorktreeID: "worktree", BaseSHA: strings.Repeat("a", 40),
	})
	if err != nil || !receipt.Acquired {
		t.Fatalf("领取回执：%+v，错误：%v", receipt, err)
	}
	for _, path := range []string{
		"/api/facts?pbc=" + url.QueryEscape(ledger),
		"/api/units/" + url.PathEscape(ledger) + "/trace",
	} {
		response := sessionAuthor(fixture.server, http.MethodGet, path, "")
		requireSessionResponse(t, response, http.StatusForbidden)
		if strings.Contains(response.Body.String(), "worktree") {
			t.Fatalf("私有作业资料出现在响应中：%s", response.Body.String())
		}
	}
	fixture.server.NotifyChange("fee")
	select {
	case got := <-updates:
		if !strings.Contains(got, `"pbc":"fee"`) || len(updates) != 0 {
			t.Fatalf("SSE 收到私有作业的事实变化：%s", got)
		}
	default:
		t.Fatal("SSE 未收到公共账本的变化")
	}
}
