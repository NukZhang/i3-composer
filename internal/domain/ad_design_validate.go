package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 结构化设计模型的结构层校验（Gitee #IL48ZS T1）。
//
// 只判确定性规则：缺稳定 ID、重复 ID、引用目标不存在、PBC 资源无主、接口方向
// 冲突、事件无生产者、聚合缺根、表引不到聚合、关系端点缺失。需要模型判断的规则
// （角色覆盖可疑、职责重叠、概念未落聚合等）留给后续阶段，这里一条都不做——
// 把「像不像」写进校验器会让同一份结构因模型换版而时红时绿。
//
// 与 ValidateADContract 的分层：
//   - ValidateADContract 仍只判「这份旧五块能不能当契约」，口径与判定项一个字不改；
//   - ValidateADDesignModel 判「设计模型 v2 的结构是否自洽」，产出带稳定 code、
//     对象路径、严重度的诊断（DesignIssue）。
//
// 旧契约（schemaVersion 0/1）没有 v2 各块，跑本校验不会多出任何问题；
// 唯一例外是版本号本身不认识的契约（SCHEMA_VERSION_UNSUPPORTED）。

// ADIssueSeverity 的取值。与 DesignIssue.Severity 同一口径。
const (
	ADSeverityBlock   = "block"   // 阻断：结构不自洽，不能确认为契约
	ADSeverityWarn    = "warn"    // 警告：写得不完整或可疑，不拦确认
	ADSeverityConfirm = "confirm" // 待确认：业务上没定，需要人来拍
)

// DesignIssue 是一条设计模型诊断。
//
// Code 是稳定码：同一条规则永远同一个码，页面与测试都按它匹配，不按文案匹配。
// Path 是对象路径（例如 pbcs[2].datastores[0]），定位到具体对象而不是整份契约。
type DesignIssue struct {
	Code     string   `json:"code"`
	Path     string   `json:"path"`
	Severity string   `json:"severity"`
	Text     string   `json:"text"`
	Hint     string   `json:"hint,omitempty"`
	Refs     []string `json:"refs,omitempty"`
	// Blocks 是这条诊断会拦哪几道闸（取 ADGate* 的字符串值），T5 追加。
	//
	// 为什么需要它：severity 回答「这问题有多严重」，闸回答「这一步放不放行」，
	// 两者不是一回事——阻止授权的待确认问题 severity 是 confirm（确认只提示），
	// 但它拦授权与代码生成。只有 ValidateADDesignForGate* 会填它；其余来源
	// （解析器、阶段闸）留空，表示「不是按闸产出的」，omitempty 保证旧载荷字节不变。
	Blocks []string `json:"blocks,omitempty"`
}

// 稳定 issue code。新增规则在这里加一行，别在调用处写字面量。
const (
	CodeSchemaVersionUnsupported   = "SCHEMA_VERSION_UNSUPPORTED"
	CodeIDMissing                  = "ID_MISSING"
	CodeIDDuplicate                = "ID_DUPLICATE"
	CodeIDMalformed                = "ID_MALFORMED"
	CodeRefTargetMissing           = "REF_TARGET_MISSING"
	CodePBCResourceNoOwner         = "PBC_RESOURCE_NO_OWNER"
	CodeAPIDirectionConflict       = "API_DIRECTION_CONFLICT"
	CodeEventNoProducer            = "EVENT_NO_PRODUCER"
	CodeAggregateRootMissing       = "AGGREGATE_ROOT_MISSING"
	CodeAggregateRootUnknown       = "AGGREGATE_ROOT_UNKNOWN"
	CodeAggregateIdentityDuplicate = "AGGREGATE_IDENTITY_DUPLICATE"
	CodeTableAggregateMissing      = "TABLE_AGGREGATE_MISSING"
	CodeRelationEndpointMissing    = "RELATION_ENDPOINT_MISSING"
	CodePBCNoResponsibility        = "PBC_NO_RESPONSIBILITY"
	CodeConceptColorUnknown        = "CONCEPT_COLOR_UNKNOWN"
	CodeIndexColumnUnknown         = "INDEX_COLUMN_UNKNOWN"
	CodeSequenceRefUnknown         = "SEQUENCE_REF_UNKNOWN"
	CodeOpenQuestionBlocks         = "OPEN_QUESTION_BLOCKS_AUTHORIZATION"
)

