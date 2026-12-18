package domain

import (
	"strings"
	"testing"
)

// 结构化 AT 的渲染、追溯与覆盖判据（Gitee #IL48ZS T7 / 阶段 P7）。
//
// 这一组盯四件事：
//   - 渲染是确定性的、能被既有解析器认出、编号直接来自契约；
//   - 设计没有的块（用例/活动/追溯）如实写「缺口」，不补造；
//   - 四类高风险检查与 waiver 的判据是确定性关键词与状态迁移，判不了就报「不适用」；
//   - 渲染正文里不出现执行结论字样（设计草案不能冒充执行证据）。

// atTestDesign 是一份带验收场景、用例与活动流的最小设计。
func atTestDesign() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		ExtractedFrom: "1.0.3",
		Requirements: []ADRequirement{
			{ID: "REQ-001", Title: "承包商提交完工申请"},
			{ID: "REQ-002", Title: "运行主管验收"},
		},
		Actors: []ADActor{{ID: "ACT-001", Name: "承包商"}, {ID: "ACT-002", Name: "运行主管"}},
		BusinessRules: []ADBusinessRule{
			{ID: "RUL-001", Statement: "同一申请只能验收一次，驳回后可再次提交", RequirementIDs: []string{"REQ-001"}},
		},
		PBCs: []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "完工申请", Root: "完工申请", PBCID: "PBC-001",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "完工申请"}},
		}},
		Tables: []ADTable{{ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-001"}},
		UseCases: []ADUseCase{
			{ID: "UC-001", Name: "提交并验收", ActorIDs: []string{"ACT-001", "ACT-002"}, RequirementIDs: []string{"REQ-001", "REQ-002"}},
		},
		ActivityFlows: []ADActivityFlow{{ID: "AF-001", Name: "提交与验收", UseCaseID: "UC-001",
			Steps: []string{"承包商提交", "运行主管验收"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{
			{ID: "AT-001", Name: "提交后进入已验收", Given: "申请处于待验收", When: "运行主管验收",
				Then: "状态变为已验收", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
			{ID: "AT-002", Name: "驳回后再次提交", Given: "申请已被驳回", When: "承包商再次提交",
				Then: "状态回到待验收", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-002"}},
		},
		TraceLinks: []ADTraceLink{
			{FromType: "requirement", FromID: "REQ-001", ToType: "useCase", ToID: "UC-001"},
			{FromType: "useCase", FromID: "UC-001", ToType: "acceptanceScenario", ToID: "AT-001"},
			{FromType: "useCase", FromID: "UC-001", ToType: "aggregate", ToID: "AGG-001"},
			{FromType: "useCase", FromID: "UC-001", ToType: "table", ToID: "TBL-001"},
		},
	}
}

// TestRenderATFromDesignRoundTripsThroughParser：渲染出的 AT 必须能被既有解析器
// 逐条读出，编号、名称与 G/W/T 全都来自契约本身，且不按顺序重编。
func TestRenderATFromDesignRoundTripsThroughParser(t *testing.T) {
	c := atTestDesign()
	md, issues := RenderATFromDesign(c)
	if len(issues) != 0 {
		t.Fatalf("这份设计按确定性判据不该有缺口：%+v", issues)
	}
	checks := ChecksFromAT(md)
	if len(checks) != len(c.AcceptanceScenarios) {
		t.Fatalf("应解析出 %d 条场景，实际 %d 条", len(c.AcceptanceScenarios), len(checks))
	}
	for i, s := range c.AcceptanceScenarios {
		got := checks[i]
		if got.ID != s.ID || got.N != s.Name || got.G != s.Given || got.W != s.When || got.T != s.Then {
			t.Fatalf("第 %d 条与契约不一致：%+v vs %+v", i, got, s)
		}
		if got.ST != CheckTodo {
			t.Fatalf("设计渲染出的条目只能是待验状态，实际 %q", got.ST)
		}
	}
}

// TestRenderATFromDesignIsDeterministic：同一份契约渲染两次必须逐字节相同。
func TestRenderATFromDesignIsDeterministic(t *testing.T) {
	c := atTestDesign()
	a, _ := RenderATFromDesign(c)
	b, _ := RenderATFromDesign(c)
	if a != b {
		t.Fatal("同一份契约的两次渲染必须逐字节相同")
	}
	// 契约顺序变了但内容不变（这里改成复制一份），结果也必须一样。
	again, _ := RenderATFromDesign(c)
	if a != again {
		t.Fatal("重放必须不漂移")
	}
}

// TestRenderATFromDesignKeepsDesignIDs：编号来自稳定 ID，不按顺序重编。
func TestRenderATFromDesignKeepsDesignIDs(t *testing.T) {
	c := atTestDesign()
	// 给一个乱序 ID：渲染必须原样用它，而不是按位置改写成 AT-001/AT-002。
	c.AcceptanceScenarios[0].ID = "AT-007"
	md, _ := RenderATFromDesign(c)
	if !strings.Contains(md, "### AT-007 ") {
		t.Fatalf("编号必须取自契约的稳定 ID：\n%s", md)
	}
	if strings.Contains(md, "### AT-001 ") {
		t.Fatal("不许按顺序重编 ID")
	}
}

// TestRenderATFromDesignReportsMissingBlocks 设计里没有的块如实写「无法生成」。
func TestRenderATFromDesignReportsMissingBlocks(t *testing.T) {
	c := ADContract{
		SchemaVersion:       ADContractSchemaVersion,
		Requirements:        []ADRequirement{{ID: "REQ-001", Title: "提交"}},
		AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t"}},
	}
	md, _ := RenderATFromDesign(c)
	for _, want := range []string{"用例图无法生成", "活动图无法生成"} {
		if !strings.Contains(md, want) {
			t.Fatalf("没有登记的块必须如实说明（缺 %q）：\n%s", want, md)
		}
	}
	// 没有用例与需求的场景仍要渲染，但缺口清单里必须点名「没有回指」。
	issues := ValidateATCoverage(c)
	if len(issues) == 0 {
		t.Fatal("场景没有回指需求与用例时必须有缺口")
	}
}

// TestRenderATFromDesignTraceTableMarksGaps：追溯表缺哪一段就写「缺口」。
func TestRenderATFromDesignTraceTableMarksGaps(t *testing.T) {
	c := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements:  []ADRequirement{{ID: "REQ-001", Title: "提交"}},
		UseCases:      []ADUseCase{{ID: "UC-001", Name: "提交", RequirementIDs: []string{"REQ-001"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t",
			UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}}},
	}
	md, _ := RenderATFromDesign(c)
	row := ""
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "| REQ-001") {
			row = line
		}
	}
	if row == "" {
		t.Fatalf("追溯表应有一行需求：\n%s", md)
	}
	if !strings.Contains(row, "缺口") {
		t.Fatalf("没有聚合/表/接口时要标缺口，实际：%s", row)
	}
	if strings.Contains(row, "AGG-") || strings.Contains(row, "TBL-") {
		t.Fatalf("不许凭空补资源：%s", row)
	}
}

// atNoExecutionWords 是设计草案里绝不能出现的执行结论字样。
var atNoExecutionWords = []string{"通过", "不通过", "失败", "pass", "fail", "Pass", "Fail"}

// TestRenderATFromDesignNeverClaimsExecution：设计渲染不能带执行结论（自守卫）。
//
// 理由：issue 明确禁止设计草案冒充执行证据。执行状态只能由 pipeline 的测试结果
// 写入（FactCheckDefined），渲染层出现「通过 / 失败」就是把「设计这么写」说成
// 「测过是这样」。
func TestRenderATFromDesignNeverClaimsExecution(t *testing.T) {
	designs := []ADContract{
		atTestDesign(),
		{SchemaVersion: ADContractSchemaVersion},
		func() ADContract {
			c := atTestDesign()
			c.BusinessRules = append(c.BusinessRules, ADBusinessRule{ID: "RUL-002", Statement: "幂等提交",
				RequirementIDs: []string{"REQ-002"}})
			c.AcceptanceScenarios = append(c.AcceptanceScenarios, ADAcceptanceScenario{
				ID: "AT-003", Name: "重复提交", Given: "已提交一次", When: "重复提交同一申请",
				Then: "只入账一次", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-002"}})
			return c
		}(),
	}
	for i, c := range designs {
		md, _ := RenderATFromDesign(c)
		for _, w := range atNoExecutionWords {
			if strings.Contains(md, w) {
				t.Fatalf("第 %d 份渲染出现了执行结论字样 %q：\n%s", i, w, md)
			}
		}
	}
}

// TestATCoverageCodesHaveNegativeCases 是五个新 code 的负向用例矩阵。
func TestATCoverageCodesHaveNegativeCases(t *testing.T) {
	noRef := atTestDesign()
	noRef.AcceptanceScenarios[0].RequirementIDs = nil
	noRef.AcceptanceScenarios[0].UseCaseID = ""
	// 追溯边同样算回指：要判「没有回指」，边也得去掉。
	var links []ADTraceLink
	for _, l := range noRef.TraceLinks {
		if l.ToID != "AT-001" {
			links = append(links, l)
		}
	}
	noRef.TraceLinks = links

	critical := atTestDesign()
	// 关键需求 REQ-001 有一条场景；把它连同追溯边一起去掉，只剩业务规则引用。
	critical.AcceptanceScenarios = critical.AcceptanceScenarios[1:]
	critical.AcceptanceScenarios[0].UseCaseID = "UC-001"

	risk := atTestDesign()
	risk.Requirements[0].Title = "按租户隔离的完工程序"
	risk.AcceptanceScenarios = []ADAcceptanceScenario{{
		ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t", UseCaseID: "UC-001",
		RequirementIDs: []string{"REQ-001"},
	}}

	badWaiver := atTestDesign()
	badWaiver.ATWaivers = []ATWaiver{{Kind: "permissions", Reason: "无", By: "PO"}}

	emptyWaiver := atTestDesign()
	emptyWaiver.ATWaivers = []ATWaiver{{Kind: ATRiskIdempotency}}

	assertNegativeCases(t, []negCase{
		{name: "场景没有回指需求", code: CodeATScenarioNoReference, path: "acceptanceScenarios[0].requirementIds",
			issues: ValidateATCoverage(noRef)},
		{name: "场景没有回指用例", code: CodeATScenarioNoReference, path: "acceptanceScenarios[0].useCaseId",
			issues: ValidateATCoverage(noRef)},
		{name: "关键需求没有覆盖", code: CodeATCriticalRequirementUncovered, path: "requirements[0]",
			issues: ValidateATCoverage(critical)},
		{name: "高风险类别没有覆盖", code: CodeATHighRiskUncovered, path: "acceptanceScenarios",
			issues: ValidateATRisks(risk)},
		{name: "豁免类别不认识", code: CodeATWaiverKindUnknown, path: "atWaivers[0].kind",
			issues: ValidateATRisks(badWaiver)},
		{name: "豁免没有理由", code: CodeATWaiverReasonEmpty, path: "atWaivers[0]",
			issues: ValidateATRisks(emptyWaiver)},
	})
}

// TestATCoveragePassesCleanDesign：干净的 T7 设计不该报任何一条 T7 诊断。
func TestATCoveragePassesCleanDesign(t *testing.T) {
	if issues := ValidateATCoverage(atTestDesign()); len(issues) != 0 {
		t.Fatalf("干净设计不该有 T7 诊断：%+v", issues)
	}
}

// TestATCriticalRequirementNeedsScenario：关键需求（带业务规则）比普通需求更严：
// 只用例覆盖不算，必须有一条验收场景。
func TestATCriticalRequirementNeedsScenario(t *testing.T) {
	c := atTestDesign()
	// 场景全部拿掉，只留用例与追溯边：普通需求仍算被覆盖，关键需求不算。
	c.AcceptanceScenarios = nil
	c.BusinessRules = []ADBusinessRule{{ID: "RUL-001", Statement: "只能验收一次", RequirementIDs: []string{"REQ-001"}}}
	issues := ValidateATRequirements(c, nil)
	var got []DesignIssue
	for _, i := range issues {
		if i.Code == CodeATCriticalRequirementUncovered {
			got = append(got, i)
		}
	}
	if len(got) != 1 || got[0].Path != "requirements[0]" {
		t.Fatalf("关键需求 REQ-001 应被逐条点名：%+v", issues)
	}
	if !strings.Contains(got[0].Text, "RUL-001") {
		t.Fatalf("缺口清单要写明关联的规则，而不是一句笼统报错：%+v", got[0])
	}
}

// TestATRiskIllegalState：终态迁移没有场景覆盖时按迁移逐条给缺口。
func TestATRiskIllegalState(t *testing.T) {
	c := atTestDesign()
	c.Aggregates[0].StateMachine = []ADStateTransition{
		{ID: "ST-001", From: "submitted", To: "accepted", RuleID: "RUL-001"},
		{ID: "ST-002", From: "submitted", To: "rejected", RuleID: "RUL-001"},
	}
	statuses := ATRiskStatuses(c)
	var illegal ATRiskStatus
	for _, s := range statuses {
		if s.Kind == ATRiskIllegalState {
			illegal = s
		}
	}
	if !illegal.Applicable {
		t.Fatal("有终态迁移时这一类必须适用")
	}
	if illegal.Covered {
		t.Fatal("没有任何场景覆盖 rejected 迁移时不能算覆盖")
	}
	if len(illegal.Missing) != 1 || illegal.Missing[0].Path != "aggregates[0].stateMachine[1]" {
		t.Fatalf("缺口要定位到具体迁移：%+v", illegal.Missing)
	}
	// 补一条覆盖 rejected 的场景之后，这一类应变成覆盖。
	c.AcceptanceScenarios = append(c.AcceptanceScenarios, ADAcceptanceScenario{
		ID: "AT-003", Name: "验收驳回", Given: "申请已提交", When: "验收人驳回", Then: "状态变为 rejected",
		UseCaseID: "UC-001", RequirementIDs: []string{"REQ-002"},
	})
	for _, s := range ATRiskStatuses(c) {
		if s.Kind == ATRiskIllegalState && !s.Covered {
			t.Fatalf("补了覆盖 rejected 的场景后应判覆盖：%+v", s)
		}
	}
}

// TestATRiskIdempotencyNeedsAssertion：When 写了重复提交但 Then 没有断言 → 警告；
// Then 不在关键词表里也不硬编断言，判据只认确定性线索。
func TestATRiskIdempotencyNeedsAssertion(t *testing.T) {
	c := atTestDesign()
	c.AcceptanceScenarios = append(c.AcceptanceScenarios, ADAcceptanceScenario{
		ID: "AT-003", Name: "重复提交", Given: "已提交一次", When: "重复提交同一申请",
		Then: "界面提示提交成功", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-002"},
	})
	var idem ATRiskStatus
	for _, s := range ATRiskStatuses(c) {
		if s.Kind == ATRiskIdempotency {
			idem = s
		}
	}
	if !idem.Applicable {
		t.Fatal("出现「重复提交」时这一类必须适用")
	}
	if idem.Covered {
		t.Fatal("Then 没有可核对的断言时不能算覆盖")
	}
	if len(idem.Missing) != 1 || idem.Missing[0].Path != "acceptanceScenarios[2].then" {
		t.Fatalf("缺口要定位到 Then：%+v", idem.Missing)
	}
}

// TestATWaiverOnlyWhenWritten：有 waiver 才放行；没有 waiver 也不适用时如实说。
func TestATWaiverOnlyWhenWritten(t *testing.T) {
	c := atTestDesign()
	c.Requirements[0].Title = "按租户隔离的完工程序"
	c.AcceptanceScenarios = []ADAcceptanceScenario{{
		ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t",
		UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
	}}
	for _, s := range ATRiskStatuses(c) {
		if s.Kind == ATRiskPermission && s.Covered {
			t.Fatal("不涉及权限断言的场景不能算覆盖")
		}
	}
	c.ATWaivers = []ATWaiver{{Kind: ATRiskPermission, Reason: "本单元不做多租户，权限由平台网关统一处理", By: "PO", At: "12-18 10:00"}}
	var found ATRiskStatus
	for _, s := range ATRiskStatuses(c) {
		if s.Kind == ATRiskPermission {
			found = s
		}
	}
	if !found.Waived || !strings.Contains(found.Reason, "平台网关") {
		t.Fatalf("豁免应带理由：%+v", found)
	}
	// waiver 写清之后，这一类不再产生缺口。
	for _, i := range ValidateATRisks(c) {
		if i.Code == CodeATHighRiskUncovered {
			t.Fatalf("有豁免时不该再报缺口：%+v", i)
		}
	}
}

// TestATRiskNotApplicableIsSilent：判不了就不报——没有相关口径的类别只写「不适用」。
func TestATRiskNotApplicableIsSilent(t *testing.T) {
	c := atTestDesign()
	for _, s := range ATRiskStatuses(c) {
		if s.Applicable {
			t.Fatalf("这份设计没有相关业务口径，类别 %s 不该适用：%+v", s.Kind, s)
		}
		if s.Reason == "" {
			t.Fatalf("不适用也要说明为什么：%+v", s)
		}
	}
	if issues := ValidateATRisks(c); len(issues) != 0 {
		t.Fatalf("不适用时不该有任何诊断：%+v", issues)
	}
}

// TestStageEUsesATCoverage：阶段 E 的诊断里要带上 T7 的追溯与关键需求判据。
func TestStageEUsesATCoverage(t *testing.T) {
	c := atTestDesign()
	c.AcceptanceScenarios[0].UseCaseID = ""
	c.AcceptanceScenarios[0].RequirementIDs = nil
	issues := ValidateADDesignStage(ADDesignStageE, c)
	codes := map[string]bool{}
	for _, i := range issues {
		codes[i.Code] = true
	}
	if !codes[CodeATScenarioNoReference] {
		t.Fatalf("阶段 E 应带上场景回指判据：%+v", issues)
	}
	// 高风险只到警告级：它不能拦阶段 E（否则模型会被推着重写场景凑关键词）。
	c = atTestDesign()
	c.Requirements[0].Title = "按租户隔离的完工程序"
	c.AcceptanceScenarios = []ADAcceptanceScenario{{
		ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t",
		UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
	}}
	issues = ValidateADDesignStage(ADDesignStageE, c)
	for _, i := range BlockingDesignIssues(issues) {
		if i.Code == CodeATHighRiskUncovered {
			t.Fatalf("高风险覆盖缺口不该阻断阶段 E：%+v", i)
		}
	}
}

// TestATRenderNote writes 来源说明，没有场景时不冒充。
func TestATRenderNote(t *testing.T) {
	c := atTestDesign()
	note, ok := ATRenderNote(&c, "1.0.9")
	if !ok || !strings.Contains(note, "1.0.3") || !strings.Contains(note, "由结构化设计渲染") {
		t.Fatalf("来源应写清依据的 AD 版本：%q %v", note, ok)
	}
	empty := ADContract{}
	if _, ok := ATRenderNote(&empty, "1.0.9"); ok {
		t.Fatal("没有验收场景时不能声称是结构化渲染")
	}
	if _, ok := ATRenderNote(nil, "1.0.9"); ok {
		t.Fatal("没有契约时不能声称是结构化渲染")
	}
}

// atGateDesign 是一份「结构自洽、但 AT 有 block 级缺口」的 v2 契约：
// REQ-002 带业务规则、没有任何验收场景覆盖它。
func atGateDesign() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements: []ADRequirement{
			{ID: "REQ-001", Title: "承包商提交完工申请"},
			{ID: "REQ-002", Title: "运行主管验收"},
		},
		BusinessRules: []ADBusinessRule{
			{ID: "RUL-001", Statement: "同一申请只能验收一次", RequirementIDs: []string{"REQ-002"}},
		},
		PBCs: []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "完工申请", Root: "完工申请", PBCID: "PBC-001",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "完工申请"}},
		}},
		Tables:   []ADTable{{ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-001"}},
		UseCases: []ADUseCase{{ID: "UC-001", Name: "提交并验收", RequirementIDs: []string{"REQ-001"}}},
		ActivityFlows: []ADActivityFlow{{ID: "AF-001", Name: "提交", UseCaseID: "UC-001",
			Steps: []string{"承包商提交"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{
			ID: "AT-001", Name: "提交后待验收", Given: "已完工", When: "承包商提交", Then: "生成验收单",
			UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
		}},
	}
}

// TestATBlockingReachesEveryGate 是复核缺陷一的回归：AT 的 block 级判据必须真的
// 拦确认、授权与代码生成三道闸，而不是只在阶段 E 的生成循环里生效。
//
// 修正之前 ValidateADDesignForGate 根本不调用 ValidateATCoverage：人手工确认、
// 从别处导入契约、或回退历史版本时，这条阻断完全不设防。
func TestATBlockingReachesEveryGate(t *testing.T) {
	c := atGateDesign()
	for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
		t.Run(string(gate), func(t *testing.T) {
			issues := ValidateADDesignForGate(gate, "acceptance", c, nil, false)
			blocking := GateBlockingIssues(gate, issues)
			var hit []DesignIssue
			for _, i := range blocking {
				if i.Code == CodeATCriticalRequirementUncovered {
					hit = append(hit, i)
				}
			}
			if len(hit) != 1 || hit[0].Path != "requirements[1]" {
				t.Fatalf("%s 闸应因关键需求未覆盖而不放行：%+v", gate, blocking)
			}
		})
	}
	// 草稿闸只记录不拦：草稿本来就可以随便改。
	draft := GateBlockingIssues(ADGateDraft, ValidateADDesignForGate(ADGateDraft, "acceptance", c, nil, false))
	if len(draft) != 0 {
		t.Fatalf("草稿闸不该拦任何问题：%+v", draft)
	}
}

// TestATScenarioNoReferenceReachesConfirmGate：场景缺回指同样拦确认与授权。
func TestATScenarioNoReferenceReachesConfirmGate(t *testing.T) {
	c := atGateDesign()
	// 补上 REQ-002 的覆盖，只剩「场景没有回指用例」这一条。
	c.AcceptanceScenarios = append(c.AcceptanceScenarios, ADAcceptanceScenario{
		ID: "AT-002", Name: "验收", Given: "已提交", When: "验收人验收", Then: "状态变为已验收",
		RequirementIDs: []string{"REQ-002"},
	})
	for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize} {
		blocking := GateBlockingIssues(gate, ValidateADDesignForGate(gate, "acceptance", c, nil, false))
		found := false
		for _, i := range blocking {
			if i.Code == CodeATScenarioNoReference && i.Path == "acceptanceScenarios[1].useCaseId" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s 闸应因场景没有回指用例而不放行：%+v", gate, blocking)
		}
	}
}

