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

func TestParseAndValidateLLMBacklogPlanExtendedContractAndTrace(t *testing.T) {
	prd := backlogFixture("prd", 10, "# 能碳管理域\n承接 ECM-01/02、NF-01 与 R-01，对应 p6-1 计量管理。")
	ad := backlogFixture("ad", 14, "# AD")
	ad.StructuredAD = &ADContract{
		SchemaVersion: 2,
		PBCs:          []ADPBC{{ID: "PBC-004"}},
		Components:    []ADComponent{{ID: "CMP-001"}},
		APIs:          []ADAPI{{ID: "API-01"}},
		Events:        []ADEvent{{ID: "EVT-01"}},
		BusinessRules: []ADBusinessRule{{ID: "RUL-001"}},
		Scenarios:     []ADScenario{{ID: "SCN-001"}},
		UseCases:      []ADUseCase{{ID: "UC-001", Name: "计量点建档"}},
		Tables:        []ADTable{{ID: "TBL-001", Name: "meter_point", Columns: []ADColumn{{Name: "id"}}}},
		Decisions:     []ADDecision{{ID: "ADR-001"}},
	}
	src := []BacklogSource{prd, ad}
	_, msg := BacklogAIPrompt(src, nil)
	if !strings.Contains(msg, `"lineCount":2`) || !strings.Contains(msg, `2: 承接 ECM-01/02`) {
		t.Fatalf("提示词缺少行号标注或 lineCount: %s", msg)
	}
	// 原锁定 source 正文不得被行号污染
	if strings.HasPrefix(src[0].Text, "1: ") {
		t.Fatalf("原始 BacklogSource.Text 不得被修改")
	}

	raw := []byte(`{
		"stories": [{
			"id": "US-01",
			"clauseIds": ["ECM-01/02", "NF-01", "R-01", "EC-01"],
			"protoPages": ["p6-1 计量管理", "page-05"],
			"title": "计量点建档",
			"role": "能源管理员",
			"capability": "维护计量点台账",
			"value": "保障能耗计量可追溯",
			"priority": "P0",
			"adRefs": ["PBC-004", "CMP-001", "API-01", "EVT-01", "RUL-001", "SCN-001", "UC-001", "TBL-001", "ADR-001"],
			"dataScope": ["meter_point", "meter_point.id"],
			"sources": [{"kind": "PRD", "version": "", "digest": "sha256:typo", "sourceSeq": 0, "startLine": 1, "endLine": 2}]
		}],
		"tasks": [
			{"id": "T-01", "storyId": "US-01", "title": "建表与仓储", "owner": "da"},
			{"id": "T-02", "storyId": "US-01", "title": "接口与页面", "owner": "DA", "dependsOn": ["T-01"]}
		]
	}`)
	plan, err := ParseAndValidateLLMBacklogPlan(raw, src)
	if err != nil {
		t.Fatalf("期望合法扩展 AD 对象、任务依赖及混合条款通过校验，实际报错: %v", err)
	}
	if len(plan.Stories[0].ClauseIDs) != 2 || plan.Stories[0].ClauseIDs[0] != "ECM-01" || plan.Stories[0].ClauseIDs[1] != "ECM-02" {
		t.Fatalf("期望保留并展开 GinSpace 条款且过滤非跟踪编号，得到: %v", plan.Stories[0].ClauseIDs)
	}
	if len(plan.Stories[0].ProtoPages) != 2 || plan.Stories[0].ProtoPages[0] != "P6-1" || plan.Stories[0].ProtoPages[1] != "P05" {
		t.Fatalf("期望剥离中文标题并规整页码，得到: %v", plan.Stories[0].ProtoPages)
	}
	if plan.Stories[0].Sources[0].Digest != prd.Digest || plan.Stories[0].Sources[0].SourceSeq != prd.SourceSeq {
		t.Fatalf("期望单来源元信息自动对齐锁定快照，得到: %+v", plan.Stories[0].Sources[0])
	}
	if !plan.Tasks[0].IDDeclared || !plan.Tasks[1].IDDeclared || plan.Tasks[0].Owner != "DA" {
		t.Fatalf("期望任务自动标记 IDDeclared 并规整角色，得到: %+v", plan.Tasks)
	}

	// 行号越界仍须严格拒绝
	outOfRange := strings.Replace(string(raw), `"endLine": 2`, `"endLine": 9`, 1)
	if _, err := ParseAndValidateLLMBacklogPlan([]byte(outOfRange), src); err == nil {
		t.Fatal("行号越界必须拒绝")
	}
	// 伪造 AD 引用仍须严格拒绝
	fakeADRef := strings.Replace(string(raw), `"ADR-001"`, `"FAKE-999"`, 1)
	if _, err := ParseAndValidateLLMBacklogPlan([]byte(fakeADRef), src); err == nil {
		t.Fatal("不存在的 AD 引用必须拒绝")
	}
	// 引用未声明任务依赖仍须严格拒绝
	missingDep := strings.Replace(string(raw), `"dependsOn": ["T-01"]`, `"dependsOn": ["T-99"]`, 1)
	if _, err := ParseAndValidateLLMBacklogPlan([]byte(missingDep), src); err == nil {
		t.Fatal("不存在的 Task 依赖必须拒绝")
	}
}
