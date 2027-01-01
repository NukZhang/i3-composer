package domain

import (
	"strings"
	"testing"
)

func fullSampleADContract() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		StageScope:    ADStageScopePBCDetail,
		ExtractedFrom: "pbc-detail-run:adrun-demo123",
		Confirmed:     true,
		ConfirmedBy:   "PA",
		ConfirmedAt:   "2026-12-25 10:00",
		SourceVersions: &ADSourceVersions{
			BRD:         "v0.1",
			BRDDigest:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
			MacroRunID:  "adrun-macro001",
			MacroAD:     "adrun-macro001",
			PRD:         "1.0.1",
			PRDDigest:   "sha256:2222222222222222222222222222222222222222222222222222222222222222",
			AT:          "1.0.1",
			ATDigest:    "sha256:3333333333333333333333333333333333333333333333333333333333333333",
			Proto:       "1.0.1",
			ProtoDigest: "sha256:4444444444444444444444444444444444444444444444444444444444444444",
		},
		Requirements: []ADRequirement{{
			ID: "REQ-001", Title: "设备接入认证", Text: "网关设备按密钥完成注册与认证", Status: "active", PBCID: "PBC-001",
			ADMeta: ADMeta{
				Provenance: ADProvenanceSourceFact, DecisionStatus: ADDecisionConfirmed,
				ConfirmedBy: "PA", ConfirmedAt: "2026-12-25 10:00", Version: "1.0.2",
				Source: &ADSourceLoc{File: "brd-v0.1.md", Section: "3.1 物联接入", LineStart: 12, LineEnd: 18, Quote: "支持设备密钥认证"},
			},
		}},
		Actors: []ADActor{
			{ID: "ACT-001", Name: "园区管理员", Kind: "person"},
			{ID: "ACT-018", Name: "设备台账外部系统", Kind: "system"},
		},
		Scenarios: []ADScenario{{
			ID: "SCN-001", Name: "新网关注册上线", Goal: "完成认证并上报遥测",
			ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"},
		}},
		BusinessRules: []ADBusinessRule{{
			ID: "RUL-001", Statement: "同一租户下设备编码必须唯一",
			RequirementIDs: []string{"REQ-001"}, ScenarioIDs: []string{"SCN-001"},
		}},
		OpenQuestions: []ADOpenQuestion{{
			ID: "OQ-001", Question: "密钥轮换周期默认天数", Options: []string{"90天", "180天"},
			BlocksAuthorization: false, Refs: []string{"AGG-001"}, ADMeta: ADMeta{DecisionStatus: ADDecisionOpen},
		}},
		Domains:         []ADDomain{{ID: "DOM-001", Name: "智慧园区运营域"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "物联接入子域", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "物联接入上下文", SubdomainID: "SUB-001"}, {ID: "CTX-002", Name: "设备主数据上下文", SubdomainID: "SUB-001"}},
		ContextMappings: []ADContextMapping{{ID: "MAP-001", FromContextID: "CTX-001", ToContextID: "CTX-002", Kind: "customer_supplier"}},
		PBCs: []ADPBC{{
			ID: "PBC-001", Name: "物联接入域", Responsibility: "设备认证与物模型归一",
			Boundary: "不直接改写设备台账", ContextID: "CTX-001", DeploymentID: "DEP-001",
			DependsOnPBCIDs: []string{"PBC-002"}, CapabilityRefs: []string{"REQ-001"},
		}},
		Dependencies: []ADDependency{{Unit: "pbc-2d63df9e", Kind: ADDepAPI, Ref: "GET /api/devices"}},
		Concepts: []ADConcept{
			{ID: "CON-001", Name: "接入设备", Definition: "带唯一编码的物理采集网关", Color: ADConceptPartyPlaceThing, DomainID: "DOM-001", ContextID: "CTX-001"},
			{ID: "CON-002", Name: "遥测上报", Definition: "周期性状态事件", Color: ADConceptMomentInterval, DomainID: "DOM-001", ContextID: "CTX-001"},
		},
		ConceptRelations: []ADConceptRelation{{ID: "CREL-001", FromConceptID: "CON-001", ToConceptID: "CON-002", Kind: "produces", CnLabel: "产生"}},
		Components:       []ADComponent{{ID: "CMP-001", Name: "物联接入服务", Type: "service", Port: 8081, OwnerPBCID: "PBC-001", Responsibility: "接入认证|数据处理"}},
		Datastores:       []ADDatastore{{ID: "DST-001", Name: "物联主库", Kind: "mysql", OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001"}},
		Middleware:       []ADMiddleware{{ID: "MW-001", Name: "遥测流中间件", Kind: "redis-streams", OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001"}},
		Deployments:      []ADDeployment{{ID: "DEP-001", Name: "iot-gateway-svc", Kind: ADDeploymentService, PBCID: "PBC-001", ComponentIDs: []string{"CMP-001"}}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "接入设备聚合", Root: "iot_device", PBCID: "PBC-001", ContextID: "CTX-001",
			Responsibility: "管理设备生命周期", Identity: "device_id", Lifecycle: "registered->online->offline",
			Entities: []ADAggregateEntity{{
				ID: "ENT-001", Name: "iot_device", Responsibility: "主实体", Identity: "device_id", Lifecycle: "online|offline",
				Fields: []ADField{{Name: "device_code", Type: "string", Required: true}},
			}},
			ValueObjects:   []ADValueObject{{ID: "VO-001", Name: "AuthSecret", Fields: []ADField{{Name: "hash", Type: "string", Required: true}}}},
			Commands:       []ADCommand{{ID: "CMD-001", Name: "RegisterDevice", RuleIDs: []string{"RUL-001"}}},
			Invariants:     []ADInvariant{{ID: "INV-001", Statement: "编码租户内唯一", RuleIDs: []string{"RUL-001"}}},
			StateMachine:   []ADStateTransition{{ID: "ST-001", From: "未认证", To: "在线", Event: "认证通过", RuleID: "RUL-001"}},
			DomainServices: []ADDomainService{{ID: "DSV-001", Name: "SecretVerificationService"}},
			DomainEvents:   []ADDomainEvent{{ID: "DEV-001", Name: "DeviceRegistered", Topic: "iot.internal.device.registered"}},
		}},
		ValueObjects:     []ADValueObject{{ID: "VO-002", Name: "TenantScope", Fields: []ADField{{Name: "tenant_id", Type: "uuid", Required: true}}}},
		DomainServices:   []ADDomainService{{ID: "DSV-002", Name: "ProtocolAdapterService"}},
		Commands:         []ADCommand{{ID: "CMD-002", Name: "SyncCatalog", RuleIDs: []string{"RUL-001"}}},
		Invariants:       []ADInvariant{{ID: "INV-002", Statement: "租户隔离不可跨租户", RuleIDs: []string{"RUL-001"}}},
		StateTransitions: []ADStateTransition{{ID: "ST-002", From: "草稿", To: "生效", Event: "发布", RuleID: "RUL-001"}},
		DomainEvents:     []ADDomainEvent{{ID: "DEV-002", Name: "CatalogSynced", Topic: "iot.internal.catalog.synced"}},
		Entities:         []ADEntity{{ID: "LEGACY-E1", Name: "LegacyDevice", AggregateID: "AGG-001", Fields: []ADField{{Name: "id", Type: "bigint", Required: true}}, Relations: []ADRelation{{Target: "Tenant", Kind: "n:1"}}}},
		Tables: []ADTable{
			{
				ID: "TBL-001", Name: "iot_device", CnName: "接入设备表", AggregateID: "AGG-001", PBCID: "PBC-001",
				Columns: []ADColumn{
					{ID: "COL-001", Name: "id", Type: "uuid", PrimaryKey: true},
					{ID: "COL-002", Name: "device_code", Type: "varchar(64)", Nullable: false},
				},
				Indexes:     []ADIndex{{ID: "IDX-001", Name: "uk_iot_device_code", Columns: []string{"device_code"}, Unique: true}},
				Constraints: []ADConstraint{{ID: "CONS-001", Name: "pk_iot_device", Kind: "primary", Columns: []string{"id"}}},
			},
			{
				ID: "TBL-002", Name: "iot_telemetry_log", CnName: "遥测日志表", AggregateID: "AGG-001", PBCID: "PBC-001",
				Columns: []ADColumn{
					{ID: "COL-003", Name: "id", Type: "bigint", PrimaryKey: true},
					{ID: "COL-004", Name: "device_id", Type: "uuid"},
				},
				Constraints: []ADConstraint{{
					ID: "CONS-002", Name: "fk_telemetry_device", Kind: "foreign_key",
					Columns: []string{"device_id"}, RefTable: "iot_device", RefColumns: []string{"id"}, Cardinality: "N:1",
				}},
			},
		},
		Indexes:     []ADIndex{{ID: "IDX-002", Name: "idx_global_tenant", Columns: []string{"tenant_id"}}},
		Constraints: []ADConstraint{{ID: "CONS-003", Name: "chk_status", Kind: "check", Columns: []string{"status"}}},
		Migrations:  []ADMigration{{ID: "MIG-001", Name: "V001__init_iot_tables.sql", TableIDs: []string{"TBL-001", "TBL-002"}}},
		APIs: []ADAPI{
			{
				ID: "API-01", Name: "注册设备", Method: "POST", Path: "/api/iot/devices",
				Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001",
				Consumers: []string{"ACT-001"}, Request: "deviceCode|name", Response: "deviceId, secret",
				Errors: []ADApiError{{Code: "E_DUP", Meaning: "设备编码重复"}, {Code: "400", Meaning: "参数无效"}},
				Schema: "schemas/device-register.json", ADMeta: ADMeta{Version: "1.0"},
			},
			{
				ID: "API-02", Name: "内部查询设备状态", Method: "GET", Path: "/internal/iot/devices/{id}",
				Direction: ADAPIDirectionEastWest, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001",
				Consumers: []string{"ACT-018"}, Request: "id", Response: "status, lastReportAt",
			},
		},
		APISpecs: []ADAPISpec{{
			ID: "ASPC-01", APIID: "POST /api/iot/devices", Direction: ADAPIDirectionNorthSouth,
			OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"ACT-001"},
			Version: "1.0", Schema: "schemas/device-register.json",
		}},
		Events: []ADEvent{
			{
				ID: "EVT-001", Name: "设备已注册", Topic: "iot.device.registered", Direction: "pub",
				Payload: "deviceId, deviceCode", ProducerPBCID: "PBC-001", ProducerComponentID: "CMP-001",
				Consumers: []string{"ACT-018"},
			},
			{
				ID: "EVT-002", Name: "台账停用通知", Topic: "asset.device.disabled", Direction: "sub",
				Payload: "deviceId, reason", Consumers: []string{"PBC-001"},
			},
		},
		EventSpecs: []ADEventSpec{{
			ID: "ESPC-01", Topic: "iot.device.registered", Direction: "pub",
			ProducerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"ACT-018"},
			Version: "1.0", Schema: "schemas/device-registered.json",
			IdempotencyKey: "deviceId", RetryPolicy: "指数退避5次", OrderingKey: "deviceId", DLQTopic: "iot.dlq.device.registered",
		}},
		SystemSequences: []ADSystemSequence{{
			ID: "SSEQ-001", Name: "设备注册跨域通知", ScenarioID: "SCN-001",
			Messages: []ADSequenceMessage{
				{ID: "MSG-001", From: "ACT-001", To: "CMP-001", Kind: "sync", Ref: "POST /api/iot/devices"},
				{ID: "MSG-002", From: "CMP-001", To: "ACT-018", Kind: "async", Ref: "iot.device.registered", Branch: "注册成功"},
			},
		}},
		PBCSequences: []ADPBCSequence{{
			ID: "PSEQ-001", Name: "域内认证流程", PBCID: "PBC-001", ScenarioID: "SCN-001",
			Messages: []ADSequenceMessage{{ID: "MSG-003", From: "ACT-001", To: "CMP-001", Kind: "sync", Ref: "POST /api/iot/devices"}},
		}},
		UseCases:            []ADUseCase{{ID: "UC-001", Name: "管理员注册设备", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		ActivityFlows:       []ADActivityFlow{{ID: "AF-001", Name: "注册流", UseCaseID: "UC-001", Steps: []string{"填写编码", "签发密钥"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT-001", Name: "正常注册成功", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}, Given: "有效租户", When: "提交注册", Then: "返回设备ID与密钥"}},
		ATWaivers:           []ATWaiver{{Kind: "idempotency", Reason: "查询接口只读", By: "PA", At: "2026-12-25 10:00"}},
		TraceLinks:          []ADTraceLink{{FromType: "requirement", FromID: "REQ-001", ToType: "aggregate", ToID: "AGG-001"}},
		Decisions: []ADDecision{{
			ID: "ADR-001", Kind: ADDecisionKindPBCBoundary, Title: "物联域只供数不写台账", Status: ADDecisionStatusAccepted,
			RequirementIDs: []string{"REQ-001"}, Constraints: []string{"主数据单一权威源"},
			Options: []ADDecisionOption{
				{ID: "ADO-001", Name: "直写台账库", Pros: []string{"快"}, Cons: []string{"破坏边界"}},
				{ID: "ADO-002", Name: "事件异步供数", Pros: []string{"松耦合"}, Cons: []string{"最终一致"}},
			},
			Choice: "ADO-002", Rationale: "保护主数据边界", Consequences: []string{"需维护事件契约"},
			Affects: []string{"PBC-001", "AGG-001"},
		}},
	}
}

func TestRenderADMarkdownCompleteDeterministicAndZeroFalseConflicts(t *testing.T) {
	c := fullSampleADContract()
	meta := ADMarkdownMeta{
		ProjectID:   "pb77f",
		ProjectName: "GinSpace 实测",
		UnitID:      "pbc-a563fb24",
		UnitName:    "物联接入域",
		Version:     "1.0.2",
		RunID:       "adrun-demo123",
		By:          "x-architect",
		At:          "2026-12-25T03:02:01Z",
		Authorized:  true,
		GrantID:     "grant-001",
	}
	md1 := RenderADMarkdown(c, meta)
	md2 := RenderADMarkdown(c, meta)
	if md1 != md2 {
		t.Fatal("RenderADMarkdown 必须字节级确定性一致")
	}
	if !IsGeneratedADMarkdown(md1) {
		t.Fatalf("应识别为自动派生 Markdown，首行=%q", adMarkdownFirstNonEmptyLine(md1))
	}
	dig, ok := ADMarkdownGeneratedDigest(md1)
	if !ok || dig != ADStructureDigest(c) {
		t.Fatalf("生成摘要应与 ADStructureDigest 一致：got=%q want=%q", dig, ADStructureDigest(c))
	}

	// 验证全 13 章节、关键字段与三类 Mermaid 图均无丢失
	mustContain := []string{
		"## 1. 文档元信息与上游追溯指纹",
		"## 2. 宏观战略与 PBC 边界",
		"## 3. 业务事实与需求基线",
		"## 4. 四色领域概念模型",
		"## 5. PBC 技术架构与资源归属",
		"## 6. DDD 战术领域模型",
		"## 7. 物理数据模型与迁移",
		"## 8. 接口契约（南北向 / 东西向）",
		"## 9. 事件契约与可靠投递规范",
		"## 10. 交互时序（系统跨域 / PBC 域内）",
		"## 11. 验收设计（AT 用例、活动流与追溯矩阵）",
		"## 12. 架构决策记录（ADR）",
		"## 13. 待确认问题与对象级确认台账",
		"sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"REQ-001", "ACT-018", "SCN-001", "RUL-001", "OQ-001",
		"DOM-001", "SUB-001", "CTX-001", "MAP-001", "PBC-001", "CON-001", "CREL-001",
		"CMP-001", "DST-001", "MW-001", "DEP-001",
		"AGG-001", "ENT-001", "VO-001", "VO-002", "CMD-001", "INV-001", "ST-001", "DSV-001", "DEV-001", "LEGACY-E1",
		"TBL-001", "TBL-002", "COL-001", "IDX-001", "IDX-002", "CONS-002", "CONS-003", "MIG-001",
		"API-01", "API-02", "E_DUP 设备编码重复", "ASPC-01",
		"EVT-001", "EVT-002", "ESPC-01", "iot.dlq.device.registered", "指数退避5次",
		"SSEQ-001", "PSEQ-001", "UC-001", "AF-001", "AT-001", "idempotency",
		"ADR-001", "ADO-002", "保护主数据边界",
		"```mermaid\nstateDiagram-v2",
		"```mermaid\nerDiagram",
		"```mermaid\nsequenceDiagram",
		"接入认证\\|数据处理", // 表格管道符转义
	}
	for _, needle := range mustContain {
		if !strings.Contains(md1, needle) {
			t.Errorf("渲染结果缺少关键内容 %q", needle)
		}
	}

	// 验证 ResolveADStructure 对自动派生 MD 零误报冲突
	ver := Version{T: AD, V: "1.0.2", MD: md1, Structured: &c}
	res := ResolveADStructure("pbc-a563fb24", ver)
	if len(res.Conflicts) != 0 {
		t.Fatalf("自动派生 MD 不应触发假 ADMarkdownConflicts，实得 %+v", res.Conflicts)
	}

	// 人工改写 MD（追加未收录接口并删去/改坏标记或与结构不符）必须恢复冲突检测
	tampered := strings.Replace(md1, dig, "sha256:0000000000000000000000000000000000000000000000000000000000000000", 1) +
		"\n\n| DELETE | `/api/iot/extra-manual` | 手工追加 | — | — | — |\n"
	resTampered := ResolveADStructure("pbc-a563fb24", Version{T: AD, V: "1.0.2", MD: tampered, Structured: &c})
	if len(resTampered.Conflicts) == 0 {
		t.Fatal("人工修改 MD 后摘要不再匹配，应恢复 ADMarkdownConflicts 检测")
	}
}

func TestExtractADStructureSkipsFencedCodeBlocks(t *testing.T) {
	md := `# 示例 AD
## 接口
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | /api/real | 真实接口 |

## 时序
` + "```mermaid\nsequenceDiagram\n  A->>B: POST /api/in-mermaid-fence\n  Note over A,B: 事件 `fence.fake.topic`\n```" + `
`
	c, _ := ExtractADStructure(md, "1.0.1")
	if len(c.APIs) != 1 || c.APIs[0].Path != "/api/real" {
		t.Fatalf("围栏代码块中的路径不应被抽取，实得 %+v", c.APIs)
	}
	if len(c.Events) != 0 {
		t.Fatalf("围栏代码块中的主题不应被抽取，实得 %+v", c.Events)
	}
}

func TestEffectiveADMarkdownAndMacroRenderer(t *testing.T) {
	c := fullSampleADContract()
	// 1) 手写 MD 优先
	if got := EffectiveADMarkdown(Version{T: AD, V: "1.0.1", MD: "# 手工正文", Structured: &c}, ADMarkdownMeta{}); got != "# 手工正文" {
		t.Fatalf("已有 MD 时必须原样返回，实得 %q", got)
	}
	// 2) 空 MD + 详细结构兜底渲染
	if got := EffectiveADMarkdown(Version{T: AD, V: "1.0.2", Structured: &c}, ADMarkdownMeta{UnitName: "物联接入域"}); !strings.Contains(got, "## 8. 接口契约") {
		t.Fatalf("空 MD 存量详细 AD 应兜底渲染完整 Markdown")
	}
	// 3) 宏观骨架不作为有效详细 AD 正文返回
	skel := ADContract{SchemaVersion: 2, StageScope: ADStageScopeMacroSkeleton, PBCs: []ADPBC{{ID: "PBC-001", Name: "物联接入域"}}}
	if got := EffectiveADMarkdown(Version{T: AD, V: "1.0.1", Structured: &skel}, ADMarkdownMeta{}); got != "" {
		t.Fatalf("macro_skeleton 不应通过 EffectiveADMarkdown 冒充详细 AD，实得 %d 字节", len(got))
	}
	// 4) 项目宏观 AD 渲染
	macroMD := RenderProjectMacroADMarkdown(c, ADMarkdownMeta{ProjectID: "pb77f", ProjectName: "GinSpace", RunID: "adrun-macro001", Version: "v0.1"})
	if !strings.Contains(macroMD, "项目级宏观架构设计") || !strings.Contains(macroMD, "```mermaid\nflowchart LR") {
		t.Fatalf("项目宏观 AD 渲染结果不完整：%s", macroMD)
	}
}
