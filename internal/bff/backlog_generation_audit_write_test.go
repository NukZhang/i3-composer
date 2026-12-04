package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestBacklogGenerationAuditDraftDecisions(t *testing.T) {
	s, _, _, fake := prototypeReviewFixture(t)
	s, handler := signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	detail := backlogGenerationPath + "/" + job.ID
	read := func() store.BacklogGeneration {
		t.Helper()
		rows, err := store.ProjectBacklogGenerations(job.ProjectID, job.UnitID, unitsLog,
			mustFacts(t, s, unitsLog), mustFacts(t, s, job.UnitID))
		if err != nil || len(rows) != 1 {
			t.Fatalf("draft replay: %+v %v", rows, err)
		}
		return rows[0]
	}
	send := func(route string, role Role, body any, status int) []byte {
		t.Helper()
		got := signedRequest(t, s, http.MethodPost, detail+route, role, body)
		if got.Code != status {
			t.Fatalf("%s = %d %s, want %d", route, got.Code, got.Body, status)
		}
		return got.Body.Bytes()
	}
	initial := read()
	send("/confirmation", RolePA, map[string]any{"opinion": "  initial review  ", "expectedRevision": 0}, http.StatusOK)
	confirmed := read()
	if confirmed.Confirmed == 0 {
		t.Fatal("missing accepted confirmation")
	}
	send("/rejection", RolePA, map[string]any{"opinion": "already decided", "expectedRevision": 0}, http.StatusConflict)
	edit := map[string]any{"stories": map[string]any{job.Draft.Stories[0].ID: map[string]string{"title": "revised scope"}}}
	send("/edits", RoleBA, map[string]any{"opinion": "scope change", "expectedRevision": 0, "edit": edit}, http.StatusOK)
	revised := read()
	before := len(mustFacts(t, s, job.UnitID))
	send("/edits", RoleBA, map[string]any{"opinion": "stale", "expectedRevision": 0, "edit": edit}, http.StatusConflict)
	send("/confirmation", RolePA, map[string]any{"opinion": "stale", "expectedRevision": 0}, http.StatusConflict)
	send("/rejection", RoleDA, map[string]any{"opinion": "wrong role", "expectedRevision": revised.Revision}, http.StatusForbidden)
	send("/rejection", RoleBA, map[string]any{"opinion": " ", "expectedRevision": revised.Revision}, http.StatusBadRequest)
	badUTF8 := prototypeReviewRequest(s.Handler(), http.MethodPost, detail+"/rejection",
		strings.NewReader(`{"opinion":"`+"\xff"+`"}`), "application/json", RoleBA, nil)
	if badUTF8.Code != http.StatusBadRequest || !strings.Contains(badUTF8.Body.String(), "UTF-8") {
		t.Fatalf("invalid UTF-8 rejection: %d %s", badUTF8.Code, badUTF8.Body)
	}
	if len(mustFacts(t, s, job.UnitID)) != before {
		t.Fatal("rejected writes changed the ledger")
	}
	body := send("/rejection", RoleBA, map[string]any{"opinion": "  revise the scope  ", "expectedRevision": revised.Revision}, http.StatusOK)
	var view struct {
		Draft struct {
			ConfirmedCurrent bool
			Rejection        *struct {
				Seq, Revision int
				Role, Opinion string
			}
		}
	}
	if err := json.Unmarshal(body, &view); err != nil || view.Draft.ConfirmedCurrent || view.Draft.Rejection == nil ||
		view.Draft.Rejection.Revision != revised.Revision || view.Draft.Rejection.Opinion != "revise the scope" || view.Draft.Rejection.Role != "BA" {
		t.Fatalf("rejection response: %s, %v", body, err)
	}
	reply := signedRequest(t, s, http.MethodGet, detail, RoleBA, nil)
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &view) != nil || view.Draft.Rejection == nil {
		t.Fatalf("rejection detail: %d %s", reply.Code, reply.Body)
	}
	anonymous := prototypeReviewRequest(s.Handler(), http.MethodGet, detail, nil, "", "", nil)
	if anonymous.Code != http.StatusOK || strings.Contains(anonymous.Body.String(), "revise the scope") {
		t.Fatalf("anonymous detail exposed the rejection opinion: %d %s", anonymous.Code, anonymous.Body)
	}
	facts := signedRequest(t, s, http.MethodGet, "/api/facts?pbc="+job.UnitID, RoleBA, nil)
	if facts.Code != http.StatusOK || strings.Contains(facts.Body.String(), "revise the scope") {
		t.Fatalf("generic facts exposed the rejection opinion: %d %s", facts.Code, facts.Body)
	}
	got := read()
	if got.Confirmed != confirmed.Confirmed || got.Revision != revised.Revision || len(got.HumanActions) != 3 {
		t.Fatalf("rejection changed historical confirmation: %+v", got)
	}
	versions := []struct{ kind, before, after string }{
		{"draft.confirmed", store.BacklogVersionSeq(initial.FinishedSeq), store.BacklogVersionSeq(initial.FinishedSeq)},
		{"draft.edited", store.BacklogVersionSeq(initial.FinishedSeq), store.BacklogVersionSeq(revised.Revision)},
		{"draft.rejected", store.BacklogVersionSeq(revised.Revision), store.BacklogVersionSeq(revised.Revision)},
	}
	for i, want := range versions {
		if action := got.HumanActions[i]; action.Kind != want.kind || action.Before != want.before || action.After != want.after || action.At == "" {
			t.Errorf("action = %+v, want %+v", action, want)
		}
	}
}

