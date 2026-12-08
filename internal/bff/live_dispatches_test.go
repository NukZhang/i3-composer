package bff

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestLiveDispatchScope(t *testing.T) {
	model := newSessionDraftModel(t, func(*http.Request, []draftMessage) string { return "synthetic draft" })
	f := newSessionPilotFixture(t, model)
	s := f.server
	ctx := t.Context()
	session := sessionPilotGoal(t, s, "live-dispatch")
	binding := session.Binding
	scope := store.DispatchScope{
		ProjectID: binding.ProjectID, GoalID: binding.GoalID, CoordinatorDispatchID: binding.DispatchID,
		CoordinatorSessionID: session.ID, OwnerDigest: artifacts.DigestOf([]byte(testSessionPrincipal)),
	}
	// 授权项目和登记单元必须同时吻合，单元 ID 不能把其他项目的作业带进来。
	for _, unit := range []store.Unit{
		{ID: "live-unit", Name: "当前项目的单元", Proj: pilotProjectID},
		{ID: "other-unit", Name: "其他项目的单元", Proj: "other-project"},
	} {
		if _, err := f.log.AppendShared(ctx, unitsLog, store.FactUnitCreated, "seed", unit); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.log.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]string{
		"id": "other-project", "name": "其他项目",
	}); err != nil {
		t.Fatal(err)
	}

	requestDispatch := func(id, unit string, claim bool) {
		t.Helper()
		if _, err := f.log.RequestDispatch(ctx, scope, domain.DispatchRequest{
			ID: id, UnitID: unit, GoalID: scope.GoalID, Stage: "build", AgentID: "worker",
			SessionID: "private-worker-session-" + id,
		}); err != nil {
			t.Fatal(err)
		}
		if !claim {
			return
		}
		receipt, err := f.log.ClaimDispatch(ctx, scope, domain.DispatchClaim{
			DispatchID: id, JobID: "private-job-" + id, WorktreeID: "private-tree-" + id, BaseSHA: strings.Repeat("a", 40),
		})
		if err != nil || !receipt.Acquired {
			t.Fatalf("领取回执：%+v，错误：%v", receipt, err)
		}
		if _, err := f.log.UpdateDispatch(ctx, receipt, domain.DispatchUpdate{
			OperationID: "started", State: domain.DispatchRunning,
		}); err != nil {
			t.Fatal(err)
		}
	}
	requestDispatch("dispatch-current", "live-unit", true)
	requestDispatch("dispatch-other-unit", "other-unit", true)
	requestDispatch("dispatch-queued", "live-unit", false)
	requestDispatch("dispatch-terminal", "live-unit", true)
	if _, err := f.log.CancelDispatch(ctx, scope, "dispatch-terminal", "finish", "合成终态"); err != nil {
		t.Fatal(err)
	}
	ledger := store.DispatchLedger(scope.GoalID)
	before, err := f.log.Load(ctx, ledger)
	if err != nil {
		t.Fatal(err)
	}

	query := "/api/live?project=" + pilotProjectID
	otherScope := "/api/live?project=other-project"
	for _, tc := range []struct {
		name, path, principal, key string
		role, gatewayRole          Role
		status                     int
		wantJob                    bool
	}{
		{"会话所有者", query, testSessionPrincipal, testSessionIngress, RoleBA, RoleBA, 200, true},
		{"同主体有审计权限", query, testSessionPrincipal, testSessionIngress, RoleDA, RoleDA, 200, true},
		{"缺少可信凭据", query, testSessionPrincipal, "", RoleBA, RoleBA, 200, false},
		{"匿名", query, testSessionPrincipal, testSessionIngress, "", RoleBA, 403, false},
		{"签名角色不匹配", query, testSessionPrincipal, testSessionIngress, RoleBA, RolePA, 200, false},
		{"同项目另一作者", query, "author-2", testSessionIngress, RoleBA, RoleBA, 200, false},
		{"同项目其他审计主体", query, "auditor", testSessionIngress, RoleDA, RoleDA, 200, false},
		{"不同项目", otherScope, testSessionPrincipal, testSessionIngress, RoleBA, RoleBA, 200, false},
		{"多项目参数", query + "&project=other-project", testSessionPrincipal, testSessionIngress, RoleBA, RoleBA, 200, false},
		{"未指定项目", "/api/live", testSessionPrincipal, testSessionIngress, RoleBA, RoleBA, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := sessionFixtureRequest(s, http.MethodGet, tc.path, "", tc.role, tc.gatewayRole, tc.principal, tc.key)
			requireSessionResponse(t, response, tc.status)
			raw := response.Body.String()
			for _, private := range []string{"private-worker-session", "private-job-", "private-tree-", "ownerDigest",
				"dispatch-other-unit", "dispatch-queued", "dispatch-terminal", binding.GoalID, binding.DispatchID, strings.Repeat("a", 40)} {
				if strings.Contains(raw, private) {
					t.Fatalf("私有字段 %q 出现在投影：%s", private, raw)
				}
			}
			if !tc.wantJob {
				if strings.Contains(raw, "dispatch-current") || strings.Contains(raw, session.ID) || strings.Contains(raw, "conversationHref") {
					t.Fatalf("不匹配的范围读到作业或会话：%s", raw)
				}
				return
			}
			var result liveView
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Jobs) != 1 {
				t.Fatalf("预期一个活跃作业：%s", raw)
			}
			job := result.Jobs[0]
			expected := "/conversation?" + url.Values{"project": {pilotProjectID}, "session": {session.ID}}.Encode()
			if job.ID != "dispatch-current" || job.UnitID != "live-unit" || job.ProjectID != pilotProjectID ||
				job.ConversationHref != expected || job.Href != "" || response.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("作业没有准确定位到协调会话：%s", raw)
			}
		})
	}

	sessionPath := "/api/sessions/" + session.ID
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, sessionPath+"?project="+pilotProjectID, ""), 200)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, sessionPath+"?project=other-project", ""), 403)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, sessionPath, ""), 200)

	// 会话草稿版本变化后仍可读取获准的历史。继续操作入口只给现行版本。
	configureSessionFixture(t, s, f.root, "draft-2", model)
	if err := s.ConfigureAgentSessionProject(f.config); err != nil {
		t.Fatal(err)
	}
	expired := sessionAuthor(s, http.MethodGet, query, "")
	requireSessionResponse(t, expired, 200)
	if strings.Contains(expired.Body.String(), session.ID) || strings.Contains(expired.Body.String(), "dispatch-current") {
		t.Fatalf("过期会话含作业链接：%s", expired.Body.String())
	}
	after, err := f.log.Load(ctx, ledger)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("读取推进了作业账本：%v", err)
	}
}