// TestATRiskDiagnosticsStayWarningsOnGates：四类高风险与 waiver 诊断仍只到警告级，
// 不拦任何一道闸。
//
// 为什么必须钉住：阶段 E 的修正循环拿阻断清单当输入，高风险缺口一旦变成阻断，
// 模型会被推着反复重写场景去凑关键词，直到修正轮数用尽。
func TestATRiskDiagnosticsStayWarningsOnGates(t *testing.T) {
	c := atGateDesign()
	c.Requirements = []ADRequirement{{ID: "REQ-001", Title: "按租户隔离的完工程序"}}
	c.BusinessRules = nil
	c.AcceptanceScenarios = []ADAcceptanceScenario{{
		ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t",
		UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
	}}
	for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
		issues := ValidateADDesignForGate(gate, "acceptance", c, nil, false)
		sawRisk := false
		for _, i := range issues {
			if i.Code == CodeATHighRiskUncovered {
				sawRisk = true
				if i.Severity != ADSeverityWarn {
					t.Fatalf("高风险缺口应保持 warn 级：%+v", i)
				}
			}
		}
		if !sawRisk {
			t.Fatalf("%s 闸应看到高风险缺口诊断（只提示）：%+v", gate, issues)
		}
		for _, i := range GateBlockingIssues(gate, issues) {
			switch i.Code {
			case CodeATHighRiskUncovered, CodeATWaiverKindUnknown, CodeATWaiverReasonEmpty:
				t.Fatalf("%s 闸不该被高风险或 waiver 诊断拦住：%+v", gate, i)
			}
		}
	}
}

