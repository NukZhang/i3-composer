package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func newNativeSessionHarness(t *testing.T, model *agentexec.ChatModel) (*Server, string, string) {
	t.Helper()
	h := newHarness(t)
	s := h.bff
	s.WorkerModel = model
	base := t.TempDir()
	root := filepath.Join(base, "sessions")
	artRoot := filepath.Join(base, "artifacts")
	if err := s.ConfigureNativeAgentSessions(root, "super-agent-v1", artRoot); err != nil {
		t.Fatal(err)
	}
	return s, root, artRoot
}

func nativeSessionRequest(s *Server, method, path, body string, role Role) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if role != "" {
		cookie := httptest.NewRecorder()
		s.Sess.Issue(cookie, role)
		r.AddCookie(cookie.Result().Cookies()[0])
	}
	out := httptest.NewRecorder()
	s.Handler().ServeHTTP(out, r)
	return out
}

func appendTestProject(t *testing.T, s *Server, id, name string, archived bool) {
	t.Helper()
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "BA", map[string]string{
		"id": id, "name": name,
	}); err != nil {
		t.Fatal(err)
	}
	if archived {
		if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectArchived, "SA", map[string]string{
			"id": id, "reason": "archived",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativeAgentSessionsMultiProjectAndAllRoles(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "原生回复:" + messages[len(messages)-1].Content
	})
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	appendTestProject(t, s, "p2", "项目二", false)
	appendTestProject(t, s, "p-arch", "已归档项目", true)
	startSessionPilot(t, s)

	// 无签名 Cookie 仍被拒绝。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodGet, "/api/sessions", "", ""), http.StatusForbidden)
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{}`, ""), http.StatusForbidden)

	// 归档项目与不存在项目应如实拒绝。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/projects/p-arch/goals", `{}`, RoleBA), http.StatusConflict)
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/projects/no-such/goals", `{}`, RoleBA), http.StatusNotFound)

	// 四个角色均可在多个项目上建会话、发消息、看正文、发起并拍板 L2 决策。
	roles := []Role{RoleBA, RolePA, RoleDA, RoleSA}
	var p1Session, p2Session domain.Session
	for i, role := range roles {
		proj := "p1"
		if i%2 == 1 {
			proj = "p2"
		}
		res := nativeSessionRequest(s, http.MethodPost, "/api/projects/"+proj+"/goals", `{"title":"`+string(role)+` 的会话"}`, role)
		requireSessionResponse(t, res, http.StatusCreated)
		var sess domain.Session
		if err := json.Unmarshal(res.Body.Bytes(), &sess); err != nil || sess.Binding == nil || sess.Binding.ProjectID != proj {
			t.Fatalf("角色 %s 创建项目 %s 会话失败：%s %v", role, proj, res.Body.String(), err)
		}
		if i == 0 {
			p1Session = sess
		}
		if i == 1 {
			p2Session = sess
		}
	}

	// 跨角色在同一会话接力：BA 建的会话，DA 发消息，SA 读正文并能继续发消息。
	msgRes := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+p1Session.ID+"/messages",
		`{"text":"DA 发起协作任务"}`, RoleDA)
	requireSessionResponse(t, msgRes, http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, p1Session.ID, 5) // created, bound, posted, started, appended

	evRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+p1Session.ID+"/events", "", RoleSA)
	requireSessionResponse(t, evRes, http.StatusOK)
	if !strings.Contains(evRes.Body.String(), "DA 发起协作任务") || !strings.Contains(evRes.Body.String(), "原生回复:DA 发起协作任务") {
		t.Fatalf("SA 在原生模式应看到完整正文：%s", evRes.Body.String())
	}
	if !strings.Contains(evRes.Body.String(), `"sendModes":["queue"]`) {
		t.Fatalf("SA 在原生模式应具备发送权限：%s", evRes.Body.String())
	}

	// 验证 Evidence 预留的 navTarget 与 summary 字段。
	_, err := s.RecordSessionEvidence(t.Context(), p1Session.ID, agentexec.SuperAgentID, store.SessionEvidence{
		Kind: "tool", ID: "tool-1", Name: "create_item", State: "completed", Summary: "已创建 US-10",
		NavTarget: &store.SessionNavTarget{View: "item", ProjectID: "p1", UnitID: "fee", ItemID: "US-10"},
	})
	if err != nil {
		t.Fatal(err)
	}
	evRes2 := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+p1Session.ID+"/events", "", RoleBA)
	requireSessionResponse(t, evRes2, http.StatusOK)
	if !strings.Contains(evRes2.Body.String(), `"navTarget":{"view":"item","projectId":"p1","unitId":"fee","itemId":"US-10"}`) ||
		!strings.Contains(evRes2.Body.String(), `"summary":"已创建 US-10"`) {
		t.Fatalf("事件流未透出 navTarget/summary：%s", evRes2.Body.String())
	}

	// 验证多项目 L2 Decision（含 actionKind / actionPayload / meta 预留字段）与 GET /api/decisions 聚合。
	evList := decisionEvidenceFixture("p1-action")
	decBody, _ := json.Marshal(map[string]any{
		"id": "DEC-P1", "level": "L2", "question": "确认发起交付？", "evidence": evList,
		"actionKind": "start_item_run", "actionPayload": map[string]string{"unitId": "fee", "itemId": "US-10"},
		"meta": map[string]any{"source": "superagent"},
	})
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost,
		"/api/dispatches/"+p1Session.Binding.DispatchID+"/decisions", string(decBody), RoleDA), http.StatusCreated)
	decBody2, _ := json.Marshal(map[string]any{
		"id": "DEC-P2", "level": "L2", "question": "确认打 tag？", "evidence": decisionEvidenceFixture("p2-action"),
	})
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost,
		"/api/dispatches/"+p2Session.Binding.DispatchID+"/decisions", string(decBody2), RoleSA), http.StatusCreated)

	todoRes := nativeSessionRequest(s, http.MethodGet, "/api/decisions", "", RoleBA)
	requireSessionResponse(t, todoRes, http.StatusOK)
	var todos decisionTodosView
	if err := json.Unmarshal(todoRes.Body.Bytes(), &todos); err != nil {
		t.Fatal(err)
	}
	if todos.Reading != decisionReadingRead || len(todos.Waiting) != 2 {
		t.Fatalf("原生模式 /api/decisions 应聚合多项目待拍板：%s", todoRes.Body.String())
	}
	if got := findTodo(todos.Waiting, "DEC-P1"); got == nil || got.ActionKind != "start_item_run" || !strings.Contains(string(got.ActionPayload), `"US-10"`) {
		t.Fatalf("Decision 扩展字段未完整回传：%+v", got)
	}

	// 任意角色（如 PA）可拍板。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost,
		"/api/dispatches/"+p1Session.Binding.DispatchID+"/decisions/DEC-P1/resolve",
		`{"resolution":"approved","reason":"核对通过"}`, RolePA), http.StatusOK)

	// 验证 /api/projects 暴露 nativeSessions 和多项目 goalProjects。
	projRes := nativeSessionRequest(s, http.MethodGet, "/api/projects", "", RoleSA)
	requireSessionResponse(t, projRes, http.StatusOK)
	if !strings.Contains(projRes.Body.String(), `"nativeSessions":true`) ||
		!strings.Contains(projRes.Body.String(), `"goalProjects"`) {
		t.Fatalf("/api/projects 未暴露原生会话标记：%s", projRes.Body.String())
	}
}

func TestNativeAgentSessionsDraftRevisionUpgradeContinuity(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "ok:" + messages[len(messages)-1].Content
	})
	s, root, artRoot := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	stop := startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"requestId":"rev-keep"}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"m1","text":"第一轮"}`, RoleBA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, sess.ID, 5)
	stop()

	// 升级提示词/模型修订版本，历史会话在原生模式下不应返回 409，应可正常续聊并记录新 revision。
	if err := s.ConfigureNativeAgentSessions(root, "super-agent-v2", artRoot); err != nil {
		t.Fatal(err)
	}
	startSessionPilot(t, s)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"m2","text":"升级后第二轮"}`, RolePA), http.StatusAccepted)
	facts := sessionPilotWaitFacts(t, s.Log, sess.ID, 8)
	var lastTurn store.SessionTurn
	if err := json.Unmarshal(facts[len(facts)-1].Payload, &lastTurn); err != nil {
		t.Fatal(err)
	}
	if lastTurn.Model != "fixed-fixture-v1" || lastTurn.Revision != "super-agent-v2" {
		t.Fatalf("未记录当轮实际 model/revision：%+v", lastTurn)
	}
}

func TestNativeAgentSessionsListFilterAndSorting(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string {
		return "摘要回复内容"
	})
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	appendTestProject(t, s, "p2", "项目二", false)
	startSessionPilot(t, s)

	// 创建 p1、p2 以及无项目绑定会话。
	r1 := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"title":"P1 会话"}`, RoleBA)
	requireSessionResponse(t, r1, http.StatusCreated)
	var s1 domain.Session
	_ = json.Unmarshal(r1.Body.Bytes(), &s1)

	r2 := nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{"projectId":"p2"}`, RolePA)
	requireSessionResponse(t, r2, http.StatusCreated)
	var s2 domain.Session
	_ = json.Unmarshal(r2.Body.Bytes(), &s2)

	r3 := nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{}`, RoleDA)
	requireSessionResponse(t, r3, http.StatusCreated)
	var s3 domain.Session
	_ = json.Unmarshal(r3.Body.Bytes(), &s3)

	// 给 s2 发消息并等待完成，使其 title/lastMessage/messageCount/updatedAt 更新。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+s2.ID+"/messages",
		`{"text":"查询 p2 交付进度"}`, RoleSA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, s2.ID, 5)

	// 给 s1 挂一条待拍板 L2 决策。
	decBody, _ := json.Marshal(map[string]any{
		"id": "D-LIST", "level": "L2", "question": "确认发布？", "evidence": decisionEvidenceFixture("rel-1"),
	})
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost,
		"/api/dispatches/"+s1.Binding.DispatchID+"/decisions", string(decBody), RoleBA), http.StatusCreated)

	// 全量列表。
	listRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions", "", RoleDA)
	requireSessionResponse(t, listRes, http.StatusOK)
	var list struct {
		Sessions []sessionListItem `json:"sessions"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 3 {
		t.Fatalf("应返回 3 条会话，实际 %d：%s", len(list.Sessions), listRes.Body.String())
	}
	byID := map[string]sessionListItem{}
	for _, it := range list.Sessions {
		byID[it.ID] = it
	}
	if got := byID[s2.ID]; got.ProjectID != "p2" || got.Title != "查询 p2 交付进度" ||
		got.LastMessage != "摘要回复内容" || got.MessageCount != 2 || got.Role != "SA" || got.CreatedBy != "PA" || got.Status != "idle" {
		t.Fatalf("s2 列表摘要字段不符：%+v", got)
	}
	if got := byID[s1.ID]; got.Title != "P1 会话" || got.PendingDecisions != 1 || got.GoalID == "" {
		t.Fatalf("s1 列表摘要字段不符：%+v", got)
	}
	if got := byID[s3.ID]; got.ProjectID != "" || got.CreatedBy != "DA" {
		t.Fatalf("无项目会话列表项不符：%+v", got)
	}

	// 按 project 过滤与 limit 截断。
	p1Res := nativeSessionRequest(s, http.MethodGet, "/api/sessions?project=p1", "", RoleBA)
	requireSessionResponse(t, p1Res, http.StatusOK)
	var p1List struct{ Sessions []sessionListItem }
	_ = json.Unmarshal(p1Res.Body.Bytes(), &p1List)
	if len(p1List.Sessions) != 1 || p1List.Sessions[0].ID != s1.ID {
		t.Fatalf("project=p1 过滤结果错误：%+v", p1List.Sessions)
	}

	limRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions?limit=1", "", RoleBA)
	requireSessionResponse(t, limRes, http.StatusOK)
	var limList struct{ Sessions []sessionListItem }
	_ = json.Unmarshal(limRes.Body.Bytes(), &limList)
	if len(limList.Sessions) != 1 {
		t.Fatalf("limit=1 截断失效：%d", len(limList.Sessions))
	}
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodGet, "/api/sessions?limit=0", "", RoleBA), http.StatusBadRequest)
}

type captureTurnExecutor struct {
	version string
	mu      sync.Mutex
	reqs    []domain.TurnRequest
	done    chan domain.TurnRequest
}

func (e *captureTurnExecutor) Version() string { return e.version }

func (e *captureTurnExecutor) Run(_ context.Context, req domain.ProjectSessionRun, _ func(domain.SessionRuntimeBinding) error) (string, error) {
	e.mu.Lock()
	e.reqs = append(e.reqs, req)
	e.mu.Unlock()
	e.done <- req
	return "executor-ok", nil
}

func TestNativeAgentSessionsPageContextPassthrough(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "unused" })
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)

	exec := &captureTurnExecutor{
		version: artifacts.DigestOf([]byte("capture-executor-v1")),
		done:    make(chan domain.TurnRequest, 2),
	}
	if err := s.ConfigureNativeSessionExecutor(exec); err != nil {
		t.Fatal(err)
	}
	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	body := `{"text":"帮我看这个 Story 的门禁","pageContext":{"view":"item","projectId":"p1","unitId":"fee","itemId":"US-03","artifact":"prd","url":"/?itemProject=p1&itemUnit=fee&item=US-03"}}`
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages", body, RolePA), http.StatusAccepted)

	select {
	case req := <-exec.done:
		if req.PageContext == nil || req.PageContext.View != "item" || req.PageContext.UnitID != "fee" ||
			req.PageContext.ItemID != "US-03" || req.PageContext.Artifact != "prd" || req.ProjectID != "p1" || req.Role != "PA" {
			t.Fatalf("TurnRequest 未正确透传 pageContext：%+v", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("超时未收到执行器调用")
	}
	sessionPilotWaitFacts(t, s.Log, sess.ID, 5)
}

func TestNativeAgentSessionsCancelRunningTurn(t *testing.T) {
	entered := make(chan struct{}, 2)
	var callNum atomic.Int32
	model := newSessionDraftModel(t, func(r *http.Request, _ []draftMessage) string {
		if callNum.Add(1) == 1 {
			entered <- struct{}{}
			<-r.Context().Done()
			return ""
		}
		return "取消后的新回复"
	})
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"slow-1","text":"请执行一个很慢的任务"}`, RoleBA), http.StatusAccepted)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("未进入模型执行")
	}

	// 运行中列表应标示 running=true。
	listWhileRunning := nativeSessionRequest(s, http.MethodGet, "/api/sessions", "", RoleBA)
	requireSessionResponse(t, listWhileRunning, http.StatusOK)
	if !strings.Contains(listWhileRunning.Body.String(), `"running":true`) || !strings.Contains(listWhileRunning.Body.String(), `"status":"running"`) {
		t.Fatalf("运行中会话未标示 running=true：%s", listWhileRunning.Body.String())
	}

	// 取消执行。
	cancelRes := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/cancel", `{}`, RoleSA)
	requireSessionResponse(t, cancelRes, http.StatusOK)
	if !strings.Contains(cancelRes.Body.String(), `"ok":true`) || !strings.Contains(cancelRes.Body.String(), `"cancelled":true`) {
		t.Fatalf("取消响应不符：%s", cancelRes.Body.String())
	}

	facts := sessionPilotWaitFacts(t, s.Log, sess.ID, 5)
	if facts[4].Type != store.FactSessionTurnFailed {
		t.Fatalf("取消后应落 turn.failed 事实，实际 %s", facts[4].Type)
	}
	var failure store.SessionTurnFailure
	_ = json.Unmarshal(facts[4].Payload, &failure)
	if failure.Code != "SESSION_TURN_CANCELLED" || failure.Unknown {
		t.Fatalf("取消事实编码错误：%+v", failure)
	}

	// 再次取消空闲会话返回 cancelled=false。
	cancelIdle := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/cancel", `{}`, RoleBA)
	requireSessionResponse(t, cancelIdle, http.StatusOK)
	if !strings.Contains(cancelIdle.Body.String(), `"cancelled":false`) {
		t.Fatalf("空闲会话取消应返回 cancelled=false：%s", cancelIdle.Body.String())
	}

	// 取消后可继续发新消息并正常完成。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"after-cancel","text":"继续"}`, RoleBA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, sess.ID, 8)
}

