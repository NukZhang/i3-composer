package bff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestBacklogGenerationRetryReservesOneChildAndKeepsTheRoot(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	const duplicatePRD = "## US-001 首次\n作为仓管员，我希望登记领料，以便核对库存。\n## US-001 再次"
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", duplicatePRD)

	var mu sync.Mutex
	started := map[string]wf.BacklogGenerationInput{}
	failNext := false
	s.StartBacklog = func(_ context.Context, _ string, in wf.BacklogGenerationInput) error {
		mu.Lock()
		defer mu.Unlock()
		if failNext {
			failNext = false
			return errors.New("sidecar 未接单")
		}
		if _, exists := started[in.Request.ID]; exists {
			return dapr.ErrConflict
		}
		started[in.Request.ID] = in
		return nil
	}
	decode := func(raw []byte) (job struct {
		ID, RootID, RetryOf, SnapshotHash, Status, Error string
		Attempt, SnapshotSeq                             int
		CanRetry                                         bool
		Failure                                          struct{ Stage, Reason, ExecutionID string }
	}) {
		t.Helper()
		if err := json.Unmarshal(raw, &job); err != nil {
			t.Fatal(err)
		}
		return job
	}
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	locked := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(locked.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash}
	root := decode(backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, body, http.StatusAccepted).Body.Bytes())
	rootPath := backlogGenerationPath + "/" + root.ID
	retryPath := rootPath + "/retry"
	factsBefore, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	missing := "/api/projects/p1/units/other/backlog-generations/" + root.ID + "/retry"
	backlogRequest(t, handler, http.MethodPost, missing, RolePA, nil, http.StatusNotFound)
	outside := "/api/projects/p2/units/fee/backlog-generations/" + root.ID + "/retry"
	backlogRequest(t, handler, http.MethodPost, outside, RolePA, nil, http.StatusNotFound)
	for _, role := range []Role{"", RoleBA, RoleDA, RoleSA} {
		backlogRequest(t, handler, http.MethodPost, retryPath, role, map[string]string{"role": "PA"}, http.StatusForbidden)
	}
	backlogRequest(t, handler, http.MethodPost, retryPath, RolePA, nil, http.StatusConflict)
	factsAfter, err := s.Log.Load(t.Context(), "fee")
	if err != nil || !reflect.DeepEqual(factsBefore, factsAfter) {
		t.Fatalf("拒绝重试仍改变了账本：%v", err)
	}
	if root.RootID != root.ID || root.Attempt != 1 || root.RetryOf != "" {
		t.Fatalf("根任务身份不完整：%+v", root)
	}

	if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, started[root.ID].Request,
		store.BacklogGenerationResult{Error: "PA Agent 发现重复 Story 编号"}); err != nil {
		t.Fatal(err)
	}
	failed := decode(backlogRequest(t, handler, http.MethodGet, rootPath, RolePA, nil, http.StatusOK).Body.Bytes())
	if !failed.CanRetry || failed.Failure.ExecutionID != root.ID || failed.Failure.Reason == "" {
		t.Fatalf("失败详情缺少原因或执行 ID：%+v", failed)
	}

	// 新版本只影响新锁定的根任务，重试仍须读取原锁定输入。
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.3", "draft", "# 已修订的 PRD")
	failNext = true
	backlogRequest(t, handler, http.MethodPost, retryPath, RolePA, nil, http.StatusServiceUnavailable)

	var wg sync.WaitGroup
	responses := make([]string, 4)
	for i := range responses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response := prototypeReviewRequest(handler, http.MethodPost, retryPath, nil, "application/json", RolePA, nil)
			if response.Code != http.StatusAccepted {
				t.Errorf("并发重试 HTTP %d：%s", response.Code, response.Body)
			}
			responses[i] = response.Body.String()
		}()
	}
	wg.Wait()
	child := decode([]byte(responses[0]))
	if child.ID == root.ID || child.RootID != root.ID || child.RetryOf != root.ID || child.Attempt != 2 ||
		child.SnapshotHash != root.SnapshotHash || child.SnapshotSeq != root.SnapshotSeq {
		t.Fatalf("重试使用了错误的实例或快照：%+v", child)
	}
	for _, response := range responses {
		if decode([]byte(response)).ID != child.ID {
			t.Fatalf("重复重试分配了多个子尝试：%v", responses)
		}
	}
	sources, err := s.BacklogGenerationSources(t.Context(), s.Log, started[child.ID].Request)
	if err != nil || len(sources) != 5 || sources[1].Text != duplicatePRD {
		t.Fatalf("重试未读取锁定原文：%+v，%v", sources, err)
	}
	original := decode(backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, body, http.StatusOK).Body.Bytes())
	if original.ID != root.ID || original.Status != "failed" || original.CanRetry {
		t.Fatalf("原始提交没有重放根任务：%+v", original)
	}
	history := decode(backlogRequest(t, handler, http.MethodGet, rootPath, RolePA, nil, http.StatusOK).Body.Bytes())
	if history.Failure != failed.Failure || history.Status != failed.Status || history.Error != failed.Error {
		t.Fatalf("重试改写了已有失败：%+v → %+v", failed, history)
	}
	if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, started[child.ID].Request,
		store.BacklogGenerationResult{Error: "与第一次相同的锁定输入错误", Stage: "plan"}); err != nil {
		t.Fatal(err)
	}
	replayed := decode(backlogRequest(t, handler, http.MethodPost, retryPath, RolePA, nil, http.StatusOK).Body.Bytes())
	if replayed.ID != child.ID || replayed.Status != "failed" || !replayed.CanRetry {
		t.Fatalf("重复已终结的重试应返回同一子尝试：%+v", replayed)
	}
	factsAfter, err = s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, f := range factsAfter {
		if f.Type == store.FactBacklogGenerationRequested {
			count++
		}
	}
	if count != 2 || len(started) != 2 {
		t.Fatalf("应只预约并启动根任务与一个子尝试：%d / %d", count, len(started))
	}
}

