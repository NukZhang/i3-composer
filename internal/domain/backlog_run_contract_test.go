package domain

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func backlogContractFixture() (BacklogDraft, BacklogRunContract) {
	required, existing := true, false
	draft := BacklogDraft{
		BacklogPlan: BacklogPlan{Stories: []BacklogStory{{ID: "US-001"}, {ID: "US-002"}, {ID: "US-003"}}},
		BacklogChecks: BacklogChecks{Tests: []BacklogTest{
			{ID: "AC-1", Title: "入场登记", Given: "访客已到达", When: "提交登记", Then: "保留登记资料", StoryIDs: []string{"US-001"}},
			{ID: "AC-2", Title: "查询不到", Given: "访客未登记", When: "查询登记", Then: "说明没有该登记", StoryIDs: []string{"US-002"}},
			{ID: "AC-3", Title: "纸质签名", Given: "访客已登记", When: "核对签名", Then: "签名可辨认", StoryIDs: []string{"US-003"}, Manual: true},
		}},
	}
	contract := BacklogRunContract{
		Spec: ServiceSpec{
			Entity: "访客",
			Fields: []SpecField{{Name: "kind", Label: "类型", Kind: "enum", Required: &required, Values: []string{"面试"}}},
			Scenarios: []SpecScenario{
				{ID: "AC-1", Title: "替代标题", Given: "替代前提", When: "替代动作", Then: "替代预期", Action: "register", Input: map[string]string{"kind": "面试"}, ExpectedStatus: 201},
				{ID: "AC-2", Action: "lookup", LookupExisting: &existing, ExpectedStatus: 404},
				{ID: "AC-3", Action: "register", Input: map[string]string{"kind": "面试"}, ExpectedStatus: 201},
			},
		},
		Stories: []BacklogRunStoryContract{
			{StoryID: "US-001", Actions: []string{"register"}},
			{StoryID: "US-002", Actions: []string{"lookup"}},
			{StoryID: "US-003", Actions: []string{"register"}},
		},
	}
	return draft, contract
}

func backlogContractAD(t *testing.T, contract BacklogRunContract) string {
	t.Helper()
	data, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	return "锁定技术方案\n\n\x60\x60\x60backlog-run-contract\n" + string(data) + "\n\x60\x60\x60\n"
}

func TestResolveBacklogRunContractFromLockedAD(t *testing.T) {
	draft, contract := backlogContractFixture()
	got, gaps := ResolveBacklogRunContract(draft, []string{"US-001", "US-003"}, backlogContractAD(t, contract), nil)
	if len(gaps) != 0 {
		t.Fatalf("unexpected gaps: %+v", gaps)
	}
	if len(got.Spec.Scenarios) != 1 || len(got.Stories) != 2 || got.Stories[1].StoryID != "US-003" {
		t.Fatalf("wrong selected scope: %+v", got)
	}
	scenario, locked := got.Spec.Scenarios[0], draft.Tests[0]
	if scenario.ID != locked.ID || scenario.Title != locked.Title || scenario.Given != locked.Given ||
		scenario.When != locked.When || scenario.Then != locked.Then || scenario.ExpectedStatus != 201 || scenario.Input["kind"] != "面试" {
		t.Fatalf("scenario did not retain the executable data and locked assertions: %+v", scenario)
	}
}

func TestResolveBacklogRunContractSuppliedFallbackClonesData(t *testing.T) {
	draft, contract := backlogContractFixture()
	contract.Spec.Scenarios = contract.Spec.Scenarios[:2]
	contract.Stories = contract.Stories[:2]
	got, gaps := ResolveBacklogRunContract(draft, []string{"US-001", "US-002"}, "从自然语言描述登记和查询", &contract)
	if len(gaps) != 0 {
		t.Fatalf("unexpected gaps: %+v", gaps)
	}
	if len(got.Spec.Scenarios) != 2 || got.Spec.Scenarios[0].Then != draft.Tests[0].Then || contract.Spec.Scenarios[0].Then != "替代预期" {
		t.Fatalf("locked assertions were not copied independently: %+v", got)
	}
	got.Spec.Scenarios[0].Input["kind"] = "变更"
	*got.Spec.Scenarios[1].LookupExisting = true
	*got.Spec.Fields[0].Required = false
	got.Spec.Fields[0].Values[0] = "变更"
	got.Stories[0].Actions[0] = "lookup"
	if contract.Spec.Scenarios[0].Input["kind"] != "面试" || *contract.Spec.Scenarios[1].LookupExisting ||
		!*contract.Spec.Fields[0].Required || contract.Spec.Fields[0].Values[0] != "面试" || contract.Stories[0].Actions[0] != "register" {
		t.Fatal("returned contract aliases supplied data")
	}
}