// TestATCoverageDoesNotAffectLegacyV1Contract：旧 v1 契约没有场景也没有业务规则，
// AT 判据返回空，三道闸的阻断数不变（复核里点名要的回归）。
func TestATCoverageDoesNotAffectLegacyV1Contract(t *testing.T) {
	c := ADContract{
		Components: []ADComponent{{Name: "收费服务", Type: "服务", Responsibility: "生成账单", Port: 8080}},
		APIs:       []ADAPI{{Method: "GET", Path: "/api/bpa/fees", Response: "id"}},
		Events:     []ADEvent{{Topic: "bpa.bill.created", Direction: "pub", Payload: "id"}},
		Entities:   []ADEntity{{Name: "账单", Fields: []ADField{{Name: "id", Type: "bigint"}}}},
	}
	if issues := ValidateATCoverage(c); len(issues) != 0 {
		t.Fatalf("旧契约不该有 AT 判据：%+v", issues)
	}
	for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
		issues := ValidateADDesignForGate(gate, "bpa", c, nil, false)
		for _, i := range issues {
			switch i.Code {
			case CodeATScenarioNoReference, CodeATCriticalRequirementUncovered,
				CodeATHighRiskUncovered, CodeATWaiverKindUnknown, CodeATWaiverReasonEmpty:
				t.Fatalf("旧契约不该出现 AT 诊断（%s 闸）：%+v", gate, i)
			}
		}
		if blocking := GateBlockingIssues(gate, issues); len(blocking) != 0 {
			t.Fatalf("旧契约在 %s 闸的阻断数应为 0：%+v", gate, blocking)
		}
	}
}

