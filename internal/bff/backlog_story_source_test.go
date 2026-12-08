package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// Backlog Story 指回仓库 issue（005 / US4）。
//
// 判据：读取时按标题逐字匹配，有则给编号与链接，没有就显式为空；
// 生成产物与确认结论一个字都不改——这条对照只用于展示，不能影响「能不能执行」。

// issueBacklogFixture 铺一份能出草稿的 Backlog，并在同一个单元上放一条带来源的 issue 工作项。
func issueBacklogFixture(t *testing.T, storyTitle, issueTitle string) (*Server, http.Handler, store.BacklogGeneration, string) {
	t.Helper()
	s, _, handler, _ := prototypeReviewFixture(t)
	// 绑定仓库：来源匹配只在「项目有仓库」时才查——没有仓库的项目不该出现来源列。
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/proj", "branch": "main", "credentialId": "gc1"},
	}); err != nil {
		t.Fatal(err)
	}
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
	if len(draft.Stories) == 0 {
		t.Fatal("夹具的 PRD 应能拆出 Story")
	}
	// 草稿第一条 Story 用 storyTitle，需求池那条 issue 用 issueTitle：
	// 匹配口径是「标题逐字相等」，两个标题不同就不算同一条需求。
	draft.Stories[0].Title = storyTitle
	final, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, job.BacklogGenerationRequest,
		store.BacklogGenerationResult{Draft: &draft})
	if err != nil {
		t.Fatal(err)
	}
	// 需求池里那条 issue 工作项：来源与标题都要与草稿第一条 Story 对上。
	issueURL := "https://gitlab.example.com/group/proj/-/issues/21"
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.Item{
		ID: "US-01", Title: issueTitle, Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Source: &store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "group/proj",
			Number: "21", Title: issueTitle, URL: issueURL, State: "open", Revision: "r1"},
	}); err != nil {
		t.Fatal(err)
	}
	return s, handler, final, issueURL
}

// 同名的 Story 要指回那条 issue：编号、链接与状态都来自账本里的来源快照。
func TestBacklogStoryLinksIssue(t *testing.T) {
	title := "导入后金额丢失"
	_, handler, job, issueURL := issueBacklogFixture(t, title, title)
	got := backlogRequest(t, handler, http.MethodGet,
		"/api/projects/p1/units/fee/backlog-generations/"+job.ID, RolePA, nil, http.StatusOK)
	var body struct {
		Draft struct {
			Stories     []domain.BacklogStory         `json:"stories"`
			StoryIssues map[string]*backlogStoryIssue `json:"storyIssues"`
		} `json:"draft"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	first := body.Draft.Stories[0]
	link := body.Draft.StoryIssues[first.ID]
	if link == nil || link.Number != "21" || link.URL != issueURL || link.ID != "US-01" {
		t.Fatalf("同名 Story 应指回 issue：%+v（story=%q）", link, first.Title)
	}
	// 其它 Story 没有同名 issue：返回里显式是空值，页面据此说「无出处」。
	for _, story := range body.Draft.Stories[1:] {
		if body.Draft.StoryIssues[story.ID] != nil {
			t.Fatalf("没有同名 issue 的 Story 不该带出处：%s", story.ID)
		}
	}
}

// 标题只是近似、或项目没绑仓库时，结论是「无出处」——不猜、不把词面相近当同一件事。
func TestBacklogStoryWithoutIssueMarksNone(t *testing.T) {
	_, handler, job, _ := issueBacklogFixture(t, "导入后金额丢失", "导入后金额丢失（二期）")
	// 草稿里是「导入后金额丢失」，需求池里是「导入后金额丢失（二期）」：
	// 差两个字就不是同一条需求。模糊匹配会把「二期」当成「一期」的出处，
	// 点回去看到的不是用户当时说的那件事。
	got := backlogRequest(t, handler, http.MethodGet,
		"/api/projects/p1/units/fee/backlog-generations/"+job.ID, RolePA, nil, http.StatusOK)
	var body struct {
		Draft struct {
			Stories     []domain.BacklogStory         `json:"stories"`
			StoryIssues map[string]*backlogStoryIssue `json:"storyIssues"`
		} `json:"draft"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Draft.StoryIssues) != len(body.Draft.Stories) {
		t.Fatalf("每条 Story 都要有一项（没有出处就是空值）：%d / %d",
			len(body.Draft.StoryIssues), len(body.Draft.Stories))
	}
	for id, link := range body.Draft.StoryIssues {
		if link != nil {
			t.Fatalf("%s 不该有出处：%+v", id, link)
		}
	}
}

func readFirstBacklogStoryIssue(t *testing.T, handler http.Handler, job store.BacklogGeneration) *backlogStoryIssue {
	t.Helper()
	got := backlogRequest(t, handler, http.MethodGet,
		"/api/projects/"+job.ProjectID+"/units/"+job.UnitID+"/backlog-generations/"+job.ID, RolePA, nil, http.StatusOK)
	var body struct{ Draft backlogViewDraft }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Draft.StoryIssues[body.Draft.Stories[0].ID]
}

