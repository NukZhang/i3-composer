package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// 分阶段设计的领域规则（Gitee #IL48ZS T3）。
//
// 这组用例盯四件事：
//   - 阶段顺序与每阶段的固定契约（模板版本、Schema、修正轮上限）只有一处口径；
//   - 阶段闸真的拦得住：必产块为空、更早阶段的块被抹掉、跨块归属不一致都判 block；
//   - 定点修正只改允许改的块，已确认对象不被覆盖；
//   - 修正请求只带问题对象，不是整份设计。

func TestADDesignStageOrderAndSpecs(t *testing.T) {
	if got := ADDesignStageOrder(); !reflect.DeepEqual(got, []string{"A", "B", "C", "D", "E", "F"}) {
		t.Fatalf("阶段顺序应固定为 A–F：%v", got)
	}
	for _, st := range ADDesignStageOrder() {
		spec, ok := ADDesignStageSpecOf(st)
		if !ok {
			t.Fatalf("阶段 %s 没有登记契约", st)
		}
		if spec.PromptVersion == "" || spec.InputSchema == "" || spec.OutputSchema == "" {
			t.Fatalf("阶段 %s 缺模板版本或 Schema：%+v", st, spec)
		}
		if st == ADDesignStageA && spec.NeedsModel {
			t.Fatal("A 阶段不调模型：它由确定性解析完成")
		}
		if st != ADDesignStageA && !spec.NeedsModel {
			t.Fatalf("阶段 %s 应由模型生成", st)
		}
	}
	if ADDesignMaxFixRounds != 2 {
		t.Fatalf("修正轮上限应为 2，实际 %d", ADDesignMaxFixRounds)
	}
	if _, ok := ADDesignNextStage(ADDesignStageF); ok {
		t.Fatal("F 之后没有下一阶段")
	}
	if got := ADDesignStagesFrom("C"); !reflect.DeepEqual(got, []string{"C", "D", "E", "F"}) {
		t.Fatalf("从 C 恢复应继续 C–F：%v", got)
	}
}

// A 阶段不调模型：这是本阶段验收里最硬的一条，用提示生成函数直接判。
func TestADDesignPromptSkipsStageA(t *testing.T) {
	if _, _, ok := ADDesignPrompt(ADStageInput{Stage: "A"}); ok {
		t.Fatal("A 阶段不应生成模型提示")
	}
	sys, user, ok := ADDesignPrompt(ADStageInput{Stage: "B", Base: ADContract{SchemaVersion: 2}})
	if !ok || sys == "" || user == "" {
		t.Fatal("B 阶段应生成提示")
	}
	if !strings.Contains(sys, ADStagePromptVersionB) && !strings.Contains(user, ADStagePromptVersionB) {
		t.Fatalf("提示里必须写出模板版本 %s", ADStagePromptVersionB)
	}
	if !strings.Contains(user, ADDesignSpecVersion) {
		t.Fatal("提示里必须写设计规范版本")
	}
}

func TestADDesignScopeValid(t *testing.T) {
	for _, s := range []string{"system", "revise", "pbc:fee"} {
		if !ADDesignScopeValid(s) {
			t.Fatalf("%q 应合法", s)
		}
	}
	for _, s := range []string{"", "pbc:", "fee", "system-x"} {
		if ADDesignScopeValid(s) {
			t.Fatalf("%q 应不合法", s)
		}
	}
}

