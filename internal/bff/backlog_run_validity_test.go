package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogHistoryAndResultValidityAfterUpstreamChange(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	path := backlogGenerationPath + "/" + job.ID
	reply := signedRequest(t, s, http.MethodPost, path+"/run-plan", RolePA, map[string]string{"environment": "test"})
	var plan backlogRunPlan
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &plan) != nil {
		t.Fatalf("未能核对本轮范围：%d %s", reply.Code, reply.Body)
	}
	registry := mustFacts(t, s, unitsLog)
	run := store.BacklogRunReservation{BacklogRunRequest: store.BacklogRunRequest{
		ID: "run-history", GenerationID: job.ID, ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		ConfirmationSeq: plan.ConfirmationSeq, SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash,
		Inputs: plan.Inputs, Environment: plan.Environment, AutomaticTestIDs: plan.AutomaticTestIDs,
	}, Contract: &domain.BacklogRunContract{}}
	_, err := s.Log.Append(t.Context(), "fee", store.FactBacklogRunRequested, "PA", run, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, "fee")),
		Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogRunGuard},
	})
	if err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunStarted, map[string]string{"id": run.ID})
	result := store.BacklogRunExecution{
		ID: run.ID, Stage: "ready", Commit: "commit-original", ImageDigest: "image-original",
		ContainerID: "container-original", PreviewReady: true, PassedTestIDs: plan.AutomaticTestIDs,
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: result, PreviewTarget: "http://127.0.0.1:7000",
	})

	type resultView struct {
		store.BacklogRun
		Checks   []domain.BacklogTest
		Validity struct {
			Status, Reason       string
			ChangedInputs, Rerun []string
		}
	}
	read := func(suffix string, out any) {
		t.Helper()
		got := signedRequest(t, s, http.MethodGet, path+suffix, RoleBA, nil)
		if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), out) != nil {
			t.Fatalf("历史接口读取失败：%s %d %s", suffix, got.Code, got.Body)
		}
	}
	var current resultView
	read("/runs/"+run.ID, &current)
	if current.Validity.Status != "current" {
		t.Errorf("换版前锁定证据应对应当前版本：%+v", current.Validity)
	}

	backlogDraft(t, s.Log, "fee", domain.PRD, "9.0.1", domain.StDraft, "# 替换 PRD")
	beforeRead := mustFacts(t, s, "fee")
	var historical resultView
	read("/runs/"+run.ID, &historical)
	if historical.Validity.Status != "changed" || !slices.Equal(historical.Validity.ChangedInputs, []string{"prd"}) ||
		!slices.Contains(historical.Validity.Rerun, "tests") || !slices.Contains(historical.Validity.Rerun, "build") ||
		!slices.Contains(historical.Validity.Rerun, "preview") {
		t.Errorf("必须显示换版来源及需重跑节点：%+v", historical.Validity)
	}
	if !reflect.DeepEqual(historical.Result, &result) || !reflect.DeepEqual(historical.Checks, current.Checks) {
		t.Fatalf("历史结果及锁定的验收项必须保留：%+v", historical)
	}
	var history struct{ Runs []resultView }
	read("/runs", &history)
	if len(history.Runs) != 1 || !reflect.DeepEqual(history.Runs[0].Validity, historical.Validity) {
		t.Fatalf("列表与详情应共享有效性结论：%+v", history.Runs)
	}
	health := signedRequest(t, s, http.MethodGet, path+"/runs/"+run.ID+"/preview/status", RoleBA, nil)
	if !bytes.Contains(health.Body.Bytes(), []byte(`"freshness":"changed"`)) {
		t.Errorf("即使预览不可达也应提供历史有效性：%s", health.Body)
	}
	if !reflect.DeepEqual(beforeRead, mustFacts(t, s, "fee")) {
		t.Fatal("回读历史不会改写业务账本")
	}
}

