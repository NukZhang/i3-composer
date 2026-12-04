package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestBacklogHumanDispatchRecordsOnlyOneAcceptedRequest(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusNotFound, map[string]string{"errorCode": "ERR_INSTANCE_ID_NOT_FOUND"})
			return
		}
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/start") {
			t.Errorf("unexpected workflow request: %s %s", r.Method, r.URL.Path)
		}
		http.Error(w, "fixture schedule failure", http.StatusServiceUnavailable)
	}))
	t.Cleanup(sidecar.Close)
	s.Dapr = dapr.New(sidecar.URL)
	unitBefore, registryBefore := len(mustFacts(t, s, run.UnitID)), len(mustFacts(t, s, unitsLog))
	detail := signedRequest(t, s, http.MethodGet, path, RolePA, nil)
	var current store.BacklogRun
	if detail.Code != http.StatusOK || json.Unmarshal(detail.Body.Bytes(), &current) != nil || current.DispatchSourceSeq != unitBefore {
		t.Fatalf("expected the accepted reservation sequence in run detail: %d %s", detail.Code, detail.Body)
	}
	for _, tc := range []struct {
		role Role
		body any
		want int
	}{
		{RoleSA, map[string]string{"opinion": "unauthorized"}, http.StatusForbidden},
		{RolePA, map[string]string{"opinion": "   "}, http.StatusBadRequest},
		{RolePA, map[string]string{"opinion": "missing sequence"}, http.StatusBadRequest},
		{RolePA, map[string]any{"opinion": "invalid sequence", "expectedSourceSeq": -1}, http.StatusBadRequest},
		{RolePA, nil, http.StatusInternalServerError},
	} {
		got := signedRequest(t, s, http.MethodPost, path+"/dispatch", tc.role, tc.body)
		if got.Code != tc.want || len(mustFacts(t, s, run.UnitID)) != unitBefore ||
			len(mustFacts(t, s, unitsLog)) != registryBefore {
			t.Fatalf("denied or legacy request changed ledger: %d %s", got.Code, got.Body)
		}
	}
	for _, opinion := range []string{"  retry dispatch  ", "duplicate opinion"} {
		got := signedRequest(t, s, http.MethodPost, path+"/dispatch", RolePA,
			map[string]any{"opinion": opinion, "expectedSourceSeq": current.DispatchSourceSeq})
		if got.Code != http.StatusInternalServerError {
			t.Fatalf("original scheduling error must remain visible: %d %s", got.Code, got.Body)
		}
	}
	facts := mustFacts(t, s, run.UnitID)
	if len(facts) != unitBefore+1 || len(mustFacts(t, s, unitsLog)) != registryBefore+1 {
		t.Fatalf("expected one request and one guard, unit facts: %+v", facts[unitBefore:])
	}
	request := facts[unitBefore]
	if request.Type != "backlog.run.dispatch.retry.requested" || request.Actor != "PA" ||
		!strings.Contains(string(request.Payload), `"opinion":"retry dispatch"`) {
		t.Fatalf("accepted request did not keep first signed opinion: %+v", request)
	}
	if slices.ContainsFunc(facts[unitBefore:], func(fact store.Fact) bool { return fact.Type == store.FactBacklogRunStarted }) {
		t.Fatal("dispatch request invented a workflow start")
	}
}

func TestBacklogHumanDispatchRejectsMalformedUTF8BeforeScheduling(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	body := strings.NewReader("{\"opinion\":\"\xff\"}")
	req := httptest.NewRequest(http.MethodPost, path+"/dispatch", body).WithContext(t.Context())
	cookie := httptest.NewRecorder()
	s.Sess.Issue(cookie, RolePA)
	req.AddCookie(cookie.Result().Cookies()[0])
	reply := httptest.NewRecorder()
	before, registry := len(mustFacts(t, s, run.UnitID)), len(mustFacts(t, s, unitsLog))
	s.Handler().ServeHTTP(reply, req)
	if reply.Code != http.StatusBadRequest || len(mustFacts(t, s, run.UnitID)) != before ||
		len(mustFacts(t, s, unitsLog)) != registry {
		t.Fatalf("malformed UTF-8 was accepted: %d %s", reply.Code, reply.Body)
	}
}

