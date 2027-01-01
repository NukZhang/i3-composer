package domain

// 结构化设计模型 v2 的数据类型（Gitee #IL48ZS T1）。
//
// 本文件只放类型与枚举；ID 规则在 ad_design_ids.go，结构层校验在
// ad_design_validate.go，旧契约的兼容读取在 ad_design_view.go。
//
// 三条边界写在 ad_structure.go 的 ADContract 注释里：追加不替换、不补造、
// 不自动升级。这里再明确一条：所有 v2 字段一律 omitempty，旧账本没有它们时
// 反序列化再序列化逐字节不变，重放与 digest 都不受影响。

// ADContractSchemaVersion 是当前写入的 schema 版本；现有账本隐式视为 1。
const (
	ADContractSchemaVersion       = 2
	ADContractSchemaVersionLegacy = 1
)

// EffectiveADSchemaVersion 读出一份契约的 schema 版本。
//
// 0 是「字段缺失」的零值，不是「版本 0」：它和 1 一样按旧语义处理。
func EffectiveADSchemaVersion(c ADContract) int {
	if c.SchemaVersion <= 0 {
		return ADContractSchemaVersionLegacy
	}
	return c.SchemaVersion
}

// 来源标记：这条事实从哪来。模型给的技术建议标 derived，缺业务依据的
// 决定标 open_question；两者都不是评分，只回答「依据是什么」。
const (
	ADProvenanceSourceFact   = "source_fact"
	ADProvenanceDerived      = "derived"
	ADProvenanceOpenQuestion = "open_question"
)

// 决策状态。空值表示「还没走到决策」，与 open（提出但没定）不同。
const (
	ADDecisionProposed  = "proposed"
	ADDecisionConfirmed = "confirmed"
	ADDecisionRejected  = "rejected"
	ADDecisionOpen      = "open"
)

// 四色语义。空值表示「待确认」，不默认成任何一色——
// 默认成「人-事-物」会让页面显示一个没人做过的判断。
const (
	ADConceptRole            = "role"              // 角色（人）
	ADConceptPartyPlaceThing = "party_place_thing" // 人-事-物
	ADConceptDescription     = "description"       // 描述（物）
	ADConceptMomentInterval  = "moment_interval"   // 时刻-区间（事）
)

// 接口方向：南北向面向使用者，东西向面向协作方。空值表示没写。
const (
	ADAPIDirectionNorthSouth = "north_south"
	ADAPIDirectionEastWest   = "east_west"
)

// 部署单元形态。空值表示没写。
const (
	ADDeploymentService = "service"
	ADDeploymentJob     = "job"
	ADDeploymentGateway = "gateway"
	ADDeploymentStatic  = "static"
)

// ADSourceLoc 是需求/规则等业务事实在 BRD 原文里的定位。
//
// 不存 Markdown 全文：原文已经在 AD/BRD 制品里，这里只要「回查得到」。
type ADSourceLoc struct {
	File    string `json:"file,omitempty"`
	Section string `json:"section,omitempty"`
	Anchor  string `json:"anchor,omitempty"`
	Quote   string `json:"quote,omitempty"`
	// LineStart / LineEnd 是原文里真实存在的行号区间（1 起，含两端）。
	//
	// T2 追加（Gitee #IL48ZS）：只靠章节标题定位回查不到具体哪一句，而「来源必须
	// 可定位」要在段落级别成立。零值表示没给（旧账本与模型推导的对象都没有），
	// 不是「第 0 行」——BRD_SOURCE_NOT_FOUND 只在事实声明自己是 source_fact 且
	// 带了行号时才按区间判。
	LineStart int `json:"lineStart,omitempty"`
	LineEnd   int `json:"lineEnd,omitempty"`
}