func TestResolveBacklogRunContractReportsFixtureAndCoverageGaps(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*BacklogRunContract)
		storyID string
		testID  string
	}{
		{"missing story", func(c *BacklogRunContract) { c.Stories = c.Stories[1:] }, "US-001", ""},
		{"missing scenario", func(c *BacklogRunContract) { c.Spec.Scenarios = c.Spec.Scenarios[1:] }, "US-001", "AC-1"},
		{"duplicate scenario", func(c *BacklogRunContract) { c.Spec.Scenarios = append(c.Spec.Scenarios, c.Spec.Scenarios[0]) }, "US-001", "AC-1"},
		{"unsupported story action", func(c *BacklogRunContract) { c.Stories[0].Actions[0] = "delete" }, "US-001", ""},
		{"unmapped scenario action", func(c *BacklogRunContract) { c.Stories[0].Actions[0] = "lookup" }, "US-001", "AC-1"},
		{"unknown scenario", func(c *BacklogRunContract) { c.Spec.Scenarios[0].ID = "AC-99" }, "", "AC-99"},
		{"unsupported action", func(c *BacklogRunContract) { c.Spec.Scenarios[0].Action = "delete" }, "US-001", "AC-1"},
		{"missing input", func(c *BacklogRunContract) { c.Spec.Scenarios[0].Input = nil }, "US-001", "AC-1"},
		{"unknown input", func(c *BacklogRunContract) { c.Spec.Scenarios[0].Input["unknown"] = "值" }, "US-001", "AC-1"},
		{"contradictory fixture", func(c *BacklogRunContract) { c.Spec.Scenarios[0].Input["kind"] = "未知" }, "US-001", "AC-1"},
		{"missing status", func(c *BacklogRunContract) { c.Spec.Scenarios[0].ExpectedStatus = 0 }, "US-001", "AC-1"},
		{"bad status", func(c *BacklogRunContract) { c.Spec.Scenarios[0].ExpectedStatus = 200 }, "US-001", "AC-1"},
		{"contradictory lookup", func(c *BacklogRunContract) { c.Spec.Scenarios[1].ExpectedStatus = 200 }, "US-002", "AC-2"},
		{"missing lookup fixture", func(c *BacklogRunContract) { c.Spec.Scenarios[1].LookupExisting = nil }, "US-002", "AC-2"},
		{"invalid field", func(c *BacklogRunContract) { c.Spec.Fields[0].Name = "bad field" }, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft, contract := backlogContractFixture()
			tc.change(&contract)
			got, gaps := ResolveBacklogRunContract(draft, []string{"US-001", "US-002"}, backlogContractAD(t, contract), nil)
			requireBacklogContractGap(t, got, gaps, tc.storyID, tc.testID)
		})
	}
}

func TestResolveBacklogRunContractRejectsUnusableAD(t *testing.T) {
	draft, contract := backlogContractFixture()
	ad := backlogContractAD(t, contract)
	for _, tc := range []struct {
		name   string
		ad     string
		reason string
	}{
		{"freeform only", "Given 有访客 When register kind=面试 Then 201", "backlog-run-contract"},
		{"unclosed", strings.TrimSuffix(ad, "\x60\x60\x60\n"), "结束"},
		{"malformed JSON", strings.Replace(ad, "{", "[", 1), "JSON"},
		{"multiple blocks", ad + ad, "多个"},
		{"unknown JSON field", strings.Replace(ad, "\"expectedStatus\":201", "\"expectedStatus\":201,\"httpStatus\":201", 1), "httpStatus"},
		{"duplicate JSON field", strings.Replace(ad, "\"expectedStatus\":201", "\"expectedStatus\":400,\"expectedStatus\":201", 1), "expectedStatus"},
		{"null fixture value", strings.Replace(ad, "\"kind\":\"面试\"", "\"kind\":null", 1), "kind"},
		{"commented example", "<!--\n" + ad + "-->\n", "backlog-run-contract"},
		{"nested example", "~~~~markdown\n" + ad + "~~~~\n", "backlog-run-contract"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, gaps := ResolveBacklogRunContract(draft, []string{"US-001"}, tc.ad, nil)
			if !reflect.DeepEqual(got, BacklogRunContract{}) || !slices.ContainsFunc(gaps, func(g BacklogRunContractGap) bool {
				return strings.Contains(g.Detail, tc.reason)
			}) {
				t.Fatalf("expected a gap mentioning %q, got %+v and %+v", tc.reason, got, gaps)
			}
		})
	}
}

func TestResolveBacklogRunContractKeepsLockedADWhenComplete(t *testing.T) {
	draft, locked := backlogContractFixture()
	supplied := locked
	supplied.Spec.Scenarios = []SpecScenario{
		{ID: "AC-1", Action: "register", Input: map[string]string{}, ExpectedStatus: 400},
	}
	supplied.Stories = supplied.Stories[:1]
	got, gaps := ResolveBacklogRunContract(draft, []string{"US-001"}, backlogContractAD(t, locked), &supplied)
	if len(gaps) != 0 || len(got.Spec.Scenarios) != 1 || got.Spec.Scenarios[0].ExpectedStatus != 201 {
		t.Fatalf("locked executable assertion was not preserved: %+v, gaps %+v", got, gaps)
	}
	got, gaps = ResolveBacklogRunContract(draft, []string{"US-001"}, "缺少执行数据", &supplied)
	if len(gaps) != 0 || len(got.Spec.Scenarios) != 1 || got.Spec.Scenarios[0].Input == nil || got.Spec.Scenarios[0].ExpectedStatus != 400 {
		t.Fatalf("explicit empty input should be usable for a rejection: %+v, gaps %+v", got, gaps)
	}
}

