package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 ISS-16 的接口层语义。三条验收各自落到一个用例：
//   - Agent 无法写入生效规则：TestRuleActivateDeniedForAgentAndGuest；
//   - 规则变更进哈希链、可回滚：TestRuleRollbackRestoresPreviousVersion（接口路径）；
//   - prompt 记录规则版本：TestRulePromptRecordsVersions。
//
// 「拒绝」必须同时满足「状态码对」与「账本没多一条事实」——只查状态码会漏掉
// 先落链再把错误报回去的实现。

func ruleProjectPath(suffix string) string {
	return "/api/projects/" + pilotProjectID + "/rules" + suffix
}

func ruleBody(id, text, dispatch string) string {
	body, err := json.Marshal(map[string]any{
		"id": id, "category": domain.RuleCategoryCaliber, "text": text, "dispatchId": dispatch,
	})
	if err != nil {
		panic(err)
	}
	return string(body)
}

// proposeRuleForTest 走接口提出一条规则，返回版本号。
func proposeRuleForTest(t *testing.T, s *Server, id, text, dispatch string) int {
	t.Helper()
	reply := sessionAuthor(s, http.MethodPost, ruleProjectPath(""), ruleBody(id, text, dispatch))
	requireSessionResponse(t, reply, http.StatusCreated)
	var out struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil || out.Version < 1 {
		t.Fatalf("提案回执缺少版本号：%v %s", err, reply.Body)
	}
	return out.Version
}