// 阶段闸：B 的必产块为空、A 的需求被抹掉、PBC 没有上下文，都必须拦。
func TestValidateADDesignStageBlocks(t *testing.T) {
	base := ADContract{SchemaVersion: 2,
		Requirements: []ADRequirement{{ID: "REQ-001", Title: "提交完工申请"}},
	}
	issues := ValidateADDesignStage("B", base)
	codes := map[string]bool{}
	for _, i := range issues {
		codes[i.Code] = true
	}
	if !codes[CodeStageRequiredBlockEmpty] {
		t.Fatalf("B 阶段应报 STAGE_REQUIRED_BLOCK_EMPTY：%v", issues)
	}

	// 更早阶段的需求被抹掉：设计只能增量追加。
	issues = ValidateADDesignStage("B", ADContract{SchemaVersion: 2,
		Domains:         []ADDomain{{ID: "DOM-001", Name: "园区运维"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "验收", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "验收", SubdomainID: "SUB-001"}},
		PBCs:            []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "验收", ContextID: "CTX-001"}},
	})
	codes = map[string]bool{}
	for _, i := range issues {
		codes[i.Code] = true
	}
	if !codes[CodeStageCarriedBlockMissing] {
		t.Fatalf("需求被阶段 B 抹掉应报 STAGE_CARRIED_BLOCK_MISSING：%v", issues)
	}

	withBlocks := base
	withBlocks.Domains = []ADDomain{{ID: "DOM-001", Name: "园区运维"}}
	withBlocks.Subdomains = []ADSubdomain{{ID: "SUB-001", Name: "完工验收", Kind: "core"}}
	withBlocks.BoundedContexts = []ADBoundedContext{{ID: "CTX-001", Name: "验收", SubdomainID: "SUB-001"}}
	withBlocks.PBCs = []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}}
	issues = ValidateADDesignStage("B", withBlocks)
	byCode := map[string]DesignIssue{}
	for _, i := range issues {
		byCode[i.Code] = i
	}
	if _, ok := byCode[CodeSubdomainDomainMissing]; !ok {
		t.Fatalf("子域没归属领域应报 SUBDOMAIN_DOMAIN_MISSING：%v", issues)
	}
	if _, ok := byCode[CodePBCContextMissing]; !ok {
		t.Fatalf("PBC 没归属上下文应报 PBC_CONTEXT_MISSING：%v", issues)
	}
	if !strings.Contains(byCode[CodePBCContextMissing].Path, "pbcs[0]") {
		t.Fatalf("诊断必须定位到具体对象：%+v", byCode[CodePBCContextMissing])
	}
}

// 把技术组件当领域：这是确定性能判的最小一条，只给 warn 不阻断。
func TestValidateADDesignStageTechnicalComponentWarnOnly(t *testing.T) {
	c := ADContract{SchemaVersion: 2,
		Requirements:    []ADRequirement{{ID: "REQ-001"}},
		Domains:         []ADDomain{{ID: "DOM-001", Name: "园区运维"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "Redis 缓存", Kind: "supporting", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "缓存", SubdomainID: "SUB-001"}},
		PBCs:            []ADPBC{{ID: "PBC-001", Name: "缓存服务", Responsibility: "缓存", ContextID: "CTX-001"}},
	}
	issues := ValidateADDesignStage("B", c)
	found := false
	for _, i := range issues {
		if i.Code == CodeDomainTechnicalComponent {
			found = true
			if i.Severity != ADSeverityWarn {
				t.Fatalf("技术组件判定只给 warn：%+v", i)
			}
		}
	}
	if !found {
		t.Fatalf("应提示技术组件当领域：%v", issues)
	}
	for _, i := range BlockingDesignIssues(issues) {
		if i.Code == CodeDomainTechnicalComponent {
			t.Fatal("技术组件判定不应阻断")
		}
	}
}

