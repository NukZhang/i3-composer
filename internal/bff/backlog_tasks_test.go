package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const taskStoryPRD = "## US-001 库存\n作为仓管员，我希望登记领料，以便追踪库存。\n"
const taskChainPRD = taskStoryPRD +
	"- Task: 核对库存 [id: US-001-T1] [type: 验证] [output: 验收记录] [responsible: manual] [owner: DA]\n" +
	"- Task: 汇总记录 [id: US-001-T2] [responsible: agent] [depends-on: US-001-T1]\n" +
	"- Task: 归档 [responsible: manual] [owner: BA] [depends-on: US-001-T2]\n" +
	"- Task: 人工标签 [responsible: manual] [owner: BA]\n" +
	"- Task: 未指定\n"

func taskGenerationFixture(t *testing.T, s *Server, h http.Handler, version, prd string, edit func(*domain.BacklogPlan)) (string, store.BacklogGenerationRequest) {
	t.Helper()
	var started wf.BacklogGenerationInput
	s.StartBacklog = func(_ context.Context, _ string, in wf.BacklogGenerationInput) error {
		started = in
		return nil
	}
	backlogDraft(t, s.Log, "fee", domain.PRD, version, "draft", prd)
	p := backlogPreflight(t, h, backlogInputsPath)
	var snapshot store.BacklogSnapshot
	// 同一份输入内容再锁一次是幂等的（200 返回既有快照）；内容没变就不该造新快照。
	locked := backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": p.Token}, 200, 201)
	if err := json.Unmarshal(locked.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	backlogRequest(t, h, "POST", backlogGenerationPath, RolePA, map[string]any{
		"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash,
	}, 202)
	sources, err := s.BacklogGenerationSources(t.Context(), s.Log, started.Request)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(&plan)
	}
	draft := domain.AssembleBacklogDraft(plan, domain.BacklogChecks{})
	_, err = s.Log.FinishBacklogGeneration(t.Context(), unitsLog, started.Request, store.BacklogGenerationResult{Draft: &draft})
	if err != nil {
		t.Fatal(err)
	}
	return backlogGenerationPath + "/" + started.Request.ID + "/tasks", started.Request
}

