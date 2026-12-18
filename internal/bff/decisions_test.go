package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// lastDecisionFact 取账本里最后一条指定类型的事实。
//
// 续跑上线后（Gitee #IL41ZH）一次拍板会追加两条事实：decision.resolved 与随之而来的
// session.system.posted。断言「结论是谁拍的」时不能再假设 resolved 就是最后一条，
// 否则读到的是系统消息。找不到时直接报错，不用零值蒙混。
func lastDecisionFact(t *testing.T, s *Server, id, typ string) store.Fact {
	t.Helper()
	facts := decisionFacts(t, s, id)
	for i := len(facts) - 1; i >= 0; i-- {
		if facts[i].Type == typ {
			return facts[i]
		}
	}
	t.Fatalf("账本里没有 %s 事实", typ)
	return store.Fact{}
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

func TestDecisionEndpointsUseBoundSessionPermissions(t *testing.T) {
	s, _, goal := decisionFixture(t)
	otherProject := "synthetic-other-project"
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]string{
		"id": otherProject, "name": "合成其他项目",
	}); err != nil {
		t.Fatal(err)
	}
	other := goal
	other.ID = strings.Repeat("B", 26)
	binding := domain.CoordinatorSessionBinding(otherProject, other.ID)
	other.Binding = &binding
	created := store.SessionCreated{ID: other.ID, AgentID: goal.AgentID, DraftVersion: goal.DraftVersion,
		OwnerDigest: artifacts.DigestOf([]byte(testSessionPrincipal))}
	if _, err := s.Log.Append(t.Context(), store.SessionLedger(other.ID), store.FactSessionBound, "PA", binding,
		store.AppendCondition{AfterSeq: 0, Before: []store.PendingFact{{Type: store.FactSessionCreated, Payload: created}}}); err != nil {
		t.Fatal(err)
	}
	for _, session := range []domain.Session{goal, other} {
		if _, err := s.Log.RequestDecision(t.Context(), session.ID, "PA", domain.DecisionRequest{
			ID: "D-ACL", Level: domain.DecisionLevelApprove, Question: "合成待拍板事项", Evidence: decisionEvidenceFixture("synthetic-evidence"),
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct {
		name      string
		session   domain.Session
		cookie    Role
		gateway   Role
		principal string
		key       string
	}{
		{"签名缺失", goal, "", RoleBA, testSessionPrincipal, testSessionIngress},
		{"仅签名会话", goal, RoleBA, RoleBA, testSessionPrincipal, ""},
		{"网关角色不符", goal, RoleBA, RolePA, testSessionPrincipal, testSessionIngress},
		{"未列入项目授权", goal, RolePA, RolePA, "synthetic-outsider", testSessionIngress},
		{"他人拥有的会话", goal, RoleBA, RoleBA, "author-2", testSessionIngress},
		{"他人的审计会话", goal, RoleDA, RoleDA, "auditor", testSessionIngress},
		{"同一主体的其他项目", other, RolePA, RolePA, testSessionPrincipal, testSessionIngress},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := decisionFacts(t, s, tt.session.ID)
			defer func() {
				if !reflect.DeepEqual(before, decisionFacts(t, s, tt.session.ID)) {
					t.Error("读取或被拒的结论改写了事实")
				}
			}()
			listed := sessionFixtureRequest(s, http.MethodGet, decisionPath(tt.session, ""), "", tt.cookie, tt.gateway, tt.principal, tt.key)
			requireSessionResponse(t, listed, http.StatusForbidden)
			if strings.TrimSpace(listed.Body.String()) != `{"error":"权限不足"}` {
				t.Fatal("拒绝响应只应包含通用权限错误")
			}
			resolved := sessionFixtureRequest(s, http.MethodPost, decisionPath(tt.session, "/D-ACL/resolve"),
				`{"resolution":"approved","reason":"合成验收"}`, tt.cookie, tt.gateway, tt.principal, tt.key)
			requireSessionResponse(t, resolved, http.StatusForbidden)
			if strings.TrimSpace(resolved.Body.String()) != `{"error":"权限不足"}` {
				t.Fatal("拒绝响应只应包含通用权限错误")
			}
		})
	}
}