// ADMeta 是每个设计对象共用的元数据。
//
// 内嵌（而不是给每个类型重复抄 5 个字段）是为了让口径只有一处；
// 没有 json tag 的内嵌结构在 JSON 里是平铺的，所以页面看到的仍是 provenance /
// confidence / decisionStatus / source / version 这几个平铺字段。
type ADMeta struct {
	// Provenance 取 ADProvenance* 之一；空表示没标来源。
	Provenance string `json:"provenance,omitempty"`
	// Confidence 取 0-1；0 表示没给，不用 0 冒充「完全不可信」。
	Confidence float64 `json:"confidence,omitempty"`
	// DecisionStatus 取 ADDecision* 之一；空表示还没走到决策。
	DecisionStatus string `json:"decisionStatus,omitempty"`
	// Source 是来源定位；模型推导出来的对象可以没有。
	Source *ADSourceLoc `json:"source,omitempty"`
	// Version 是该对象最后一次被确认/修订的设计版本号。
	Version string `json:"version,omitempty"`
	// ConfirmedBy / ConfirmedAt 是对象级确认记录（T5 追加）。
	//
	// 为什么要三个字段记「谁/何时/为什么撤销」：整份契约的 ConfirmedBy/At 只回答
	// 「这一版谁确认的」，回答不了「这个 PBC 边界是谁在什么时候拍板的」。撤销时
	// 要连同版本号与盖章一起清掉，撤销记录本身写到事实账本里（P6）。
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	ConfirmedAt string `json:"confirmedAt,omitempty"`
}

// ADRequirement 是一条业务需求。
type ADRequirement struct {
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
	Text   string `json:"text,omitempty"`
	Status string `json:"status,omitempty"`
	// PBCID 标识该需求归属的 PBC ID（可选；omitempty 保证旧账本字节不变）。
	PBCID string `json:"pbcId,omitempty"`
	ADMeta
}

// ADActor 是参与者或授权身份。它和业务实体分开：角色不是数据表。
type ADActor struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	// Kind 是参与者类型，例如 person / system / org；空表示没写。
	Kind string `json:"kind,omitempty"`
	ADMeta
}

// ADScenario 是一条业务场景，按需求追溯到参与者。
type ADScenario struct {
	ID             string   `json:"id,omitempty"`
	Name           string   `json:"name,omitempty"`
	Goal           string   `json:"goal,omitempty"`
	ActorIDs       []string `json:"actorIds,omitempty"`
	RequirementIDs []string `json:"requirementIds,omitempty"`
	ADMeta
}

// ADBusinessRule 是一条业务规则，回指需求或场景。
type ADBusinessRule struct {
	ID             string   `json:"id,omitempty"`
	Statement      string   `json:"statement,omitempty"`
	RequirementIDs []string `json:"requirementIds,omitempty"`
	ScenarioIDs    []string `json:"scenarioIds,omitempty"`
	ADMeta
}

// ADOpenQuestion 是一条待确认问题。确认前不猜值。
type ADOpenQuestion struct {
	ID                  string   `json:"id,omitempty"`
	Question            string   `json:"question,omitempty"`
	Options             []string `json:"options,omitempty"`
	BlocksAuthorization bool     `json:"blocksAuthorization,omitempty"`
	Refs                []string `json:"refs,omitempty"`
	ADMeta
}

// ADDomain 是顶层问题域。
type ADDomain struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	ADMeta
}

// ADSubdomain 是子域：Kind 取 core / supporting / generic，空表示没写。
type ADSubdomain struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
	DomainID string `json:"domainId,omitempty"`
	ADMeta
}

// ADBoundedContext 是一个限界上下文。
type ADBoundedContext struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	SubdomainID string `json:"subdomainId,omitempty"`
	ADMeta
}

// ADContextMapping 是两个上下文之间的一种映射关系。
//
// 端点用 ID 而不是名称：同名上下文在不同项目里很常见，名称不是可核对的引用。
type ADContextMapping struct {
	ID            string `json:"id,omitempty"`
	FromContextID string `json:"fromContextId,omitempty"`
	ToContextID   string `json:"toContextId,omitempty"`
	Kind          string `json:"kind,omitempty"` // customer_supplier / conformist / acl 等
	ADMeta
}

