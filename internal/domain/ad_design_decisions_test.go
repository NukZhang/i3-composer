package domain

import (
	"strings"
	"testing"
)

// 设计决策记录（Gitee #IL48ZS T10）的用例。
//
// 四类判据每类至少一条负向用例（缺决策 → 命中对应 code），另加结构层（affects 悬空、
// 取代关系、状态、类别）、冲突判据与 AT 触发规则。断言一律用 code + path。

// decisionDesign 是一份带四类决策的 v2 契约：四类都写了，覆盖判定应为全绿。
func decisionDesign() ADContract {
	c := cleanDesign()
	// 追溯链：验收场景 AT-001 连到聚合 AGG-001（AT 复核求交的输入端）。
	c.TraceLinks = append(c.TraceLinks,
		ADTraceLink{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "aggregate", ToID: "AGG-001"})
	c.Decisions = []ADDecision{
		decision("ADR-001", ADDecisionKindPBCBoundary, "验收独立成 PBC", "PBC-001"),
		decision("ADR-002", ADDecisionKindAggregateConsistency, "审核结论与状态同聚合", "AGG-001"),
		decision("ADR-003", ADDecisionKindSyncAsync, "提交对下游走异步", "EVT-001"),
		decision("ADR-004", ADDecisionKindDataOwnership, "验收库只归验收 PBC", "PBC-001", "DST-001", "TBL-001"),
	}
	return c
}

func decision(id, kind, title string, affects ...string) ADDecision {
	return ADDecision{
		ID: id, Kind: kind, Title: title, Status: ADDecisionStatusAccepted,
		RequirementIDs: []string{"REQ-001"},
		Options: []ADDecisionOption{
			{ID: strings.Replace(id, "ADR", "ADO", 1) + "-1", Name: "方案一", Pros: []string{"简单"}, Cons: []string{"耦合"}},
			{ID: strings.Replace(id, "ADR", "ADO", 1) + "-2", Name: "方案二", Pros: []string{"解耦"}, Cons: []string{"多一个单元"}},
		},
		Choice:    "方案二",
		Rationale: "回指 REQ-001：角色分离要求边界独立",
		Affects:   affects,
	}
}

// TestDecisionCleanDesignIsQuiet：四类都有记录时，结构校验与覆盖判定都不该报问题。
func TestDecisionCleanDesignIsQuiet(t *testing.T) {
	c := decisionDesign()
	if issues := ValidateADDecisions(c); len(issues) != 0 {
		t.Fatalf("写完整的决策不该有诊断：%+v", issues)
	}
	cov := ADDecisionCoverageOf(c)
	if !cov.Available {
		t.Fatal("有 PBC / 聚合 / 表时覆盖判定应当可用")
	}
	if len(cov.Issues) != 0 {
		t.Fatalf("四类都有记录时不该报缺口：%+v", cov.Issues)
	}
	for _, k := range cov.Kinds {
		if k.Recorded != 1 || len(k.Missing) != 0 {
			t.Fatalf("%s 应有 1 条记录且无缺口：%+v", k.Kind, k)
		}
	}
}

