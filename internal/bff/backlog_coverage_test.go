package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func coverageFixture(t *testing.T) (*Server, http.Handler, string) {
	t.Helper()
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n条款：AST-02/08\n页面：P01\n- Task: 校验领料单\n")
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.2", "draft", "## AC-001 登记成功\nStory: US-001\nGiven 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n")
	reviewStatus(t, uploadDeliveryPrototype(t, h, "?pbc=fee", "prototype.html", `<button data-page="P01">登记</button><button data-page="P02">打印</button>`, RolePA), 201)
	preflight := backlogPreflight(t, h, backlogInputsPath)
	lock := backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": preflight.Token}, 201)
	var snap store.BacklogSnapshot
	if err := json.Unmarshal(lock.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	s.StartBacklog = func(context.Context, string, wf.BacklogGenerationInput) error { return nil }
	backlogRequest(t, h, "POST", backlogGenerationPath, RolePA, map[string]any{"snapshotSeq": snap.Seq, "snapshotHash": snap.Hash}, 202)
	job := mustGenerations(t, s)[0]
	src, err := s.BacklogGenerationSources(t.Context(), s.Log, job.BacklogGenerationRequest)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.GenerateBacklogPlan(src)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := domain.GenerateBacklogChecks(src, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan, checks)
	if _, err = s.Log.FinishBacklogGeneration(t.Context(), unitsLog, job.BacklogGenerationRequest, store.BacklogGenerationResult{Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	return s, h, job.ID
}

func TestBacklogCoveragePinnedRevision(t *testing.T) {
	s, h, id := coverageFixture(t)
	edit := signedRequest(t, s, "POST", editPath(id), RolePA, map[string]any{"edit": map[string]any{"stories": map[string]any{"US-001": map[string]any{"clauseIds": []string{" ast-02 ", "AST-02", "G-05"}, "protoPages": []string{"p02", "PAGE-02"}}}}})
	if edit.Code != 200 {
		t.Fatal(edit.Body)
	}
	check := readDraft(t, s, id).Check
	if !check.Eligible || !slices.Equal(check.UncoveredPages, []string{"P01"}) || !slices.Equal(check.UncoveredClauses, []string{"AST-08"}) {
		t.Fatal(check)
	}
	confirmBacklog(t, s, h, id)
	reply := materialize(t, h, id, map[string]any{"data": []string{"fee.claim.order"}}, 200)
	if reply.Created != 1 || !slices.Equal(reply.Items[0].ProtoPages, []string{"P02"}) {
		t.Fatal(reply)
	}
	path := "/api/items/" + reply.Items[0].ItemID + "?pbc=fee"
	read := func() store.Item {
		var result struct{ Item store.Item }
		res := backlogRequest(t, h, "GET", path, RolePA, nil, 200)
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Item
	}
	it := read()
	if !slices.Equal(it.ClauseIDs, []string{"AST-02", "G-05"}) || !slices.Equal(it.ProtoPages, []string{"P02"}) || it.Source == nil || it.Source.Backlog == nil || !slices.Equal(it.Source.Backlog.ClauseIDs, it.ClauseIDs) || !slices.Equal(it.Source.Backlog.ProtoPages, it.ProtoPages) {
		t.Fatal(it)
	}
	backlogRequest(t, h, "PATCH", path, RolePA, map[string]any{"clauseIds": []string{"ecm-09"}, "protoPages": []string{}}, 200)
	if it = read(); len(it.ProtoPages) != 0 || !slices.Equal(it.ClauseIDs, []string{"ECM-09"}) || len(it.Source.Backlog.ClauseIDs) != 2 {
		t.Fatal(it)
	}
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.3", "draft", "AST-13")
	n := len(mustFacts(t, s, "fee"))
	res := backlogRequest(t, h, "GET", backlogGenerationPath+"/"+id+"/coverage", RoleBA, nil, 200)
	var r domain.BacklogCoverageReport
	if err := json.Unmarshal(res.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.ProtoPages.Total != 2 || !slices.Equal(r.ProtoPages.Uncovered, []string{"P01"}) || r.Clauses.Total != 2 || r.Clauses.Covered != 1 || !slices.Equal(r.Clauses.Orphan, []string{"G-05"}) || !slices.Equal(r.Clauses.Uncovered, []string{"AST-08"}) || len(mustFacts(t, s, "fee")) != n {
		t.Fatal(res.Body)
	}
}
func TestBacklogCoverageUnknown(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	job := editableBacklog(t, s, h)
	res := backlogRequest(t, h, "GET", backlogGenerationPath+"/"+job.ID+"/coverage", RoleBA, nil, 200)
	if strings.Count(res.Body.String(), `"known":false`) != 2 || strings.Count(res.Body.String(), `"coveragePercent":null`) != 2 {
		t.Fatal(res.Body)
	}
}
