package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func ginCodeBaseContract(nPBC, compsPerPBC int) ADContract {
	c := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements:  []ADRequirement{{ID: "REQ-001", Title: "提交验收"}},
		Actors:        []ADActor{{ID: "ACT-001", Name: "承包商", Kind: "person"}},
		BusinessRules: []ADBusinessRule{{ID: "RUL-001", Statement: "规则"}},
		Domains:       []ADDomain{{ID: "DOM-001", Name: "工程交付"}},
		Subdomains:    []ADSubdomain{{ID: "SUB-001", Name: "验收", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{
			{ID: "CTX-001", Name: "验收上下文", SubdomainID: "SUB-001"},
		},
		Concepts: []ADConcept{
			{ID: "CON-001", Name: "验收单", Color: ADConceptMomentInterval, DomainID: "DOM-001", ContextID: "CTX-001"},
		},
		APIs: []ADAPI{
			{ID: "API-001", Method: "POST", Path: "/api/v1/acceptances", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Request: "id", Response: "ok"},
		},
		APISpecs: []ADAPISpec{
			{ID: "ASPC-001", APIID: "POST /api/v1/acceptances", Direction: ADAPIDirectionNorthSouth, OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001"},
		},
		Events: []ADEvent{
			{ID: "EVT-001", Topic: "acceptance.submitted", Direction: "pub", ProducerPBCID: "PBC-001"},
		},
		EventSpecs: []ADEventSpec{
			{ID: "ESPC-001", Topic: "acceptance.submitted", Direction: "pub", ProducerPBCID: "PBC-001", OwnerComponentID: "CMP-001"},
		},
		SystemSequences: []ADSystemSequence{
			{ID: "SSEQ-001", Name: "主流程", Messages: []ADSequenceMessage{{ID: "MSG-001", From: "ACT-001", To: "CMP-001", Kind: "sync", Ref: "POST /api/v1/acceptances"}}},
		},
		UseCases: []ADUseCase{{ID: "UC-001", Name: "提交", RequirementIDs: []string{"REQ-001"}}},
	}
	if nPBC > 1 {
		c.APIs = append(c.APIs, ADAPI{
			ID: "API-002", Method: "GET", Path: "/api/v1/internal/status", Direction: ADAPIDirectionEastWest,
			ProviderPBCID: "PBC-002", ProviderComponentID: fmt.Sprintf("CMP-%03d", compsPerPBC+1),
			Consumers: []string{"PBC-001"}, Request: "id", Response: "status",
		})
		c.APISpecs = append(c.APISpecs, ADAPISpec{
			ID: "ASPC-002", APIID: "GET /api/v1/internal/status", Direction: ADAPIDirectionEastWest,
			OwnerPBCID: "PBC-002", OwnerComponentID: fmt.Sprintf("CMP-%03d", compsPerPBC+1), ConsumerPBCIDs: []string{"PBC-001"},
		})
	}
	compSeq := 0
	for i := 1; i <= nPBC; i++ {
		pid := fmt.Sprintf("PBC-%03d", i)
		aid := fmt.Sprintf("AGG-%03d", i)
		tid := fmt.Sprintf("TBL-%03d", i)
		did := fmt.Sprintf("DST-%03d", i)
		depID := fmt.Sprintf("DEP-%03d", i)
		c.PBCs = append(c.PBCs, ADPBC{ID: pid, Name: fmt.Sprintf("能力%d", i), Responsibility: "独立业务能力", ContextID: "CTX-001"})
		c.Aggregates = append(c.Aggregates, ADAggregate{
			ID: aid, Name: fmt.Sprintf("聚合%d", i), Root: fmt.Sprintf("实体%d", i), PBCID: pid,
			Entities:   []ADAggregateEntity{{ID: fmt.Sprintf("ENT-%03d", i), Name: fmt.Sprintf("实体%d", i)}},
			Invariants: []ADInvariant{{ID: fmt.Sprintf("INV-%03d", i), Statement: "规则", RuleIDs: []string{"RUL-001"}}},
		})
		c.Tables = append(c.Tables, ADTable{ID: tid, Name: fmt.Sprintf("tbl_%d", i), AggregateID: aid, PBCID: pid})
		c.Datastores = append(c.Datastores, ADDatastore{ID: did, Name: fmt.Sprintf("db_%d", i), Kind: "postgres", OwnerPBCID: pid})
		compIDs := []string{}
		for j := 1; j <= compsPerPBC; j++ {
			compSeq++
			cid := fmt.Sprintf("CMP-%03d", compSeq)
			c.Components = append(c.Components, ADComponent{ID: cid, Name: fmt.Sprintf("服务%d", compSeq), Type: "service", OwnerPBCID: pid})
			compIDs = append(compIDs, cid)
		}
		c.Deployments = append(c.Deployments, ADDeployment{ID: depID, Name: fmt.Sprintf("部署%d", i), Kind: ADDeploymentService, PBCID: pid, ComponentIDs: compIDs})
	}
	return c
}

func TestGinCodeDeriveAndValidatePass(t *testing.T) {
	c := ginCodeBaseContract(2, 2)
	// 追加非交付组件（前端/中间件）与独立异步作业：前端不计入组件数，异步作业计入。
	c.Components = append(c.Components,
		ADComponent{ID: "CMP-090", Name: "Web门户", Type: "frontend", OwnerPBCID: "PBC-001"},
		ADComponent{ID: "CMP-091", Name: "定时结算作业", Type: "job", OwnerPBCID: "PBC-001"},
	)
	prof := DeriveGinCodeProfile(c, GinCodeEBC{ID: "EBC-001", Name: "GinSpace", Value: "园区一体化运维"})
	if prof.Counts.PBCs != 2 {
		t.Fatalf("PBC 计数应为 2，实际 %d", prof.Counts.PBCs)
	}
	if prof.Counts.ComponentsByPBC["PBC-001"] != 3 || prof.Counts.ComponentsByPBC["PBC-002"] != 2 {
		t.Fatalf("独立交付组件计数应排除 frontend 并计入 job：%v", prof.Counts.ComponentsByPBC)
	}
	res := ValidateGinCodeProfile(c, prof)
	if res.Status != "pass" || len(res.Issues) != 0 {
		t.Fatalf("期望 pass，实际 status=%s issues=%+v", res.Status, res.Issues)
	}
}

func TestGinCodeAllCodesHaveNegativeCases(t *testing.T) {
	c1 := ginCodeBaseContract(1, 1)
	p1 := DeriveGinCodeProfile(c1, GinCodeEBC{ID: "EBC-001", Name: "验收", Value: "完工验收"})

	// 1. profile version / scope / ebc / limits
	pBadVer := p1
	pBadVer.SchemaVersion = "v0"
	pBadScope := p1
	pBadScope.Scope = "other"
	pEnt := p1
	pEnt.Scope = GinCodeScopeEnterprise
	pNoEBC := p1
	pNoEBC.EBC = GinCodeEBC{}
	pMultiEBC := p1
	pMultiEBC.EBCs = []GinCodeEBC{{ID: "EBC-001"}, {ID: "EBC-002"}}
	pMutLimit := p1
	pMutLimit.Limits.MaxPBCsPerProject = 8

	// 2. PBC 5 review & 6 block
	c5 := ginCodeBaseContract(5, 1)
	p5 := DeriveGinCodeProfile(c5, GinCodeEBC{ID: "EBC-001", Name: "P5", Value: "5 PBC"})
	c6 := ginCodeBaseContract(6, 1)
	p6 := DeriveGinCodeProfile(c6, GinCodeEBC{ID: "EBC-001", Name: "P6", Value: "6 PBC"})

	// 3. Component ownership & counts (0, 5, 6, 10, missing owner, unknown owner)
	cNoOwner := ginCodeBaseContract(1, 1)
	cNoOwner.Components[0].OwnerPBCID = ""
	cUnkOwner := ginCodeBaseContract(1, 1)
	cUnkOwner.Components[0].OwnerPBCID = "PBC-999"
	cZeroComp := ginCodeBaseContract(1, 0)
	cFiveComp := ginCodeBaseContract(1, 5)
	pFiveComp := DeriveGinCodeProfile(cFiveComp, GinCodeEBC{ID: "EBC-001", Name: "C5", Value: "5 comp"})
	cSixComp := ginCodeBaseContract(1, 6)
	pSixComp := DeriveGinCodeProfile(cSixComp, GinCodeEBC{ID: "EBC-001", Name: "C6", Value: "6 comp"})
	cTenComp := ginCodeBaseContract(1, 10)
	pTenComp := DeriveGinCodeProfile(cTenComp, GinCodeEBC{ID: "EBC-001", Name: "C10", Value: "10 comp"})

	// 4. Count mismatch / Dimension missing / Dimension unbacked / pbcCheck missing & incomplete
	pCountMismatch := p1
	pCountMismatch.Counts.PBCs = 3
	pDimMissing := p1
	pDimMissing.Dimensions = map[string]bool{"G": true, "i": true, "n": true, "C": true, "o": true, "d": true, "e": false}

	cNoEvents := ginCodeBaseContract(2, 1)
	cNoEvents.Events = nil
	cNoEvents.EventSpecs = nil
	pUnbacked := DeriveGinCodeProfile(cNoEvents, GinCodeEBC{ID: "EBC-001", Name: "Unbacked", Value: "no events"})
	pUnbacked.Dimensions["e"] = true // 伪造声明 e=true，契约实际无事件

	pCheckMissing := p1
	pCheckMissing.PBCChecks = nil
	pCheckIncomplete := p1
	pCheckIncomplete.PBCChecks = []GinCodePBCCheck{{PBCID: "PBC-001", ComponentCount: 1, Level: "review", Rationale: ""}}

	assertNegativeCases(t, []negCase{
		{name: "profile版本错误", code: CodeGinCodeProfileVersion, path: "schemaVersion", issues: ValidateGinCodeProfile(c1, pBadVer).Issues},
		{name: "scope非法", code: CodeGinCodeScopeInvalid, path: "scope", issues: ValidateGinCodeProfile(c1, pBadScope).Issues},
		{name: "enterprise多EBC阻断", code: CodeGinCodeScopeUnsupported, path: "scope", issues: ValidateGinCodeProfile(c1, pEnt).Issues},
		{name: "缺EBC标识", code: CodeEBCIdentityMissing, path: "ebc", issues: ValidateGinCodeProfile(c1, pNoEBC).Issues},
		{name: "声明多个EBC", code: CodeEBCProjectMultiple, path: "ebcs", issues: ValidateGinCodeProfile(c1, pMultiEBC).Issues},
		{name: "篡改上限", code: CodeGinCodeLimitMutated, path: "limits.maxPbcsPerProject", issues: ValidateGinCodeProfile(c1, pMutLimit).Issues},
		{name: "5个PBC触发复核", code: CodePBCLimitReview, path: "pbcs", issues: ValidateGinCodeProfile(c5, p5).Issues},
		{name: "6个PBC阻断", code: CodePBCLimitExceeded, path: "pbcs", issues: ValidateGinCodeProfile(c6, p6).Issues},
		{name: "组件缺owner", code: CodeComponentOwnerMissing, path: "components[0].ownerPbcId", issues: ValidateGinCodeProfile(cNoOwner, p1).Issues},
		{name: "组件owner不存在", code: CodeComponentOwnerUnknown, path: "components[0].ownerPbcId", issues: ValidateGinCodeProfile(cUnkOwner, p1).Issues},
		{name: "PBC无交付组件", code: CodePBCComponentEmpty, path: "components[ownerPbcId=PBC-001]", issues: ValidateGinCodeProfile(cZeroComp, p1).Issues},
		{name: "5个组件复核", code: CodeComponentCountReview, path: "components[ownerPbcId=PBC-001]", issues: ValidateGinCodeProfile(cFiveComp, pFiveComp).Issues},
		{name: "6个组件确认", code: CodeComponentCountConfirm, path: "components[ownerPbcId=PBC-001]", issues: ValidateGinCodeProfile(cSixComp, pSixComp).Issues},
		{name: "10个组件阻断", code: CodeComponentLimitExceeded, path: "components[ownerPbcId=PBC-001]", issues: ValidateGinCodeProfile(cTenComp, pTenComp).Issues},
		{name: "计数不匹配", code: CodeGinCodeCountMismatch, path: "counts.pbcs", issues: ValidateGinCodeProfile(c1, pCountMismatch).Issues},
		{name: "七维声明缺失", code: CodeGinCodeDimensionMissing, path: "dimensions", issues: ValidateGinCodeProfile(c1, pDimMissing).Issues},
		{name: "七维声明与契约不符", code: CodeGinCodeDimensionUnbacked, path: "dimensions.e", issues: ValidateGinCodeProfile(cNoEvents, pUnbacked).Issues},
		{name: "缺少PBC检查项", code: CodeGinCodePBCCheckMissing, path: "pbcChecks", issues: ValidateGinCodeProfile(c1, pCheckMissing).Issues},
		{name: "PBC检查项不完整", code: CodeGinCodePBCCheckIncomplete, path: "pbcChecks[PBC-001].rationale", issues: ValidateGinCodeProfile(c1, pCheckIncomplete).Issues},
	})

	// 统一门禁语义：5 PBC (confirm) 不拦 confirm/authorize/codegen；6 PBC (block) 拦三道闸。
	g5 := ValidateADDesignForGate(ADGateConfirm, "", c5, nil, false)
	if len(GateBlockingIssues(ADGateConfirm, g5)) != 0 {
		t.Fatalf("5 PBC 为 confirm 复核，不应阻断确认闸：%+v", GateBlockingIssues(ADGateConfirm, g5))
	}
	g6 := ValidateADDesignForGate(ADGateConfirm, "", c6, nil, false)
	if len(GateBlockingIssues(ADGateConfirm, g6)) == 0 {
		t.Fatalf("6 PBC 必须阻断确认闸：%+v", g6)
	}
}

func TestStageDFrontLoadsAPIErrorMeaningConflictAndSplitPrompt(t *testing.T) {
	c := ginCodeBaseContract(1, 1)
	c.APIs = append(c.APIs, ADAPI{
		ID: "API-002", Method: "POST", Path: "/api/v1/hazards/close", Direction: ADAPIDirectionNorthSouth,
		ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Request: "id", Response: "ok",
		Errors: []ADApiError{{Code: "E_ROLE_CONFLICT", Meaning: "验收人不得为整改人"}},
	})
	c.APIs[0].Errors = []ADApiError{{Code: "E_ROLE_CONFLICT", Meaning: "验收人不得为执行人"}}
	c.APISpecs = append(c.APISpecs, ADAPISpec{
		ID: "ASPC-002", APIID: "POST /api/v1/hazards/close", Direction: ADAPIDirectionNorthSouth,
		OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001",
	})
	issues := ValidateADDesignStage(ADDesignStageD, c)
	found := false
	for _, is := range BlockingDesignIssues(issues) {
		if is.Code == CodeAPIErrorMeaningConflict {
			found = true
		}
	}
	if !found {
		t.Fatalf("Stage D 应前置拦截 API_ERROR_MEANING_CONFLICT，实际阻断：%+v", BlockingDesignIssues(issues))
	}

	// 验证 D1 / D2 提示词拆解与大规模快照裁剪。
	sysD1, userD1, ok := ADDesignPrompt(ADStageInput{Stage: ADDesignStageD, SubStage: ADDesignStageD1, Base: c})
	if !ok || !strings.Contains(userD1, "D1") || !strings.Contains(sysD1, "tables") || strings.Contains(userD1, `"apiSpecs"`) {
		t.Fatalf("D1 提示词应只包含 D1 允许块，不含 D2 块")
	}
	sysD2, userD2, ok := ADDesignPrompt(ADStageInput{Stage: ADDesignStageD, SubStage: ADDesignStageD2, Base: c})
	if !ok || !strings.Contains(userD2, "D2") || !strings.Contains(sysD2, "API_ERROR_MEANING_CONFLICT") {
		t.Fatalf("D2 提示词应包含 D2 任务与错误码唯一含义要求")
	}
	if sub := ADDesignStageDSubStageForIssues(issues); sub != ADDesignStageD2 {
		t.Fatalf("纯接口错误应路由至 D2 修正轮，实际 %q", sub)
	}
}

func TestBRDTemplateHighNoiseWarning(t *testing.T) {
	// 构造含 7 条同名冲突需求的非模板文档，触发 BRD_TEMPLATE_NOISE_HIGH。
	md := "# 非模板需求\n\n## 业务角色\n- 管理员：管理\n\n## 业务需求\n" +
		"- 维度：说明1\n- 维度：说明2\n- 维度：说明3\n- 维度：说明4\n- 维度：说明5\n- 维度：说明6\n- 维度：说明7\n\n" +
		"## 业务场景\n- 管理员提交申请\n"
	rep := AnalyzeBRDTemplate(md, BRDParseOptions{File: "raw.md"})
	assertNegativeCases(t, []negCase{{
		name: "非模板文档高噪声抽提提醒", code: CodeBRDTemplateNoiseHigh, path: "document", issues: rep.Issues,
	}})
	if !strings.Contains(rep.Summary, "高噪声") {
		t.Fatalf("摘要应提示高噪声抽提：%s", rep.Summary)
	}

	// P2-4：大型规范模板文档（45 条需求中仅 6 条前缀重名，占比 13.3% < 15%）不应误报 BRD_TEMPLATE_NOISE_HIGH。
	var large strings.Builder
	large.WriteString("# 大型规范需求\n\n## 业务角色\n- 管理员：管理\n\n## 业务需求\n")
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&large, "- 权限校验：子模块%d操作权限控制规则\n", i)
	}
	for i := 7; i <= 45; i++ {
		fmt.Fprintf(&large, "- 独立需求%02d：独立描述内容%d\n", i, i)
	}
	large.WriteString("\n## 业务场景\n- 管理员执行业务操作\n")
	largeRep := AnalyzeBRDTemplate(large.String(), BRDParseOptions{File: "large-template.md"})
	for _, is := range largeRep.Issues {
		if is.Code == CodeBRDTemplateNoiseHigh {
			t.Fatalf("大型模板化 BRD（冲突占比 < 15%%）不应误报 BRD_TEMPLATE_NOISE_HIGH：%+v", is)
		}
	}
}