// ADPBC 是一个 PBC：职责、边界、部署单元、上下文归属与依赖摘要。
type ADPBC struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name,omitempty"`
	Responsibility  string   `json:"responsibility,omitempty"`
	Boundary        string   `json:"boundary,omitempty"`
	ContextID       string   `json:"contextId,omitempty"`
	DeploymentID    string   `json:"deploymentId,omitempty"`
	DependsOnPBCIDs []string `json:"dependsOnPbcIds,omitempty"`
	// CapabilityRefs 记录归属本 PBC 的需求/能力 ID 清单（可选；omitempty 保证旧账本字节不变）。
	CapabilityRefs []string `json:"capabilityRefs,omitempty"`
	ADMeta
}

// ADConcept 是一个领域概念，带四色语义（可空）与领域归属。
type ADConcept struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Definition string `json:"definition,omitempty"`
	// Color 取 ADConcept* 之一；空表示待确认，不默认成任何一色。
	Color     string `json:"color,omitempty"`
	DomainID  string `json:"domainId,omitempty"`
	ContextID string `json:"contextId,omitempty"`
	ADMeta
}

// ADConceptRelation 是两个概念之间的关系。端点必须有值且指向存在的概念。
type ADConceptRelation struct {
	ID            string `json:"id,omitempty"`
	FromConceptID string `json:"fromConceptId,omitempty"`
	ToConceptID   string `json:"toConceptId,omitempty"`
	Kind          string `json:"kind,omitempty"`
	// CnLabel 是关系的中文业务动词（可选，如 包含、签署、承载、转为）；未填时由前端按 kind 自动映射。
	CnLabel string `json:"cnLabel,omitempty"`
	ADMeta
}

// ADAggregate 是一个聚合：根、实体、值对象、命令、不变量、状态机、领域服务、领域事件。
//
// 这些都在聚合下，因为共享同一个一致性边界；拆成顶层平铺会让人以为一个命令
// 可以随便跨两个聚合改数据。
type ADAggregate struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Root      string `json:"root,omitempty"`
	PBCID     string `json:"pbcId,omitempty"`
	ContextID string `json:"contextId,omitempty"`
	// Responsibility / Identity / Lifecycle 是业务职责、身份标识与生命周期（Gitee #IL4IG5）。
	// 聚合与实体都能真正写、改、校验与展示，不再固定显示「契约无此字段」。
	Responsibility string              `json:"responsibility,omitempty"`
	Identity       string              `json:"identity,omitempty"`
	Lifecycle      string              `json:"lifecycle,omitempty"`
	Entities       []ADAggregateEntity `json:"entities,omitempty"`
	ValueObjects   []ADValueObject     `json:"valueObjects,omitempty"`
	Commands       []ADCommand         `json:"commands,omitempty"`
	Invariants     []ADInvariant       `json:"invariants,omitempty"`
	StateMachine   []ADStateTransition `json:"stateMachine,omitempty"`
	DomainServices []ADDomainService   `json:"domainServices,omitempty"`
	DomainEvents   []ADDomainEvent     `json:"domainEvents,omitempty"`
	ADMeta
}

// ADAggregateEntity 是聚合内的实体。
type ADAggregateEntity struct {
	ID             string    `json:"id,omitempty"`
	Name           string    `json:"name,omitempty"`
	Responsibility string    `json:"responsibility,omitempty"`
	Identity       string    `json:"identity,omitempty"`
	Lifecycle      string    `json:"lifecycle,omitempty"`
	Fields         []ADField `json:"fields,omitempty"`
	ADMeta
}

// ADValueObject 是值对象。既可作为聚合内成员，也可顶层声明复用。
type ADValueObject struct {
	ID             string    `json:"id,omitempty"`
	Name           string    `json:"name,omitempty"`
	Responsibility string    `json:"responsibility,omitempty"`
	Identity       string    `json:"identity,omitempty"`
	Lifecycle      string    `json:"lifecycle,omitempty"`
	Fields         []ADField `json:"fields,omitempty"`
	ADMeta
}

