package domain

import (
	"strings"
	"testing"
)

// 统一校验入口（Gitee #IL48ZS T5）。
//
// 这组用例只钉「同一套规则、不同筛选范围」这一件事：
//   - 四种闸看的是同一份诊断，差别只在筛选；
//   - authorize / codegen 真的把「阻止授权的待确认问题」算成不放行，且不改它的 severity；
//   - codegen 复用 v2 结构判定（v1 时代那条入口没有它，这正是要修的第一处缺口）；
//   - 已确认对象被改动或删除时确认闸拦下，撤销确认之后不再拦。

// gateIssuesOf 取某道闸的全部诊断。
func gateIssuesOf(gate ADGate, c ADContract) []DesignIssue {
	return ValidateADDesignForGate(gate, "fee", c, nil, false)
}

// issuesWithCode 取某个 code 的全部诊断。
func issuesWithCode(issues []DesignIssue, code string) []DesignIssue {
	out := []DesignIssue{}
	for _, i := range issues {
		if i.Code == code {
			out = append(out, i)
		}
	}
	return out
}

// v2WithBlockingOpenQuestion 是一份「结构自洽、但带一条阻止授权的待确认问题」的契约。
// 这是 issue 里点名的第二处缺口：没有答案前不能授权构建。
func v2WithBlockingOpenQuestion() ADContract {
	c := cleanDesign()
	c.OpenQuestions = []ADOpenQuestion{{
		ID: "OQ-001", Question: "验收不合格由谁复核？", BlocksAuthorization: true,
	}}
	return StampADSchemaVersion(c)
}

// TestGateDraftRecordsButDoesNotBlock：草稿闸只记录，什么都不拦。
func TestGateDraftRecordsButDoesNotBlock(t *testing.T) {
	c := brokenDesign()
	issues := gateIssuesOf(ADGateDraft, c)
	if len(issues) == 0 {
		t.Fatal("草稿闸也要给出诊断（只记录，不拦）")
	}
	if got := GateBlockingIssues(ADGateDraft, issues); len(got) != 0 {
		t.Fatalf("草稿闸不该拦任何问题：%+v", got)
	}
}

// TestGateConfirmBlocksOnlyBlockSeverity：确认闸拦 block，confirm 级只提示。
func TestGateConfirmBlocksOnlyBlockSeverity(t *testing.T) {
	c := v2WithBlockingOpenQuestion()
	issues := gateIssuesOf(ADGateConfirm, c)
	blocking := GateBlockingIssues(ADGateConfirm, issues)
	if len(blocking) != 0 {
		t.Fatalf("结构自洽、只有待确认问题的契约应当能确认：%+v", blocking)
	}
	// 但那条问题本身还在：确认不等于知道答案。
	oq := issuesWithCode(issues, CodeOpenQuestionBlocks)
	if len(oq) != 1 {
		t.Fatalf("待确认问题必须出现在诊断里：%+v", issues)
	}
	if oq[0].Severity != ADSeverityConfirm {
		t.Fatalf("severity 不能被改写成 block：%+v", oq[0])
	}
}

// TestGateAuthorizeBlocksOpenQuestionThatBlocksAuthorization 是第二处缺口的回归：
// 一句话「没有答案前不能授权构建」必须真的有代码在守。
func TestGateAuthorizeBlocksOpenQuestionThatBlocksAuthorization(t *testing.T) {
	c := v2WithBlockingOpenQuestion()
	issues := gateIssuesOf(ADGateAuthorize, c)
	blocking := GateBlockingIssues(ADGateAuthorize, issues)
	if len(blocking) != 1 || blocking[0].Code != CodeOpenQuestionBlocks {
		t.Fatalf("授权闸应因阻止授权的待确认问题不放行：%+v", blocking)
	}
	if blocking[0].Path != "openQuestions[0]" {
		t.Fatalf("诊断要定位到具体对象：%+v", blocking[0])
	}
	// severity 仍是 confirm：确认这一步只提示，授权这一步才拦。
	if blocking[0].Severity != ADSeverityConfirm {
		t.Fatalf("severity 必须保持 confirm：%+v", blocking[0])
	}
	// 反向：不标阻止授权时，授权闸也不该拦。
	ok := cleanDesign()
	ok.OpenQuestions = []ADOpenQuestion{{ID: "OQ-001", Question: "验收不合格由谁复核？"}}
	if got := GateBlockingIssues(ADGateAuthorize, gateIssuesOf(ADGateAuthorize, StampADSchemaVersion(ok))); len(got) != 0 {
		t.Fatalf("没标阻止授权的待确认问题不该拦授权：%+v", got)
	}
}