func TestBacklogGenerationAuditConcurrentEdits(t *testing.T) {
	s, _, _, fake := prototypeReviewFixture(t)
	s, handler := signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	before := len(mustFacts(t, s, job.UnitID))
	begin := make(chan struct{})
	statuses := make(chan int, 2)
	for _, opinion := range []string{"first edit", "second edit"} {
		go func() {
			<-begin
			body := map[string]any{"opinion": opinion, "expectedRevision": 0, "edit": map[string]any{
				"stories": map[string]any{job.Draft.Stories[0].ID: map[string]string{"title": opinion}},
			}}
			statuses <- signedRequest(t, s, http.MethodPost, editPath(job.ID), RoleBA, body).Code
		}()
	}
	close(begin)
	first, second := <-statuses, <-statuses
	if first+second != http.StatusOK+http.StatusConflict ||
		(first != http.StatusOK && second != http.StatusOK) || len(mustFacts(t, s, job.UnitID)) != before+1 {
		t.Fatalf("concurrent annotated edits returned %d and %d", first, second)
	}
}

func TestBacklogGenerationAuditRetryOpinionStaysWithChild(t *testing.T) {
	s, _, handler, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	var request store.BacklogGenerationRequest
	s.StartBacklog = func(_ context.Context, _ string, input wf.BacklogGenerationInput) error {
		request = input.Request
		return nil
	}
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	lock := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA,
		map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(lock.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	backlogRequest(t, handler, http.MethodPost, backlogGenerationPath, RolePA,
		map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash}, http.StatusAccepted)
	parent := request
	if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, parent, store.BacklogGenerationResult{Error: "fixture"}); err != nil {
		t.Fatal(err)
	}
	retry := backlogGenerationPath + "/" + parent.ID + "/retry"
	backlogRequest(t, handler, http.MethodPost, retry, RolePA, map[string]string{"opinion": "  retry locked inputs  "}, http.StatusAccepted)
	childID := request.ID
	before := len(mustFacts(t, s, parent.UnitID))
	backlogRequest(t, handler, http.MethodPost, retry, RolePA, map[string]string{"opinion": "second click"}, http.StatusAccepted)
	facts := mustFacts(t, s, parent.UnitID)
	jobs, err := store.ProjectBacklogGenerations(parent.ProjectID, parent.UnitID, unitsLog, mustFacts(t, s, unitsLog), facts)
	if err != nil || len(jobs) != 2 || len(facts) != before || jobs[0].ID != childID || len(jobs[0].HumanActions) != 1 {
		t.Fatalf("retry did not replay its child: %+v, %v", jobs, err)
	}
	if action := jobs[0].HumanActions[0]; action.Kind != "generation.retried" || action.Opinion != "retry locked inputs" ||
		action.Before != parent.ID || action.After != childID || action.Role != "PA" {
		t.Fatalf("retry audit = %+v", action)
	}
}
