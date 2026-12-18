package domain

import (
	"strings"
)

// 旧契约的兼容读取（Gitee #IL48ZS T1 适配器）。
//
// 适配器只做「把旧结构摆到新视图的对应格子里」，不补造：
// 旧契约只有 components / apis / events / entities / dependencies 五块，
// 新视图里的 pbcs、aggregates、tables 等一律保持为空，并在 Coverage 里
// 明确写「这一块旧契约没有 —— 判不了」。凭空按名字推一套 PBC 或聚合，
// 会让页面显示一个没人写过的设计（宪法 II：缺证据不猜）。
//
// 反向（v2 → 旧五块）不需要适配器：v2 字段是追加，旧字段原样还在，
// 旧读取方读到的仍是它当年写下的那五块。

// ADDesignBlock 是设计模型里的一个块名，用于覆盖面报告。
type ADDesignBlock struct {
	// Name 是块名（JSON 字段名），页面与诊断按它定位。
	Name string `json:"name"`
	// Count 是这一块的对象数。
	Count int `json:"count"`
	// Present=false 表示这份契约里没有这一块：旧契约的常态。
	Present bool `json:"present"`
}

// ADDesignCoverage 是一份契约对 v2 各块的覆盖情况。
//
// 为什么要单独给一份：页面需要区分「这块写了 0 条」和「这块根本没写」。
// 前者是人写出来的空结论，后者是判不了。
type ADDesignCoverage struct {
	SchemaVersion int             `json:"schemaVersion"`
	Legacy        bool            `json:"legacy"`
	Blocks        []ADDesignBlock `json:"blocks"`
	// Missing 列出这份契约完全没有的块名（顺序稳定），页面显示「判不了」。
	Missing []string `json:"missing"`
}

// ADDesignView 是一份契约在设计模型下的统一视图。
//
//	Legacy 是旧五块原样（不做任何归一，保持落账字节）；
//	V2 是设计模型各块（旧契约时全为空）；
//	Coverage 说明哪些块判得了、哪些判不了。
type ADDesignView struct {
	SchemaVersion int `json:"schemaVersion"`
	// Legacy 标记这份契约是 v1 语义（schemaVersion 0/1）。
	Legacy bool `json:"legacy"`

	Components   []ADComponent  `json:"components,omitempty"`
	APIs         []ADAPI        `json:"apis,omitempty"`
	Events       []ADEvent      `json:"events,omitempty"`
	Entities     []ADEntity     `json:"entities,omitempty"`
	Dependencies []ADDependency `json:"dependencies,omitempty"`

	ADDesignBlocks

	Coverage ADDesignCoverage `json:"coverage"`
}

// BuildADDesignView 把一份契约读成设计视图。
//
// 纯函数：不读时钟、不改输入。旧契约（schemaVersion 0/1）得到的 v2 各块全为空，
// 唯一非空的是五块旧结构与覆盖报告——这就是「只有这些、其余为空」的兼容读取。
func BuildADDesignView(c ADContract) ADDesignView {
	v := ADDesignView{
		SchemaVersion:  EffectiveADSchemaVersion(c),
		Legacy:         EffectiveADSchemaVersion(c) < ADContractSchemaVersion,
		Components:     c.Components,
		APIs:           c.APIs,
		Events:         c.Events,
		Entities:       c.Entities,
		Dependencies:   c.Dependencies,
		ADDesignBlocks: ADDesignBlocksOf(c),
		Coverage:       ADDesignCoverageOf(c),
	}
	return v
}

