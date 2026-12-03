package bff

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogTaskContractIsBoundToBothReservations(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	generation := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, generation.ID)
	path := backlogGenerationPath + "/" + generation.ID
	planReply := signedRequest(t, s, http.MethodPost, path+"/run-plan", RolePA, map[string]string{"environment": "test"})
	var plan backlogRunPlan
	if planReply.Code != http.StatusOK || json.Unmarshal(planReply.Body.Bytes(), &plan) != nil {
		t.Fatalf("核对运行范围：%d %s", planReply.Code, planReply.Body)
	}
	payload := map[string]any{"environment": "test", "confirmationSeq": plan.ConfirmationSeq,
		"requestId": "ca40a1f5-091a-46de-8551-535d976b3ac8"}
	start := signedRequest(t, s, http.MethodPost, path+"/runs", RolePA, payload)
	if start.Code != http.StatusAccepted {
		t.Fatalf("预约代码任务：%d %s", start.Code, start.Body)
	}
	var run store.BacklogRun
	if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, factType, id, path string
	}{
		{"backlog-generation", store.FactBacklogGenerationRequested, generation.ID, path},
		{"code-execution", store.FactBacklogRunRequested, run.ID, path + "/runs/" + run.ID},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			type taskView struct {
				ID, ProjectID, UnitID, SnapshotHash string
				RegistrySeq, SnapshotSeq            int
				TaskContract                        map[string]any
			}
			var recorded, detail taskView
			for _, fact := range mustFacts(t, s, "fee") {
				if fact.Type == tc.factType {
					var candidate taskView
					if err := json.Unmarshal(fact.Payload, &candidate); err != nil {
						t.Fatal(err)
					}
					if candidate.ID == tc.id {
						recorded = candidate
					}
				}
			}
			if recorded.TaskContract["type"] != tc.kind || recorded.TaskContract["goal"] == "" ||
				recorded.TaskContract["riskLevel"] == nil || recorded.TaskContract["executionStrategy"] == nil ||
				recorded.TaskContract["successCriteria"] == nil || recorded.ProjectID != "p1" ||
				recorded.UnitID != "fee" || recorded.RegistrySeq < 1 || recorded.SnapshotSeq != plan.SnapshotSeq ||
				recorded.SnapshotHash != plan.SnapshotHash {
				t.Fatalf("预约事实缺少完整契约和锁定范围：%+v", recorded)
			}
			reply := signedRequest(t, s, http.MethodGet, tc.path, RoleBA, nil)
			if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &detail) != nil ||
				!reflect.DeepEqual(detail, recorded) {
				t.Fatalf("详情应回读原预约契约：%d %s", reply.Code, reply.Body)
			}
		})
	}
}

