package bff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const backlogGenerationPath = "/api/projects/p1/units/fee/backlog-generations"

func TestBacklogGenerationRequiresCurrentLockedSnapshotAndPA(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	before, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"snapshotSeq": 1, "snapshotHash": "sha256:1111111111111111111111111111111111111111111111111111111111111111", "role": "PA"}
	for _, role := range []Role{"", RoleBA, RoleDA, RoleSA} {
		backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, role, body, http.StatusForbidden)
	}
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, body, http.StatusConflict)
	after, err := s.Log.Load(t.Context(), "fee")
	if err != nil || len(after) != len(before) {
		t.Fatalf("拒绝的生成请求改写了账本：%d -> %d，%v", len(before), len(after), err)
	}
	backlogReadyDrafts(t, s.Log)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	locked := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, http.StatusCreated)
	if err := json.Unmarshal(locked.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	body["snapshotSeq"], body["snapshotHash"] = body["seq"], body["hash"]
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", "# 新版")
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, body, http.StatusConflict)
	got := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath, RolePA, nil, http.StatusOK)
	if got.Body.String() != "{\"generations\":[]}\n" {
		t.Fatalf("收到未获准的生成任务：%s", got.Body)
	}
}

func TestBacklogGenerationKeepsOneTaskAndOriginalSources(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	var started wf.BacklogGenerationInput
	var mu sync.Mutex
	attempts := 0
	s.StartBacklog = func(_ context.Context, name string, in wf.BacklogGenerationInput) error {
		mu.Lock()
		defer mu.Unlock()
		if name != wf.BacklogGenerationWorkflowName(s.wfName()) {
			t.Errorf("未预期的生成流程：%s", name)
		}
		if started.Request.ID != "" {
			if started.Ledger != in.Ledger || !started.Request.SameReservation(in.Request) {
				t.Errorf("重发替换了 Dapr 输入：%+v 和 %+v", started, in)
			}
			return dapr.ErrConflict
		}
		attempts++
		if attempts == 1 {
			return errors.New("sidecar 暂时不可用")
		}
		started = in
		return nil
	}

	const originalPRD = "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n- Task: 校验领料单"
	const originalAT = "## AC-001 登记成功\nStory: US-001\nGiven 已录入领料单\nWhen 仓管员确认\nThen 保存登记"
	backlogReadyDrafts(t, s.Log)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", originalPRD)
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.2", "draft", originalAT)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	got := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(got.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash}
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusServiceUnavailable)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.3", "draft", "# 另一版需求")
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.3", "draft", "# 另一版验收")
	resumed := backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusAccepted)
	duplicate := backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusAccepted)
	if resumed.Body.String() != duplicate.Body.String() {
		t.Fatalf("重发产生了不同的任务：%s 和 %s", resumed.Body, duplicate.Body)
	}
	mu.Lock()
	request, startCount := started.Request, attempts
	mu.Unlock()
	if startCount != 2 || request.SnapshotSeq != snapshot.Seq || request.SnapshotHash != snapshot.Hash {
		t.Fatalf("接单重试没有复用同一锁定请求：%d，%+v", startCount, request)
	}

	read := func() []domain.BacklogSource {
		sources, err := s.BacklogGenerationSources(t.Context(), s.Log, request)
		if err != nil {
			t.Fatal(err)
		}
		if len(sources) != 5 || sources[1].Text != originalPRD || sources[3].Text != originalAT {
			t.Fatalf("Agent 没有得到同一份锁定原文：%+v", sources)
		}
		return sources
	}
	plan, err := domain.GenerateBacklogPlan(read())
	if err != nil {
		t.Fatal(err)
	}
	checks, err := domain.GenerateBacklogChecks(read(), plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan, checks)
	if len(draft.Stories) != 1 || len(draft.Tasks) != 1 || len(draft.Tests) != 1 ||
		draft.Stories[0].ID != "US-001" || draft.Tests[0].ID != "AC-001" {
		t.Fatalf("锁定输入与草稿不相符：%+v", draft)
	}
	_, err = s.Log.FinishBacklogGeneration(t.Context(), unitsLog, request, store.BacklogGenerationResult{
		Draft: &draft, Workers: []string{"PA", "DA"},
	})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, request, store.BacklogGenerationResult{Error: "迟到的重放"})
	if err != nil || replay.Status != store.BacklogGenerationGenerated {
		t.Fatalf("重复完成覆盖了草稿：%+v，%v", replay, err)
	}
	list := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath, RoleBA, nil, http.StatusOK)
	if strings.Contains(list.Body.String(), "登记领料") || !strings.Contains(list.Body.String(), `"storyCount":1`) {
		t.Fatalf("列表未返回摘要或泄露了正文：%s", list.Body)
	}
	detail := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath+"/"+request.ID, RoleBA, nil, http.StatusOK)
	if !strings.Contains(detail.Body.String(), `"acceptanceIds":["AC-001"]`) {
		t.Fatalf("单任务详情缺少验收映射：%s", detail.Body)
	}
	outside := "/api/projects/p1/units/other/backlog-generations/" + request.ID
	backlogRequest(t, handler, http.MethodGet, outside, RolePA, nil, http.StatusNotFound)

	facts, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	requested, finished := 0, 0
	for _, f := range facts {
		switch f.Type {
		case store.FactBacklogGenerationRequested:
			requested++
		case store.FactBacklogGenerationFinished:
			finished++
		}
	}
	if requested != 1 || finished != 1 {
		t.Fatalf("预约与终态应各落一条事实，实际 %d/%d", requested, finished)
	}
}

func TestBacklogGenerationReconcilesTerminalInstance(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	var request store.BacklogGenerationRequest
	s.StartBacklog = func(_ context.Context, _ string, in wf.BacklogGenerationInput) error {
		request = in.Request
		return nil
	}
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"runtimeStatus": "FAILED"})
	}))
	defer sidecar.Close()
	s.Dapr = dapr.New(sidecar.URL)

	backlogReadyDrafts(t, s.Log)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	locked := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(locked.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash}
	submitted := backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusAccepted)
	var job backlogGenerationSummary
	if err := json.Unmarshal(submitted.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, request, store.BacklogStagePlan); err != nil {
		t.Fatal(err)
	}
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, request, store.BacklogStagePlan,
		store.BacklogGenerationArtifact{Kind: "stories", Count: 1}, store.BacklogGenerationArtifact{Kind: "tasks", Count: 1}); err != nil {
		t.Fatal(err)
	}
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", "# 换版后的 PRD")
	for _, path := range []string{backlogGenerationPath, backlogGenerationPath + "/" + job.ID} {
		got := backlogRequest(t, handler, http.MethodGet, path, RoleBA, nil, http.StatusOK)
		if !strings.Contains(got.Body.String(), `"status":"failed"`) || strings.Contains(got.Body.String(), `"draft":`) {
			t.Fatalf("失败实例继续显示排队或返回了假草稿：%s", got.Body)
		}
	}
	detail := backlogRequest(t, handler, http.MethodGet, backlogGenerationPath+"/"+job.ID, RoleBA, nil, http.StatusOK)
	if !strings.Contains(detail.Body.String(), `"failure":{"stage":"unknown"`) || !strings.Contains(detail.Body.String(), `"progress":{"stage":"plan"`) {
		t.Fatalf("实例终态只能确认失败，应保留已完成阶段并将原因阶段标为未知：%s", detail.Body)
	}
	facts, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, fact := range facts {
		if fact.Type == store.FactBacklogGenerationFinished {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("重复对账写入了 %d 条结果，应为 1 条", count)
	}
}
