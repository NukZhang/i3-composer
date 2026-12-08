package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type testLiveView struct {
	At   string
	Jobs []testLiveJob
}

type testLiveJob struct {
	Kind          string
	ProjectID     string
	ProjectName   string
	UnitID        string
	UnitName      string
	ID            string
	Status        string
	Stage         string
	StageLabel    string
	Executor      string
	ExecutorKnown bool
	StartedAt     string
	ElapsedMS     *int64
	Waiting       *struct {
		Code  string
		Label string
		Human bool
	}
	Href string
}

func readLive(t *testing.T, s *Server, role Role) testLiveView {
	t.Helper()
	reply := signedRequest(t, s, http.MethodGet, "/api/live", role, nil)
	if reply.Code != http.StatusOK {
		t.Fatalf("读取在跑投影失败：%d %s", reply.Code, reply.Body)
	}
	var view testLiveView
	if err := json.Unmarshal(reply.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func liveJobOf(view testLiveView, kind, id string) (testLiveJob, bool) {
	i := slices.IndexFunc(view.Jobs, func(job testLiveJob) bool { return job.Kind == kind && job.ID == id })
	if i < 0 {
		return testLiveJob{}, false
	}
	return view.Jobs[i], true
}

// TestLiveRequiresSignedSessionAndLeavesLedgerUntouched 核对两件事：
// 一、越权与未签会话一律 403；二、只读读取不追加任何事实（单元账本与登记账本都不变）。
func TestLiveRequiresSignedSessionAndLeavesLedgerUntouched(t *testing.T) {
	s, _, _, fake := prototypeReviewFixture(t)
	s, handler := signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	unitBefore, registryBefore := mustFacts(t, s, "fee"), mustFacts(t, s, unitsLog)

	denied := prototypeReviewRequest(handler, http.MethodGet, "/api/live", nil, "", "", nil)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("没有会话读在跑投影返回 %d：%s", denied.Code, denied.Body)
	}
	// 会话必须由服务端签发：伪造的会话 cookie 与没有会话一样拒绝，且不留事实。
	forged := httptest.NewRequest(http.MethodGet, "/api/live", nil)
	forged.AddCookie(&http.Cookie{Name: "i3_sess", Value: "SA.999999"})
	reply := httptest.NewRecorder()
	handler.ServeHTTP(reply, forged)
	if reply.Code != http.StatusForbidden {
		t.Fatalf("伪造的会话 cookie 不该通过在跑投影的鉴权：%d %s", reply.Code, reply.Body)
	}

	view := readLive(t, s, RoleBA)
	if view.At == "" {
		t.Fatalf("在跑投影缺少读取时刻：%+v", view)
	}
	if !reflect.DeepEqual(mustFacts(t, s, "fee"), unitBefore) ||
		!reflect.DeepEqual(mustFacts(t, s, unitsLog), registryBefore) {
		t.Fatal("只读的在跑投影改写了账本")
	}
	if fake.tookCall("startWorkflow") || fake.tookCall("raiseEvent") {
		t.Fatal("只读的在跑投影不该调 sidecar 发起任何东西")
	}
}

// TestLiveProjectsRunningJobWithExecutorAndWaiting 核对在跑作业的五个要素：
// 活跃作业、当前阶段、执行者、已耗时、等待对象。
func TestLiveProjectsRunningJobWithExecutorAndWaiting(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	path := backlogGenerationPath + "/" + job.ID

	reply := signedRequest(t, s, http.MethodPost, path+"/run-plan", RolePA, map[string]any{"environment": "test"})
	var plan backlogRunPlan
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &plan) != nil {
		t.Fatalf("未能核对本轮范围：%d %s", reply.Code, reply.Body)
	}
	registry := mustFacts(t, s, unitsLog)
	run := store.BacklogRunReservation{BacklogRunRequest: store.BacklogRunRequest{
		ID: "live-run", GenerationID: job.ID, ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		ConfirmationSeq: plan.ConfirmationSeq, SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash,
		Inputs: plan.Inputs, Environment: plan.Environment, AutomaticTestIDs: plan.AutomaticTestIDs,
	}, Contract: &domain.BacklogRunContract{}}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogRunRequested, "PA", run, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, "fee")),
		Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogRunGuard},
	}); err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunStarted, store.BacklogRunStartedRecord{ID: run.ID, Executor: "i3-pipeline"})
	// 检查节点只认已接受的工作区：没有工作区事实时投影会忽略 check 的 stage 事实。
	backlogFact(t, s.Log, "fee", store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{
		ID: run.ID, BacklogRunWorkspace: store.BacklogRunWorkspace{Digest: "workspace", Generator: "go-backlog-workspace/v2"},
	})
	backlogFact(t, s.Log, "fee", store.FactBacklogRunStage, store.BacklogRunStageRecord{
		ID: run.ID, Stage: "check", State: "running", Executor: "i3-pipeline",
	})

	view := readLive(t, s, RolePA)
	entry, ok := liveJobOf(view, liveKindBacklogRun, run.ID)
	if !ok {
		t.Fatalf("在跑的执行没有出现在投影里：%+v", view.Jobs)
	}
	if entry.Status != "running" || entry.Stage != "check" || entry.StageLabel != "源码检查" {
		t.Fatalf("当前阶段判错：%+v", entry)
	}
	// 这就是 ISS-07 的验收点：任一阶段能回答「谁在干」。
	if !entry.ExecutorKnown || entry.Executor != "i3-pipeline" {
		t.Fatalf("执行者没有从 stage 事实流到投影：%+v", entry)
	}
	if entry.StartedAt == "" || entry.ElapsedMS == nil {
		t.Fatalf("已耗时要能从账本时点算出来：%+v", entry)
	}
	// 正在跑：等待对象为空——它不是在等人接，它已经有人在干。
	if entry.Waiting != nil {
		t.Fatalf("正在执行不该显示成等待：%+v", entry.Waiting)
	}
	if entry.UnitID != "fee" || entry.ProjectID != "p1" || entry.Href == "" {
		t.Fatalf("作业缺少单元或跳转地址：%+v", entry)
	}
}

