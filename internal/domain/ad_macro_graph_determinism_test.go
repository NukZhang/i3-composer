package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildADProjectOverviewStrategicDepsDirectionDedupAndChineseLabels(t *testing.T) {
	design := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		StageScope:    ADStageScopeMacroSkeleton,
		Domains:       []ADDomain{{ID: "DOM-001", Name: "园区运营管理"}},
		Subdomains: []ADSubdomain{
			{ID: "SUB-001", Name: "物联接入", Kind: "core", DomainID: "DOM-001"},
			{ID: "SUB-002", Name: "设备与运行", Kind: "core", DomainID: "DOM-001"},
			{ID: "SUB-003", Name: "维护与安全", Kind: "core", DomainID: "DOM-001"},
			{ID: "SUB-004", Name: "能碳管理", Kind: "supporting", DomainID: "DOM-001"},
		},
		BoundedContexts: []ADBoundedContext{
			{ID: "CTX-001", Name: "物联接入上下文", SubdomainID: "SUB-001"},
			{ID: "CTX-002", Name: "设备台账上下文", SubdomainID: "SUB-002"},
			{ID: "CTX-003", Name: "运行监测上下文", SubdomainID: "SUB-002"},
			{ID: "CTX-004", Name: "维护工单上下文", SubdomainID: "SUB-003"},
			{ID: "CTX-005", Name: "能碳核算上下文", SubdomainID: "SUB-004"},
		},
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备接入与物模型归一", ContextID: "CTX-001"},
			{ID: "PBC-002", Name: "设备与运行域", Responsibility: "空间设备台账与告警", ContextID: "CTX-002", DependsOnPBCIDs: []string{"PBC-001"}},
			{ID: "PBC-003", Name: "维护与安全域", Responsibility: "工单巡检与安全许可", ContextID: "CTX-004", DependsOnPBCIDs: []string{"PBC-002"}},
			{ID: "PBC-004", Name: "能碳管理域", Responsibility: "抄表账单与碳核算", ContextID: "CTX-005", DependsOnPBCIDs: []string{"PBC-002"}},
		},
		// DDD 语义：FromContextID=上游，ToContextID=下游（下游依赖上游）。
		// 与上面 DependsOnPBCIDs（下游 -> 上游）指向同一对 PBC，合并后不得出现反向重复边！
		ContextMappings: []ADContextMapping{
			{ID: "MAP-001", FromContextID: "CTX-001", ToContextID: "CTX-002", Kind: "open_host"},
			{ID: "MAP-002", FromContextID: "CTX-002", ToContextID: "CTX-004", Kind: "customer_supplier"},
			{ID: "MAP-003", FromContextID: "CTX-002", ToContextID: "CTX-005", Kind: "acl"},
			{ID: "MAP-004", FromContextID: "CTX-005", ToContextID: "CTX-004", Kind: "published_language"},
		},
		Actors: []ADActor{{ID: "ACT-001", Name: "运维人员", Kind: "person"}},
	}
	ver := Version{T: AD, V: "adrun-macro-1", Source: SourceManual, Structured: &design}
	view, ok := BuildADDesignWorkbenchView("", ver, []Version{ver}, nil, nil, nil)
	if !ok {
		t.Fatal("宏观快照视图构造失败")
	}

	ov := BuildADProjectOverview([]ADProjectUnitInput{{
		Unit: "", Source: ADProjectSourceDesignDraft, Version: "adrun-macro-1", View: view,
	}})

	if len(ov.PBCs) != 4 {
		t.Fatalf("期望 4 张 PBC 卡片，实际 %d", len(ov.PBCs))
	}
	// 卡片应带上下文中文名称（含同子域未归属其他 PBC 的上下文）。
	if ov.PBCs[1].ContextName != "设备台账上下文" || len(ov.PBCs[1].ContextNames) != 2 {
		t.Fatalf("PBC-002 应携带主上下文与同子域辅助上下文：ContextName=%q ContextNames=%v", ov.PBCs[1].ContextName, ov.PBCs[1].ContextNames)
	}

	// 应恰好 4 条去重后的战略依赖边，且全部统一为「下游/依赖方 -> 上游/被依赖方」，无反向重复边。
	if len(ov.Dependencies) != 4 {
		t.Fatalf("期望合并去重后 4 条战略依赖边，实际 %d：%+v", len(ov.Dependencies), ov.Dependencies)
	}
	want := []struct {
		from, to, label string
	}{
		{"PBC-002", "PBC-001", "战略依赖 · 开放主机"},
		{"PBC-003", "PBC-002", "战略依赖 · 客户/供应方"},
		{"PBC-003", "PBC-004", "战略依赖 · 发布语言"},
		{"PBC-004", "PBC-002", "战略依赖 · 防腐层"},
	}
	for i, w := range want {
		got := ov.Dependencies[i]
		if got.Kind != "depends_on" || got.FromKey != w.from || got.ToKey != w.to || got.Label != w.label {
			t.Fatalf("第 %d 条依赖不符：got=(%s %s->%s %q), want=(depends_on %s->%s %q)",
				i, got.Kind, got.FromKey, got.ToKey, got.Label, w.from, w.to, w.label)
		}
	}

	// 验证所有常见 DDD 映射模式中文翻译。
	cases := map[string]string{
		"customer_supplier":  "客户/供应方",
		"conformist":         "遵奉者",
		"acl":                "防腐层",
		"open_host":          "开放主机",
		"published_language": "发布语言",
		"shared_kernel":      "共享内核",
		"partnership":        "合作关系",
	}
	for raw, expected := range cases {
		if got := adContextMappingKindCN(raw); got != expected {
			t.Fatalf("adContextMappingKindCN(%q) = %q, want %q", raw, got, expected)
		}
	}
}

