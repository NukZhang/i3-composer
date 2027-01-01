package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 分阶段设计的输出字段契约（Gitee #IL48ZS 模型 CLI / T3 提示修复）。
//
// 为什么集中一处：阶段提示词只列块名时，真实模型会自拟字段名（例如用
// boundedContextId 代替 contextId、用 fourColorSemantic 代替 color），
// 校验闸看不懂只能把阶段拦在 blocked。这里把每个允许块的精确 JSON 字段名、
// 类型、必填/可选、枚举、引用与嵌套结构集中定义，阶段提示与定点修正请求
// 都从同一份契约渲染；单测用反射把这份契约与结构体的 json tag 对齐，
// 多一个字段、少一个字段或写错字段名都会失败。

type adContractFieldDoc struct {
	Name     string
	Type     string
	Required bool
	Note     string
}

type adContractChildDoc struct {
	Field  string
	Object string
	// Single=true 时字段是单个对象（如 meta.source）；否则是对象数组。
	Single bool
}

type adContractObjectDoc struct {
	GoName   string
	Sample   any
	Meta     bool
	IDPrefix string
	Fields   []adContractFieldDoc
	Children []adContractChildDoc
}

type adContractBlockDoc struct {
	Block    string
	Object   string
	Required bool // 是否该阶段必产块（仅作说明，真实来源是 adDesignStageSpecs）
}

func adField(name, typ string, required bool, note string) adContractFieldDoc {
	return adContractFieldDoc{Name: name, Type: typ, Required: required, Note: note}
}

