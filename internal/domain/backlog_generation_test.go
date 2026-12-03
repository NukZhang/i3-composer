package domain

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func backlogFixture(kind string, seq int, text string) BacklogSource {
	return BacklogSource{
		Kind: kind, Version: "1.0.3", Format: "markdown", Text: text,
		Digest: specSHA(text), SourceSeq: seq,
	}
}

func TestGenerateBacklogAcceptanceFixture(t *testing.T) {
	prd := backlogFixture("prd", 7, "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n- Task: 校验领料单\n")
	at := backlogFixture("at", 9, "## AC-001 登记成功\nStory: US-001\nGiven 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n")
	sources := []BacklogSource{at, prd}

	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Stories) != 1 || len(plan.Tasks) != 1 || plan.EmptyReason != "" {
		t.Fatalf("plan = %+v", plan)
	}
	story := plan.Stories[0]
	wantStory := BacklogStory{
		ID: "US-001", Title: "登记领料", Role: "仓管员", Capability: "登记领料", Value: "追踪库存",
		Status: "draft", Sources: []BacklogSourceRef{{"prd", prd.Version, prd.Digest, 7, 1, 2}},
		AcceptanceIDs: []string{}, DependsOn: []string{},
	}
	if !reflect.DeepEqual(story, wantStory) {
		t.Fatalf("story = %+v, want %+v", story, wantStory)
	}
	wantTask := BacklogTask{
		ID: "US-001-T1", StoryID: "US-001", Title: "校验领料单",
		Sources: []BacklogSourceRef{{"prd", prd.Version, prd.Digest, 7, 3, 3}},
	}
	if !reflect.DeepEqual(plan.Tasks[0], wantTask) {
		t.Fatalf("task = %+v, want %+v", plan.Tasks[0], wantTask)
	}

	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	wantTest := BacklogTest{
		ID: "AC-001", Title: "登记成功", Given: "有效的领料单", When: "仓管员登记领料", Then: "库存记录更新",
		StoryIDs: []string{"US-001"}, Sources: []BacklogSourceRef{{"at", at.Version, at.Digest, 9, 1, 5}},
	}
	if !reflect.DeepEqual(checks.Tests, []BacklogTest{wantTest}) || len(checks.Gaps) != 0 {
		t.Fatalf("checks = %+v", checks)
	}

	draft := AssembleBacklogDraft(plan, checks)
	if !reflect.DeepEqual(draft.Stories[0].AcceptanceIDs, []string{"AC-001"}) || len(plan.Stories[0].AcceptanceIDs) != 0 {
		t.Fatalf("draft = %+v, original plan = %+v", draft, plan)
	}
}