func TestBacklogGenerationDetailShowsActualProgressAndKeepsLegacyFacts(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	request := map[string]any{
		"id": "legacy-id", "projectId": "p1", "unitId": "fee", "registrySeq": 1,
		"snapshotSeq": 1, "snapshotHash": "legacy-snapshot",
	}
	legacy := backlogFact(t, s.Log, "fee", store.FactBacklogGenerationRequested, request)
	backlogFact(t, s.Log, unitsLog, store.FactBacklogGenerationGuard, store.AppendProof{Ledger: "fee", Seq: legacy.Seq, Hash: legacy.Hash})
	path := backlogGenerationPath + "/legacy-id"
	before := backlogRequest(t, handler, http.MethodGet, path, RoleBA, nil, http.StatusOK).Body.String()
	if strings.Contains(before, "progress") || strings.Contains(before, "startedAt") || !strings.Contains(before, `"status":"queued"`) {
		t.Fatalf("旧预约应保持排队并如实省略执行证据：%s", before)
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogGenerationFinished, map[string]string{
		"id": "legacy-id", "error": "旧失败原因",
	})
	legacyDetail := backlogRequest(t, handler, http.MethodGet, path, RoleBA, nil, http.StatusOK).Body.String()
	if !strings.Contains(legacyDetail, `"failure":{"stage":"unknown","reason":"旧失败原因","executionId":"legacy-id"}`) {
		t.Fatalf("旧失败应保留结果并如实标记未知阶段：%s", legacyDetail)
	}

	request["id"], request["workflowVersion"] = "tracked-id", 2
	tracked := backlogFact(t, s.Log, "fee", store.FactBacklogGenerationRequested, request)
	backlogFact(t, s.Log, unitsLog, store.FactBacklogGenerationGuard, store.AppendProof{Ledger: "fee", Seq: tracked.Seq, Hash: tracked.Hash})
	step := func(stage string, artifacts ...map[string]any) {
		backlogFact(t, s.Log, "fee", "backlog.generation.progressed", map[string]any{
			"id": "tracked-id", "stage": stage, "artifacts": artifacts,
		})
	}
	step("checks") // 没有计划结果时不能先投影 DA。
	step("plan")
	step("plan", map[string]any{"kind": "stories", "count": 3}, map[string]any{"kind": "tasks", "count": 0})
	step("checks")
	step("plan") // 重放开始活动不能让进度倒退。
	trackedPath := backlogGenerationPath + "/tracked-id"
	progress := backlogRequest(t, handler, http.MethodGet, trackedPath, RoleBA, nil, http.StatusOK).Body.String()
	for _, want := range []string{`"status":"queued"`, `"stage":"checks","agent":"DA","startedAt":`, `"kind":"stories","count":3`, `"kind":"tasks","count":0`} {
		if !strings.Contains(progress, want) {
			t.Fatalf("运行详情缺少 %s：%s", want, progress)
		}
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogGenerationFinished, map[string]string{
		"id": "tracked-id", "error": "锁定 AT 有重复编号", "stage": "checks",
	})
	failed := backlogRequest(t, handler, http.MethodGet, trackedPath, RoleBA, nil, http.StatusOK).Body.String()
	step("checks", map[string]any{"kind": "tests", "count": 5})
	backlogFact(t, s.Log, "fee", store.FactBacklogGenerationFinished, map[string]string{"id": "tracked-id", "error": "迟到的结果"})
	late := backlogRequest(t, handler, http.MethodGet, trackedPath, RoleBA, nil, http.StatusOK).Body.String()
	if failed != late || !strings.Contains(failed, `"failure":{"stage":"checks","reason":"锁定 AT 有重复编号","executionId":"tracked-id"}`) {
		t.Fatalf("终态应保留阶段与已有制品，且拒绝后续写入：%s / %s", failed, late)
	}
}

