package domain

import (
	"strings"
	"testing"
)

func TestBRDStandardTemplateParsesCleanly(t *testing.T) {
	md := BRDStandardTemplateMarkdown("测试平台")
	if !strings.Contains(md, "测试平台") {
		t.Fatalf("标准模板应带入项目名")
	}
	report := AnalyzeBRDTemplate(md, BRDParseOptions{File: BRDStandardTemplateFilename})
	if !report.Ready || !report.Complete {
		t.Fatalf("标准模板自身应零告警通过模板检查：ready=%v complete=%v summary=%q issues=%+v",
			report.Ready, report.Complete, report.Summary, report.Issues)
	}
	if !report.PBCLocked || report.Counts.PBCBoundaries != 2 {
		t.Fatalf("标准模板应识别 2 个锁定 PBC 边界，实得 pbcLocked=%v count=%d",
			report.PBCLocked, report.Counts.PBCBoundaries)
	}
	if report.Counts.Actors < 4 || report.Counts.ExternalSystems < 4 || report.Counts.Requirements < 4 ||
		report.Counts.Scenarios < 3 || report.Counts.BusinessRules < 3 {
		t.Fatalf("标准模板计数不足：%+v", report.Counts)
	}
	// 模板对应的 ADContract 也必须 0 阻断通过结构层校验与阶段 A 校验。
	facts, _ := ParseBRDFacts(md, BRDParseOptions{File: BRDStandardTemplateFilename})
	contract := BRDFactsADContract(facts)
	if len(contract.PBCs) != 2 {
		t.Fatalf("带 PBC 边界的标准模板应写入 2 个锁定 PBC 到契约，实得 %d", len(contract.PBCs))
	}
	if got := BlockingDesignIssues(ValidateADDesignStage(ADDesignStageA, contract)); len(got) != 0 {
		t.Fatalf("标准模板阶段 A 不应有阻断项：%+v", got)
	}
	// 对齐 pbc-ddd-architect 1.1.1：模板注释须明确单一产品级 EBC、GinCode PBC 规模红线与跨模块事件可靠性引导。
	for _, want := range []string{
		"单一产品级 EBC",
		"范围外",
		"推荐 1–4 个 PBC",
		"第 5 个",
		"≥6 个",
		"单 PBC 纯同步调用",
		"多 PBC 场景",
		"死信",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("标准模板应包含 1.1.1 规范引导 %q", want)
		}
	}
}

func TestAnalyzeBRDTemplateReportsMissingSections(t *testing.T) {
	md := `# 精简需求

## 1. 业务需求

- 支持按月生成结算账单。
`
	report := AnalyzeBRDTemplate(md, BRDParseOptions{File: "minimal.md"})
	if report.Ready {
		t.Fatalf("缺少业务角色与业务场景时不应 ready：%+v", report)
	}
	assertNegativeCases(t, []negCase{
		{name: "缺业务角色", code: CodeBRDNoActors, path: "actors", issues: report.Issues},
		{name: "缺外部系统", code: CodeBRDNoExternalSystems, path: "externalSystems", issues: report.Issues},
		{name: "缺业务规则", code: CodeBRDNoBusinessRules, path: "businessRules", issues: report.Issues},
		{name: "缺可选PBC边界", code: CodeBRDNoPBCBoundaries, path: "pbcBoundaries", issues: report.Issues},
		{name: "缺业务场景", code: CodeBRDNoScenarios, path: "scenarios", issues: report.Issues},
	})
	if len(report.MissingRequired) < 2 {
		t.Fatalf("应明确列出缺失必需章节：%v", report.MissingRequired)
	}
	if len(report.MissingRecommended) < 2 {
		t.Fatalf("应明确列出缺失推荐章节：%v", report.MissingRecommended)
	}
}

