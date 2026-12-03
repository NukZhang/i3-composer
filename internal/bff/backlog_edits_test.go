package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 草稿修订与确认（US-018 / #160）：改哪几列、保存出新一版、确认锁住版本与输入快照，
// 以及「只有已确认版本可进入执行」。判据是账本事实与接口返回，不看页面。

func editPath(jobID string) string {
	return "/api/projects/p1/units/fee/backlog-generations/" + jobID + "/edits"
}

func confirmPath(jobID string) string {
	return "/api/projects/p1/units/fee/backlog-generations/" + jobID + "/confirmation"
}

// editableBacklog 建好一份能确认的草稿：等待打 tag 之外的核对清单全绿（#160）。
// 冲突夹具里那条待确认项先答复掉，好让「确认」这件事本身可以被单独核对。
func editableBacklog(t *testing.T, s *Server, handler http.Handler) store.BacklogGeneration {
	t.Helper()
	job := conflictedBacklog(t, s, handler)
	answer := signedRequest(t, s, http.MethodPost, answerPath(job, job.Draft.Conflicts[0].ID), RolePA,
		map[string]string{"text": "以 PRD 为准：超期 7 天冻结"})
	if answer.Code != http.StatusOK {
		t.Fatalf("答复应成功：%d %s", answer.Code, answer.Body)
	}
	return job
}