func TestStageDCorrectionPromptPreservesBlocksAndCorrectionPayload(t *testing.T) {
	c := ginCodeBaseContract(2, 1)
	c.OpenQuestions = []ADOpenQuestion{{ID: "OQ-001", Question: "是否允许跨租户查询"}}
	c.Scenarios = []ADScenario{{
		ID: "SCN-001", Name: "主流程", Goal: "完成验收提交与复核", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"},
	}}
	c.Aggregates[0].StateMachine = []ADStateTransition{{ID: "ST-001", From: "draft", To: "submitted", Event: "submit", RuleID: "RUL-001"}}

	// P0-1：D1 定点修正轮快照必须保留既有 D1 块（components/tables/datastores/deployments），不得裁空。
	_, userD1Fix, ok := ADDesignPrompt(ADStageInput{
		Stage: ADDesignStageD, SubStage: ADDesignStageD1, Attempt: 1, Base: c,
		Issues: []DesignIssue{{Code: CodeTableFKMissing, Path: "tables[0].constraints", Severity: ADSeverityBlock, Text: "缺外键", Refs: []string{"TBL-001"}}},
	})
	if !ok {
		t.Fatal("D1 修正提示词生成失败")
	}
	for _, want := range []string{"CMP-001", "TBL-001", "TBL-002", "DST-001", "DEP-001"} {
		if !strings.Contains(userD1Fix, want) {
			t.Fatalf("D1 修正轮快照丢失既有对象 %s", want)
		}
	}

	// P0-1：D2 定点修正轮快照必须保留既有 D2 块（apis/events/systemSequences），不得裁空。
	_, userD2Fix, ok := ADDesignPrompt(ADStageInput{
		Stage: ADDesignStageD, SubStage: ADDesignStageD2, Attempt: 1, Base: c,
		Issues: []DesignIssue{{Code: CodeAPIErrorMeaningConflict, Path: "apis[0].errors[0]", Severity: ADSeverityBlock, Text: "冲突", Refs: []string{"API-001"}}},
	})
	if !ok {
		t.Fatal("D2 修正提示词生成失败")
	}
	for _, want := range []string{"API-001", "API-002", "EVT-001", "SSEQ-001", "ST-001", "OQ-001", "完成验收提交与复核", "INV-001"} {
		if !strings.Contains(userD2Fix, want) {
			t.Fatalf("D2 修正轮快照丢失对象或上下文 %s", want)
		}
	}

	// P0-1：ADDesignCorrectionPayload 必须支持按 targetIDs 摘取 Components / APIs / Events。
	raw := ADDesignCorrectionPayload(c, []string{"CMP-001", "API-001", "EVT-001"})
	var picked ADContract
	if err := json.Unmarshal(raw, &picked); err != nil {
		t.Fatalf("解析修正载荷失败：%v", err)
	}
	if len(picked.Components) != 1 || picked.Components[0].ID != "CMP-001" ||
		len(picked.APIs) != 1 || picked.APIs[0].ID != "API-001" ||
		len(picked.Events) != 1 || picked.Events[0].ID != "EVT-001" {
		t.Fatalf("ADDesignCorrectionPayload 未收录 Components/APIs/Events：%+v", picked)
	}

	// P2-3：大规模 D1 字段裁剪优先保留 required 与 id/status 语义列。
	fields := []ADField{
		{Name: "remark_1", Type: "string"}, {Name: "remark_2", Type: "string"},
		{Name: "remark_3", Type: "string"}, {Name: "remark_4", Type: "string"},
		{Name: "remark_5", Type: "string"}, {Name: "remark_6", Type: "string"},
		{Name: "tenant_id", Type: "string", Required: true},
		{Name: "order_status", Type: "string"},
	}
	kept := selectCompactD1Fields(fields, 6)
	joined := ""
	for _, f := range kept {
		joined += f.Name + ","
	}
	if !strings.Contains(joined, "tenant_id") || !strings.Contains(joined, "order_status") {
		t.Fatalf("大规模 D1 字段裁剪应优先保留 tenant_id 与 order_status，实际：%s", joined)
	}
}

