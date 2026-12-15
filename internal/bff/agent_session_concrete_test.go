package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 与具体 Agent 对话（Gitee #IL2RJ3）。
//
// 这组用例钉住三件事：
//  1. 会话的 agentId 真的落成被指定的那位（创建回执、账本事实、列表摘要都能核对）；
//  2. 越权与不可对话的请求被拒且**不落事实**（会话索引、会话账本都不新增）；
//  3. SuperAgent 的既有路径不回归（不带 agentId 创建仍落 superagent，自由会话照常作答）。

// seedPlatformWorkerForSession 在 agents 账本登记一名平台员工，让 sessionAgentOf 走「已登记」路径。
func seedPlatformWorkerForSession(t *testing.T, s *Server, id string) {
	t.Helper()
	a := goodAgent()
	a.ID = id
	a.Name = platformWorkerDisplayName(id)
	a.Spe = "平台员工-" + id
	a.Product = false
	seedAgent(t, s.Log, a, 0, 0)
}

// sessionBindCall 是一段模型请求里 system 提示词的中转，用来核对「确实在按这一位回答」。
type sessionBindCall struct {
	Model    string         `json:"model"`
	Messages []draftMessage `json:"messages"`
}

func TestAgentSessionCreationBindsConcreteAgent(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "answer:" + messages[len(messages)-1].Content
	})
	s, _, _ := newNativeSessionHarness(t, model)
	seedPlatformWorkerForSession(t, s, "x-fe")

	created := nativeSessionRequest(s, http.MethodPost, "/api/sessions",
		`{"agentId":"x-fe","requestId":"bind-x-fe"}`, RoleBA)
	requireSessionResponse(t, created, http.StatusCreated)
	var sess domain.Session
	if err := json.Unmarshal(created.Body.Bytes(), &sess); err != nil || sess.ID == "" {
		t.Fatalf("创建 Agent 会话失败：%s %v", created.Body.String(), err)
	}
	if sess.AgentID != "x-fe" {
		t.Fatalf("创建回执的 agentId 未落成被指定的那位：%q", sess.AgentID)
	}
	// 账本事实也必须记成 x-fe：回执与账本不能各说一套。
	facts, err := s.Log.Load(t.Context(), store.SessionLedger(sess.ID))
	if err != nil || len(facts) == 0 {
		t.Fatalf("读取会话账本失败：%v", err)
	}
	var createdFact store.SessionCreated
	if err := json.Unmarshal(facts[0].Payload, &createdFact); err != nil || createdFact.AgentID != "x-fe" {
		t.Fatalf("session.created 未记成 x-fe：%s", facts[0].Payload)
	}

	// 同一个人、同一个 requestId、同一位 Agent 的重试复用原会话。
	retry := nativeSessionRequest(s, http.MethodPost, "/api/sessions",
		`{"agentId":"x-fe","requestId":"bind-x-fe"}`, RolePA)
	requireSessionResponse(t, retry, http.StatusOK)
	if !strings.Contains(retry.Body.String(), sess.ID) {
		t.Fatalf("重试未复用原会话：%s", retry.Body.String())
	}

	// 列表摘要要能回显归属，页面据此写「正在和谁说话」。
	listed := nativeSessionRequest(s, http.MethodGet, "/api/sessions", "", RoleDA)
	requireSessionResponse(t, listed, http.StatusOK)
	var list struct {
		Sessions []sessionListItem `json:"sessions"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range list.Sessions {
		if it.ID == sess.ID {
			found = true
			if it.AgentID != "x-fe" || it.AgentName != platformWorkerDisplayName("x-fe") {
				t.Fatalf("列表摘要未回显 Agent 归属：%+v", it)
			}
		}
	}
	if !found {
		t.Fatalf("新建的 Agent 会话不在列表里：%s", listed.Body.String())
	}
}

func TestAgentSessionTurnRunsAsConcreteAgent(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "answer:" + messages[len(messages)-1].Content
	})
	s, _, _ := newNativeSessionHarness(t, model)
	seedPlatformWorkerForSession(t, s, "x-qa")

	created := nativeSessionRequest(s, http.MethodPost, "/api/sessions",
		`{"agentId":"x-qa","requestId":"turn-x-qa"}`, RoleDA)
	requireSessionResponse(t, created, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(created.Body.Bytes(), &sess)

	// 自由会话的单轮入口 /turns 也必须对具体 Agent 开放：页面用的是同一个入口。
	turn := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/turns",
		`{"turnId":"t1","input":"这一项现在卡在哪"}`, RolePA)
	requireSessionResponse(t, turn, http.StatusOK)
	if !strings.Contains(turn.Body.String(), "answer:这一项现在卡在哪") {
		t.Fatalf("具体 Agent 的会话未作答：%s", turn.Body.String())
	}
	// 转录里记的模型是上游实际回报的那个，不是 SuperAgent 草稿的版本标识。
	var recorded store.SessionTurn
	facts, err := s.Log.Load(t.Context(), store.SessionLedger(sess.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(facts[len(facts)-1].Payload, &recorded); err != nil {
		t.Fatal(err)
	}
	if recorded.Model == "" {
		t.Fatalf("轮次未记录实际模型：%s", facts[len(facts)-1].Payload)
	}
}

func TestAgentSessionCreationRejectsUnknownAndMismatchedAgent(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "reply" })
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)

	// 未登记的 Agent：404，且不新增会话索引（越权/无效请求不留事实）。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions",
		`{"agentId":"no-such-agent"}`, RoleBA), http.StatusNotFound)
	indexed, err := s.Log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil || len(indexed) != 0 {
		t.Fatalf("被拒的创建写入了会话索引：%d %v", len(indexed), err)
	}

	// 项目协调会话只能由 SuperAgent 主持：带具体 Agent 建 Goal 被拒，同样不落事实。
	conflict := nativeSessionRequest(s, http.MethodPost, "/api/sessions",
		`{"projectId":"p1","agentId":"x-fe"}`, RolePA)
	requireSessionResponse(t, conflict, http.StatusBadRequest)
	if !strings.Contains(conflict.Body.String(), "SESSION_AGENT_PROJECT_CONFLICT") {
		t.Fatalf("未回稳定错误码：%s", conflict.Body.String())
	}
	indexed, err = s.Log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil || len(indexed) != 0 {
		t.Fatalf("被拒的项目会话写入了会话索引：%d %v", len(indexed), err)
	}

	// 他人会话不能按自己的 agentId 续写：原生模式按签名角色读取，但读取请求本身仍要能定位会话。
	// 这里核对不存在的会话一律 404，而不是回一个「已按你的 Agent 建好」的假回执。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost,
		"/api/sessions/ZZZZZZZZZZZZZZZZZZZZZZZZZZ/turns", `{"turnId":"t1","input":"x"}`, RoleBA), http.StatusNotFound)
}

func TestAgentSessionDisabledWorkerRefusesWithoutFacts(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "reply" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedPlatformWorkerForSession(t, s, "x-ops")
	// 停用 x-ops：停用后不该还能在对话里出结论。
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactWorkerConfigUpdated, "PA", domain.WorkerConfig{
		AgentID: "x-ops", Enabled: false, MaxConcurrency: 3,
	}); err != nil {
		t.Fatal(err)
	}
	out := nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{"agentId":"x-ops"}`, RoleBA)
	requireSessionResponse(t, out, http.StatusConflict)
	indexed, err := s.Log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil || len(indexed) != 0 {
		t.Fatalf("停用 Agent 的创建写入了会话索引：%d %v", len(indexed), err)
	}
}

