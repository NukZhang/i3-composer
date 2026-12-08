package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const pilotProjectID = "iss02-project"

type sessionPilotFixture struct {
	server *Server
	log    *store.Store
	model  *agentexec.ChatModel
	root   string
	config string
}

func newSessionPilotFixture(t *testing.T, model *agentexec.ChatModel) sessionPilotFixture {
	t.Helper()
	var s *Server
	if endpoint := os.Getenv("I3_TEST_SESSION_DAPR_URL"); endpoint != "" {
		// 每个用例使用不同账本前缀，测试端点只应指向本轮专用的状态组件。
		client := dapr.New(endpoint)
		log := store.New(client, "statestore", "iss02-"+rand.Text()+"/")
		s = NewServer(log, client, NewSessions([]byte("pilot-test-cookie-key")), "dapr")
		log.Notify = s.NotifyChange
	} else {
		s = newHarness(t).bff
	}
	base := t.TempDir()
	f := sessionPilotFixture{server: s, log: s.Log, model: model,
		root: filepath.Join(base, "transcripts"), config: filepath.Join(base, "authorization.json")}
	const config = `{"projectId":"iss02-project","authors":["author-1","author-2"],"auditors":["auditor","author-1"]}`
	if err := os.WriteFile(f.config, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	f.configure(t, s)
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]string{
		"id": pilotProjectID, "name": "隔离验收",
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f sessionPilotFixture) configure(t *testing.T, s *Server) {
	t.Helper()
	configureSessionFixture(t, s, f.root, "draft-1", f.model)
	if err := s.ConfigureAgentSessionProject(f.config); err != nil {
		t.Fatal(err)
	}
}

func startSessionPilot(t *testing.T, s *Server) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	wait, err := s.StartAgentSessionQueue(ctx)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stop := func() { cancel(); wait() }
	t.Cleanup(stop)
	return stop
}

func sessionPilotGoal(t *testing.T, s *Server, id string) domain.Session {
	t.Helper()
	path := "/api/projects/" + pilotProjectID + "/goals"
	body := `{"requestId":` + `"` + id + `"}`
	response := sessionAuthor(s, http.MethodPost, path, body)
	requireSessionResponse(t, response, 201)
	var summary domain.Session
	if err := json.Unmarshal(response.Body.Bytes(), &summary); err != nil || summary.Binding == nil || summary.Binding.ProjectID != pilotProjectID {
		t.Fatalf("缺少项目或绑定：%v", err)
	}
	retry := sessionAuthor(s, http.MethodPost, path, body)
	requireSessionResponse(t, retry, 200)
	if retry.Body.String() != response.Body.String() {
		t.Fatal("相同创建请求没有复用原会话")
	}
	return summary
}

