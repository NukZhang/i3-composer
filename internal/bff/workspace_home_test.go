package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func wsReq(t *testing.T, handler http.Handler, role Role, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		cookie := httptest.NewRecorder()
		NewSessions([]byte("test-key")).Issue(cookie, role)
		req.AddCookie(cookie.Result().Cookies()[0])
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func ledgerLen(t *testing.T, st *store.Store, name string) int {
	t.Helper()
	facts, err := st.Load(t.Context(), name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return len(facts)
}

func TestWorkspaceMemberCRUDAndLedgerHistory(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	// 登记一个交付 Agent 供归属测试。
	if err := h.st.Ensure(ctx, agentsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, agentsLog, store.FactAgentDefined, "PA", domain.Agent{
		ID: "qa-agent", Name: "交付质检 Agent", Role: "质检", Product: true,
	}); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	handler := srv.Handler()

	// 创建团队工作空间（公开）。
	rec := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces", `{"name":"计费研发团队","use":"team"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create workspace = %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode workspace: %v %s", err, rec.Body.String())
	}
	wsID := created.ID

	// 未签名访客不能增删成员，且不写账本事实。
	beforeFacts := ledgerLen(t, h.st, projectsLog)
	if r := wsReq(t, handler, "", http.MethodPost, "/api/workspaces/"+wsID+"/members", `{"kind":"human","id":"BA"}`); r.Code != http.StatusForbidden {
		t.Fatalf("unsigned add member = %d, want 403", r.Code)
	}
	if got := ledgerLen(t, h.st, projectsLog); got != beforeFacts {
		t.Fatalf("403 must not append facts: before=%d after=%d", beforeFacts, got)
	}

	// 非法 Agent / 角色返回 400 且不写账本事实。
	if r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+wsID+"/members", `{"kind":"agent","id":"ghost-agent"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown agent = %d %s", r.Code, r.Body.String())
	}
	if r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+wsID+"/members", `{"kind":"human","id":"ROOT"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("invalid role = %d %s", r.Code, r.Body.String())
	}
	if got := ledgerLen(t, h.st, projectsLog); got != beforeFacts {
		t.Fatalf("400 must not append facts: before=%d after=%d", beforeFacts, got)
	}

	// 添加人（BA）+ 平台员工（x-fe）+ 交付 Agent（qa-agent）。
	for _, body := range []string{
		`{"kind":"human","id":"BA","access":"member","note":"业务需求负责人"}`,
		`{"kind":"agent","id":"x-fe","note":"全栈开发支持"}`,
		`{"kind":"agent","id":"qa-agent","note":"质检产物归属"}`,
	} {
		r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+wsID+"/members", body)
		if r.Code != http.StatusCreated {
			t.Fatalf("add member %s = %d %s", body, r.Code, r.Body.String())
		}
	}

	// 查询成员与历史。
	r := wsReq(t, handler, RolePA, http.MethodGet, "/api/workspaces/"+wsID+"/members", "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET members = %d %s", r.Code, r.Body.String())
	}
	var memResp struct {
		Members []store.WorkspaceMember      `json:"members"`
		History []store.WorkspaceMemberEvent `json:"history"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &memResp); err != nil {
		t.Fatal(err)
	}
	if len(memResp.Members) != 3 {
		t.Fatalf("members count = %d, want 3: %+v", len(memResp.Members), memResp.Members)
	}
	if len(memResp.History) != 3 || memResp.History[0].MemberID != "qa-agent" || memResp.History[2].MemberID != "BA" {
		t.Fatalf("history should be newest-first with 3 entries: %+v", memResp.History)
	}

	// 移除 Agent 成员 x-fe，核对列表与账本历史。
	del := wsReq(t, handler, RolePA, http.MethodDelete, "/api/workspaces/"+wsID+"/members/agent/x-fe?note=%E4%BB%BB%E5%8A%A1%E5%AE%8C%E6%88%90", "")
	if del.Code != http.StatusOK {
		t.Fatalf("delete member = %d %s", del.Code, del.Body.String())
	}
	var delResp struct {
		Members []store.WorkspaceMember      `json:"members"`
		History []store.WorkspaceMemberEvent `json:"history"`
	}
	if err := json.Unmarshal(del.Body.Bytes(), &delResp); err != nil {
		t.Fatal(err)
	}
	if len(delResp.Members) != 2 {
		t.Fatalf("members after delete = %+v", delResp.Members)
	}
	if len(delResp.History) != 4 || delResp.History[0].Action != "removed" || delResp.History[0].MemberID != "x-fe" {
		t.Fatalf("history top should be removal of x-fe: %+v", delResp.History)
	}
}

func TestWorkspaceHomeAggregationAndUnknownSemantics(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	handler := srv.Handler()

	// 1. 空工作空间：Agent 活跃态、待办 Issue、最近发布全部必须显式「判不了」，不得伪造或判绿。
	rec := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces", `{"name":"空团队空间","use":"team"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ws = %d %s", rec.Code, rec.Body.String())
	}
	var emptyWs struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &emptyWs)

	homeRec := wsReq(t, handler, RolePA, http.MethodGet, "/api/workspaces/"+emptyWs.ID+"/home", "")
	if homeRec.Code != http.StatusOK {
		t.Fatalf("GET empty home = %d %s", homeRec.Code, homeRec.Body.String())
	}
	var emptyHome struct {
		AgentActivity workspaceAgentActivitySection `json:"agentActivity"`
		Issues        workspaceIssuesSection        `json:"issues"`
		Releases      workspaceReleasesSection      `json:"releases"`
		Integrations  []workspaceIntegrationSlot    `json:"integrations"`
	}
	if err := json.Unmarshal(homeRec.Body.Bytes(), &emptyHome); err != nil {
		t.Fatal(err)
	}
	if !emptyHome.AgentActivity.Unknown || emptyHome.AgentActivity.StatusText != "判不了" {
		t.Fatalf("empty workspace agentActivity must be 判不了: %+v", emptyHome.AgentActivity)
	}
	if !emptyHome.Issues.Unknown || emptyHome.Issues.StatusText != "判不了" {
		t.Fatalf("empty workspace issues must be 判不了: %+v", emptyHome.Issues)
	}
	if !emptyHome.Releases.Unknown || emptyHome.Releases.StatusText != "判不了" {
		t.Fatalf("empty workspace releases must be 判不了: %+v", emptyHome.Releases)
	}
	if len(emptyHome.Integrations) == 0 {
		t.Fatal("expected integration slots")
	}
	for _, slot := range emptyHome.Integrations {
		if slot.Integrated || slot.Status != "not_integrated" || slot.StatusText != "未接入" {
			t.Fatalf("integration slot must explicitly say 未接入: %+v", slot)
		}
	}

	// 2. 注入真实账本数据 + 在跑 Worker + 失败发布批次，验证工作空间首页统一视角。
	if err := h.st.Ensure(ctx, agentsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, agentsLog, store.FactAgentDefined, "PA", domain.Agent{
		ID: "qa-agent", Name: "交付质检 Agent", Role: "质检", Product: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, agentsLog, store.FactAgentPublish, "PA", map[string]any{"agentId": "qa-agent", "ver": "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, agentsLog, store.FactAgentRollout, "PA", map[string]any{"agentId": "qa-agent", "pct": 50}); err != nil {
		t.Fatal(err)
	}

	// 归属两个平台员工（x-fe 将有实时在跑任务，x-ba 无记录应判不了）与交付 Agent（qa-agent）。
	for _, id := range []string{"x-fe", "x-ba", "qa-agent"} {
		if r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+emptyWs.ID+"/members", `{"kind":"agent","id":"`+id+`"}`); r.Code != http.StatusCreated {
			t.Fatalf("add agent %s = %d %s", id, r.Code, r.Body.String())
		}
	}

	// 在该工作空间内建项目和交付单元，写入两条工作项（一条普通待办，一条阻塞且来自 GitLab Issue）。
	pRes := postTestProject(handler, RolePA, "ws-home-p1", `{"name":"收费系统","ws":"`+emptyWs.ID+`"}`)
	if pRes.Code != http.StatusCreated {
		t.Fatalf("create proj = %+v", pRes)
	}
	uRec := wsReq(t, handler, RolePA, http.MethodPost, "/api/units", `{"id":"bill","name":"账单服务","kind":"pbc","proj":"`+pRes.ID+`"}`)
	if uRec.Code != http.StatusCreated {
		t.Fatalf("create unit = %d %s", uRec.Code, uRec.Body.String())
	}
	if _, err := h.st.Append(ctx, "bill", store.FactItemCreated, "PA", store.Item{
		ID: "US-101", Title: "支持账单分期", PT: 3, St: "todo", Owner: "BA", Kind: "Story", PBC: "bill", Run: "idea",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "bill", store.FactItemCreated, "PA", store.Item{
		ID: "US-102", Title: "修复回调并发问题", PT: 2, St: "doing", Owner: "x-fe", Kind: "Story", PBC: "bill", Run: "idea",
		Blocked: "等待接口口径确认", BlockedBy: "PA",
		Source:  &store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "acme/bill", Number: "42", State: "open"},
	}); err != nil {
		t.Fatal(err)
	}

	// 写入两条发布批次（1 条生效 + 1 条失败）。
	if err := h.st.Ensure(ctx, releasesLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, releasesLog, store.FactReleaseBatch, "DA", store.ReleaseBatch{
		ID: "rel-1", Proj: pRes.ID, Env: "SIT", Mode: "full", Status: "active", By: "DA", At: "12-23 10:00",
		Units: []store.ReleaseUnit{{ID: "bill", Name: "账单服务", Tag: "v1.0.0", Status: "deployed"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, releasesLog, store.FactReleaseBatch, "DA", store.ReleaseBatch{
		ID: "rel-2", Proj: pRes.ID, Env: "UAT", Mode: "full", Status: "failed", Reason: "健康检查超时", By: "DA", At: "12-23 11:00",
		Units: []store.ReleaseUnit{{ID: "bill", Name: "账单服务", Tag: "v1.0.1", Status: "rolledback"}},
	}); err != nil {
		t.Fatal(err)
	}

	// 注册 x-fe 实时在跑任务（同源于 /api/workers/activity）。
	finish := srv.BeginWorkerTask("x-fe", "bill", "US-102", "build", "构建账单服务", "test-model")
	defer finish(true, 128)

	fullRec := wsReq(t, handler, RolePA, http.MethodGet, "/api/workspaces/"+emptyWs.ID+"/home", "")
	if fullRec.Code != http.StatusOK {
		t.Fatalf("GET full home = %d %s", fullRec.Code, fullRec.Body.String())
	}
	var fullHome struct {
		AgentActivity workspaceAgentActivitySection `json:"agentActivity"`
		Issues        workspaceIssuesSection        `json:"issues"`
		Releases      workspaceReleasesSection      `json:"releases"`
	}
	if err := json.Unmarshal(fullRec.Body.Bytes(), &fullHome); err != nil {
		t.Fatal(err)
	}
	if fullHome.AgentActivity.Unknown || fullHome.AgentActivity.RunningCount != 1 || fullHome.AgentActivity.UnknownCount != 1 {
		t.Fatalf("agentActivity summary mismatch: %+v", fullHome.AgentActivity)
	}
	byAgent := map[string]workspaceAgentRow{}
	for _, a := range fullHome.AgentActivity.Items {
		byAgent[a.AgentID] = a
	}
	if !byAgent["x-fe"].Running || byAgent["x-fe"].StatusText != "运行中" || byAgent["x-fe"].CurrentTask == nil || byAgent["x-fe"].CurrentTask.ProjectID != pRes.ID {
		t.Fatalf("x-fe should be running in workspace: %+v", byAgent["x-fe"])
	}
	if !byAgent["x-ba"].Unknown || byAgent["x-ba"].StatusText != "判不了" {
		t.Fatalf("x-ba without runs must be 判不了: %+v", byAgent["x-ba"])
	}
	if byAgent["qa-agent"].Status != "published" || byAgent["qa-agent"].Rollout != 50 {
		t.Fatalf("qa-agent should reflect published rollout: %+v", byAgent["qa-agent"])
	}
	if fullHome.Issues.Unknown || fullHome.Issues.PendingCount != 2 || fullHome.Issues.BlockedCount != 1 || fullHome.Issues.RepoIssueCount != 1 {
		t.Fatalf("issues summary mismatch: %+v", fullHome.Issues)
	}
	if fullHome.Issues.Items[0].ID != "US-102" {
		t.Fatalf("blocked issue should sort first, got %s", fullHome.Issues.Items[0].ID)
	}
	if fullHome.Releases.Unknown || fullHome.Releases.Status != "failed" || fullHome.Releases.TotalCount != 2 || fullHome.Releases.FailedCount != 1 || len(fullHome.Releases.RecentFailures) != 1 {
		t.Fatalf("releases summary mismatch: %+v", fullHome.Releases)
	}
	if fullHome.Releases.RecentFailures[0].Reason != "健康检查超时" {
		t.Fatalf("failure reason mismatch: %+v", fullHome.Releases.RecentFailures[0])
	}
}

func TestPrivateWorkspaceAndProjectAccessEnforces403WithZeroFacts(t *testing.T) {
	h := newHarness(t)
	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	handler := srv.Handler()

	// 1. 创建一个公开空间 + 公开项目（用于确认既有公开功能不回归）。
	pubWsRec := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces", `{"name":"公开空间","use":"org"}`)
	if pubWsRec.Code != http.StatusCreated {
		t.Fatalf("create pub ws = %d %s", pubWsRec.Code, pubWsRec.Body.String())
	}
	var pubWs struct{ ID string `json:"id"` }
	_ = json.Unmarshal(pubWsRec.Body.Bytes(), &pubWs)
	pubProj := postTestProject(handler, RolePA, "pub-p1", `{"name":"公开项目","ws":"`+pubWs.ID+`"}`)
	if pubProj.Code != http.StatusCreated {
		t.Fatalf("create pub proj = %+v", pubProj)
	}

	// 2. PA 创建私有工作空间（自动加入 PA 为 admin），在其中建项目、单元与工作项。
	privWsRec := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces", `{"name":"机密团队","use":"team","private":true}`)
	if privWsRec.Code != http.StatusCreated {
		t.Fatalf("create priv ws = %d %s", privWsRec.Code, privWsRec.Body.String())
	}
	var privWs struct {
		ID      string `json:"id"`
		Private bool   `json:"private"`
	}
	_ = json.Unmarshal(privWsRec.Body.Bytes(), &privWs)
	if !privWs.Private || privWs.ID == "" {
		t.Fatalf("expected private workspace: %+v", privWs)
	}

	privProj := postTestProject(handler, RolePA, "priv-p1", `{"name":"核心财务改造","ws":"`+privWs.ID+`"}`)
	if privProj.Code != http.StatusCreated {
		t.Fatalf("PA create proj in private ws = %+v", privProj)
	}
	uRec := wsReq(t, handler, RolePA, http.MethodPost, "/api/units", `{"id":"ledger","name":"总账服务","kind":"pbc","proj":"`+privProj.ID+`"}`)
	if uRec.Code != http.StatusCreated {
		t.Fatalf("PA create unit in private proj = %d %s", uRec.Code, uRec.Body.String())
	}
	taskRec := wsReq(t, handler, RolePA, http.MethodPost, "/api/tasks?pbc=ledger", `{"title":"核算引擎"}`)
	if taskRec.Code != http.StatusCreated {
		t.Fatalf("PA create task in private unit = %d %s", taskRec.Code, taskRec.Body.String())
	}

	// 私有工作空间至少保留一名人类成员，不能删掉最后一个人类成员 PA。
	if r := wsReq(t, handler, RolePA, http.MethodDelete, "/api/workspaces/"+privWs.ID+"/members/human/PA", ""); r.Code != http.StatusBadRequest {
		t.Fatalf("removing last human from private ws = %d %s, want 400", r.Code, r.Body.String())
	}

	// 记录全部相关账本当前事实数，随后断言所有越权请求均返回 403 且零事实写入。
	snapProjects := ledgerLen(t, h.st, projectsLog)
	snapUnits := ledgerLen(t, h.st, unitsLog)
	snapUnit := ledgerLen(t, h.st, "ledger")
	snapReleases := ledgerLen(t, h.st, releasesLog)

	assertNoFactsWritten := func(label string) {
		t.Helper()
		if got := ledgerLen(t, h.st, projectsLog); got != snapProjects {
			t.Fatalf("%s wrote to projects log: %d -> %d", label, snapProjects, got)
		}
		if got := ledgerLen(t, h.st, unitsLog); got != snapUnits {
			t.Fatalf("%s wrote to units log: %d -> %d", label, snapUnits, got)
		}
		if got := ledgerLen(t, h.st, "ledger"); got != snapUnit {
			t.Fatalf("%s wrote to unit ledger log: %d -> %d", label, snapUnit, got)
		}
		if got := ledgerLen(t, h.st, releasesLog); got != snapReleases {
			t.Fatalf("%s wrote to releases log: %d -> %d", label, snapReleases, got)
		}
	}

	// 3. 非成员 BA（已签名）与未签名访客访问私有工作空间及私有项目各读写接口：全部 403 且不留事实！
	deniedCases := []struct {
		name   string
		role   Role
		method string
		path   string
		body   string
	}{
		{"BA读私有工作空间首页", RoleBA, http.MethodGet, "/api/workspaces/" + privWs.ID + "/home", ""},
		{"BA读私有工作空间成员", RoleBA, http.MethodGet, "/api/workspaces/" + privWs.ID + "/members", ""},
		{"BA往私有工作空间加成员", RoleBA, http.MethodPost, "/api/workspaces/" + privWs.ID + "/members", `{"kind":"human","id":"BA"}`},
		{"BA改私有工作空间可见性", RoleBA, http.MethodPatch, "/api/workspaces/" + privWs.ID + "/visibility", `{"private":false}`},
		{"BA在私有空间建项目", RoleBA, http.MethodPost, "/api/projects", `{"name":"越权项目","ws":"` + privWs.ID + `"}`},
		{"BA读私有项目概览", RoleBA, http.MethodGet, "/api/projects/" + privProj.ID + "/overview", ""},
		{"BA读私有项目BRD", RoleBA, http.MethodGet, "/api/brd?proj=" + privProj.ID, ""},
		{"BA写私有项目BRD", RoleBA, http.MethodPost, "/api/brd?proj=" + privProj.ID, `{"text":"# 越权"}`},
		{"BA建私有项目BRD草稿", RoleBA, http.MethodPost, "/api/projects/" + privProj.ID + "/brd", ""},
		{"BA归档私有项目", RoleBA, http.MethodPost, "/api/projects/" + privProj.ID + "/archive", `{"reason":"越权"}`},
		{"BA在私有项目建单元", RoleBA, http.MethodPost, "/api/units", `{"id":"hack","name":"越权单元","kind":"pbc","proj":"` + privProj.ID + `"}`},
		{"BA读私有单元状态", RoleBA, http.MethodGet, "/api/state?pbc=ledger", ""},
		{"BA往私有单元建任务", RoleBA, http.MethodPost, "/api/tasks?pbc=ledger", `{"title":"越权任务"}`},
		{"BA读私有项目在跑作业", RoleBA, http.MethodGet, "/api/live?project=" + privProj.ID, ""},
		{"匿名读私有项目概览", "", http.MethodGet, "/api/projects/" + privProj.ID + "/overview", ""},
		{"匿名读私有工作空间首页", "", http.MethodGet, "/api/workspaces/" + privWs.ID + "/home", ""},
	}
	for _, tc := range deniedCases {
		rec := wsReq(t, handler, tc.role, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: got %d (%s), want 403", tc.name, rec.Code, rec.Body.String())
		}
		assertNoFactsWritten(tc.name)
	}

	// 4. 列表接口对非成员 BA 过滤私有空间与私有项目，但公开空间和公开项目正常可见（无回归）。
	listRec := wsReq(t, handler, RoleBA, http.MethodGet, "/api/projects", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("BA GET /api/projects = %d", listRec.Code)
	}
	var listResp struct {
		Workspaces []store.Workspace  `json:"workspaces"`
		Projects   []store.ProjectRow `json:"projects"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	for _, w := range listResp.Workspaces {
		if w.ID == privWs.ID {
			t.Fatal("private workspace leaked in GET /api/projects for non-member")
		}
	}
	for _, p := range listResp.Projects {
		if p.ID == privProj.ID {
			t.Fatal("private project leaked in GET /api/projects for non-member")
		}
	}
	if _, ok := projectByID(listResp.Projects, pubProj.ID); !ok {
		t.Fatal("public project must remain visible to BA")
	}
	// BA 对公开项目仍可读可写（兼容性确认）。
	if r := wsReq(t, handler, RoleBA, http.MethodGet, "/api/projects/"+pubProj.ID+"/overview", ""); r.Code != http.StatusOK {
		t.Fatalf("BA read public project = %d %s", r.Code, r.Body.String())
	}

	// 5. PA 将 BA 加为 viewer（只读成员）：BA 可读，但写操作仍返回 403 且零事实。
	if r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+privWs.ID+"/members", `{"kind":"human","id":"BA","access":"viewer"}`); r.Code != http.StatusCreated {
		t.Fatalf("PA add BA viewer = %d %s", r.Code, r.Body.String())
	}
	if r := wsReq(t, handler, RoleBA, http.MethodGet, "/api/projects/"+privProj.ID+"/overview", ""); r.Code != http.StatusOK {
		t.Fatalf("viewer BA read private project = %d %s", r.Code, r.Body.String())
	}
	if r := wsReq(t, handler, RoleBA, http.MethodGet, "/api/workspaces/"+privWs.ID+"/home", ""); r.Code != http.StatusOK {
		t.Fatalf("viewer BA read private workspace home = %d %s", r.Code, r.Body.String())
	}
	snapProjects = ledgerLen(t, h.st, projectsLog)
	snapUnits = ledgerLen(t, h.st, unitsLog)
	snapUnit = ledgerLen(t, h.st, "ledger")
	if r := wsReq(t, handler, RoleBA, http.MethodPost, "/api/tasks?pbc=ledger", `{"title":"只读越权"}`); r.Code != http.StatusForbidden {
		t.Fatalf("viewer BA write task = %d, want 403", r.Code)
	}
	if r := wsReq(t, handler, RoleBA, http.MethodPost, "/api/workspaces/"+privWs.ID+"/members", `{"kind":"agent","id":"x-fe"}`); r.Code != http.StatusForbidden {
		t.Fatalf("viewer BA add member = %d, want 403", r.Code)
	}
	assertNoFactsWritten("viewer BA write")

	// 6. PA 将 BA 升级为 member：BA 与现有 Act 一致地可读写私有项目。
	if r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+privWs.ID+"/members", `{"kind":"human","id":"BA","access":"member"}`); r.Code != http.StatusCreated {
		t.Fatalf("PA upgrade BA member = %d %s", r.Code, r.Body.String())
	}
	if r := wsReq(t, handler, RoleBA, http.MethodPost, "/api/tasks?pbc=ledger", `{"title":"成员合法任务"}`); r.Code != http.StatusCreated {
		t.Fatalf("member BA write task = %d %s", r.Code, r.Body.String())
	}

	// 7. PA 移除 BA：BA 再次访问私有项目立刻恢复 403 且零事实。
	if r := wsReq(t, handler, RolePA, http.MethodDelete, "/api/workspaces/"+privWs.ID+"/members/human/BA", ""); r.Code != http.StatusOK {
		t.Fatalf("PA remove BA = %d %s", r.Code, r.Body.String())
	}
	snapProjects = ledgerLen(t, h.st, projectsLog)
	snapUnits = ledgerLen(t, h.st, unitsLog)
	snapUnit = ledgerLen(t, h.st, "ledger")
	if r := wsReq(t, handler, RoleBA, http.MethodGet, "/api/projects/"+privProj.ID+"/overview", ""); r.Code != http.StatusForbidden {
		t.Fatalf("removed BA read private project = %d, want 403", r.Code)
	}
	if r := wsReq(t, handler, RoleBA, http.MethodPost, "/api/tasks?pbc=ledger", `{"title":"移除后越权"}`); r.Code != http.StatusForbidden {
		t.Fatalf("removed BA write task = %d, want 403", r.Code)
	}
	assertNoFactsWritten("removed BA")

	// 8. 公开空间内单独标记 private:true 的项目：仅空间人类成员可访问，非成员返回 403 且零事实。
	if r := wsReq(t, handler, RolePA, http.MethodPost, "/api/workspaces/"+pubWs.ID+"/members", `{"kind":"human","id":"PA","access":"admin"}`); r.Code != http.StatusCreated {
		t.Fatalf("add PA to pub ws = %d %s", r.Code, r.Body.String())
	}
	pubPrivProj := postTestProject(handler, RolePA, "pub-priv-p1", `{"name":"公开空间内私有项目","ws":"`+pubWs.ID+`","private":true}`)
	if pubPrivProj.Code != http.StatusCreated {
		t.Fatalf("create private project in public ws = %+v", pubPrivProj)
	}
	snapProjects = ledgerLen(t, h.st, projectsLog)
	if r := wsReq(t, handler, RoleDA, http.MethodGet, "/api/projects/"+pubPrivProj.ID+"/overview", ""); r.Code != http.StatusForbidden {
		t.Fatalf("non-member DA read private project in public ws = %d, want 403", r.Code)
	}
	if r := wsReq(t, handler, RoleDA, http.MethodPost, "/api/projects/"+pubPrivProj.ID+"/archive", ""); r.Code != http.StatusForbidden {
		t.Fatalf("non-member DA archive private project in public ws = %d, want 403", r.Code)
	}
	if got := ledgerLen(t, h.st, projectsLog); got != snapProjects {
		t.Fatalf("non-member 403 wrote to projects log: %d -> %d", snapProjects, got)
	}
}