func recordBacklogStoryIssue(t *testing.T, s *Server, unit, id string, source store.ItemSource) {
	t.Helper()
	backlogFact(t, s.Log, unit, store.FactItemCreated, store.Item{
		ID: id, PBC: unit, Kind: "Story", Title: displayTitle(source.Title), Source: &source,
	})
}

func TestBacklogStoryIssuesUseCurrentBinding(t *testing.T) {
	const title = "导入后金额丢失"
	s, handler, job, _ := issueBacklogFixture(t, title, title)
	backlogFact(t, s.Log, projectsLog, store.FactProjectRepoBound, map[string]any{
		"id": job.ProjectID, "repo": store.RepoBinding{Provider: "gitlab", Repo: "group/replacement"},
	})
	if got := readFirstBacklogStoryIssue(t, handler, job); got != nil {
		t.Fatalf("换绑后不应关联旧仓库里的同名 Issue：%+v", got)
	}
	bound := store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "group/replacement",
		Title: title, Number: "21", URL: "https://gitlab.example.com/group/replacement/-/issues/21", State: "closed"}
	otherProvider := bound
	otherProvider.Provider, otherProvider.URL = "github", "https://github.com/group/replacement/issues/21"
	recordBacklogStoryIssue(t, s, job.UnitID, "US-02", otherProvider)
	recordBacklogStoryIssue(t, s, "other", "US-01", bound)
	if got := readFirstBacklogStoryIssue(t, handler, job); got != nil {
		t.Fatalf("同名 Issue 属于其他单元或提供方：%+v", got)
	}
	recordBacklogStoryIssue(t, s, job.UnitID, "US-03", bound)
	if got := readFirstBacklogStoryIssue(t, handler, job); got == nil || got.URL != bound.URL || got.State != "closed" || got.ID != "US-03" {
		t.Fatalf("应返回当前单元和仓库的来源摘要：%+v", got)
	}
}

func TestBacklogStoryIssuesResolveOnlyUniqueSource(t *testing.T) {
	const title = "导入后金额丢失"
	s, handler, job, issueURL := issueBacklogFixture(t, title, title)
	source := store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "group/proj", Title: title, Number: "21", URL: issueURL, State: "open"}
	recordBacklogStoryIssue(t, s, job.UnitID, "US-02", source)
	t.Run("same issue keeps stable reference", func(t *testing.T) {
		for range 8 {
			if got := readFirstBacklogStoryIssue(t, handler, job); got == nil || got.URL != issueURL || got.ID != "US-01" {
				t.Fatalf("同一 Issue 的重复来源应返回同一工作项与链接：%+v", got)
			}
		}
	})
	source.Number, source.URL = "22", "https://gitlab.example.com/group/proj/-/issues/22"
	recordBacklogStoryIssue(t, s, job.UnitID, "US-03", source)
	t.Run("distinct issues stay ambiguous", func(t *testing.T) {
		for range 8 {
			if got := readFirstBacklogStoryIssue(t, handler, job); got != nil {
				t.Fatalf("同名的不同 Issue 缺少唯一归因证据：%+v", got)
			}
		}
	})
}

func TestBacklogStoryIssuesUseRegistrationBoundary(t *testing.T) {
	const title = "导入后金额丢失"
	s, _, job, issueURL := issueBacklogFixture(t, title, title)
	oldProject := job.ProjectID
	job.ProjectID = "p2"
	backlogFact(t, s.Log, projectsLog, store.FactProjectCreated,
		store.ProjectRow{ID: job.ProjectID, Name: "另一个项目", Repo: &store.RepoBinding{Provider: "gitlab", Repo: "group/proj"}})
	backlogFact(t, s.Log, unitsLog, store.FactUnitRemoved, map[string]string{"id": job.UnitID})
	reg := backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, store.Unit{ID: job.UnitID, Proj: job.ProjectID, Kind: "pbc"})
	view := &backlogViewDraft{BacklogDraft: *job.Draft}
	storyID := view.Stories[0].ID
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	t.Run("missing boundary", func(t *testing.T) {
		if got := s.backlogStoryIssues(req, job, view)[storyID]; got != nil {
			t.Fatalf("归属凭据缺失时不应展示旧来源：%+v", got)
		}
	})
	backlogFact(t, s.Log, job.UnitID, store.FactUnitCreated, map[string]any{"name": job.UnitID, "kind": "pbc", "registrySeq": reg.Seq})
	t.Run("old scope after boundary", func(t *testing.T) {
		if got := s.backlogStoryIssues(req, job, view)[storyID]; got != nil {
			t.Fatalf("登记之前的旧项目来源应排除：%+v", got)
		}
	})
	source := store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "group/proj", Title: title, Number: "21", URL: issueURL}
	recordBacklogStoryIssue(t, s, job.UnitID, "US-02", source)
	t.Run("new scope uses its source", func(t *testing.T) {
		if got := s.backlogStoryIssues(req, job, view)[storyID]; got == nil || got.ID != "US-02" || got.URL != issueURL {
			t.Fatalf("应返回本次登记后的来源：%+v", got)
		}
		oldJob := job
		oldJob.ProjectID = oldProject
		if got := s.backlogStoryIssues(req, oldJob, view)[storyID]; got != nil {
			t.Fatalf("原项目已失去单元归属：%+v", got)
		}
	})
}