func TestResolveBacklogRunContractHonorsScope(t *testing.T) {
	draft, contract := backlogContractFixture()
	got, gaps := ResolveBacklogRunContract(draft, []string{"US-003"}, backlogContractAD(t, contract), nil)
	if len(gaps) != 0 || len(got.Spec.Scenarios) != 0 || len(got.Stories) != 1 {
		t.Fatalf("manual-only scope is valid with a defined service and no automatic cases: %+v, gaps %+v", got, gaps)
	}
	got, gaps = ResolveBacklogRunContract(draft, []string{"US-004"}, backlogContractAD(t, contract), nil)
	requireBacklogContractGap(t, got, gaps, "US-004", "")
	got, gaps = ResolveBacklogRunContract(draft, []string{"US-001"}, "", &contract)
	requireBacklogContractGap(t, got, gaps, "US-002", "AC-2")
	requireBacklogContractGap(t, got, gaps, "US-003", "AC-3")

	// 跨 Story 的 AT 只执行一次，但每条入选 Story 都要声明该操作。
	draft.Tests[0].StoryIDs = []string{"US-001", "US-003"}
	ad := backlogContractAD(t, contract)
	got, gaps = ResolveBacklogRunContract(draft, []string{"US-001", "US-003"}, ad, nil)
	if len(gaps) != 0 || len(got.Spec.Scenarios) != 1 {
		t.Fatalf("expected one shared executable scenario, got %+v, gaps %+v", got, gaps)
	}
	contract.Stories[2].Actions = []string{"lookup"}
	got, gaps = ResolveBacklogRunContract(draft, []string{"US-001", "US-003"}, backlogContractAD(t, contract), nil)
	requireBacklogContractGap(t, got, gaps, "US-003", "AC-1")
}

func TestResolveBacklogRunContractDerivesScenarioFromLockedAT(t *testing.T) {
	draft, contract := backlogContractFixture()
	contract.Spec.Scenarios = nil
	draft.Tests[0].Data = `{"kind":"面试"}`
	draft.Tests[0].Expected = "HTTP 201"
	got, gaps := ResolveBacklogRunContract(draft, []string{"US-001"}, backlogContractAD(t, contract), nil)
	if len(gaps) != 0 || len(got.Spec.Scenarios) != 1 || got.Spec.Scenarios[0].ExpectedStatus != 201 ||
		got.Spec.Scenarios[0].Action != "register" || got.Spec.Scenarios[0].Input["kind"] != "面试" {
		t.Fatalf("expected an executable scenario synthesized from AD and AT: %+v, gaps %+v", got, gaps)
	}
}

func TestResolveBacklogRunContractRejectsChangingLockedTestData(t *testing.T) {
	draft, contract := backlogContractFixture()
	contract.Spec.Scenarios = contract.Spec.Scenarios[:1]
	contract.Stories = contract.Stories[:1]
	draft.Tests[0].Data = `{}`
	draft.Tests[0].Expected = "HTTP 400"
	for _, origin := range []string{"ad", "da"} {
		t.Run(origin, func(t *testing.T) {
			var lockedAD string
			var manual *BacklogRunContract
			if origin == "ad" {
				lockedAD = backlogContractAD(t, contract)
			} else {
				manual = &contract
			}
			got, gaps := ResolveBacklogRunContract(draft, []string{"US-001"}, lockedAD, manual)
			requireBacklogContractGap(t, got, gaps, "US-001", "AC-1")
			if len(gaps) != 2 {
				t.Fatalf("expected input and expected-status conflicts: %+v", gaps)
			}
		})
	}
}

func TestResolveBacklogRunContractRejectsUnmappedOrUnsupportedLockedAT(t *testing.T) {
	draft, contract := backlogContractFixture()
	draft.Tests[1].StoryIDs = nil
	got, gaps := ResolveBacklogRunContract(draft, []string{"US-001"}, backlogContractAD(t, contract), nil)
	requireBacklogContractGap(t, got, gaps, "", "AC-2")

	draft.Tests[0].ID = "AT-1"
	got, gaps = ResolveBacklogRunContract(draft, []string{"US-001"}, "", nil)
	requireBacklogContractGap(t, got, gaps, "US-001", "AT-1")
	if !strings.Contains(gaps[0].Detail, "AC-") {
		t.Fatalf("unsupported locked AT should identify the runner's ID limitation: %+v", gaps)
	}
}

func requireBacklogContractGap(t *testing.T, got BacklogRunContract, gaps []BacklogRunContractGap, storyID, testID string) {
	t.Helper()
	if !reflect.DeepEqual(got, BacklogRunContract{}) || !slices.ContainsFunc(gaps, func(g BacklogRunContractGap) bool {
		return g.StoryID == storyID && g.TestID == testID && g.Detail != ""
	}) {
		t.Fatalf("expected actionable gap for %q/%q, got contract %+v and gaps %+v", storyID, testID, got, gaps)
	}
}
