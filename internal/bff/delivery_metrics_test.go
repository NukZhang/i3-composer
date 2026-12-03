package bff

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestDeliveryMetricsCountsProvenRunsAndKeepsManualSeparate(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	backlogFact(t, s.Log, projectsLog, store.FactProjectCreated, map[string]string{"id": "p1", "name": "验收项目"})
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "seed", map[string]string{
		"id": "demo", "name": "演示种子",
	}); err != nil {
		t.Fatal(err)
	}
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	planResponse := signedRequest(t, s, http.MethodPost, backlogGenerationPath+"/"+job.ID+"/run-plan", RolePA,
		map[string]string{"environment": "test"})
	var plan backlogRunPlan
	if planResponse.Code != http.StatusOK || json.Unmarshal(planResponse.Body.Bytes(), &plan) != nil {
		t.Fatalf("核对执行范围：%d %s", planResponse.Code, planResponse.Body)
	}

	appendGuarded := func(kind, guard string, payload any) {
		t.Helper()
		_, err := s.Log.Append(t.Context(), "fee", kind, "PA", payload, store.AppendCondition{
			AfterSeq: len(mustFacts(t, s, "fee")),
			Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: guard},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	appendGuarded(store.FactBacklogGenerationConfirmed, store.FactBacklogGenerationGuard, map[string]any{
		"id": job.ID, "snapshot": map[string]any{"seq": job.SnapshotSeq, "hash": job.SnapshotHash},
	})
	emptyGen := job.BacklogGenerationRequest
	emptyGen.ID = "empty-generation"
	appendGuarded(store.FactBacklogGenerationRequested, store.FactBacklogGenerationGuard, emptyGen)
	backlogFact(t, s.Log, "fee", store.FactBacklogGenerationFinished, store.BacklogGenerationResult{
		ID: emptyGen.ID, Draft: &domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{EmptyReason: "缺少 Story"}},
	})
	failedGen := job.BacklogGenerationRequest
	failedGen.ID = "failed-generation"
	appendGuarded(store.FactBacklogGenerationRequested, store.FactBacklogGenerationGuard, failedGen)
	backlogFact(t, s.Log, "fee", store.FactBacklogGenerationFinished, store.BacklogGenerationResult{
		ID: failedGen.ID, Stage: "plan", Error: "夹具生成失败",
	})
	for _, label := range []string{"passed-pending", "passed-reviewed", "passed-without-proof", "failed-tests", "reconciled", "queued", "clarification", "unproven"} {
		reserve := store.BacklogRunReservation{BacklogRunRequest: store.BacklogRunRequest{
			ID: label, UnitID: "fee", ProjectID: "p1", RegistrySeq: job.RegistrySeq, GenerationID: job.ID,
			ConfirmationSeq: plan.ConfirmationSeq, SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash,
			Environment: "test", AutomaticTestIDs: []string{"AC-001"}, ManualTestIDs: []string{"AC-002"},
		}}
		if label != "clarification" {
			reserve.Contract = &domain.BacklogRunContract{}
		}
		if label == "unproven" {
			backlogFact(t, s.Log, "fee", store.FactBacklogRunRequested, reserve)
		} else {
			appendGuarded(store.FactBacklogRunRequested, store.FactBacklogRunGuard, reserve)
		}
		if label == "queued" || label == "clarification" {
			continue
		}
		backlogFact(t, s.Log, "fee", store.FactBacklogRunStarted, map[string]string{"id": label})
		result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{
			ID: label, Stage: "ready", Commit: "commit-evidence", ContainerID: "container-evidence",
			ImageDigest: "image-evidence", PassedTestIDs: []string{"AC-001"}, PreviewReady: true,
		}, PreviewTarget: "http://127.0.0.1:8765"}
		if label == "passed-without-proof" {
			result.ContainerID = ""
		}
		switch label {
		case "failed-tests":
			result = store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{
				ID: label, Stage: "tests", Error: "真实失败应计入分母",
			}}
		case "reconciled":
			result = store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{
				ID: label, Stage: "workflow", Error: "补记失败，但缺少实际结束时间",
			}}
		}
		backlogFact(t, s.Log, "fee", store.FactBacklogRunFinished, result)
		if label == "passed-reviewed" {
			backlogFact(t, s.Log, "fee", store.FactBacklogRunManual, store.BacklogRunManual{
				ID: label, TestID: "AC-002", Passed: false, Evidence: "人工已给出未通过的结论",
			})
			backlogFact(t, s.Log, "fee", store.FactBacklogRunFinished, result)
		}
	}

	var got struct {
		ProjectCreated struct{ Count int }
		Confirmations  struct {
			Count   int
			Samples []struct {
				Seq  int
				Href string
			}
		}
		Inputs                struct{ Ready, Total int }
		Generation, Automatic struct {
			Passed, Total int
			Duration      struct{ Count int }
			Samples       []struct{ RunID, ProjectID, Href string }
		}
		Manual   struct{ Completed, Passed, Total int }
		Failures []struct {
			Kind, Stage string
			Count       int
		}
	}
	before := mustFacts(t, s, "fee")
	reply := signedRequest(t, s, http.MethodGet, "/api/delivery-metrics?project=p1", RoleBA, nil)
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &got) != nil {
		t.Fatalf("指标接口读取失败：%d %s", reply.Code, reply.Body)
	}
	if got.ProjectCreated.Count != 1 || got.Confirmations.Count != 2 || got.Inputs.Ready < 5 || got.Inputs.Total < 5 {
		t.Fatalf("项目、输入、确认口径：%+v", got)
	}
	if got.Generation.Passed != 1 || got.Generation.Total != 3 ||
		got.Automatic.Passed != 2 || got.Automatic.Total != 6 || got.Automatic.Duration.Count != 4 ||
		got.Manual.Total != 2 || got.Manual.Completed != 1 || got.Manual.Passed != 0 || len(got.Failures) != 3 {
		t.Fatalf("应计入主动失败，去重并独立核算人工验证：%+v", got)
	}
	if len(got.Confirmations.Samples) != 2 || got.Confirmations.Samples[0].Href == got.Confirmations.Samples[1].Href {
		t.Fatalf("同一任务的两次确认应有不同证据入口：%+v", got.Confirmations)
	}
	for _, sample := range got.Confirmations.Samples {
		proof := signedRequest(t, s, http.MethodGet, sample.Href, RoleBA, nil)
		var row struct {
			Seq          int
			GenerationID string
		}
		if proof.Code != http.StatusOK || json.Unmarshal(proof.Body.Bytes(), &row) != nil ||
			row.Seq != sample.Seq || row.GenerationID != job.ID {
			t.Fatalf("确认入口应回读样本中精确的账本序号：%d %s", proof.Code, proof.Body)
		}
	}
	for _, entry := range got.Automatic.Samples {
		if entry.ProjectID != "p1" || !strings.Contains(entry.Href, "backlogRun="+entry.RunID) ||
			entry.RunID == "unproven" || entry.RunID == "clarification" {
			t.Fatalf("自动执行样本必须可定位且属于分母：%+v", entry)
		}
	}
	if !reflect.DeepEqual(before, mustFacts(t, s, "fee")) || fake.tookCall("/start") {
		t.Fatal("读取指标不能修改账本或调度任务")
	}
}

func TestDeliveryDurationUsesOnlyRecordedStartAndFinish(t *testing.T) {
	var duration deliveryDurationMetrics
	for _, times := range [][2]string{
		{"", "2026-12-03T06:30:01Z"},
		{"2026-12-03T06:30:01Z", ""},
		{"2026-12-03T06:30:02Z", "2026-12-03T06:30:01Z"},
	} {
		if sample := duration.record(times[0], times[1]); sample != nil || duration.Count != 0 || duration.AverageMS != nil {
			t.Fatalf("缺失或逆序的时间不是耗时样本：%+v", duration)
		}
	}
	zero := duration.record("2026-12-03T06:30:01Z", "2026-12-03T06:30:01Z")
	oneAndHalf := duration.record("2026-12-03T06:30:01Z", "2026-12-03T06:30:02.500Z")
	if zero == nil || *zero != 0 || oneAndHalf == nil || *oneAndHalf != 1500 || duration.Count != 2 ||
		duration.AverageMS == nil || *duration.AverageMS != 750 {
		t.Fatalf("耗时只取实测证据并支持同一时刻与子秒精度：%+v", duration)
	}
}
