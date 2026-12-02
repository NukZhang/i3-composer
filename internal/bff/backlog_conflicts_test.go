package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"net/http/httptest"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 集中处理待确认项（#159）：冲突落账、答复留痕、拦发起执行。
// 判据都是账本里的事实与接口返回值，不看页面能不能打开。

const (
	conflictPRDFixture = "## US-001 登记领料逾期\n作为仓管员，我希望超期领料被冻结，以便控制损耗。\n" +
		"冻结期限：7 天\n- Task: 校验领料单\n\n## US-002 打印凭条\n作为仓管员，我希望打印凭条，以便交接留痕。\n"
	conflictATFixture = "## AC-001 超期领料被冻结\nStory: US-001\nGiven 领料单已超期\nWhen 仓管员提交领料\nThen 领料被冻结\n" +
		"冻结期限：10 天\n\n## AC-002 打印成功\nStory: US-002\nGiven 已领料\nWhen 打印凭条\nThen 留痕\n"
)

// signedReviewServer 返回一个认可签名会话、且 Dapr 走假件的处理器：
// 答复口与发起执行都要求会话是真的自己签出来的。
func signedReviewServer(t *testing.T, s *Server, fake *fakeDapr) (*Server, http.Handler) {
	t.Helper()
	ds := httptest.NewServer(fake)
	t.Cleanup(ds.Close)
	s = NewServer(s.Log, dapr.New(ds.URL), NewSessions([]byte("test-key")), "dapr")
	return s, s.Handler()
}

func itemOf(t *testing.T, s *Server, id string) store.Item {
	t.Helper()
	v, err := store.Project("fee", mustFacts(t, s, "fee"))
	if err != nil {
		t.Fatal(err)
	}
	it, ok := v.Items[id]
	if !ok {
		t.Fatalf("缺少工作项 %s", id)
	}
	return *it
}

