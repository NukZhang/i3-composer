package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// AD 结构化契约（Gitee #IL2RJA）。
//
// 与蓝图（#IL2RJ5）的分工必须分清，否则会做出两套互相漂移的东西：
//   - 蓝图是项目级的图：单元之间谁调谁，以及每个单元对外接口/事件的**摘要**；
//   - 结构化 AD 是单元自己的**完整契约**：组件、接口的入参/出参/错误码、
//     事件的载荷、数据模型实体与关系、依赖谁经哪个接口或事件。
//
// Markdown 仍然是一等正文：结构化区块与它同版本落账（domain.Version.Structured），
// 不把正文拆成字段后就丢掉原文。抽取只是预填，人确认过才生效。
//
// 抽取规则只写在这一处：ExtractADContract（蓝图用的摘要）由 ExtractADStructure
// 降维而来，蓝图与结构化 AD 看到的是同一份 Markdown、同一套识别规则。

// 结构化契约的权威来源。页面原文显示这两个值。
const (
	ADAuthorityStructure = "structure"
	ADAuthorityMarkdown  = "markdown"
)

// ADComponent 是一个组件：名称、类型、职责、端口。
//
// ID / OwnerPBCID 是 schemaVersion=2 追加字段（Gitee #IL48ZS T1）：
// 设计模型要求「资源有主」，组件必须挂在某个 PBC 下。追加字段全部 omitempty，
// 旧账本里没有它们，反序列化再序列化字节不变；语义与校验口径见 ad_design_model.go。
type ADComponent struct {
	Name           string `json:"name"`
	Type           string `json:"type,omitempty"`
	Responsibility string `json:"responsibility,omitempty"`
	// Port 是组件对外监听的端口；0 表示没有独立端口（库、前端静态资源等）。
	Port int `json:"port,omitempty"`
	// 以下为 v2 追加字段，旧数据为空。
	ID         string `json:"id,omitempty"`
	OwnerPBCID string `json:"ownerPbcId,omitempty"`
}

// ADApiError 是一个错误码。
type ADApiError struct {
	Code    string `json:"code"`
	Meaning string `json:"meaning,omitempty"`
}

// ADAPI 是一条对外接口。比蓝图摘要多出入参、出参与错误码。
//
// v2 追加字段（Gitee #IL48ZS T1）全部 omitempty：方向、归属组件、消费方、
// 版本与 Schema 是设计模型要的信息，旧账本没有它们时序列化字节不变。
// 原有字段的名称、tag 与语义一个字都不改。
type ADAPI struct {
	Name     string       `json:"name,omitempty"`
	Method   string       `json:"method"`
	Path     string       `json:"path"`
	Request  string       `json:"request,omitempty"`
	Response string       `json:"response,omitempty"`
	Errors   []ADApiError `json:"errors,omitempty"`
	// 以下为 v2 追加字段。
	// ID 是稳定 ID（API-01 之类），设计模型内部按它被追溯引用。
	ID string `json:"id,omitempty"`
	// Direction 取 ADAPIDirection* 之一（南北向 / 东西向）；空表示没写。
	Direction string `json:"direction,omitempty"`
	// ProviderPBCID / ProviderComponentID 是提供方；Consumers 是消费方 PBC。
	ProviderPBCID       string   `json:"providerPbcId,omitempty"`
	ProviderComponentID string   `json:"providerComponentId,omitempty"`
	Consumers           []string `json:"consumers,omitempty"`
	// Version 是接口版本（ADMeta.Version），Schema 是契约 Schema 引用。
	Schema string `json:"schema,omitempty"`
	ADMeta
}

// ADEvent 是一个事件：主题、方向（pub/sub）、载荷摘要。
//
// v2 追加字段同样全部 omitempty；Direction 的既有取值口径（pub/sub）不变，
// 追加的是「谁生产、谁消费」这类归属信息。
type ADEvent struct {
	Name      string `json:"name,omitempty"`
	Topic     string `json:"topic"`
	Direction string `json:"direction"`
	Payload   string `json:"payload,omitempty"`
	// 以下为 v2 追加字段。
	ID string `json:"id,omitempty"`
	// ProducerPBCID / ProducerComponentID 只有发布方才有意义；订阅条目的
	// 生产者由「同主题的发布条目」或显式字段给出，缺了就是「事件无生产者」。
	ProducerPBCID       string   `json:"producerPbcId,omitempty"`
	ProducerComponentID string   `json:"producerComponentId,omitempty"`
	Consumers           []string `json:"consumers,omitempty"`
	// Version 是事件契约版本（ADMeta.Version），Schema 是载荷 Schema 引用。
	Schema string `json:"schema,omitempty"`
	ADMeta
}

// ADField 是数据模型里的一个字段。
type ADField struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// ADRelation 是实体之间的一条关系。
type ADRelation struct {
	Name   string `json:"name,omitempty"`
	Target string `json:"target"`
	Kind   string `json:"kind,omitempty"` // 1:1 | 1:n | n:m，写不清就留空
}

// ADEntity 是一个数据模型实体。
//
// v2 追加 ID / AggregateID：设计模型里实体要能按稳定 ID 被追溯，并指出它属于
// 哪个聚合。旧账本没有这两个字段，语义（名称、字段、关系）不变。
type ADEntity struct {
	Name        string       `json:"name"`
	Fields      []ADField    `json:"fields,omitempty"`
	Relations   []ADRelation `json:"relations,omitempty"`
	ID          string       `json:"id,omitempty"`
	AggregateID string       `json:"aggregateId,omitempty"`
}

// 依赖的类型：只经 API 或事件两种方式（与蓝图同一条口径）。
const (
	ADDepAPI   = "api"
	ADDepEvent = "event"
)