// B 阶段必须为领域概念标注合法四色语义（#IL57G6）：缺色或非法枚举词均阻断并交修正轮补齐。
func TestValidateADDesignStageBRequiresConceptColors(t *testing.T) {
	c := ADContract{
		SchemaVersion:   2,
		Requirements:    []ADRequirement{{ID: "REQ-001"}},
		Domains:         []ADDomain{{ID: "DOM-001", Name: "园区运维"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "工单", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "工单上下文", SubdomainID: "SUB-001"}},
		PBCs:            []ADPBC{{ID: "PBC-001", Name: "维护与安全域", Responsibility: "工单与巡检", ContextID: "CTX-001"}},
		Concepts: []ADConcept{
			{ID: "CON-001", Name: "工单", Color: ADConceptMomentInterval, ContextID: "CTX-001"},
			{ID: "CON-002", Name: "巡检计划", Color: "", ContextID: "CTX-001"},
			{ID: "CON-003", Name: "设备", Color: "green", ContextID: "CTX-001"},
		},
	}
	issues := ValidateADDesignStage(ADDesignStageB, c)
	blocks := BlockingDesignIssues(issues)
	got := map[string]string{}
	for _, b := range blocks {
		got[b.Code] = b.Path
	}
	if got[CodeConceptColorMissing] != "concepts[1].color" {
		t.Fatalf("阶段 B 缺四色语义应阻断在 concepts[1].color，实际：%+v", blocks)
	}
	if got[CodeConceptColorUnknown] != "concepts[2].color" {
		t.Fatalf("阶段 B 非法四色词应升级为阻断在 concepts[2].color，实际：%+v", blocks)
	}
	// 全部补齐合法四色后，阶段 B 无阻断项。
	c.Concepts[1].Color = ADConceptMomentInterval
	c.Concepts[2].Color = ADConceptPartyPlaceThing
	if blocks := BlockingDesignIssues(ValidateADDesignStage(ADDesignStageB, c)); len(blocks) != 0 {
		t.Fatalf("合法四色不应阻断阶段 B：%+v", blocks)
	}
}

// C 阶段：命令/不变量/状态迁移必须回指规则，聚合必须有 PBC。
func TestValidateADDesignStageCRequiresRuleSources(t *testing.T) {
	c := ADContract{SchemaVersion: 2,
		Requirements: []ADRequirement{{ID: "REQ-001"}},
		PBCs:         []ADPBC{{ID: "PBC-001", Responsibility: "验收"}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单",
			Entities:     []ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
			Invariants:   []ADInvariant{{ID: "INV-001", Statement: "只能验收一次"}},
			StateMachine: []ADStateTransition{{ID: "ST-001", From: "待验收", To: "已验收"}},
		}},
	}
	issues := ValidateADDesignStage("C", c)
	codes := map[string]bool{}
	for _, i := range issues {
		codes[i.Code] = true
	}
	for _, want := range []string{CodeAggregatePBCMissing, CodeInvariantRuleEmpty, CodeStateTransitionRuleEmpty} {
		if !codes[want] {
			t.Fatalf("C 阶段应报 %s：%v", want, issues)
		}
	}
}

