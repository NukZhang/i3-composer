package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 演示模式（#IL26T1）：已接入可信网关、没有试点授权文件时，四个工作台角色都能从
// 已登记且未归档的项目打开 Goal 会话来演示对话。以下用例把「放开了什么」与
// 「仍然校验什么」分开钉住：放开的是项目名单与角色，保留的是签名会话、网关凭据、
// 主体/角色一致、写入同源与私有转录归属。

func newSessionDemoFixture(t *testing.T, model *agentexec.ChatModel) *Server {
	t.Helper()
	h := newHarness(t)
	s := h.bff
	root := filepath.Join(t.TempDir(), "transcripts")
	configureSessionFixture(t, s, root, "draft-1", model)
	if err := s.EnableAgentSessionDemo(); err != nil {
		t.Fatalf("未配置授权文件时应可启用演示模式：%v", err)
	}
	return s
}

func TestAgentSessionDemoGoalForAllRoles(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "demo reply" })
	s := newSessionDemoFixture(t, model)
	appendTestProject(t, s, "demo-p1", "演示项目一", false)
	appendTestProject(t, s, "demo-arch", "已归档项目", true)

	for i, role := range []Role{RoleBA, RolePA, RoleDA, RoleSA} {
		body := `{"requestId":"goal-` + string(role) + `"}`
		created := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", body, role, role, testSessionPrincipal, testSessionIngress)
		requireSessionResponse(t, created, http.StatusCreated)
		var sess struct {
			ID      string `json:"id"`
			Binding *struct {
				ProjectID  string `json:"projectId"`
				GoalID     string `json:"goalId"`
				DispatchID string `json:"dispatchId"`
			} `json:"binding"`
		}
		if err := json.Unmarshal(created.Body.Bytes(), &sess); err != nil || sess.Binding == nil || sess.Binding.ProjectID != "demo-p1" ||
			sess.Binding.GoalID == "" || sess.Binding.DispatchID == "" {
			t.Fatalf("角色 %s 未能在演示模式创建项目 Goal：%s %v", role, created.Body.String(), err)
		}
		// 同一作者、同一 requestId 的重试复用原会话。
		retry := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", body, role, role, testSessionPrincipal, testSessionIngress)
		requireSessionResponse(t, retry, http.StatusOK)
		if !strings.Contains(retry.Body.String(), sess.ID) {
			t.Fatalf("重试未复用原会话：%s", retry.Body.String())
		}
		if i == 0 {
			// 他人读取仍按私有转录归属拒绝，演示模式不放宽 OwnerDigest。
			other := sessionFixtureRequest(s, http.MethodGet, "/api/sessions/"+sess.ID, "", role, role, "another-author", testSessionIngress)
			requireSessionResponse(t, other, http.StatusForbidden)
			otherEvents := sessionFixtureRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", role, role, "another-author", testSessionIngress)
			requireSessionResponse(t, otherEvents, http.StatusForbidden)
			owner := sessionFixtureRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
			requireSessionResponse(t, owner, http.StatusOK)
		}
	}

	// 已归档与不存在项目按账本如实拒绝，不因放开名单而放行。
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-arch/goals",
		`{"requestId":"archived"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusConflict)
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, "/api/projects/no-such-project/goals",
		`{"requestId":"missing"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusNotFound)

	// 项目列表按演示模式下发可读 Goal 的项目，页面据此显示「项目 Goal」卡片。
	list := sessionFixtureRequest(s, http.MethodGet, "/api/projects?project=demo-p1", "", RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, list, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"goalProjects":["demo-p1"]`) ||
		!strings.Contains(list.Body.String(), `"goalProject":"demo-p1"`) {
		t.Fatalf("演示模式项目列表未标示可读 Goal：%s", list.Body.String())
	}
	archivedOnly := sessionFixtureRequest(s, http.MethodGet, "/api/projects?project=demo-arch", "", RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, archivedOnly, http.StatusOK)
	if strings.Contains(archivedOnly.Body.String(), `"goalProject"`) {
		t.Fatalf("已归档项目不应标示可读 Goal：%s", archivedOnly.Body.String())
	}
}

func TestAgentSessionDemoKeepsGatewayChecks(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "demo reply" })
	s := newSessionDemoFixture(t, model)
	appendTestProject(t, s, "demo-p1", "演示项目一", false)
	body := `{"requestId":"denied"}`

	for _, tt := range []struct {
		name                string
		cookie, ingressRole Role
		principal, key      string
	}{
		{"没有签名会话", "", RoleBA, testSessionPrincipal, testSessionIngress},
		{"没有网关凭据", RoleBA, RoleBA, testSessionPrincipal, ""},
		{"网关凭据不符", RoleBA, RoleBA, testSessionPrincipal, "pretend-gateway-credential-000000"},
		{"没有网关主体", RoleBA, RoleBA, "", testSessionIngress},
		{"角色与网关不一致", RoleBA, RoleDA, testSessionPrincipal, testSessionIngress},
		{"角色与网关不一致（向上）", RoleBA, RoleSA, testSessionPrincipal, testSessionIngress},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", body, tt.cookie, tt.ingressRole, tt.principal, tt.key)
			requireSessionResponse(t, out, http.StatusForbidden)
		})
	}

	// 跨站写入被拒：Origin 与 Host 不同。
	crossSite := httptest.NewRequest(http.MethodPost, "/api/projects/demo-p1/goals", strings.NewReader(body))
	crossSite.Header.Set("Content-Type", "application/json")
	crossSite.Header.Set("Origin", "https://other.test")
	crossSite.Header.Set(sessionKeyHeader, testSessionIngress)
	crossSite.Header.Set(sessionRoleHeader, RoleBA.String())
	crossSite.Header.Set(sessionPrincipalHeader, testSessionPrincipal)
	cookie := httptest.NewRecorder()
	s.Sess.Issue(cookie, RoleBA)
	crossSite.AddCookie(cookie.Result().Cookies()[0])
	denied := httptest.NewRecorder()
	s.Handler().ServeHTTP(denied, crossSite)
	requireSessionResponse(t, denied, http.StatusForbidden)

	// 拒绝请求不落任何会话索引。
	facts, err := s.Log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil || len(facts) != 0 {
		t.Fatalf("拒绝请求写入了会话索引：%d %v", len(facts), err)
	}
}

func TestAgentSessionDemoSchedulerRunsQueuedMessage(t *testing.T) {
	var calls atomic.Int32
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		calls.Add(1)
		return "演示回复：" + messages[len(messages)-1].Content
	})
	s := newSessionDemoFixture(t, model)
	appendTestProject(t, s, "demo-p1", "演示项目一", false)
	startSessionPilot(t, s)

	created := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", `{"requestId":"scheduler"}`,
		RoleDA, RoleDA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, created, http.StatusCreated)
	var sess struct {
		ID      string `json:"id"`
		Binding *struct {
			DispatchID string `json:"dispatchId"`
		} `json:"binding"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sess); err != nil || sess.Binding == nil {
		t.Fatalf("创建 Goal 失败：%s %v", created.Body.String(), err)
	}

	// 会话所有者以另一角色续写：演示模式四角色都能发消息。
	posted := sessionFixtureRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"m1","text":"演示一轮"}`, RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, posted, http.StatusAccepted)

	facts := sessionPilotWaitFacts(t, s.Log, sess.ID, 5)
	if calls.Load() != 1 {
		t.Fatalf("演示模式调度器未执行排队消息：calls=%d", calls.Load())
	}
	types := sessionPilotTypes(facts)
	if types[4] != store.FactSessionAppended {
		t.Fatalf("排队消息未跑到 session.appended：%v", types)
	}
	// 当轮记录实际模型与草稿版本，事后可核对回答来自哪一版提示词。
	var turn store.SessionTurn
	if err := json.Unmarshal(facts[4].Payload, &turn); err != nil || turn.Model != "fixed-fixture-v1" || turn.Revision != "draft-1" {
		t.Fatalf("未记录当轮模型与版本：%+v %v", turn, err)
	}
	events := sessionFixtureRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "",
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, events, http.StatusOK)
	if !strings.Contains(events.Body.String(), "演示回复：演示一轮") {
		t.Fatalf("会话所有者应能读到回复正文：%s", events.Body.String())
	}
}

func TestAgentSessionPilotNotEnteredWhenAuthFileConfigured(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "pilot reply" })
	f := newSessionPilotFixture(t, model)
	s := f.server
	// 已配置授权文件：启用演示模式必须失败，原试点名单照旧生效。
	if err := s.EnableAgentSessionDemo(); err == nil {
		t.Fatal("配置了试点授权文件时不应进入演示模式")
	}
	appendTestProject(t, s, "not-pilot", "未获授权项目", false)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, "/api/projects/not-pilot/goals", `{"requestId":"x"}`), http.StatusForbidden)
	// 授权文件里的项目仍按名单工作。
	sessionPilotGoal(t, s, "pilot-still-works")
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, "/api/projects/"+pilotProjectID+"/goals",
		`{"requestId":"outsider"}`, RoleBA, RoleBA, "outsider", testSessionIngress), http.StatusForbidden)
}

func TestEnableAgentSessionDemoRequiresGateway(t *testing.T) {
	s := newHarness(t).bff
	if err := s.EnableAgentSessionDemo(); err == nil {
		t.Fatal("没有启用可信会话网关时不应进入演示模式")
	}
	if s.AgentSessionDemoEnabled() {
		t.Fatal("拒绝启用后不应残留演示模式状态")
	}
}