// ADDependency 是本单元对另一个单元的一处依赖。
//
// Ref 必须是可核对的东西：Kind=api 时是「方法 + 路径」，Kind=event 时是事件主题。
// 写一句「依赖收费单元」在蓝图上对不上，也就没法判。
type ADDependency struct {
	Unit string `json:"unit"`
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// ADContract 是一个单元的结构化契约。
//
// Confirmed 只有人能置位（落账时由服务端强制）：AI 抽取、接口提交都只能给出
// Confirmed=false 的结构。这样「代码生成吃已确认契约」才有意义。
//
// SchemaVersion 与设计模型各块是 v2 追加（Gitee #IL48ZS T1）：
//   - SchemaVersion 为 0（旧账本）或 1 时都按旧五块语义处理，见
//     EffectiveADSchemaVersion；读取不自动升级，也不改写历史事实；
//   - 追加字段全部 omitempty，JSON 平铺：旧契约反序列化再序列化逐字节不变
//     （有单测盯住），ValidateADContract 的既有判定也不变。
type ADContract struct {
	Components   []ADComponent  `json:"components,omitempty"`
	APIs         []ADAPI        `json:"apis,omitempty"`
	Events       []ADEvent      `json:"events,omitempty"`
	Entities     []ADEntity     `json:"entities,omitempty"`
	Dependencies []ADDependency `json:"dependencies,omitempty"`
	// Confirmed 表示人已确认这份结构；ConfirmedBy / ConfirmedAt 记录谁在什么时候确认。
	Confirmed   bool   `json:"confirmed"`
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	ConfirmedAt string `json:"confirmedAt,omitempty"`
	// ExtractedFrom 是抽取所依据的 AD 版本，方便人回查原文。
	ExtractedFrom string `json:"extractedFrom,omitempty"`
	// StageScope 标记两段式 AD 的契约粒度（#IL5UIB）：
	// 空或 "full" 为完整契约，"macro_skeleton" 为阶段一宏观战略骨架（待补齐 PRD/AT 生成详细 AD），
	// "pbc_detail" 为阶段二 PBC 详细 AD。omitempty 保证旧契约重放字节不变。
	StageScope string `json:"stageScope,omitempty"`
	// SourceVersions 记录生成本版 AD 时消费的上游源版本号与摘要（BRD / 宏观 AD / PRD / AT / 原型），
	// 供防脑裂漂移检测使用。omitempty 保证旧契约重放字节不变。
	SourceVersions *ADSourceVersions `json:"sourceVersions,omitempty"`
	// SchemaVersion 是设计模型的 schema 版本：0 与 1 都按旧语义读，2 才带 v2 各块。
	SchemaVersion int `json:"schemaVersion,omitempty"`

	// 以下为 v2 追加的设计模型各块（Gitee #IL48ZS T1）。
	//
	// 为什么不内嵌一个 ADDesignBlocks 结构：内嵌后 Go 1.26 的复合字面量不能写
	// 提升字段（PromotedFieldInLiteral 要 1.27），所有构造点都得绕一层，反而更容易
	// 写错。JSON 上两种写法都是平铺的，所以这里直接平铺，字段全 omitempty。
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
	// ATWaivers 是四类高风险检查的豁免说明（Gitee #IL48ZS T7）：只由人写，
	// 写清理由与确认人之后才放行对应类别；omitempty 保证旧契约字节不变。
	ATWaivers []ATWaiver `json:"atWaivers,omitempty"`
	// Decisions 是设计决策记录（Gitee #IL48ZS T10）。它与契约同版本落账：
	// 授权的设计版本对应哪一组决策，只有放在同一份契约里才回答得了。
	// omitempty：旧契约没有它，反序列化再序列化逐字节不变。
	Decisions []ADDecision `json:"decisions,omitempty"`
}

// 决策记录（T10）的取值。状态与 ADMeta.DecisionStatus 同一套（proposed / confirmed /
// rejected / open），另加 accepted（已采纳）与 superseded（被取代）两个只属于决策的
// 状态——设计对象的「确认」是人对对象的动作，决策的「接受 / 取代」是决策之间的历史。
const (
	ADDecisionStatusAccepted   = "accepted"
	ADDecisionStatusSuperseded = "superseded"
)

// 四类关键决策的类别码。判据只认这四个值，写错等于那一条不参与覆盖判定。
const (
	ADDecisionKindPBCBoundary          = "pbc_boundary"          // PBC 边界
	ADDecisionKindAggregateConsistency = "aggregate_consistency" // 聚合一致性边界
	ADDecisionKindSyncAsync            = "sync_async"            // 同步 / 异步选择
	ADDecisionKindDataOwnership        = "data_ownership"        // 数据所有权
)

// ADDecisionKindValid 判类别是否在四类之内。
func ADDecisionKindValid(kind string) bool {
	switch kind {
	case ADDecisionKindPBCBoundary, ADDecisionKindAggregateConsistency,
		ADDecisionKindSyncAsync, ADDecisionKindDataOwnership:
		return true
	}
	return false
}

// ADDecisionStatusValid 判决策状态是否在枚举内。空值合法（表示还没定）。
//
// 这里认的是「决策自己的历史」：proposed（提出）/ accepted（已采纳）/ rejected
// （考虑过但没采纳）/ superseded（被后来的决策取代）/ open（还没走到决策）。
// 设计对象的确认状态另有一套（ADDecision*，含 confirmed），两者不复用常量名。
func ADDecisionStatusValid(status string) bool {
	switch status {
	case "", ADDecisionProposed, ADDecisionStatusAccepted,
		ADDecisionRejected, ADDecisionStatusSuperseded, ADDecisionOpen:
		return true
	}
	return false
}

// ADDecisionOption 是决策的一个可选方案。
type ADDecisionOption struct {
	ID   string   `json:"id,omitempty"`
	Name string   `json:"name,omitempty"`
	Pros []string `json:"pros,omitempty"`
	Cons []string `json:"cons,omitempty"`
	ADMeta
}

// ADDecision 是一条设计决策记录（ADR）。
//
// 字段回答的是「为什么这样设计、还考虑过什么、当时确认没有」：
//   - RequirementIDs / Constraints 是依据（需求与约束）；
//   - Options 是考虑过的方案（每个带 pros/cons），Choice 是选中的那个；
//   - Rationale / Consequences 是取舍与后果；
//   - Affects 是受影响对象的稳定 ID（PBC / 聚合 / 接口 / 事件 / 表），必须在契约里真实存在；
//   - SupersededBy 指向取代它的另一条决策；
//   - 内嵌 ADMeta 复用 confirmedBy / confirmedAt / decisionStatus 的对象级确认口径。
//
// 一条决策没有任何 Affects 也合法（例如「本阶段不引入异步」这类全局取舍），
// 但那时它不参与 AT 复核求交——判不了的就不报，不替人编影响面。
type ADDecision struct {
	ID string `json:"id,omitempty"`
	// Kind 取 ADDecisionKind* 之一；空表示没分类，不参与四类覆盖判定。
	Kind           string             `json:"kind,omitempty"`
	Title          string             `json:"title,omitempty"`
	Status         string             `json:"status,omitempty"`
	RequirementIDs []string           `json:"requirementIds,omitempty"`
	Constraints    []string           `json:"constraints,omitempty"`
	Options        []ADDecisionOption `json:"options,omitempty"`
	Choice         string             `json:"choice,omitempty"`
	Rationale      string             `json:"rationale,omitempty"`
	Consequences   []string           `json:"consequences,omitempty"`
	Affects        []string           `json:"affects,omitempty"`
	SupersededBy   string             `json:"supersededBy,omitempty"`
	ADMeta
}

// Counts 是结构视图上的四个计数（依赖另计）。
type ADCounts struct {
	Components   int `json:"components"`
	APIs         int `json:"apis"`
	Events       int `json:"events"`
	Entities     int `json:"entities"`
	Dependencies int `json:"dependencies"`
}

// Counts 数一份结构里的条目。没有结构时返回全 0。
func (c *ADContract) Counts() ADCounts {
	if c == nil {
		return ADCounts{}
	}
	return ADCounts{
		Components: len(c.Components), APIs: len(c.APIs),
		Events: len(c.Events), Entities: len(c.Entities), Dependencies: len(c.Dependencies),
	}
}

// ADIssue 是一条结构判定结论。
//
// Block=true 表示阻断：结构有这一条就不能被确认，代码生成也不会采用它。
// Block=false 只是提示（比如 Markdown 里没写、跨单元对不上），不拦确认。
type ADIssue struct {
	Block bool   `json:"block"`
	Where string `json:"where"`
	Text  string `json:"text"`
}

// ADConflict 是 Markdown 与结构化契约的一处不一致。
type ADConflict struct {
	Kind string `json:"kind"` // api | event
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

// ADResolution 是「这一版 AD 的契约以谁为准」的结论。
//
// 判定口径只有一条：结构已确认且没有阻断问题 → 以结构为准；
// 其余全部以 Markdown 为准，并写清回退原因。缺证据不猜（宪法 II）。
type ADResolution struct {
	ADVersion string `json:"adVersion,omitempty"`
	// Authority 是 authority=structure|markdown，AuthorityText 是给人看的那句话。
	Authority     string `json:"authority"`
	AuthorityText string `json:"authorityText"`
	// Reason 只在回退到 Markdown 时有值，写清为什么没用结构。
	Reason string `json:"reason,omitempty"`
	// Structure 是当前生效的结构化契约（已确认、无阻断）；没有时为 nil。
	Structure *ADContract `json:"structure,omitempty"`
	// Draft 是落账了但未确认的结构（人可以先看一眼）。
	Draft *ADContract `json:"draft,omitempty"`
	// Preview 是按当前 Markdown 现场抽取的预填结构（永远未确认）。
	Preview *ADContract `json:"preview,omitempty"`
	// Issues 是对生效结构/草稿/预填的校验结论（阻断在前）。
	Issues []ADIssue `json:"issues"`
	// DesignIssues 是同一份结构的 v2 结构层诊断（T5 追加）：带稳定 code 与对象路径，
	// 与 Issues 并列给出而不是替换它——旧五块的结论口径与字节一个字都不改（有 golden
	// 单测盯着），页面按 code/path 显示的那部分从新字段读。omitempty：旧版本重放字节不变。
	DesignIssues []DesignIssue `json:"designIssues,omitempty"`
	// Conflicts 是 Markdown 与结构的不一致项。
	Conflicts []ADConflict `json:"conflicts"`
	// Counts 是「当前生效那一份」的计数：以结构为准时数结构，否则数 Markdown 预填。
	Counts ADCounts `json:"counts"`
	// Authorization 是这一版「有没有有效授权」的结论（Gitee #IL48ZS T6）。
	//
	// 为什么不并进 Authority：Authority 回答「以结构还是 Markdown 为准」，
	// 授权回答「这一版能不能当构建输入」。确认过的结构但没授权时两者会分开：
	// Authority 回退 Markdown，Authorization 给出未授权的确切原因。
	// 老账本没有授权事实时这里是迁移口径（source=legacy），WithADAuthorization 才填，
	// ResolveADStructure 自身仍返回 nil——旧结论的字节一个都不变（有 golden 盯着）。
	Authorization *ADAuthorizationState `json:"authorization,omitempty"`
}

// Effective 返回当前生效的那一份结构（可能为 nil）。
func (r ADResolution) Effective() *ADContract {
	if r.Authority == ADAuthorityStructure && r.Structure != nil {
		return r.Structure
	}
	return r.Preview
}

// ValidateADContract 校验一份结构化契约。
//
// 阻断项回答的是「这份结构能不能被当作契约」：路径不合法、方法不认识、
// 接口重复、自依赖、关系指向不存在的实体——这些都不能靠猜补全。
// 提示项回答的是「写得不完整」：缺职责、缺端口、缺载荷——不影响确认。
func ValidateADContract(unit string, c ADContract) []ADIssue {
	out := []ADIssue{}
	add := func(block bool, where, text string) {
		out = append(out, ADIssue{Block: block, Where: where, Text: text})
	}

	seenComp := map[string]bool{}
	for i, comp := range c.Components {
		name := strings.TrimSpace(comp.Name)
		if name == "" {
			add(true, "组件", fmt.Sprintf("第 %d 个组件缺少名称", i+1))
			continue
		}
		if seenComp[name] {
			add(true, "组件", "组件 "+name+" 重复登记")
		}
		seenComp[name] = true
		if strings.TrimSpace(comp.Type) == "" {
			add(false, "组件", "组件 "+name+" 没有类型")
		}
		if strings.TrimSpace(comp.Responsibility) == "" {
			add(false, "组件", "组件 "+name+" 没有写职责")
		}
		if comp.Port < 0 || comp.Port > 65535 {
			add(true, "组件", fmt.Sprintf("组件 %s 的端口 %d 不在 1-65535 范围内", name, comp.Port))
		}
	}

	seenAPI := map[string]bool{}
	for i, a := range c.APIs {
		method := strings.ToUpper(strings.TrimSpace(a.Method))
		path := strings.TrimSpace(a.Path)
		if method == "" || path == "" {
			add(true, "接口", fmt.Sprintf("第 %d 条接口缺少方法或路径", i+1))
			continue
		}
		if !adMethodValid(method) {
			add(true, "接口", fmt.Sprintf("接口 %s %s 的方法 %q 不认识", method, path, a.Method))
		}
		if why := adPathInvalid(path); why != "" {
			add(true, "接口", fmt.Sprintf("接口 %s %s 的路径不合法：%s", method, path, why))
		}
		key := method + " " + path
		if seenAPI[key] {
			add(true, "接口", "接口 "+key+" 重复登记")
		}
		seenAPI[key] = true
		if strings.TrimSpace(a.Response) == "" {
			add(false, "接口", "接口 "+key+" 没有写出参摘要")
		}
	}

	seenEvent := map[string]bool{}
	for i, e := range c.Events {
		topic := strings.TrimSpace(e.Topic)
		if topic == "" {
			add(true, "事件", fmt.Sprintf("第 %d 个事件缺少主题", i+1))
			continue
		}
		if !adTopicValueValid(topic) {
			add(true, "事件", "事件主题 "+topic+" 不合法：需要至少两段小写标识，例如 fee.bill.created")
		}
		dir := NormalizeEventDirection(e.Direction)
		key := dir + " " + topic
		if seenEvent[key] {
			add(true, "事件", "事件 "+key+" 重复登记")
		}
		seenEvent[key] = true
		if strings.TrimSpace(e.Payload) == "" {
			add(false, "事件", "事件 "+topic+" 没有载荷摘要")
		}
	}

	seenEntity := map[string]bool{}
	for i, ent := range c.Entities {
		name := strings.TrimSpace(ent.Name)
		if name == "" {
			add(true, "数据模型", fmt.Sprintf("第 %d 个实体缺少名称", i+1))
			continue
		}
		if seenEntity[name] {
			add(true, "数据模型", "实体 "+name+" 重复登记")
		}
		seenEntity[name] = true
		seenField := map[string]bool{}
		for _, f := range ent.Fields {
			fn := strings.TrimSpace(f.Name)
			if fn == "" {
				add(true, "数据模型", "实体 "+name+" 有一个字段没有名称")
				continue
			}
			if seenField[fn] {
				add(true, "数据模型", "实体 "+name+" 的字段 "+fn+" 重复")
			}
			seenField[fn] = true
		}
	}
	// 关系指向的实体必须在这份契约里：指向别处的实体等于引用一个不存在的模型。
	for _, ent := range c.Entities {
		for _, rel := range ent.Relations {
			target := strings.TrimSpace(rel.Target)
			if target == "" {
				add(true, "数据模型", "实体 "+ent.Name+" 有一条关系没写目标实体")
				continue
			}
			if !seenEntity[target] {
				add(true, "数据模型", "实体 "+ent.Name+" 的关系指向未登记的实体 "+target)
			}
		}
	}

	for i, d := range c.Dependencies {
		depUnit := strings.TrimSpace(d.Unit)
		if depUnit == "" {
			add(true, "依赖", fmt.Sprintf("第 %d 条依赖没写依赖哪个单元", i+1))
			continue
		}
		if depUnit == strings.TrimSpace(unit) {
			add(true, "依赖", "依赖 "+depUnit+" 指向本单元自己；跨单元调用才有依赖")
		}
		ref := strings.TrimSpace(d.Ref)
		switch d.Kind {
		case ADDepAPI:
			if ref == "" {
				add(true, "依赖", "依赖 "+depUnit+" 没写经过哪个接口")
				continue
			}
			m := adMethodRe.FindStringSubmatch(ref)
			if m == nil || adMethodValid(strings.ToUpper(m[1])) == false {
				add(true, "依赖", "依赖 "+depUnit+" 的接口引用 "+ref+" 需要写成「方法 + /路径」")
			}
		case ADDepEvent:
			if !adTopicValueValid(strings.TrimPrefix(ref, "`")) {
				add(true, "依赖", "依赖 "+depUnit+" 的事件引用 "+ref+" 需要写成事件主题（例如 fee.bill.created）")
			}
		default:
			add(true, "依赖", "依赖 "+depUnit+" 的类型 "+d.Kind+" 不认识；只认 api 或 event")
		}
	}
	return out
}

// NormalizeADContract 收敛写法。它不删条目（删条目会让人以为那条没写过），
// 只做大小写、空白与方向的归一，让落账内容与页面显示稳定。
func NormalizeADContract(c ADContract) ADContract {
	out := c
	out.Components = make([]ADComponent, 0, len(c.Components))
	for _, comp := range c.Components {
		comp.Name = strings.TrimSpace(comp.Name)
		comp.Type = strings.TrimSpace(comp.Type)
		comp.Responsibility = strings.TrimSpace(comp.Responsibility)
		out.Components = append(out.Components, comp)
	}
	out.APIs = make([]ADAPI, 0, len(c.APIs))
	for _, a := range c.APIs {
		a.Name = strings.TrimSpace(a.Name)
		a.Method = strings.ToUpper(strings.TrimSpace(a.Method))
		a.Path = strings.TrimSpace(a.Path)
		a.Request = strings.TrimSpace(a.Request)
		a.Response = strings.TrimSpace(a.Response)
		errs := make([]ADApiError, 0, len(a.Errors))
		for _, e := range a.Errors {
			e.Code = strings.TrimSpace(e.Code)
			e.Meaning = strings.TrimSpace(e.Meaning)
			if e.Code == "" {
				continue
			}
			errs = append(errs, e)
		}
		a.Errors = errs
		out.APIs = append(out.APIs, a)
	}
	out.Events = make([]ADEvent, 0, len(c.Events))
	for _, e := range c.Events {
		e.Name = strings.TrimSpace(e.Name)
		e.Topic = strings.TrimSpace(e.Topic)
		// 空方向保持空：确认与生成都要能说「这一条没写方向」，
		// 不能把「没写」悄悄收敛成「发布」（Gitee #IL2RJB）。
		if strings.TrimSpace(e.Direction) != "" {
			e.Direction = NormalizeEventDirection(e.Direction)
		}
		e.Payload = strings.TrimSpace(e.Payload)
		out.Events = append(out.Events, e)
	}
	out.Entities = make([]ADEntity, 0, len(c.Entities))
	for _, ent := range c.Entities {
		ent.Name = strings.TrimSpace(ent.Name)
		fields := make([]ADField, 0, len(ent.Fields))
		for _, f := range ent.Fields {
			f.Name = strings.TrimSpace(f.Name)
			f.Type = strings.TrimSpace(f.Type)
			if f.Name == "" {
				continue
			}
			fields = append(fields, f)
		}
		ent.Fields = fields
		rels := make([]ADRelation, 0, len(ent.Relations))
		for _, r := range ent.Relations {
			r.Name = strings.TrimSpace(r.Name)
			r.Target = strings.TrimSpace(r.Target)
			r.Kind = strings.TrimSpace(r.Kind)
			if r.Target == "" {
				continue
			}
			rels = append(rels, r)
		}
		ent.Relations = rels
		out.Entities = append(out.Entities, ent)
	}
	out.Dependencies = make([]ADDependency, 0, len(c.Dependencies))
	for _, d := range c.Dependencies {
		d.Unit = strings.TrimSpace(d.Unit)
		d.Kind = strings.ToLower(strings.TrimSpace(d.Kind))
		d.Ref = strings.TrimSpace(strings.Trim(d.Ref, "`"))
		out.Dependencies = append(out.Dependencies, d)
	}
	out.ConfirmedBy = strings.TrimSpace(out.ConfirmedBy)
	out.ConfirmedAt = strings.TrimSpace(out.ConfirmedAt)
	out.ExtractedFrom = strings.TrimSpace(out.ExtractedFrom)
	return out
}

// BlockingADIssues 取阻断项，稳定顺序便于报错与单测。
func BlockingADIssues(issues []ADIssue) []ADIssue {
	out := make([]ADIssue, 0, len(issues))
	for _, i := range issues {
		if i.Block {
			out = append(out, i)
		}
	}
	return out
}

// ConfirmedADContract 取一版 AD 里「可被代码生成采用」的结构化契约。
//
// 只有同时满足三件事才返回值：结构存在、人已确认、校验没有阻断。
// 少任何一样都返回 false——调用方必须回退到 Markdown，并说明为什么。
//
// 自 T5 起判定走统一入口（闸=authorize），与确认闸、生成闸同一套规则：
// 旧五块阻断、v2 结构阻断、以及「阻止授权的待确认问题」都算不放行。用 authorize
// 而不是 confirm：这个函数的返回值就是构建输入（pipeline 直接拿它生成代码），
// 一条标了「有答案前不能授权构建」的待确认问题在这里必须真的拦住——否则那句话
// 仍然没有代码在守。它不等于授权动作本身：授权要留下 who/when，属于 P6 的账本。
func ConfirmedADContract(unit string, v Version) (*ADContract, bool) {
	if v.Structured == nil || !v.Structured.Confirmed {
		return nil, false
	}
	return ConfirmedADContractOf(unit, *v.Structured, v.V)
}

// ConfirmedADContractOf 是 ConfirmedADContract 的内容版：给定一份结构（不必是
// 某一版的原件）与它所属的 AD 版本，判它能不能被代码生成采用。
//
// 为什么需要它（T6）：构建输入现在读「被授权的那个版本」，而摘要校验要按
// 「账本里那一版的结构」算。把内容与版本号拆开，让同一条判定既服务「当前版本」
// 也服务「授权指向的旧版本」，不必为了判定把版本对象造出来。
func ConfirmedADContractOf(unit string, structured ADContract, adVersion string) (*ADContract, bool) {
	if !structured.Confirmed {
		return nil, false
	}
	c := NormalizeADContract(structured)
	if len(GateBlockingIssues(ADGateAuthorize, ValidateADDesignForGate(ADGateAuthorize, unit, c, nil, false))) > 0 {
		return nil, false
	}
	if adVersion = strings.TrimSpace(adVersion); adVersion != "" && strings.TrimSpace(c.ExtractedFrom) == "" {
		c.ExtractedFrom = adVersion
	}
	return &c, true
}

// ResolveADStructure 判定一版 AD 的契约以哪一份为准。
//
// 判断是纯函数：同样的一版 AD 必然得到同一个结论，不读时钟、不读环境。
// Markdown 为空时不给预填（抽取一个空正文没有意义）。
//
// 自 T5 起「能不能当权威」与授权闸同一口径（代码生成读的就是这里判出来的结构）：
// v2 各块有阻断（缺 ID、悬空引用、阻止授权的待确认问题等）时同样回退 Markdown，
// 不再只在旧五块上判。Issues 里
// 同时保留旧五块的 ADIssue（页面按 block/where/text 显示）与结构层的 DesignIssue
// （按 code/path 显示），两套来源各自可核，不互相冒充。
func ResolveADStructure(unit string, v Version) ADResolution {
	res := ADResolution{ADVersion: v.V, Issues: []ADIssue{}, Conflicts: []ADConflict{}}
	if strings.TrimSpace(v.MD) != "" {
		preview, issues := ExtractADStructure(v.MD, v.V)
		preview.Confirmed = false
		preview.ConfirmedBy, preview.ConfirmedAt = "", ""
		res.Preview = &preview
		res.Issues = append(res.Issues, issues...)
	}
	if v.Structured != nil {
		draft := NormalizeADContract(*v.Structured)
		structureIssues := ValidateADContract(unit, draft)
		designIssues := ValidateADDesignForGate(ADGateAuthorize, unit, draft, nil, false)
		res.DesignIssues = designIssues
		if !draft.Confirmed {
			res.Draft = &draft
			res.Issues = structureIssues
		} else if len(BlockingADIssues(structureIssues)) == 0 && len(GateBlockingIssues(ADGateAuthorize, designIssues)) == 0 {
			res.Structure = &draft
			res.Issues = structureIssues
		} else {
			// 已确认但校验不过：不能让一份自相矛盾的结构生效。
			res.Draft = &draft
			res.Issues = structureIssues
		}
		if res.Preview != nil {
			// 若 MD 由当前结构化契约确定性派生（首行生成标记摘要与 ADStructureDigest 一致），
			// 则跳过由 Mermaid/DLQ/引文产生的误报冲突；一旦人工改动正文导致标记缺失或摘要不符，立即恢复比对。
			if genDigest, ok := ADMarkdownGeneratedDigest(v.MD); !ok || genDigest != ADStructureDigest(draft) {
				res.Conflicts = ADMarkdownConflicts(*res.Preview, draft)
			}
		}
	}

	// AuthorityText 只说「以谁为准」，原因一律放 Reason：
	// 两者拼在一起会在页面上同一句话出现两遍（tag 里一遍、下面一行再一遍）。
	switch {
	case res.Structure != nil:
		res.Authority = ADAuthorityStructure
		res.AuthorityText = "以结构化契约为准"
		res.Reason = "AD " + v.V + " 的结构由 " + nonEmpty(draftBy(res.Structure), "—") +
			" 于 " + nonEmpty(draftAt(res.Structure), "—") + " 确认，代码生成读这一份"
		res.Counts = res.Structure.Counts()
	case v.Structured == nil:
		res.Authority = ADAuthorityMarkdown
		res.Reason = "这一版 AD 没有结构化区块，按 Markdown 正文生成"
		res.AuthorityText = "以 Markdown 为准"
		res.Counts = res.Preview.Counts()
	case blockedDesignCount(res) > 0 || len(BlockingADIssues(ValidateADContract(unit, NormalizeADContract(*v.Structured)))) > 0:
		n := blockedDesignCount(res)
		if n == 0 {
			n = len(BlockingADIssues(ValidateADContract(unit, NormalizeADContract(*v.Structured))))
		}
		res.Authority = ADAuthorityMarkdown
		res.Reason = fmt.Sprintf("结构化区块有 %d 处阻断问题，按 Markdown 正文生成", n)
		res.AuthorityText = "以 Markdown 为准"
		res.Counts = res.Preview.Counts()
	default:
		res.Authority = ADAuthorityMarkdown
		res.Reason = "结构化区块未确认（抽取只是预填），按 Markdown 正文生成"
		res.AuthorityText = "以 Markdown 为准"
		res.Counts = res.Preview.Counts()
	}
	return res
}

// blockedDesignCount 数授权闸的阻断项：结构与「能不能当构建输入」是同一个问题。
func blockedDesignCount(res ADResolution) int {
	return len(GateBlockingIssues(ADGateAuthorize, res.DesignIssues))
}

func draftBy(c *ADContract) string {
	if c == nil {
		return ""
	}
	return c.ConfirmedBy
}
func draftAt(c *ADContract) string {
	if c == nil {
		return ""
	}
	return c.ConfirmedAt
}
func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// ADMarkdownConflicts 比对 Markdown 预填与结构化契约的接口/事件。
//
// 只比这两类：它们是跨单元调用真正对得上的东西，也是蓝图用的摘要。
// 组件与实体只以结构为准（Markdown 本来就没有可核对的稳定写法）。
func ADMarkdownConflicts(md, structure ADContract) []ADConflict {
	out := []ADConflict{}
	mdAPI := map[string]bool{}
	for _, a := range md.APIs {
		mdAPI[strings.ToUpper(strings.TrimSpace(a.Method))+" "+strings.TrimSpace(a.Path)] = true
	}
	structAPI := map[string]bool{}
	for _, a := range structure.APIs {
		structAPI[strings.ToUpper(strings.TrimSpace(a.Method))+" "+strings.TrimSpace(a.Path)] = true
	}
	for _, key := range sortedKeys(structAPI) {
		if !mdAPI[key] {
			out = append(out, ADConflict{Kind: "api", Ref: key,
				Text: "接口 " + key + " 只在结构化契约里，Markdown 没有声明"})
		}
	}
	for _, key := range sortedKeys(mdAPI) {
		if !structAPI[key] {
			out = append(out, ADConflict{Kind: "api", Ref: key,
				Text: "接口 " + key + " 只在 Markdown 里，结构化契约没有收录"})
		}
	}

	mdEvent := map[string]bool{}
	for _, e := range md.Events {
		mdEvent[NormalizeEventDirection(e.Direction)+" "+strings.TrimSpace(e.Topic)] = true
	}
	structEvent := map[string]bool{}
	for _, e := range structure.Events {
		structEvent[NormalizeEventDirection(e.Direction)+" "+strings.TrimSpace(e.Topic)] = true
	}
	for _, key := range sortedKeys(structEvent) {
		if !mdEvent[key] {
			out = append(out, ADConflict{Kind: "event", Ref: key,
				Text: "事件 " + key + " 只在结构化契约里，Markdown 没有声明"})
		}
	}
	for _, key := range sortedKeys(mdEvent) {
		if !structEvent[key] {
			out = append(out, ADConflict{Kind: "event", Ref: key,
				Text: "事件 " + key + " 只在 Markdown 里，结构化契约没有收录"})
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CheckADDependencies 把结构声明的依赖放到蓝图上核对。
//
// contracts 是目标单元的接口/事件登记（与蓝图页同一份 ComposeBlueprintContract 结论），
// units 是本项目在册（含已归档）的单元 id 集合：用它能分清「蓝图里根本没人登记过这个单元」
// 和「登记过、但这条接口/事件对不上」——两种都给出明确警告，不静默、不判绿。
func CheckADDependencies(unit string, deps []ADDependency, contracts map[string]BlueprintContract, units map[string]bool) []ADIssue {
	out := []ADIssue{}
	warn := func(where, text string) {
		out = append(out, ADIssue{Where: "依赖", Text: where + text})
	}
	for _, d := range deps {
		target := strings.TrimSpace(d.Unit)
		if target == "" {
			warn("", "有一条依赖没写依赖哪个单元，无法核对")
			continue
		}
		if target == strings.TrimSpace(unit) {
			warn(target+"：", "依赖了自己，蓝图里对不上")
			continue
		}
		contract, ok := contracts[target]
		if !units[target] {
			warn(target+"：", "蓝图里没有这个单元，依赖无法解析——请先登记该单元")
			continue
		}
		if !ok {
			warn(target+"：", "蓝图里读不到这个单元的接口/事件，依赖判不了")
			continue
		}
		if contract.Unknown {
			warn(target+"：", "这个单元的接口/事件在蓝图里判不了（"+nonEmpty(contract.Missing, "缺证据")+"），依赖无法核对")
			continue
		}
		switch d.Kind {
		case ADDepAPI:
			if !blueprintHasAPI(contract, d.Ref) {
				warn(target+"：", "蓝图里没有登记 "+d.Ref+"，这条依赖对不上")
			}
		case ADDepEvent:
			if msg := blueprintEventGap(contract, d.Ref); msg != "" {
				warn(target+"：", msg)
			}
		default:
			warn(target+"：", "依赖的类型 "+d.Kind+" 不认识，无法核对")
		}
	}
	return out
}

// blueprintHasAPI 认「方法 + 路径」，也认接口名称：蓝图里手工登记的名称是稳定的。
func blueprintHasAPI(contract BlueprintContract, ref string) bool {
	ref = strings.TrimSpace(ref)
	key := strings.ToUpper(strings.Join(strings.Fields(ref), " "))
	for _, a := range contract.APIs {
		if strings.ToUpper(a.Method+" "+a.Path) == key {
			return true
		}
		if a.Name != "" && a.Name == ref {
			return true
		}
	}
	return false
}

// blueprintEventGap 判定事件依赖。返回空串表示对得上。
func blueprintEventGap(contract BlueprintContract, ref string) string {
	topic := strings.Trim(strings.TrimSpace(ref), "`")
	for _, e := range contract.Events {
		if e.Topic != topic {
			continue
		}
		if NormalizeEventDirection(e.Direction) == "pub" {
			return ""
		}
	}
	for _, e := range contract.Events {
		if e.Topic == topic {
			return "蓝图里 " + topic + " 只登记为订阅方，不能作为对方的对外事件"
		}
	}
	return "蓝图里没有登记事件 " + topic + "，这条依赖对不上"
}

// RenderADContract 把一份结构渲染成确定性的 JSON，用作代码生成的上下文与 digest。
//
// 不用 Markdown 渲染：生成侧要按字段读，JSON 不依赖渲染风格，也不会因
// 表格对齐差异产生不同字节。
func RenderADContract(c ADContract) string {
	norm := NormalizeADContract(c)
	b, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ---------- 从 Markdown 抽取 ----------

var (
	// 表格行或正文里「方法 + 路径」：方法后跟反引号路径或裸路径。
	adMethodRe = regexp.MustCompile(`(?i)\b(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\b\s+` + "`?" + `(/[^` + "`" + `\s|)]*)`)
	// 路径后面可能跟着反引号的收尾，统一剥掉。
	adPathTrimRe = regexp.MustCompile("[`|),;:：]+$")
	// 表格行里的方法单元格：| GET | `/x` | 说明 |
	adTableRe = regexp.MustCompile("(?i)^\\s*\\|\\s*(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\\s*\\|\\s*`?(/[^`|\\s]*)`?\\s*\\|([^|]*)\\|")
	// 事件主题：至少带一个点的小写标识（tag.created、fee.bill.updated）。
	adTopicRe = regexp.MustCompile("`([a-z][a-z0-9_-]*(?:\\.[a-z0-9_-]+)+)`")
	// 事件主题的值（不带反引号）：用于校验与依赖引用。
	adTopicValueRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*(?:\.[a-z0-9_-]+)+$`)
	// 表格分隔行：|---|---| 或 | :--- | ---: |
	adSeparatorRe = regexp.MustCompile(`^\s*\|(\s*:?-{3,}:?\s*\|)+\s*$`)
)

func adMethodValid(m string) bool {
	switch strings.ToUpper(strings.TrimSpace(m)) {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func adTopicValueValid(t string) bool { return adTopicValueRe.MatchString(strings.TrimSpace(t)) }

// adPathInvalid 返回路径不合法的原因；合法时返回空串。
func adPathInvalid(path string) string {
	switch {
	case !strings.HasPrefix(path, "/"):
		return "必须以 / 开头"
	case path == "/":
		return "不能只有根路径"
	case strings.ContainsAny(path, " \t\r\n"):
		return "不能含空白"
	case strings.Contains(path, "//"):
		return "不能有连续斜杠"
	case strings.ContainsAny(path, "`|<>\"'"):
		return "不能含引号或表格符号"
	case strings.Contains(path, "\\"):
		return "不能含反斜杠"
	}
	return ""
}

// 抽取时认的区块。Markdown 里的二级/三级标题按关键词归类。
const (
	adSecNone       = ""
	adSecComponent  = "component"
	adSecAPI        = "api"
	adSecEvent      = "event"
	adSecEntity     = "entity"
	adSecDependency = "dependency"
)

func adSectionOf(line string) string {
	heading := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
	low := strings.ToLower(heading)
	switch {
	case strings.Contains(heading, "组件") || strings.Contains(low, "component"):
		return adSecComponent
	case strings.Contains(heading, "数据模型") || strings.Contains(heading, "实体") ||
		strings.Contains(low, "entity") || strings.Contains(low, "data model") || strings.Contains(low, "domain model"):
		return adSecEntity
	case strings.Contains(heading, "依赖") || strings.Contains(low, "depend"):
		return adSecDependency
	case strings.Contains(heading, "事件") || strings.Contains(low, "event") || strings.Contains(low, "topic"):
		return adSecEvent
	case strings.Contains(heading, "接口") || strings.Contains(low, "api") || strings.Contains(low, "rest"):
		return adSecAPI
	}
	return adSecNone
}

// ExtractADStructure 从 AD 的 Markdown 里抽取结构化契约。
//
// 识别范围刻意保守，因为它只是预填：
//   - 接口只认「表格里 方法 + / 开头的路径」与「正文里 方法 + / 路径」；
//   - 事件只认事件/主题/pubsub 语境下反引号里带点的主题，以及事件区块里的表格；
//   - 组件、数据模型、依赖只认对应区块（组件 / 数据模型 / 依赖）里的表格与依赖清单。
//
// 宁缺毋滥：把一句普通描述误认成契约，比抽不到更糟——后者至少还会说「判不了」。
// 返回的抽取结果一律 Confirmed=false。
func ExtractADStructure(md, adVersion string) (ADContract, []ADIssue) {
	c := ADContract{Confirmed: false, ExtractedFrom: adVersion}
	issues := []ADIssue{}
	lines := strings.Split(md, "\n")

	seenAPI := map[string]bool{}
	seenEvent := map[string]bool{}
	seenComponent := map[string]bool{}
	seenEntity := map[string]bool{}
	seenDep := map[string]bool{}

	section := adSecNone
	var header *adTableHead
	inFence := false
	fenceChar := byte(0)

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			ch := line[0]
			if !inFence {
				inFence = true
				fenceChar = ch
				header = nil
			} else if ch == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if inFence {
			continue
		}
		if line == "" {
			header = nil
			continue
		}
		if strings.HasPrefix(line, "#") {
			section = adSectionOf(line)
			header = nil
			continue
		}
		if strings.HasPrefix(line, "|") {
			// 表格头：下一行是分隔行时，这一行就是列名。
			if header == nil && i+1 < len(lines) && adSeparatorRe.MatchString(lines[i+1]) {
				header = adTableCols(line)
				i++
				continue
			}
			if header != nil {
				adRowInto(&c, section, header, line, adVersion,
					seenAPI, seenEvent, seenComponent, seenEntity, seenDep, &issues)
				continue
			}
			// 没有列名的表格：沿用「方法 + 路径」的整行识别（兼容老写法）。
			adAPIFromRow(&c, line, adVersion, seenAPI, &issues)
			continue
		}
		header = nil
		// 依赖区块的清单行只当依赖读：那里的接口/事件是「别人的」，不是本单元对外的。
		// 把 `GET /api/bills` 同时当成本单元的接口，会让结构凭空多出一条自己并不提供的接口。
		if section == adSecDependency {
			adDependencyFromLine(&c, line, seenDep, &issues)
			continue
		}
		// 正文里的接口声明与事件声明。
		adAPIFromLine(&c, line, adVersion, seenAPI, &issues)
		if e, ok := adEventFromLine(line, adVersion, section == adSecEvent); ok && !seenEvent[eventKey(e)] {
			seenEvent[eventKey(e)] = true
			c.Events = append(c.Events, ADEvent{Name: e.Name, Topic: e.Topic, Direction: e.Direction})
		}
	}

	sort.SliceStable(c.Dependencies, func(i, j int) bool {
		if c.Dependencies[i].Unit != c.Dependencies[j].Unit {
			return c.Dependencies[i].Unit < c.Dependencies[j].Unit
		}
		if c.Dependencies[i].Kind != c.Dependencies[j].Kind {
			return c.Dependencies[i].Kind < c.Dependencies[j].Kind
		}
		return c.Dependencies[i].Ref < c.Dependencies[j].Ref
	})
	return c, issues
}

// adTableHead 是一张表的列名，按从左到右的顺序保存。
//
// 为什么不用 map：找列时「第一个匹配的列」必须确定，map 遍历顺序不定，
// 同一份 Markdown 可能抽出两条不同的接口——那就不是可复算的抽取了。
type adTableHead struct{ cells []string }

// adTableCols 把表头行解析成有序的列名。
func adTableCols(line string) *adTableHead {
	return &adTableHead{cells: adCells(line)}
}

func adCells(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	parts := strings.Split(trimmed, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(strings.Trim(strings.TrimSpace(p), "`")))
	}
	return out
}

// adCol 按列名找下标，从左到右第一个匹配的列胜出。
// 列名做包含匹配：表头写「入参（JSON）」也能对到「入参」。
func (h *adTableHead) col(names ...string) (int, bool) {
	if h == nil {
		return 0, false
	}
	for i, cell := range h.cells {
		low := strings.ToLower(cell)
		for _, want := range names {
			if strings.Contains(low, strings.ToLower(want)) {
				return i, true
			}
		}
	}
	return 0, false
}

func adCell(cells []string, idx int, ok bool) string {
	if !ok || idx < 0 || idx >= len(cells) {
		return ""
	}
	return strings.TrimSpace(cells[idx])
}

// adRowInto 把一行表格按表头映射进结构。表头认不出来时退回「方法 + 路径」识别。
func adRowInto(c *ADContract, section string, header *adTableHead, line, adVersion string,
	seenAPI, seenEvent, seenComponent, seenEntity, seenDep map[string]bool, issues *[]ADIssue) {
	cells := adCells(line)
	methodIdx, hasMethod := header.col("方法", "method")
	pathIdx, hasPath := header.col("路径", "path", "url", "端点")
	if hasMethod && hasPath {
		method := strings.ToUpper(adCell(cells, methodIdx, true))
		path := adPathTrimRe.ReplaceAllString(adCell(cells, pathIdx, true), "")
		if method != "" && path != "" {
			descIdx, hasDesc := header.col("说明", "描述", "desc", "名称", "接口", "name")
			reqIdx, hasReq := header.col("入参", "请求", "request", "req")
			respIdx, hasResp := header.col("出参", "响应", "response", "resp")
			errIdx, hasErr := header.col("错误码", "错误", "error")
			api := ADAPI{Method: method, Path: path}
			api.Name = adCell(cells, descIdx, hasDesc)
			api.Request = adCell(cells, reqIdx, hasReq)
			api.Response = adCell(cells, respIdx, hasResp)
			if hasErr {
				api.Errors = adParseErrors(adCell(cells, errIdx, true))
			}
			if !seenAPI[api.Method+" "+api.Path] {
				seenAPI[api.Method+" "+api.Path] = true
				c.APIs = append(c.APIs, api)
			}
		}
		return
	}

	if topicIdx, ok := header.col("主题", "topic"); ok {
		topic := strings.TrimSpace(strings.Trim(adCell(cells, topicIdx, true), "`"))
		if topic != "" {
			dirIdx, hasDir := header.col("方向", "direction", "dir")
			payloadIdx, hasPayload := header.col("载荷", "payload", "消息")
			nameIdx, hasName := header.col("名称", "name", "事件")
			e := ADEvent{Name: adCell(cells, nameIdx, hasName), Topic: topic,
				Direction: NormalizeEventDirection(adCell(cells, dirIdx, hasDir)),
				Payload:   adCell(cells, payloadIdx, hasPayload)}
			if !seenEvent[eventKey(BlueprintEvent{Topic: e.Topic, Direction: e.Direction})] {
				seenEvent[eventKey(BlueprintEvent{Topic: e.Topic, Direction: e.Direction})] = true
				c.Events = append(c.Events, e)
			}
		}
		return
	}

	switch section {
	case adSecComponent:
		if nameIdx, ok := header.col("名称", "组件", "name"); ok {
			name := adCell(cells, nameIdx, true)
			if name != "" && !seenComponent[name] {
				seenComponent[name] = true
				typeIdx, hasType := header.col("类型", "type")
				respIdx, hasResp := header.col("职责", "responsibility", "描述", "说明")
				portIdx, hasPort := header.col("端口", "port")
				comp := ADComponent{Name: name, Type: adCell(cells, typeIdx, hasType),
					Responsibility: adCell(cells, respIdx, hasResp)}
				if hasPort {
					comp.Port = adParsePort(adCell(cells, portIdx, true))
				}
				c.Components = append(c.Components, comp)
			}
			return
		}
	case adSecEntity:
		if nameIdx, ok := header.col("实体", "名称", "entity"); ok {
			name := adCell(cells, nameIdx, true)
			if name == "" {
				return
			}
			fieldIdx, hasField := header.col("字段", "field", "属性")
			relIdx, hasRel := header.col("关系", "relation")
			idx := -1
			for i := range c.Entities {
				if c.Entities[i].Name == name {
					idx = i
					break
				}
			}
			if idx < 0 {
				seenEntity[name] = true
				c.Entities = append(c.Entities, ADEntity{Name: name})
				idx = len(c.Entities) - 1
			}
			if hasField {
				c.Entities[idx].Fields = append(c.Entities[idx].Fields, adParseFields(adCell(cells, fieldIdx, true))...)
			}
			if hasRel {
				c.Entities[idx].Relations = append(c.Entities[idx].Relations, adParseRelations(adCell(cells, relIdx, true))...)
			}
			return
		}
	case adSecDependency:
		if unitIdx, ok := header.col("单元", "unit", "依赖"); ok {
			target := strings.TrimSpace(strings.Trim(adCell(cells, unitIdx, true), "`"))
			kindIdx, hasKind := header.col("类型", "kind")
			refIdx, hasRef := header.col("引用", "ref", "接口", "事件", "经")
			if target == "" {
				return
			}
			d := ADDependency{Unit: target, Kind: adDepKind(adCell(cells, kindIdx, hasKind)),
				Ref: adCell(cells, refIdx, hasRef)}
			key := d.Unit + "\x00" + d.Kind + "\x00" + d.Ref
			if !seenDep[key] {
				seenDep[key] = true
				c.Dependencies = append(c.Dependencies, d)
			}
			return
		}
	}
	// 表头认不出来：这一行仍可能是老的「| GET | /x | 说明 |」写法。
	adAPIFromRow(c, line, adVersion, seenAPI, issues)
}

func adDepKind(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(low, "event") || strings.Contains(raw, "事件"):
		return ADDepEvent
	case strings.Contains(low, "api") || strings.Contains(raw, "接口") || strings.Contains(raw, "http"):
		return ADDepAPI
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

func adParsePort(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	var port int
	if _, err := fmt.Sscanf(raw, "%d", &port); err != nil {
		return -1 // 端口写成「先不定」之类：落成非法值，由校验说清，不静默当 0
	}
	return port
}

// adParseErrors 把「409 冲突、404 不存在」拆成错误码。认不出来就整串留一条。
func adParseErrors(raw string) []ADApiError {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '、' || r == '，' || r == ',' || r == ';' || r == '；'
	})
	out := make([]ADApiError, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		code, meaning := p, ""
		fields := strings.Fields(p)
		if len(fields) > 1 {
			code, meaning = fields[0], strings.Join(fields[1:], " ")
		}
		out = append(out, ADApiError{Code: code, Meaning: meaning})
	}
	return out
}

// adParseFields 解析「id:bigint*、amount:decimal」这样的字段串；末尾 * 表示必填。
func adParseFields(raw string) []ADField {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '、' || r == '，' || r == ',' || r == '；' || r == ';'
	})
	out := make([]ADField, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		f := ADField{}
		if strings.HasSuffix(p, "*") {
			f.Required = true
			p = strings.TrimSuffix(p, "*")
		}
		name, typ, ok := strings.Cut(p, ":")
		if !ok {
			name, typ, ok = strings.Cut(p, "：")
		}
		f.Name = strings.TrimSpace(name)
		if ok {
			f.Type = strings.TrimSpace(typ)
		}
		if f.Name == "" {
			continue
		}
		out = append(out, f)
	}
	return out
}