// ADCommand 是聚合上的一个命令。
type ADCommand struct {
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name,omitempty"`
	RuleIDs []string `json:"ruleIds,omitempty"`
	ADMeta
}

// ADInvariant 是一条不变量：回指规则，否则就是凭空加的限制。
type ADInvariant struct {
	ID        string   `json:"id,omitempty"`
	Statement string   `json:"statement,omitempty"`
	RuleIDs   []string `json:"ruleIds,omitempty"`
	ADMeta
}

// ADStateTransition 是状态机的一条迁移。
type ADStateTransition struct {
	ID     string `json:"id,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Event  string `json:"event,omitempty"`
	RuleID string `json:"ruleId,omitempty"`
	ADMeta
}

// ADDomainService 是一个领域服务。
type ADDomainService struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	ADMeta
}

// ADDomainEvent 是聚合发布的领域事件（业务事件，不是消息主题）。
type ADDomainEvent struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Topic string `json:"topic,omitempty"`
	ADMeta
}

// ADDatastore 是一个数据存储资源，必须挂在某个 PBC 或组件下。
type ADDatastore struct {
	ID               string `json:"id,omitempty"`
	Name             string `json:"name,omitempty"`
	Kind             string `json:"kind,omitempty"`
	OwnerPBCID       string `json:"ownerPbcId,omitempty"`
	OwnerComponentID string `json:"ownerComponentId,omitempty"`
	ADMeta
}

// ADMiddleware 是一个中间件资源，同样必须有主。
type ADMiddleware struct {
	ID               string `json:"id,omitempty"`
	Name             string `json:"name,omitempty"`
	Kind             string `json:"kind,omitempty"`
	OwnerPBCID       string `json:"ownerPbcId,omitempty"`
	OwnerComponentID string `json:"ownerComponentId,omitempty"`
	ADMeta
}

// ADDeployment 是一个部署单元。
type ADDeployment struct {
	ID           string   `json:"id,omitempty"`
	Name         string   `json:"name,omitempty"`
	Kind         string   `json:"kind,omitempty"` // 取 ADDeployment* 之一
	PBCID        string   `json:"pbcId,omitempty"`
	ComponentIDs []string `json:"componentIds,omitempty"`
	ADMeta
}

// ADAPISpec 是接口在 v2 下的「归属记录」：谁提供、面向谁、影响范围多大。
//
// 为什么不把方向加到 ADAPI 上：ADAPI 讲的是「本单元对外提供了什么」，同一
// method+path 在一份契约里只能有一条（既有校验就是这么判重复的）。但系统级
// 设计里同一个接口键可以有多条归属记录——不同 PBC 各自声明。方向冲突
// （同一 method+path 出现方向相反的归属）只有在这层才判得出来。
type ADAPISpec struct {
	ID string `json:"id,omitempty"`
	// APIID 是接口键：「METHOD 空格 路径」，方法大写，与 ADAPI 的键同一口径。
	APIID string `json:"apiId,omitempty"`
	// Direction 取 ADAPIDirection* 之一；空表示没写。
	Direction string `json:"direction,omitempty"`
	// OwnerPBCID / OwnerComponentID 是这条接口记录的归属方；两者都空即「无主」。
	OwnerPBCID       string   `json:"ownerPbcId,omitempty"`
	OwnerComponentID string   `json:"ownerComponentId,omitempty"`
	ConsumerPBCIDs   []string `json:"consumerPbcIds,omitempty"`
	Version          string   `json:"version,omitempty"`
	Schema           string   `json:"schema,omitempty"`
	ADMeta
}

// ADEventSpec 是事件在 v2 下的归属记录：谁发布、谁订阅。
//
// Direction=pub 的记录就是「生产者」；只有 sub 记录而没有任何 pub 记录（也没有
// ADEvent 里同主题的 pub）时，判 EVENT_NO_PRODUCER。
type ADEventSpec struct {
	ID               string   `json:"id,omitempty"`
	Topic            string   `json:"topic,omitempty"`
	Direction        string   `json:"direction,omitempty"` // pub | sub
	ProducerPBCID    string   `json:"producerPbcId,omitempty"`
	OwnerComponentID string   `json:"ownerComponentId,omitempty"`
	ConsumerPBCIDs   []string `json:"consumerPbcIds,omitempty"`
	Version          string   `json:"version,omitempty"`
	Schema           string   `json:"schema,omitempty"`
	// 可靠投递元数据（可选 omitempty，保持既有账本兼容）。
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	RetryPolicy    string `json:"retryPolicy,omitempty"`
	OrderingKey    string `json:"orderingKey,omitempty"`
	DLQTopic       string `json:"dlqTopic,omitempty"`
	ADMeta
}

// ADTable 是一张物理表，必须关联到一个聚合。
type ADTable struct {
	ID          string         `json:"id,omitempty"`
	Name        string         `json:"name,omitempty"`
	CnName      string         `json:"cnName,omitempty"`
	AggregateID string         `json:"aggregateId,omitempty"`
	PBCID       string         `json:"pbcId,omitempty"`
	Columns     []ADColumn     `json:"columns,omitempty"`
	Indexes     []ADIndex      `json:"indexes,omitempty"`
	Constraints []ADConstraint `json:"constraints,omitempty"`
	ADMeta
}

// ADColumn 是一列。
type ADColumn struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Type       string `json:"type,omitempty"`
	Nullable   bool   `json:"nullable,omitempty"`
	PrimaryKey bool   `json:"primaryKey,omitempty"`
	ADMeta
}

// ADIndex 是一个索引。Columns 里写的是列名（与 ADColumn.Name 同口径）。
type ADIndex struct {
	Where   string   `json:"where,omitempty"`
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Unique  bool     `json:"unique,omitempty"`
	ADMeta
}

// ADConstraint 是一条约束（外键、唯一、检查）。
type ADConstraint struct {
	Expression string   `json:"expression,omitempty"`
	Where      string   `json:"where,omitempty"`
	Range      []string `json:"range,omitempty"`
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	// Columns / RefTable / RefColumns / Cardinality 是外键关系的可维护形状（Gitee #IL4IG5）：
	// 源列、目标表、目标列与基数。缺字段时页面只按表结构证据推导，推不出就标「待补」。
	Columns     []string `json:"columns,omitempty"`
	RefTable    string   `json:"refTable,omitempty"`
	RefColumns  []string `json:"refColumns,omitempty"`
	Cardinality string   `json:"cardinality,omitempty"`
	ADMeta
}

// ADMigration 是一次数据迁移，关联到表。
type ADMigration struct {
	ID       string   `json:"id,omitempty"`
	Name     string   `json:"name,omitempty"`
	TableIDs []string `json:"tableIds,omitempty"`
	ADMeta
}

// ADSequenceMessage 是时序图上的一条消息。
//
// From / To 是参与者或组件 ID（pbc- / cmp- 等）。Ref 是接口键或事件主题，
// 让时序上的每条消息都能回到契约条目，而不是一句散文。
type ADSequenceMessage struct {
	ID     string `json:"id,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Kind   string `json:"kind,omitempty"` // sync | async
	Ref    string `json:"ref,omitempty"`
	Branch string `json:"branch,omitempty"`
	ADMeta
}