// TestDecisionStructureCodesHaveNegativeCases：affects 悬空、取代关系、状态、类别。
func TestDecisionStructureCodesHaveNegativeCases(t *testing.T) {
	dangling := decisionDesign()
	dangling.Decisions[0].Affects = append(dangling.Decisions[0].Affects, "PBC-404")

	badStatus := decisionDesign()
	badStatus.Decisions[0].Status = "approved"

	badKind := decisionDesign()
	badKind.Decisions[0].Kind = "pbc_ownership"

	selfSuper := decisionDesign()
	selfSuper.Decisions[0].SupersededBy = "ADR-001"

	unknownSuper := decisionDesign()
	unknownSuper.Decisions[0].SupersededBy = "ADR-404"

	// 两条决策重号：ID 是全局引用键，decisions 不在 ValidateADDesignModel 的
	// seenID 里，所以由决策结构校验自己判（Gitee #IL48ZS T10 / PR !236 复核）。
	dupID := decisionDesign()
	dupID.Decisions[1].ID = dupID.Decisions[0].ID

	incomplete := decisionDesign()
	incomplete.Decisions[0].Options = nil
	incomplete.Decisions[0].Choice = ""
	incomplete.Decisions[0].Rationale = ""
	incomplete.Decisions[0].Title = ""

	assertNegativeCases(t, []negCase{
		{
			name: "affects 指向不存在的对象", code: CodeDecisionAffectsUnknown,
			path: "decisions[0].affects[1]", issues: ValidateADDecisions(dangling),
		},
		{
			name: "状态不在枚举内", code: CodeDecisionStatusUnknown,
			path: "decisions[0].status", issues: ValidateADDecisions(badStatus),
		},
		{
			name: "类别不在四类内", code: CodeDecisionKindUnknown,
			path: "decisions[0].kind", issues: ValidateADDecisions(badKind),
		},
		{
			name: "取代关系指向自己", code: CodeDecisionSupersededUnknown,
			path: "decisions[0].supersededBy", issues: ValidateADDecisions(selfSuper),
		},
		{
			name: "取代关系指向不存在的决策", code: CodeDecisionSupersededUnknown,
			path: "decisions[0].supersededBy", issues: ValidateADDecisions(unknownSuper),
		},
		{
			name: "两条决策重号", code: CodeIDDuplicate,
			path: "decisions[1]", issues: ValidateADDecisions(dupID),
		},
		{
			name: "已接受却没有候选方案", code: CodeDecisionIncomplete,
			path: "decisions[0].options", issues: ValidateADDecisions(incomplete),
		},
		{
			name: "已接受却没有取舍理由", code: CodeDecisionIncomplete,
			path: "decisions[0].rationale", issues: ValidateADDecisions(incomplete),
		},
	})
	// 空标题单独一条：它让页面出现一行看不懂的记录。
	noTitle := decisionDesign()
	noTitle.Decisions[1].Title = ""
	assertNegativeCases(t, []negCase{{
		name: "决策没有标题", code: CodeDecisionIncomplete,
		path: "decisions[1].title", issues: ValidateADDecisions(noTitle),
	}})
}

// TestDecisionCoverageMissingHasNegativeCases 是四类判据的负向用例：
// 每去掉一类决策，都要命中对应 code 与对象路径。
func TestDecisionCoverageMissingHasNegativeCases(t *testing.T) {
	byKind := func(drop string) ADContract {
		c := decisionDesign()
		out := make([]ADDecision, 0, len(c.Decisions))
		for _, d := range c.Decisions {
			if d.Kind != drop {
				out = append(out, d)
			}
		}
		c.Decisions = out
		return c
	}
	assertNegativeCases(t, []negCase{
		{name: "PBC 边界缺决策", code: CodeDecisionPBCBoundaryMissing, path: "pbcs[0]",
			issues: ADDecisionCoverageOf(byKind(ADDecisionKindPBCBoundary)).Issues},
		{name: "聚合一致性缺决策", code: CodeDecisionAggregateConsistencyMissing, path: "aggregates[0]",
			issues: ADDecisionCoverageOf(byKind(ADDecisionKindAggregateConsistency)).Issues},
		{name: "同步异步缺决策", code: CodeDecisionSyncAsyncMissing, path: "apis[0]",
			issues: func() []DesignIssue {
				c := byKind(ADDecisionKindSyncAsync)
				// 东西向接口才要求说明同步/异步：把验收接口改成东西向。
				c.APIs[0].Direction = ADAPIDirectionEastWest
				c.APISpecs[0].Direction = ADAPIDirectionEastWest
				return ADDecisionCoverageOf(c).Issues
			}()},
		{name: "数据所有权缺决策", code: CodeDecisionDataOwnershipMissing, path: "pbcs[0]",
			issues: ADDecisionCoverageOf(byKind(ADDecisionKindDataOwnership)).Issues},
	})

	// 覆盖缺口还要在闸上看得见（PR !236 复核：判出来但没人拦 = 等于没判）。
	// 断言闸的返回值含对应 code；拦不拦是下一层 GateBlockingIssues 的事，另有反向用例。
	gateCases := map[string]ADContract{
		CodeDecisionPBCBoundaryMissing:          byKind(ADDecisionKindPBCBoundary),
		CodeDecisionAggregateConsistencyMissing: byKind(ADDecisionKindAggregateConsistency),
		CodeDecisionDataOwnershipMissing:        byKind(ADDecisionKindDataOwnership),
	}
	ew := byKind(ADDecisionKindSyncAsync)
	ew.APIs[0].Direction = ADAPIDirectionEastWest
	ew.APISpecs[0].Direction = ADAPIDirectionEastWest
	gateCases[CodeDecisionSyncAsyncMissing] = ew
	for code, c := range gateCases {
		if !hasIssueCode(ValidateADDesignForGate(ADGateConfirm, "fee", c, nil, false), code) {
			t.Fatalf("确认闸的返回里应有 %s（warn，不阻断但要看得见）", code)
		}
	}
}

