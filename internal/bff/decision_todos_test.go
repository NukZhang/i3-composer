package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 ISS-11「通知改为待办」的聚合投影（GET /api/decisions）。
//
// 判据只看账本事实与响应：页面拿到的 waiting / informing 必须能从会话账本重放出来，
// 而且「拍板后消失」必须是投影的结果——不是页面删了本地一条就算数。
// 所以最后一条用例先拍板，再读同一个接口，核对那条决策已经不在列表里，
// 同时核对账本上确实多了一条 decision.resolved（失败路径会同时看到条目还在）。

func decisionTodoList(t *testing.T, s *Server, role Role) decisionTodosView {
	t.Helper()
	reply := sessionFixtureRequest(s, http.MethodGet, "/api/decisions", "",
		role, role, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
	var out decisionTodosView
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func findTodo(rows []decisionTodo, id string) *decisionTodo {
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}

// TestDecisionTodosSplitWaitingAndInforming 核对两区的取数与分级：
// 等待中的 L2 进「等你拍板」，等待中的 L1 进「知会你」，L0 与已决不出现。
func TestDecisionTodosSplitWaitingAndInforming(t *testing.T) {
	s, _, goal := decisionFixture(t)
	// L2 必须带证据：复用 ISS-10 用例的合法证据夹具（已是 sha256 摘要）。
	list := decisionEvidenceFixture("diff-1")
	body, err := json.Marshal(map[string]any{
		"id": "D-L2", "level": "L2", "question": "能不能打 tag", "evidence": list,
	})
	if err != nil {
		t.Fatal(err)
	}
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""), string(body),
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)

	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-L1","level":"L1","question":"已生成草稿"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)

	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-L0","level":"L0","question":"编译与测试是否全绿"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)

	view := decisionTodoList(t, s, RoleDA)
	if view.Reading != decisionReadingRead {
		t.Fatalf("有可信会话时读取状态应是 read：%+v", view)
	}
	if got := findTodo(view.Waiting, "D-L2"); got == nil || got.Level != domain.DecisionLevelApprove || !got.Blocking {
		t.Fatalf("L2 应出现在等你拍板：%+v", view.Waiting)
	}
	if got := findTodo(view.Informing, "D-L1"); got == nil || got.Level != domain.DecisionLevelInform || !got.Informing {
		t.Fatalf("L1 应出现在知会你：%+v", view.Informing)
	}
	for _, rows := range [][]decisionTodo{view.Waiting, view.Informing} {
		if findTodo(rows, "D-L0") != nil {
			t.Fatal("L0 出生即已决，不该出现在待办里")
		}
	}
	// 待办必须带上出处：派发、会话与对话工作台的跳转。
	todo := findTodo(view.Waiting, "D-L2")
	if todo.DispatchID != goal.Binding.DispatchID || todo.SessionID != goal.ID ||
		todo.ProjectID != pilotProjectID || todo.ConversationHref == "" {
		t.Fatalf("待办缺少出处定位：%+v", todo)
	}
	// L2 必须带证据（否则请求根本发不出来），这里核对证据随投影一起返回。
	if len(todo.Evidence) != 1 || !todo.Evidence[0].Valid() {
		t.Fatalf("L2 待办应带回可核对的证据：%+v", todo.Evidence)
	}
}