// adParseRelations 解析「账单:1:n、户号」这样的关系串。
func adParseRelations(raw string) []ADRelation {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '、' || r == '，' || r == ',' || r == '；' || r == ';'
	})
	out := make([]ADRelation, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		left, right, ok := strings.Cut(p, ":")
		if !ok {
			left, right, ok = strings.Cut(p, "：")
		}
		if !ok {
			out = append(out, ADRelation{Target: p})
			continue
		}
		// 冒号左右哪边像基数（1:1 / 1:n / n:m）就把它当 kind。
		if isCardinality(right) {
			out = append(out, ADRelation{Target: strings.TrimSpace(left), Kind: strings.TrimSpace(right)})
			continue
		}
		out = append(out, ADRelation{Name: strings.TrimSpace(left), Target: strings.TrimSpace(right)})
	}
	return out
}

func isCardinality(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "1:1", "1:n", "n:1", "n:m", "1-1", "1-n", "n-m":
		return true
	}
	return false
}

func adAPIFromRow(c *ADContract, line, adVersion string, seen map[string]bool, issues *[]ADIssue) {
	m := adTableRe.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return
	}
	method := strings.ToUpper(m[1])
	path := adPathTrimRe.ReplaceAllString(strings.TrimSpace(m[2]), "")
	desc := strings.TrimSpace(m[3])
	if path == "" {
		return
	}
	api := ADAPI{Name: desc, Method: method, Path: path}
	if api.Name == "" {
		api.Name = method + " " + path
	}
	if !seen[api.Method+" "+api.Path] {
		seen[api.Method+" "+api.Path] = true
		c.APIs = append(c.APIs, api)
	}
}