// D 阶段：接口必须有方向，表的 PBC 必须与聚合一致。
func TestValidateADDesignStageD(t *testing.T) {
	c := ADContract{SchemaVersion: 2,
		Requirements:    []ADRequirement{{ID: "REQ-001"}},
		PBCs:            []ADPBC{{ID: "PBC-001", Responsibility: "A"}, {ID: "PBC-002", Responsibility: "B"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001"}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
		}},
		APIs:   []ADAPI{{ID: "API-01", Method: "POST", Path: "/acceptances"}},
		Tables: []ADTable{{ID: "TBL-01", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-002"}},
	}
	issues := ValidateADDesignStage("D", c)
	codes := map[string]bool{}
	for _, i := range issues {
		codes[i.Code] = true
	}
	if !codes[CodeAPIDirectionMissing] {
		t.Fatalf("接口没有方向应报 API_DIRECTION_MISSING：%v", issues)
	}
	if !codes[CodeTablePBCMismatch] {
		t.Fatalf("表与聚合不同域应报 TABLE_PBC_MISMATCH：%v", issues)
	}
}

// D 阶段：同 PBC 关联物理表存在 <目标表>_id 外键列时必须登记外键约束与关系基数（#IL57G6）。
func TestValidateADDesignStageDRequiresTableFKs(t *testing.T) {
	c := ADContract{
		SchemaVersion: 2,
		Requirements:  []ADRequirement{{ID: "REQ-001"}},
		PBCs:          []ADPBC{{ID: "PBC-001", Name: "维护与安全域", Responsibility: "工单", ContextID: "CTX-001"}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "巡检与隐患", Root: "巡检计划", PBCID: "PBC-001",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "巡检计划"}},
		}},
		Components: []ADComponent{{ID: "CMP-001", Name: "维护服务", OwnerPBCID: "PBC-001"}},
		APIs:       []ADAPI{{ID: "API-01", Method: "POST", Path: "/api/v1/hazards", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Response: "id"}},
		APISpecs:   []ADAPISpec{{ID: "ASPC-01", APIID: "POST /api/v1/hazards", Direction: ADAPIDirectionNorthSouth, OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001"}},
		Tables: []ADTable{
			{
				ID: "TBL-01", Name: "inspection_plan", AggregateID: "AGG-001", PBCID: "PBC-001",
				Columns:     []ADColumn{{ID: "COL-01", Name: "id", Type: "uuid", PrimaryKey: true}},
				Constraints: []ADConstraint{{ID: "CONS-01", Name: "pk_inspection_plan", Kind: "primary", Columns: []string{"id"}}},
			},
			{
				ID: "TBL-02", Name: "hazard", AggregateID: "AGG-001", PBCID: "PBC-001",
				Columns: []ADColumn{
					{ID: "COL-02", Name: "id", Type: "uuid", PrimaryKey: true},
					{ID: "COL-03", Name: "inspection_plan_id", Type: "uuid"},
				},
				Constraints: []ADConstraint{{ID: "CONS-02", Name: "pk_hazard", Kind: "primary", Columns: []string{"id"}}},
			},
		},
	}
	blocks := BlockingDesignIssues(ValidateADDesignStage(ADDesignStageD, c))
	foundMissing := false
	for _, b := range blocks {
		if b.Code == CodeTableFKMissing && b.Path == "tables[1].constraints" {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("含同 PBC 关联列 inspection_plan_id 却无外键约束应报 TABLE_FK_MISSING：%+v", blocks)
	}
	// 补上缺 cardinality 的外键约束：仍应拦截。
	c.Tables[1].Constraints = append(c.Tables[1].Constraints, ADConstraint{
		ID: "CONS-03", Name: "fk_hazard__inspection_plan", Kind: "foreign_key",
		Columns: []string{"inspection_plan_id"}, RefTable: "inspection_plan", RefColumns: []string{"id"},
	})
	blocks = BlockingDesignIssues(ValidateADDesignStage(ADDesignStageD, c))
	foundIncomplete := false
	for _, b := range blocks {
		if b.Code == CodeTableFKMissing && b.Path == "tables[1].constraints[1]" {
			foundIncomplete = true
		}
	}
	if !foundIncomplete {
		t.Fatalf("外键约束缺少 cardinality 应报 TABLE_FK_MISSING：%+v", blocks)
	}
	// 补齐 cardinality=N:1 后无 TABLE_FK_MISSING。
	c.Tables[1].Constraints[1].Cardinality = "N:1"
	for _, b := range BlockingDesignIssues(ValidateADDesignStage(ADDesignStageD, c)) {
		if b.Code == CodeTableFKMissing {
			t.Fatalf("完整外键与基数不应再报 TABLE_FK_MISSING：%+v", b)
		}
	}
}

// E 阶段：没有覆盖的需求必须拦。
func TestValidateADDesignStageEUncovered(t *testing.T) {
	c := ADContract{SchemaVersion: 2,
		Requirements: []ADRequirement{{ID: "REQ-001"}, {ID: "REQ-002"}},
		PBCs:         []ADPBC{{ID: "PBC-001", Responsibility: "x"}},
		Aggregates:   []ADAggregate{{ID: "AGG-001", Name: "a", Root: "a", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "a"}}}},
		Tables:       []ADTable{{ID: "TBL-01", Name: "t", AggregateID: "AGG-001", PBCID: "PBC-001"}},
		UseCases:     []ADUseCase{{ID: "UC-01", Name: "验收", RequirementIDs: []string{"REQ-001"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT-01", Name: "验收通过", UseCaseID: "UC-01",
			RequirementIDs: []string{"REQ-001"}}},
	}
	issues := ValidateADDesignStage("E", c)
	found := false
	for _, i := range issues {
		if i.Code == CodeRequirementUncovered && strings.Contains(i.Text, "REQ-002") {
			found = true
		}
	}
	if !found {
		t.Fatalf("REQ-002 没有覆盖应被拦：%v", issues)
	}
	for _, i := range issues {
		if i.Code == CodeRequirementUncovered && strings.Contains(i.Text, "REQ-001") {
			t.Fatal("REQ-001 已被用例与断言覆盖，不应报")
		}
	}
}

// 合并只认本阶段允许写的块：模型顺手写了别的阶段，一律不认。
func TestMergeADDesignStageOnlyAllowedBlocks(t *testing.T) {
	base := ADContract{SchemaVersion: 2,
		Requirements: []ADRequirement{{ID: "REQ-001", Title: "提交完工申请"}},
		PBCs:         []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "验收"}},
	}
	patch := ADContract{
		Requirements: []ADRequirement{{ID: "REQ-009", Title: "模型自己编的需求"}},
		Aggregates: []ADAggregate{{ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}}}},
	}
	out := MergeADDesignStage(base, patch, ADDesignStageAllowedBlocks("C"))
	if len(out.Requirements) != 1 || out.Requirements[0].ID != "REQ-001" {
		t.Fatalf("C 阶段不允许改需求：%+v", out.Requirements)
	}
	if len(out.Aggregates) != 1 {
		t.Fatalf("C 阶段应接受聚合：%+v", out.Aggregates)
	}

	patchReq := ADContract{Requirements: []ADRequirement{{ID: "REQ-009"}}}
	out = MergeADDesignStage(base, patchReq, ADDesignStageAllowedBlocks("B"))
	if len(out.Requirements) != 1 || out.Requirements[0].ID != "REQ-001" {
		t.Fatalf("任何生成阶段都不改写业务事实：%+v", out.Requirements)
	}
}

