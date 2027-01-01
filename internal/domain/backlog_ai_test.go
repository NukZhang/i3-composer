package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBacklogAIContractEvidence(t *testing.T) {
	prd := backlogFixture("prd", 1, "设备须挂接末端空间")
	ad := backlogFixture("ad", 2, "设备")
	ad.StructuredAD = &ADContract{SchemaVersion: 2, UseCases: []ADUseCase{{ID: "UC", Name: "挂接设备", ActorIDs: []string{"管理员"}}}, Tables: []ADTable{{ID: "T", Name: "asset_device", Columns: []ADColumn{{Name: "id"}}}}, TraceLinks: []ADTraceLink{{FromID: "UC", ToID: "T"}}, AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT", UseCaseID: "UC", Then: "成功挂接"}}}
	src := []BacklogSource{prd, ad, {Kind: "proto", Format: "html", Text: "<script>secret</script>", ProtoSummary: "设备列表"}}
	sys, msg := BacklogAIPrompt(src, nil)
	if !strings.Contains(sys, BacklogPromptVersion) || !strings.Contains(msg, "设备列表") || !strings.Contains(msg, "asset_device") || strings.Contains(msg, "secret") {
		t.Fatal(msg)
	}
	raw, _ := json.Marshal(src)
	if strings.Contains(string(raw), "asset_device") || strings.Contains(string(raw), "设备列表") {
		t.Fatal("内存上下文进入快照")
	}
	plan, err := GenerateBacklogPlanFromAD(src)
	if err != nil || len(plan.Stories) != 1 || plan.Stories[0].DataScope[0] != "asset_device" || plan.Stories[0].AcceptanceIDs[0] != "AT" {
		t.Fatal(plan, err)
	}
	story := &plan.Stories[0]
	story.Sources = []BacklogSourceRef{prd.ref(1, 1)}
	story.DataScope = []string{"asset_device.id"}
	if err := ValidateLLMBacklogPlan(src, plan); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"asset", "asset_device.fake", "asset_device_more", ""} {
		story.DataScope = []string{bad}
		if ValidateLLMBacklogPlan(src, plan) == nil {
			t.Fatal(bad)
		}
	}
	story.DataScope = []string{"asset_device"}
	story.Sources[0].EndLine = 2
	if ValidateLLMBacklogPlan(src, plan) == nil {
		t.Fatal("越界")
	}
	story.Sources[0].EndLine = 1
	story.ADRefs = []string{"fake"}
	if ValidateLLMBacklogPlan(src, plan) == nil {
		t.Fatal("未知引用")
	}
	c := BacklogChecks{Tests: []BacklogTest{{ID: "AT", StoryIDs: []string{story.ID}, Given: "设备存在", When: "绑定", Then: " "}}}
	if ValidateLLMBacklogChecks(src, plan, c) == nil {
		t.Fatal("GWT")
	}
	c.Tests[0].Then = "成功"
	c.Tests[0].Manual = true
	if ValidateLLMBacklogChecks(src, plan, c) == nil {
		t.Fatal("缺人工原因")
	}
	c.Tests[0].ManualReason = "现场查看设备"
	if err := ValidateLLMBacklogChecks(src, plan, c); err != nil {
		t.Fatal(err)
	}
}

func TestBacklogLegacyDraftBytes(t *testing.T) {
	raw, _ := json.Marshal(AssembleBacklogDraft(BacklogPlan{}, BacklogChecks{}))
	if string(raw) != `{"stories":null,"tasks":null,"emptyReason":"","tests":null,"gaps":null}` {
		t.Fatal(string(raw))
	}
}