func TestBacklogMissingStartedInstanceKeepsProgressAndBecomesRetryable(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	var started []store.BacklogGenerationRequest
	s.StartBacklog = func(_ context.Context, _ string, in wf.BacklogGenerationInput) error {
		started = append(started, in.Request)
		return nil
	}
	var status atomic.Int32
	status.Store(http.StatusNotFound)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := int(status.Load()); code == http.StatusNotFound {
			writeJSON(w, code, map[string]string{"errorCode": "ERR_INSTANCE_ID_NOT_FOUND", "message": "sidecar 内部证据"})
		} else {
			http.Error(w, "sidecar 内部证据", code)
		}
	}))
	t.Cleanup(sidecar.Close)
	s.Dapr = dapr.New(sidecar.URL)

	backlogReadyDrafts(t, s.Log)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	locked := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(locked.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash}
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusAccepted)
	if len(started) != 1 {
		t.Fatalf("初始预约应调度一个实例：%+v", started)
	}
	root := started[0]
	path := backlogGenerationPath + "/" + root.ID
	queued := backlogRequest(t, handler, http.MethodGet, path, RoleBA, nil, http.StatusOK)
	if !strings.Contains(queued.Body.String(), `"status":"queued"`) {
		t.Fatalf("尚未开始的预约收到 404 后应继续等待接单：%s", queued.Body)
	}
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusAccepted)
	if len(started) != 2 || !started[1].SameReservation(root) {
		t.Fatalf("未开始的预约应能重发同一实例：%+v", started)
	}

	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, root, "plan"); err != nil {
		t.Fatal(err)
	}
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, root, "plan",
		store.BacklogGenerationArtifact{Kind: "stories", Count: 1}, store.BacklogGenerationArtifact{Kind: "tasks", Count: 1}); err != nil {
		t.Fatal(err)
	}
	status.Store(http.StatusGatewayTimeout)
	unknown := backlogRequest(t, handler, http.MethodGet, path, RoleBA, nil, http.StatusOK)
	if !strings.Contains(unknown.Body.String(), `"status":"queued"`) {
		t.Fatalf("查询超时不能作为实例不存在的证据：%s", unknown.Body)
	}
	status.Store(http.StatusNotFound)
	failed := backlogRequest(t, handler, http.MethodGet, path, RoleBA, nil, http.StatusOK).Body.String()
	for _, want := range []string{`"status":"failed"`, `"canRetry":true`, `"stage":"unknown"`, `"executionId":"` + root.ID + `"`,
		`"kind":"stories","count":1`, "找不到已开始的生成实例"} {
		if !strings.Contains(failed, want) {
			t.Fatalf("实例已开始但确定不存在时，失败详情缺少 %s：%s", want, failed)
		}
	}
	if strings.Contains(failed, "sidecar 内部证据") {
		t.Fatalf("失败详情泄露了原始响应：%s", failed)
	}
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA, input, http.StatusOK)
	backlogRequest(t, handler, http.MethodPost, path+"/retry", RolePA, nil, http.StatusAccepted)
	if len(started) != 3 || started[2].ID == root.ID || started[2].SnapshotHash != root.SnapshotHash {
		t.Fatalf("已开始的尝试只应在同一快照上创建新实例：%+v", started)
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
		t.Fatalf("查询与重试应只记录一次实例丢失：%d", count)
	}
}