func TestNativeAgentSessionsCrossSessionConcurrencyAndSSE(t *testing.T) {
	aStarted := make(chan struct{}, 1)
	releaseA := make(chan struct{})
	var aOrderMu sync.Mutex
	var aOrder []string

	model := newSessionDraftModel(t, func(r *http.Request, messages []draftMessage) string {
		last := messages[len(messages)-1].Content
		switch last {
		case "A-1":
			aOrderMu.Lock()
			aOrder = append(aOrder, "start:A-1")
			aOrderMu.Unlock()
			aStarted <- struct{}{}
			select {
			case <-releaseA:
			case <-r.Context().Done():
				return ""
			}
			aOrderMu.Lock()
			aOrder = append(aOrder, "end:A-1")
			aOrderMu.Unlock()
			return "reply-A-1"
		case "A-2":
			aOrderMu.Lock()
			aOrder = append(aOrder, "start:A-2")
			aOrderMu.Unlock()
			return "reply-A-2"
		case "B-1":
			return "reply-B-1"
		default:
			return "reply-other"
		}
	})
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	appendTestProject(t, s, "p2", "项目二", false)

	// 订阅 SSE 广播，核对原生模式实时推送且不泄露正文。
	sseCh := make(chan string, 64)
	s.mu.Lock()
	s.subs[sseCh] = struct{}{}
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.subs, sseCh)
		s.mu.Unlock()
	})

	startSessionPilot(t, s)

	resA := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RoleBA)
	requireSessionResponse(t, resA, http.StatusCreated)
	var sessA domain.Session
	_ = json.Unmarshal(resA.Body.Bytes(), &sessA)

	resB := nativeSessionRequest(s, http.MethodPost, "/api/projects/p2/goals", `{}`, RolePA)
	requireSessionResponse(t, resB, http.StatusCreated)
	var sessB domain.Session
	_ = json.Unmarshal(resB.Body.Bytes(), &sessB)

	// 先发 A-1 阻塞会话 A，再同会话排队 A-2，同时给会话 B 发 B-1。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sessA.ID+"/messages", `{"messageId":"a1","text":"A-1"}`, RoleBA), http.StatusAccepted)
	select {
	case <-aStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("会话 A 未启动")
	}
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sessA.ID+"/messages", `{"messageId":"a2","text":"A-2"}`, RoleBA), http.StatusAccepted)
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sessB.ID+"/messages", `{"messageId":"b1","text":"B-1"}`, RolePA), http.StatusAccepted)

	// 会话 A 仍阻塞时，会话 B 必须能并发完成。
	sessionPilotWaitFacts(t, s.Log, sessB.ID, 5)

	// 放行 A-1，确认 A-2 严格排在 A-1 完成后执行。
	close(releaseA)
	sessionPilotWaitFacts(t, s.Log, sessA.ID, 8)
	aOrderMu.Lock()
	gotOrder := strings.Join(aOrder, ",")
	aOrderMu.Unlock()
	if gotOrder != "start:A-1,end:A-1,start:A-2" {
		t.Fatalf("同会话消息未按序串行执行：%s", gotOrder)
	}

	// 核对 SSE 收到 session.created / message.posted / session.turn.started / session.turn.completed 且不含正文。
	seenTypes := map[string]bool{}
	for {
		select {
		case raw := <-sseCh:
			if strings.Contains(raw, "reply-A-1") || strings.Contains(raw, "reply-B-1") {
				t.Fatalf("SSE 广播泄露了消息正文：%s", raw)
			}
			var msg struct {
				PBC  string `json:"pbc"`
				Type string `json:"type"`
			}
			if json.Unmarshal([]byte(raw), &msg) == nil && msg.PBC == "sessions" {
				seenTypes[msg.Type] = true
			}
		default:
			goto doneDrain
		}
	}