// ADSystemSequence 是系统层的跨域时序（端 → 领域服务 → 南向资源）。
type ADSystemSequence struct {
	ID         string              `json:"id,omitempty"`
	Name       string              `json:"name,omitempty"`
	ScenarioID string              `json:"scenarioId,omitempty"`
	Messages   []ADSequenceMessage `json:"messages,omitempty"`
	ADMeta
}

// ADPBCSequence 是 PBC 内时序。
type ADPBCSequence struct {
	ID         string              `json:"id,omitempty"`
	Name       string              `json:"name,omitempty"`
	PBCID      string              `json:"pbcId,omitempty"`
	ScenarioID string              `json:"scenarioId,omitempty"`
	Messages   []ADSequenceMessage `json:"messages,omitempty"`
	ADMeta
}

// ADUseCase 是一条用例。
type ADUseCase struct {
	ID             string   `json:"id,omitempty"`
	Name           string   `json:"name,omitempty"`
	ActorIDs       []string `json:"actorIds,omitempty"`
	RequirementIDs []string `json:"requirementIds,omitempty"`
	ADMeta
}

// ADActivityFlow 是一条活动流。
type ADActivityFlow struct {
	ID        string   `json:"id,omitempty"`
	Name      string   `json:"name,omitempty"`
	UseCaseID string   `json:"useCaseId,omitempty"`
	Steps     []string `json:"steps,omitempty"`
	ADMeta
}

