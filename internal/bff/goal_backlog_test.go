package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGoalBacklogMaterialization(t *testing.T) {
	model := newSessionDraftModel(t, func(*http.Request, []draftMessage) string { return "fixture reply" })
	f := newSessionPilotFixture(t, model)
	s := f.server
	for _, unit := range []store.Unit{
		{ID: "goal-unit", Name: "目标单元", Proj: pilotProjectID, Kind: "pbc"},
		{ID: "same-project-unit", Name: "同项目单元", Proj: pilotProjectID, Kind: "pbc"},
		{ID: "other-project-unit", Name: "其他项目单元", Proj: "other", Kind: "pbc"},
	} {
		if _, err := f.log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "seed", unit); err != nil {
			t.Fatal(err)
		}
	}
	session := sessionPilotGoal(t, s, "materialize-goal")
	other := sessionPilotGoal(t, s, "another-goal")
	base := "/api/projects/" + pilotProjectID + "/goals"
	post := base + "/" + session.ID + "/backlog"
	read := base + "?session=" + session.ID
	command := fmt.Sprintf(`{"unitId":"goal-unit","dispatchId":%q,"title":"核对账单","accept":["当打开账单则显示金额"],"data":["fee.bill.amount"],"acceptBy":"业务验收","complyBy":"合规审查"}`, session.Binding.DispatchID)
	assertEmpty := func() {
		t.Helper()
		for _, ledger := range []string{"goal-unit", "same-project-unit", "other-project-unit", itemNumbersLog, store.DispatchLedger(session.Binding.GoalID)} {
			if facts := mustFacts(t, s, ledger); len(facts) != 0 {
				t.Errorf("确认前 %s 留下 %d 条事实", ledger, len(facts))
			}
		}
		if facts := sessionPilotFacts(t, f.log, session.ID); len(facts) != 2 {
			t.Errorf("已有 Goal 的初始化事实之外，留下了 %d 条事实", len(facts)-2)
		}
	}
	initial := sessionAuthor(s, http.MethodGet, read, "")
	requireSessionResponse(t, initial, 200)
	if !strings.Contains(initial.Body.String(), session.Binding.GoalID) || strings.Contains(initial.Body.String(), `"item":`) {
		t.Fatalf("未经确认应只显示 Goal：%s", initial.Body)
	}
	for _, principal := range []string{testSessionPrincipal, ""} {
		r := sessionFixtureRequest(s, http.MethodGet, "/api/projects", "", RoleBA, RoleBA, principal, testSessionIngress)
		requireSessionResponse(t, r, 200)
		available := strings.Contains(r.Body.String(), `"goalProject":"`+pilotProjectID+`"`)
		if available != (principal == testSessionPrincipal) {
			t.Fatalf("项目列表仅给受信会话标示 Goal 能力：%s", r.Body)
		}
	}
	for _, tc := range []struct {
		name, path, body, principal string
		role                        Role
		want                        int
	}{
		{"意图不清", post, strings.Replace(command, "当打开账单则显示金额", "优化一下", 1), testSessionPrincipal, RoleBA, 422},
		{"未签名", post, command, testSessionPrincipal, "", 403},
		{"另一位获准作者", post, command, "author-2", RoleBA, 403},
		{"审计角色", post, command, testSessionPrincipal, RoleDA, 403},
		{"其他项目", strings.Replace(post, pilotProjectID, "other", 1), command, testSessionPrincipal, RoleBA, 403},
		{"其他单元", post, strings.Replace(command, "goal-unit", "other-project-unit", 1), testSessionPrincipal, RoleBA, 403},
		{"其他协调作业", post, strings.Replace(command, session.Binding.DispatchID, other.Binding.DispatchID, 1), testSessionPrincipal, RoleBA, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := sessionFixtureRequest(s, http.MethodPost, tc.path, tc.body, tc.role, tc.role, tc.principal, testSessionIngress)
			requireSessionResponse(t, r, tc.want)
			assertEmpty()
		})
	}
	// 两个服务实例共用状态组件。进程内的互斥锁不能替代编号账与单元追加的 CAS。
	stateStore := "fake"
	if os.Getenv("I3_TEST_SESSION_DAPR_URL") != "" {
		stateStore = "statestore"
	}
	second := NewServer(store.New(s.Dapr, stateStore, f.log.Prefix()), s.Dapr, s.Sess, "dapr")
	f.configure(t, second)
	responses := make(chan *httptest.ResponseRecorder, 8)
	for i := range cap(responses) {
		server := s
		if i%2 == 1 {
			server = second
		}
		go func() { responses <- sessionAuthor(server, http.MethodPost, post, command) }()
	}
	for range cap(responses) {
		r := <-responses
		if (r.Code != 201 && r.Code != 200) || !strings.Contains(r.Body.String(), `"id":"US-01"`) {
			t.Fatalf("同参重试应返回同一编号：HTTP %d %s", r.Code, r.Body)
		}
	}
	for _, body := range []string{
		strings.Replace(command, "核对账单", "另外的标题", 1),
		strings.Replace(command, "goal-unit", "same-project-unit", 1),
	} {
		requireSessionResponse(t, sessionAuthor(s, http.MethodPost, post, body), 409)
	}
	if got := mustFacts(t, s, itemNumbersLog); len(got) != 1 {
		t.Fatalf("编号应只分配一次：%d", len(got))
	}
	facts := mustFacts(t, s, "goal-unit")
	if len(facts) != 1 || facts[0].Type != store.FactItemCreated || facts[0].Actor != "BA" || !strings.Contains(string(facts[0].Payload), session.ID) {
		t.Fatalf("关联应与工作项在一次追加里成立：%v", facts)
	}
	if len(mustFacts(t, s, "same-project-unit")) != 0 || len(sessionPilotFacts(t, f.log, session.ID)) != 2 {
		t.Fatal("重复或冲突请求写入了其他账本")
	}
	detail := "/api/items/US-01?pbc=goal-unit"
	authorized := sessionAuthor(s, http.MethodGet, detail, "")
	requireSessionResponse(t, authorized, 200)
	if !strings.Contains(authorized.Body.String(), `"conversationHref":"/conversation?project=iss02-project\u0026session=`+session.ID+`"`) {
		t.Fatalf("需求详情缺少反向入口：%s", authorized.Body)
	}
	for _, principal := range []string{"", "author-2"} {
		for _, path := range []string{detail, "/api/facts?pbc=goal-unit", "/api/state?pbc=goal-unit"} {
			r := sessionFixtureRequest(s, http.MethodGet, path, "", RoleBA, RoleBA, principal, testSessionIngress)
			requireSessionResponse(t, r, 200)
			if strings.Contains(r.Body.String(), session.ID) || strings.Contains(r.Body.String(), "conversationHref") {
				t.Fatalf("公开投影暴露私有关系：%s", path)
			}
		}
	}
	forbidden := sessionFixtureRequest(s, http.MethodGet, read, "", RoleBA, RoleBA, "author-2", testSessionIngress)
	requireSessionResponse(t, forbidden, 403)
	others := sessionFixtureRequest(s, http.MethodGet, base, "", RoleBA, RoleBA, "author-2", testSessionIngress)
	requireSessionResponse(t, others, 200)
	if strings.Contains(others.Body.String(), session.ID) {
		t.Fatal("项目 Goal 列表暴露其他主体的私有会话")
	}
	assertProgress := func(want string, active, pending int) {
		t.Helper()
		r := sessionAuthor(second, http.MethodGet, read, "")
		requireSessionResponse(t, r, 200)
		var projection struct {
			Goals []struct {
				ActiveDispatches int
				PendingDecisions int
				Item             struct{ ID, Progress, Href string }
			}
		}
		if err := json.Unmarshal(r.Body.Bytes(), &projection); err != nil || len(projection.Goals) != 1 {
			t.Fatalf("Goal 投影无法读回：%s", r.Body)
		}
		goal := projection.Goals[0]
		if goal.ActiveDispatches != active || goal.PendingDecisions != pending || goal.Item.ID != "US-01" || goal.Item.Progress != want || !strings.Contains(goal.Item.Href, "item=US-01") {
			t.Fatalf("进度必须可由工作项和作业事实核对：%s", r.Body)
		}
	}
	assertProgress("待领取", 0, 0)
	scope := store.DispatchScope{ProjectID: pilotProjectID, GoalID: session.Binding.GoalID,
		CoordinatorDispatchID: session.Binding.DispatchID, CoordinatorSessionID: session.ID, OwnerDigest: artifacts.DigestOf([]byte(testSessionPrincipal))}
	if _, err := f.log.RequestDispatch(t.Context(), scope, domain.DispatchRequest{ID: "worker-job", GoalID: scope.GoalID,
		UnitID: "goal-unit", Stage: "build", AgentID: "worker", SessionID: "private-worker-session"}); err != nil {
		t.Fatal(err)
	}
	assertProgress("待领取", 0, 0)
	if _, err := f.log.ClaimDispatch(t.Context(), scope, domain.DispatchClaim{DispatchID: "worker-job", JobID: "private-job",
		WorktreeID: "private-worktree", BaseSHA: strings.Repeat("a", 40)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Append(t.Context(), "goal-unit", store.FactItemRunStarted, "BA", map[string]string{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}
	decision := "/api/dispatches/" + session.Binding.DispatchID + "/decisions"
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, decision,
		`{"id":"notice","level":"L1","question":"草稿已就绪","timeoutMinutes":5}`), 201)
	assertProgress("执行中", 1, 0)
	evidence := artifacts.DigestOf([]byte("fixture check"))
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, decision,
		fmt.Sprintf(`{"id":"approval","level":"L2","question":"是否采用这版口径","evidence":[{"kind":"check","id":"demo-check","digest":%q}]}`, evidence)), 201)
	assertProgress("执行中", 1, 1)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, decision+"/approval/resolve",
		`{"resolution":"approved","reason":"已核对"}`), 200)
	assertProgress("执行中", 1, 0)
}