// designCollector 收集诊断，顺便维持「同一规则同一路径只报一次」。
//
// 为什么要去重：跨块引用会从两个方向看到同一个悬空引用（表说聚合 A 不存在、
// 聚合列表里也确实没有 A），报两遍会让人以为有两处问题。
type designCollector struct {
	out  []DesignIssue
	seen map[string]bool
}

func newDesignCollector() *designCollector {
	return &designCollector{out: []DesignIssue{}, seen: map[string]bool{}}
}

func (d *designCollector) add(severity, code, path, text, hint string, refs ...string) {
	key := code + "\x00" + path + "\x00" + text
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	d.out = append(d.out, DesignIssue{
		Code: code, Path: path, Severity: severity, Text: text, Hint: hint, Refs: refs,
	})
}

// validateID 判一个对象有没有稳定 ID、格式对不对。返回 false 表示这个对象
// 不该参与后续引用校验（没有 ID 的对象无法被引用，但它的其它字段仍要判）。
func (d *designCollector) validateID(path, id string) bool {
	if strings.TrimSpace(id) == "" {
		d.add(ADSeverityBlock, CodeIDMissing, path,
			path+" 缺少稳定 ID",
			"按「前缀-三位序号」补 ID（例如 PBC-001）；ID 由结构顺序决定，不用随机数或时间戳")
		return false
	}
	if !ADIDWellFormed(id) {
		d.add(ADSeverityBlock, CodeIDMalformed, path,
			fmt.Sprintf("%s 的 ID %q 不符合「前缀-三位序号」格式", path, id),
			"前缀取 2-6 个大写字母，序号至少三位数字，例如 AGG-001")
	}
	return true
}