// taskGenerationFixtureWithChecks 与 taskGenerationFixture 相同，但把给定的验收缺口
// 一起写进草稿，用来验证「有 Story 没有验收映射就不许确认」（#157）。
func taskGenerationFixtureWithChecks(t *testing.T, s *Server, h http.Handler, version, prd string, checks domain.BacklogChecks) string {
	t.Helper()
	var started wf.BacklogGenerationInput
	s.StartBacklog = func(_ context.Context, _ string, in wf.BacklogGenerationInput) error {
		started = in
		return nil
	}
	backlogDraft(t, s.Log, "fee", domain.PRD, version, "draft", prd)
	p := backlogPreflight(t, h, backlogInputsPath)
	var snapshot store.BacklogSnapshot
	// 同一份输入内容再锁一次是幂等的（200 返回既有快照）；内容没变就不该造新快照。
	locked := backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": p.Token}, 200, 201)
	if err := json.Unmarshal(locked.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	backlogRequest(t, h, "POST", backlogGenerationPath, RolePA, map[string]any{
		"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash,
	}, 202)
	sources, err := s.BacklogGenerationSources(t.Context(), s.Log, started.Request)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan, checks)
	if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, started.Request, store.BacklogGenerationResult{Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	return backlogGenerationPath + "/" + started.Request.ID + "/tasks"
}

type testBacklogTaskCompletion struct {
	TaskID, Evidence, Actor, At string
	Seq                         int
}

type testBacklogTaskView struct {
	Latest       bool
	Confirmation struct {
		Eligible bool
		Issues   []struct {
			Kind string
			Path []string
		}
	}
	Acceptance struct {
		Eligible bool
		Unmapped []string
	}
	Tasks []struct {
		ID, Status string
		WaitingOn  []string
		CanSubmit  bool
		Completion *testBacklogTaskCompletion
	}
}

func readBacklogTasks(t *testing.T, h http.Handler, path string, role Role) testBacklogTaskView {
	t.Helper()
	response := backlogRequest(t, h, "GET", path, role, nil, 200)
	var view testBacklogTaskView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestBacklogTaskEvidenceRequiresAssignedSignedRoleAndReplaysForExactGeneration(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	path, _ := taskGenerationFixture(t, s, h, "1.0.2", taskChainPRD, nil)
	first := path + "/US-001-T1/completion"
	agent := path + "/US-001-T2/completion"
	blocked := path + "/US-001-T3/completion"
	ba := path + "/US-001-T4/completion"
	body := map[string]string{"evidence": "https://example.test/record", "actor": "i3-backlog", "role": "DA"}
	before := readBacklogTasks(t, h, path, RoleDA)
	if !before.Latest || !before.Confirmation.Eligible || len(before.Tasks) != 5 ||
		before.Tasks[0].Status != "ready" || !before.Tasks[0].CanSubmit ||
		before.Tasks[1].Status != "blocked" || !reflect.DeepEqual(before.Tasks[1].WaitingOn, []string{"US-001-T1"}) ||
		before.Tasks[2].Status != "blocked" || before.Tasks[4].Status != "unknown" {
		t.Fatalf("任务初始投影不符：%+v", before)
	}
	if readBacklogTasks(t, h, path, "").Tasks[3].CanSubmit {
		t.Fatal("默认 BA 浏览会话可提交人工证据")
	}
	unitBefore, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	registryBefore, err := s.Log.Load(t.Context(), unitsLog)
	if err != nil {
		t.Fatal(err)
	}

	for _, role := range []Role{"", RoleBA, RolePA, RoleSA} {
		backlogRequest(t, h, "POST", first, role, body, 403)
	}
	for _, role := range []Role{RolePA, RoleDA} {
		malformed := prototypeReviewRequest(h, "POST", first, strings.NewReader(`{"evidence":`), "application/json", role, nil)
		want := 403
		if role == RoleDA {
			want = 400
		}
		reviewStatus(t, malformed, want)
	}
	backlogRequest(t, h, "POST", ba, "", body, 403)
	backlogRequest(t, h, "POST", agent, RoleDA, body, 403)
	backlogRequest(t, h, "POST", blocked, RoleBA, body, 409)
	backlogRequest(t, h, "POST", first, RoleDA, map[string]string{"evidence": " \n "}, 400)
	backlogRequest(t, h, "POST", strings.Replace(first, "/p1/", "/p2/", 1), RoleDA, body, 404)

	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var statuses [2]int
	var responses [2]string
	for i := range statuses {
		wg.Go(func() {
			response := prototypeReviewRequest(h, "POST", first, bytes.NewReader(encoded), "application/json", RoleDA, nil)
			statuses[i], responses[i] = response.Code, response.Body.String()
		})
	}
	wg.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{200, 201} || responses[0] != responses[1] {
		t.Fatalf("并发提交未复用证据：%v %v", statuses, responses)
	}
	backlogRequest(t, h, "POST", first, RoleDA, map[string]string{"evidence": "不同证据"}, 409)
	unlocked := readBacklogTasks(t, h, path, RoleDA)
	if task := unlocked.Tasks[0]; task.Status != "completed" || task.CanSubmit || task.Completion == nil ||
		task.Completion.TaskID != task.ID || task.Completion.Actor != "DA" || task.Completion.Evidence != body["evidence"] ||
		task.Completion.Seq == 0 || task.Completion.At == "" {
		t.Fatalf("人工证据未按会话落账：%+v", task)
	}
	if unlocked.Tasks[1].Status != "ready" || unlocked.Tasks[1].CanSubmit || unlocked.Tasks[2].Status != "blocked" {
		t.Fatalf("依赖放行或 Agent 责任不符：%+v", unlocked.Tasks)
	}
	unitAfter, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	registryAfter, err := s.Log.Load(t.Context(), unitsLog)
	if err != nil {
		t.Fatal(err)
	}
	if len(unitAfter) != len(unitBefore)+1 || len(registryAfter) != len(registryBefore)+1 {
		t.Fatalf("人工证据应只有一条事实和一个凭据，实际增加 %d / %d", len(unitAfter)-len(unitBefore), len(registryAfter)-len(registryBefore))
	}
	fact := unitAfter[len(unitAfter)-1]
	if fact.Type != "backlog.task.completed" || fact.Actor != "DA" || fact.Seq != unlocked.Tasks[0].Completion.Seq {
		t.Fatalf("任务投影缺少对应事实：%+v", fact)
	}
	backlogRequest(t, h, "POST", ba, RoleBA, map[string]string{"evidence": "人工核对记录"}, 201)
	next, _ := taskGenerationFixture(t, s, h, "1.0.3", taskChainPRD+"\n- Task: 下一轮", nil)
	backlogRequest(t, h, "POST", first, RoleDA, body, 409)
	past, current := readBacklogTasks(t, h, path, RoleDA), readBacklogTasks(t, h, next, RoleDA)
	if past.Latest || past.Tasks[0].Status != "completed" || past.Tasks[0].CanSubmit ||
		!reflect.DeepEqual(past.Tasks[0].Completion, unlocked.Tasks[0].Completion) || past.Tasks[3].Status != "completed" ||
		!current.Latest || current.Tasks[0].Status != "ready" || current.Tasks[0].Completion != nil || current.Tasks[1].Status != "blocked" {
		t.Fatalf("新旧草稿的同号任务串账：%+v / %+v", past, current)
	}
}

func TestBacklogTaskConfirmationExplainsInvalidGraphAndRejectsAmbiguousID(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	prd := taskStoryPRD +
		"- Task: 独立 [responsible: manual] [owner: DA]\n" +
		"- Task: 环起点 [id: US-001-T2] [responsible: manual] [owner: DA] [depends-on: US-001-T3]\n" +
		"- Task: 环终点 [id: US-001-T3] [responsible: manual] [owner: DA] [depends-on: US-001-T2]\n" +
		"- Task: 缺少任务 [responsible: manual] [owner: DA] [depends-on: US-999-T1]\n" +
		"- Task: 重号 [id: US-001-T5] [responsible: manual] [owner: DA]\n"
	path, _ := taskGenerationFixture(t, s, h, "1.0.2", prd, func(plan *domain.BacklogPlan) {
		plan.Tasks = append(plan.Tasks, plan.Tasks[4])
	})
	view := readBacklogTasks(t, h, path, RoleDA)
	if !view.Latest || view.Confirmation.Eligible || len(view.Tasks) != 6 ||
		view.Tasks[0].Status != "ready" || !view.Tasks[0].CanSubmit ||
		view.Tasks[1].Status != "blocked" || view.Tasks[2].Status != "blocked" ||
		view.Tasks[3].Status != "blocked" || view.Tasks[4].CanSubmit || view.Tasks[5].CanSubmit {
		t.Fatalf("无效依赖或独立任务状态不符：%+v", view)
	}
	got := map[string][]string{}
	for _, issue := range view.Confirmation.Issues {
		got[issue.Kind] = issue.Path
	}
	want := map[string][]string{
		"cycle":              {"US-001-T2", "US-001-T3", "US-001-T2"},
		"missing_dependency": {"US-001-T4", "US-999-T1"},
		"duplicate_task":     {"US-001-T5"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("依赖问题未明确指出路径：%+v", got)
	}
	for _, id := range []string{"US-001-T2", "US-001-T4", "US-001-T5"} {
		backlogRequest(t, h, "POST", path+"/"+id+"/completion", RoleDA, map[string]string{"evidence": "不能落账"}, 409)
	}
}

func TestBacklogTaskManualRoleNeedsAssignableRole(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	prd := taskStoryPRD +
		"- Task: 未指定角色 [responsible: manual]\n" +
		"- Task: 个人名 [responsible: manual] [owner: 张三]\n" +
		"- Task: 指定 BA [responsible: manual] [owner: ba]\n" +
		"- Task: 兼容旧任务\n" +
		"- Task: 负责人冲突 [responsible: manual] [owner: BA] [owner: DA]\n"
	path, _ := taskGenerationFixture(t, s, h, "1.0.2", prd, nil)
	view := readBacklogTasks(t, h, path, RoleBA)
	if view.Confirmation.Eligible || len(view.Confirmation.Issues) != 3 {
		t.Fatalf("人工任务缺少可认证角色时应指出需修正的任务：%+v", view.Confirmation)
	}
	for i, id := range []string{"US-001-T1", "US-001-T2", "US-001-T5"} {
		issue := view.Confirmation.Issues[i]
		if issue.Kind != "unassigned_manual_role" || !reflect.DeepEqual(issue.Path, []string{id}) {
			t.Fatalf("人工负责人校验未定位到任务：%+v", issue)
		}
	}
	for _, i := range []int{0, 1, 3, 4} {
		if view.Tasks[i].Status != "unknown" || view.Tasks[i].CanSubmit {
			t.Fatalf("无负责人不能报为可开始：%+v", view.Tasks[i])
		}
	}
	if view.Tasks[2].Status != "ready" || !view.Tasks[2].CanSubmit {
		t.Fatalf("显式小写 BA 未识别为角色：%+v", view.Tasks[2])
	}
	backlogRequest(t, h, "POST", path+"/US-001-T2/completion", RoleBA, map[string]string{"evidence": "无法授权"}, 403)
	backlogRequest(t, h, "POST", path+"/US-001-T3/completion", RoleBA, map[string]string{"evidence": "已核对"}, 201)
}

func TestBacklogTaskDependencyRequiresDeclaredIDEvenAfterImplicitTaskCompletes(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	prd := taskStoryPRD +
		"- Task: 插入的任务 [responsible: manual] [owner: DA]\n" +
		"- Task: 原本的依赖目标 [responsible: manual] [owner: DA]\n" +
		"- Task: 下游 [responsible: manual] [owner: DA] [depends-on: US-001-T1]\n" +
		"- Task: 空依赖 [responsible: manual] [owner: DA] [depends-on: ]\n"
	path, _ := taskGenerationFixture(t, s, h, "1.0.2", prd, nil)
	body := map[string]string{"evidence": "核对通过"}
	backlogRequest(t, h, "POST", path+"/US-001-T1/completion", RoleDA, body, 201)
	view := readBacklogTasks(t, h, path, RoleDA)
	if view.Confirmation.Eligible || len(view.Confirmation.Issues) != 2 ||
		view.Tasks[0].Status != "completed" || view.Tasks[2].Status != "blocked" || view.Tasks[3].Status != "blocked" {
		t.Fatalf("完成隐式编号任务不能放行下游，空依赖不能解释为无依赖：%+v", view)
	}
	for i, want := range []struct {
		kind string
		path []string
	}{
		{"implicit_dependency", []string{"US-001-T3", "US-001-T1"}},
		{"missing_dependency", []string{"US-001-T4", ""}},
	} {
		got := view.Confirmation.Issues[i]
		if got.Kind != want.kind || !reflect.DeepEqual(got.Path, want.path) {
			t.Fatalf("依赖问题位置错误：%+v", got)
		}
	}
	backlogRequest(t, h, "POST", path+"/US-001-T3/completion", RoleDA, body, 409)
	backlogRequest(t, h, "POST", path+"/US-001-T4/completion", RoleDA, body, 409)

	fixed := strings.Replace(prd, "原本的依赖目标 [responsible", "原本的依赖目标 [id: US-001-T1] [responsible", 1)
	fixed = strings.Replace(fixed, " [depends-on: ]", "", 1)
	next, _ := taskGenerationFixture(t, s, h, "1.0.3", fixed, nil)
	newView := readBacklogTasks(t, h, next, RoleDA)
	if !newView.Confirmation.Eligible || newView.Tasks[0].ID == "US-001-T1" ||
		newView.Tasks[1].ID != "US-001-T1" || newView.Tasks[2].ID != "US-001-T3" || newView.Tasks[2].Status != "blocked" {
		t.Fatalf("插入任务挤占显式编号或提前放行：%+v", newView)
	}
	backlogRequest(t, h, "POST", next+"/"+newView.Tasks[0].ID+"/completion", RoleDA, body, 201)
	if got := readBacklogTasks(t, h, next, RoleDA); got.Tasks[2].Status != "blocked" {
		t.Fatalf("完成新插入任务时错误放行：%+v", got.Tasks[2])
	}
	backlogRequest(t, h, "POST", next+"/US-001-T1/completion", RoleDA, body, 201)
	if got := readBacklogTasks(t, h, next, RoleDA); got.Tasks[2].Status != "ready" {
		t.Fatalf("完成声明编号的依赖后应可开始：%+v", got.Tasks[2])
	}
}

// 有 Story 没有验收映射时，tasks 接口的 acceptance 要判不合格并点名该 Story（#157）。
func TestBacklogAcceptanceBlocksUnmappedStory(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	checks := domain.BacklogChecks{Gaps: []domain.BacklogGap{
		{StoryID: "US-001", Reason: "Story 缺少完整且明确关联的验收测试"},
	}}
	path := taskGenerationFixtureWithChecks(t, s, h, "1.0.1", taskStoryPRD, checks)
	view := readBacklogTasks(t, h, path, RoleBA)
	if view.Acceptance.Eligible {
		t.Fatalf("有未映射 Story 时 acceptance 不应合格：%+v", view.Acceptance)
	}
	if !reflect.DeepEqual(view.Acceptance.Unmapped, []string{"US-001"}) {
		t.Fatalf("应点名 US-001，实际 %v", view.Acceptance.Unmapped)
	}

	// 验收映射齐全时合格。
	path2 := taskGenerationFixtureWithChecks(t, s, h, "1.0.1", taskStoryPRD, domain.BacklogChecks{})
	view2 := readBacklogTasks(t, h, path2, RoleBA)
	if !view2.Acceptance.Eligible || len(view2.Acceptance.Unmapped) != 0 {
		t.Fatalf("映射齐全时 acceptance 应合格：%+v", view2.Acceptance)
	}
}