var adContractObjects = map[string]adContractObjectDoc{
	"meta": {
		GoName: "ADMeta",
		Sample: ADMeta{},
		Fields: []adContractFieldDoc{
			adField("provenance", "string", false, "可选，枚举 `source_fact` | `derived` | `open_question`；空表示未标注"),
			adField("confidence", "number", false, "可选，0-1；0 表示未给出"),
			adField("decisionStatus", "string", false, "可选，枚举 `proposed` | `confirmed` | `rejected` | `open`；空表示未到决策"),
			adField("source", "object", false, "可选，来源定位对象，字段见嵌套对象 `ADSourceLoc`"),
			adField("version", "string", false, "可选，设计版本号"),
			adField("confirmedBy", "string", false, "可选，对象级确认人"),
			adField("confirmedAt", "string", false, "可选，对象级确认时间"),
		},
		Children: []adContractChildDoc{{Field: "source", Object: "sourceLoc", Single: true}},
	},
	"sourceLoc": {
		GoName: "ADSourceLoc",
		Sample: ADSourceLoc{},
		Fields: []adContractFieldDoc{
			adField("file", "string", false, "可选，来源文件/版本"),
			adField("section", "string", false, "可选，章节标题"),
			adField("anchor", "string", false, "可选，锚点"),
			adField("quote", "string", false, "可选，原文引文"),
			adField("lineStart", "integer", false, "可选，起始行号（1 起）"),
			adField("lineEnd", "integer", false, "可选，结束行号（含两端）"),
		},
	},

	// ---------- B 阶段：战略模型 ----------
	"domain": {
		GoName: "ADDomain", Sample: ADDomain{}, Meta: true, IDPrefix: "DOM",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `DOM`，如 `DOM-001`"),
			adField("name", "string", true, "顶层业务领域名称（不能是数据库/中间件等技术组件）"),
		},
	},
	"subdomain": {
		GoName: "ADSubdomain", Sample: ADSubdomain{}, Meta: true, IDPrefix: "SUB",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `SUB`，如 `SUB-001`"),
			adField("name", "string", true, "子域名称"),
			adField("kind", "string", false, "可选，枚举 `core` | `supporting` | `generic`"),
			adField("domainId", "string", true, "必填引用：上级领域 ID，必须在 `domains` 中存在（缺失报 `SUBDOMAIN_DOMAIN_MISSING`）"),
		},
	},
	"boundedContext": {
		GoName: "ADBoundedContext", Sample: ADBoundedContext{}, Meta: true, IDPrefix: "CTX",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `CTX`，如 `CTX-001`"),
			adField("name", "string", true, "限界上下文名称"),
			adField("subdomainId", "string", true, "必填引用：所属子域 ID，必须在 `subdomains` 中存在"),
		},
	},
	"contextMapping": {
		GoName: "ADContextMapping", Sample: ADContextMapping{}, Meta: true, IDPrefix: "MAP",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `MAP`，如 `MAP-001`"),
			adField("fromContextId", "string", true, "上游上下文 ID（提供方/权威数据源/Upstream；字段名是 `fromContextId`，不是 from/to）"),
			adField("toContextId", "string", true, "下游上下文 ID（消费方/依赖方/Downstream，即下游依赖上游；字段名是 `toContextId`，不是 from/to）"),
			adField("kind", "string", false, "可选，DDD 映射模式：`customer_supplier` / `conformist` / `acl` / `open_host` / `published_language` / `shared_kernel` / `partnership`"),
		},
	},
	"pbc": {
		GoName: "ADPBC", Sample: ADPBC{}, Meta: true, IDPrefix: "PBC",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `PBC`，如 `PBC-001`"),
			adField("name", "string", true, "PBC 名称"),
			adField("responsibility", "string", true, "职责（字符串，不是字符串数组）"),
			adField("boundary", "string", false, "可选，边界说明"),
			adField("contextId", "string", true, "必填引用：归属的限界上下文 ID（字段名是 `contextId`，不是 boundedContextId；缺失报 `PBC_CONTEXT_MISSING`）"),
			adField("deploymentId", "string", false, "可选引用：部署单元 ID"),
			adField("dependsOnPbcIds", "string[]", false, "可选引用数组：当前 PBC（依赖方/下游）所依赖的上游 PBC ID（与 contextMappings 的上游→下游方向互补一致）"),
			adField("capabilityRefs", "string[]", false, "可选引用数组：归属本 PBC 的需求/能力 ID 清单（如 REQ-030）"),
		},
	},
	"concept": {
		GoName: "ADConcept", Sample: ADConcept{}, Meta: true, IDPrefix: "CON",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `CON`，如 `CON-001`"),
			adField("name", "string", true, "领域概念名称"),
			adField("definition", "string", false, "可选，概念定义"),
			adField("color", "string", true, "必填，四色语义枚举 `moment_interval` | `role` | `party_place_thing` | `description`；阶段 B 必须为每个概念指定四色语义，不得留空，不要写 pink/yellow/green/blue 等颜色词"),
			adField("domainId", "string", false, "引用：所属领域 ID；与 `contextId` 至少写一个"),
			adField("contextId", "string", false, "引用：所属上下文 ID；与 `domainId` 至少写一个（都没有报 `CONCEPT_ORPHAN`）"),
		},
	},
	"conceptRelation": {
		GoName: "ADConceptRelation", Sample: ADConceptRelation{}, Meta: true, IDPrefix: "CREL",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `CREL`，如 `CREL-001`"),
			adField("fromConceptId", "string", true, "关系起点概念 ID（字段名是 `fromConceptId`，不是 from/source）"),
			adField("toConceptId", "string", true, "关系终点概念 ID（字段名是 `toConceptId`，不是 to/target）"),
			adField("kind", "string", false, "可选，关系类型（推荐中文业务动词如 `包含 · 1:N`，或常见英文谓词如 `contains` / `triggers`）"),
			adField("cnLabel", "string", false, "可选，关系中文展示名（当 `kind` 为英文谓词时可显式给出中文动词，如 `包含`、`转为`）"),
		},
	},

	// ---------- C 阶段：战术模型 ----------
	"aggregate": {
		GoName: "ADAggregate", Sample: ADAggregate{}, Meta: true, IDPrefix: "AGG",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `AGG`，如 `AGG-001`"),
			adField("name", "string", true, "聚合名称"),
			adField("root", "string", true, "聚合根（实体名，或与聚合同名；缺失报 `AGGREGATE_ROOT_MISSING`）"),
			adField("pbcId", "string", true, "必填引用：所属 PBC ID（缺失报 `AGGREGATE_PBC_MISSING`）"),
			adField("contextId", "string", false, "可选引用：所属上下文 ID"),
			adField("responsibility", "string", false, "可选，业务职责"),
			adField("identity", "string", false, "可选，业务身份标识（同一身份不应挂在多个聚合上）"),
			adField("lifecycle", "string", false, "可选，生命周期状态或状态演化说明"),
			adField("entities", "object[]", true, "聚合内实体数组，至少一个；元素字段见嵌套对象 `ADAggregateEntity`"),
			adField("valueObjects", "object[]", false, "聚合内值对象数组；元素字段见嵌套对象 `ADValueObject`"),
			adField("commands", "object[]", false, "聚合内命令数组；元素需写 `ruleIds`，见 `ADCommand`"),
			adField("invariants", "object[]", false, "聚合内不变量数组；元素需写 `ruleIds`，见 `ADInvariant`"),
			adField("stateMachine", "object[]", false, "状态迁移数组；元素需写 `ruleId`，见 `ADStateTransition`"),
			adField("domainServices", "object[]", false, "聚合内领域服务数组；见 `ADDomainService`"),
			adField("domainEvents", "object[]", false, "聚合内领域事件数组；见 `ADDomainEvent`"),
		},
		Children: []adContractChildDoc{
			{Field: "entities", Object: "aggregateEntity"},
			{Field: "valueObjects", Object: "valueObject"},
			{Field: "commands", Object: "command"},
			{Field: "invariants", Object: "invariant"},
			{Field: "stateMachine", Object: "stateTransition"},
			{Field: "domainServices", Object: "domainService"},
			{Field: "domainEvents", Object: "domainEvent"},
		},
	},
	"aggregateEntity": {
		GoName: "ADAggregateEntity", Sample: ADAggregateEntity{}, Meta: true, IDPrefix: "ENT",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `ENT`，如 `ENT-001`"),
			adField("name", "string", true, "实体名"),
			adField("responsibility", "string", false, "可选，实体业务职责"),
			adField("identity", "string", false, "可选，实体身份标识"),
			adField("lifecycle", "string", false, "可选，实体生命周期"),
			adField("fields", "object[]", false, "字段数组；元素见嵌套对象 `ADField`"),
		},
		Children: []adContractChildDoc{{Field: "fields", Object: "field"}},
	},
	"field": {
		GoName: "ADField", Sample: ADField{},
		Fields: []adContractFieldDoc{
			adField("name", "string", true, "字段名"),
			adField("type", "string", false, "可选，字段类型"),
			adField("required", "boolean", false, "可选，是否必填"),
		},
	},
	"valueObject": {
		GoName: "ADValueObject", Sample: ADValueObject{}, Meta: true, IDPrefix: "VO",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `VO`，如 `VO-001`"),
			adField("name", "string", true, "值对象名"),
			adField("responsibility", "string", false, "可选，值对象业务职责"),
			adField("identity", "string", false, "可选，值对象身份标识"),
			adField("lifecycle", "string", false, "可选，值对象生命周期"),
			adField("fields", "object[]", false, "字段数组；元素见嵌套对象 `ADField`"),
		},
		Children: []adContractChildDoc{{Field: "fields", Object: "field"}},
	},
	"command": {
		GoName: "ADCommand", Sample: ADCommand{}, Meta: true, IDPrefix: "CMD",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `CMD`，如 `CMD-001`"),
			adField("name", "string", true, "命令名"),
			adField("ruleIds", "string[]", true, "必填引用数组：业务规则 ID（来自 `businessRules`），如 `RUL-001`"),
		},
	},
	"invariant": {
		GoName: "ADInvariant", Sample: ADInvariant{}, Meta: true, IDPrefix: "INV",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `INV`，如 `INV-001`"),
			adField("statement", "string", true, "不变量陈述"),
			adField("ruleIds", "string[]", true, "必填引用数组：业务规则 ID；为空报 `INVARIANT_RULE_MISSING`"),
		},
	},
	"stateTransition": {
		GoName: "ADStateTransition", Sample: ADStateTransition{}, Meta: true, IDPrefix: "ST",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `ST`，如 `ST-001`"),
			adField("from", "string", true, "起始状态"),
			adField("to", "string", true, "目标状态"),
			adField("event", "string", false, "可选，触发事件"),
			adField("ruleId", "string", true, "必填引用：业务规则 ID（字段名是单数 `ruleId`，不是 ruleIds）；为空报 `STATE_TRANSITION_RULE_MISSING`"),
		},
	},
	"domainService": {
		GoName: "ADDomainService", Sample: ADDomainService{}, Meta: true, IDPrefix: "DSV",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `DSV`，如 `DSV-001`"),
			adField("name", "string", true, "领域服务名"),
		},
	},
	"domainEvent": {
		GoName: "ADDomainEvent", Sample: ADDomainEvent{}, Meta: true, IDPrefix: "DEV",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `DEV`，如 `DEV-001`"),
			adField("name", "string", true, "领域事件名"),
			adField("topic", "string", false, "可选，事件主题"),
		},
	},

	// ---------- D 阶段：技术投影 ----------
	"component": {
		GoName: "ADComponent", Sample: ADComponent{},
		Fields: []adContractFieldDoc{
			adField("name", "string", true, "组件名称"),
			adField("type", "string", false, "可选，组件类型"),
			adField("responsibility", "string", false, "可选，职责"),
			adField("port", "integer", false, "可选，监听端口；0 表示无独立端口"),
			adField("id", "string", true, "稳定 ID，前缀 `CMP`，如 `CMP-001`"),
			adField("ownerPbcId", "string", true, "必填引用：所属 PBC ID（v2 下缺失报 `PBC_RESOURCE_NO_OWNER`）"),
		},
	},
	"datastore": {
		GoName: "ADDatastore", Sample: ADDatastore{}, Meta: true, IDPrefix: "DST",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `DST`，如 `DST-001`"),
			adField("name", "string", true, "数据存储名称"),
			adField("kind", "string", false, "可选，类型，如 `postgres` / `mysql`"),
			adField("ownerPbcId", "string", false, "引用：所属 PBC ID；与 `ownerComponentId` 至少写一个（否则报 `PBC_RESOURCE_NO_OWNER`）"),
			adField("ownerComponentId", "string", false, "引用：所属组件 ID；与 `ownerPbcId` 至少写一个"),
		},
	},
	"middleware": {
		GoName: "ADMiddleware", Sample: ADMiddleware{}, Meta: true, IDPrefix: "MW",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `MW`，如 `MW-001`"),
			adField("name", "string", true, "中间件名称"),
			adField("kind", "string", false, "可选，类型，如 `kafka` / `redis`"),
			adField("ownerPbcId", "string", false, "引用：所属 PBC ID；与 `ownerComponentId` 至少写一个（否则报 `PBC_RESOURCE_NO_OWNER`）"),
			adField("ownerComponentId", "string", false, "引用：所属组件 ID；与 `ownerPbcId` 至少写一个"),
		},
	},
	"deployment": {
		GoName: "ADDeployment", Sample: ADDeployment{}, Meta: true, IDPrefix: "DEP",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `DEP`，如 `DEP-001`"),
			adField("name", "string", true, "部署单元名称"),
			adField("kind", "string", false, "可选，枚举 `service` | `job` | `gateway` | `static`"),
			adField("pbcId", "string", false, "引用：所属 PBC ID"),
			adField("componentIds", "string[]", false, "可选引用数组：包含的组件 ID"),
		},
	},
	"api": {
		GoName: "ADAPI", Sample: ADAPI{}, Meta: true, IDPrefix: "API",
		Fields: []adContractFieldDoc{
			adField("name", "string", false, "可选，接口名称"),
			adField("method", "string", true, "必填，HTTP 方法大写，如 `GET` / `POST`"),
			adField("path", "string", true, "必填，路径以 `/` 开头"),
			adField("request", "string", true, "必填，入参摘要（不能与 response 都留空；缺失 block 要补）"),
			adField("response", "string", true, "必填，出参摘要（不能与 request 都留空；缺失 block 要补）"),
			adField("errors", "object[]", false, "可选，错误码数组；元素字段见嵌套对象 `ADApiError`"),
			adField("id", "string", true, "稳定 ID，前缀 `API`，如 `API-001`"),
			adField("direction", "string", true, "必填方向枚举 `north_south`（仅端/角色访问服务端）| `east_west`（PBC 间调用及外部后端系统集成，如主数据同步/SAP/网关）（缺失报 `API_DIRECTION_MISSING`；方向错配报 `API_DIRECTION_MISMATCH`）"),
			adField("providerPbcId", "string", false, "引用：提供方 PBC ID"),
			adField("providerComponentId", "string", false, "引用：提供方组件 ID"),
			adField("consumers", "string[]", false, "可选引用数组：north_south 仅写用户端/角色 ID（ACT-xxx），east_west 写消费方 PBC ID（PBC-xxx）或外部后端集成系统 ID（ACT-xxx）"),
			adField("schema", "string", false, "可选，契约 Schema 引用"),
		},
		Children: []adContractChildDoc{{Field: "errors", Object: "apiError"}},
	},
	"apiError": {
		GoName: "ADApiError", Sample: ADApiError{},
		Fields: []adContractFieldDoc{
			adField("code", "string", true, "错误码"),
			adField("meaning", "string", false, "可选，错误含义"),
		},
	},
	"event": {
		GoName: "ADEvent", Sample: ADEvent{}, Meta: true, IDPrefix: "EVT",
		Fields: []adContractFieldDoc{
			adField("name", "string", false, "可选，事件名称"),
			adField("topic", "string", true, "必填，事件主题"),
			adField("direction", "string", true, "必填方向枚举 `pub` | `sub`"),
			adField("payload", "string", false, "可选，载荷摘要"),
			adField("id", "string", true, "稳定 ID，前缀 `EVT`，如 `EVT-001`"),
			adField("producerPbcId", "string", false, "引用：发布方 PBC ID（发布记录必填）"),
			adField("producerComponentId", "string", false, "引用：发布方组件 ID"),
			adField("consumers", "string[]", false, "可选引用数组：消费方 PBC ID"),
			adField("schema", "string", false, "可选，载荷 Schema 引用"),
		},
	},
	"apiSpec": {
		GoName: "ADAPISpec", Sample: ADAPISpec{}, Meta: true, IDPrefix: "ASPC",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `ASPC`，如 `ASPC-001`"),
			adField("apiId", "string", true, "必填，接口键 `METHOD 空格 路径`，必须与 `apis` 中某条接口的 method+path 对上（如 `POST /api/acceptance/submit`）"),
			adField("direction", "string", false, "方向枚举 `north_south` | `east_west`，与同接口键的方向必须一致（缺失报 `API_DIRECTION_MISSING`；方向错配报 `API_DIRECTION_MISMATCH`）"),
			adField("ownerPbcId", "string", false, "引用：归属 PBC ID；与 `ownerComponentId` 至少写一个（否则报 `PBC_RESOURCE_NO_OWNER`）"),
			adField("ownerComponentId", "string", false, "引用：归属组件 ID；与 `ownerPbcId` 至少写一个"),
			adField("consumerPbcIds", "string[]", false, "可选引用数组：east_west 写消费方 PBC ID（PBC-xxx）或外部后端集成系统 ID（ACT-xxx）；north_south 留空或写用户端/角色 ID（ACT-xxx）"),
			adField("version", "string", false, "可选，接口版本"),
			adField("schema", "string", false, "可选，契约 Schema 引用"),
		},
	},
	"eventSpec": {
		GoName: "ADEventSpec", Sample: ADEventSpec{}, Meta: true, IDPrefix: "ESPC",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `ESPC`，如 `ESPC-001`"),
			adField("topic", "string", true, "必填事件主题（缺失报 `RELATION_ENDPOINT_MISSING`）；订阅的主题必须有同主题 pub 记录（否则报 `EVENT_NO_PRODUCER`）"),
			adField("direction", "string", true, "必填方向枚举 `pub` | `sub`"),
			adField("producerPbcId", "string", false, "引用：发布方 PBC ID（`direction=pub` 时必填）"),
			adField("ownerComponentId", "string", false, "引用：归属组件 ID"),
			adField("consumerPbcIds", "string[]", false, "可选引用数组：消费方 PBC ID"),
			adField("version", "string", false, "可选，事件契约版本"),
			adField("schema", "string", false, "可选，载荷 Schema 引用"),
			adField("idempotencyKey", "string", false, "可选，消费端幂等去重键（如 eventId/bizKey）"),
			adField("retryPolicy", "string", false, "可选，消费失败重试与退避策略"),
			adField("orderingKey", "string", false, "可选，分区保序键（如 aggregateId/deviceId）"),
			adField("dlqTopic", "string", false, "可选，重试超限后的死信队列主题"),
		},
	},
	"table": {
		GoName: "ADTable", Sample: ADTable{}, Meta: true, IDPrefix: "TBL",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `TBL`，如 `TBL-001`"),
			adField("name", "string", true, "表名"),
			adField("cnName", "string", false, "表中文业务名称（可选，如 设备台账、空间节点）"),
			adField("aggregateId", "string", true, "必填引用：所属聚合 ID（缺失报 `TABLE_AGGREGATE_MISSING`）"),
			adField("pbcId", "string", true, "必填引用：所属 PBC ID；必须与 `aggregateId` 指向聚合的 `pbcId` 相同（否则报 `TABLE_PBC_MISMATCH`）"),
			adField("columns", "object[]", true, "列数组；元素见 `ADColumn`"),
			adField("indexes", "object[]", false, "表内索引数组；元素见 `ADIndex`"),
			adField("constraints", "object[]", false, "表内约束数组；元素见 `ADConstraint`"),
		},
		Children: []adContractChildDoc{
			{Field: "columns", Object: "column"},
			{Field: "indexes", Object: "index"},
			{Field: "constraints", Object: "constraint"},
		},
	},
	"column": {
		GoName: "ADColumn", Sample: ADColumn{}, Meta: true, IDPrefix: "COL",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `COL`，如 `COL-001`"),
			adField("name", "string", true, "列名"),
			adField("type", "string", false, "可选，列类型"),
			adField("nullable", "boolean", false, "可选，是否可空"),
			adField("primaryKey", "boolean", false, "可选，是否主键"),
		},
	},
	"index": {
		GoName: "ADIndex", Sample: ADIndex{}, Meta: true, IDPrefix: "IDX",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `IDX`，如 `IDX-001`"),
			adField("name", "string", true, "索引名"),
			adField("columns", "string[]", true, "列名数组（写表里的列名，不是列 ID）"),
			adField("unique", "boolean", false, "可选，是否唯一索引"),
			adField("where", "string", false, "部分唯一索引谓词"),
		},
	},
	"constraint": {
		GoName: "ADConstraint", Sample: ADConstraint{}, Meta: true, IDPrefix: "CONS",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `CONS`，如 `CONS-001`"),
			adField("name", "string", false, "可选，约束名"),
			adField("expression", "string", false, "检查约束表达式"),
			adField("where", "string", false, "排斥约束谓词"),
			adField("range", "string[]", false, "排斥时间区间的起止列"),
			adField("kind", "string", false, "可选，约束类型：`primary` | `unique` | `foreign_key` | `check` | `exclude`（同 PBC 关联表必须用 `foreign_key` 表达 ER 关系）"),
			adField("columns", "string[]", false, "约束涉及的源列名数组；`foreign_key` 必填，如 `[\"device_id\"]`"),
			adField("refTable", "string", false, "外键引用的目标表名或表 ID；`foreign_key` 必填，如 `device`"),
			adField("refColumns", "string[]", false, "外键引用的目标列名数组；`foreign_key` 必填，如 `[\"id\"]`"),
			adField("cardinality", "string", false, "关系基数：`1:1` | `N:1` | `1:N` | `N:M`；`foreign_key` 必填，用于在 ER 图展示表关系基数"),
		},
	},
	"migration": {
		GoName: "ADMigration", Sample: ADMigration{}, Meta: true, IDPrefix: "MIG",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `MIG`，如 `MIG-001`"),
			adField("name", "string", true, "迁移名"),
			adField("tableIds", "string[]", false, "可选引用数组：关联的表 ID"),
		},
	},
	"systemSequence": {
		GoName: "ADSystemSequence", Sample: ADSystemSequence{}, Meta: true, IDPrefix: "SSEQ",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `SSEQ`，如 `SSEQ-001`"),
			adField("name", "string", true, "时序名称"),
			adField("scenarioId", "string", false, "引用：业务场景 ID（来自 `scenarios`）"),
			adField("messages", "object[]", true, "消息数组；元素见嵌套对象 `ADSequenceMessage`"),
		},
		Children: []adContractChildDoc{{Field: "messages", Object: "sequenceMessage"}},
	},
	"pbcSequence": {
		GoName: "ADPBCSequence", Sample: ADPBCSequence{}, Meta: true, IDPrefix: "PSEQ",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `PSEQ`，如 `PSEQ-001`"),
			adField("name", "string", true, "时序名称"),
			adField("pbcId", "string", true, "必填引用：所属 PBC ID"),
			adField("scenarioId", "string", false, "引用：业务场景 ID（来自 `scenarios`）"),
			adField("messages", "object[]", true, "消息数组；元素见嵌套对象 `ADSequenceMessage`"),
		},
		Children: []adContractChildDoc{{Field: "messages", Object: "sequenceMessage"}},
	},
	"sequenceMessage": {
		GoName: "ADSequenceMessage", Sample: ADSequenceMessage{}, Meta: true, IDPrefix: "MSG",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `MSG`，如 `MSG-001`"),
			adField("from", "string", true, "必填，消息起点（参与者/组件/PBC 的稳定 ID）"),
			adField("to", "string", true, "必填，消息终点（参与者/组件/PBC 的稳定 ID）"),
			adField("kind", "string", false, "可选，枚举 `sync` | `async`"),
			adField("ref", "string", false, "可选，接口键 `METHOD 路径` 或事件主题"),
			adField("branch", "string", false, "可选，分支/条件说明"),
		},
	},

	// ---------- E/F 阶段：AT 推导与收敛 ----------
	"useCase": {
		GoName: "ADUseCase", Sample: ADUseCase{}, Meta: true, IDPrefix: "UC",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `UC`，如 `UC-001`"),
			adField("name", "string", true, "用例名称"),
			adField("actorIds", "string[]", true, "引用数组：参与者 ID（来自 `actors`）"),
			adField("requirementIds", "string[]", true, "引用数组：需求 ID（来自 `requirements`）"),
		},
	},
	"activityFlow": {
		GoName: "ADActivityFlow", Sample: ADActivityFlow{}, Meta: true, IDPrefix: "AF",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `AF`，如 `AF-001`"),
			adField("name", "string", true, "活动流名称"),
			adField("useCaseId", "string", true, "必填引用：所属用例 ID"),
			adField("steps", "string[]", true, "步骤文本数组"),
		},
	},
	"acceptanceScenario": {
		GoName: "ADAcceptanceScenario", Sample: ADAcceptanceScenario{}, Meta: true, IDPrefix: "AT",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `AT`，如 `AT-001`"),
			adField("name", "string", true, "验收场景名称"),
			adField("given", "string", true, "Given 前提条件"),
			adField("when", "string", true, "When 触发动作"),
			adField("then", "string", true, "Then 可观察结果"),
			adField("useCaseId", "string", true, "必填引用：所属用例 ID（缺失报 `AT_SCENARIO_NO_REFERENCE`）"),
			adField("requirementIds", "string[]", true, "必填引用数组：覆盖的需求 ID（缺失报 `AT_SCENARIO_NO_REFERENCE`）"),
		},
	},
	"traceLink": {
		GoName: "ADTraceLink", Sample: ADTraceLink{}, Meta: true,
		Fields: []adContractFieldDoc{
			adField("fromType", "string", true, "起点对象类型，如 `requirement` / `useCase` / `acceptanceScenario` / `aggregate` / `table` / `api` / `event`"),
			adField("fromId", "string", true, "起点对象稳定 ID"),
			adField("toType", "string", true, "终点对象类型，同 fromType 取值"),
			adField("toId", "string", true, "终点对象稳定 ID"),
		},
	},
	"openQuestion": {
		GoName: "ADOpenQuestion", Sample: ADOpenQuestion{}, Meta: true, IDPrefix: "OQ",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `OQ`，如 `OQ-001`"),
			adField("question", "string", true, "待确认问题"),
			adField("options", "string[]", false, "可选，候选项数组"),
			adField("blocksAuthorization", "boolean", false, "可选，是否阻止授权；非必要不要设为 true"),
			adField("refs", "string[]", false, "可选引用数组：相关对象 ID"),
		},
	},
	"decision": {
		GoName: "ADDecision", Sample: ADDecision{}, Meta: true, IDPrefix: "ADR",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "稳定 ID，前缀 `ADR`，如 `ADR-001`"),
			adField("kind", "string", true, "必填类别枚举 `pbc_boundary` | `aggregate_consistency` | `sync_async` | `data_ownership`"),
			adField("title", "string", true, "一句能独立读懂的决策标题"),
			adField("status", "string", true, "必填枚举 `proposed` | `accepted` | `rejected` | `superseded` | `open`；本阶段关键决策写 `accepted`（已接受时 options/choice/rationale 必填）"),
			adField("requirementIds", "string[]", true, "依据的需求 ID 数组（来自 `requirements`），至少一条"),
			adField("constraints", "string[]", false, "可选，依据的约束（合规、性能、外部系统能力等，文字）"),
			adField("options", "object[]", true, "候选方案数组，至少两个；元素字段见嵌套对象 `ADDecisionOption`，每个带 pros/cons"),
			adField("choice", "string", true, "选中的方案（写方案 id 或名称）"),
			adField("rationale", "string", true, "取舍理由，回指需求或约束"),
			adField("consequences", "string[]", true, "后果（对构建、运维、数据、测试的影响），至少一条"),
			adField("affects", "string[]", true, "受影响的真实稳定 ID（PBC / 聚合 / 接口 / 事件 / 表）；必须全部存在于本契约，不得写不存在对象"),
			adField("supersededBy", "string", false, "可选：取代它的决策 ID；没有就留空"),
		},
		Children: []adContractChildDoc{{Field: "options", Object: "decisionOption"}},
	},
	"decisionOption": {
		GoName: "ADDecisionOption", Sample: ADDecisionOption{}, Meta: true, IDPrefix: "ADO",
		Fields: []adContractFieldDoc{
			adField("id", "string", true, "方案 ID，前缀 `ADO`，如 `ADO-001`"),
			adField("name", "string", true, "方案名称"),
			adField("pros", "string[]", false, "优点数组"),
			adField("cons", "string[]", false, "缺点数组"),
		},
	},
}