func TestADDesignPromptByteDeterministic10x(t *testing.T) {
	brdText := `# GinSpace 园区平台 · BRD

## 1. 业务背景与目标
### 1.2 术语表
- 空间资产：园区、楼宇、楼层与房间层级对象。
- 物模型：设备属性、事件与服务契约定义。
- 租户账单：按计量抄表与分摊规则生成的月度计费凭证。

## 2. 业务角色
- 运维工程师：负责设备巡检、故障处理与工单闭环。
- 工程主管：负责审批作业许可与工单验收。
- 租户管理员：查询账单与发起报修。

## 4. PBC 边界
| PBC 编号 | PBC 名称 | 核心职责 | 边界与协作约束 |
| --- | --- | --- | --- |
| PBC-001 | 物联接入域 | 负责设备接入认证、物模型归一、数据质量标记 | 只提供可信数据 |
| PBC-002 | 设备与运行域 | 负责空间与设备台账、备件、运行告警 | 主数据权威源 |
| PBC-003 | 维护与安全域 | 负责工单、巡检、作业许可与隐患 | 不直接改写台账 |
| PBC-004 | 能碳管理域 | 负责计量抄表、账单分摊与碳核算 | 核算审核分离 |

## 5. 业务需求
- 支持设备接入与物模型解析，由运维工程师配置规则并校验数据质量码。
- 支持告警触发维修工单，并由工程主管验收闭环。
- 支持按计量表抄表生成租户账单与碳核算报表。

## 6. 业务场景
- 告警转工单闭环：运维工程师接收设备运行告警并创建维修工单，工程主管验收关闭。
- 账单分摊出账：系统按月汇总能耗抄表生成租户账单，租户管理员在线核对。

## 7. 业务规则
- R-01 账单核对与审核必须岗位分离。
- R-02 维修工单只能由工程主管验收关闭。
`

	// 1) Stage A 确定性 10 次逐字节一致。
	var stageAHash string
	var stageABase ADContract
	for i := 0; i < 10; i++ {
		facts, issues := ParseBRDFacts(brdText, BRDParseOptions{File: "v0.1"})
		c := StampADSchemaVersion(BRDFactsADContract(facts))
		raw, err := json.Marshal(struct {
			Contract ADContract    `json:"contract"`
			Issues   []DesignIssue `json:"issues"`
		}{c, issues})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		h := hex.EncodeToString(sum[:])
		if i == 0 {
			stageAHash = h
			stageABase = c
		} else if h != stageAHash {
			t.Fatalf("Stage A 第 %d 次解析字节不一致：%s != %s", i+1, h, stageAHash)
		}
	}

	// 构造覆盖 Stage B / C / D / D1 / D2 / E / F 与修正轮的丰富快照输入。
	richBase := stageABase
	richBase.Domains = []ADDomain{{ID: "DOM-001", Name: "园区运营"}}
	richBase.Subdomains = []ADSubdomain{{ID: "SUB-001", Name: "物联接入", Kind: "core", DomainID: "DOM-001"}}
	richBase.BoundedContexts = []ADBoundedContext{{ID: "CTX-001", Name: "物联接入上下文", SubdomainID: "SUB-001"}}
	richBase.PBCs = []ADPBC{
		{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备接入与物模型归一", ContextID: "CTX-001"},
		{ID: "PBC-002", Name: "设备与运行域", Responsibility: "空间与设备台账", ContextID: "CTX-002", DependsOnPBCIDs: []string{"PBC-001"}},
	}
	richBase.Aggregates = []ADAggregate{
		{ID: "AGG-001", Name: "设备聚合", Root: "设备", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "设备"}}},
	}
	richBase.Components = []ADComponent{{ID: "CMP-001", Name: "物联服务", OwnerPBCID: "PBC-001"}}
	richBase.Tables = []ADTable{{ID: "TBL-001", Name: "device", AggregateID: "AGG-001", PBCID: "PBC-001"}}
	richBase.APIs = []ADAPI{{ID: "API-001", Method: "POST", Path: "/api/v1/devices", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001"}}

	run := ADDesignRun{
		RunID:      "adrun-det-001",
		ProjectID:  "proj-det",
		Scope:      ADDesignScopeSystem,
		Mode:       ADDesignModeMacro,
		BRDVersion: "v0.1",
		BRDDigest:  ADBRDDigest(brdText),
	}

	cases := []struct {
		name  string
		input ADStageInput
	}{
		{name: "StageB", input: ADStageInput{Run: run, Stage: ADDesignStageB, BRDText: brdText, Base: stageABase}},
		{name: "StageC", input: ADStageInput{Run: run, Stage: ADDesignStageC, BRDText: brdText, Base: richBase}},
		{name: "StageD", input: ADStageInput{Run: run, Stage: ADDesignStageD, BRDText: brdText, Base: richBase}},
		{name: "StageD1", input: ADStageInput{Run: run, Stage: ADDesignStageD, SubStage: ADDesignStageD1, BRDText: brdText, Base: richBase}},
		{name: "StageD2", input: ADStageInput{Run: run, Stage: ADDesignStageD, SubStage: ADDesignStageD2, BRDText: brdText, Base: richBase}},
		{name: "StageE", input: ADStageInput{Run: run, Stage: ADDesignStageE, BRDText: brdText, Base: richBase}},
		{name: "StageF", input: ADStageInput{Run: run, Stage: ADDesignStageF, BRDText: brdText, Base: richBase}},
		{name: "StageB_Correction", input: ADStageInput{
			Run: run, Stage: ADDesignStageB, BRDText: brdText, Base: richBase, Attempt: 1,
			Issues: []DesignIssue{
				{Code: CodeConceptColorMissing, Path: "concepts[0].color", Severity: ADSeverityBlock, Text: "缺少四色标记"},
				{Code: CodePBCContextMissing, Path: "pbcs[0]", Severity: ADSeverityBlock, Text: "缺少上下文"},
			},
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wantHash string
			for i := 0; i < 10; i++ {
				sys, usr, ok := ADDesignPrompt(tc.input)
				if !ok {
					t.Fatalf("%s 应返回 ok=true", tc.name)
				}
				if tc.name == "StageB" {
					if !strings.Contains(usr, "Stage B 确定性覆盖锚点清单") || !strings.Contains(usr, "物联接入域") || !strings.Contains(usr, "空间资产") {
						t.Fatalf("Stage B Prompt 应注入确定性覆盖锚点清单：%s", usr[:min(len(usr), 600)])
					}
					if !strings.Contains(sys, "fromContextId") || !strings.Contains(sys, "dependsOnPbcIds") {
						t.Fatalf("Stage B System Prompt 应明确方向定义")
					}
				}
				sum := sha256.Sum256([]byte(sys + "\x00" + usr))
				h := hex.EncodeToString(sum[:])
				if i == 0 {
					wantHash = h
				} else if h != wantHash {
					t.Fatalf("%s 第 %d 次构造 Prompt 字节不一致：%s != %s", tc.name, i+1, h, wantHash)
				}
			}
		})
	}
}

func TestNormalizeStageBContractDeterministicOrderAndDedup(t *testing.T) {
	base := ADContract{
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "物联接入域", ADMeta: ADMeta{Provenance: ADProvenanceSourceFact, Source: &ADSourceLoc{LineStart: 10}}},
			{ID: "PBC-002", Name: "设备与运行域", ADMeta: ADMeta{Provenance: ADProvenanceSourceFact, Source: &ADSourceLoc{LineStart: 11}}},
		},
	}
	shuffled := ADContract{
		Domains: []ADDomain{{ID: "DOM-002", Name: "平台治理"}, {ID: "DOM-001", Name: "园区运营"}, {ID: "DOM-001", Name: "园区运营"}},
		PBCs: []ADPBC{
			{ID: "PBC-002", Name: "设备与运行域", ContextID: "CTX-002", DependsOnPBCIDs: []string{"PBC-002", "PBC-001", "PBC-001"}},
			{ID: "PBC-001", Name: "物联接入域", ContextID: "CTX-001"},
		},
		ContextMappings: []ADContextMapping{
			{ID: "MAP-003", FromContextID: "CTX-002", ToContextID: "CTX-002", Kind: "acl"}, // 自环应剔除
			{ID: "MAP-002", FromContextID: "CTX-001", ToContextID: "CTX-002", Kind: "Customer-Supplier"},
			{ID: "MAP-001", FromContextID: "CTX-001", ToContextID: "CTX-002", Kind: "customer_supplier"}, // 重复应去重
		},
		Concepts: []ADConcept{
			{ID: "CON-002", Name: "设备", ContextID: "CTX-002", Color: "PARTY_PLACE_THING"},
			{ID: "CON-003", Name: "设备", ContextID: "CTX-002", Definition: "物理资产"}, // 同上下文同名重复
			{ID: "CON-001", Name: "物模型", ContextID: "CTX-001", Color: "description"},
		},
		ConceptRelations: []ADConceptRelation{
			{ID: "CREL-001", FromConceptID: "CON-001", ToConceptID: "CON-003", Kind: "描述"}, // 应重写为 CON-002
			{ID: "CREL-002", FromConceptID: "CON-001", ToConceptID: "CON-002", Kind: "描述"}, // 重写后重复应去重
			{ID: "CREL-003", FromConceptID: "CON-002", ToConceptID: "CON-002", Kind: "自环"}, // 自环应剔除
		},
	}

	got := NormalizeStageBContract(base, shuffled)
	if len(got.PBCs) != 2 || got.PBCs[0].ID != "PBC-001" || got.PBCs[1].ID != "PBC-002" {
		t.Fatalf("PBC 应按 BRD 锁定顺序稳定排列：%+v", got.PBCs)
	}
	if len(got.PBCs[1].DependsOnPBCIDs) != 1 || got.PBCs[1].DependsOnPBCIDs[0] != "PBC-001" {
		t.Fatalf("DependsOnPBCIDs 应剔除自依赖并去重：%+v", got.PBCs[1].DependsOnPBCIDs)
	}
	if len(got.ContextMappings) != 1 || got.ContextMappings[0].Kind != "customer_supplier" {
		t.Fatalf("ContextMappings 应规范化 kind 并剔除自环与重复：%+v", got.ContextMappings)
	}
	if len(got.Concepts) != 2 || got.Concepts[0].ID != "CON-001" || got.Concepts[1].ID != "CON-002" || got.Concepts[1].Definition != "物理资产" {
		t.Fatalf("Concepts 应按上下文稳定排序并合并同名重复定义：%+v", got.Concepts)
	}
	if len(got.ConceptRelations) != 1 || got.ConceptRelations[0].ToConceptID != "CON-002" {
		t.Fatalf("ConceptRelations 应回写合并概念 ID 并去重剔除自环：%+v", got.ConceptRelations)
	}
}

