package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// 返工轮（GinSpace 评测缺陷）新增的阶段契约测试：
//   - F 阶段必须产出四类关键决策，覆盖缺口提升为 block；
//   - D 阶段提前拦 API_DTO_MISSING 并把 SEQUENCE_REF_UNKNOWN 提升为 block；
//   - decisions 合并按 ID 合并，保留已确认与既有决策；
//   - 修正请求附带 decisions 字段契约并能定位决策对象。

func reworkDecision(id, kind string, affects ...string) ADDecision {
	return ADDecision{
		ID:             id,
		Kind:           kind,
		Title:          "决策 " + id,
		Status:         ADDecisionStatusAccepted,
		RequirementIDs: []string{"REQ-001"},
		Options: []ADDecisionOption{
			{ID: "ADO-" + strings.TrimPrefix(id, "ADR-"), Name: "方案 A", Pros: []string{"简单"}, Cons: []string{"边界较弱"}},
			{ID: "ADO-1" + strings.TrimPrefix(id, "ADR-"), Name: "方案 B", Pros: []string{"边界清晰"}, Cons: []string{"多一次部署"}},
		},
		Choice:       "方案 B",
		Rationale:    "回指 REQ-001 与约束",
		Consequences: []string{"跨域只走接口或事件"},
		Affects:      affects,
	}
}

func withCompleteDecisions(c ADContract) ADContract {
	c.Decisions = []ADDecision{
		reworkDecision("ADR-001", ADDecisionKindPBCBoundary, "PBC-001"),
		reworkDecision("ADR-002", ADDecisionKindAggregateConsistency, "AGG-001"),
		reworkDecision("ADR-003", ADDecisionKindDataOwnership, "PBC-001", "DST-001", "TBL-001"),
	}
	return c
}

func TestValidateADDesignStageFRequiresDecisionCoverage(t *testing.T) {
	c := cleanDesign()
	issues := ValidateADDesignStage(ADDesignStageF, c)
	byCode := map[string]DesignIssue{}
	for _, i := range issues {
		byCode[i.Code] = i
	}
	for _, code := range []string{
		CodeDecisionPBCBoundaryMissing,
		CodeDecisionAggregateConsistencyMissing,
		CodeDecisionDataOwnershipMissing,
	} {
		i, ok := byCode[code]
		if !ok {
			t.Fatalf("F 阶段缺决策应报 %s：%+v", code, issues)
		}
		if i.Severity != ADSeverityBlock {
			t.Fatalf("F 阶段的决策覆盖缺口应提升为 block：%+v", i)
		}
	}

	fixed := withCompleteDecisions(cleanDesign())
	for _, i := range BlockingDesignIssues(ValidateADDesignStage(ADDesignStageF, fixed)) {
		if strings.HasPrefix(i.Code, "DECISION_") || strings.HasPrefix(i.Code, "ID_") {
			t.Fatalf("补齐四类决策后不应再有决策阻断：%+v", i)
		}
	}
}

func TestValidateADDesignStageDBlocksMissingAPIDTOAndSequenceRef(t *testing.T) {
	c := cleanDesign()
	c.APIs[0].Request, c.APIs[0].Response = "", ""
	c.PBCSequences[0].Messages[0].Ref = "ghost.topic"

	issues := ValidateADDesignStage(ADDesignStageD, c)
	foundDTO, foundRef := false, false
	for _, i := range issues {
		if i.Code == CodeAPIDTOMissing {
			foundDTO = true
			if i.Severity != ADSeverityBlock {
				t.Fatalf("D 阶段 API_DTO_MISSING 应为 block：%+v", i)
			}
		}
		if i.Code == CodeSequenceRefUnknown {
			foundRef = true
			if i.Severity != ADSeverityBlock {
				t.Fatalf("D 阶段 SEQUENCE_REF_UNKNOWN 应为 block：%+v", i)
			}
		}
	}
	if !foundDTO || !foundRef {
		t.Fatalf("D 阶段应拦 API_DTO_MISSING 与 SEQUENCE_REF_UNKNOWN：%+v", issues)
	}

	// 缺少 apiSpecs 归属与缺少物理表也应阻断，并定位到对象。
	missing := cleanDesign()
	missing.APISpecs = nil
	missing.Tables = nil
	foundSpec, foundTable := false, false
	for _, i := range ValidateADDesignStage(ADDesignStageD, missing) {
		if i.Code == CodeAPISpecMissing && i.Severity == ADSeverityBlock {
			foundSpec = true
		}
		if i.Code == CodeTablePBCMissing && i.Severity == ADSeverityBlock {
			foundTable = true
		}
	}
	if !foundSpec || !foundTable {
		t.Fatalf("D 阶段应拦 API_SPEC_MISSING 与 TABLE_PBC_MISSING：%+v", ValidateADDesignStage(ADDesignStageD, missing))
	}
}