func sessionPilotFacts(t *testing.T, log *store.Store, id string) []store.Fact {
	t.Helper()
	facts, err := log.Load(t.Context(), store.SessionLedger(id))
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func sessionPilotWaitFacts(t *testing.T, log *store.Store, id string, n int) []store.Fact {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if facts := sessionPilotFacts(t, log, id); len(facts) >= n {
			return facts
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("会话未达到 %d 条事实", n)
	return nil
}

func sessionPilotModelCall(t *testing.T, calls <-chan []draftMessage) []draftMessage {
	t.Helper()
	select {
	case messages := <-calls:
		return messages
	case <-time.After(10 * time.Second):
		t.Fatal("未收到草稿输入")
	}
	return nil
}

func sessionPilotTypes(facts []store.Fact) []string {
	types := make([]string, 0, len(facts))
	for _, fact := range facts {
		types = append(types, fact.Type)
	}
	return types
}

func TestAgentSessionPilotQueueAndEvents(t *testing.T) {
	const a, b = "fixture input A", "fixture input B"
	calls := make(chan []draftMessage, 4)
	release := make(chan struct{})
	var count atomic.Int32
	model := newSessionDraftModel(t, func(r *http.Request, messages []draftMessage) string {
		call := count.Add(1)
		calls <- messages
		if call == 1 {
			select {
			case <-release:
			case <-r.Context().Done():
				return ""
			}
		}
		return "fixture draft reply"
	})
	f := newSessionPilotFixture(t, model)
	s := f.server
	changes := make(chan string, 16)
	s.mu.Lock()
	s.subs[changes] = struct{}{}
	s.mu.Unlock()
	goal := sessionPilotGoal(t, s, "queue")
	path := "/api/sessions/" + goal.ID
	messagePath := "/api/dispatches/" + goal.Binding.DispatchID + "/messages"
	startSessionPilot(t, s)
	_, err := s.StartAgentSessionQueue(t.Context())
	if err == nil {
		t.Fatal("同一私有卷启动了第二个队列执行器")
	}
	first := sessionAuthor(s, http.MethodPost, messagePath, `{"messageId":"A","text":"`+a+`"}`)
	requireSessionResponse(t, first, 202)
	firstInput := sessionPilotModelCall(t, calls)
	if len(firstInput) != 2 || firstInput[1] != (draftMessage{"user", a}) {
		t.Fatal("第一轮快照不符")
	}
	secondBody := `{"messageId":"B","mode":"queue","text":"` + b + `"}`
	responses := make(chan *httptest.ResponseRecorder, 4)
	for range cap(responses) {
		go func() { responses <- sessionAuthor(s, http.MethodPost, messagePath, secondBody) }()
	}
	var receipt string
	for range cap(responses) {
		response := <-responses
		requireSessionResponse(t, response, 202)
		if receipt != "" && response.Body.String() != receipt {
			t.Fatal("并发消息重试未复用回执")
		}
		receipt = response.Body.String()
	}
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, messagePath, `{"messageId":"B","text":"changed"}`), 409)
	steer := sessionAuthor(s, http.MethodPost, messagePath, `{"messageId":"C","mode":"steer","expectedTurnId":"A","text":"fixture steer"}`)
	requireSessionResponse(t, steer, 501)
	if !strings.Contains(steer.Body.String(), "SESSION_STEER_UNAVAILABLE") {
		t.Fatal("插话不可用缺少状态码")
	}
	active := sessionPilotFacts(t, f.log, goal.ID)
	if count.Load() != 1 || !reflect.DeepEqual(sessionPilotTypes(active), []string{
		store.FactSessionCreated, store.FactSessionBound, store.FactSessionMessagePosted, store.FactSessionTurnStarted, store.FactSessionMessagePosted,
	}) {
		t.Fatalf("在途轮次触发了额外执行或事件：%v", sessionPilotTypes(active))
	}
	close(release)
	secondInput := sessionPilotModelCall(t, calls)
	if len(secondInput) != 4 || secondInput[1] != (draftMessage{"user", a}) || secondInput[2].Role != "assistant" || secondInput[3] != (draftMessage{"user", b}) {
		t.Fatal("排队消息没有在下一轮使用已提交历史")
	}
	facts := sessionPilotWaitFacts(t, f.log, goal.ID, 8)
	types := sessionPilotTypes(facts)
	if count.Load() != 2 || !reflect.DeepEqual(types[5:], []string{store.FactSessionAppended, store.FactSessionTurnStarted, store.FactSessionAppended}) {
		t.Fatalf("提交顺序或调用次数异常：%v %d", types, count.Load())
	}
	for _, fact := range facts {
		for _, forbidden := range []string{a, b, "fixture draft reply", "fixture steer"} {
			if strings.Contains(string(fact.Payload), forbidden) {
				t.Fatal("会话账本泄露正文")
			}
		}
	}
	type page struct {
		Events []sessionEventPageRow `json:"events"`
		Next   string                `json:"nextCursor"`
		More   bool                  `json:"hasMore"`
	}
	var events []sessionEventPageRow
	var cursor string
	for range 3 {
		out := sessionAuthor(s, http.MethodGet, path+"/events?limit=2&after="+cursor, "")
		requireSessionResponse(t, out, 200)
		if out.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(out.Body.String(), "\"transcript\"") || strings.Contains(out.Body.String(), "sha256:") {
			t.Fatal("列表暴露了内部转录结构或允许缓存")
		}
		var p page
		if err := json.Unmarshal(out.Body.Bytes(), &p); err != nil || len(p.Events) != 2 || p.Next == cursor || p.More != (len(events) < 4) {
			t.Fatalf("事件分页不符：%v", err)
		}
		events, cursor = append(events, p.Events...), p.Next
	}
	if events[0].Data["text"] != a || events[0].TurnID != "" || events[1].Type != "progress" || events[1].TurnID != "A" || events[2].Data["text"] != b || events[3].TurnID != "A" || events[5].TurnID != "B" {
		t.Fatal("事件来源或轮次关系错误")
	}
	out := sessionAuthor(s, http.MethodGet, path+"/events?after="+cursor, "")
	requireSessionResponse(t, out, 200)
	if !strings.Contains(out.Body.String(), `"events":[]`) || !strings.Contains(out.Body.String(), cursor) {
		t.Fatal("到达末页后没有保留游标")
	}
	other := sessionPilotGoal(t, s, "other")
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, "/api/sessions/"+other.ID+"/events?after="+cursor, ""), 400)
	audit := sessionFixtureRequest(s, http.MethodGet, path+"/events", "", RoleDA, RoleDA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, audit, 200)
	if strings.Contains(audit.Body.String(), "fixture ") || strings.Contains(audit.Body.String(), "sha256:") {
		t.Fatal("审核事件带出了会话正文或私有引用")
	}
	if len(changes) != 0 {
		t.Fatal("公开 SSE 泄露了私有会话变化")
	}
	t.Logf("持久队列 HTTP=202, 插话 HTTP=501, 执行器调用=%d, 游标事件=%d, 事实=%v, 公开通知=%d", count.Load(), len(events), types, len(changes))
}