func TestBacklogTaskContractRejectsMissingFieldsBeforeDispatch(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	backlogReadyDrafts(t, s.Log)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	locked := signedRequest(t, s, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": preflight.Token})
	var snapshot store.BacklogSnapshot
	if locked.Code != http.StatusCreated || json.Unmarshal(locked.Body.Bytes(), &snapshot) != nil {
		t.Fatalf("锁定快照：%d %s", locked.Code, locked.Body)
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
	assertFields := func(path string, role Role, body any, expected []string) {
		t.Helper()
		before := mustFacts(t, s, "fee")
		reply := signedRequest(t, s, http.MethodPost, path, role, body)
		var rejected struct{ Fields []store.BacklogTaskFieldError }
		if reply.Code != http.StatusConflict || json.Unmarshal(reply.Body.Bytes(), &rejected) != nil {
			t.Fatalf("无效契约必须返回字段错误：%d %s", reply.Code, reply.Body)
		}
		var got []string
		for _, issue := range rejected.Fields {
			got = append(got, issue.Field)
		}
		if !reflect.DeepEqual(got, expected) || fake.tookCall("/start") ||
			!reflect.DeepEqual(before, mustFacts(t, s, "fee")) {
			t.Fatalf("字段错误、状态或调度不符：%+v", rejected)
		}
	}
	genTask := store.NewBacklogGenerationTask()
	genTask.SuccessCriteria, genTask.RiskLevel = nil, ""
	generation := store.BacklogGenerationRequest{
		ID: "invalid-generation-task", ProjectID: "p1", UnitID: "fee", RegistrySeq: snapshot.RegistrySeq,
		SnapshotSeq: snapshot.Seq, SnapshotHash: snapshot.Hash, TaskContract: genTask,
	}
	appendGuarded(store.FactBacklogGenerationRequested, store.FactBacklogGenerationGuard, generation)
	assertFields(backlogGenerationPath, RolePA, map[string]any{
		"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash,
	}, []string{"successCriteria", "riskLevel"})

	codeTask := store.NewBacklogCodeTask([]string{"   "})
	codeTask.RiskLevel = ""
	snapshot.Pins[0].Version = ""
	run := store.BacklogRunReservation{
		BacklogRunRequest: store.BacklogRunRequest{
			ID: "invalid-code-task", GenerationID: generation.ID, ProjectID: "p1", UnitID: "fee", RegistrySeq: snapshot.RegistrySeq,
			SnapshotSeq: snapshot.Seq, SnapshotHash: snapshot.Hash, ConfirmationSeq: snapshot.Seq + 1,
			Inputs: snapshot.Pins, IncludedStoryIDs: []string{"US-001"}, Environment: "test", TaskContract: codeTask,
		},
		Contract: &domain.BacklogRunContract{},
	}
	appendGuarded(store.FactBacklogRunRequested, store.FactBacklogRunGuard, run)
	assertFields(backlogGenerationPath+"/"+generation.ID+"/runs/"+run.ID+"/dispatch", RoleDA, nil,
		[]string{"successCriteria", "riskLevel", "inputs.brd"})
}

func TestBacklogRunDispatchRequiresOriginalTaskEvidence(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	path := backlogGenerationPath + "/" + job.ID
	planResponse := signedRequest(t, s, http.MethodPost, path+"/run-plan", RolePA, map[string]string{"environment": "test"})
	var plan backlogRunPlan
	if planResponse.Code != http.StatusOK || json.Unmarshal(planResponse.Body.Bytes(), &plan) != nil {
		t.Fatalf("核对范围：%d %s", planResponse.Code, planResponse.Body)
	}
	base := store.BacklogRunRequest{
		GenerationID: job.ID, ProjectID: job.ProjectID, UnitID: job.UnitID, RegistrySeq: job.RegistrySeq,
		SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash, Inputs: plan.Inputs,
		ConfirmationSeq: plan.ConfirmationSeq, Environment: plan.Environment, TaskContractVersion: store.BacklogTaskContractV1,
		AutomaticTestIDs: plan.AutomaticTestIDs, ManualTestIDs: plan.ManualTestIDs,
		TaskContract: store.NewBacklogCodeTask(plan.SuccessCriteria),
	}
	for _, story := range plan.Stories {
		if story.Included {
			base.IncludedStoryIDs = append(base.IncludedStoryIDs, story.ID)
		}
	}
	for _, tc := range []struct {
		field  string
		change func(*store.BacklogRunRequest)
	}{
		{"taskContract", func(req *store.BacklogRunRequest) { req.TaskContract = nil }},
		{"snapshot", func(req *store.BacklogRunRequest) { req.Inputs[0].Version += "-changed" }},
		{"confirmationSeq", func(req *store.BacklogRunRequest) { req.ConfirmationSeq++ }},
		{"backlog", func(req *store.BacklogRunRequest) { req.IncludedStoryIDs = []string{"US-invalid"} }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			req := base
			req.ID = "invalid-" + tc.field
			req.Inputs = append([]store.BacklogInputPin(nil), base.Inputs...)
			tc.change(&req)
			_, err := s.Log.Append(t.Context(), req.UnitID, store.FactBacklogRunRequested, "PA", store.BacklogRunReservation{
				BacklogRunRequest: req, Contract: &domain.BacklogRunContract{},
			}, store.AppendCondition{
				AfterSeq: len(mustFacts(t, s, req.UnitID)),
				Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunGuard},
			})
			if err != nil {
				t.Fatal(err)
			}
			before := mustFacts(t, s, req.UnitID)
			reply := signedRequest(t, s, http.MethodPost, path+"/runs/"+req.ID+"/dispatch", RoleDA, nil)
			var rejected struct{ Fields []store.BacklogTaskFieldError }
			if reply.Code != http.StatusConflict || json.Unmarshal(reply.Body.Bytes(), &rejected) != nil ||
				len(rejected.Fields) != 1 || rejected.Fields[0].Field != tc.field {
				t.Fatalf("应按对应字段拦截：%d %s", reply.Code, reply.Body)
			}
			if fake.tookCall("/start") || !reflect.DeepEqual(before, mustFacts(t, s, req.UnitID)) {
				t.Fatal("缺少原始任务凭据时不能启动工作流或写账")
			}
		})
	}
}