var adContractBlocks = map[string]adContractBlockDoc{
	"domains":             {Block: "domains", Object: "domain"},
	"subdomains":          {Block: "subdomains", Object: "subdomain"},
	"boundedContexts":     {Block: "boundedContexts", Object: "boundedContext"},
	"contextMappings":     {Block: "contextMappings", Object: "contextMapping"},
	"pbcs":                {Block: "pbcs", Object: "pbc"},
	"concepts":            {Block: "concepts", Object: "concept"},
	"conceptRelations":    {Block: "conceptRelations", Object: "conceptRelation"},
	"aggregates":          {Block: "aggregates", Object: "aggregate"},
	"valueObjects":        {Block: "valueObjects", Object: "valueObject"},
	"domainServices":      {Block: "domainServices", Object: "domainService"},
	"commands":            {Block: "commands", Object: "command"},
	"invariants":          {Block: "invariants", Object: "invariant"},
	"stateTransitions":    {Block: "stateTransitions", Object: "stateTransition"},
	"domainEvents":        {Block: "domainEvents", Object: "domainEvent"},
	"components":          {Block: "components", Object: "component"},
	"datastores":          {Block: "datastores", Object: "datastore"},
	"middleware":          {Block: "middleware", Object: "middleware"},
	"deployments":         {Block: "deployments", Object: "deployment"},
	"apis":                {Block: "apis", Object: "api"},
	"events":              {Block: "events", Object: "event"},
	"apiSpecs":            {Block: "apiSpecs", Object: "apiSpec"},
	"eventSpecs":          {Block: "eventSpecs", Object: "eventSpec"},
	"tables":              {Block: "tables", Object: "table"},
	"indexes":             {Block: "indexes", Object: "index"},
	"constraints":         {Block: "constraints", Object: "constraint"},
	"migrations":          {Block: "migrations", Object: "migration"},
	"systemSequences":     {Block: "systemSequences", Object: "systemSequence"},
	"pbcSequences":        {Block: "pbcSequences", Object: "pbcSequence"},
	"useCases":            {Block: "useCases", Object: "useCase"},
	"activityFlows":       {Block: "activityFlows", Object: "activityFlow"},
	"acceptanceScenarios": {Block: "acceptanceScenarios", Object: "acceptanceScenario"},
	"traceLinks":          {Block: "traceLinks", Object: "traceLink"},
	"openQuestions":       {Block: "openQuestions", Object: "openQuestion"},
	"decisions":           {Block: "decisions", Object: "decision"},
}