func mustFacts(t *testing.T, s *Server, ledger string) []store.Fact {
	t.Helper()
	facts, err := s.Log.Load(t.Context(), ledger)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// signedRequest 用服务器自己的密钥签出会话发请求：答复口要求会话是真的自己签出来的，
// 与锁输入、发起生成同一条规矩。这里直接调处理器，路径参数由路由填，所以自己补齐。
func signedRequest(t *testing.T, s *Server, method, path string, role Role, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b)).WithContext(t.Context())
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "p1")
	req.SetPathValue("unitID", "fee")
	cookie := httptest.NewRecorder()
	s.Sess.Issue(cookie, role)
	req.AddCookie(cookie.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func answerPath(job store.BacklogGeneration, conflictID string) string {
	return backlogGenerationPath + "/" + job.ID + "/conflicts/" + conflictID + "/answer"
}

func TestBacklogAnswerClosesConflictAndKeepsInputs(t *testing.T) {
	s, _, handler, h := prototypeReviewFixture(t)
	job := conflictedBacklog(t, s, handler)
	conflict := job.Draft.Conflicts[0]
	s, handler = signedReviewServer(t, s, h)

	before, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	answer := signedRequest(t, s, http.MethodPost, answerPath(job, conflict.ID), RolePA,
		map[string]string{"text": "以 PRD 为准：超期 7 天冻结"})
	if answer.Code != http.StatusOK {
		t.Fatalf("答复应成功：%d %s", answer.Code, answer.Body)
	}
	var saved struct {
		ID, By, At, Text string
	}
	if err := json.Unmarshal(answer.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.By != string(RolePA) || saved.At == "" || saved.Text == "" {
		t.Fatalf("答复要记答复人、时间与文字：%s", answer.Body)
	}
	// 答复只落一条事实：输入版本线不被改写。
	after, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before)+1 || after[len(after)-1].Type != store.FactBacklogConflictAnswered {
		t.Fatalf("答复应只落一条 backlog.conflict.answered：%s", after[len(after)-1].Type)
	}

	// 详情里的待确认项变成已答复，阻塞清单清空。
	detail := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath+"/"+job.ID, RoleBA, nil, http.StatusOK)
	var view struct {
		Draft struct {
			Conflicts []domain.BacklogConflict `json:"conflicts"`
		} `json:"draft"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Draft.Conflicts) != 1 || view.Draft.Conflicts[0].Status != domain.BacklogConflictClosed ||
		!strings.Contains(view.Draft.Conflicts[0].Reason, "以 PRD 为准") {
		t.Fatalf("答复后待确认项应关闭：%s", detail.Body)
	}
	answers, err := backlogAnswersIn(after)
	if err != nil {
		t.Fatal(err)
	}
	if len(domain.BlockingBacklogConflicts(domain.ApplyBacklogAnswers(job.Draft.Conflicts, answers))) != 0 {
		t.Fatal("已答复的阻塞项不应继续拦执行")
	}
}

// conflictedBacklog 用带冲突的输入生成一份草稿，并把冲突写进生成结果。
func conflictedBacklog(t *testing.T, s *Server, handler http.Handler) store.BacklogGeneration {
	t.Helper()
	backlogReadyDrafts(t, s.Log)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", conflictPRDFixture)
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.2", "draft", conflictATFixture)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	got := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA,
		map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(got.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	s.StartBacklog = func(context.Context, string, wf.BacklogGenerationInput) error { return nil }
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA,
		map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash}, http.StatusAccepted)
	registry, err := s.Log.Load(t.Context(), unitsLog)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ProjectBacklogGenerations("p1", "fee", unitsLog, registry, facts)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("生成任务应有且只有一条：%+v，%v", jobs, err)
	}
	job := jobs[0]
	sources, err := s.BacklogGenerationSources(t.Context(), s.Log, job.BacklogGenerationRequest)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := domain.GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan, checks)
	conflicts, err := domain.DetectBacklogConflicts(sources, plan, checks)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("夹具应有 1 条冲突：%+v", conflicts)
	}
	draft.Conflicts = conflicts
	finished, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, job.BacklogGenerationRequest,
		store.BacklogGenerationResult{Draft: &draft})
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != store.BacklogGenerationGenerated || finished.Draft == nil || len(finished.Draft.Conflicts) == 0 {
		t.Fatalf("生成结果应带上冲突：%+v", finished)
	}
	return finished
}

// 阻塞待确认项没答复就发起执行要拦下，且不留 item.run.started（#159）。
func TestRunItemBlockedByUnansweredConflict(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := conflictedBacklog(t, s, handler)
	conflict := job.Draft.Conflicts[0]
	seedItem(t, s.Log, store.Item{
		ID: "US-02", Title: "超期领料冻结", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Accept: []string{"当领料单超期 7 天，则领料被冻结（冻结期限）"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	// 答复口要求签名会话；发起执行还要调 sidecar，所以让假件单独跑一个服务再换服务器。
	s, handler = signedReviewServer(t, s, fake)
	ledgerBefore, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if blockers, err := s.backlogBlockingConflicts(httptest.NewRequest(http.MethodPost, "/", nil), "fee", itemOf(t, s, "US-02")); err != nil || len(blockers) == 0 {
		t.Fatalf("夹具应能查到阻塞项：%+v %v", blockers, err)
	}
	run := backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusBadRequest)
	if !strings.Contains(run.Body.String(), conflict.ID) || !strings.Contains(run.Body.String(), "冻结期限") {
		t.Fatalf("拒绝要说清是哪条待确认项、哪条口径：%s", run.Body)
	}
	ledgerAfter, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if fake.tookCall("startWorkflow") || fake.tookCall("raiseEvent") {
		t.Fatal("被拦下的发起不该调 sidecar")
	}
	var rejected bool
	for _, fact := range ledgerAfter[len(ledgerBefore):] {
		if fact.Type == store.FactItemRunStarted {
			t.Fatal("被拦下的发起不该落 item.run.started")
		}
		if fact.Type == store.FactItemAdmitRejected {
			rejected = true
		}
	}
	if !rejected {
		t.Fatalf("拒绝要留痕：%+v", ledgerAfter[len(ledgerBefore):])
	}

	// 答复之后同一条工作项可以发起。确认前先把这一版固定下来（#160）：
	// 只有已确认版本能执行，两条拦截各自独立，这里核对的是待确认项那一条。
	answer := signedRequest(t, s, http.MethodPost, answerPath(job, conflict.ID), RolePA,
		map[string]string{"text": "以 PRD 为准：超期 7 天冻结"})
	if answer.Code != http.StatusOK {
		t.Fatalf("答复应成功：%d %s", answer.Code, answer.Body)
	}
	confirmBacklog(t, s, handler, job.ID)
	backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusAccepted)
}

// 与这次执行验收口径无关的待确认项不该把工作项一并卡住。
func TestRunItemIgnoresUnrelatedConflict(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	// 答复口要求签名会话；发起执行还要调 sidecar，所以让假件单独跑一个服务再换服务器。
	s, handler = signedReviewServer(t, s, fake)
	job := conflictedBacklog(t, s, handler)
	// 答复口要求签名会话；发起执行还要调 sidecar，所以让假件单独跑一个服务再换服务器。
	s, handler = signedReviewServer(t, s, fake)
	seedItem(t, s.Log, store.Item{
		ID: "US-03", Title: "打印凭条", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Accept: []string{"当领料已完成 1 次，则打印凭条"}, Data: []string{"fee.claim.print"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	// 待确认项与这次执行无关；版本要先确认才能执行（#160）。先把这条待确认项答复掉，
	// 好让「无关的冲突不拦 US-03」成为唯一被核对的条件。
	reply := signedRequest(t, s, http.MethodPost, answerPath(job, job.Draft.Conflicts[0].ID), RolePA,
		map[string]string{"text": "以 PRD 为准：超期 7 天冻结"})
	if reply.Code != http.StatusOK {
		t.Fatalf("答复应成功：%d %s", reply.Code, reply.Body)
	}
	confirmBacklog(t, s, handler, job.ID)
	backlogRequest(t, handler, http.MethodPost, "/api/items/US-03/run?pbc=fee", RoleDA, nil, http.StatusAccepted)
}

func TestBacklogAnswerRejectsUnknownConflict(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := conflictedBacklog(t, s, handler)
	// 答复口要求签名会话；发起执行还要调 sidecar，所以让假件单独跑一个服务再换服务器。
	s, handler = signedReviewServer(t, s, fake)
	for _, c := range []struct {
		id   string
		role Role
		text string
		code int
	}{
		{"CF-00000000", RolePA, "以 PRD 为准", http.StatusNotFound},
		{job.Draft.Conflicts[0].ID, RolePA, "  ", http.StatusBadRequest},
		{job.Draft.Conflicts[0].ID, RoleDA, "以 PRD 为准", http.StatusForbidden},
	} {
		got := signedRequest(t, s, http.MethodPost, answerPath(job, c.id), c.role, map[string]string{"text": c.text})
		if got.Code != c.code {
			t.Fatalf("%s %s：%d %s", c.id, c.role, got.Code, got.Body)
		}
	}
}