func TestGenerateBacklogMarkdownVariantsAndOrdering(t *testing.T) {
	prd := backlogFixture("prd", 1, "\ufeff# Product\r\n\r\n"+
		"- **US-020** View inventory\r\n  As an auditor, I want to view inventory so that I can verify stock.\r\n"+
		"  - **Priority:** P1\r\n  - Depends on: US-003\r\n  - Acceptance criteria: `AC-020`, AC-005\r\n"+
		"  - Task: Validate inventory filters\r\n    - Owner: UI team\r\n"+
		"- US-003 Record inventory\r\n  As a clerk I want to record inventory so I can track stock.\r\n")
	at := backlogFixture("at", 2, "# Tests\n## AC-020 View results\n"+
		"- **Given:** inventory exists\n- **When:** I filter\n- **Then:** only matching stock is shown\n"+
		"## AT-002 Record inventory\nStories: US-003, US-020\nGiven stock arrived When I record it Then inventory increases\n"+
		"## AC-005 Audit records\nStory: US-003\nGiven stock exists\nWhen I audit it\nThen I see the records\n")
	sources := []BacklogSource{prd, at}
	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Stories) != 2 || len(plan.Tasks) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	first := plan.Stories[0]
	if first.ID != "US-020" || first.Role != "auditor" || first.Value != "I can verify stock" ||
		first.Priority != "P1" || !reflect.DeepEqual(first.DependsOn, []string{"US-003"}) ||
		plan.Tasks[0].Owner != "UI team" || plan.Tasks[0].Sources[0].EndLine != 9 ||
		plan.Stories[1].ID != "US-003" {
		t.Fatalf("plan = %+v", plan)
	}
	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks.Tests) != 3 || len(checks.Gaps) != 0 ||
		checks.Tests[0].ID != "AC-020" || !reflect.DeepEqual(checks.Tests[0].StoryIDs, []string{"US-020"}) ||
		!reflect.DeepEqual(checks.Tests[0].Sources[1], BacklogSourceRef{"prd", prd.Version, prd.Digest, 1, 7, 7}) ||
		checks.Tests[1].ID != "AT-002" || !reflect.DeepEqual(checks.Tests[1].StoryIDs, []string{"US-020", "US-003"}) ||
		!reflect.DeepEqual(checks.Tests[2].StoryIDs, []string{"US-020", "US-003"}) {
		t.Fatalf("checks = %+v", checks)
	}
	draft := AssembleBacklogDraft(plan, checks)
	if !reflect.DeepEqual(draft.Stories[0].AcceptanceIDs, []string{"AC-020", "AT-002", "AC-005"}) {
		t.Fatalf("draft = %+v", draft)
	}
}

func TestGenerateBacklogUsesOnlyExplicitInScopeEvidence(t *testing.T) {
	prd := backlogFixture("prd", 3, "# PRD\n"+
		"## US-001 Record stock\nAs a clerk, I want to record stock so that I can audit inventory.\n"+
		"Acceptance: AC-999\n"+
		"## US-002 List orders\nAs an auditor, I want to list orders so that I can reconcile them.\n"+
		"## US-003 Missing narrative\n- Task: Never emitted\n"+
		"## Out of scope\n### US-004 Outside scope\nAs a clerk, I want export so that I can audit.\n"+
		"## Current scope\n"+
		"````markdown\n```\n## US-005 Example\nAs a clerk, I want export so that I can audit.\n````\n"+
		"<!--\n## US-006 Hidden\nAs a clerk, I want export so that I can audit.\n-->\n"+
		"> ## US-007 Quoted\n> As a clerk, I want export so that I can audit.\n")
	at := backlogFixture("at", 5, "## AC-001 Implied relationship\nGiven US-002 exists\nWhen I read it\nThen it appears\n"+
		"## AC-002 Partial check\nStory: US-002\nGiven Stock exists\nWhen I view it\n"+
		"## AC-003 Outside scope\nStory: US-004, US-001\nGiven stock exists\nWhen I record it\nThen I see it\n"+
		"## AC-004 Unknown prefix\nStory: US-002-extra, XUS-002\nGiven stock exists\nWhen I record it\nThen I see it\n"+
		"## AC-005 Duplicate steps\nStory: US-001\nGiven stock exists\nGiven stock changes\nWhen I record it\nThen I see it\n")
	sources := []BacklogSource{prd, backlogFixture("brd", 4, prd.Text), at}
	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Stories) != 2 || len(plan.Tasks) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks.Tests) != 3 || checks.Tests[0].ID != "AC-001" || checks.Tests[0].StoryIDs == nil || len(checks.Tests[0].StoryIDs) != 0 ||
		checks.Tests[1].ID != "AC-003" || !reflect.DeepEqual(checks.Tests[1].StoryIDs, []string{"US-001"}) ||
		checks.Tests[2].ID != "AC-004" || checks.Tests[2].StoryIDs == nil || len(checks.Tests[2].StoryIDs) != 0 {
		t.Fatalf("checks = %+v", checks)
	}
	got := make(map[[2]string]bool)
	for _, gap := range checks.Gaps {
		if gap.Reason == "" {
			t.Fatalf("missing reason: %+v", gap)
		}
		got[[2]string{gap.StoryID, gap.TestID}] = true
	}
	want := map[[2]string]bool{
		{"", "AC-001"}: true, {"US-002", "AC-002"}: true, {"US-004", "AC-003"}: true,
		{"US-002-EXTRA", "AC-004"}: true, {"US-001", "AC-999"}: true, {"US-002", ""}: true,
		{"US-001", "AC-005"}: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gaps = %+v", checks.Gaps)
	}
}