doneDrain:
	for _, want := range []string{store.FactSessionCreated, store.FactSessionMessagePosted, store.FactSessionTurnStarted, "session.turn.completed"} {
		if !seenTypes[want] {
			t.Fatalf("SSE 缺少预期事件 %s，已收到：%v", want, seenTypes)
		}
	}
}

func TestNativeAgentSessionsPersistAcrossRestartInArtifactsDir(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "持久回复:" + messages[len(messages)-1].Content
	})
	h := newHarness(t)
	base := t.TempDir()
	webDir := filepath.Join(base, "web")
	artRoot := filepath.Join(base, "artifacts")
	transcriptDir := filepath.Join(artRoot, ".session-transcripts")

	s := h.bff
	s.WebDir = webDir
	s.WorkerModel = model
	// 原生模式严禁直接复用 artRoot、blobs 或 webDir，但允许落在 artRoot/.session-transcripts 持久化卷子目录。
	for _, bad := range []string{artRoot, filepath.Join(artRoot, "blobs"), filepath.Join(webDir, "sessions")} {
		if err := s.ConfigureNativeAgentSessions(bad, "super-agent-v1", artRoot); err == nil {
			t.Fatalf("原生模式应拒绝不安全目录 %s", bad)
		}
	}
	if err := s.ConfigureNativeAgentSessions(transcriptDir, "super-agent-v1", artRoot); err != nil {
		t.Fatalf("原生模式应允许落在 artRoot/.session-transcripts：%v", err)
	}
	appendTestProject(t, s, "p1", "持久化项目", false)
	stop := startSessionPilot(t, s)

	createRes := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"title":"重启持久测试"}`, RoleBA)
	requireSessionResponse(t, createRes, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(createRes.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"m-persist","text":"重启前发送的消息"}`, RoleBA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, sess.ID, 5)
	stop()

	// 确认通用制品仓库 List() 不会暴露 .session-transcripts 内的任何转录文件。
	publicBlobs, err := artifacts.New(artRoot).List()
	if err != nil {
		t.Fatal(err)
	}
	if len(publicBlobs) != 0 {
		t.Fatalf("通用制品仓库不应列出私有转录文件：%v", publicBlobs)
	}

	// 模拟容器重建：用同一份账本与同一份 artRoot 构造全新 Server 实例。
	restarted := NewServer(s.Log, s.Dapr, NewSessions(nil), "dapr")
	restarted.WebDir = webDir
	restarted.WorkerModel = model
	if err := restarted.ConfigureNativeAgentSessions(transcriptDir, "super-agent-v1", artRoot); err != nil {
		t.Fatalf("重建后挂载同 artRoot/.session-transcripts 失败：%v", err)
	}

	evRes := nativeSessionRequest(restarted, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RolePA)
	requireSessionResponse(t, evRes, http.StatusOK)
	if !strings.Contains(evRes.Body.String(), "重启前发送的消息") || !strings.Contains(evRes.Body.String(), "持久回复:重启前发送的消息") {
		t.Fatalf("重建后历史会话转录应 100%% 可读：%s", evRes.Body.String())
	}
	listRes := nativeSessionRequest(restarted, http.MethodGet, "/api/sessions?project=p1", "", RoleSA)
	requireSessionResponse(t, listRes, http.StatusOK)
	if !strings.Contains(listRes.Body.String(), "持久回复:重启前发送的消息") {
		t.Fatalf("重建后会话列表摘要应完整保留：%s", listRes.Body.String())
	}
}