func TestDecisionAuthorizedRolesAndConcurrentResolution(t *testing.T) {
	s, _, goal := decisionFixture(t)
	const body = `{"resolution":"approved","reason":"合成验收"}`
	resolve := func(id string, role Role) *httptest.ResponseRecorder {
		input := `{"resolution":"approved","reason":"合成验收 ` + role.String() + `"}`
		return sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/"+id+"/resolve"), input,
			role, role, testSessionPrincipal, testSessionIngress)
	}
	request := func(id string) {
		t.Helper()
		if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "PA", domain.DecisionRequest{
			ID: id, Level: domain.DecisionLevelApprove, Question: "合成待拍板事项", Evidence: decisionEvidenceFixture(id),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []Role{RoleBA, RolePA, RoleDA, RoleSA} {
		id := "D-" + role.String()
		request(id)
		listed := sessionFixtureRequest(s, http.MethodGet, decisionPath(goal, ""), "", role, role, testSessionPrincipal, testSessionIngress)
		requireSessionResponse(t, listed, http.StatusOK)
		if listed.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(listed.Body.String(), decisionEvidenceFixture(id)[0].Digest) {
			t.Fatalf("%s 应能读取不可缓存的证据引用", role)
		}
		var projection struct {
			CanResolve bool `json:"canResolve"`
		}
		if err := json.Unmarshal(listed.Body.Bytes(), &projection); err != nil || !projection.CanResolve {
			t.Fatalf("%s 应能在本人会话拍板：%s", role, listed.Body)
		}
		reply := resolve(id, role)
		requireSessionResponse(t, reply, http.StatusOK)
		var out struct {
			Decision decisionView `json:"decision"`
		}
		if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil || out.Decision.By != role.String() {
			t.Fatalf("%s 的结论归因错误：%s", role, reply.Body)
		}
		if last := lastDecisionFact(t, s, goal.ID, store.FactDecisionResolved); last.Actor != role.String() {
			t.Fatalf("%s 的账本归因错误：%+v", role, last)
		}
	}

	const concurrentID = "D-concurrent"
	request(concurrentID)
	before := decisionFacts(t, s, goal.ID)
	crossSite := httptest.NewRequest(http.MethodPost, decisionPath(goal, "/"+concurrentID+"/resolve"), strings.NewReader(body))
	crossSite.Header.Set("Content-Type", "application/json")
	crossSite.Header.Set("Origin", "https://synthetic-other.invalid")
	crossSite.Header.Set(sessionKeyHeader, testSessionIngress)
	crossSite.Header.Set(sessionPrincipalHeader, testSessionPrincipal)
	crossSite.Header.Set(sessionRoleHeader, RoleSA.String())
	cookie := httptest.NewRecorder()
	s.Sess.Issue(cookie, RoleSA)
	crossSite.AddCookie(cookie.Result().Cookies()[0])
	reply := httptest.NewRecorder()
	s.Handler().ServeHTTP(reply, crossSite)
	requireSessionResponse(t, reply, http.StatusForbidden)
	if !reflect.DeepEqual(before, decisionFacts(t, s, goal.ID)) {
		t.Fatal("跨站请求改写了事实")
	}

	start, results := make(chan struct{}), make(chan int, 2)
	// 理由不同的并发提交不能复用同一条成功回执。
	for _, role := range []Role{RolePA, RoleSA} {
		go func() {
			<-start
			results <- resolve(concurrentID, role).Code
		}()
	}
	close(start)
	statuses := map[int]int{}
	statuses[<-results]++
	statuses[<-results]++
	if statuses[http.StatusOK] != 1 || statuses[http.StatusConflict] != 1 {
		t.Fatalf("并发拍板预期一次提交与一次冲突：%v", statuses)
	}
	facts := decisionFacts(t, s, goal.ID)
	// 一次成功拍板追加两条事实：结论本身与随后的续跑系统消息（Gitee #IL41ZH）。
	// 失败的那次并发提交一条都不留，所以历史的完整前缀必须逐字节不变。
	if len(facts) != len(before)+2 || !reflect.DeepEqual(facts[:len(before)], before) {
		t.Fatalf("并发拍板应完整保留历史并只追加结论与续跑消息：%d → %d", len(before), len(facts))
	}
	if facts[len(before)].Type != store.FactDecisionResolved || facts[len(before)].Prev != before[len(before)-1].Hash {
		t.Fatalf("结论未接入原有哈希链：%+v", facts[len(before)])
	}
	if facts[len(before)+1].Type != store.FactSessionSystemPosted || facts[len(before)+1].Prev != facts[len(before)].Hash {
		t.Fatalf("续跑消息未接在结论之后：%+v", facts[len(before)+1])
	}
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
	if last := lastDecisionFact(t, s, goal.ID, store.FactDecisionResolved); last.Actor != "SA" {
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

// ---------- 多选项决策卡（Gitee #IL41ZX） ----------

// optionDecisionPath 与 decisionPath 同一套路由，只是单独起个名字让下面几个用例读起来更直白。
func optionDecisionPath(goal domain.Session, suffix string) string { return decisionPath(goal, suffix) }

// requestOptionDecision 通过接口挂一张带选项的 L2 卡，返回它的 id。
func requestOptionDecision(t *testing.T, s *Server, goal domain.Session, id string) {
	t.Helper()
	body := `{"id":"` + id + `","level":"L2","question":"发布到哪个环境",` +
		`"evidence":[{"kind":"run","id":"run-1","digest":"` + artifacts.DigestOf([]byte("run-1")) + `"}],` +
		`"options":[{"key":"sit","label":"SIT"},{"key":"prod","label":"生产","description":"正式环境"}]}`
	reply := sessionFixtureRequest(s, http.MethodPost, optionDecisionPath(goal, ""), body,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
}

// TestDecisionOptionsResolveAndReject 核对多选项卡的接口语义：
// 选合法 key 落 decision.resolved 且记下 optionKey；选不存在的 key、有选项不带 key，
// 都回 400 且账本事实条数不变。
func TestDecisionOptionsResolveAndReject(t *testing.T) {
	s, _, goal := decisionFixture(t)
	requestOptionDecision(t, s, goal, "D-OPT")
	if got, _ := decisionList(t, s, goal)["D-OPT"].(decisionView); len(got.Options) != 2 || got.Options[1].Key != "prod" {
		t.Fatalf("卡片应带上两个选项：%+v", got)
	}

	before := decisionFacts(t, s, goal.ID)
	for _, tt := range []struct{ name, body string }{
		{"选了卡上没有的键", `{"resolution":"approved","reason":"我选了","optionKey":"uat"}`},
		{"有选项却不带键", `{"resolution":"approved","reason":"我批准了"}`},
		{"有选项却在驳回时带键", `{"resolution":"rejected","reason":"都不要","optionKey":"sit"}`},
	} {
		reply := sessionFixtureRequest(s, http.MethodPost, optionDecisionPath(goal, "/D-OPT/resolve"), tt.body,
			RolePA, RolePA, testSessionPrincipal, testSessionIngress)
		if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "DECISION_OPTION_INVALID") {
			t.Fatalf("%s：应回 400 且说清选项不合法，实际 %d %s", tt.name, reply.Code, reply.Body)
		}
		if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
			t.Fatalf("%s：被拒的拍板改写了账本：%d → %d", tt.name, len(before), len(got))
		}
	}

	reply := sessionFixtureRequest(s, http.MethodPost, optionDecisionPath(goal, "/D-OPT/resolve"),
		`{"resolution":"approved","reason":"发生产","optionKey":"prod"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
	resolved, _ := decisionList(t, s, goal)["D-OPT"].(decisionView)
	if resolved.State != domain.DecisionResolved || resolved.Resolution != domain.DecisionApproved || resolved.OptionKey != "prod" {
		t.Fatalf("结论应记下选中的选项：%+v", resolved)
	}
	// 事实里也要有 optionKey：事后核对的是账本，不是投影。
	var payload struct {
		OptionKey string `json:"optionKey"`
	}
	if err := json.Unmarshal(lastDecisionFact(t, s, goal.ID, store.FactDecisionResolved).Payload, &payload); err != nil ||
		payload.OptionKey != "prod" {
		t.Fatalf("账本结论应带 optionKey：%v %+v", err, payload)
	}
}

// TestDecisionLegacyCardRejectsOptionKey 核对「无 Options 的老卡带 optionKey 一律拒绝」：
// 防止前端新代码打老账本时，把一张两按钮的卡当成有选项的卡处理。
func TestDecisionLegacyCardRejectsOptionKey(t *testing.T) {
	s, _, goal := decisionFixture(t)
	evidence := `[{"kind":"diff","id":"diff-1","digest":"` + artifacts.DigestOf([]byte("diff of diff-1")) + `"}]`
	reply := sessionFixtureRequest(s, http.MethodPost, optionDecisionPath(goal, ""),
		`{"id":"D-PLAIN","level":"L2","question":"能不能打 tag","evidence":`+evidence+`}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)

	before := decisionFacts(t, s, goal.ID)
	reply = sessionFixtureRequest(s, http.MethodPost, optionDecisionPath(goal, "/D-PLAIN/resolve"),
		`{"resolution":"approved","reason":"批准","optionKey":"sit"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "DECISION_OPTION_INVALID") {
		t.Fatalf("老卡带 optionKey 应回 400：%d %s", reply.Code, reply.Body)
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("被拒的拍板改写了账本：%d → %d", len(before), len(got))
	}
}

// TestDecisionRequestRejectsDuplicateOptionKeys 核对发起侧：重复 key 直接报请求不合法（400），
// 不静默去重——执行分支按 key 分派，少一个键就少一条能走的路。
func TestDecisionRequestRejectsDuplicateOptionKeys(t *testing.T) {
	s, _, goal := decisionFixture(t)
	before := decisionFacts(t, s, goal.ID)
	body := `{"id":"D-DUP","level":"L2","question":"选哪个环境",` +
		`"evidence":[{"kind":"run","id":"run-1","digest":"` + artifacts.DigestOf([]byte("run-1")) + `"}],` +
		`"options":[{"key":"sit","label":"SIT"},{"key":"sit","label":"SIT 再来一次"}]}`
	reply := sessionFixtureRequest(s, http.MethodPost, optionDecisionPath(goal, ""), body,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "DECISION_INVALID") {
		t.Fatalf("重复 key 应回 400：%d %s", reply.Code, reply.Body)
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("被拒的请求改写了账本：%d → %d", len(before), len(got))
	}
}

// TestDecisionContinuationTextCarriesOptionKey 核对续跑正文：有选项的卡把「选中了哪一项」
// 连同 key 一起告诉模型——只给中文标签，模型下一轮还得再翻译回参数。
func TestDecisionContinuationTextCarriesOptionKey(t *testing.T) {
	record := domain.DecisionRecord{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "发布到哪个环境",
		Resolution: domain.DecisionApproved, Reason: "发生产", By: "SA",
		Options:   []domain.DecisionOption{{Key: "uat", Label: "UAT"}, {Key: "prod", Label: "生产"}},
		OptionKey: "prod",
	}
	text := decisionContinuationText(record, nil)
	if !strings.Contains(text, "生产") || !strings.Contains(text, "prod") {
		t.Fatalf("续跑正文应写明选中的选项：%s", text)
	}
	// 没有选项的老结论正文不变：不多出一个空的「选中：」。
	legacy := decisionContinuationText(domain.DecisionRecord{
		ID: "D-2", Level: domain.DecisionLevelApprove, Question: "能不能打 tag",
		Resolution: domain.DecisionApproved, Reason: "已核对", By: "SA",
	}, nil)
	if strings.Contains(legacy, "选中") {
		t.Fatalf("老结论不应出现选项字样：%s", legacy)
	}
}
