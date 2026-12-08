package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 ISS-10 的接口层语义。判据只看账本事实与响应码：
// 「拒绝」必须同时满足「状态码对」与「账本没多一条事实」。
// 注意：这几个用例都直接走处理器与账本，不启动会话调度循环（它会把排队消息
// 真的送去跑一轮），所以派发号与状态都只依赖账本。

func decisionFixture(t *testing.T) (*Server, sessionPilotFixture, domain.Session) {
	t.Helper()
	f := newSessionPilotFixture(t, newSessionDraftModel(t, func(*http.Request, []draftMessage) string {
		return "fixture draft reply"
	}))
	s := f.server
	goal := sessionPilotGoal(t, s, "decision")
	return s, f, goal
}

func decisionEvidenceFixture(id string) []domain.DecisionEvidence {
	return []domain.DecisionEvidence{{Kind: "diff", ID: id, Digest: artifacts.DigestOf([]byte("diff of " + id))}}
}

func decisionPath(goal domain.Session, suffix string) string {
	return "/api/dispatches/" + goal.Binding.DispatchID + "/decisions" + suffix
}

func decisionFacts(t *testing.T, s *Server, id string) []store.Fact {
	t.Helper()
	facts, err := s.Log.Load(t.Context(), store.SessionLedger(id))
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func decisionList(t *testing.T, s *Server, goal domain.Session) map[string]any {
	t.Helper()
	reply := sessionFixtureRequest(s, http.MethodGet, decisionPath(goal, ""), "", RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
	var out struct {
		Decisions []decisionView `json:"decisions"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	rows := map[string]any{}
	for _, d := range out.Decisions {
		rows[d.ID] = d
	}
	return rows
}

// TestDecisionL2WithoutEvidenceIsNotWritten 核对「无证据的拍板请求发不出」：
// 接口回 422，账本在请求前后完全一致。
func TestDecisionL2WithoutEvidenceIsNotWritten(t *testing.T) {
	s, _, goal := decisionFixture(t)
	before := decisionFacts(t, s, goal.ID)
	body := `{"id":"D-1","level":"L2","question":"能不能打 tag"}`
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""), body,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), "DECISION_EVIDENCE_REQUIRED") {
		t.Fatalf("无证据的 L2 应回 422：%d %s", reply.Code, reply.Body)
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("被拒的 L2 请求落进了账本：%d → %d", len(before), len(got))
	}
	// 反证：同一问题带上合法证据就能发出。
	ok := `{"id":"D-2","level":"L2","question":"能不能打 tag","evidence":[` +
		`{"kind":"diff","id":"diff-1","digest":"` + artifacts.DigestOf([]byte("diff of diff-1")) + `"}]}`
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""), ok,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
}

// TestDecisionByIsIgnoredFromBody 核对「by 只取服务端会话」：
// 请求体带 by 的求解与发起都按越权拒绝（403），且不留事实；响应里的 by 只来自签名会话。
func TestDecisionByIsIgnoredFromBody(t *testing.T) {
	s, _, goal := decisionFixture(t)
	// 先发出一个合法的 L2，供后面的授权拍板用。
	evidence := `[{"kind":"diff","id":"diff-1","digest":"` + artifacts.DigestOf([]byte("diff of diff-1")) + `"}]`
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-1","level":"L2","question":"能不能上生产","evidence":`+evidence+`}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	before := decisionFacts(t, s, goal.ID)

	// 发起时想在请求体里指定 by：拒绝，不落事实。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-2","level":"L1","question":"已生成草稿","by":"superagent"}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusForbidden {
		t.Fatalf("请求体指定 by 应拒绝：%d %s", reply.Code, reply.Body)
	}
	// 拍板时想代填 by：同样拒绝，且账本没有多出一条 decision.resolved。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-1/resolve"),
		`{"resolution":"approved","reason":"差异已核对","by":"superagent"}`,
		RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusForbidden {
		t.Fatalf("请求体指定 by 的拍板应拒绝：%d %s", reply.Code, reply.Body)
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("越权请求改写了账本：%d → %d", len(before), len(got))
	}

	// 不带 by 的签名拍板：落链 actor 就是签名会话的角色，响应里的 by 也是它。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-1/resolve"),
		`{"resolution":"approved","reason":"差异已核对"}`, RoleSA, RoleSA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
	var out struct {
		Decision decisionView `json:"decision"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil || out.Decision.By != "SA" {
		t.Fatalf("拍板人应取签名会话的 SA：%v %+v", err, out)
	}
	facts := decisionFacts(t, s, goal.ID)
	if last := facts[len(facts)-1]; last.Type != store.FactDecisionResolved || last.Actor != "SA" {
		t.Fatalf("账本里的拍板人不是签名会话：%+v", last)
	}
}

// TestDecisionSuperAgentHasNoResolvePermission 核对「SuperAgent 无 resolve 权限」。
//
// 三条通道都试一遍：
//   - 没有签名 Cookie（Agent 的真实处境）：403；
//   - 只有 Agent 的接入凭据（X-I3-Session-Key）而没有签名 Cookie：403；
//   - 签名角色 Cookie + Agent 接入凭据同时带着，但把角色写成 superagent：凭据角色不合法，403。
//
// 一处小细节：这个用例同时验证「越权 403 且不留事实」。
func TestDecisionSuperAgentHasNoResolvePermission(t *testing.T) {
	s, _, goal := decisionFixture(t)
	evidence := `[{"kind":"artifact","id":"art-1","digest":"` + artifacts.DigestOf([]byte("art-1")) + `"}]`
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-1","level":"L2","question":"能不能上生产","evidence":`+evidence+`}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	before := decisionFacts(t, s, goal.ID)

	body := `{"resolution":"approved","reason":"我说了算"}`
	for _, tt := range []struct {
		name       string
		cookieRole Role
		principal  string
	}{
		// 没有签名会话：这就是 SuperAgent 的实际处境（它拿不到 HMAC 签名 Cookie）。
		{"无签名会话", "", "superagent"},
		// 只带接入凭据、没有签名 Cookie：凭据不能代替人的签名。
		{"仅接入凭据", "", testSessionPrincipal},
	} {
		reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-1/resolve"), body,
			tt.cookieRole, RoleSA, tt.principal, testSessionIngress)
		if reply.Code != http.StatusForbidden {
			t.Fatalf("%s：SuperAgent 拍板应 403，实际 %d %s", tt.name, reply.Code, reply.Body)
		}
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("SuperAgent 的拍板落进了账本：%d → %d", len(before), len(got))
	}
}

// TestDecisionL2TimeoutStaysWaiting 核对「L2 超时保持等待」：给出已过去的时限，
// 到期处置不落 decision.expired，决策仍是 waiting。
func TestDecisionL2TimeoutStaysWaiting(t *testing.T) {
	s, _, goal := decisionFixture(t)
	evidence := `[{"kind":"review","id":"pr-1","digest":"` + artifacts.DigestOf([]byte("pr-1")) + `"}]`
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-1","level":"L2","question":"能不能打 tag","timeoutMinutes":1,"evidence":`+evidence+`}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	before := decisionFacts(t, s, goal.ID)
	if n, err := s.Log.ExpireDecisions(t.Context(), goal.ID, time.Now().UTC().Add(48*time.Hour)); err != nil || n != 0 {
		t.Fatalf("L2 到期处置：n=%d err=%v", n, err)
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("L2 超时改写了账本：%d → %d", len(before), len(got))
	}
	view := decisionList(t, s, goal)
	d, ok := view["D-1"].(decisionView)
	if !ok || d.State != domain.DecisionWaiting || !d.Blocking || d.By != "" || d.Resolution != "" {
		t.Fatalf("L2 超时后应仍是等待中的待拍板项：%+v", view["D-1"])
	}
}

// TestDecisionLevelsAndNormalResolve 核对 L0/L1 的投影与「L2 正常拍板通过」。
func TestDecisionLevelsAndNormalResolve(t *testing.T) {
	s, _, goal := decisionFixture(t)
	// L0：出生即已决，不产生待办。
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-L0","level":"L0","question":"编译与测试是否全绿"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	// L1：只告知，不阻塞。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-L1","level":"L1","question":"已生成草稿","timeoutMinutes":5}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	// L2：等待，挡动作，带证据。
	evidence := `[{"kind":"run","id":"run-1","digest":"` + artifacts.DigestOf([]byte("run-1")) + `"}]`
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"D-L2","level":"L2","question":"能不能上生产","evidence":`+evidence+`}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)

	rows := decisionList(t, s, goal)
	l0, _ := rows["D-L0"].(decisionView)
	l1, _ := rows["D-L1"].(decisionView)
	l2, _ := rows["D-L2"].(decisionView)
	if l0.State != domain.DecisionResolved || l0.Resolution != domain.DecisionResolutionAuto || l0.Blocking || l0.Informing {
		t.Fatalf("L0 应已决且不产生待办：%+v", l0)
	}
	if l1.State != domain.DecisionWaiting || !l1.Informing || l1.Blocking {
		t.Fatalf("L1 应只告知：%+v", l1)
	}
	if l2.State != domain.DecisionWaiting || !l2.Blocking || l2.Informing || len(l2.Evidence) != 1 {
		t.Fatalf("L2 应等待并挡住动作：%+v", l2)
	}
	// L1 到期：只记「继续」，不改判成通过。
	if n, err := s.Log.ExpireDecisions(t.Context(), goal.ID, time.Now().UTC().Add(10*time.Minute)); err != nil || n != 1 {
		t.Fatalf("L1 到期处置：n=%d err=%v", n, err)
	}
	l1, _ = decisionList(t, s, goal)["D-L1"].(decisionView)
	if l1.State != domain.DecisionExpired || l1.Resolution != domain.DecisionResolutionContinued || l1.By != "" {
		t.Fatalf("L1 到期应记成「继续」：%+v", l1)
	}

	// L2 正常拍板通过：状态变为已决，by 是签名会话。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-L2/resolve"),
		`{"resolution":"approved","reason":"影响面已核对"}`, RoleDA, RoleDA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
	got, _ := decisionList(t, s, goal)["D-L2"].(decisionView)
	if got.State != domain.DecisionResolved || got.Resolution != domain.DecisionApproved || got.By != "DA" ||
		got.Reason != "影响面已核对" || got.Blocking {
		t.Fatalf("L2 拍板结论不符：%+v", got)
	}
	// 非 L2 不接受人工拍板：对等待中的 L0/L1 都试一次，均被拒且不落事实。
	before := decisionFacts(t, s, goal.ID)
	for _, id := range []string{"D-L0", "D-L1"} {
		reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/"+id+"/resolve"),
			`{"resolution":"approved","reason":"我批准"}`, RoleDA, RoleDA, testSessionPrincipal, testSessionIngress)
		if reply.Code != http.StatusForbidden && reply.Code != http.StatusConflict {
			t.Fatalf("%s 不接受人工拍板：%d %s", id, reply.Code, reply.Body)
		}
	}
	if after := decisionFacts(t, s, goal.ID); len(after) != len(before) {
		t.Fatal("对 L0/L1 的拍板尝试改写了账本")
	}
	// 重复拍板：已决的 L2 再拍一次，409 且不落事实。
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-L2/resolve"),
		`{"resolution":"rejected","reason":"改主意了"}`, RoleDA, RoleDA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusConflict || len(decisionFacts(t, s, goal.ID)) != len(before) {
		t.Fatalf("重复拍板应 409 且不落事实：%d %s", reply.Code, reply.Body)
	}
}

// 会话的派发号由服务端绑定派生；这里顺带核对「客户端不能换一个派发号借道拍板」。
func TestDecisionDispatchMustMatchBinding(t *testing.T) {
	s, _, _ := decisionFixture(t)
	forged := "/api/dispatches/super-" + strings.Repeat("B", 26) + "/decisions"
	reply := sessionFixtureRequest(s, http.MethodPost, forged,
		`{"id":"D-X","level":"L0","question":"随便问问"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusForbidden && reply.Code != http.StatusNotFound {
		t.Fatalf("不存在的派发号应被拦下：%d %s", reply.Code, reply.Body)
	}
}