// ValidateADDesignModel 校验一份契约的设计模型结构，返回稳定排序的诊断。
//
// 纯函数：同一份契约永远得到同一组诊断与同一顺序（按 code、path、text 排）。
// 调用方不需要先 Normalize：这里只看字段值，不做写法收敛。
func ValidateADDesignModel(c ADContract) []DesignIssue {
	d := newDesignCollector()

	if v := EffectiveADSchemaVersion(c); v > ADContractSchemaVersion {
		d.add(ADSeverityBlock, CodeSchemaVersionUnsupported, "schemaVersion",
			fmt.Sprintf("schemaVersion=%d 超出当前支持的 %d", c.SchemaVersion, ADContractSchemaVersion),
			"当前版本只读到 v"+fmt.Sprint(ADContractSchemaVersion)+"；更高版本要用对应版本的读取器，不能按 v2 猜字段")
	}

	// v2 要求每个设计对象都有 ID；旧五块（组件/接口/事件/实体）只在 v2 契约里要求，
	// 因为 v1 账本本来就只写了名称与路径，补 ID 属于升级动作，不在读取时做。
	requireLegacyIDs := EffectiveADSchemaVersion(c) >= ADContractSchemaVersion

	ids := ADIDSet(c)
	seenID := map[string]string{}

	noteID := func(id, path string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if prev, ok := seenID[id]; ok {
			d.add(ADSeverityBlock, CodeIDDuplicate, path,
				fmt.Sprintf("ID %s 重复登记（已出现在 %s）", id, prev),
				"ID 是全局引用键，同一串字符只能指一个对象", id)
			return
		}
		seenID[id] = path
	}

	// ref 判一个引用是否指向存在的对象；空串按「没写」处理，由各块自己决定是否阻断。
	ref := func(path, field, id, hint string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if !ids[id] {
			d.add(ADSeverityBlock, CodeRefTargetMissing, path+"."+field,
				fmt.Sprintf("%s 引用 %q，但契约里没有这个对象", path+"."+field, id),
				hint, id)
		}
	}
	refList := func(path, field string, list []string, hint string) {
		for i, id := range list {
			ref(fmt.Sprintf("%s.%s[%d]", path, field, i), "", id, hint)
		}
	}

	// ---------- 需求 / 参与者 / 场景 / 规则 / 待确认 ----------
	for i, x := range c.Requirements {
		p := fmt.Sprintf("requirements[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.Actors {
		p := fmt.Sprintf("actors[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.Scenarios {
		p := fmt.Sprintf("scenarios[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "actorIds", x.ActorIDs, "场景引用的参与者必须先在 actors 里登记")
		refList(p, "requirementIds", x.RequirementIDs, "场景引用的需求必须先在 requirements 里登记")
	}
	for i, x := range c.BusinessRules {
		p := fmt.Sprintf("businessRules[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "requirementIds", x.RequirementIDs, "规则引用的需求必须先在 requirements 里登记")
		refList(p, "scenarioIds", x.ScenarioIDs, "规则引用的场景必须先在 scenarios 里登记")
	}
	for i, x := range c.OpenQuestions {
		p := fmt.Sprintf("openQuestions[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "refs", x.Refs, "待确认问题引用的对象必须存在")
		if x.BlocksAuthorization {
			d.add(ADSeverityConfirm, CodeOpenQuestionBlocks, p,
				"待确认问题 "+strings.TrimSpace(x.ID)+" 被标记为阻止授权",
				"这条问题没有答案前不能授权构建；把它确认掉或改成不阻断")
		}
	}

	// ---------- 领域 / 上下文 ----------
	for i, x := range c.Domains {
		p := fmt.Sprintf("domains[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.Subdomains {
		p := fmt.Sprintf("subdomains[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "domainId", x.DomainID, "子域必须挂在已登记的领域下")
	}
	for i, x := range c.BoundedContexts {
		p := fmt.Sprintf("boundedContexts[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "subdomainId", x.SubdomainID, "上下文必须挂在已登记的子域下")
	}
	for i, x := range c.ContextMappings {
		p := fmt.Sprintf("contextMappings[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		missingEndpoint := strings.TrimSpace(x.FromContextID) == "" || strings.TrimSpace(x.ToContextID) == ""
		if missingEndpoint {
			d.add(ADSeverityBlock, CodeRelationEndpointMissing, p,
				p+" 的上下文映射缺端点",
				"映射的两个端点都必须写成已登记的上下文 ID")
		}
		ref(p, "fromContextId", x.FromContextID, "映射起点必须是已登记的上下文")
		ref(p, "toContextId", x.ToContextID, "映射终点必须是已登记的上下文")
	}

	// ---------- PBC ----------
	for i, x := range c.PBCs {
		p := fmt.Sprintf("pbcs[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		if strings.TrimSpace(x.Responsibility) == "" {
			d.add(ADSeverityWarn, CodePBCNoResponsibility, p, p+" 没有写职责",
				"PBC 的职责是边界依据；没写就没法判断它该拥有哪些实体与资源")
		}
		ref(p, "contextId", x.ContextID, "PBC 必须归属到已登记的上下文")
		ref(p, "deploymentId", x.DeploymentID, "PBC 指向的部署单元必须已登记")
		refList(p, "dependsOnPbcIds", x.DependsOnPBCIDs, "PBC 依赖必须指向已登记的 PBC")
	}

	// ---------- 概念 ----------
	for i, x := range c.Concepts {
		p := fmt.Sprintf("concepts[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "domainId", x.DomainID, "概念必须归属到已登记的领域")
		ref(p, "contextId", x.ContextID, "概念必须归属到已登记的上下文")
		if x.Color != "" && !adConceptColorValid(x.Color) {
			d.add(ADSeverityWarn, CodeConceptColorUnknown, p+".color",
				fmt.Sprintf("概念 %s 的四色语义 %q 不认识", strings.TrimSpace(x.ID), x.Color),
				"只认 role / party_place_thing / description / moment_interval；判不了就留空表示待确认")
		}
	}
	for i, x := range c.ConceptRelations {
		p := fmt.Sprintf("conceptRelations[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		if strings.TrimSpace(x.FromConceptID) == "" || strings.TrimSpace(x.ToConceptID) == "" {
			d.add(ADSeverityBlock, CodeRelationEndpointMissing, p,
				p+" 的概念关系缺端点",
				"关系的两端都必须写成已登记的概念 ID")
		}
		ref(p, "fromConceptId", x.FromConceptID, "关系起点必须是已登记的概念")
		ref(p, "toConceptId", x.ToConceptID, "关系终点必须是已登记的概念")
	}

	// ---------- 聚合（含聚合下的实体/值对象/命令/不变量/状态机/领域服务/领域事件） ----------
	entityNames := map[int]map[string]bool{}
	aggregateIdentities := map[string]string{}
	for i, a := range c.Aggregates {
		p := fmt.Sprintf("aggregates[%d]", i)
		d.validateID(p, a.ID)
		noteID(a.ID, p)
		ref(p, "pbcId", a.PBCID, "聚合必须归属到已登记的 PBC")
		ref(p, "contextId", a.ContextID, "聚合必须归属到已登记的上下文")
		// 业务身份是跨聚合对齐业务对象的主键；同一个身份挂在两个聚合上不能静默成立。
		if identity := strings.TrimSpace(a.Identity); identity != "" {
			if prev, ok := aggregateIdentities[identity]; ok {
				d.add(ADSeverityWarn, CodeAggregateIdentityDuplicate, p+".identity",
					fmt.Sprintf("%s 的身份标识 %q 与 %s 重复", p, identity, prev),
					"同一个业务身份只能由一个聚合负责；不同聚合应使用可区分的身份标识")
			} else {
				aggregateIdentities[identity] = p
			}
		}

		// 聚合根：没有根就没有一致性边界，这是阻断；根写了但与聚合内实体对不上只是警告。
		root := strings.TrimSpace(a.Root)
		names := map[string]bool{}
		for _, e := range a.Entities {
			if n := strings.TrimSpace(e.Name); n != "" {
				names[n] = true
			}
		}
		entityNames[i] = names
		if root == "" {
			d.add(ADSeverityBlock, CodeAggregateRootMissing, p,
				p+" 没有聚合根",
				"聚合必须写出一致性边界的根（实体名）；没有根就没有不变的约束")
		} else if !names[root] && !strings.EqualFold(root, strings.TrimSpace(a.Name)) {
			d.add(ADSeverityWarn, CodeAggregateRootUnknown, p+".root",
				fmt.Sprintf("%s 的聚合根 %q 不在聚合内的实体里", p, root),
				"根要么写实体名，要么与聚合同名")
		}

		for j, e := range a.Entities {
			ep := fmt.Sprintf("%s.entities[%d]", p, j)
			d.validateID(ep, e.ID)
			noteID(e.ID, ep)
		}
		for j, v := range a.ValueObjects {
			vp := fmt.Sprintf("%s.valueObjects[%d]", p, j)
			d.validateID(vp, v.ID)
			noteID(v.ID, vp)
		}
		for j, cmd := range a.Commands {
			cp := fmt.Sprintf("%s.commands[%d]", p, j)
			d.validateID(cp, cmd.ID)
			noteID(cmd.ID, cp)
			refList(cp, "ruleIds", cmd.RuleIDs, "命令必须回指业务规则，否则就是凭空加的动作")
		}
		for j, inv := range a.Invariants {
			ip := fmt.Sprintf("%s.invariants[%d]", p, j)
			d.validateID(ip, inv.ID)
			noteID(inv.ID, ip)
			refList(ip, "ruleIds", inv.RuleIDs, "不变量必须回指业务规则")
		}
		for j, st := range a.StateMachine {
			sp := fmt.Sprintf("%s.stateMachine[%d]", p, j)
			d.validateID(sp, st.ID)
			noteID(st.ID, sp)
			ref(sp, "ruleId", st.RuleID, "状态迁移必须回指业务规则")
		}
		for j, ds := range a.DomainServices {
			dp := fmt.Sprintf("%s.domainServices[%d]", p, j)
			d.validateID(dp, ds.ID)
			noteID(ds.ID, dp)
		}
		for j, de := range a.DomainEvents {
			ep := fmt.Sprintf("%s.domainEvents[%d]", p, j)
			d.validateID(ep, de.ID)
			noteID(de.ID, ep)
		}
	}

	// 顶层复用的值对象/领域服务/命令/不变量/状态迁移/领域事件同样要有 ID。
	for i, x := range c.ValueObjects {
		p := fmt.Sprintf("valueObjects[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.DomainServices {
		p := fmt.Sprintf("domainServices[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.Commands {
		p := fmt.Sprintf("commands[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "ruleIds", x.RuleIDs, "命令必须回指业务规则")
	}
	for i, x := range c.Invariants {
		p := fmt.Sprintf("invariants[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "ruleIds", x.RuleIDs, "不变量必须回指业务规则")
	}
	for i, x := range c.StateTransitions {
		p := fmt.Sprintf("stateTransitions[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "ruleId", x.RuleID, "状态迁移必须回指业务规则")
	}
	for i, x := range c.DomainEvents {
		p := fmt.Sprintf("domainEvents[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}

	// ---------- 资源：必须有主 ----------
	hasOwner := func(pbcID, compID string) bool {
		return strings.TrimSpace(pbcID) != "" || strings.TrimSpace(compID) != ""
	}
	for i, x := range c.Components {
		p := fmt.Sprintf("components[%d]", i)
		if requireLegacyIDs {
			d.validateID(p, x.ID)
			noteID(x.ID, p)
			if !hasOwner(x.OwnerPBCID, "") {
				d.add(ADSeverityBlock, CodePBCResourceNoOwner, p,
					fmt.Sprintf("组件 %q 没有归属 PBC", strings.TrimSpace(x.Name)),
					"组件是 PBC 的部署资源；写 ownerPbcId 才能判它属于哪个边界", x.ID)
			}
		}
		ref(p, "ownerPbcId", x.OwnerPBCID, "组件归属的 PBC 必须已登记")
	}
	for i, x := range c.Datastores {
		p := fmt.Sprintf("datastores[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		if !hasOwner(x.OwnerPBCID, x.OwnerComponentID) {
			d.add(ADSeverityBlock, CodePBCResourceNoOwner, p,
				fmt.Sprintf("数据存储 %q 没有归属 PBC 或组件", strings.TrimSpace(x.Name)),
				"资源无主就等于没人负责它的数据边界；写 ownerPbcId 或 ownerComponentId", x.ID)
		}
		ref(p, "ownerPbcId", x.OwnerPBCID, "数据存储归属的 PBC 必须已登记")
		ref(p, "ownerComponentId", x.OwnerComponentID, "数据存储归属的组件必须已登记")
	}
	for i, x := range c.Middleware {
		p := fmt.Sprintf("middleware[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		if !hasOwner(x.OwnerPBCID, x.OwnerComponentID) {
			d.add(ADSeverityBlock, CodePBCResourceNoOwner, p,
				fmt.Sprintf("中间件 %q 没有归属 PBC 或组件", strings.TrimSpace(x.Name)),
				"资源无主就等于没人负责它的运维与权限；写 ownerPbcId 或 ownerComponentId", x.ID)
		}
		ref(p, "ownerPbcId", x.OwnerPBCID, "中间件归属的 PBC 必须已登记")
		ref(p, "ownerComponentId", x.OwnerComponentID, "中间件归属的组件必须已登记")
	}
	for i, x := range c.Deployments {
		p := fmt.Sprintf("deployments[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "pbcId", x.PBCID, "部署单元归属的 PBC 必须已登记")
		refList(p, "componentIds", x.ComponentIDs, "部署单元引用的组件必须已登记")
	}

	isPBCDetail := strings.TrimSpace(c.StageScope) == ADStageScopePBCDetail
	// 单 PBC 详细设计（pbc_detail）仅包含本 PBC 定义，允许在跨 PBC 事件与东西向接口消费方中引用同项目兄弟 PBC ID（PBC-xxx），
	// 不把合法的兄弟 PBC 消费方误判为 REF_TARGET_MISSING。
	isSiblingPBCID := func(id string) bool {
		if !isPBCDetail {
			return false
		}
		id = strings.TrimSpace(id)
		return ADIDWellFormed(id) && strings.HasPrefix(strings.ToUpper(id), ADPrefixPBC+"-")
	}
	consumerRefList := func(path, field string, list []string, allowSiblingPBC bool, hint string) {
		for i, id := range list {
			trimmed := strings.TrimSpace(id)
			if allowSiblingPBC && isSiblingPBCID(trimmed) {
				continue
			}
			ref(fmt.Sprintf("%s.%s[%d]", path, field, i), "", trimmed, hint)
		}
	}

	// ---------- 接口与事件 ----------
	type apiOwnership struct {
		path      string
		direction string
	}
	apiOwner := map[string]apiOwnership{}
	for i, a := range c.APIs {
		p := fmt.Sprintf("apis[%d]", i)
		if requireLegacyIDs {
			d.validateID(p, a.ID)
			noteID(a.ID, p)
		}
		ref(p, "providerPbcId", a.ProviderPBCID, "接口提供方必须是已登记的 PBC")
		ref(p, "providerComponentId", a.ProviderComponentID, "接口提供方组件必须已登记")
		consumerRefList(p, "consumers", a.Consumers, strings.TrimSpace(a.Direction) == ADAPIDirectionEastWest, "接口消费方必须是已登记的端/角色或 PBC")
		key := adAPIKey(a.Method, a.Path)
		if key != "" {
			apiOwner[key] = apiOwnership{path: p, direction: strings.TrimSpace(a.Direction)}
		}
	}

	// 同一 method+path 出现方向相反的归属：这是系统层面最直接的冲突——
	// 一个说「我提供」，另一个说「我按协作方契约使用」，落成代码会两边都生成一半。
	specDirection := map[string]map[string]string{} // apiKey → direction → path
	for i, s := range c.APISpecs {
		p := fmt.Sprintf("apiSpecs[%d]", i)
		d.validateID(p, s.ID)
		noteID(s.ID, p)
		if strings.TrimSpace(s.APIID) == "" {
			d.add(ADSeverityBlock, CodeRelationEndpointMissing, p,
				p+" 没有写明关联哪条接口",
				"apiId 写成「METHOD 空格 路径」，与 apis 里的接口键同口径")
		}
		if own, ok := apiOwner[strings.TrimSpace(s.APIID)]; ok {
			if own.direction != "" && s.Direction != "" && own.direction != s.Direction {
				d.add(ADSeverityBlock, CodeAPIDirectionConflict, p,
					fmt.Sprintf("接口 %s 在 %s 与 %s 的方向相反（%s / %s）",
						s.APIID, own.path, p, own.direction, s.Direction),
					"同一 method+path 只能有一种方向归属；跨域协作请写成两条不同的接口或改方向", s.APIID)
			}
		} else if strings.TrimSpace(s.APIID) != "" {
			d.add(ADSeverityBlock, CodeRefTargetMissing, p+".apiId",
				fmt.Sprintf("%s 关联的接口键 %q 在 apis 里不存在", p, s.APIID),
				"apiId 必须对得上 apis 里的「方法 + 路径」", s.APIID)
		}
		if !hasOwner(s.OwnerPBCID, s.OwnerComponentID) {
			d.add(ADSeverityBlock, CodePBCResourceNoOwner, p,
				p+" 的接口归属记录没有 owner",
				"接口归属记录必须写 ownerPbcId 或 ownerComponentId", s.ID)
		}
		ref(p, "ownerPbcId", s.OwnerPBCID, "接口归属的 PBC 必须已登记")
		ref(p, "ownerComponentId", s.OwnerComponentID, "接口归属的组件必须已登记")
		consumerRefList(p, "consumerPbcIds", s.ConsumerPBCIDs, strings.TrimSpace(s.Direction) == ADAPIDirectionEastWest, "接口消费方必须是已登记的 PBC 或端/角色")
		if k := strings.TrimSpace(s.APIID); k != "" && s.Direction != "" {
			if specDirection[k] == nil {
				specDirection[k] = map[string]string{}
			}
			specDirection[k][s.Direction] = p
		}
	}
	for _, key := range SortedKeys(specDirection) {
		dirs := specDirection[key]
		if len(dirs) > 1 {
			paths := make([]string, 0, len(dirs))
			for _, v := range dirs {
				paths = append(paths, v)
			}
			sort.Strings(paths)
			d.add(ADSeverityBlock, CodeAPIDirectionConflict, paths[0],
				fmt.Sprintf("接口 %s 同时被登记为 %s", key, strings.Join(SortedKeys(dirs), " / ")),
				"同一 method+path 的方向归属必须唯一；相反方向的协作应写成不同的接口", key)
		}
	}

	// 事件生产者：同一主题至少要有一条 pub 记录（eventSpecs 或 events 里）。
	eventProducer := map[string]bool{}
	for _, e := range c.Events {
		if NormalizeEventDirection(e.Direction) == "pub" && strings.TrimSpace(e.Topic) != "" {
			eventProducer[strings.TrimSpace(e.Topic)] = true
		}
	}
	for _, s := range c.EventSpecs {
		if NormalizeEventDirection(s.Direction) == "pub" && strings.TrimSpace(s.Topic) != "" {
			eventProducer[strings.TrimSpace(s.Topic)] = true
		}
	}
	for i, e := range c.Events {
		p := fmt.Sprintf("events[%d]", i)
		if requireLegacyIDs {
			d.validateID(p, e.ID)
			noteID(e.ID, p)
		}
		ref(p, "producerPbcId", e.ProducerPBCID, "事件生产者必须是已登记的 PBC")
		ref(p, "producerComponentId", e.ProducerComponentID, "事件生产者组件必须已登记")
		consumerRefList(p, "consumers", e.Consumers, true, "事件消费方必须是已登记的 PBC")
	}
	for i, s := range c.EventSpecs {
		p := fmt.Sprintf("eventSpecs[%d]", i)
		d.validateID(p, s.ID)
		noteID(s.ID, p)
		if strings.TrimSpace(s.Topic) == "" {
			d.add(ADSeverityBlock, CodeRelationEndpointMissing, p,
				p+" 没有写事件主题",
				"主题是对外契约的键（例如 fee.bill.created），没有它这条记录无法对上任何事件")
		}
		ref(p, "producerPbcId", s.ProducerPBCID, "事件生产者必须是已登记的 PBC")
		ref(p, "ownerComponentId", s.OwnerComponentID, "事件归属组件必须已登记")
		consumerRefList(p, "consumerPbcIds", s.ConsumerPBCIDs, true, "事件消费方必须是已登记的 PBC")
		if strings.TrimSpace(s.Topic) != "" && !eventProducer[strings.TrimSpace(s.Topic)] {
			d.add(ADSeverityBlock, CodeEventNoProducer, p,
				fmt.Sprintf("事件 %s 没有生产者", strings.TrimSpace(s.Topic)),
				"订阅一条没有发布方的事件，构建后永远收不到；补一条 publish 记录或确认主题写错了", s.Topic)
		}
	}

	// ---------- 表 / 列 / 索引 / 约束 / 迁移 ----------
	for i, t := range c.Tables {
		p := fmt.Sprintf("tables[%d]", i)
		d.validateID(p, t.ID)
		noteID(t.ID, p)
		if strings.TrimSpace(t.AggregateID) == "" {
			d.add(ADSeverityBlock, CodeTableAggregateMissing, p,
				fmt.Sprintf("表 %q 没有关联聚合", strings.TrimSpace(t.Name)),
				"物理表必须落在某个聚合下，否则数据归属无法追溯")
		} else {
			ref(p, "aggregateId", t.AggregateID, "表关联的聚合必须已登记")
		}
		ref(p, "pbcId", t.PBCID, "表归属的 PBC 必须已登记")
		cols := map[string]bool{}
		for j, col := range t.Columns {
			cp := fmt.Sprintf("%s.columns[%d]", p, j)
			d.validateID(cp, col.ID)
			noteID(col.ID, cp)
			if n := strings.TrimSpace(col.Name); n != "" {
				cols[n] = true
			}
		}
		for j, idx := range t.Indexes {
			ip := fmt.Sprintf("%s.indexes[%d]", p, j)
			d.validateID(ip, idx.ID)
			noteID(idx.ID, ip)
			for _, col := range idx.Columns {
				if !cols[strings.TrimSpace(col)] {
					d.add(ADSeverityWarn, CodeIndexColumnUnknown, ip,
						fmt.Sprintf("索引 %q 引用了表里没有的列 %q", strings.TrimSpace(idx.Name), strings.TrimSpace(col)),
						"索引列必须写表里已有的列名", strings.TrimSpace(col))
				}
			}
		}
		for j, cons := range t.Constraints {
			cp := fmt.Sprintf("%s.constraints[%d]", p, j)
			d.validateID(cp, cons.ID)
			noteID(cons.ID, cp)
		}
	}
	for i, x := range c.Indexes {
		p := fmt.Sprintf("indexes[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.Constraints {
		p := fmt.Sprintf("constraints[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
	}
	for i, x := range c.Migrations {
		p := fmt.Sprintf("migrations[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "tableIds", x.TableIDs, "迁移必须指向已登记的表")
	}

	// ---------- 时序 ----------
	seqRefOK := func(ref string) bool {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return true
		}
		if ids[ref] {
			return true
		}
		// 也认接口键（METHOD 路径）与事件主题：时序消息引用的就是它们。
		if _, ok := apiOwner[ref]; ok {
			return true
		}
		if _, ok := eventProducer[ref]; ok {
			return true
		}
		return false
	}
	checkMessages := func(p string, msgs []ADSequenceMessage) {
		for j, m := range msgs {
			mp := fmt.Sprintf("%s.messages[%d]", p, j)
			d.validateID(mp, m.ID)
			noteID(m.ID, mp)
			if strings.TrimSpace(m.From) == "" || strings.TrimSpace(m.To) == "" {
				d.add(ADSeverityBlock, CodeRelationEndpointMissing, mp,
					mp+" 的消息缺起点或终点",
					"时序消息必须写 from / to（参与者、组件或 PBC 的稳定 ID）")
			} else {
				ref(mp, "from", m.From, "消息起点必须是已登记的参与者、组件或 PBC")
				ref(mp, "to", m.To, "消息终点必须是已登记的参与者、组件或 PBC")
			}
			if !seqRefOK(m.Ref) {
				d.add(ADSeverityWarn, CodeSequenceRefUnknown, mp+".ref",
					fmt.Sprintf("%s 的消息引用 %q 对不上任何接口或事件", mp, m.Ref),
					"ref 写接口键（METHOD 路径）或事件主题，让时序能回到契约条目", strings.TrimSpace(m.Ref))
			}
		}
	}
	for i, x := range c.SystemSequences {
		p := fmt.Sprintf("systemSequences[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "scenarioId", x.ScenarioID, "系统时序必须回指已登记的场景")
		checkMessages(p, x.Messages)
	}
	for i, x := range c.PBCSequences {
		p := fmt.Sprintf("pbcSequences[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "pbcId", x.PBCID, "PBC 内时序必须归属到已登记的 PBC")
		ref(p, "scenarioId", x.ScenarioID, "PBC 内时序必须回指已登记的场景")
		checkMessages(p, x.Messages)
	}

	// ---------- 用例 / 活动 / 验收 ----------
	for i, x := range c.UseCases {
		p := fmt.Sprintf("useCases[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		refList(p, "actorIds", x.ActorIDs, "用例引用的参与者必须已登记")
		refList(p, "requirementIds", x.RequirementIDs, "用例引用的需求必须已登记")
	}
	for i, x := range c.ActivityFlows {
		p := fmt.Sprintf("activityFlows[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "useCaseId", x.UseCaseID, "活动流必须回指已登记的用例")
	}
	for i, x := range c.AcceptanceScenarios {
		p := fmt.Sprintf("acceptanceScenarios[%d]", i)
		d.validateID(p, x.ID)
		noteID(x.ID, p)
		ref(p, "useCaseId", x.UseCaseID, "验收场景必须回指已登记的用例")
		refList(p, "requirementIds", x.RequirementIDs, "验收场景引用的需求必须已登记")
	}

	// ---------- 追溯 ----------
	for i, x := range c.TraceLinks {
		p := fmt.Sprintf("traceLinks[%d]", i)
		if strings.TrimSpace(x.FromID) == "" || strings.TrimSpace(x.ToID) == "" {
			d.add(ADSeverityBlock, CodeRelationEndpointMissing, p,
				p+" 的追溯缺端点",
				"追溯边必须写 fromId / toId 与对应类型")
		}
		ref(p, "fromId", x.FromID, "追溯起点必须是已登记的对象 ID")
		ref(p, "toId", x.ToID, "追溯终点必须是已登记的对象 ID")
	}

	sort.SliceStable(d.out, func(i, j int) bool {
		if d.out[i].Code != d.out[j].Code {
			return d.out[i].Code < d.out[j].Code
		}
		if d.out[i].Path != d.out[j].Path {
			return d.out[i].Path < d.out[j].Path
		}
		return d.out[i].Text < d.out[j].Text
	})
	return d.out
}

// BlockingDesignIssues 取阻断项（severity=block），顺序沿用输入顺序。
func BlockingDesignIssues(issues []DesignIssue) []DesignIssue {
	out := make([]DesignIssue, 0, len(issues))
	for _, i := range issues {
		if i.Severity == ADSeverityBlock {
			out = append(out, i)
		}
	}
	return out
}

// adAPIKey 是接口的稳定键：方法大写 + 空格 + 去空白的路径。
// 与既有 ValidateADContract 判重复用的键同一口径，避免两处算法漂移。
func adAPIKey(method, path string) string {
	m := strings.ToUpper(strings.TrimSpace(method))
	p := strings.TrimSpace(path)
	if m == "" || p == "" {
		return ""
	}
	return m + " " + p
}

// adConceptColorValid 判断四色取值是否在枚举内。
func adConceptColorValid(c string) bool {
	switch strings.TrimSpace(c) {
	case ADConceptRole, ADConceptPartyPlaceThing, ADConceptDescription, ADConceptMomentInterval:
		return true
	}
	return false
}

// SortedKeys 返回 map 的键（排序），用于诊断里给出一组稳定有序的引用。
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