// TestGateCodegenReusesV2Validation 是第一处缺口的回归：
// v2 契约的结构阻断必须出现在生成闸上，而不是只在确认接口上。
func TestGateCodegenReusesV2Validation(t *testing.T) {
	c := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		PBCs:          []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "验收"}, {ID: "PBC-001", Name: "重复"}},
		Subdomains:    []ADSubdomain{{ID: "SUB-001", Name: "验收", DomainID: "DOM-404"}},
	}
	// 确认闸看得到 v2 阻断（本来就有）。
	confirm := GateBlockingIssues(ADGateConfirm, gateIssuesOf(ADGateConfirm, c))
	if len(confirm) == 0 {
		t.Fatal("确认闸应判出 v2 结构阻断")
	}
	// 生成闸同样看得到，而且逐条带稳定 code 与对象路径。
	codegen := GateBlockingIssues(ADGateCodegen, gateIssuesOf(ADGateCodegen, c))
	if len(codegen) == 0 {
		t.Fatal("生成闸必须复用 v2 结构判定：旧入口在这里判 0 条，正是要修的缺口")
	}
	var dup, ref bool
	for _, i := range codegen {
		switch i.Code {
		case CodeIDDuplicate:
			dup = dup || i.Path == "pbcs[1]"
		case CodeRefTargetMissing:
			ref = ref || i.Path == "subdomains[0].domainId"
		}
	}
	if !dup || !ref {
		t.Fatalf("生成闸要给出重复 ID 与悬空引用并带路径：%+v", codegen)
	}
}

// TestGateCodegenAddsPlacementRules：生成闸比授权闸多出的只有「落点判据」。
func TestGateCodegenAddsPlacementRules(t *testing.T) {
	c := NormalizeADContract(ADContract{
		APIs: []ADAPI{
			{Method: "POST", Path: "/api/fees", Request: "account", Response: "id", Errors: []ADApiError{
				{Code: "409", Meaning: "幂等冲突"}, {Code: "409", Meaning: "幂等冲突"}}},
			{Method: "GET", Path: "/api/fees/list"},
			{Method: "GET", Path: "/api/fees/stat", Errors: []ADApiError{{Code: "409", Meaning: "已存在"}}},
		},
		Events:   []ADEvent{{Topic: "fee.bill.created"}},
		Entities: []ADEntity{{Name: "账单"}},
	})
	codegen := GateBlockingIssues(ADGateCodegen, gateIssuesOf(ADGateCodegen, c))
	want := map[string]string{
		CodeAPIErrorDuplicate:       "apis[0].errors[1]",
		CodeAPIDTOMissing:           "apis[1]",
		CodeEventDirectionMissing:   "events[0].direction",
		CodeEntityFieldsMissing:     "entities[0]",
		CodeAPIErrorMeaningConflict: "apis[2].errors[0]",
	}
	for code, path := range want {
		got := issuesWithCode(codegen, code)
		if len(got) == 0 {
			t.Fatalf("生成闸应判出 %s：%+v", code, codegen)
		}
		if got[0].Path != path {
			t.Fatalf("%s 的对象路径应为 %s，实际 %s", code, path, got[0].Path)
		}
	}
	// 确认闸不拦这些：它们不是「结构自相矛盾」，只是「生成不出来」。
	if got := GateBlockingIssues(ADGateConfirm, gateIssuesOf(ADGateConfirm, c)); len(got) != 0 {
		t.Fatalf("落点问题不该拦确认：%+v", got)
	}
}