// confirmBacklog 走接口确认一版草稿，成功时返回确认后的详情。
func confirmBacklog(t *testing.T, s *Server, handler http.Handler, jobID string) map[string]any {
	t.Helper()
	got := signedRequest(t, s, http.MethodPost, confirmPath(jobID), RolePA, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("确认应成功：%d %s", got.Code, got.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(got.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if confirmed, _ := out["confirmed"].(bool); !confirmed {
		t.Fatalf("确认之后详情要说已确认：%s", got.Body)
	}
	return out
}

type draftView struct {
	Revision         int                        `json:"revision"`
	Saved            bool                       `json:"saved"`
	Confirmed        bool                       `json:"confirmed"`
	ConfirmedCurrent bool                       `json:"confirmedCurrent"`
	ConfirmedBy      string                     `json:"confirmedBy"`
	Check            domain.BacklogConfirmCheck `json:"check"`
	Stories          []domain.BacklogStory      `json:"stories"`
	Tasks            []domain.BacklogTask       `json:"tasks"`
	Tests            []domain.BacklogTest       `json:"tests"`
	Conflicts        []domain.BacklogConflict   `json:"conflicts"`
}

func readDraft(t *testing.T, s *Server, jobID string) draftView {
	t.Helper()
	got := signedRequest(t, s, http.MethodGet,
		"/api/projects/p1/units/fee/backlog-generations/"+jobID, RolePA, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("读草稿应成功：%d %s", got.Code, got.Body)
	}
	var body struct {
		Draft draftView `json:"draft"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Draft
}

func storyByID(t *testing.T, draft draftView, id string) domain.BacklogStory {
	t.Helper()
	for _, story := range draft.Stories {
		if story.ID == id {
			return story
		}
	}
	t.Fatalf("草稿里没有 Story %s", id)
	return domain.BacklogStory{}
}

// 保存修订：生成新一版草稿（修订事实），核对清单仍然给出。
func TestBacklogEditSavesAndRevisesDraft(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	before := readDraft(t, s, job.ID)
	if before.Confirmed || before.ConfirmedCurrent || before.Saved {
		t.Fatalf("还没改过、没确认过：%+v", before)
	}
	if !before.Check.Eligible {
		t.Fatalf("缺口与待确认项都处理过的草稿应当可以确认：%+v", before.Check)
	}

	ledgerBefore := len(mustFacts(t, s, "fee"))
	got := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"stories": map[string]any{"US-002": map[string]any{"title": "打印小票", "priority": "P0"}},
	}})
	if got.Code != http.StatusOK {
		t.Fatalf("保存修订应成功：%d %s", got.Code, got.Body)
	}
	var saved struct {
		Revision int       `json:"revision"`
		State    string    `json:"state"`
		Draft    draftView `json:"draft"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.State != "saved" || saved.Revision < 1 || !saved.Draft.Saved {
		t.Fatalf("保存之后应当是「已保存」并带修订序号：%s", got.Body)
	}
	story := storyByID(t, readDraft(t, s, job.ID), "US-002")
	if story.Title != "打印小票" || story.Priority != "P0" {
		t.Fatalf("修订没落到当前版本：%+v", story)
	}
	// 生成结果原样留在账本里：修订是另一条事实，不是改写原来的草稿。
	facts := mustFacts(t, s, "fee")
	if len(facts) != ledgerBefore+1 || facts[len(facts)-1].Type != store.FactBacklogGenerationEdited {
		t.Fatalf("一次保存应当只多一条修订事实：%+v", facts[ledgerBefore:])
	}
	var first store.BacklogGeneration
	for _, candidate := range mustGenerations(t, s) {
		first = candidate
	}
	if first.Draft.Stories[1].Title == "打印小票" {
		t.Fatal("生成结果被改写了：修订应当另记一条事实")
	}
}

func mustGenerations(t *testing.T, s *Server) []store.BacklogGeneration {
	t.Helper()
	registry := mustFacts(t, s, unitsLog)
	jobs, err := store.ProjectBacklogGenerations("p1", "fee", unitsLog, registry, mustFacts(t, s, "fee"))
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

// 没确认的草稿不能进入代码执行；确认之后放行，确认后再改又要重新确认。
func TestRunItemRequiresConfirmedBacklog(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	seedItem(t, s.Log, store.Item{
		ID: "US-02", Title: "打印凭条", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Accept: []string{"当领料已完成 1 次，则打印凭条留痕"}, Data: []string{"fee.claim.print"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	s, handler = signedReviewServer(t, s, fake)

	blocked := backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusBadRequest)
	if !strings.Contains(blocked.Body.String(), "还没有确认") || !strings.Contains(blocked.Body.String(), job.ID) {
		t.Fatalf("拒绝要点名这次生成还没确认：%s", blocked.Body)
	}
	if fake.tookCall("startWorkflow") {
		t.Fatal("未确认的版本不该调 sidecar")
	}

	confirmBacklog(t, s, handler, job.ID)
	view := readDraft(t, s, job.ID)
	if !view.Confirmed || !view.ConfirmedCurrent || view.ConfirmedBy != "PA" {
		t.Fatalf("确认之后详情要标已确认与确认人：%+v", view)
	}
	backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusAccepted)

	// 确认后又改了一版：已确认的不再是当前版本，执行要等新版本再确认。
	if got := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"stories": map[string]any{"US-002": map[string]any{"priority": "P1"}},
	}}); got.Code != http.StatusOK {
		t.Fatalf("第二次保存应成功：%d %s", got.Code, got.Body)
	}
	ledger := mustFacts(t, s, "fee")
	if last := ledger[len(ledger)-1]; last.Type != store.FactBacklogGenerationEdited {
		t.Fatalf("生成结果不该被改写：%+v", last)
	}
	stale := readDraft(t, s, job.ID)
	if !stale.Confirmed || stale.ConfirmedCurrent {
		t.Fatalf("确认之后又保存，已确认版本就不再是当前版本：%+v", stale)
	}
}

// 确认前列出问题、且不改状态：结构错误、阻塞待确认项、无验收 Story 都要点名。
func TestBacklogConfirmListsIssuesAndStaysUnconfirmed(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := conflictedBacklog(t, s, handler)
	s, handler = signedReviewServer(t, s, fake)
	detail := readDraft(t, s, job.ID)
	if detail.Confirmed {
		t.Fatal("还没确认就说已确认")
	}
	var blocking, unmapped bool
	for _, issue := range detail.Check.Issues {
		switch issue.Category {
		case "blocking":
			blocking = blocking || strings.Contains(issue.Reason, job.Draft.Conflicts[0].ID)
		case "unmapped":
			unmapped = true
		}
	}
	// 夹具的两条 Story 都挂了验收用例：清单里只该剩下那条没答复的阻塞待确认项。
	if detail.Check.Eligible || !blocking || unmapped || len(detail.Check.Issues) != 1 {
		t.Fatalf("核对清单应只列阻塞待确认项：%+v", detail.Check)
	}

	ledgerBefore := len(mustFacts(t, s, "fee"))
	got := signedRequest(t, s, http.MethodPost, confirmPath(job.ID), RolePA, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("确认请求本身应被受理：%d %s", got.Code, got.Body)
	}
	var out struct {
		Confirmed bool      `json:"confirmed"`
		Draft     draftView `json:"draft"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Confirmed || out.Draft.Confirmed || out.Draft.Check.Eligible {
		t.Fatalf("核对不过就不能变成已确认：%s", got.Body)
	}
	if len(mustFacts(t, s, "fee")) != ledgerBefore {
		t.Fatal("核对不过的确认不该留下确认事实")
	}

	// 修订挂到不存在的 Story 上：整张拒收，账本不变。
	ledgerBefore = len(mustFacts(t, s, "fee"))
	bad := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"stories": map[string]any{"US-404": map[string]any{"title": "不存在的故事"}},
	}})
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "US-404") {
		t.Fatalf("修订到不存在的对象应当被拒并点名：%d %s", bad.Code, bad.Body)
	}
	if len(mustFacts(t, s, "fee")) != ledgerBefore {
		t.Fatal("被拒的修订不该落账")
	}

	// DA 没有 Backlog 视角：修订与确认都 403，账本留空。
	for _, path := range []string{editPath(job.ID), confirmPath(job.ID)} {
		forbidden := signedRequest(t, s, http.MethodPost, path, RoleDA, map[string]any{"edit": map[string]any{}})
		if forbidden.Code != http.StatusForbidden {
			t.Fatalf("%s 越权应当 403：%d %s", path, forbidden.Code, forbidden.Body)
		}
	}
	if len(mustFacts(t, s, "fee")) != ledgerBefore {
		t.Fatal("越权的写入不该落账")
	}
}

// 修订通过接口落到当前版本后，Task 列与 Test List 读的也是修订后的那一版。
func TestBacklogEditShowsInTaskAndTestViews(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	draft := readDraft(t, s, job.ID)
	if len(draft.Tests) == 0 {
		t.Fatalf("夹具应带至少一条用例：%+v", draft.Tests)
	}
	test := draft.Tests[0]
	// 把用例改挂到另一条 Story 上：两条 Story 的关联列都要跟着变。
	var target string
	for _, story := range draft.Stories {
		if story.ID != test.StoryIDs[0] {
			target = story.ID
		}
	}
	if target == "" {
		t.Skip("夹具只有一条 Story，改挂无处可去")
	}
	got := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"tests": map[string]any{test.ID: map[string]any{"storyIds": []string{target}}},
	}})
	if got.Code != http.StatusOK {
		t.Fatalf("改用例关联应成功：%d %s", got.Code, got.Body)
	}
	revised := readDraft(t, s, job.ID)
	for _, story := range revised.Stories {
		if story.ID == test.StoryIDs[0] && containsString(story.AcceptanceIDs, test.ID) {
			t.Fatalf("原 Story 上还挂着改挂走的用例：%+v", story)
		}
	}
	if !containsString(storyByID(t, revised, target).AcceptanceIDs, test.ID) {
		t.Fatalf("目标 Story 没挂上用例：%+v", storyByID(t, revised, target))
	}

	// Task 列读的也是修订后的那一版。
	if got := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"tasks": map[string]any{draft.Tasks[0].ID: map[string]any{"title": "校验领料单（补超期）"}},
	}}); got.Code != http.StatusOK {
		t.Fatalf("改 Task 标题应成功：%d %s", got.Code, got.Body)
	}
	tasks := signedRequest(t, s, http.MethodGet, backlogGenerationPath+"/"+job.ID+"/tasks", RolePA, nil)
	if tasks.Code != http.StatusOK || !strings.Contains(tasks.Body.String(), "校验领料单（补超期）") {
		t.Fatalf("Task 列要读修订后的标题：%d %s", tasks.Code, tasks.Body)
	}

	// 历史生成记录只读：最新一轮变成别的生成记录之后，旧的修订口要 409。
	// 这里直接把一条更晚的生成记录记进账本，模拟工作区里已经推进到下一轮。
	registry, err := s.Log.Load(t.Context(), unitsLog)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogGenerationRequested, "PA", store.BacklogGenerationRequest{
		ID: "backlog_fee_next", ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		SnapshotSeq: job.SnapshotSeq + 1, SnapshotHash: job.SnapshotHash,
	}, store.AppendCondition{AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogGenerationGuard}}); err != nil {
		t.Fatal(err)
	}
	old := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"stories": map[string]any{"US-002": map[string]any{"title": "旧版本"}},
	}})
	if old.Code != http.StatusConflict || !strings.Contains(old.Body.String(), "历史草稿只读") {
		t.Fatalf("历史草稿只读：%d %s", old.Code, old.Body)
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

var _ = httptest.NewRequest

// 确认完发起、接着又生成新一版时，发起仍然按「已确认的那一版」放行（#161 验收）：
// 需求池那边已经按登记序号认这一项依据的是哪一版，执行拦不拦也得是同一个口径。
// 生成新一版草稿不需要先修订——同快照重生成是幂等的，这里造记录时换一份快照。
func TestRunItemUsesConfirmedEditionAfterNewGeneration(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	seedItem(t, s.Log, store.Item{
		ID: "US-02", Title: "打印凭条", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Accept: []string{"当领料已完成 1 次，则打印凭条留痕"}, Data: []string{"fee.claim.print"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	s, handler = signedReviewServer(t, s, fake)
	confirmBacklog(t, s, handler, job.ID)

	registry := mustFacts(t, s, unitsLog)
	unitFacts := mustFacts(t, s, "fee")
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogGenerationRequested, "PA", store.BacklogGenerationRequest{
		ID: "backlog_fee_next", ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		SnapshotSeq: job.SnapshotSeq + 1, SnapshotHash: "sha256:" + strings.Repeat("0", 64),
	}, store.AppendCondition{AfterSeq: len(unitFacts),
		Guard: &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogGenerationGuard}}); err != nil {
		t.Fatal(err)
	}
	// 新一版还没生成出草稿：这一项依据的仍是已确认的旧版，发起不该被拦。
	backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusAccepted)
}