// 已确认对象不被覆盖：这是「保护人工决策」在本阶段的落点。
func TestMergeADDesignStageProtectsConfirmed(t *testing.T) {
	base := ADContract{SchemaVersion: 2,
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "验收", Responsibility: "人工确认过的职责",
				ADMeta: ADMeta{DecisionStatus: ADDecisionConfirmed}},
			{ID: "PBC-002", Name: "结算", Responsibility: "旧职责"},
		},
	}
	patch := ADContract{PBCs: []ADPBC{
		{ID: "PBC-001", Name: "验收", Responsibility: "模型想改的职责"},
		// 模型没写 PBC-002：已确认对象之外的删除是允许的（这里 PBC-002 会被删掉）。
	}}
	out := MergeADDesignStage(base, patch, ADDesignStageAllowedBlocks("B"))
	if len(out.PBCs) != 1 || out.PBCs[0].Responsibility != "人工确认过的职责" {
		t.Fatalf("已确认对象不得被模型覆盖：%+v", out.PBCs)
	}

	// base 里有、patch 里没写的已确认对象要补回去：删已确认对象需要人工动作。
	base.PBCs[1].DecisionStatus = ADDecisionConfirmed
	out = MergeADDesignStage(base, patch, ADDesignStageAllowedBlocks("B"))
	if len(out.PBCs) != 2 {
		t.Fatalf("已确认对象不能被模型删掉：%+v", out.PBCs)
	}
}