func TestAgentSessionPilotRejectsBeforeWritesAndKeepsLegacy(t *testing.T) {
	var count atomic.Int32
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string {
		count.Add(1)
		return "legacy reply"
	})
	f := newSessionPilotFixture(t, model)
	s := f.server
	goal := sessionPilotGoal(t, s, "access")
	path := "/api/sessions/" + goal.ID
	messagePath := "/api/dispatches/" + goal.Binding.DispatchID + "/messages"
	changes := make(chan string, 8)
	s.mu.Lock()
	s.subs[changes] = struct{}{}
	s.mu.Unlock()
	before, err := f.log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil {
		t.Fatal(err)
	}
	for _, caller := range []struct {
		role, gateway Role
		subject, key  string
	}{
		{RoleDA, RoleDA, "auditor", testSessionIngress},
		{RoleSA, RoleSA, "auditor", testSessionIngress},
		{RoleBA, RoleBA, "author-2", testSessionIngress},
		{RoleBA, RoleBA, "outsider", testSessionIngress},
		{"", RoleBA, testSessionPrincipal, testSessionIngress},
		{RoleBA, RolePA, testSessionPrincipal, testSessionIngress},
		{RoleBA, RoleBA, testSessionPrincipal, ""},
	} {
		requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, messagePath, `{"messageId":"access","text":"denied"}`,
			caller.role, caller.gateway, caller.subject, caller.key), 403)
	}
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, "/api/dispatches/worker-1/messages", "{}"), 403)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, "/api/projects/other/goals", `{"requestId":"other"}`), 403)
	crossSite := httptest.NewRequest(http.MethodPost, messagePath, strings.NewReader(`{"messageId":"cross-site","text":"denied"}`))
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
	requireSessionResponse(t, denied, 403)
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodGet, path+"/events", "", RolePA, RolePA, "author-2", testSessionIngress), 403)
	for _, role := range []Role{RoleDA, RoleSA} {
		for _, endpoint := range []string{path, path + "/events", path + "/turns"} {
			requireSessionResponse(t, sessionFixtureRequest(s, http.MethodGet, endpoint, "", role, role, "auditor", testSessionIngress), 403)
		}
		requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, messagePath, `{"messageId":"self-audit","text":"denied"}`,
			role, role, testSessionPrincipal, testSessionIngress), 403)
	}
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodGet, path, "", RoleSA, RoleSA, "outsider", testSessionIngress), 403)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, path+"/turns", ""), 403)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path+"/turns", `{"turnId":"bypass","input":"denied"}`), 409)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, "/api/facts?pbc="+url.QueryEscape(store.SessionPilotIndex), ""), 403)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, "/api/facts?pbc="+url.QueryEscape(store.SessionLedger(goal.ID)), ""), 403)
	refs, err := s.agentSessions.transcripts.List()
	if err != nil || len(refs) != 0 || count.Load() != 0 || len(changes) != 0 || len(sessionPilotFacts(t, f.log, goal.ID)) != 2 {
		t.Fatalf("拒绝请求产生了副作用：%d 个制品，%d 次执行，%d 条通知，err=%v", len(refs), count.Load(), len(changes), err)
	}
	after, err := f.log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("拒绝请求影响了私有索引")
	}
	value := "only visible to the author"
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, messagePath, `{"messageId":"ok","text":"`+value+`"}`), 202)
	for _, role := range []Role{RoleDA, RoleSA} {
		out := sessionFixtureRequest(s, http.MethodGet, path+"/events", "", role, role, testSessionPrincipal, testSessionIngress)
		requireSessionResponse(t, out, 200)
		if strings.Contains(out.Body.String(), value) || !strings.Contains(out.Body.String(), `"sendModes":[]`) {
			t.Fatal("审核角色收到正文或写权限")
		}
	}
	refs, err = s.agentSessions.transcripts.List()
	if err != nil || len(refs) != 1 {
		t.Fatalf("消息引用无效：%v", err)
	}
	blob := filepath.Join(f.root, "blobs", "sha256", strings.TrimPrefix(refs[0], "sha256:"))
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	out := sessionAuthor(s, http.MethodGet, path+"/events", "")
	requireSessionResponse(t, out, 503)
	if !strings.Contains(out.Body.String(), `"unknown":true`) || strings.Contains(out.Body.String(), "nextCursor") {
		t.Fatal("缺失正文时给出了无依据的事件页或续读位置")
	}
	legacy := "/api/sessions/" + fixtureSessionID(t, s)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, legacy+"/turns", `{"turnId":"legacy","input":"legacy input"}`), 200)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, legacy+"/turns", ""), 200)
	requireSessionResponse(t, sessionAuthor(s, http.MethodGet, legacy+"/events", ""), 404)
	t.Log("拒绝请求未推进索引或会话序号，制品、模型调用与通知均为零，原有会话可续轮，审核角色仅见元数据")
}