func TestNativeAgentSessionsGracefulFallbackOnMissingTranscript(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "续聊回复:" + messages[len(messages)-1].Content
	})
	s, root, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "项目一", false)
	stop := startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"title":"缺失转录降级测试"}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"m-old","text":"旧容器里的第一轮消息"}`, RoleBA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, sess.ID, 5)

	// 附带一条证据卡，确认降级后不丢失非文本事件。
	if _, err := s.RecordSessionEvidence(t.Context(), sess.ID, agentexec.SuperAgentID, store.SessionEvidence{
		Kind: "tool", ID: "ev-keep", Name: "list_projects", State: "completed", Summary: "保留的工具证据",
	}); err != nil {
		t.Fatal(err)
	}
	stop()

	// 模拟旧容器临时目录被清空：删除全部转录 blob 文件。
	if err := os.RemoveAll(filepath.Join(root, "blobs")); err != nil {
		t.Fatal(err)
	}

	// 1) GET /api/sessions/{id}/events 应返回 200 优雅占位，不再 503。
	evRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RoleBA)
	requireSessionResponse(t, evRes, http.StatusOK)
	if !strings.Contains(evRes.Body.String(), missingNativeTranscriptText) ||
		!strings.Contains(evRes.Body.String(), "保留的工具证据") {
		t.Fatalf("缺失转录后 events 应优雅降级并保留证据卡：%s", evRes.Body.String())
	}

	// 2) GET /api/sessions/{id}/turns 应返回 200 占位。
	turnsRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/turns", "", RoleBA)
	requireSessionResponse(t, turnsRes, http.StatusOK)
	if !strings.Contains(turnsRes.Body.String(), missingNativeTranscriptText) {
		t.Fatalf("缺失转录后 turns 应优雅降级：%s", turnsRes.Body.String())
	}

	// 3) GET /api/sessions 列表摘要不报错。
	listRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions", "", RoleBA)
	requireSessionResponse(t, listRes, http.StatusOK)
	if !strings.Contains(listRes.Body.String(), "缺失转录降级测试") {
		t.Fatalf("缺失转录后 sessions 列表应正常返回：%s", listRes.Body.String())
	}

	// 4) 在同一会话继续发新消息：跳过缺失的历史轮次，正常完成并落盘新转录。
	startSessionPilot(t, s)
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"m-new","text":"容器重建后的新问题"}`, RolePA), http.StatusAccepted)
	// created + bound + posted(1) + started(1) + appended(1) + evidence(1) + posted(2) + started(2) + appended(2) = 9
	sessionPilotWaitFacts(t, s.Log, sess.ID, 9)

	evAfter := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RolePA)
	requireSessionResponse(t, evAfter, http.StatusOK)
	if !strings.Contains(evAfter.Body.String(), missingNativeTranscriptText) ||
		!strings.Contains(evAfter.Body.String(), "容器重建后的新问题") ||
		!strings.Contains(evAfter.Body.String(), "续聊回复:容器重建后的新问题") {
		t.Fatalf("续聊后应同时展示旧轮占位与新轮完整正文：%s", evAfter.Body.String())
	}
}