// TestGateCodegenDependencyRules：读不到登记只提示，读得到且未登记才拦。
func TestGateCodegenDependencyRules(t *testing.T) {
	c := NormalizeADContract(ADContract{
		APIs:         []ADAPI{{Method: "GET", Path: "/api/fees", Response: "id"}},
		Dependencies: []ADDependency{{Unit: "ghost", Kind: ADDepAPI, Ref: "GET /api/ghost"}},
	})
	unknown := ValidateADDesignForGate(ADGateCodegen, "fee", c, nil, false)
	if got := GateBlockingIssues(ADGateCodegen, unknown); len(got) != 0 {
		t.Fatalf("读不到登记时不能把「判不了」当成违规：%+v", got)
	}
	if got := issuesWithCode(unknown, CodeDependencyRegistryUnknown); len(got) != 1 || got[0].Severity != ADSeverityWarn {
		t.Fatalf("应留下一条「判不了」的提示：%+v", unknown)
	}
	known := ValidateADDesignForGate(ADGateCodegen, "fee", c, map[string]bool{"notice": true}, true)
	got := GateBlockingIssues(ADGateCodegen, known)
	if len(got) != 1 || got[0].Code != CodeDependencyUnregistered || got[0].Path != "dependencies[0]" {
		t.Fatalf("指向未登记单元应拦生成并定位到依赖下标：%+v", got)
	}
}

// TestGateUnknownIsBlocking：未知闸名不能当成「什么都不拦」。
func TestGateUnknownIsBlocking(t *testing.T) {
	issues := ValidateADDesignForGate(ADGate("打酱油"), "fee", cleanDesign(), nil, false)
	if len(issues) != 1 || issues[0].Code != CodeGateUnknown {
		t.Fatalf("未知闸名应单独报一条：%+v", issues)
	}
	if len(GateBlockingIssues(ADGateConfirm, issues)) != 1 {
		t.Fatal("未知闸名必须拦（不能当成草稿闸）")
	}
}

// TestGateIssuesAreDeterministic：同一输入同一输出，顺序稳定。
func TestGateIssuesAreDeterministic(t *testing.T) {
	c := brokenDesign()
	a := ValidateADDesignForGate(ADGateCodegen, "fee", c, nil, true)
	b := ValidateADDesignForGate(ADGateCodegen, "fee", c, nil, true)
	if len(a) != len(b) {
		t.Fatalf("两次诊断条数不一致：%d / %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Code != b[i].Code || a[i].Path != b[i].Path {
			t.Fatalf("第 %d 条不稳定：%+v / %+v", i, a[i], b[i])
		}
	}
}