func TestBacklogValidityRetainsChangedInputsAfterReplacementConfirmation(t *testing.T) {
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{
		ID: "old-run", RegistrySeq: 7, GenerationID: "old-backlog", ConfirmationSeq: 20,
		SnapshotSeq: 12, SnapshotHash: "old-inputs",
	}}
	replacement := store.BacklogGeneration{
		BacklogGenerationRequest: store.BacklogGenerationRequest{
			ID: "replacement", RegistrySeq: 7, SnapshotSeq: 25, SnapshotHash: "replacement-inputs",
		},
		Confirmed: 30, ConfirmedDraft: &domain.BacklogDraft{},
		ConfirmedSnapshot: &domain.BacklogConfirmedSnapshot{Seq: 25, Hash: "replacement-inputs"},
	}
	evidence := backlogRunEvidence{
		registrySeq: 7, runs: []store.BacklogRun{run}, jobs: []store.BacklogGeneration{replacement},
		snapshots: []backlogSnapshotSummary{
			{BacklogSnapshot: store.BacklogSnapshot{Seq: 25, Hash: "replacement-inputs"}, Freshness: store.BacklogInputsCurrent},
			{BacklogSnapshot: store.BacklogSnapshot{Seq: 12, Hash: "old-inputs"}, Freshness: store.BacklogInputsChanged, Changed: []string{"prd"}},
		},
	}
	got := evidence.validity(&run)
	if got.Status != store.BacklogInputsChanged || !slices.Equal(got.ChangedInputs, []string{"prd"}) ||
		len(got.Rerun) == 0 || got.Rerun[0] != "workspace" {
		t.Errorf("替换版已确认，仍应显示原 PRD 变更并从代码阶段重跑：%+v", got)
	}

	evidence.snapshots[0].Freshness = store.BacklogInputsChanged
	got = evidence.validity(&run)
	if got.Status != store.BacklogInputsChanged || !slices.Equal(got.ChangedInputs, []string{"prd"}) ||
		len(got.Rerun) == 0 || got.Rerun[0] != "lock-inputs" {
		t.Errorf("替换版的输入再次变化，应从锁定输入重跑：%+v", got)
	}
}

func TestBacklogValidityRequiresComparableCodeForLegacyRun(t *testing.T) {
	legacy := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{
		ID: "legacy", RegistrySeq: 7, GenerationID: "backlog", ConfirmationSeq: 20, Environment: "test",
		SnapshotSeq: 12, SnapshotHash: "inputs",
	}}
	newer := store.BacklogRun{BacklogRunRequest: legacy.BacklogRunRequest,
		Workspace: &store.BacklogRunWorkspace{Digest: "new-workspace"},
	}
	newer.ID = "newer"
	evidence := backlogRunEvidence{
		registrySeq: 7, runs: []store.BacklogRun{newer, legacy},
		jobs: []store.BacklogGeneration{{
			BacklogGenerationRequest: store.BacklogGenerationRequest{
				ID: "backlog", RegistrySeq: 7, SnapshotSeq: 12, SnapshotHash: "inputs",
			},
			Confirmed: 20, ConfirmedDraft: &domain.BacklogDraft{},
		}},
		snapshots: []backlogSnapshotSummary{{
			BacklogSnapshot: store.BacklogSnapshot{Seq: 12, Hash: "inputs"}, Freshness: store.BacklogInputsCurrent,
		}},
	}
	if got := evidence.validity(&legacy); got.Status != store.BacklogInputsUnknown {
		t.Errorf("同环境已有新工作区，旧轮缺少可比较的代码证据：%+v", got)
	}

	evidence.runs[0].Environment = "dev"
	if got := evidence.validity(&legacy); got.Status != store.BacklogInputsCurrent {
		t.Errorf("另一环境的工作区不影响旧轮判断：%+v", got)
	}
}

func TestBacklogReceiptEvidenceSkipsRowsOutsideNotificationLimit(t *testing.T) {
	s, _, _, _ := prototypeReviewFixture(t)
	// 模拟归属变化后无法重放登记边界。被截断的回执无须读取这段证据。
	registration, err := s.Log.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "fee", Proj: "p2", Kind: domain.KindPBC.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, "fee", store.FactUnitCreated, map[string]string{"registrySeq": "invalid"})
	const id = "older-receipt"
	_, err = s.Log.Append(t.Context(), "fee", store.FactBacklogRunRequested, "PA", store.BacklogRunReservation{
		BacklogRunRequest: store.BacklogRunRequest{
			ID: id, UnitID: "fee", ProjectID: "p2", RegistrySeq: registration.Seq,
		},
		Contract: &domain.BacklogRunContract{},
	}, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{
			Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunGuard,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{ID: id, Stage: "workflow", Error: "历史失败"},
	})
	for range 60 {
		backlogFact(t, s.Log, "fee", store.FactTagCreated, map[string]string{"tag": "newer"})
	}

	reply := signedRequest(t, s, http.MethodGet, "/api/notifications", RoleBA, nil)
	var body struct{ Notifications []notification }
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &body) != nil {
		t.Fatalf("被截断回执的证据不应影响通知列表：%d %s", reply.Code, reply.Body)
	}
	if len(body.Notifications) != 60 || slices.ContainsFunc(body.Notifications, func(note notification) bool { return note.Receipt != nil }) {
		t.Fatalf("通知列表应只保留较新的 60 条通知，收到 %d 条", len(body.Notifications))
	}
}