func TestGatewayAgentSessionsStrict503OnMissingTranscript(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "gateway-reply:" + messages[len(messages)-1].Content
	})
	f := newSessionPilotFixture(t, model)

	// 网关模式依然严禁将转录目录放在 artRoot 下。
	artRoot := filepath.Join(t.TempDir(), "artifacts")
	ingress := strings.TrimPrefix(artifacts.DigestOf([]byte(testSessionIngress)), "sha256:")
	if err := f.server.ConfigureAgentSessions(ingress, filepath.Join(artRoot, ".session-transcripts"), "rev-gw", artRoot); err == nil {
		t.Fatal("外部受信网关模式应继续拒绝 artRoot 下的转录目录")
	}

	stop := startSessionPilot(t, f.server)
	sess := sessionPilotGoal(t, f.server, "gw-1")

	sendRes := sessionAuthor(f.server, http.MethodPost, "/api/dispatches/"+sess.Binding.DispatchID+"/messages",
		`{"messageId":"gw-m1","mode":"queue","text":"网关模式第一轮"}`)
	requireSessionResponse(t, sendRes, http.StatusAccepted)
	sessionPilotWaitFacts(t, f.log, sess.ID, 5)
	stop()

	// 删除转录文件后，网关模式读取 events 必须继续严格返回 503 SESSION_TRANSCRIPT_UNAVAILABLE。
	if err := os.RemoveAll(filepath.Join(f.root, "blobs")); err != nil {
		t.Fatal(err)
	}
	evRes := sessionAuthor(f.server, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "")
	requireSessionResponse(t, evRes, http.StatusServiceUnavailable)
	if !strings.Contains(evRes.Body.String(), `"code":"SESSION_TRANSCRIPT_UNAVAILABLE"`) ||
		!strings.Contains(evRes.Body.String(), `"unknown":true`) {
		t.Fatalf("网关模式缺转录必须严格返回 503 SESSION_TRANSCRIPT_UNAVAILABLE：%s", evRes.Body.String())
	}
}