// TestConfirmedObjectChangedBlocksConfirm 是第三处缺口的入口：确认闸不许悄悄改掉已确认对象。
func TestConfirmedObjectChangedBlocksConfirm(t *testing.T) {
	prev := cleanDesign()
	prev.PBCs[0].DecisionStatus = ADDecisionConfirmed
	prev.PBCs[0].ConfirmedBy, prev.PBCs[0].ConfirmedAt = "PO", "12-16 10:00"

	// 被改：职责换了。
	changed := cleanDesign()
	changed.PBCs[0].Responsibility = "模型想改成别的职责"
	changed.PBCs[0].DecisionStatus = ADDecisionConfirmed
	issues := ValidateADDesignForGateAgainst(ADGateConfirm, "fee", &prev, changed, nil, false)
	got := issuesWithCode(GateBlockingIssues(ADGateConfirm, issues), CodeConfirmedObjectChanged)
	if len(got) != 1 {
		t.Fatalf("已确认对象被改动应拦：%+v", issues)
	}
	if got[0].Path != "pbcs[0]" {
		t.Fatalf("要定位到对象路径：%+v", got[0])
	}
	for _, want := range []string{"PBC-001", "responsibility", "模型想改成别的职责", "撤销确认"} {
		if !strings.Contains(got[0].Text, want) && !strings.Contains(got[0].Hint, want) {
			t.Fatalf("诊断应写清对象、字段与处理办法（%s）：%+v", want, got[0])
		}
	}

	// 被删：新快照里没有 PBC-001。
	removed := cleanDesign()
	removed.PBCs = []ADPBC{{ID: "PBC-002", Name: "结算", Responsibility: "结算"}}
	issues = ValidateADDesignForGateAgainst(ADGateConfirm, "fee", &prev, removed, nil, false)
	del := issuesWithCode(GateBlockingIssues(ADGateConfirm, issues), CodeConfirmedObjectChanged)
	if len(del) != 1 || !strings.Contains(del[0].Text, "删除") {
		t.Fatalf("已确认对象被删除应拦：%+v", issues)
	}

	// 没变：不拦。
	same := cleanDesign()
	same.PBCs[0].DecisionStatus = ADDecisionConfirmed
	if got := issuesWithCode(GateBlockingIssues(ADGateConfirm,
		ValidateADDesignForGateAgainst(ADGateConfirm, "fee", &prev, same, nil, false)), CodeConfirmedObjectChanged); len(got) != 0 {
		t.Fatalf("内容没变不该拦：%+v", got)
	}

	// 撤销确认之后再改：不拦（撤销标记本身不算内容变化）。
	revoked := cleanDesign()
	revoked.PBCs[0].Responsibility = "新职责"
	revoked.PBCs[0].DecisionStatus = ADDecisionOpen
	if got := issuesWithCode(GateBlockingIssues(ADGateConfirm,
		ValidateADDesignForGateAgainst(ADGateConfirm, "fee", &prev, revoked, nil, false)), CodeConfirmedObjectChanged); len(got) != 0 {
		t.Fatalf("撤销确认后该对象不再受保护：%+v", got)
	}

	// 草稿闸不比对：草稿本来就可以改。
	if got := issuesWithCode(ValidateADDesignForGateAgainst(ADGateDraft, "fee", &prev, changed, nil, false),
		CodeConfirmedObjectChanged); len(got) != 0 {
		t.Fatalf("草稿闸不做确认保护：%+v", got)
	}
}

// TestPreserveConfirmedStamps：内容没变的已确认对象保留原来的 Version/By/At。
func TestPreserveConfirmedStamps(t *testing.T) {
	prev := cleanDesign()
	prev.PBCs[0].DecisionStatus = ADDecisionConfirmed
	prev.PBCs[0].Version, prev.PBCs[0].ConfirmedBy, prev.PBCs[0].ConfirmedAt = "1.0.2", "PO", "12-16 10:00"

	next := cleanDesign()
	next.PBCs[0].DecisionStatus = ADDecisionConfirmed
	next.PBCs[0].Version, next.PBCs[0].ConfirmedBy, next.PBCs[0].ConfirmedAt = "1.0.5", "PA", "12-17 09:00"

	out := PreserveADConfirmedObjectStamps(prev, next)
	if out.PBCs[0].Version != "1.0.2" || out.PBCs[0].ConfirmedBy != "PO" || out.PBCs[0].ConfirmedAt != "12-16 10:00" {
		t.Fatalf("内容没变时不得重新盖章：%+v", out.PBCs[0].ADMeta)
	}
	if next.PBCs[0].ConfirmedBy != "PA" {
		t.Fatal("Preserve 不能就地改入参（纯函数）")
	}
	// 内容变了的对象不继承旧盖章：它是一次新确认。
	next.PBCs[0].Responsibility = "改过"
	out = PreserveADConfirmedObjectStamps(prev, next)
	if out.PBCs[0].ConfirmedBy != "PA" {
		t.Fatalf("内容变了应保留这次确认的盖章：%+v", out.PBCs[0].ADMeta)
	}
}