// ADDesignCoverageOf 数出 v2 各块有没有内容，并列出缺的块。
func ADDesignCoverageOf(c ADContract) ADDesignCoverage {
	blocks := []ADDesignBlock{
		{Name: "requirements", Count: len(c.Requirements)},
		{Name: "actors", Count: len(c.Actors)},
		{Name: "scenarios", Count: len(c.Scenarios)},
		{Name: "businessRules", Count: len(c.BusinessRules)},
		{Name: "openQuestions", Count: len(c.OpenQuestions)},
		{Name: "domains", Count: len(c.Domains)},
		{Name: "subdomains", Count: len(c.Subdomains)},
		{Name: "boundedContexts", Count: len(c.BoundedContexts)},
		{Name: "contextMappings", Count: len(c.ContextMappings)},
		{Name: "pbcs", Count: len(c.PBCs)},
		{Name: "concepts", Count: len(c.Concepts)},
		{Name: "conceptRelations", Count: len(c.ConceptRelations)},
		{Name: "aggregates", Count: len(c.Aggregates)},
		{Name: "valueObjects", Count: len(c.ValueObjects)},
		{Name: "domainServices", Count: len(c.DomainServices)},
		{Name: "commands", Count: len(c.Commands)},
		{Name: "invariants", Count: len(c.Invariants)},
		{Name: "stateTransitions", Count: len(c.StateTransitions)},
		{Name: "domainEvents", Count: len(c.DomainEvents)},
		{Name: "datastores", Count: len(c.Datastores)},
		{Name: "middleware", Count: len(c.Middleware)},
		{Name: "deployments", Count: len(c.Deployments)},
		{Name: "apiSpecs", Count: len(c.APISpecs)},
		{Name: "eventSpecs", Count: len(c.EventSpecs)},
		{Name: "tables", Count: len(c.Tables)},
		{Name: "indexes", Count: len(c.Indexes)},
		{Name: "constraints", Count: len(c.Constraints)},
		{Name: "migrations", Count: len(c.Migrations)},
		{Name: "systemSequences", Count: len(c.SystemSequences)},
		{Name: "pbcSequences", Count: len(c.PBCSequences)},
		{Name: "useCases", Count: len(c.UseCases)},
		{Name: "activityFlows", Count: len(c.ActivityFlows)},
		{Name: "acceptanceScenarios", Count: len(c.AcceptanceScenarios)},
		{Name: "traceLinks", Count: len(c.TraceLinks)},
		{Name: "atWaivers", Count: len(c.ATWaivers)},
		{Name: "decisions", Count: len(c.Decisions)},
	}
	missing := make([]string, 0, len(blocks))
	for i := range blocks {
		blocks[i].Present = blocks[i].Count > 0
		if !blocks[i].Present {
			missing = append(missing, blocks[i].Name)
		}
	}
	return ADDesignCoverage{
		SchemaVersion: EffectiveADSchemaVersion(c),
		Legacy:        EffectiveADSchemaVersion(c) < ADContractSchemaVersion,
		Blocks:        blocks,
		Missing:       missing,
	}
}

// ADSchemaVersionForWrite 决定落账时该写哪个 schemaVersion。
//
// 规则：只有真的写了 v2 各块（或已经显式带 2）才写 2；否则保持原值（0/1 都按
// 旧语义）。这样「仅改名或改接口」的旧契约落账时不会被顺手升级——
// 升级要是一次有意识的事实变更，不是保存的副作用。
func ADSchemaVersionForWrite(c ADContract) int {
	if c.SchemaVersion >= ADContractSchemaVersion {
		return c.SchemaVersion
	}
	if adDesignBlocksEmpty(c) {
		return c.SchemaVersion
	}
	return ADContractSchemaVersion
}

// StampADSchemaVersion 返回写库用的副本：按 ADSchemaVersionForWrite 定版本号。
func StampADSchemaVersion(c ADContract) ADContract {
	out := c
	out.SchemaVersion = ADSchemaVersionForWrite(c)
	return out
}

// adDesignBlocksEmpty 判断 v2 各块是否全空。
func adDesignBlocksEmpty(c ADContract) bool {
	b := ADDesignBlocksOf(c)
	return len(b.Requirements) == 0 && len(b.Actors) == 0 && len(b.Scenarios) == 0 &&
		len(b.BusinessRules) == 0 && len(b.OpenQuestions) == 0 &&
		len(b.Domains) == 0 && len(b.Subdomains) == 0 && len(b.BoundedContexts) == 0 &&
		len(b.ContextMappings) == 0 && len(b.PBCs) == 0 && len(b.Concepts) == 0 &&
		len(b.ConceptRelations) == 0 && len(b.Aggregates) == 0 && len(b.ValueObjects) == 0 &&
		len(b.DomainServices) == 0 && len(b.Commands) == 0 && len(b.Invariants) == 0 &&
		len(b.StateTransitions) == 0 && len(b.DomainEvents) == 0 && len(b.Datastores) == 0 &&
		len(b.Middleware) == 0 && len(b.Deployments) == 0 && len(b.APISpecs) == 0 &&
		len(b.EventSpecs) == 0 && len(b.Tables) == 0 && len(b.Indexes) == 0 &&
		len(b.Constraints) == 0 && len(b.Migrations) == 0 && len(b.SystemSequences) == 0 &&
		len(b.PBCSequences) == 0 && len(b.UseCases) == 0 && len(b.ActivityFlows) == 0 &&
		len(b.AcceptanceScenarios) == 0 && len(b.TraceLinks) == 0 && len(b.ATWaivers) == 0 &&
		len(b.Decisions) == 0
}