func TestAgentSessionPilotRestartsWithoutReplayingInterruptedTurn(t *testing.T) {
	calls := make(chan []draftMessage, 4)
	var count atomic.Int32
	model := newSessionDraftModel(t, func(r *http.Request, messages []draftMessage) string {
		call := count.Add(1)
		calls <- messages
		if call == 1 {
			<-r.Context().Done()
			return ""
		}
		return "fixture recovered reply"
	})
	f := newSessionPilotFixture(t, model)
	s := f.server
	goal := sessionPilotGoal(t, s, "restart")
	path := "/api/dispatches/" + goal.Binding.DispatchID + "/messages"
	stop := startSessionPilot(t, s)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, `{"messageId":"A","text":"interrupted"}`), 202)
	sessionPilotModelCall(t, calls)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, `{"messageId":"B","text":"persisted"}`), 202)
	stop()
	client := f.log.Client()
	restarted := NewServer(store.New(client, f.log.StateStore(), f.log.Prefix()), client, s.Sess, "dapr")
	f.configure(t, restarted)
	startSessionPilot(t, restarted)
	input := sessionPilotModelCall(t, calls)
	if len(input) != 2 || input[1] != (draftMessage{"user", "persisted"}) {
		t.Fatal("重启后没有独立消费持久排队消息")
	}
	facts := sessionPilotWaitFacts(t, restarted.Log, goal.ID, 8)
	if count.Load() != 2 || facts[5].Type != store.FactSessionTurnFailed || facts[7].Type != store.FactSessionAppended {
		t.Fatalf("重启后的事实序错误：%v", sessionPilotTypes(facts))
	}
	var failure store.SessionTurnFailure
	if err := json.Unmarshal(facts[5].Payload, &failure); err != nil || !failure.Unknown || failure.MessageID != "A" || failure.Code != "SESSION_TURN_INTERRUPTED" {
		t.Fatalf("中断轮次未保留 Unknown：%v", err)
	}
	events := sessionAuthor(restarted, http.MethodGet, "/api/sessions/"+goal.ID+"/events", "")
	requireSessionResponse(t, events, 200)
	var page struct {
		Events []sessionEventPageRow `json:"events"`
	}
	if err := json.Unmarshal(events.Body.Bytes(), &page); err != nil || len(page.Events) != 6 || page.Events[3].Type != "error" ||
		page.Events[3].TurnID != "A" || !page.Events[3].Unknown || page.Events[3].Data["code"] != failure.Code {
		t.Fatalf("事件读取未保留轮次关联的 Unknown：%v", err)
	}
	t.Logf("执行器重装配后 A=%s(unknown=%v), B=%s, 非重复调用总数=%d", failure.Code, failure.Unknown, facts[7].Type, count.Load())
}

func TestSessionEventEvidenceExposesOnlyTypedSummary(t *testing.T) {
	// 检查读取契约的字段限制。试点执行器不生产这些测试夹具中的证据。
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, tt := range []struct {
		kind  string
		state string
		want  map[string]string
	}{
		{"tool", "completed", map[string]string{"evidenceId": "source-id", "name": "fixture", "state": "completed"}},
		{"artifact", "", map[string]string{"artifactId": "source-id", "kind": "fixture", "digest": digest}},
		{"decision", "resolved", map[string]string{"decisionId": "source-id", "level": "L2", "state": "resolved"}},
	} {
		event := store.SessionEventRecord{Kind: tt.kind, Evidence: store.SessionEvidence{
			ID: "source-id", Name: "fixture", State: tt.state, Level: "L2", Digest: digest,
		}}
		row, err := (&Server{}).sessionEventRow("fixture-session", event, false)
		if err != nil || !reflect.DeepEqual(row.Data, tt.want) {
			t.Fatalf("%s 事件数据超出授权字段：%v %v", tt.kind, row.Data, err)
		}
	}
}