func TestMergeADDesignStageAppendsFConvergenceBlocks(t *testing.T) {
	base := cleanDesign()
	base.OpenQuestions = []ADOpenQuestion{
		{ID: "OQ-001", Question: "原有问题 1"},
		{ID: "OQ-002", Question: "原有问题 2"},
	}
	base.ActivityFlows = []ADActivityFlow{
		{ID: "AF-001", Name: "原有活动流", UseCaseID: "UC-001", Steps: []string{"a"}},
	}
	base.TraceLinks = []ADTraceLink{
		{FromType: "requirement", FromID: "REQ-001", ToType: "useCase", ToID: "UC-001"},
		{FromType: "requirement", FromID: "REQ-GHOST", ToType: "useCase", ToID: "UC-001"},
	}
	patch := ADContract{
		OpenQuestions: []ADOpenQuestion{
			{ID: "OQ-002", Question: "原有问题 2（补充）"},
			{ID: "OQ-003", Question: "新增问题"},
		},
		ActivityFlows: []ADActivityFlow{
			{ID: "AF-002", Name: "新增活动流", UseCaseID: "UC-001", Steps: []string{"b"}},
		},
		TraceLinks: []ADTraceLink{
			{FromType: "requirement", FromID: "REQ-001", ToType: "aggregate", ToID: "AGG-001"},
		},
	}
	out := MergeADDesignStage(base, patch, ADDesignStageAllowedBlocks(ADDesignStageF))
	if len(out.OpenQuestions) != 3 {
		t.Fatalf("openQuestions 应按 ID 合并（保留原有 + 覆盖同 ID + 新增）：%+v", out.OpenQuestions)
	}
	if out.OpenQuestions[1].Question != "原有问题 2（补充）" {
		t.Fatalf("同 ID 的 openQuestion 应被 patch 更新：%+v", out.OpenQuestions)
	}
	if len(out.ActivityFlows) != 2 {
		t.Fatalf("activityFlows 应保留已有并追加新增：%+v", out.ActivityFlows)
	}
	if len(out.TraceLinks) != 2 {
		t.Fatalf("traceLinks 应保留有效旧边并追加新边、丢弃悬空旧边：%+v", out.TraceLinks)
	}
}

func TestMergeADDesignStageDecisionsByIDAndProtectConfirmed(t *testing.T) {
	base := withCompleteDecisions(cleanDesign())
	base.Decisions[0].DecisionStatus = ADDecisionConfirmed
	base.Decisions[0].Title = "人工确认的边界决策"

	patch := ADContract{Decisions: []ADDecision{
		func() ADDecision {
			d := reworkDecision("ADR-001", ADDecisionKindPBCBoundary, "PBC-001")
			d.Title = "模型想改的标题"
			return d
		}(),
		func() ADDecision {
			d := reworkDecision("ADR-002", ADDecisionKindAggregateConsistency, "AGG-001")
			d.Title = "修正后的聚合一致性决策"
			return d
		}(),
		reworkDecision("ADR-004", ADDecisionKindDataOwnership, "PBC-001"),
	}}
	out := MergeADDesignStage(base, patch, ADDesignStageAllowedBlocks(ADDesignStageF))
	if len(out.Decisions) < 4 {
		t.Fatalf("按 ID 合并应保留既有决策并加入新决策：%+v", out.Decisions)
	}
	byID := map[string]ADDecision{}
	for _, d := range out.Decisions {
		byID[d.ID] = d
	}
	if byID["ADR-001"].Title != "人工确认的边界决策" {
		t.Fatalf("已确认决策不得被模型覆盖：%+v", byID["ADR-001"])
	}
	if byID["ADR-002"].Title != "修正后的聚合一致性决策" {
		t.Fatalf("未确认决策应被同 ID patch 更新：%+v", byID["ADR-002"])
	}
	if _, ok := byID["ADR-003"]; !ok {
		t.Fatalf("patch 未提到的既有决策应保留：%+v", byID)
	}
	if _, ok := byID["ADR-004"]; !ok {
		t.Fatalf("patch 新增决策应合并进来：%+v", byID)
	}
}

