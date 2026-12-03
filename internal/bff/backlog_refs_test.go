package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// #158 的读取口都以「已落账的生成结果」为起点：锁定版本 1.0.2 生成草稿，
// 之后可选地再保存 1.0.3，用来验证引用失效时页面拿到的是 Unknown 而不是新正文。
const (
	backlogRefsPRD = "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n- Task: 校验领料单\n\n## US-002 打印凭条\n作为仓管员，我希望打印凭条，以便交接留痕。\n"
	backlogRefsAT  = "## AC-001 登记成功\nStory: US-001\nGiven 已录入领料单\nWhen 仓管员确认\nThen 保存登记"
)

// generatedBacklog 锁一份快照、生成草稿并落账，返回生成任务与草稿里第一个 Story 的 PRD 引用。
// draftHook 可改写生成结果，用来模拟「后来的产出与原文对不上」。
func generatedBacklog(t *testing.T, s *Server, handler http.Handler, draftHook func(*domain.BacklogDraft)) (store.BacklogGeneration, domain.BacklogStory) {
	t.Helper()
	backlogReadyDrafts(t, s.Log)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", backlogRefsPRD)
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.2", "draft", backlogRefsAT)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	got := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, http.StatusCreated)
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
	if draftHook != nil {
		draftHook(&draft)
	}
	if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, job.BacklogGenerationRequest,
		store.BacklogGenerationResult{Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	if len(draft.Stories) == 0 {
		t.Fatalf("夹具没有生成 Story：%+v", draft)
	}
	return job, draft.Stories[0]
}

func backlogRefPath(job store.BacklogGeneration, ref domain.BacklogSourceRef) string {
	q := url.Values{
		"generation": {job.ID}, "snapshotSeq": {strconv.Itoa(job.SnapshotSeq)}, "kind": {ref.Kind},
		"v": {ref.Version}, "digest": {ref.Digest},
		"startLine": {strconv.Itoa(ref.StartLine)}, "endLine": {strconv.Itoa(ref.EndLine)},
	}
	return "/api/projects/p1/units/fee/backlog-ref?" + q.Encode()
}

func readBacklogRef(t *testing.T, handler http.Handler, job store.BacklogGeneration, ref domain.BacklogSourceRef, status int) backlogRefView {
	t.Helper()
	got := backlogRequest(t, handler, http.MethodGet, backlogRefPath(job, ref), RoleBA, nil, status)
	var view backlogRefView
	if got.Code == http.StatusOK {
		if err := json.Unmarshal(got.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
	}
	return view
}

// 「点击来源」回到的是生成时锁定版本的原文段落，不是之后保存的新版本。
func TestBacklogRefReadsLockedParagraph(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	job, story := generatedBacklog(t, s, handler, nil)
	ref := story.Sources[0]
	view := readBacklogRef(t, handler, job, ref, http.StatusOK)
	if view.Stale || view.Text == "" {
		t.Fatalf("锁定版本内的来源应能读到原文：%+v", view)
	}
	if !strings.Contains(view.Text, "登记领料") || view.Version != "1.0.2" || view.Digest != ref.Digest {
		t.Fatalf("读到的不是生成时那一版：%+v", view)
	}
	// 锁定快照之后的换版不改变这份任务读回的原件。
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.3", "draft", "# 完全换掉的需求\n")
	again := readBacklogRef(t, handler, job, ref, http.StatusOK)
	if again.Stale || again.Text != view.Text {
		t.Fatalf("换版后仍应按锁定快照读回原文：%+v", again)
	}
	// 读依据属于 Backlog 视角：DA、SA 能看单元也读不到输入原文。
	for _, role := range []Role{RoleDA, RoleSA} {
		backlogRequest(t, handler, http.MethodGet, backlogRefPath(job, ref), role, nil, http.StatusForbidden)
	}
}

// 引用的版本或摘要与锁定快照不一致时报失效，不拿「当前正文」顶替。
func TestBacklogRefFlagsStaleReference(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	job, story := generatedBacklog(t, s, handler, nil)
	ref := story.Sources[0]
	ref.Version = "1.0.1"
	stale := readBacklogRef(t, handler, job, ref, http.StatusOK)
	if !stale.Stale || stale.Text != "" || !strings.Contains(stale.Reason, "来源引用失效") {
		t.Fatalf("版本不一致应判失效且不返回正文：%+v", stale)
	}
	ref.Version = story.Sources[0].Version
	ref.EndLine = 21
	out := readBacklogRef(t, handler, job, ref, http.StatusOK)
	if !out.Stale || !strings.Contains(out.Reason, "超出") {
		t.Fatalf("越界行号应判失效：%+v", out)
	}
}

// 参数边界：缺快照序号、未知类别、末行早于首行都回 400；别的单元的生成任务回 404。
func TestBacklogRefValidatesLocation(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	job, story := generatedBacklog(t, s, handler, nil)
	ref := story.Sources[0]
	base := backlogRefPath(job, ref)
	for _, bad := range []string{
		strings.Replace(base, "snapshotSeq=", "snapshotSeq=x", 1),
		strings.Replace(base, "kind=prd", "kind=nope", 1),
		// 末行早于首行不能落到「越界判失效」或「截出空段」上，必须在入口回 400。
		strings.Replace(base, "endLine="+strconv.Itoa(ref.EndLine), "endLine="+strconv.Itoa(ref.StartLine-1), 1),
	} {
		backlogRequest(t, handler, http.MethodGet, bad, RoleBA, nil, http.StatusBadRequest)
	}
	outside := strings.Replace(base, "units/fee", "units/other", 1)
	backlogRequest(t, handler, http.MethodGet, outside, RoleBA, nil, http.StatusNotFound)
	missing := strings.Replace(base, "generation="+url.QueryEscape(job.ID), "generation=nope", 1)
	backlogRequest(t, handler, http.MethodGet, missing, RoleBA, nil, http.StatusNotFound)
}

// 引用失效的 Story 留在列里但带 stale 与原因，Task 移出正列，
// 生成详情里的 confirmable 随之变假——页面与确认用同一口径。
func TestBacklogGenerationMarksStaleStories(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	job, _ := generatedBacklog(t, s, handler, func(draft *domain.BacklogDraft) {
		// 模拟旧版 Agent 仍按上一版给引用：版本对不上锁定输入，
		// 重新计算时这条出不来，页面与确认都应判失效。
		draft.Stories[0].Sources = append([]domain.BacklogSourceRef{}, draft.Stories[0].Sources...)
		draft.Stories[0].Sources[0].Version = "1.0.1"
	})
	got := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath+"/"+job.ID, RoleBA, nil, http.StatusOK)
	var view struct {
		Draft struct {
			Confirmable  bool                  `json:"confirmable"`
			StaleStories []string              `json:"staleStories"`
			StaleTasks   []string              `json:"staleTasks"`
			Stories      []domain.BacklogStory `json:"stories"`
			Tasks        []domain.BacklogTask  `json:"tasks"`
		} `json:"draft"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Draft.Confirmable || len(view.Draft.StaleStories) != 1 || view.Draft.StaleStories[0] != "US-001" {
		t.Fatalf("失效引用没有进入详情：%s", got.Body)
	}
	if len(view.Draft.StaleTasks) != 1 || len(view.Draft.Tasks) != 0 || view.Draft.Stories[0].Status != domain.StaleBacklogStory ||
		!strings.Contains(view.Draft.Stories[0].StaleReason, "来源引用失效") {
		t.Fatalf("失效 Story 附带的 Task 应移出正列：%s", got.Body)
	}
	tests := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath+"/"+job.ID+"/tests", RoleBA, nil, http.StatusOK)
	if !strings.Contains(tests.Body.String(), `"confirmable":false`) || !strings.Contains(tests.Body.String(), `"staleStories":["US-001"]`) {
		t.Fatalf("Test List 没有带上引用状态：%s", tests.Body)
	}
}

// Test List 每条带测试 ID、关联 Story、AT/PRD 引用与 Given/When/Then（#157）。
func TestBacklogTestListCarriesMapping(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	job, _ := generatedBacklog(t, s, handler, nil)
	got := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath+"/"+job.ID+"/tests", RoleBA, nil, http.StatusOK)
	var list struct {
		Tests []domain.BacklogTest `json:"tests"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tests) != 1 {
		t.Fatalf("应有 1 条验收用例：%s", got.Body)
	}
	test := list.Tests[0]
	if test.ID != "AC-001" || len(test.StoryIDs) != 1 || test.StoryIDs[0] != "US-001" ||
		test.Given == "" || test.When == "" || test.Then == "" {
		t.Fatalf("用例缺少编号、关联或步骤：%+v", test)
	}
	kinds := []string{}
	for _, ref := range test.Sources {
		kinds = append(kinds, ref.Kind)
	}
	if !slices.Contains(kinds, "at") {
		t.Fatalf("用例应引用 AT：%+v", test.Sources)
	}
}