// ADAcceptanceScenario 是一条 GWT 验收场景。
type ADAcceptanceScenario struct {
	ID             string   `json:"id,omitempty"`
	Name           string   `json:"name,omitempty"`
	Given          string   `json:"given,omitempty"`
	When           string   `json:"when,omitempty"`
	Then           string   `json:"then,omitempty"`
	UseCaseID      string   `json:"useCaseId,omitempty"`
	RequirementIDs []string `json:"requirementIds,omitempty"`
	ADMeta
}

// ADTraceLink 是一条追溯边：从哪个对象到哪个对象。
//
// FromType/ToType 用短类型名（requirement / actor / scenario / pbc / aggregate /
// api / event / table / useCase / acceptanceScenario 等），FromID/ToID 是稳定 ID。
// 追溯边自身没有 ID：它是两个对象之间的关系，不是可独立引用的对象。
type ADTraceLink struct {
	FromType string `json:"fromType,omitempty"`
	FromID   string `json:"fromId,omitempty"`
	ToType   string `json:"toType,omitempty"`
	ToID     string `json:"toId,omitempty"`
	ADMeta
}

// ATWaiver 是「这一类高风险检查不适用」的显式说明（Gitee #IL48ZS T7）。
//
// 为什么要有它：权限、非法状态、幂等、异步这四类不是每个单元都成立。判据判不了
// 的时候不能默认放行，也不能硬报一条假问题——只能由人写清理由与确认人，才放行。
// 只认四类固定 kind；写错等于没豁免。
type ATWaiver struct {
	// Kind 取 ATRisk* 之一。
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
	By     string `json:"by,omitempty"`
	At     string `json:"at,omitempty"`
}