// TestEmptyWaiverDoesNotSilenceRisk 是复核缺陷二的回归：空白 waiver 不算豁免。
//
// 修正之前 adATWaiverOf 只看 kind，于是写一个 {"kind":"permission"} 就等于把
// 「权限类没有覆盖」从缺口清单里抹掉，只剩一条「豁免没写理由」的提示。
func TestEmptyWaiverDoesNotSilenceRisk(t *testing.T) {
	c := atGateDesign()
	c.Requirements = []ADRequirement{{ID: "REQ-001", Title: "按租户隔离的完工程序"}}
	c.BusinessRules = nil
	c.AcceptanceScenarios = []ADAcceptanceScenario{{
		ID: "AT-001", Name: "提交", Given: "g", When: "w", Then: "t",
		UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
	}}
	// 共享一个用例引用，避免混入 AT_SCENARIO_NO_REFERENCE 干扰判断。
	permission := func(list []ATRiskStatus) ATRiskStatus {
		for _, s := range list {
			if s.Kind == ATRiskPermission {
				return s
			}
		}
		t.Fatalf("四类结论里必须有权限类：%+v", list)
		return ATRiskStatus{}
	}

	base := permission(ATRiskStatuses(c))
	if !base.Applicable || base.Covered || base.Waived {
		t.Fatalf("前提：权限类应适用、未覆盖、未豁免：%+v", base)
	}
	if gaps := atRiskGapIssues(ValidateATRisks(c)); len(gaps) != 1 {
		t.Fatalf("无 waiver 时应报一条权限缺口：%+v", gaps)
	}

	// 空白 waiver：只有 kind，没有理由也没有人。
	c.ATWaivers = []ATWaiver{{Kind: ATRiskPermission}}
	empty := permission(ATRiskStatuses(c))
	if empty.Waived {
		t.Fatalf("空白 waiver 不能算豁免：%+v", empty)
	}
	if empty.Covered {
		t.Fatalf("空白 waiver 也不能把这一类说成已覆盖：%+v", empty)
	}
	issues := ValidateATRisks(c)
	gaps := atRiskGapIssues(issues)
	if len(gaps) != 1 {
		t.Fatalf("空白 waiver 不能抹掉风险缺口：%+v", gaps)
	}
	var sawReason bool
	for _, i := range issues {
		if i.Code == CodeATWaiverReasonEmpty {
			sawReason = true
		}
	}
	if !sawReason {
		t.Fatalf("空白 waiver 仍要说明它为什么无效：%+v", issues)
	}
	// 渲染出的 AT 里那一行仍应是「缺口」，不是「豁免」。
	md, _ := RenderATFromDesign(c)
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "| 权限 / 租户隔离 |") {
			if !strings.Contains(line, "缺口") {
				t.Fatalf("渲染结果不能把空白豁免写成放行：%s", line)
			}
		}
	}

	// 只写理由不写确认人，同样不算。
	c.ATWaivers = []ATWaiver{{Kind: ATRiskPermission, Reason: "本单元不做多租户"}}
	if permission(ATRiskStatuses(c)).Waived {
		t.Fatal("缺确认人的 waiver 不能算豁免")
	}

	// 写清理由与确认人之后才放行，且渲染里显示「豁免」。
	c.ATWaivers = []ATWaiver{{Kind: ATRiskPermission, Reason: "本单元不做多租户", By: "PO", At: "12-18 10:00"}}
	full := permission(ATRiskStatuses(c))
	if !full.Waived || !strings.Contains(full.Reason, "PO") {
		t.Fatalf("完整的 waiver 应放行并带确认人：%+v", full)
	}
	if gaps := atRiskGapIssues(ValidateATRisks(c)); len(gaps) != 0 {
		t.Fatalf("完整豁免之后不该再有权限缺口：%+v", gaps)
	}
	if md, _ := RenderATFromDesign(c); !strings.Contains(md, "| 权限 / 租户隔离 | 豁免 |") {
		t.Fatalf("渲染结果应写明豁免：\n%s", md)
	}
}

// atRiskGapIssues 取高风险覆盖缺口诊断（跳过 waiver 写法警告）。
func atRiskGapIssues(issues []DesignIssue) []DesignIssue {
	out := []DesignIssue{}
	for _, i := range issues {
		if i.Code == CodeATHighRiskUncovered {
			out = append(out, i)
		}
	}
	return out
}