func TestGenerateBacklogEmptyAndJSONContract(t *testing.T) {
	plan, err := GenerateBacklogPlan([]BacklogSource{backlogFixture("ad", 5, "## US-999 Example")})
	if err != nil || len(plan.Stories) != 0 || plan.EmptyReason == "" {
		t.Fatalf("plan = %+v, error = %v", plan, err)
	}
	checks, err := GenerateBacklogChecks(nil, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := AssembleBacklogDraft(plan, checks)
	data, err := json.Marshal(draft)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"stories", "tasks", "tests", "gaps"} {
		if string(obj[key]) != "[]" {
			t.Fatalf("%s must be an empty array, got %s", key, data)
		}
	}
	if len(obj) != 5 || obj["emptyReason"] == nil {
		t.Fatalf("draft JSON = %s", data)
	}
	typed, err := json.Marshal(BacklogDraft{
		BacklogPlan: BacklogPlan{
			Stories: []BacklogStory{{Sources: []BacklogSourceRef{{}}}}, Tasks: []BacklogTask{{}},
		},
		BacklogChecks: BacklogChecks{Tests: []BacklogTest{{}}, Gaps: []BacklogGap{{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "storyId", "testId", "sourceSeq", "startLine", "endLine", "storyIds", "acceptanceIds", "dependsOn", "sources"} {
		if !strings.Contains(string(typed), `"`+key+`"`) {
			t.Fatalf("missing JSON key %q: %s", key, typed)
		}
	}
}

func TestGenerateBacklogRejectsAmbiguousOrOversizedInputs(t *testing.T) {
	text := "## US-001 Record stock\nAs a clerk, I want to record stock so that I can audit inventory.\n"
	source := backlogFixture("prd", 3, text)
	tampered := source
	tampered.Text += "Changed after locking"
	for _, tc := range []struct {
		name string
		src  []BacklogSource
	}{
		{"digest mismatch", []BacklogSource{tampered}},
		{"two PRD pins", []BacklogSource{source, backlogFixture("prd", 4, text)}},
		{"duplicate story ID", []BacklogSource{backlogFixture("prd", 3, text+text)}},
		{"oversized source", []BacklogSource{backlogFixture("prd", 3, strings.Repeat("x", 4<<20))}},
		{"oversized typed plan", []BacklogSource{backlogFixture("prd", 3, strings.Replace(text, "Record stock", strings.Repeat("x", 512<<10), 1))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if plan, err := GenerateBacklogPlan(tc.src); err == nil || len(plan.Stories) != 0 {
				t.Fatalf("plan = %+v, expected error, got %v", plan, err)
			}
		})
	}
	plan, err := GenerateBacklogPlan([]BacklogSource{source})
	if err != nil {
		t.Fatal(err)
	}
	at := "## AC-001 Stock recorded\nStory: US-001\nGiven stock exists\nWhen I record it\nThen I see it\n"
	for _, text := range []string{at + at, strings.Replace(at, "I see it", strings.Repeat("x", 512<<10), 1)} {
		if checks, err := GenerateBacklogChecks([]BacklogSource{backlogFixture("at", 4, text)}, plan); err == nil || len(checks.Tests) != 0 {
			t.Fatalf("checks = %+v, expected error, got %v", checks, err)
		}
	}
}

func TestGenerateBacklogNestedSectionsAndQuotedExamples(t *testing.T) {
	prd := backlogFixture("prd", 3, "# PRD\n\n"+
		"    ## US-099 Indented example\n    As a clerk, I want to guess so that I can guess.\n\n"+
		"<pre>\n## US-098 HTML example\nAs a clerk, I want to guess so that I can guess.\n</pre>\n"+
		"## US-001 Work in C#\nAs a clerk, I want to record stock so that I can audit.\n"+
		"### Tasks\n- Verify the stock record\n- Task: Save the stock record\n- TBD\n"+
		"### Acceptance Criteria\n- AC-001\n")
	at := backlogFixture("at", 4, "## AC-001 Completed\nGiven stock exists\nWhen I record it\nThen it is tracked\n")
	sources := []BacklogSource{prd, at}
	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Stories) != 1 || plan.Stories[0].Title != "Work in C#" ||
		len(plan.Tasks) != 2 || plan.Tasks[0].Title != "Verify the stock record" {
		t.Fatalf("plan = %+v", plan)
	}
	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks.Tests) != 1 || len(checks.Gaps) != 0 ||
		!reflect.DeepEqual(checks.Tests[0].StoryIDs, []string{"US-001"}) ||
		!reflect.DeepEqual(checks.Tests[0].Sources[1], prd.ref(17, 17)) {
		t.Fatalf("checks = %+v", checks)
	}
}

func TestGenerateBacklogChecksRejectsCrossVersionPlan(t *testing.T) {
	prd := backlogFixture("prd", 3, "## US-001 Work\nAs a clerk, I want to work so that I can finish.\nAcceptance: AC-001\n")
	plan, err := GenerateBacklogPlan([]BacklogSource{prd})
	if err != nil {
		t.Fatal(err)
	}
	prd.SourceSeq++
	at := backlogFixture("at", 5, "## AC-001 Completed\nGiven work exists\nWhen I do it\nThen it is tracked\n")
	if checks, err := GenerateBacklogChecks([]BacklogSource{prd, at}, plan); err == nil || len(checks.Tests) != 0 {
		t.Fatalf("checks = %+v, expected cross-version error, got %v", checks, err)
	}
}

func TestGenerateBacklogKeepsExactSupportingAnchors(t *testing.T) {
	prd := backlogFixture("prd", 3, "## US-001 Work\nAs a clerk, I want to work so that I can finish.\n"+
		"## US-002 Rest\nAs a clerk, I want to rest so that I can recover.\n")
	brd := backlogFixture("brd", 1, "# Objectives\nUS-001A is different\nWork is tracked by US-001。\n")
	ad := backlogFixture("ad", 4, "# Design\n- Story: US-002\n- Story: XUS-001\n## Out of Scope\nUS-001\n")
	proto := backlogFixture("proto", 5, "<html>\n<script>let fake = 'US-001';</script>\n"+
		"<!-- US-001 -->\n<section data-story-id=\"US-002-extra\">Unrelated</section>\n"+
		"<section\n  data-story-id=\"US-001\">Work</section>\n<div>Story US-002</div>\n</html>")
	proto.Format = "html"
	plan, err := GenerateBacklogPlan([]BacklogSource{proto, brd, prd, ad})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]BacklogSourceRef{
		{prd.ref(1, 2), brd.ref(3, 3), proto.ref(5, 6)},
		{prd.ref(3, 4), ad.ref(2, 2), proto.ref(7, 7)},
	}
	if len(plan.Stories) != len(want) {
		t.Fatalf("plan = %+v", plan)
	}
	for i, story := range plan.Stories {
		if !reflect.DeepEqual(story.Sources, want[i]) {
			t.Fatalf("story %s sources = %+v, want %+v", story.ID, story.Sources, want[i])
		}
	}
}

func TestGenerateBacklogAllocatesStableIDForExplicitNarrative(t *testing.T) {
	narrative := "As an inventory clerk, I want to count stock so that I can reconcile it.\n"
	prd := backlogFixture("prd", 3, "# PRD\n"+narrative+"- Task: Compare counts\n- Acceptance: AC-001\n")
	plan, err := GenerateBacklogPlan([]BacklogSource{prd})
	if err != nil || len(plan.Stories) != 1 || len(plan.Tasks) != 1 {
		t.Fatalf("plan = %+v, error = %v", plan, err)
	}
	id := plan.Stories[0].ID
	if id == "" || plan.Tasks[0].StoryID != id || plan.Stories[0].Title != "count stock" || plan.Stories[0].Sources[0].StartLine != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	brd := backlogFixture("brd", 2, "Unrelated "+id+"\n")
	shifted := backlogFixture("prd", 4, "# PRD\n\n"+narrative)
	again, err := GenerateBacklogPlan([]BacklogSource{brd, shifted})
	if err != nil || len(again.Stories) != 1 || again.Stories[0].ID != id || len(again.Stories[0].Sources) != 1 {
		t.Fatalf("shifted plan = %+v, error = %v", again, err)
	}
	collision := backlogFixture("prd", 5, narrative+"## "+id+" Explicit\nAs a clerk, I want to work so that I can finish.\n")
	distinct, err := GenerateBacklogPlan([]BacklogSource{collision})
	if err != nil || len(distinct.Stories) != 2 || distinct.Stories[0].ID == id || distinct.Stories[1].ID != id {
		t.Fatalf("collision plan = %+v, error = %v", distinct, err)
	}
	at := backlogFixture("at", 6, "## AC-001 Reconcile stock\nGiven stock exists\nWhen I count it\nThen I reconcile it\n"+
		"## AC-002 Coincidental ID\nStory: "+id+"\nGiven stock exists\nWhen I count it\nThen I reconcile it\n")
	checks, err := GenerateBacklogChecks([]BacklogSource{at, prd}, plan)
	if err != nil || len(checks.Tests) != 2 || len(checks.Gaps) != 1 || checks.Gaps[0].TestID != "AC-002" ||
		!reflect.DeepEqual(checks.Tests[0].StoryIDs, []string{id}) || len(checks.Tests[1].StoryIDs) != 0 {
		t.Fatalf("checks = %+v, error = %v", checks, err)
	}
}

// 一条 AT 用例写了类型、数据、预期和「人工」标记：这些字段要原样带进 Test List，
// 人工验证要标明原因，不能伪装成自动通过（#157）。
func TestBacklogTestCarriesTypeDataExpectedAndManual(t *testing.T) {
	prd := backlogFixture("prd", 1, "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n")
	at := backlogFixture("at", 2, "## AC-001 登记成功\nStory: US-001\n"+
		"Given 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n"+
		"类型：接口\n数据需求：三张测试领料单\n预期结果：库存减少 3\n人工：需真机扫码验证\n")
	plan, err := GenerateBacklogPlan([]BacklogSource{prd, at})
	if err != nil {
		t.Fatal(err)
	}
	checks, err := GenerateBacklogChecks([]BacklogSource{prd, at}, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks.Tests) != 1 || len(checks.Gaps) != 0 {
		t.Fatalf("checks = %+v", checks)
	}
	got := checks.Tests[0]
	if got.Type != "接口" || got.Data != "三张测试领料单" || got.Expected != "库存减少 3" {
		t.Fatalf("类型/数据/预期没带上：%+v", got)
	}
	if !got.Manual || got.ManualReason == "" {
		t.Fatalf("应判定为人工验证并留下原因：%+v", got)
	}
}

// 全自动的用例（Type/Data/Expected 齐全、标「自动：是」）不带人工标记。
func TestBacklogTestAutomatedStaysNonManual(t *testing.T) {
	prd := backlogFixture("prd", 1, "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n")
	at := backlogFixture("at", 2, "## AC-001 登记成功\nStory: US-001\n"+
		"Given 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n自动化：是\n")
	plan, _ := GenerateBacklogPlan([]BacklogSource{prd, at})
	checks, err := GenerateBacklogChecks([]BacklogSource{prd, at}, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks.Tests) != 1 || checks.Tests[0].Manual {
		t.Fatalf("自动用例不该判为人工：%+v", checks.Tests)
	}
}

// 没有验收映射的 Story 要被点名，供确认时拦截（#157 第二条）。
func TestUnmappedStoriesListsStoriesWithoutMapping(t *testing.T) {
	prd := backlogFixture("prd", 1, "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n"+
		"## US-002 查看库存\n作为仓管员，我希望查看库存，以便估补货。\n")
	// 只给 US-001 一条完整用例，US-002 没有。
	at := backlogFixture("at", 2, "## AC-001 登记成功\nStory: US-001\n"+
		"Given 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n")
	plan, err := GenerateBacklogPlan([]BacklogSource{prd, at})
	if err != nil {
		t.Fatal(err)
	}
	checks, err := GenerateBacklogChecks([]BacklogSource{prd, at}, plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := checks.UnmappedStories(); !reflect.DeepEqual(got, []string{"US-002"}) {
		t.Fatalf("UnmappedStories = %v, want [US-002]", got)
	}
}

func TestBacklogManualMappingRequiresReason(t *testing.T) {
	prd := backlogFixture("prd", 1, "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n"+
		"## US-002 审核领料\n作为主管，我希望审核领料，以便核对库存。\n")
	at := backlogFixture("at", 2, "## AC-001 现场登记\nStory: US-001\n"+
		"Given 有效领料单\nWhen 登记\nThen 库存更新\n人工：是\n"+
		"## AC-002 现场复核\nStory: US-002\n"+
		"Given 已登记\nWhen 复核\nThen 结果已记录\n人工：是\n"+
		"## AC-003 扫码复核\nStory: US-002\n"+
		"Given 纸质凭条\nWhen 用相机扫描\nThen 条码与记录一致\nManual: Check the QR code on site\n")
	sources := []BacklogSource{prd, at}
	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks.Tests) != 3 || !checks.Tests[0].Manual || checks.Tests[0].ManualReason != "" ||
		!checks.Tests[2].Manual || checks.Tests[2].ManualReason != "Check the QR code on site" {
		t.Fatalf("人工用例及原始原因应保留在测试清单：%+v", checks.Tests)
	}
	if got := checks.UnmappedStories(); !reflect.DeepEqual(got, []string{"US-001"}) {
		t.Fatalf("缺少原因的人工用例不能单独满足验收：%v", got)
	}
	checks.Gaps = nil
	legacy := checks
	legacy.Tests = slices.Clone(checks.Tests)
	legacy.Tests[2].ManualReason = ""
	recovered := legacy.RecoverBacklogManualReasons(sources)
	if got := recovered.UnmappedStories(); !reflect.DeepEqual(got, []string{"US-001"}) ||
		recovered.Tests[2].ManualReason != "Check the QR code on site" || legacy.Tests[2].ManualReason != "" {
		t.Fatalf("应从锁定 AT 恢复旧用例原因，保持原草稿不变：%+v", recovered)
	}
	if got := checks.UnmappedStories(); !reflect.DeepEqual(got, []string{"US-001"}) {
		t.Fatalf("旧草稿没有落下原因缺口时仍须阻断：%v", got)
	}
}

func TestBacklogManualFlagsKeepEvidence(t *testing.T) {
	for _, tc := range []struct {
		key, input string
		manual     bool
		reason     string
	}{
		{"人工", "是（）", true, ""},
		{"manual", "yes (TBD)", true, ""},
		{"automated", "No (Requires a USB token)", true, "Requires a USB token"},
		{"自动化", "否（需真人核对）", true, "需真人核对"},
		{"人工", "需真机扫码验证", true, "需真机扫码验证"},
		{"自动化", "是", false, ""},
	} {
		if manual, reason := backlogManualFlag(tc.key, tc.input); manual != tc.manual || reason != tc.reason {
			t.Errorf("%q %q 得到 %t %q，预期 %t %q", tc.key, tc.input, manual, reason, tc.manual, tc.reason)
		}
	}
}