// TestDecisionTodosDropAfterResolve 是「在对话页拍板后，此处对应项同时消失」的服务端判据。
//
// 页面不删除本地数组；它只重读这一个接口。所以这里只做两件事：
// 拍板前读一次、拍板后读一次，核对同一条决策从 waiting 里消失，账本多一条结论。
func TestDecisionTodosDropAfterResolve(t *testing.T) {
	s, _, goal := decisionFixture(t)
	list := decisionEvidenceFixture("diff-2")
	body, err := json.Marshal(map[string]any{
		"id": "D-L2", "level": "L2", "question": "能不能上生产", "evidence": list,
	})
	if err != nil {
		t.Fatal(err)
	}
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""), string(body),
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	if findTodo(decisionTodoList(t, s, RoleBA).Waiting, "D-L2") == nil {
		t.Fatal("拍板前应出现在等你拍板")
	}
	before := decisionFacts(t, s, goal.ID)

	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-L2/resolve"),
		`{"resolution":"approved","reason":"差异已核对"}`, RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)

	after := decisionTodoList(t, s, RoleBA)
	if findTodo(after.Waiting, "D-L2") != nil || findTodo(after.Informing, "D-L2") != nil {
		t.Fatal("拍板后这条决策仍出现在待办里")
	}
	// 一次拍板追加结论与续跑消息两条（Gitee #IL41ZH）；结论的归因仍只看 decision.resolved。
	facts := decisionFacts(t, s, goal.ID)
	if len(facts) != len(before)+2 || facts[len(before)].Type != store.FactDecisionResolved ||
		facts[len(before)].Actor != "SA" || facts[len(before)+1].Type != store.FactSessionSystemPosted {
		t.Fatalf("拍板应追加 decision.resolved 与续跑消息：%+v", facts[len(before):])
	}
	// 反证：重复拍板被拒（409），待办保持「已拍过就不在」的同一结论，账本不再增长。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-L2/resolve"),
		`{"resolution":"rejected","reason":"改主意了"}`, RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusConflict {
		t.Fatalf("重复拍板应 409：%d %s", reply.Code, reply.Body)
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(facts) {
		t.Fatal("被拒的重复拍板改写了账本")
	}
}

// TestDecisionTodosWithoutPilot 核对「读不到」不是「没有待办」：
// 未启用项目会话试点时读取状态是 unavailable；没有可信网关身份时是 forbidden，
// 两种都不把空列表伪装成「没有等你拍板的事」。
func TestDecisionTodosWithoutPilot(t *testing.T) {
	s, f, _ := decisionFixture(t)
	// 会话试点已启用，但这次请求没有带可信网关的接入凭据：读取状态必须是 forbidden，
	// 空列表不能被读成「没有等你拍板的事」。
	reply := sessionFixtureRequest(s, http.MethodGet, "/api/decisions", "", RoleBA, RoleBA, testSessionPrincipal, "")
	requireSessionResponse(t, reply, http.StatusOK)
	var out decisionTodosView
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Reading != decisionReadingForbidden || out.Reason == "" || len(out.Waiting) != 0 {
		t.Fatalf("缺可信身份时应如实说 forbidden：%+v", out)
	}
	// 未签名会话连读都不给：越权 403 且会话索引不变。
	before, err := f.log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil {
		t.Fatal(err)
	}
	reply = sessionFixtureRequest(s, http.MethodGet, "/api/decisions", "", "", RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusForbidden)
	after, err := f.log.Load(t.Context(), store.SessionPilotIndex)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("读待办改写了会话索引")
	}
}

// TestDecisionTodosUnavailableWithoutSessions 核对「项目会话试点未启用」时的读取状态：
// 本部署没有会话账本，如实回 unavailable 并说明原因，不伪装成空列表。
func TestDecisionTodosUnavailableWithoutSessions(t *testing.T) {
	h := newHarness(t)
	req := httptest.NewRequest(http.MethodGet, "/api/decisions", nil)
	cookie := httptest.NewRecorder()
	h.bff.Sess.Issue(cookie, RoleBA)
	req.AddCookie(cookie.Result().Cookies()[0])
	out := httptest.NewRecorder()
	h.bff.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusOK {
		t.Fatalf("HTTP %d：%s", out.Code, out.Body.String())
	}
	var view decisionTodosView
	if err := json.Unmarshal(out.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Reading != decisionReadingUnavailable || view.Reason == "" || len(view.Waiting) != 0 {
		t.Fatalf("未启用会话试点时应如实说 unavailable：%+v", view)
	}
}