func TestADDesignStageFallbackBackwardCompatibilityAndSummary(t *testing.T) {
	// 1) 向后兼容：旧账本 JSON 不含新字段，反序列化再序列化不发出新键。
	legacyJSON := `{"runId":"r1","projectId":"p1","stage":"B","state":"finished","model":"deepseek-v4-pro","tokens":100}`
	var fact ADDesignStageFact
	if err := json.Unmarshal([]byte(legacyJSON), &fact); err != nil {
		t.Fatalf("旧阶段事实 JSON 应向后兼容解析：%v", err)
	}
	if fact.FallbackUsed || fact.ConfiguredModel != "" || fact.ActualModel != "" {
		t.Fatalf("旧事实不应带回退字段：%+v", fact)
	}
	remarshaled, err := json.Marshal(fact)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(remarshaled), "fallbackUsed") || strings.Contains(string(remarshaled), "configuredModel") {
		t.Fatalf("空回退字段应 omitempty：%s", string(remarshaled))
	}

	// 2) 回退摘要：显式 FallbackUsed 生成前端可读提示。
	sum := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "r2", ProjectID: "p1", State: ADDesignStateDone, Stage: ADDesignStageB,
		Model: "deepseek-v4.1-flash",
		Stages: []ADDesignStageStatusInput{
			{
				Stage: ADDesignStageB, State: "finished",
				Model: "deepseek-flash", ConfiguredModel: "deepseek-v4.1-flash", ActualModel: "deepseek-flash",
				FallbackUsed: true, FallbackReason: "主模型调用失败（HTTP 503），同模型重试后回退至 deepseek-flash",
			},
		},
	})
	if !sum.FallbackUsed || !strings.Contains(sum.FallbackNotice, "阶段 B 已从 deepseek-v4.1-flash 回退至 deepseek-flash") {
		t.Fatalf("运行摘要应透明呈现模型回退提示：%+v", sum)
	}
	if len(sum.Stages) != 1 || !sum.Stages[0].FallbackUsed || sum.Stages[0].ConfiguredModel != "deepseek-v4.1-flash" || sum.Stages[0].ActualModel != "deepseek-flash" {
		t.Fatalf("阶段摘要应保留配置模型与实际模型：%+v", sum.Stages)
	}

	// 3) 日期快照后缀不算模型回退降级。
	if IsModelFallbackMismatch("gpt-4o", "gpt-4o-2024-08-06") {
		t.Fatal("带日期快照后缀的同系列模型不应误判为回退")
	}
	if !IsModelFallbackMismatch("deepseek-v4.1-flash", "deepseek-flash") {
		t.Fatal("deepseek-v4.1-flash -> deepseek-flash 应识别为模型回退")
	}
}