func adAPIFromLine(c *ADContract, line, adVersion string, seen map[string]bool, issues *[]ADIssue) {
	m := adMethodRe.FindStringSubmatch(line)
	if m == nil {
		return
	}
	method := strings.ToUpper(m[1])
	path := adPathTrimRe.ReplaceAllString(strings.TrimSpace(m[2]), "")
	if path == "" {
		return
	}
	api := ADAPI{Name: strings.TrimSpace(line), Method: method, Path: path}
	if !seen[api.Method+" "+api.Path] {
		seen[api.Method+" "+api.Path] = true
		c.APIs = append(c.APIs, api)
	}
}

// adDependencyFromLine 认依赖区块里的清单行：
//
//   - 依赖 `fee`：`GET /api/fees`
//   - 依赖 `fee` 经事件 `fee.bill.created`
//
// 只认这一种结构清晰的写法；写成散文的不抽，免得把一句描述当成依赖。
func adDependencyFromLine(c *ADContract, line string, seen map[string]bool, issues *[]ADIssue) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "-") && !strings.HasPrefix(trimmed, "*") {
		return
	}
	body := strings.TrimSpace(strings.TrimLeft(trimmed, "-*"))
	if !strings.HasPrefix(body, "依赖") {
		return
	}
	body = strings.TrimSpace(strings.TrimPrefix(body, "依赖"))
	unit, rest, ok := adBacktickToken(body)
	if !ok {
		return
	}
	kind := ADDepAPI
	if strings.Contains(rest, "事件") {
		kind = ADDepEvent
	}
	ref := ""
	if m := adMethodRe.FindStringSubmatch(rest); m != nil {
		ref = strings.ToUpper(m[1]) + " " + adPathTrimRe.ReplaceAllString(strings.TrimSpace(m[2]), "")
	} else if m := adTopicRe.FindStringSubmatch(rest); m != nil {
		ref = m[1]
		kind = ADDepEvent
	}
	if ref == "" {
		*issues = append(*issues, ADIssue{Where: "依赖",
			Text: "依赖 " + unit + " 没有写明经过哪个接口或事件，没有抽取"})
		return
	}
	d := ADDependency{Unit: unit, Kind: kind, Ref: ref}
	key := d.Unit + "\x00" + d.Kind + "\x00" + d.Ref
	if seen[key] {
		return
	}
	seen[key] = true
	c.Dependencies = append(c.Dependencies, d)
}