// ADDesignBlocks 是 v2 设计模型各块的只读聚合视图。
//
// 它不是 ADContract 的存储形态：字段真正声明在 ADContract 上（Go 1.26 的复合
// 字面量不能写内嵌结构的提升字段，所以没有用内嵌）。这个结构只给「适配器 /
// 页面 / 诊断」一次性拿走所有 v2 块用，避免每个调用方各写一遍 30 个字段。
type ADDesignBlocks struct {
	Requirements  []ADRequirement  `json:"requirements,omitempty"`
	Actors        []ADActor        `json:"actors,omitempty"`
	Scenarios     []ADScenario     `json:"scenarios,omitempty"`
	BusinessRules []ADBusinessRule `json:"businessRules,omitempty"`
	OpenQuestions []ADOpenQuestion `json:"openQuestions,omitempty"`

	Domains         []ADDomain         `json:"domains,omitempty"`
	Subdomains      []ADSubdomain      `json:"subdomains,omitempty"`
	BoundedContexts []ADBoundedContext `json:"boundedContexts,omitempty"`
	ContextMappings []ADContextMapping `json:"contextMappings,omitempty"`

	PBCs []ADPBC `json:"pbcs,omitempty"`

	Concepts         []ADConcept         `json:"concepts,omitempty"`
	ConceptRelations []ADConceptRelation `json:"conceptRelations,omitempty"`

	Aggregates       []ADAggregate       `json:"aggregates,omitempty"`
	ValueObjects     []ADValueObject     `json:"valueObjects,omitempty"`
	DomainServices   []ADDomainService   `json:"domainServices,omitempty"`
	Commands         []ADCommand         `json:"commands,omitempty"`
	Invariants       []ADInvariant       `json:"invariants,omitempty"`
	StateTransitions []ADStateTransition `json:"stateTransitions,omitempty"`
	DomainEvents     []ADDomainEvent     `json:"domainEvents,omitempty"`

	Datastores  []ADDatastore  `json:"datastores,omitempty"`
	Middleware  []ADMiddleware `json:"middleware,omitempty"`
	Deployments []ADDeployment `json:"deployments,omitempty"`

	APISpecs   []ADAPISpec   `json:"apiSpecs,omitempty"`
	EventSpecs []ADEventSpec `json:"eventSpecs,omitempty"`

	Tables      []ADTable      `json:"tables,omitempty"`
	Indexes     []ADIndex      `json:"indexes,omitempty"`
	Constraints []ADConstraint `json:"constraints,omitempty"`
	Migrations  []ADMigration  `json:"migrations,omitempty"`

	SystemSequences []ADSystemSequence `json:"systemSequences,omitempty"`
	PBCSequences    []ADPBCSequence    `json:"pbcSequences,omitempty"`

	UseCases            []ADUseCase            `json:"useCases,omitempty"`
	ActivityFlows       []ADActivityFlow       `json:"activityFlows,omitempty"`
	AcceptanceScenarios []ADAcceptanceScenario `json:"acceptanceScenarios,omitempty"`

	TraceLinks []ADTraceLink `json:"traceLinks,omitempty"`
	// ATWaivers 是四类高风险检查的豁免说明（Gitee #IL48ZS T7）。
	// 只由人写；AI 生成与接口提交都不填。omitempty：旧账本字节不变。
	ATWaivers []ATWaiver `json:"atWaivers,omitempty"`
	// Decisions 是设计决策记录（Gitee #IL48ZS T10）。由 F 阶段（整体收敛）按四类
	// 覆盖缺口产出，也可由人工编辑与接口补丁写入；omitempty：旧账本字节不变。
	Decisions []ADDecision `json:"decisions,omitempty"`
}

// ADDesignBlocksOf 把一份契约的 v2 各块取成聚合视图（不复制内容，只共享切片）。
func ADDesignBlocksOf(c ADContract) ADDesignBlocks {
	return ADDesignBlocks{
		Requirements: c.Requirements, Actors: c.Actors, Scenarios: c.Scenarios,
		BusinessRules: c.BusinessRules, OpenQuestions: c.OpenQuestions,
		Domains: c.Domains, Subdomains: c.Subdomains, BoundedContexts: c.BoundedContexts,
		ContextMappings: c.ContextMappings, PBCs: c.PBCs,
		Concepts: c.Concepts, ConceptRelations: c.ConceptRelations,
		Aggregates: c.Aggregates, ValueObjects: c.ValueObjects, DomainServices: c.DomainServices,
		Commands: c.Commands, Invariants: c.Invariants, StateTransitions: c.StateTransitions,
		DomainEvents: c.DomainEvents, Datastores: c.Datastores, Middleware: c.Middleware,
		Deployments: c.Deployments, APISpecs: c.APISpecs, EventSpecs: c.EventSpecs,
		Tables: c.Tables, Indexes: c.Indexes, Constraints: c.Constraints, Migrations: c.Migrations,
		SystemSequences: c.SystemSequences, PBCSequences: c.PBCSequences,
		UseCases: c.UseCases, ActivityFlows: c.ActivityFlows,
		AcceptanceScenarios: c.AcceptanceScenarios, TraceLinks: c.TraceLinks,
		ATWaivers: c.ATWaivers, Decisions: c.Decisions,
	}
}