func TestParseBRDFactsCategoryRoleTableAndExternalTable(t *testing.T) {
	md := `# 智慧园区平台 BRD

## 2. 干系人与用户角色

| 类别 | 角色 | 关注点 |
|---|---|---|
| 买方 | 信息中心 / 物业科技负责人 | 私有化部署、总拥有成本 |
| 使用方 | 园区管理员、工程主管、维修/巡检员 | 告警及时、派单顺畅 |
| 外部 | 园区租户 | 报修方便、查账清晰 |

## 3. 外部系统与接入端

| 编号 | 外部系统或接入端 | 交互方式 | 说明 |
|---|---|---|---|
| EXT-01 | 边缘采集网关 | 协议上报 | 采集传感器与 PLC 点位 |
| EXT-02 | SAP PM 主数据系统 | 定时同步 | 同步设备与空间主数据 |

## 4. PBC 边界

| PBC 编号 | PBC 名称 | 核心职责 | 边界 |
|---|---|---|---|
| PBC-01 | 设备与物联域 | 设备台账、物模型与运行告警 | 拥有设备与时序表 |
| PBC-02 | 维护与安全域 | 工单引擎、巡检与安全许可 | 消费告警事件，不直连设备库 |

## 5. 业务需求

- 园区管理员确认设备告警并派发工单。

## 6. 业务场景

1. 告警处置：园区管理员确认异常告警并派发给工程主管处理。

## 7. 业务规则

- 同一设备告警未闭环前不重复派发工单。
`
	facts, issues := ParseBRDFacts(md, BRDParseOptions{File: "park.md"})
	actorNames := map[string]bool{}
	for _, a := range facts.Actors {
		actorNames[a.Name] = true
	}
	for _, bad := range []string{"买方", "使用方", "外部"} {
		if actorNames[bad] {
			t.Fatalf("类别列 %q 不应被误识别为业务角色：%v", bad, actorNames)
		}
	}
	for _, want := range []string{"信息中心", "物业科技负责人", "园区管理员", "工程主管", "园区租户"} {
		if !actorNames[want] {
			t.Fatalf("角色列里的真实角色 %q 应被识别，实际：%v", want, actorNames)
		}
	}
	if !hasIssue(issues, CodeBRDRoleAmbiguous) {
		t.Fatalf("「维修/巡检员」带紧贴斜杠应触发 BRD_ROLE_AMBIGUOUS 提醒拆分：%+v", issues)
	}
	if len(facts.ExternalSystems) != 2 || facts.ExternalSystems[0].Name != "边缘采集网关" || facts.ExternalSystems[1].Name != "SAP PM 主数据系统" {
		t.Fatalf("外部系统表应按名称列抽取而非编号列：%+v", facts.ExternalSystems)
	}
	if len(facts.PBCBoundaries) != 2 || facts.PBCBoundaries[0].ID != "PBC-001" || facts.PBCBoundaries[1].ID != "PBC-002" {
		t.Fatalf("PBC 边界应规范化为三位稳定 ID：%+v", facts.PBCBoundaries)
	}
	if got := BlockingDesignIssues(ValidateBRDSources(md, facts)); len(got) != 0 {
		t.Fatalf("全部来源应可定位：%+v", got)
	}
}