// adContractFieldLine 渲染一条字段契约行；格式固定，供测试解析字段集合。
func adContractFieldLine(f adContractFieldDoc) string {
	req := "可选"
	if f.Required {
		req = "必填"
	}
	line := fmt.Sprintf("- `%s`：%s，%s", f.Name, f.Type, req)
	if f.Note != "" {
		line += "；" + f.Note
	}
	return line
}

// adStageFieldContractText 渲染某阶段允许块的输出字段契约正文。
func adStageFieldContractText(stage string) string {
	return adStageFieldContractTextForBlocks(ADDesignStageAllowedBlocks(stage))
}

// adStageFieldContractTextForBlocks 按指定允许块渲染输出字段契约正文（供 D1/D2 子步骤使用）。
func adStageFieldContractTextForBlocks(allowed []string) string {
	if len(allowed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【输出字段契约开始】\n")
	b.WriteString("字段名必须与下文完全一致（按结构体 json tag 解码）；未写的可选字段留空，不要自造字段名或枚举值。\n")
	b.WriteString("每个对象 ID 在全契约唯一：聚合内 entities/commands/invariants/stateMachine/domainServices/domainEvents/valueObjects 与顶层同名块不要重复写同一个 ID（顶层块只用于跨聚合复用声明）；表内 columns/indexes/constraints 与顶层 indexes/constraints 同理，同一对象只写一处。\n")
	meta := adContractObjects["meta"]
	b.WriteString("通用元数据（所有标注「含元数据」的对象可平铺以下可选字段）：\n")
	for _, f := range meta.Fields {
		b.WriteString(adContractFieldLine(f))
		b.WriteString("\n")
	}
	// 先写顶层块，再写它们用到的嵌套对象（按出现顺序去重）。
	nested := map[string][]string{"sourceLoc": {"meta.source"}}
	nestedOrder := []string{"sourceLoc"}
	var addNested func(objKey, path string, seen map[string]bool)
	addNested = func(objKey, path string, seen map[string]bool) {
		doc, ok := adContractObjects[objKey]
		if !ok {
			return
		}
		nested[objKey] = append(nested[objKey], path)
		if !seen[objKey] {
			seen[objKey] = true
			nestedOrder = append(nestedOrder, objKey)
		}
		for _, ch := range doc.Children {
			seg := ch.Field
			if !ch.Single {
				seg += "[]"
			}
			addNested(ch.Object, path+"."+seg, seen)
		}
	}
	seenNested := map[string]bool{}
	for _, block := range allowed {
		bd, ok := adContractBlocks[block]
		if !ok {
			continue
		}
		doc, ok := adContractObjects[bd.Object]
		if !ok {
			continue
		}
		metaNote := "含元数据"
		if !doc.Meta {
			metaNote = "不含元数据"
		}
		fmt.Fprintf(&b, "块 `%s`（数组；元素类型 `%s`；%s", block, doc.GoName, metaNote)
		if doc.IDPrefix != "" {
			fmt.Fprintf(&b, "；ID 前缀 `%s`", doc.IDPrefix)
		}
		b.WriteString("）：\n")
		for _, f := range doc.Fields {
			b.WriteString(adContractFieldLine(f))
			b.WriteString("\n")
		}
		for _, ch := range doc.Children {
			seg := ch.Field
			if !ch.Single {
				seg += "[]"
			}
			addNested(ch.Object, block+"[]."+seg, seenNested)
		}
	}
	// 嵌套对象按稳定顺序渲染；同一类型在多个路径出现时合并标注。
	sort.SliceStable(nestedOrder, func(i, j int) bool {
		return adContractObjects[nestedOrder[i]].GoName < adContractObjects[nestedOrder[j]].GoName
	})
	for _, key := range nestedOrder {
		doc := adContractObjects[key]
		paths := adUniqueContractStrings(nested[key])
		metaNote := "含元数据"
		if !doc.Meta {
			metaNote = "不含元数据"
		}
		fmt.Fprintf(&b, "嵌套对象 `%s`（出现在 `%s`；%s", doc.GoName, strings.Join(paths, "`、`"), metaNote)
		if doc.IDPrefix != "" {
			fmt.Fprintf(&b, "；ID 前缀 `%s`", doc.IDPrefix)
		}
		b.WriteString("）：\n")
		for _, f := range doc.Fields {
			b.WriteString(adContractFieldLine(f))
			b.WriteString("\n")
		}
	}
	b.WriteString("【输出字段契约结束】")
	return b.String()
}

func adUniqueContractStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if strings.TrimSpace(s) == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// adContractFieldsOfObject 返回一个对象（含可选元数据字段）的字段文档。
func adContractFieldsOfObject(objKey string) []adContractFieldDoc {
	doc, ok := adContractObjects[objKey]
	if !ok {
		return nil
	}
	out := append([]adContractFieldDoc(nil), doc.Fields...)
	if doc.Meta {
		out = append(out, adContractObjects["meta"].Fields...)
	}
	return out
}

// adStageRelevantContracts 按诊断路径与稳定 code 挑出修正请求要附带的字段契约。
//
// 只返回本阶段允许块的契约：模型不能借修正改别的阶段的块。返回按块在允许顺序中的
// 顺序排列，同块合并 reason。字段契约与阶段提示同源，防止两处口径漂移。
func adStageRelevantContracts(stage string, issues []DesignIssue) []ADStageFieldContract {
	return adStageRelevantContractsForBlocks(stage, issues, ADDesignStageAllowedBlocks(stage))
}

func adStageRelevantContractsForBlocks(stage string, issues []DesignIssue, allowed []string) []ADStageFieldContract {
	if len(allowed) == 0 {
		allowed = ADDesignStageAllowedBlocks(stage)
	}
	allowedSet := map[string]bool{}
	order := map[string]int{}
	for i, b := range allowed {
		allowedSet[b] = true
		order[b] = i
	}
	reasonsByBlock := map[string]map[string]bool{}
	add := func(block, code string) {
		if !allowedSet[block] {
			return
		}
		if reasonsByBlock[block] == nil {
			reasonsByBlock[block] = map[string]bool{}
		}
		if strings.TrimSpace(code) != "" {
			reasonsByBlock[block][code] = true
		}
	}
	for _, is := range issues {
		code := strings.TrimSpace(is.Code)
		if block, _, ok := cutPathBlock(is.Path); ok {
			add(block, code)
		}
		switch code {
		case CodePBCContextMissing, CodePBCBoundaryViolation:
			add("pbcs", code)
			add("boundedContexts", code)
		case CodeSubdomainDomainMissing:
			add("subdomains", code)
			add("domains", code)
		case CodeConceptOrphan, CodeConceptColorMissing, CodeConceptColorUnknown:
			add("concepts", code)
			add("domains", code)
			add("boundedContexts", code)
		case CodeRelationEndpointMissing:
			// 路径通常已给出具体块；跨块端点缺失时把常见端点块全部点名。
			for _, b := range []string{"contextMappings", "conceptRelations", "apiSpecs", "eventSpecs", "systemSequences", "pbcSequences", "traceLinks"} {
				add(b, code)
			}
		case CodeAPIDirectionMissing, CodeAPIDirectionConflict, CodeAPIDirectionMismatch, CodeAPINorthSouthCoverageLow, CodeAPIDTOMissing, CodeAPIErrorDuplicate, CodeAPIErrorMeaningConflict:
			add("apis", code)
			add("apiSpecs", code)
		case CodePBCLimitExceeded, CodePBCLimitReview:
			add("pbcs", code)
		case CodeComponentOwnerMissing, CodeComponentOwnerUnknown, CodePBCComponentEmpty, CodeComponentCountReview, CodeComponentCountConfirm, CodeComponentLimitExceeded:
			add("components", code)
		case CodeEventNoProducer:
			add("events", code)
			add("eventSpecs", code)
		case CodeAPISpecMissing:
			add("apis", code)
			add("apiSpecs", code)
		case CodeTablePBCMissing:
			add("tables", code)
			add("migrations", code)
		case CodeSequenceRefUnknown:
			add("systemSequences", code)
			add("pbcSequences", code)
		case CodeDecisionPBCBoundaryMissing, CodeDecisionAggregateConsistencyMissing,
			CodeDecisionSyncAsyncMissing, CodeDecisionDataOwnershipMissing,
			CodeDecisionOwnershipConflict, CodeDecisionAffectsUnknown,
			CodeDecisionSupersededUnknown, CodeDecisionIncomplete,
			CodeDecisionStatusUnknown, CodeDecisionKindUnknown:
			add("decisions", code)
		case CodeTableAggregateMissing, CodeTablePBCMismatch, CodeIndexColumnUnknown, CodeTableFKMissing:
			add("tables", code)
		case CodeAggregateRootMissing, CodeAggregateRootUnknown, CodeAggregatePBCMissing, CodePBCAggregateMissing,
			CodeInvariantRuleEmpty, CodeStateTransitionRuleEmpty:
			add("aggregates", code)
		case CodeRequirementUncovered, CodeATScenarioNoReference, CodeATCriticalRequirementUncovered:
			add("useCases", code)
			add("acceptanceScenarios", code)
			add("traceLinks", code)
		case CodeStageRequiredBlockEmpty, CodeStageCarriedBlockMissing:
			if allowedSet[strings.TrimSpace(is.Path)] {
				add(strings.TrimSpace(is.Path), code)
			}
		case CodeIDMissing, CodeIDDuplicate, CodeIDMalformed, CodeRefTargetMissing, CodePBCResourceNoOwner:
			// 路径已指向具体块；目标对象类型可能跨块，保留路径块即可。
		}
	}
	blocks := make([]string, 0, len(reasonsByBlock))
	for b := range reasonsByBlock {
		blocks = append(blocks, b)
	}
	sort.Slice(blocks, func(i, j int) bool { return order[blocks[i]] < order[blocks[j]] })
	out := make([]ADStageFieldContract, 0, len(blocks))
	for _, b := range blocks {
		bd, ok := adContractBlocks[b]
		if !ok {
			continue
		}
		doc, ok := adContractObjects[bd.Object]
		if !ok {
			continue
		}
		contract := ADStageFieldContract{
			Block:  b,
			Object: doc.GoName,
			Reason: SortedKeys(reasonsByBlock[b]),
		}
		for _, f := range adContractFieldsOfObject(bd.Object) {
			contract.Fields = append(contract.Fields, adContractFieldLineNoBullet(f))
		}
		// 带子对象的块（聚合/表/时序/接口）把嵌套字段契约一并附上（含多级子对象）。
		appendNestedContract(&contract, doc, "")

		out = append(out, contract)
	}
	return out
}

func appendNestedContract(out *ADStageFieldContract, doc adContractObjectDoc, prefix string) {
	for _, ch := range doc.Children {
		child, ok := adContractObjects[ch.Object]
		if !ok {
			continue
		}
		seg := ch.Field
		if !ch.Single {
			seg += "[]"
		}
		path := seg
		if prefix != "" {
			path = prefix + "." + seg
		}
		for _, f := range adContractFieldsOfObject(ch.Object) {
			out.Nested = append(out.Nested, path+" `"+f.Name+"`: "+adContractFieldSummary(f))
		}
		appendNestedContract(out, child, path)
	}
}

func adContractFieldLineNoBullet(f adContractFieldDoc) string {
	req := "可选"
	if f.Required {
		req = "必填"
	}
	s := fmt.Sprintf("`%s`: %s，%s", f.Name, f.Type, req)
	if f.Note != "" {
		s += "；" + f.Note
	}
	return s
}

func adContractFieldSummary(f adContractFieldDoc) string {
	req := "可选"
	if f.Required {
		req = "必填"
	}
	s := f.Type + "，" + req
	if f.Note != "" {
		s += "；" + f.Note
	}
	return s
}

// adStageCorrectionContractsText 把修正请求里的相关字段契约渲染成可读文本。
func adStageCorrectionContractsText(contracts []ADStageFieldContract) string {
	if len(contracts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("相关字段契约（按本轮诊断挑出；字段名必须逐字一致）：\n")
	for _, c := range contracts {
		fmt.Fprintf(&b, "块 `%s`（对象 `%s`；原因：%s）：\n", c.Block, c.Object, strings.Join(c.Reason, " / "))
		for _, f := range c.Fields {
			b.WriteString("- " + f + "\n")
		}
		if len(c.Nested) > 0 {
			b.WriteString("嵌套字段：\n")
			for _, n := range c.Nested {
				b.WriteString("- " + n + "\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