// adBacktickToken 取正文里第一个反引号标识，返回它和剩下的文本。
func adBacktickToken(s string) (string, string, bool) {
	start := strings.Index(s, "`")
	if start < 0 {
		return "", s, false
	}
	end := strings.Index(s[start+1:], "`")
	if end < 0 {
		return "", s, false
	}
	token := strings.TrimSpace(s[start+1 : start+1+end])
	rest := s[:start] + s[start+1+end+1:]
	return token, rest, token != ""
}

// ExtractADContract 从 AD 的 Markdown 里读出接口与事件声明（蓝图摘要）。
//
// 它是 ExtractADStructure 的降维结果：接口取「方法 + 路径 + 名称」，
// 事件取「主题 + 方向 + 载荷」。蓝图与结构化 AD 因此不可能出现两套解析。
func ExtractADContract(md, adVersion string) ([]BlueprintAPI, []BlueprintEvent) {
	c, _ := ExtractADStructure(md, adVersion)
	apis := make([]BlueprintAPI, 0, len(c.APIs))
	for _, a := range c.APIs {
		name := a.Name
		if name == "" {
			name = a.Method + " " + a.Path
		}
		apis = append(apis, BlueprintAPI{
			Name: name, Method: a.Method, Path: a.Path,
			Request: a.Request, Response: a.Response,
			Source: SourceADExtract, ADVersion: adVersion,
		})
	}
	events := make([]BlueprintEvent, 0, len(c.Events))
	for _, e := range c.Events {
		name := e.Name
		if name == "" {
			name = e.Topic
		}
		events = append(events, BlueprintEvent{
			Name: name, Topic: e.Topic, Direction: NormalizeEventDirection(e.Direction),
			Payload: e.Payload, Source: SourceADExtract, ADVersion: adVersion,
		})
	}
	sort.SliceStable(apis, func(i, j int) bool { return apiKey(apis[i]) < apiKey(apis[j]) })
	sort.SliceStable(events, func(i, j int) bool { return eventKey(events[i]) < eventKey(events[j]) })
	return apis, events
}