func TestDecisionCorrectionRequestCarriesContractAndTargets(t *testing.T) {
	base := cleanDesign()
	issue := DesignIssue{
		Code: CodeDecisionPBCBoundaryMissing, Path: "pbcs[0]", Severity: ADSeverityBlock,
		Text: "PBC PBC-001 没有边界决策记录", Refs: []string{"PBC-001"},
	}
	req := BuildADStageCorrectionRequest("run-1", ADDesignStageF, 1, base, []DesignIssue{issue})
	text := ""
	for _, c := range req.FieldContracts {
		if c.Block == "decisions" {
			text = strings.Join(c.Fields, "\n") + "\n" + strings.Join(c.Nested, "\n")
		}
	}
	for _, want := range []string{"`kind`", "`affects`", "`options`", "`rationale`", "`consequences`", "ADO"} {
		if !strings.Contains(text, want) {
			t.Fatalf("修正请求的 decisions 字段契约缺少 %q：\n%s", want, text)
		}
	}
	// 修正请求应包含目标 PBC 的当前值，供模型定位引用。
	if !strings.Contains(string(req.Objects), "PBC-001") {
		t.Fatalf("修正请求正文应带目标对象：%s", req.Objects)
	}

	// 决策路径定位：decisions[0] 与 decisions[0].options[1]。
	withDec := withCompleteDecisions(base)
	if got := ADObjectIDAtPath(withDec, "decisions[0]"); got != "ADR-001" {
		t.Fatalf("应定位到 ADR-001，实际 %q", got)
	}
	if got := ADObjectIDAtPath(withDec, "decisions[0].options[1]"); !strings.HasPrefix(got, "ADO-") {
		t.Fatalf("应定位到选项 ID，实际 %q", got)
	}
	payload := ADDesignCorrectionPayload(withDec, []string{"ADR-002"})
	var picked ADContract
	if err := json.Unmarshal(payload, &picked); err != nil {
		t.Fatal(err)
	}
	if len(picked.Decisions) != 1 || picked.Decisions[0].ID != "ADR-002" {
		t.Fatalf("修正正文应摘出目标决策：%+v", picked.Decisions)
	}
}

func TestADIDSetIncludesAPISpecsAndEventSpecsAndDecisionAPIKeys(t *testing.T) {
	c := cleanDesign()
	ids := ADIDSet(c)
	for _, want := range []string{"ASPC-001", "ESPC-001", "ESPC-002"} {
		if !ids[want] {
			t.Fatalf("ADIDSet 应包含 %s：%v", want, ids)
		}
	}
	byKey := cleanDesign()
	byKey.APIs[0].Direction = ADAPIDirectionEastWest
	byKey.APISpecs[0].Direction = ADAPIDirectionEastWest
	byKey.Decisions = []ADDecision{
		reworkDecision("ADR-001", ADDecisionKindPBCBoundary, "PBC-001"),
		reworkDecision("ADR-002", ADDecisionKindAggregateConsistency, "AGG-001"),
		func() ADDecision {
			d := reworkDecision("ADR-003", ADDecisionKindSyncAsync, "POST /api/accept", "ASPC-001")
			return d
		}(),
		reworkDecision("ADR-004", ADDecisionKindDataOwnership, "PBC-001", "DST-001", "TBL-001"),
	}
	for _, i := range ValidateADDecisions(byKey) {
		if i.Code == CodeDecisionAffectsUnknown {
			t.Fatalf("接口键与 ASPC ID 都不应被判成悬空：%+v", i)
		}
	}
	if cov := ADDecisionCoverageOf(byKey); len(cov.Issues) != 0 {
		t.Fatalf("用接口键覆盖东西向接口后不应有覆盖缺口：%+v", cov.Issues)
	}
	// 不存在的接口键仍要报悬空。
	bad := cleanDesign()
	bad.Decisions = []ADDecision{reworkDecision("ADR-001", ADDecisionKindSyncAsync, "POST /api/ghost")}
	for _, i := range ValidateADDecisions(bad) {
		if i.Code == CodeDecisionAffectsUnknown {
			goto found
		}
	}
	t.Fatal("不存在的接口键应报 DECISION_AFFECTS_UNKNOWN")
found:
}

func TestADStagePromptIncludesDecisionContractAndRequiredAPIFields(t *testing.T) {
	_, dUser, ok := ADDesignPrompt(ADStageInput{Stage: ADDesignStageD, Base: ADContract{SchemaVersion: 2}})
	if !ok {
		t.Fatal("D 阶段应生成提示")
	}
	for _, want := range []string{"`request`：string，必填", "`response`：string，必填", "providerComponentId"} {
		if !strings.Contains(dUser, want) {
			t.Fatalf("D 阶段提示缺少 %q", want)
		}
	}
	_, fUser, ok := ADDesignPrompt(ADStageInput{Stage: ADDesignStageF, Base: ADContract{SchemaVersion: 2}})
	if !ok {
		t.Fatal("F 阶段应生成提示")
	}
	for _, want := range []string{"块 `decisions`", "嵌套对象 `ADDecisionOption`", "aggregate_consistency", "affects"} {
		if !strings.Contains(fUser, want) {
			t.Fatalf("F 阶段提示缺少 %q", want)
		}
	}
}