// TestRevokeConfirmation：撤销必须留下 who/when/reason，撤销后不再受保护。
func TestRevokeConfirmation(t *testing.T) {
	c := cleanDesign()
	c.PBCs[0].DecisionStatus = ADDecisionConfirmed
	c.PBCs[0].Version, c.PBCs[0].ConfirmedBy, c.PBCs[0].ConfirmedAt = "1.0.2", "PO", "12-16 10:00"

	// 缺 reason：不执行，报阻断。
	if _, issues := RevokeADDesignConfirmation(c, ADConfirmRevocation{By: "PO", At: "12-17 10:00"}); len(issues) != 1 ||
		issues[0].Code != CodeConfirmRevokeIncomplete || issues[0].Severity != ADSeverityBlock {
		t.Fatalf("撤销缺 who/when/reason 必须阻断：%+v", issues)
	}

	// 对象级撤销：只影响点名对象，盖章一起清掉。
	out, issues := RevokeADDesignConfirmation(c, ADConfirmRevocation{
		ObjectIDs: []string{"PBC-001"}, By: "PO", At: "12-17 10:00", Reason: "边界要重划",
	})
	if len(issues) != 0 {
		t.Fatalf("合法撤销不该有诊断：%+v", issues)
	}
	if out.PBCs[0].DecisionStatus != ADDecisionOpen || out.PBCs[0].ConfirmedBy != "" || out.PBCs[0].Version != "" {
		t.Fatalf("撤销要清掉确认状态与盖章：%+v", out.PBCs[0].ADMeta)
	}
	if c.PBCs[0].DecisionStatus != ADDecisionConfirmed {
		t.Fatal("撤销不能就地改入参")
	}
	if rr := (ADConfirmRevocation{By: "PO", At: "12-17 10:00", Reason: "边界要重划"}).Text(); !strings.Contains(rr, "边界要重划") {
		t.Fatalf("撤销记录要能读出原因：%s", rr)
	}

	// 点了一个不存在或没确认的对象：如实说，不静默。
	_, issues = RevokeADDesignConfirmation(c, ADConfirmRevocation{
		ObjectIDs: []string{"PBC-001", "PBC-999", "AGG-001"}, By: "PO", At: "12-17 10:00", Reason: "x",
	})
	var missing, noop bool
	for _, i := range issues {
		if i.Code == CodeRefTargetMissing && i.Path == "revocation.objectIds" {
			missing = true
		}
		if i.Code == CodeConfirmRevokeIncomplete && i.Severity == ADSeverityWarn {
			noop = true
		}
	}
	if !missing || !noop {
		t.Fatalf("不存在的目标与未确认对象都要如实报：%+v", issues)
	}
}

// TestConfirmObjectsRequiresNamesAndStamps：对象级确认要点名并盖章。
func TestConfirmObjectsRequiresNamesAndStamps(t *testing.T) {
	c := cleanDesign()
	res := ConfirmADDesignObjects(c, []string{"PBC-001", "AGG-001"}, "PO", "12-17 10:00")
	if len(res.Issues) != 0 {
		t.Fatalf("合法确认不该有诊断：%+v", res.Issues)
	}
	if len(res.Stamped) != 2 {
		t.Fatalf("应盖章两个对象：%+v", res.Stamped)
	}
	pbc := res.Design.PBCs[0]
	if pbc.DecisionStatus != ADDecisionConfirmed || pbc.ConfirmedBy != "PO" || pbc.ConfirmedAt != "12-17 10:00" {
		t.Fatalf("确认要留下 who/when：%+v", pbc.ADMeta)
	}
	// 没点名的对象不受影响（聚合下的命令没有被点名）。
	if res.Design.Aggregates[0].Commands[0].DecisionStatus == ADDecisionConfirmed {
		t.Fatal("没点名的对象不该被顺手确认")
	}
	// 缺 who/when：拒绝。
	if got := ConfirmADDesignObjects(c, []string{"PBC-001"}, "", ""); len(got.Issues) != 1 ||
		got.Issues[0].Code != CodeConfirmRevokeIncomplete {
		t.Fatalf("缺 who/when 应拒绝：%+v", got.Issues)
	}
	// 点名不存在的对象：如实说。
	if got := ConfirmADDesignObjects(c, []string{"PBC-404"}, "PO", "12-17 10:00"); len(got.Issues) != 1 ||
		got.Issues[0].Code != CodeRefTargetMissing {
		t.Fatalf("不存在的目标要如实报：%+v", got.Issues)
	}
}