// eventFromADLine 转成结构化事件。只在该行明确在讲事件时才抽主题。
//
// 为什么加这层门槛：AD 里到处是反引号（go.mod、i3/auth），
// 不加门槛会把它们当成事件主题。sectionEvent 为真表示这一行已经在
// 「事件」区块里，本身就算语境。
func adEventFromLine(line, adVersion string, sectionEvent bool) (BlueprintEvent, bool) {
	lower := strings.ToLower(line)
	signal := sectionEvent || strings.Contains(line, "事件") || strings.Contains(line, "主题") ||
		strings.Contains(lower, "topic") || strings.Contains(lower, "pubsub") ||
		strings.Contains(lower, "pub/sub") || strings.Contains(lower, "pub-sub")
	if !signal {
		return BlueprintEvent{}, false
	}
	m := adTopicRe.FindStringSubmatch(line)
	if m == nil {
		return BlueprintEvent{}, false
	}
	topic := m[1]
	// 方向按「这句话先说哪个动作」判：一句 AD 常常写成
	// 「发布 topic X，供账单订阅」——先说的是发布方，把它判成订阅方就反了。
	direction := "pub"
	pubAt := firstIndex(lower, "发布", "publish", "produce", "emit")
	subAt := firstIndex(lower, "订阅", "subscribe", "consume", "消费")
	if subAt >= 0 && (pubAt < 0 || subAt < pubAt) {
		direction = "sub"
	}
	return BlueprintEvent{
		Name: topic, Topic: topic, Direction: direction,
		Source: SourceADExtract, ADVersion: adVersion,
	}, true
}
