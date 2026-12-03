package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogRunRejectsActiveRunAcrossConfirmations(t *testing.T) {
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
	units, err := store.ProjectUnits(registry)
	if err != nil {
		t.Fatal(err)
	}
	var registrySeq int
	for _, unit := range units.Units {
		if unit.ID == "fee" {
			registrySeq = unit.RegistrySeq
		}
	}
	old := store.BacklogRunReservation{
		BacklogRunRequest: store.BacklogRunRequest{
			ID: "older-running-backlog", GenerationID: "older-confirmation", ConfirmationSeq: plan.ConfirmationSeq - 1,
			ProjectID: "p1", UnitID: "fee", RegistrySeq: registrySeq, Environment: "dev",
		},
		Contract: &domain.BacklogRunContract{},
	}
	_, err = s.Log.Append(t.Context(), "fee", store.FactBacklogRunRequested, "PA", old, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{
			Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogRunGuard,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunStarted, map[string]string{"id": old.ID})
	before := len(mustFacts(t, s, "fee"))
	payload := map[string]any{
		"environment": "test", "confirmationSeq": plan.ConfirmationSeq, "requestId": "ca40a1f5-091a-46de-8551-535d976b3ac8",
	}
	reply = signedRequest(t, s, http.MethodPost, path+"/runs", RolePA, payload)
	if reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), old.ID) {
		t.Fatalf("同 PBC 的新确认版本应遇到原运行：%d %s", reply.Code, reply.Body)
	}
	if len(mustFacts(t, s, "fee")) != before || fake.tookCall("/start") {
		t.Fatal("冲突请求不能追加预约或发起工作流")
	}
	backlogFact(t, s.Log, "fee", store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{ID: old.ID, Stage: "tests", Error: "测试未通过"},
	})
	reply = signedRequest(t, s, http.MethodPost, path+"/runs", RolePA, payload)
	var queued store.BacklogRun
	if reply.Code != http.StatusAccepted || json.Unmarshal(reply.Body.Bytes(), &queued) != nil || queued.ID == "" || queued.ID == old.ID {
		t.Fatalf("原运行结束后应允许新确认版本执行：%d %s", reply.Code, reply.Body)
	}
	old.ID = "another-queued-backlog"
	// 只有仍与当前确认和输入一致的排队执行继续占用本 PBC。
	old.GenerationID, old.ConfirmationSeq = job.ID, plan.ConfirmationSeq
	old.SnapshotSeq, old.SnapshotHash = plan.SnapshotSeq, plan.SnapshotHash
	old.Inputs = plan.Inputs
	_, err = s.Log.Append(t.Context(), "fee", store.FactBacklogRunRequested, "PA", old, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{
			Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunGuard,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	before = len(mustFacts(t, s, "fee"))
	reply = signedRequest(t, s, http.MethodPost, path+"/runs/"+queued.ID+"/contract", RoleDA, map[string]string{})
	if reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), old.ID) {
		t.Fatalf("补交澄清不能与已排队的执行并发：%d %s", reply.Code, reply.Body)
	}
	if len(mustFacts(t, s, "fee")) != before || fake.tookCall("/start") {
		t.Fatal("冲突的澄清请求不能修改契约或发起执行")
	}
}

func TestBacklogRunOverlappingSameRequestReturnsOneReservation(t *testing.T) {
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
	payload := map[string]any{
		"environment": "test", "confirmationSeq": plan.ConfirmationSeq, "requestId": "778b6915-bab1-493d-be6e-f72b41aa76a0",
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	begin := make(chan struct{})
	for range 2 {
		go func() {
			<-begin
			responses <- signedRequest(t, s, http.MethodPost, path+"/runs", RolePA, payload)
		}()
	}
	close(begin)
	first, second := <-responses, <-responses
	if first.Code != http.StatusAccepted || second.Code != http.StatusAccepted || first.Body.String() != second.Body.String() {
		t.Fatalf("同一请求标识的并发响应应指向唯一预约：%d %s；%d %s", first.Code, first.Body, second.Code, second.Body)
	}
	var count int
	for _, fact := range mustFacts(t, s, "fee") {
		if fact.Type == store.FactBacklogRunRequested {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("同一请求写入了 %d 条可见预约", count)
	}
}

func TestBacklogContractCannotQueueWithStaleRegistryProofs(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	path := backlogGenerationPath + "/" + job.ID
	selection := map[string]any{"environment": "test", "excludedStoryIds": []string{"US-002"}}
	reply := signedRequest(t, s, http.MethodPost, path+"/run-plan", RolePA, selection)
	var plan backlogRunPlan
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &plan) != nil {
		t.Fatalf("未能核对本轮范围：%d %s", reply.Code, reply.Body)
	}
	selection["confirmationSeq"], selection["requestId"] = plan.ConfirmationSeq, "c0ee1c85-ae17-4a3c-b322-bf07424b3882"
	reply = signedRequest(t, s, http.MethodPost, path+"/runs", RolePA, selection)
	var waiting store.BacklogRun
	if reply.Code != http.StatusAccepted || json.Unmarshal(reply.Body.Bytes(), &waiting) != nil || waiting.Status != "clarification" {
		t.Fatalf("夹具需要一个待澄清预约：%d %s", reply.Code, reply.Body)
	}
	unitHead, registryHead := len(mustFacts(t, s, "fee")), len(mustFacts(t, s, unitsLog))
	newRun := store.BacklogRunReservation{
		BacklogRunRequest: store.BacklogRunRequest{
			ID: "racing-active-backlog", GenerationID: "racing-generation", ConfirmationSeq: plan.ConfirmationSeq + 1,
			ProjectID: "p1", UnitID: "fee", RegistrySeq: waiting.RegistrySeq, Environment: "test",
		},
		Contract: &domain.BacklogRunContract{},
	}
	var writeOnce sync.Once
	writeResult := make(chan error, 1)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 另一条执行在本次澄清读完登记账、开始读单元账时写入完整预约。
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log:fee:head") {
			writeOnce.Do(func() {
				_, err := s.Log.Append(r.Context(), "fee", store.FactBacklogRunRequested, "PA", newRun, store.AppendCondition{
					AfterSeq: unitHead,
					Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: registryHead, ProofType: store.FactBacklogRunGuard},
				})
				writeResult <- err
			})
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	client := dapr.New(sidecar.URL)
	reader := NewServer(store.New(client, "fake"), client, NewSessions([]byte("test-key")), "dapr")
	required := true
	contract := domain.BacklogRunContract{
		Spec: domain.ServiceSpec{
			Entity: "领料单",
			Fields: []domain.SpecField{{Name: "reference", Label: "领料单号", Kind: "text", Required: &required}},
			Scenarios: []domain.SpecScenario{{ID: "AC-001", Action: "register",
				Input: map[string]string{"reference": "LL-001"}, ExpectedStatus: 201}},
		},
		Stories: []domain.BacklogRunStoryContract{{StoryID: "US-001", Actions: []string{"register"}}},
	}
	reply = signedRequest(t, reader, http.MethodPost, path+"/runs/"+waiting.ID+"/contract", RoleDA, contract)
	select {
	case err := <-writeResult:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("没有制造登记账与单元账读时不同步")
	}
	if reply.Code != http.StatusConflict || fake.tookCall("/start") {
		t.Fatalf("登记账变更后，旧澄清不得占用执行器：%d %s", reply.Code, reply.Body)
	}
	if got := len(mustFacts(t, s, "fee")); got != unitHead+1 {
		t.Fatalf("只应有竞态中的新预约，单元账增长 %d 条", got-unitHead)
	}
}