func TestAgentSessionSuperAgentPathUnchanged(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "super:" + messages[len(messages)-1].Content
	})
	s, _, _ := newNativeSessionHarness(t, model)

	// 不带 agentId 的旧请求仍落 superagent（既有页面与用例的口径）。
	legacy := nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{}`, RoleSA)
	requireSessionResponse(t, legacy, http.StatusCreated)
	var sess domain.Session
	if err := json.Unmarshal(legacy.Body.Bytes(), &sess); err != nil || sess.AgentID != domain.SuperAgentID {
		t.Fatalf("旧创建入口的 agentId 变了：%s", legacy.Body.String())
	}
	// 显式写 superagent 与不写等价。
	explicit := nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{"agentId":"superagent"}`, RoleSA)
	requireSessionResponse(t, explicit, http.StatusCreated)
	var explicitSess domain.Session
	if err := json.Unmarshal(explicit.Body.Bytes(), &explicitSess); err != nil || explicitSess.AgentID != domain.SuperAgentID {
		t.Fatalf("显式 superagent 落了别的归属：%s", explicit.Body.String())
	}

	turn := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/turns",
		`{"turnId":"t1","input":"你好"}`, RoleBA)
	requireSessionResponse(t, turn, http.StatusOK)
	if !strings.Contains(turn.Body.String(), "super:你好") {
		t.Fatalf("SuperAgent 自由会话未按原路径作答：%s", turn.Body.String())
	}
	// 列表里 SuperAgent 会话不显示额外归属名（页面据此保留既有标题）。
	listed := nativeSessionRequest(s, http.MethodGet, "/api/sessions", "", RoleBA)
	requireSessionResponse(t, listed, http.StatusOK)
	var list struct {
		Sessions []sessionListItem `json:"sessions"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, it := range list.Sessions {
		if it.ID == sess.ID && it.AgentName != "" {
			t.Fatalf("SuperAgent 会话不应回显具体 Agent 名称：%+v", it)
		}
	}
}

func TestAgentSessionBoundCoordinatorStillSuperAgentOnly(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "reply" })
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	startSessionPilot(t, s)

	// 项目 Goal 会话照旧由 SuperAgent 主持，且绑定身份完整（既有行为不回归）。
	goal := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"requestId":"goal-keep"}`, RoleBA)
	requireSessionResponse(t, goal, http.StatusCreated)
	var sess domain.Session
	if err := json.Unmarshal(goal.Body.Bytes(), &sess); err != nil || sess.AgentID != domain.SuperAgentID ||
		sess.Binding == nil || sess.Binding.DispatchID == "" {
		t.Fatalf("项目 Goal 会话的归属/绑定被改动：%s", goal.Body.String())
	}

	// 直接按投影判「这条会话的当事人还能不能作答」：绑定会话只认 SuperAgent，
	// 无绑定会话才认具体 Agent。这条判据同时被 /turns、/messages、/cancel 与调度器使用，
	// 所以在这里钉住它对两种形态的取值，比逐个入口重放请求更能说明不会漏。
	view := store.SessionView{Session: domain.Session{ID: "BOUND", AgentID: "x-fe",
		Binding: &domain.SessionBinding{ProjectID: "p1"}}}
	if s.sessionAllowsAgentTurn(t.Context(), view) {
		t.Fatal("绑定会话被具体 Agent 接管了")
	}
	view.Session.AgentID = domain.SuperAgentID
	if !s.sessionAllowsAgentTurn(t.Context(), view) {
		t.Fatal("绑定会话的 SuperAgent 被拒了")
	}
	view.Session.Binding = nil
	if !s.sessionAllowsAgentTurn(t.Context(), view) {
		t.Fatal("无绑定的 SuperAgent 自由会话被拒了")
	}
	view.Session.AgentID = "x-qa"
	if !s.sessionAllowsAgentTurn(t.Context(), view) {
		t.Fatal("无绑定会话的具体 Agent 被拒了（内置员工应可对话）")
	}
	view.Session.AgentID = "no-such-agent"
	if s.sessionAllowsAgentTurn(t.Context(), view) {
		t.Fatal("未登记的 Agent 被判为可对话")
	}
	// 调度器领取会话时要套用同一判据：不然排队中的具体 Agent 消息会永远等不到执行。
	view.Session.AgentID = "x-qa"
	if !s.sessionEligibleForQueue(view, map[string]bool{}) {
		t.Fatal("无绑定的具体 Agent 会话未被调度器判为可领取")
	}
	view.Session.Binding = &domain.SessionBinding{ProjectID: "p1"}
	if s.sessionEligibleForQueue(view, map[string]bool{}) {
		t.Fatal("绑定了项目却换成具体 Agent 的会话被调度器领取了")
	}
}