// approveRuleVersion 在协调会话里造一条已批准的 L2，证据指向规则这一版的摘要。
// 这正是「人审后生效」的凭据：没有它，激活请求发不出去。
// dispatch 必须与提案时的一致：摘要算的是整条提案，出处不同就是另一版内容。
func approveRuleVersion(t *testing.T, s *Server, goal domain.Session, decisionID, ruleID, dispatch, text string, version int) {
	t.Helper()
	digest := domain.RuleRequest{
		ProjectID: pilotProjectID, ID: ruleID, Category: domain.RuleCategoryCaliber,
		Text: text, DispatchID: dispatch,
	}.Digest()
	evidence := `[{"kind":"artifact","id":"` + ruleID + `:v` + itoa(version) + `","digest":"` + digest + `"}]`
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""),
		`{"id":"`+decisionID+`","level":"L2","question":"这条规则能不能生效","evidence":`+evidence+`}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	reply = sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/"+decisionID+"/resolve"),
		`{"resolution":"approved","reason":"规则已评审"}`, RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func projectFacts(t *testing.T, s *Server) []store.Fact {
	t.Helper()
	facts, err := s.Log.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// TestRuleActivateDeniedForAgentAndGuest 核对「Agent 无法写入生效规则」：
// 没有签名会话的调用（Guest / SuperAgent 的实际处境）在 act 闸上就被挡下，
// 回 403 且账本没有新增事实；带着合法拍板也不例外——凭证不是人的签名。
func TestRuleActivateDeniedForAgentAndGuest(t *testing.T) {
	s, _, goal := decisionFixture(t)
	proposeRuleForTest(t, s, "R-1", "计费口径以账单日为准", "dispatch-1")
	approveRuleVersion(t, s, goal, "D-1", "R-1", "dispatch-1", "计费口径以账单日为准", 1)
	before := len(projectFacts(t, s))
	body := `{"version":1,"dispatchId":"` + goal.Binding.DispatchID + `","decisionId":"D-1"}`
	// 无签名 Cookie：访客与 Agent 都是这个处境。
	reply := sessionFixtureRequest(s, http.MethodPost, ruleProjectPath("/R-1/activate"), body,
		"", RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusForbidden {
		t.Fatalf("无签名会话的生效应 403：%d %s", reply.Code, reply.Body)
	}
	// 回滚同样只认签名会话。
	reply = sessionFixtureRequest(s, http.MethodPost, ruleProjectPath("/R-1/rollback"), `{"reason":"撤销"}`,
		"", RolePA, testSessionPrincipal, testSessionIngress)
	if reply.Code != http.StatusForbidden {
		t.Fatalf("无签名会话的回滚应 403：%d %s", reply.Code, reply.Body)
	}
	if got := len(projectFacts(t, s)); got != before {
		t.Fatalf("越权请求改写了账本：%d → %d", before, got)
	}
	// 反证：同一请求带上签名会话就能生效。
	reply = sessionFixtureRequest(s, http.MethodPost, ruleProjectPath("/R-1/activate"), body,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusOK)
}

// TestRuleActivateRequiresApprovedDecision 核对「人审后生效」：
// 没有拍板、拍板被拒、拍板指向别的版本，一律 422 且账本不新增事实。
func TestRuleActivateRequiresApprovedDecision(t *testing.T) {
	s, _, goal := decisionFixture(t)
	proposeRuleForTest(t, s, "R-1", "计费口径以账单日为准", "dispatch-1")
	approveRuleVersion(t, s, goal, "D-1", "R-1", "dispatch-1", "计费口径以账单日为准", 1)
	before := len(projectFacts(t, s))
	// 没有拍板号。
	reply := sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/activate"), `{"version":1}`)
	if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), "RULE_DECISION_REQUIRED") {
		t.Fatalf("缺拍板的生效应 422：%d %s", reply.Code, reply.Body)
	}
	// 拍板号在会话账本里查不到。
	reply = sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/activate"),
		`{"version":1,"dispatchId":"`+goal.Binding.DispatchID+`","decisionId":"D-404"}`)
	if reply.Code != http.StatusNotFound {
		t.Fatalf("查不到的拍板应 404：%d %s", reply.Code, reply.Body)
	}
	// 拍板指向别的版本：证据摘要对不上，不能拿来给这一版生效。
	reply = sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/activate"),
		`{"version":2,"dispatchId":"`+goal.Binding.DispatchID+`","decisionId":"D-1"}`)
	if reply.Code != http.StatusNotFound && reply.Code != http.StatusUnprocessableEntity {
		t.Fatalf("拿别的版本的拍板生效应被拒：%d %s", reply.Code, reply.Body)
	}
	if got := len(projectFacts(t, s)); got != before {
		t.Fatalf("被拒的生效改写了账本：%d → %d", before, got)
	}
}

// TestRuleRollbackRestoresPreviousVersion 核对「可回滚」：v1 生效 → v2 生效 →
// 回滚 v2 → 接口读回的生效版本是 v1，回滚事实指回 v2 与 v1。
func TestRuleRollbackRestoresPreviousVersion(t *testing.T) {
	s, _, goal := decisionFixture(t)
	proposeRuleForTest(t, s, "R-1", "计费口径以账单日为准", "dispatch-1")
	approveRuleVersion(t, s, goal, "D-1", "R-1", "dispatch-1", "计费口径以账单日为准", 1)
	reply := sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/activate"),
		`{"version":1,"dispatchId":"`+goal.Binding.DispatchID+`","decisionId":"D-1"}`)
	requireSessionResponse(t, reply, http.StatusOK)

	// v2 改口径并生效。
	proposeRuleForTest(t, s, "R-1", "计费口径改为自然月", "dispatch-2")
	approveRuleVersion(t, s, goal, "D-2", "R-1", "dispatch-2", "计费口径改为自然月", 2)
	reply = sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/activate"),
		`{"version":2,"dispatchId":"`+goal.Binding.DispatchID+`","decisionId":"D-2"}`)
	requireSessionResponse(t, reply, http.StatusOK)

	// 没有理由的回滚发不出。
	before := len(projectFacts(t, s))
	reply = sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/rollback"), `{"reason":"  "}`)
	if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), "RULE_REASON_REQUIRED") {
		t.Fatalf("没有理由的回滚应 422：%d %s", reply.Code, reply.Body)
	}
	if got := len(projectFacts(t, s)); got != before {
		t.Fatalf("被拒的回滚改写了账本：%d → %d", before, got)
	}

	reply = sessionAuthor(s, http.MethodPost, ruleProjectPath("/R-1/rollback"), `{"reason":"新口径未评审"}`)
	requireSessionResponse(t, reply, http.StatusOK)
	var out struct {
		RolledBack       int `json:"rolledBack"`
		EffectiveVersion int `json:"effectiveVersion"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil ||
		out.RolledBack != 2 || out.EffectiveVersion != 1 {
		t.Fatalf("回滚回执不符：%v %s", err, reply.Body)
	}

	// 再读一遍经验卡：生效版本必须是 v1，正文回到原口径。
	reply = sessionAuthor(s, http.MethodGet, ruleProjectPath(""), "")
	requireSessionResponse(t, reply, http.StatusOK)
	var list struct {
		Rules []ruleView `json:"rules"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &list); err != nil || len(list.Rules) != 1 {
		t.Fatalf("经验卡读取失败：%v %s", err, reply.Body)
	}
	rule := list.Rules[0]
	if rule.EffectiveVersion != 1 || rule.Text != "计费口径以账单日为准" || !rule.Effective {
		t.Fatalf("回滚后应回到 v1：%+v", rule)
	}
	if v2 := rule.FindVersion(2); v2 == nil || v2.State != domain.RuleStateRolledBack ||
		v2.RollbackTo != 1 || v2.RollbackReason != "新口径未评审" {
		t.Fatalf("被回滚的 v2 记录不符：%+v", v2)
	}
	// 哈希链：规则事实首尾相接，序号连续。
	facts := projectFacts(t, s)
	for i := 1; i < len(facts); i++ {
		if facts[i].Prev != facts[i-1].Hash || facts[i].Seq != facts[i-1].Seq+1 {
			t.Fatalf("规则事实没有进哈希链：序号 %d", facts[i].Seq)
		}
	}
	last := facts[len(facts)-1]
	if last.Type != store.FactRuleRolledBack || last.Actor != "BA" {
		t.Fatalf("回滚事实不符：%+v", last)
	}
}

// TestRulePromptRecordsVersions 核对「prompt 记录规则版本」：
// 生效规则出现在发给模型的系统提示词里，同一轮落一条 rule.applied 印记。
func TestRulePromptRecordsVersions(t *testing.T) {
	calls := make(chan []draftMessage, 4)
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		calls <- messages
		return "fixture draft reply"
	})
	f := newSessionPilotFixture(t, model)
	s := f.server
	goal := sessionPilotGoal(t, s, "rules-prompt")
	// 直接走 store 落一条已生效规则：本用例核对的是 prompt，不重复验证拍板链路。
	req := domain.RuleRequest{ProjectID: pilotProjectID, ID: "R-1", Category: domain.RuleCategoryCaliber,
		Text: "计费口径以账单日为准", DispatchID: "dispatch-1"}
	if _, err := s.Log.ProposeRule(t.Context(), projectsLog, "PA", req); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.ActivateRule(t.Context(), projectsLog, "PA", pilotProjectID, "R-1", 1, "D-1"); err != nil {
		t.Fatal(err)
	}
	startSessionPilot(t, s)
	path := "/api/dispatches/" + goal.Binding.DispatchID + "/messages"
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, `{"messageId":"A","text":"这单怎么计费"}`), http.StatusAccepted)
	messages := sessionPilotModelCall(t, calls)
	if len(messages) < 2 || messages[0].Role != "system" {
		t.Fatalf("模型请求缺少系统提示词：%+v", messages)
	}
	system := messages[0].Content
	for _, want := range []string{"生效经验规则", "计费口径以账单日为准", "v1", "dispatch-1", "R-1=v1"} {
		if !strings.Contains(system, want) {
			t.Fatalf("系统提示词缺少 %q：\n%s", want, system)
		}
	}
	// 印记进账本：事后按项目能回答「这一轮用的是哪版规则」。
	// 印记在回复提交之后落链，所以这里等它出现，而不是读一次就断言。
	var view *store.RulesView
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		view, err = s.Log.LoadRules(t.Context(), projectsLog, pilotProjectID)
		if err != nil {
			t.Fatal(err)
		}
		if len(view.Applied) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(view.Applied) != 1 {
		t.Fatalf("应落一条规则印记：%d", len(view.Applied))
	}
	version, ok := view.Applied[0].Stamp.VersionOf("R-1")
	if !ok || version != 1 {
		t.Fatalf("印记里的版本不符：%+v", view.Applied[0])
	}
	// 反证：没有生效规则时系统提示词不出现规则区。
	empty, err := s.projectRulePrompt(t.Context(), "no-rules-project")
	if err != nil || empty.Block != "" || empty.Rules {
		t.Fatalf("没有规则的项目不应注入规则区：%+v %v", empty, err)
	}
}

// TestRuleProposeRejectsServerAssignedFields 核对「版本号与项目归属由服务端决定」：
// 请求体代填一律 403，且不落事实。
func TestRuleProposeRejectsServerAssignedFields(t *testing.T) {
	s := newHarness(t).bff
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]string{"id": pilotProjectID, "name": "规则验收"}); err != nil {
		t.Fatal(err)
	}
	before := len(projectFacts(t, s))
	for _, body := range []string{
		`{"id":"R-1","category":"caliber","text":"口径","dispatchId":"d-1","version":3}`,
		`{"id":"R-1","category":"caliber","text":"口径","dispatchId":"d-1","projectId":"other"}`,
	} {
		reply := sessionAuthor(s, http.MethodPost, ruleProjectPath(""), body)
		if reply.Code != http.StatusForbidden {
			t.Fatalf("代填服务端字段应 403：%d %s", reply.Code, reply.Body)
		}
	}
	if got := len(projectFacts(t, s)); got != before {
		t.Fatalf("越权提案改写了账本：%d → %d", before, got)
	}
	// 缺出处的提案回 422 并带出机器可读的 code。
	reply := sessionAuthor(s, http.MethodPost, ruleProjectPath(""),
		`{"id":"R-1","category":"caliber","text":"口径"}`)
	if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), "RULE_DISPATCH_REQUIRED") {
		t.Fatalf("缺出处的提案应 422：%d %s", reply.Code, reply.Body)
	}
}