// TestDecisionOwnershipConflictHasNegativeCase：同名表被两个 PBC 拥有。
func TestDecisionOwnershipConflictHasNegativeCase(t *testing.T) {
	c := decisionDesign()
	c.PBCs = append(c.PBCs, ADPBC{ID: "PBC-002", Name: "计量", Responsibility: "负责计量", ContextID: "CTX-001"})
	c.Tables = append(c.Tables, ADTable{ID: "TBL-002", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-002"})
	assertNegativeCases(t, []negCase{{
		name: "同名表被两个 PBC 拥有", code: CodeDecisionOwnershipConflict, path: "tables[1]",
		issues: ADDecisionCoverageOf(c).Issues,
	}})
}

// TestDecisionSyncAsyncRequiresEastWest：南北向接口不需要同步/异步决策；
// 写成东西向才要求。这是判据的适用边界，不是提示文案。
func TestDecisionSyncAsyncRequiresEastWest(t *testing.T) {
	// 只留 sync_async 决策但清空它的 affects：南北向接口不该报缺口。
	c := decisionDesign()
	kept := make([]ADDecision, 0, len(c.Decisions))
	for _, d := range c.Decisions {
		if d.Kind == ADDecisionKindSyncAsync {
			d.Affects = nil
		}
		kept = append(kept, d)
	}
	c.Decisions = kept
	// 南北向：不报。
	if issues := ADDecisionCoverageOf(c).Issues; hasIssueCode(issues, CodeDecisionSyncAsyncMissing) {
		t.Fatalf("南北向接口不该要求同步/异步决策：%+v", issues)
	}
	// 改成东西向：报。
	c.APISpecs[0].Direction = ADAPIDirectionEastWest
	if issues := ADDecisionCoverageOf(c).Issues; !hasIssueCode(issues, CodeDecisionSyncAsyncMissing) {
		t.Fatalf("东西向接口必须说明同步/异步：%+v", issues)
	}
}

// TestDecisionCoverageUnjudgedWhenNoObjects：没有可判对象时说「判不了」，不报缺口。
func TestDecisionCoverageUnjudgedWhenNoObjects(t *testing.T) {
	cov := ADDecisionCoverageOf(ADContract{SchemaVersion: ADContractSchemaVersion})
	if cov.Available {
		t.Fatal("空契约没有可判对象，应标不可用")
	}
	if len(cov.Issues) != 0 {
		t.Fatalf("判不了的时候不报缺口：%+v", cov.Issues)
	}
	for _, k := range cov.Kinds {
		if k.Unjudged == "" {
			t.Fatalf("%s 应写明判不了的原因：%+v", k.Kind, k)
		}
	}
}

// TestDecisionRejectedDoesNotCount：被否决的决策保留但不计入覆盖。
func TestDecisionRejectedDoesNotCount(t *testing.T) {
	c := decisionDesign()
	c.Decisions = c.Decisions[:1] // 只留 PBC 边界那条
	c.Decisions[0].Status = ADDecisionRejected
	issues := ADDecisionCoverageOf(c).Issues
	if !hasIssueCode(issues, CodeDecisionPBCBoundaryMissing) {
		t.Fatalf("被否决的决策不能算覆盖：%+v", issues)
	}
	if got := countDecisions(c, ADDecisionKindPBCBoundary); got != 0 {
		t.Fatalf("rejected 不计入 Recorded：%d", got)
	}
}

// TestATScenariosAffectedByChanges 是 AT 触发规则的用例：
// 改一个受影响的聚合，必须列出通过追溯链连到它的 AT 场景。
func TestATScenariosAffectedByChanges(t *testing.T) {
	before := decisionDesign()
	after := decisionDesign()
	// 改聚合一致性决策的取舍理由（内容变化），affects 仍是 AGG-001。
	after.Decisions[1].Rationale = "改成：审核结论可以延后写入"

	got := ATScenariosAffectedByChanges(before, after)
	if !got.Available {
		t.Fatalf("有决策时应判得了：%+v", got)
	}
	if len(got.ChangedDecisions) != 1 || got.ChangedDecisions[0] != "ADR-002" {
		t.Fatalf("应只报 ADR-002 变化：%+v", got.ChangedDecisions)
	}
	if len(got.AffectedObjects) != 1 || got.AffectedObjects[0] != "AGG-001" {
		t.Fatalf("受影响对象应是 AGG-001：%+v", got.AffectedObjects)
	}
	// cleanDesign 里 AT-001 通过 traceLinks 连到 AGG-001。
	if len(got.Scenarios) != 1 || got.Scenarios[0] != "AT-001" {
		t.Fatalf("应列出 AT-001：%+v", got.Scenarios)
	}

	// 决策没变：可用但空清单，并写明「没有变化」。
	same := ATScenariosAffectedByChanges(before, before)
	if !same.Available || len(same.Scenarios) != 0 || same.Reason == "" {
		t.Fatalf("决策没变时应给出原因与空清单：%+v", same)
	}

	// 两边都没有决策：判不了，不是「没有场景要复核」。
	none := ATScenariosAffectedByChanges(cleanDesign(), cleanDesign())
	if none.Available || none.Reason == "" {
		t.Fatalf("没有决策时应判不了并写原因：%+v", none)
	}
}

// TestATScenariosAffectedByDeletedDecision：删掉一条决策也触发复核。
func TestATScenariosAffectedByDeletedDecision(t *testing.T) {
	before := decisionDesign()
	after := decisionDesign()
	after.Decisions = append(after.Decisions[:1], after.Decisions[2:]...)

	got := ATScenariosAffectedByChanges(before, after)
	if len(got.ChangedDecisions) != 1 || got.ChangedDecisions[0] != "ADR-002" {
		t.Fatalf("删除的决策要被报出来：%+v", got.ChangedDecisions)
	}
	if len(got.Scenarios) != 1 || got.Scenarios[0] != "AT-001" {
		t.Fatalf("删除决策同样要列出受影响场景：%+v", got.Scenarios)
	}
}

func hasIssueCode(issues []DesignIssue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

// TestDecisionCodesReachGates 是 PR !236 复核缺陷的回归：
// 决策的 block 级判据必须出现在确认 / 授权 / 生成三道闸上，而不只是工作台视图。
//
// 断言 code + path，不按 severity 猜：闸的筛选是 adIssueGateBlocks 的事，
// 这里验的是「决策校验有没有接进 ValidateADDesignForGateAgainst」。
func TestDecisionCodesReachGates(t *testing.T) {
	dangling := decisionDesign()
	dangling.Decisions[0].Affects = append(dangling.Decisions[0].Affects, "PBC-404")

	superUnknown := decisionDesign()
	superUnknown.Decisions[0].SupersededBy = "ADR-404"

	dup := decisionDesign()
	dup.Decisions[1].ID = dup.Decisions[0].ID

	for name, c := range map[string]ADContract{
		"affects 悬空": dangling,
		"取代关系悬空":     superUnknown,
		"决策 ID 重复":   dup,
	} {
		for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
			blocking := GateBlockingIssues(gate, gateIssuesOf(gate, c))
			if len(blocking) == 0 {
				t.Fatalf("%s：%s 闸应拦下，实际 0 条阻断", name, gate)
			}
			codes := map[string]bool{}
			for _, i := range blocking {
				codes[i.Code] = true
			}
			switch name {
			case "affects 悬空":
				if !codes[CodeDecisionAffectsUnknown] {
					t.Fatalf("%s 闸的阻断里没有 DECISION_AFFECTS_UNKNOWN：%+v", gate, blocking)
				}
			case "取代关系悬空":
				if !codes[CodeDecisionSupersededUnknown] {
					t.Fatalf("%s 闸的阻断里没有 DECISION_SUPERSEDED_UNKNOWN：%+v", gate, blocking)
				}
			case "决策 ID 重复":
				if !codes[CodeIDDuplicate] {
					t.Fatalf("%s 闸的阻断里没有 ID_DUPLICATE：%+v", gate, blocking)
				}
			}
		}
	}

	// 草稿闸只记录不拦：决策的坏引用在草稿闸上是「看得见、不挡保存」。
	if got := GateBlockingIssues(ADGateDraft, gateIssuesOf(ADGateDraft, dangling)); len(got) != 0 {
		t.Fatalf("草稿闸不该因为决策问题拦保存：%+v", got)
	}
}

// TestDecisionWarningsDoNotBlockGates 是反向用例：只有覆盖缺口与 warn 级问题时，
// 三道闸一条都不许拦——否则所有旧单元一上来就确认不了。
//
// 这条防的是「顺手把 warn 升成 block」：判据的 severity 就是契约的一部分。
func TestDecisionWarningsDoNotBlockGates(t *testing.T) {
	c := cleanDesign()
	// 一条决策都不写：四类覆盖全部报缺口（warn）。
	c.Decisions = nil
	// 再加一条「已接受但缺方案与理由」与状态/类别写错的决策（都是 warn）。
	c.Decisions = []ADDecision{{
		ID: "ADR-001", Kind: "not_a_kind", Title: "未分类的决策", Status: "approved",
		Affects: []string{"PBC-001"},
	}}
	for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
		issues := gateIssuesOf(gate, c)
		if !hasIssueCode(issues, CodeDecisionKindUnknown) || !hasIssueCode(issues, CodeDecisionStatusUnknown) {
			t.Fatalf("%s 闸上应看得到 warn 级决策诊断：%+v", gate, issues)
		}
		if blocking := GateBlockingIssues(gate, issues); len(blocking) != 0 {
			t.Fatalf("%s 闸不该因为覆盖缺口或 warn 级决策问题拦下：%+v", gate, blocking)
		}
	}
	// 覆盖缺口要出现在闸的返回里（看得见），仍然不拦（见上一条断言）。
	// 与 P7 把 AT 高风险诊断接进闸同口径：闸返回既是放行判据，也是缺口清单。
	if !hasIssueCode(gateIssuesOf(ADGateConfirm, c), CodeDecisionPBCBoundaryMissing) {
		t.Fatalf("确认闸的诊断里应含 DECISION_PBC_BOUNDARY_MISSING（warn，不阻断）")
	}
	if !hasIssueCode(gateIssuesOf(ADGateAuthorize, c), CodeDecisionDataOwnershipMissing) {
		t.Fatalf("授权闸的诊断里应含 DECISION_DATA_OWNERSHIP_MISSING（warn，不阻断）")
	}
}