// TestLiveMarksLegacyExecutorUnknown 覆盖「判不了」：旧账本没有 executor 时投影如实留空，
// ExecutorKnown=false，页面据此标「判不了」，而不是拿 actor 冒充执行者。
func TestLiveMarksLegacyExecutorUnknown(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	path := backlogGenerationPath + "/" + job.ID

	reply := signedRequest(t, s, http.MethodPost, path+"/run-plan", RolePA, map[string]any{"environment": "test"})
	var plan backlogRunPlan
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &plan) != nil {
		t.Fatalf("未能核对本轮范围：%d %s", reply.Code, reply.Body)
	}
	registry := mustFacts(t, s, unitsLog)
	// 旧账本的形状：run.started 只有 id，stage 事实没有 executor。
	legacy := store.BacklogRunReservation{BacklogRunRequest: store.BacklogRunRequest{
		ID: "legacy-run", GenerationID: job.ID, ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		ConfirmationSeq: plan.ConfirmationSeq, SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash,
		Inputs: plan.Inputs, Environment: plan.Environment, AutomaticTestIDs: plan.AutomaticTestIDs,
		ManualTestIDs: plan.ManualTestIDs,
	}, Contract: &domain.BacklogRunContract{}}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogRunRequested, "PA", legacy, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, "fee")),
		Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogRunGuard},
	}); err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunStarted, map[string]string{"id": legacy.ID})
	backlogFact(t, s.Log, "fee", store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{
		ID: legacy.ID, BacklogRunWorkspace: store.BacklogRunWorkspace{Digest: "workspace", Generator: "go-backlog-workspace/v1"},
	})
	backlogFact(t, s.Log, "fee", store.FactBacklogRunStage, map[string]string{"id": legacy.ID, "stage": "check", "state": "running"})

	view := readLive(t, s, RoleBA)
	entry, ok := liveJobOf(view, liveKindBacklogRun, legacy.ID)
	if !ok {
		t.Fatalf("在跑的执行没有出现在投影里：%+v", view.Jobs)
	}
	if entry.ExecutorKnown || entry.Executor != "" {
		t.Fatalf("旧账本没有执行者，不能拿 actor 冒充：%+v", entry)
	}
	if entry.Status != "running" || entry.Stage != "check" {
		t.Fatalf("旧账本的阶段仍要如实给出：%+v", entry)
	}
}

// TestLiveWaitingOnManualVerification 覆盖「在等人」：自动执行已通过、人工验收
// 还没做完的执行仍算活跃，等待对象是人，页面要单独标色（界面微调清单 A-1）。
// 这条判据是纯函数，直接喂账本投影的形状测，不必再造一份完整执行。
func TestLiveWaitingOnManualVerification(t *testing.T) {
	run := &store.BacklogRun{
		BacklogRunRequest: store.BacklogRunRequest{ID: "manual-run", ProjectID: "p1", UnitID: "fee",
			ManualTestIDs: []string{"AC-003", "AC-004"}},
		Status: "passed", By: "PA", At: "2026-12-08T00:00:00Z", StartedAt: "2026-12-08T00:00:00Z",
		Manual: map[string]store.BacklogRunManual{"AC-003": {TestID: "AC-003", Passed: true}},
	}
	now := time.Date(2026, 12, 8, 0, 5, 0, 0, time.UTC)
	entry, ok := liveJobForRun(store.ProjectRow{ID: "p1", Name: "收费"}, store.Unit{ID: "fee", Name: "收费缴费"}, run, now)
	if !ok || entry.Waiting == nil || !entry.Waiting.Human || entry.Waiting.Code != "manual" {
		t.Fatalf("还剩人工项的执行应算在跑并标记等人：%+v %v", entry, ok)
	}
	if entry.Stage != "" {
		t.Fatalf("没有正在跑的节点时不应报某个阶段：%+v", entry)
	}
	if entry.ElapsedMS == nil || *entry.ElapsedMS != 5*time.Minute.Milliseconds() {
		t.Fatalf("已耗时应从 StartedAt 算到读取时刻：%+v", entry.ElapsedMS)
	}
	// 同一条执行把人工项判完就不再算活跃：它已经是历史，不该继续占「在跑」。
	run.Manual["AC-004"] = store.BacklogRunManual{TestID: "AC-004", Passed: true}
	if _, ok := liveJobForRun(store.ProjectRow{}, store.Unit{ID: "fee"}, run, now); ok {
		t.Fatal("人工项判完的执行不该继续显示为在跑")
	}
}

// TestLiveWaitingOnContract 覆盖另一种等待：执行停在澄清阶段，等人补交契约。
func TestLiveWaitingOnContract(t *testing.T) {
	entry, ok := liveJobForRun(store.ProjectRow{ID: "p1"}, store.Unit{ID: "fee"},
		&store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "clarify", ProjectID: "p1", UnitID: "fee"},
			Status: "clarification", At: "2026-12-08T00:00:00Z"}, time.Now())
	if !ok || entry.Waiting == nil || entry.Waiting.Code != "contract" || entry.Waiting.Human {
		t.Fatalf("澄清阶段的执行应等人补契约：%+v %v", entry, ok)
	}
}