// NormalizeADDesignModel 收敛 v2 各块的写法（去空白、方法与路径统一）。
//
// 为什么不并进 NormalizeADContract：那个函数被确认、抽取、落账三条路径共用，
// 它的行为必须对旧数据逐字节稳定（有 golden 单测盯着）。v2 的收敛只作用于
// 追加字段，单独一个函数，调用方按需使用。
func NormalizeADDesignModel(c ADContract) ADContract {
	out := c
	for i := range out.APIs {
		out.APIs[i].ID = strings.TrimSpace(out.APIs[i].ID)
		out.APIs[i].Direction = strings.TrimSpace(out.APIs[i].Direction)
		out.APIs[i].ProviderPBCID = strings.TrimSpace(out.APIs[i].ProviderPBCID)
		out.APIs[i].ProviderComponentID = strings.TrimSpace(out.APIs[i].ProviderComponentID)
		out.APIs[i].Schema = strings.TrimSpace(out.APIs[i].Schema)
		out.APIs[i].Consumers = trimAll(out.APIs[i].Consumers)
	}
	for i := range out.Events {
		out.Events[i].ID = strings.TrimSpace(out.Events[i].ID)
		out.Events[i].ProducerPBCID = strings.TrimSpace(out.Events[i].ProducerPBCID)
		out.Events[i].ProducerComponentID = strings.TrimSpace(out.Events[i].ProducerComponentID)
		out.Events[i].Schema = strings.TrimSpace(out.Events[i].Schema)
		out.Events[i].Consumers = trimAll(out.Events[i].Consumers)
	}
	for i := range out.Components {
		out.Components[i].ID = strings.TrimSpace(out.Components[i].ID)
		out.Components[i].OwnerPBCID = strings.TrimSpace(out.Components[i].OwnerPBCID)
	}
	for i := range out.Entities {
		out.Entities[i].ID = strings.TrimSpace(out.Entities[i].ID)
		out.Entities[i].AggregateID = strings.TrimSpace(out.Entities[i].AggregateID)
	}
	for i := range out.Requirements {
		out.Requirements[i].ID = strings.TrimSpace(out.Requirements[i].ID)
	}
	for i := range out.Actors {
		out.Actors[i].ID = strings.TrimSpace(out.Actors[i].ID)
	}
	for i := range out.Scenarios {
		out.Scenarios[i].ID = strings.TrimSpace(out.Scenarios[i].ID)
	}
	for i := range out.BusinessRules {
		out.BusinessRules[i].ID = strings.TrimSpace(out.BusinessRules[i].ID)
	}
	for i := range out.PBCs {
		out.PBCs[i].ID = strings.TrimSpace(out.PBCs[i].ID)
	}
	for i := range out.Aggregates {
		out.Aggregates[i].ID = strings.TrimSpace(out.Aggregates[i].ID)
		out.Aggregates[i].Root = strings.TrimSpace(out.Aggregates[i].Root)
	}
	for i := range out.Tables {
		out.Tables[i].ID = strings.TrimSpace(out.Tables[i].ID)
		out.Tables[i].AggregateID = strings.TrimSpace(out.Tables[i].AggregateID)
	}
	for i := range out.Datastores {
		out.Datastores[i].ID = strings.TrimSpace(out.Datastores[i].ID)
		out.Datastores[i].OwnerPBCID = strings.TrimSpace(out.Datastores[i].OwnerPBCID)
		out.Datastores[i].OwnerComponentID = strings.TrimSpace(out.Datastores[i].OwnerComponentID)
	}
	for i := range out.Middleware {
		out.Middleware[i].ID = strings.TrimSpace(out.Middleware[i].ID)
		out.Middleware[i].OwnerPBCID = strings.TrimSpace(out.Middleware[i].OwnerPBCID)
		out.Middleware[i].OwnerComponentID = strings.TrimSpace(out.Middleware[i].OwnerComponentID)
	}
	// 用例 / 活动流 / 验收场景 / 豁免的写法收敛（Gitee #IL48ZS T7）：ID 与引用
	// 前后的空白会让「同一条引用」在追溯与豁免匹配时对不上，渲染出的 AT 也会带空格。
	for i := range out.UseCases {
		out.UseCases[i].ID = strings.TrimSpace(out.UseCases[i].ID)
		out.UseCases[i].ActorIDs = trimAll(out.UseCases[i].ActorIDs)
		out.UseCases[i].RequirementIDs = trimAll(out.UseCases[i].RequirementIDs)
	}
	for i := range out.ActivityFlows {
		out.ActivityFlows[i].ID = strings.TrimSpace(out.ActivityFlows[i].ID)
		out.ActivityFlows[i].UseCaseID = strings.TrimSpace(out.ActivityFlows[i].UseCaseID)
	}
	for i := range out.AcceptanceScenarios {
		s := &out.AcceptanceScenarios[i]
		s.ID = strings.TrimSpace(s.ID)
		s.UseCaseID = strings.TrimSpace(s.UseCaseID)
		s.RequirementIDs = trimAll(s.RequirementIDs)
	}
	for i := range out.ATWaivers {
		out.ATWaivers[i].Kind = strings.TrimSpace(out.ATWaivers[i].Kind)
		out.ATWaivers[i].Reason = strings.TrimSpace(out.ATWaivers[i].Reason)
		out.ATWaivers[i].By = strings.TrimSpace(out.ATWaivers[i].By)
		out.ATWaivers[i].At = strings.TrimSpace(out.ATWaivers[i].At)
	}
	return out
}

func trimAll(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}