func TestBacklogHumanContractAndStageRetryKeepAcceptedOpinion(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	base := backlogGenerationPath + "/" + job.ID
	selection := map[string]any{"environment": "test", "excludedStoryIds": []string{"US-002"}}
	planResponse := signedRequest(t, s, http.MethodPost, base+"/run-plan", RolePA, selection)
	var plan backlogRunPlan
	if planResponse.Code != http.StatusOK || json.Unmarshal(planResponse.Body.Bytes(), &plan) != nil {
		t.Fatalf("cannot prepare run: %d %s", planResponse.Code, planResponse.Body)
	}
	selection["confirmationSeq"], selection["requestId"] = plan.ConfirmationSeq, "c0ee1c85-ae17-4a3c-b322-bf07424b3882"
	started := signedRequest(t, s, http.MethodPost, base+"/runs", RolePA, selection)
	var run store.BacklogRun
	if started.Code != http.StatusAccepted || json.Unmarshal(started.Body.Bytes(), &run) != nil || run.Status != "clarification" {
		t.Fatalf("expected clarification: %d %s", started.Code, started.Body)
	}
	path := base + "/runs/" + run.ID
	contract := json.RawMessage(`{"opinion":"  checked contract  ","spec":{"entity":"领料单","fields":[{"name":"reference","label":"领料单号","kind":"text","required":true}],"scenarios":[{"id":"AC-001","action":"register","input":{"reference":"LL-001"},"expectedStatus":201}]},"stories":[{"storyId":"US-001","actions":["register"]}]}`)
	confirmed := signedRequest(t, s, http.MethodPost, path+"/contract", RoleDA, contract)
	if confirmed.Code != http.StatusAccepted || strings.Contains(confirmed.Body.String(), "checked contract") {
		t.Fatalf("contract response changed or rejected opinion: %d %s", confirmed.Code, confirmed.Body)
	}
	var queued store.BacklogRun
	if err := json.Unmarshal(confirmed.Body.Bytes(), &queued); err != nil ||
		run.DispatchSourceSeq <= 0 || queued.DispatchSourceSeq <= run.DispatchSourceSeq {
		t.Fatalf("expected contract acceptance to replace the reservation sequence: %d -> %d, %v",
			run.DispatchSourceSeq, queued.DispatchSourceSeq, err)
	}
	unitBefore, registryBefore := len(mustFacts(t, s, run.UnitID)), len(mustFacts(t, s, unitsLog))
	fake.mu.Lock()
	callsBefore := len(fake.calls)
	fake.mu.Unlock()
	delayed := signedRequest(t, s, http.MethodPost, path+"/dispatch", RoleDA,
		map[string]any{"opinion": "delayed opinion", "expectedSourceSeq": run.DispatchSourceSeq})
	fake.mu.Lock()
	callsAfter := len(fake.calls)
	fake.mu.Unlock()
	if delayed.Code != http.StatusConflict || callsBefore != callsAfter || len(mustFacts(t, s, run.UnitID)) != unitBefore ||
		len(mustFacts(t, s, unitsLog)) != registryBefore {
		t.Fatalf("dispatch carrying the earlier reservation sequence must be rejected without side effects: %d %s",
			delayed.Code, delayed.Body)
	}
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStarted, map[string]string{"id": run.ID})
	finished := backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{ID: run.ID, Stage: "generate", Error: "fixture generator failed"},
	})
	s.StartBacklogRuntimeRetry = func(context.Context, string, wf.BacklogRunInput) error { return nil }
	for _, opinion := range []string{"  retry generator  ", "second opinion"} {
		retried := signedRequest(t, s, http.MethodPost, path+"/retry", RoleDA,
			map[string]any{"previousFinishedSeq": finished.Seq, "opinion": opinion})
		if retried.Code != http.StatusAccepted || strings.Contains(retried.Body.String(), "retry generator") {
			t.Fatalf("retry response changed or rejected opinion: %d %s", retried.Code, retried.Body)
		}
	}
	for kind, opinion := range map[string]string{store.FactBacklogRunAdmitted: "checked contract", store.FactBacklogRunRetry: "retry generator"} {
		var count int
		for _, fact := range mustFacts(t, s, run.UnitID) {
			if fact.Type != kind {
				continue
			}
			count++
			if fact.Actor != "DA" || !strings.Contains(string(fact.Payload), `"opinion":"`+opinion+`"`) {
				t.Fatalf("wrong accepted opinion for %s: %+v", kind, fact)
			}
		}
		if count != 1 {
			t.Fatalf("wanted one %s fact, got %d", kind, count)
		}
	}
}

func TestBacklogHumanManualOpinionIsPrivateInOrdinaryFacts(t *testing.T) {
	s, run, _ := backlogRecoveryFixture(t)
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunManual, store.BacklogRunManualRecord{
		BacklogRunManual: store.BacklogRunManual{ID: run.ID, TestID: "AC-manual", Evidence: "public acceptance evidence"},
		Opinion:          "private acceptance opinion",
	})
	reply := signedRequest(t, s, http.MethodGet, "/api/facts?pbc="+run.UnitID, RolePA, nil)
	body := reply.Body.String()
	if reply.Code != http.StatusOK || !strings.Contains(body, `"evidence":"public acceptance evidence"`) ||
		strings.Contains(body, "private acceptance opinion") {
		t.Fatalf("ordinary facts must keep evidence and omit the private opinion: %d %s", reply.Code, body)
	}
}
