package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestBacklogCoverageGinSpace(t *testing.T) {
	want := strings.Fields("AST-02 AST-08 AST-10 RUN-04 IOT-R07 IOT-R08 IOT-R09 IOT-R10 WKO-07 ECM-09 G-05 G-08")
	got := ExtractGinSpaceClauses("AST-02/08/10、RUN-04、IOT-R07~R10、WKO-07、ECM-09、G-05、G-08 FAST-01 G-055 REQ-01 AST-021X RUNNING IOT-R07-R10")
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if got := ExtractGinSpaceClauses("IOT-R07-R10 ECM-12/13 REQ-001 REQ-1234 AST-01~99"); !slices.Equal(got, strings.Fields("IOT-R07 IOT-R08 IOT-R09 IOT-R10 ECM-12 ECM-13 REQ-001 REQ-1234 AST-01")) {
		t.Fatal(got)
	}
	raw, err := os.ReadFile("../../docs/eval-cases/ginspace/reference-answer.md")
	if err != nil {
		t.Fatal(err)
	}
	ids := ExtractGinSpaceClauses(string(raw))
	for _, id := range []string{"AST-02", "AST-08", "AST-10", "ECM-09", "G-05", "G-08"} {
		if !slices.Contains(ids, id) {
			t.Errorf("缺少 %s", id)
		}
	}
}

func TestBacklogCoveragePages(t *testing.T) {
	var html strings.Builder
	story := BacklogStory{ID: "US-01"}
	for i := 1; i <= 36; i++ {
		fmt.Fprintf(&html, `<button data-page="P%02d" data-route="/asset/%d">页面%d</button>`, i, i, i)
		if i < 14 {
			story.ProtoPages = append(story.ProtoPages, fmt.Sprintf("P%02d", i))
		}
		if i == 14 {
			report := EvaluateBacklogCoverage([]BacklogSource{{Kind: "proto", Format: "html", Text: html.String()}}, BacklogDraft{BacklogPlan: BacklogPlan{Stories: []BacklogStory{story}}})
			p := report.ProtoPages
			if !p.Known || p.Total != 14 || p.Covered != 13 || !slices.Equal(p.Uncovered, []string{"P14"}) || p.Pages[0].Route != "/asset/1" || p.Pages[0].Title != "页面1" {
				t.Fatal(p)
			}
		}
	}
	pages := ExtractProtoPagesFromHTML(html.String() + `<h1>PAGE-01 登记</h1><div data-page-id="P02"></div><button id="page-P03"></button><script>"P37"</script>`)
	if len(pages) != 36 || pages[35].Code != "P36" {
		t.Fatal(pages)
	}
	pages = ExtractProtoPagesFromHTML(`<h1>PAGE-01 登记</h1><div data-page-id="P02"></div><button id="page-P03"></button><i data-route="#/asset-list"></i>`)
	if len(pages) != 4 || pages[0].Code != "P01" || pages[3].Code != "ASSET-LIST" {
		t.Fatal(pages)
	}
}

func TestBacklogCoverageEvidence(t *testing.T) {
	src := []BacklogSource{
		backlogFixture("prd", 1, "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n条款：AST-02/08\n页面：P01\n- Task: 校验领料单\n"),
		backlogFixture("ad", 2, "US-001 ECM-09\nRUN-04"),
		backlogFixture("brd", 3, "## fee\nWKO-07\n## other\nAST-13\nG-05"),
		backlogFixture("at", 4, "## AC-001 登记成功\nStory: US-001\nGiven 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n条款：G-05、REQ-999\n页面：P03"),
		backlogFixture("proto", 5, `<div data-page="P02" data-story="US-001"></div><div data-page="P03"></div>`),
	}
	src[2].UnitID = "fee"
	src[4].Format = "html"
	plan, err := GenerateBacklogPlan(src)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := GenerateBacklogChecks(src, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := AssembleBacklogDraft(plan, checks)
	if !slices.Equal(plan.Stories[0].ClauseIDs, strings.Fields("AST-02 AST-08 ECM-09")) || !slices.Equal(plan.Tasks[0].ProtoPages, strings.Fields("P01 P02")) {
		t.Fatal(plan)
	}
	r := EvaluateBacklogCoverage(src, draft)
	if r.Clauses.Total != 6 || r.Clauses.Covered != 4 || !slices.Equal(r.Clauses.Uncovered, strings.Fields("RUN-04 WKO-07")) || !slices.Equal(r.Clauses.Orphan, []string{"REQ-999"}) || r.ProtoPages.Covered != 2 || !slices.Equal(r.ProtoPages.Orphan, []string{"P01"}) {
		t.Fatalf("%+v", r)
	}
	raw, _ := json.Marshal(EvaluateBacklogCoverage(nil, draft))
	if strings.Count(string(raw), `"coveragePercent":null`) != 2 || strings.Count(string(raw), `"known":false`) != 2 {
		t.Fatal(string(raw))
	}
}

func TestBacklogCoverageModelTrace(t *testing.T) {
	prd := backlogFixture("prd", 1, "AST-02 设备 P01")
	src := []BacklogSource{prd, {Kind: "proto", Format: "html", Text: `<div data-page="P02"></div><script>secret</script>`}}
	sys, msg := BacklogAIPrompt(src, nil)
	if !strings.Contains(sys, "clauseIds") || !strings.Contains(sys, "protoPages") || !strings.Contains(msg, "P02") || strings.Contains(msg, "secret") {
		t.Fatal(sys, msg)
	}
	plan := BacklogPlan{Stories: []BacklogStory{{ID: "US-01", Title: "设备", Role: "管理员", Capability: "登记", Value: "追踪", Sources: []BacklogSourceRef{prd.ref(1, 1)}, ClauseIDs: []string{"ast-02", "AST-02"}}}, Tasks: []BacklogTask{{ID: "T-01", StoryID: "US-01", Title: "设备", ProtoPages: []string{"page-01"}}}}
	raw, _ := json.Marshal(plan)
	got, err := ParseAndValidateLLMBacklogPlan(raw, src)
	if err != nil || !slices.Equal(got.Stories[0].ClauseIDs, []string{"AST-02"}) || !slices.Equal(got.Tasks[0].ProtoPages, []string{"P01"}) {
		t.Fatal(got, err)
	}
	checks, err := ParseAndValidateLLMBacklogChecks([]byte(`{"tests":[{"id":"AT-01","given":"有效","when":"登记","then":"保存","storyIds":["US-01"],"clauseIds":["ast-02"],"protoPages":["p01"]}]}`), src, got)
	if err != nil || !slices.Equal(checks.Tests[0].ClauseIDs, []string{"AST-02"}) || !slices.Equal(checks.Tests[0].ProtoPages, []string{"P01"}) {
		t.Fatal(checks, err)
	}
}