// 修正请求只带问题对象，不是整份设计。
func TestCorrectionRequestCarriesOnlyTargets(t *testing.T) {
	c := ADContract{SchemaVersion: 2,
		Requirements: []ADRequirement{{ID: "REQ-001"}, {ID: "REQ-002"}, {ID: "REQ-003"}},
		PBCs:         []ADPBC{{ID: "PBC-001", Name: "验收"}, {ID: "PBC-002", Name: "结算"}},
	}
	issues := []DesignIssue{{
		Code: CodePBCContextMissing, Path: "pbcs[1]", Severity: ADSeverityBlock,
		Text: "PBC 没有归属上下文", Refs: []string{"PBC-002"},
	}}
	req := BuildADStageCorrectionRequest("run-1", "B", 1, c, issues)
	if !reflect.DeepEqual(req.Targets, []string{"PBC-002"}) {
		t.Fatalf("目标只应包含 issue 指向的对象：%v", req.Targets)
	}
	var picked ADContract
	if err := json.Unmarshal(req.Objects, &picked); err != nil {
		t.Fatal(err)
	}
	if len(picked.PBCs) != 1 || picked.PBCs[0].ID != "PBC-002" {
		t.Fatalf("请求正文只应带目标对象：%+v", picked.PBCs)
	}
	if len(picked.Requirements) != 0 {
		t.Fatalf("没被指出的需求不应出现在修正请求里：%+v", picked.Requirements)
	}
	if !reflect.DeepEqual(req.AllowedBlocks, ADDesignStageAllowedBlocks("B")) {
		t.Fatalf("修正请求必须写明允许改的块：%v", req.AllowedBlocks)
	}
}

// 路径到对象的解析：聚合下的子对象也要定位得到。
func TestADObjectIDAtPathNested(t *testing.T) {
	c := ADContract{SchemaVersion: 2, Aggregates: []ADAggregate{{
		ID: "AGG-001", Name: "验收单", Root: "验收单",
		Commands: []ADCommand{{ID: "CMD-01", Name: "提交"}, {ID: "CMD-02", Name: "验收"}},
	}}}
	if got := ADObjectIDAtPath(c, "aggregates[0].commands[1]"); got != "CMD-02" {
		t.Fatalf("应解析到 CMD-02，实际 %q", got)
	}
	if got := ADObjectIDAtPath(c, "aggregates[9]"); got != "" {
		t.Fatalf("越界路径应返回空，实际 %q", got)
	}
}

func TestADBRDDigest(t *testing.T) {
	a := ADBRDDigest("# 需求\n- 提交完工申请")
	b := ADBRDDigest("# 需求\n- 提交完工申请")
	if a != b || !strings.HasPrefix(a, "sha256:") {
		t.Fatalf("摘要应稳定且带 sha256 前缀：%q %q", a, b)
	}
	if a == ADBRDDigest("# 需求\n- 提交完工申请。") {
		t.Fatal("正文改一个字摘要就要变")
	}
}