func TestGinCodeGoPythonParityAndEdgeCases(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 不可用，跳过跨语言一致性校验")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	vgScript := filepath.Join(repoRoot, ".agents/skills/pbc-ddd-architect/scripts/validate_gincode.py")
	vcScript := filepath.Join(repoRoot, ".agents/skills/pbc-ddd-architect/scripts/validate_contract.py")
	schemaPath := filepath.Join(repoRoot, "docs/ad-design-model-v2.schema.json")
	tmpDir := t.TempDir()

	// P1-2：给 apis[0] 与 events[0] 注入 ADMeta 全部 6 个字段后 validate_contract.py 必须通过。
	cMeta := ginCodeBaseContract(1, 1)
	cMeta.APIs[0].ADMeta = ADMeta{
		Provenance: ADProvenanceSourceFact, Confidence: 0.95, DecisionStatus: ADDecisionConfirmed,
		Source: &ADSourceLoc{File: "brd.md", LineStart: 10, LineEnd: 12}, ConfirmedBy: "PA", ConfirmedAt: "2026-12-23T12:00:00Z",
	}
	cMeta.Events[0].ADMeta = cMeta.APIs[0].ADMeta
	metaPath := filepath.Join(tmpDir, "meta-contract.json")
	rawMeta, _ := json.MarshalIndent(cMeta, "", "  ")
	if err := os.WriteFile(metaPath, rawMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(py, "-I", vcScript, metaPath, schemaPath).CombinedOutput(); err != nil {
		t.Fatalf("带 ADMeta 的 apis/events 必须通过 validate_contract.py：%v\n%s", err, out)
	}

	type pyResult struct {
		Status string `json:"status"`
		Issues []struct {
			Code     string `json:"code"`
			Severity string `json:"severity"`
			Path     string `json:"path"`
		} `json:"issues"`
	}
	runBoth := func(name string, c ADContract, profJSON []byte) (GinCodeValidationResult, pyResult) {
		t.Helper()
		var prof GinCodeProfile
		if err := json.Unmarshal(profJSON, &prof); err != nil {
			t.Fatalf("[%s] unmarshal profile: %v", name, err)
		}
		goRes := ValidateGinCodeProfile(c, prof)
		cPath := filepath.Join(tmpDir, name+"-c.json")
		pPath := filepath.Join(tmpDir, name+"-p.json")
		cb, _ := json.MarshalIndent(c, "", "  ")
		_ = os.WriteFile(cPath, cb, 0o644)
		_ = os.WriteFile(pPath, profJSON, 0o644)
		cmd := exec.Command(py, "-I", vgScript, cPath, pPath, schemaPath)
		stdout, _ := cmd.Output()
		var pyRes pyResult
		if err := json.Unmarshal(stdout, &pyRes); err != nil {
			t.Fatalf("[%s] validate_gincode.py stdout 必须为纯净 JSON：%v\nstdout=%s", name, err, stdout)
		}
		if goRes.Status != pyRes.Status {
			t.Fatalf("[%s] Go(%s) 与 Python(%s) 状态不一致\nGo=%+v\nPy=%+v", name, goRes.Status, pyRes.Status, goRes.Issues, pyRes.Issues)
		}
		goCodes := make([]string, 0, len(goRes.Issues))
		for _, is := range goRes.Issues {
			goCodes = append(goCodes, is.Code+"@"+is.Path)
		}
		pyCodes := make([]string, 0, len(pyRes.Issues))
		for _, is := range pyRes.Issues {
			pyCodes = append(pyCodes, is.Code+"@"+is.Path)
		}
		sort.Strings(goCodes)
		sort.Strings(pyCodes)
		if strings.Join(goCodes, ",") != strings.Join(pyCodes, ",") {
			t.Fatalf("[%s] Go 与 Python 诊断不一致：\nGo=%v\nPy=%v", name, goCodes, pyCodes)
		}
		return goRes, pyRes
	}

	c1 := ginCodeBaseContract(1, 1)
	baseProf := DeriveGinCodeProfile(c1, GinCodeEBC{ID: "EBC-001", Name: "验收", Value: "完工验收"})
	baseRaw, _ := json.Marshal(baseProf)

	// 1. limits 显式为 0 及 preferredComponentsPerPbc=99：双侧必报 GINCODE_LIMIT_MUTATED
	var m map[string]any
	_ = json.Unmarshal(baseRaw, &m)
	m["limits"] = map[string]any{"maxPbcsPerProject": 0, "preferredComponentsPerPbc": 99, "maxComponentsPerPbc": 0}
	mutRaw, _ := json.Marshal(m)
	goRes, _ := runBoth("limits-mutated", c1, mutRaw)
	if goRes.Status != "block" || len(goRes.Issues) != 3 {
		t.Fatalf("limits 全部篡改应触发 3 条 GINCODE_LIMIT_MUTATED，实际 %+v", goRes.Issues)
	}

	// 2. 省略 scope：双侧必报 GINCODE_SCOPE_INVALID
	_ = json.Unmarshal(baseRaw, &m)
	delete(m, "scope")
	noScopeRaw, _ := json.Marshal(m)
	runBoth("scope-missing", c1, noScopeRaw)

	// 3. 空白字符串（ebc.name / rationale 走完整 CLI，ownerPbcId="   " 走 validate_profile 单元对比，
	//    因 contract schema 的 id 正则本身已在 schema 层拦住 "   "）：双侧诊断码一致。
	_ = json.Unmarshal(baseRaw, &m)
	m["ebc"] = map[string]any{"id": "EBC-001", "name": "   ", "value": "完工验收"}
	m["pbcChecks"] = []any{map[string]any{"pbcId": "PBC-001", "componentCount": 1, "level": "preferred", "rationale": "   "}}
	blankRaw, _ := json.Marshal(m)
	runBoth("whitespace-profile", c1, blankRaw)

	cBlankOwner := ginCodeBaseContract(1, 1)
	cBlankOwner.Components[0].OwnerPBCID = "   "
	goBlankOwner := ValidateGinCodeProfile(cBlankOwner, baseProf)
	pyBlankCmd := exec.Command(py, "-I", "-c",
		"import importlib.util,json,sys; spec=importlib.util.spec_from_file_location('vg',sys.argv[1]); mod=importlib.util.module_from_spec(spec); spec.loader.exec_module(mod); st,iss,_=mod.validate_profile(json.loads(sys.argv[2]),json.loads(sys.argv[3])); print(json.dumps({'status':st,'issues':iss}))",
		vgScript, func() string { b, _ := json.Marshal(cBlankOwner); return string(b) }(), string(baseRaw))
	pyBlankOut, err := pyBlankCmd.Output()
	if err != nil {
		t.Fatalf("调用 Python validate_profile 失败：%v", err)
	}
	var pyBlankRes pyResult
	if err := json.Unmarshal(pyBlankOut, &pyBlankRes); err != nil {
		t.Fatalf("解析 Python validate_profile 输出失败：%v", err)
	}
	goBlankCodes, pyBlankCodes := []string{}, []string{}
	for _, is := range goBlankOwner.Issues {
		goBlankCodes = append(goBlankCodes, is.Code+"@"+is.Path)
	}
	for _, is := range pyBlankRes.Issues {
		pyBlankCodes = append(pyBlankCodes, is.Code+"@"+is.Path)
	}
	sort.Strings(goBlankCodes)
	sort.Strings(pyBlankCodes)
	if strings.Join(goBlankCodes, ",") != strings.Join(pyBlankCodes, ",") {
		t.Fatalf("[whitespace-owner] Go 与 Python 诊断不一致：\nGo=%v\nPy=%v", goBlankCodes, pyBlankCodes)
	}

	// 4. 重复 PBC ID：DeriveGinCodeProfile 去重且双侧诊断一致
	cDup := ginCodeBaseContract(1, 1)
	cDup.PBCs = append(cDup.PBCs, cDup.PBCs[0])
	dupProf := DeriveGinCodeProfile(cDup, GinCodeEBC{ID: "EBC-001", Name: "验收", Value: "完工验收"})
	if len(dupProf.PBCChecks) != 1 {
		t.Fatalf("重复 PBC ID 不应生成重复 pbcChecks，实际 %d", len(dupProf.PBCChecks))
	}
	dupRaw, _ := json.Marshal(dupProf)
	runBoth("dup-pbc-id", cDup, dupRaw)

	// 5. 多 PBC 纯事件驱动（EDA）：无 east_west API，但有跨 PBC 事件 + sync_async 决策 -> 双侧 pass！
	cEDA := ginCodeBaseContract(2, 1)
	cEDA.APIs = cEDA.APIs[:1]
	cEDA.APISpecs = cEDA.APISpecs[:1]
	cEDA.Events = []ADEvent{{ID: "EVT-001", Topic: "acceptance.submitted", Direction: "pub", ProducerPBCID: "PBC-001", Consumers: []string{"PBC-002"}}}
	cEDA.EventSpecs = []ADEventSpec{{ID: "ESPC-001", Topic: "acceptance.submitted", Direction: "pub", ProducerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"PBC-002"}}}
	cEDA.Decisions = []ADDecision{{ID: "ADR-001", Title: "跨 PBC 异步事件协同", Kind: ADDecisionKindSyncAsync, Status: ADDecisionStatusAccepted, Affects: []string{"PBC-001", "PBC-002"}}}
	edaProf := DeriveGinCodeProfile(cEDA, GinCodeEBC{ID: "EBC-001", Name: "EDA系统", Value: "事件驱动协作"})
	edaRaw, _ := json.Marshal(edaProf)
	edaGo, _ := runBoth("multi-pbc-eda", cEDA, edaRaw)
	if edaGo.Status != "pass" || !edaGo.ActualDimensions["i"] {
		t.Fatalf("多 PBC 纯 EDA（跨 PBC 事件 + sync_async）应通过并满足 i 维：%+v", edaGo)
	}

	// 6. 单 PBC 纯同步极简系统：无事件 + sync_async 决策 + dimensionWaivers.e -> 双侧 pass；
	//    若伪造 dimensions.e=true 仍双侧阻断 GINCODE_DIMENSION_UNBACKED！
	cSync := ginCodeBaseContract(1, 1)
	cSync.Events = nil
	cSync.EventSpecs = nil
	cSync.Decisions = []ADDecision{{ID: "ADR-001", Title: "纯同步架构", Kind: ADDecisionKindSyncAsync, Status: ADDecisionStatusAccepted, Affects: []string{"PBC-001"}}}
	syncProf := DeriveGinCodeProfile(cSync, GinCodeEBC{ID: "EBC-001", Name: "同步系统", Value: "单 PBC 纯同步"})
	syncRaw, _ := json.Marshal(syncProf)
	syncGo, _ := runBoth("single-pbc-sync-waived", cSync, syncRaw)
	if syncGo.Status != "pass" || syncProf.DimensionWaivers["e"] == "" {
		t.Fatalf("单 PBC 纯同步（含 sync_async 决策与 e 豁免）应通过：%+v", syncGo)
	}
	syncProf.Dimensions["e"] = true
	fakeSyncRaw, _ := json.Marshal(syncProf)
	fakeGo, _ := runBoth("single-pbc-sync-unbacked", cSync, fakeSyncRaw)
	if fakeGo.Status != "block" {
		t.Fatalf("无事件却声明 dimensions.e=true 必须阻断 GINCODE_DIMENSION_UNBACKED：%+v", fakeGo)
	}

	// 7. P2-5：validate_contract.py 失败时，validate_gincode.py 的 stdout 仍必须是纯净 JSON（文本输出走 stderr）。
	badCPath := filepath.Join(tmpDir, "bad-contract.json")
	_ = os.WriteFile(badCPath, []byte(`{"schemaVersion":2,"apis":[{"method":"GET"}]}`), 0o644)
	badPPath := filepath.Join(tmpDir, "bad-profile.json")
	_ = os.WriteFile(badPPath, baseRaw, 0o644)
	badCmd := exec.Command(py, "-I", vgScript, badCPath, badPPath, schemaPath)
	badStdout, _ := badCmd.Output()
	var badPy pyResult
	if err := json.Unmarshal(badStdout, &badPy); err != nil || badPy.Status != "block" {
		t.Fatalf("契约不合法时 validate_gincode.py stdout 仍必须为纯净 JSON：err=%v stdout=%s", err, badStdout)
	}
}