func TestLockedPBCBoundaryEnforcementInStageB(t *testing.T) {
	base := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements:  []ADRequirement{{ID: "REQ-001", Title: "设备台账", Text: "维护设备台账"}},
		PBCs: []ADPBC{
			{
				ID: "PBC-001", Name: "设备与物联域", Responsibility: "设备台账与告警",
				ADMeta: ADMeta{Provenance: ADProvenanceSourceFact, Source: &ADSourceLoc{Section: "PBC 边界", LineStart: 10, LineEnd: 10}},
			},
			{
				ID: "PBC-002", Name: "维护与安全域", Responsibility: "工单与安全许可",
				ADMeta: ADMeta{Provenance: ADProvenanceSourceFact, Source: &ADSourceLoc{Section: "PBC 边界", LineStart: 11, LineEnd: 11}},
			},
		},
	}

	// 情况 1：模型合规补全 contextId、不增删 PBC -> 阶段 B 通过。
	okPatch := ADContract{
		Domains:         []ADDomain{{ID: "DOM-001", Name: "智慧园区"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "设备管理", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "设备上下文", SubdomainID: "SUB-001"}, {ID: "CTX-002", Name: "维护上下文", SubdomainID: "SUB-001"}},
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "被模型擅自改名", Responsibility: "设备台账、物模型与告警", ContextID: "CTX-001"},
			{ID: "PBC-002", Name: "维护与安全域", Responsibility: "工单、巡检与安全许可", ContextID: "CTX-002"},
		},
	}
	mergedOK := MergeADDesignStage(base, okPatch, ADDesignStageAllowedBlocks(ADDesignStageB))
	if mergedOK.PBCs[0].Name != "设备与物联域" {
		t.Fatalf("锁定 PBC 名称不应被模型擅自改写，实得 %q", mergedOK.PBCs[0].Name)
	}
	if blocks := BlockingDesignIssues(ValidateADDesignStage(ADDesignStageB, mergedOK)); len(blocks) != 0 {
		t.Fatalf("合规补全锁定 PBC 后阶段 B 不应阻断：%+v", blocks)
	}

	// 情况 2：模型擅自新增第 3 个 PBC -> 必须报 PBC_BOUNDARY_VIOLATION 阻断。
	extraPatch := okPatch
	extraPatch.PBCs = append(append([]ADPBC(nil), okPatch.PBCs...),
		ADPBC{ID: "PBC-003", Name: "模型编造域", Responsibility: "额外拆分", ContextID: "CTX-002",
			ADMeta: ADMeta{Provenance: ADProvenanceSourceFact, Source: &ADSourceLoc{Section: "伪造", LineStart: 1}}})
	mergedExtra := MergeADDesignStage(base, extraPatch, ADDesignStageAllowedBlocks(ADDesignStageB))
	issuesExtra := ValidateADDesignStage(ADDesignStageB, mergedExtra)
	assertNegativeCases(t, []negCase{{
		name: "锁定PBC边界后阶段B擅自新增PBC", code: CodePBCBoundaryViolation, path: "pbcs[2]", issues: issuesExtra,
	}})

	// 情况 3：模型擅自删掉锁定 PBC-002 -> 合并自动补回并因缺 contextId 触发阻断。
	dropPatch := okPatch
	dropPatch.PBCs = okPatch.PBCs[:1]
	mergedDrop := MergeADDesignStage(base, dropPatch, ADDesignStageAllowedBlocks(ADDesignStageB))
	if len(mergedDrop.PBCs) != 2 {
		t.Fatalf("被删除的锁定 PBC 必须自动补回，实得 %d 个", len(mergedDrop.PBCs))
	}
	assertNegativeCases(t, []negCase{{
		name: "锁定PBC被删后触发缺上下文阻断", code: CodePBCContextMissing, path: "pbcs[1]",
		issues: ValidateADDesignStage(ADDesignStageB, mergedDrop),
	}})
}

func TestADDesignInputFingerprintStableAndSensitive(t *testing.T) {
	fp1 := ADDesignInputFingerprint("sha256:abc", "system", "ad-spec-2026-12-1", "sha256:111", "deepseek-v4-pro")
	fp2 := ADDesignInputFingerprint("sha256:abc", "system", "ad-spec-2026-12-1", "sha256:111", "deepseek-v4-pro")
	if fp1 != fp2 || !strings.HasPrefix(fp1, "sha256:") {
		t.Fatalf("相同输入指纹应一致：%q vs %q", fp1, fp2)
	}
	fpModelChanged := ADDesignInputFingerprint("sha256:abc", "system", "ad-spec-2026-12-1", "sha256:111", "deepseek-flash")
	fpBRDChanged := ADDesignInputFingerprint("sha256:def", "system", "ad-spec-2026-12-1", "sha256:111", "deepseek-v4-pro")
	if fp1 == fpModelChanged || fp1 == fpBRDChanged {
		t.Fatalf("任一输入变更后指纹必须改变")
	}
}