// TestValidateADDesignStageDBackendSystemMustBeEastWest 验证南北向仅限端/角色访问服务，
// 主数据同步等外部后端系统集成必须归属东西向（#IL58CT）。
func TestValidateADDesignStageDBackendSystemMustBeEastWest(t *testing.T) {
	makeBase := func(apiDir string, consumer string, path, name string) ADContract {
		c := cleanDesign()
		c.Actors = append(c.Actors,
			ADActor{ID: "ACT-010", Name: "边缘采集网关", Kind: "system"},
			ADActor{ID: "ACT-011", Name: "SAP PM 主数据系统", Kind: "system"},
			ADActor{ID: "ACT-012", Name: "管理工作台", Kind: "system"},
		)
		c.APIs = []ADAPI{{
			ID: "API-001", Name: name, Method: "POST", Path: path,
			Direction: apiDir, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001",
			Request: "载荷", Response: "结果", Consumers: []string{consumer},
		}}
		c.APISpecs = []ADAPISpec{{
			ID: "ASPC-001", APIID: "POST " + path, Direction: apiDir,
			OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{consumer},
		}}
		return c
	}
	hasMismatch := func(issues []DesignIssue) bool {
		for _, is := range issues {
			if is.Code == CodeAPIDirectionMismatch {
				return true
			}
		}
		return false
	}

	// 1. SAP 主数据同步标 north_south 必须阻断；改标 east_west 通过。
	if !hasMismatch(ValidateADDesignStage(ADDesignStageD, makeBase(ADAPIDirectionNorthSouth, "ACT-011", "/api/v1/devices/sync", "同步设备主数据"))) {
		t.Fatal("SAP 主数据同步标为 north_south 应报 API_DIRECTION_MISMATCH")
	}
	if hasMismatch(ValidateADDesignStage(ADDesignStageD, makeBase(ADAPIDirectionEastWest, "ACT-011", "/api/v1/devices/sync", "同步设备主数据"))) {
		t.Fatal("SAP 主数据同步标为 east_west 不应报方向错配")
	}

	// 2. 边缘采集网关上报标 north_south 必须阻断；改标 east_west 通过。
	if !hasMismatch(ValidateADDesignStage(ADDesignStageD, makeBase(ADAPIDirectionNorthSouth, "ACT-010", "/api/v1/telemetry", "上报遥测数据"))) {
		t.Fatal("边缘采集网关上报标为 north_south 应报 API_DIRECTION_MISMATCH")
	}
	if hasMismatch(ValidateADDesignStage(ADDesignStageD, makeBase(ADAPIDirectionEastWest, "ACT-010", "/api/v1/telemetry", "上报遥测数据"))) {
		t.Fatal("边缘采集网关上报标为 east_west 不应报方向错配")
	}

	// 3. 用户端「管理工作台」标 north_south 通过；误标 east_west 必须阻断。
	if hasMismatch(ValidateADDesignStage(ADDesignStageD, makeBase(ADAPIDirectionNorthSouth, "ACT-012", "/api/v1/spaces", "维护空间台账"))) {
		t.Fatal("管理工作台标为 north_south 不应报方向错配")
	}
	if !hasMismatch(ValidateADDesignStage(ADDesignStageD, makeBase(ADAPIDirectionEastWest, "ACT-012", "/api/v1/spaces", "维护空间台账"))) {
		t.Fatal("管理工作台误标为 east_west 应报 API_DIRECTION_MISMATCH")
	}
}

// TestValidateADDesignStageDNorthSouthCoverage 验证多聚合 PBC 必须产出足够的南北向接口（#IL5BHL）。
func TestValidateADDesignStageDNorthSouthCoverage(t *testing.T) {
	c := cleanDesign()
	c.Aggregates = append(c.Aggregates,
		ADAggregate{ID: "AGG-002", Name: "设备资产", Root: "设备", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-002", Name: "设备"}}},
		ADAggregate{ID: "AGG-003", Name: "物模型", Root: "物模型", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-003", Name: "物模型"}}},
		ADAggregate{ID: "AGG-004", Name: "运行告警", Root: "告警", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-004", Name: "告警"}}},
	)
	hasLow := func(issues []DesignIssue) bool {
		for _, is := range issues {
			if is.Code == CodeAPINorthSouthCoverageLow {
				return true
			}
		}
		return false
	}
	if !hasLow(ValidateADDesignStage(ADDesignStageD, c)) {
		t.Fatal("4 个聚合仅 1 条南北向接口应报 API_NORTH_SOUTH_COVERAGE_LOW")
	}
	// 补齐至 3 条 north_south（4 聚合下限为 3）后通过。
	c.APIs = append(c.APIs,
		ADAPI{ID: "API-002", Name: "建档设备", Method: "POST", Path: "/api/v1/devices", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Request: "设备信息", Response: "设备ID", Consumers: []string{"ACT-001"}},
		ADAPI{ID: "API-003", Name: "查询运行告警", Method: "GET", Path: "/api/v1/alarms", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Request: "筛选条件", Response: "告警列表", Consumers: []string{"ACT-001"}},
	)
	c.APISpecs = append(c.APISpecs,
		ADAPISpec{ID: "ASPC-002", APIID: "POST /api/v1/devices", Direction: ADAPIDirectionNorthSouth, OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"ACT-001"}},
		ADAPISpec{ID: "ASPC-003", APIID: "GET /api/v1/alarms", Direction: ADAPIDirectionNorthSouth, OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"ACT-001"}},
	)
	if hasLow(ValidateADDesignStage(ADDesignStageD, c)) {
		t.Fatal("4 个聚合具备 3 条南北向接口不应再报覆盖不足")
	}
}
