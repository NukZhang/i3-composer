package domain

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// 分阶段设计的阶段闸与定点修正（Gitee #IL48ZS T3）。
//
// 阶段闸只做确定性判断：结构自洽（沿用 ValidateADDesignModel）、本阶段必产块非空、
// 更早阶段的必产块没被抹掉、以及几条跨块的一致性（聚合归属、表归属、需求覆盖）。
// 「像不像业务」仍不在这一层——那属于评测与人审，写进校验器只会让同一份结构
// 因模型换版而时红时绿。
//
// 定点修正的原则：修正请求只带「校验 issue + 目标对象 + 允许改的块」，不带整份设计；
// 回写时只合并允许改的块，且绝不覆盖已人工确认（DecisionStatus=confirmed）的对象。

// 阶段闸专有的稳定 issue code。命名与 ValidateADDesignModel 的 code 同一口径：
// 同一判据永远同一个码。
const (
	// CodeStageUnknown 表示模型或调用方给了一个不在 A–F 里的阶段。
	CodeStageUnknown = "STAGE_UNKNOWN"
	// CodeStageRequiredBlockEmpty 表示本阶段应产出的块是空的：模型没按 Schema 答。
	CodeStageRequiredBlockEmpty = "STAGE_REQUIRED_BLOCK_EMPTY"
	// CodeStageCarriedBlockMissing 表示更早阶段已有的块被后一阶段抹掉了：
	// 设计只能增量追加，不能把前文重画成空白。
	CodeStageCarriedBlockMissing = "STAGE_CARRIED_BLOCK_MISSING"
	// CodeRequirementUncovered 表示 E 阶段有关键需求没有任何用例或验收场景覆盖。
	CodeRequirementUncovered = "AT_REQUIREMENT_UNCOVERED"
	// 以下四条是 B 阶段的确定性判据：省掉归属或四色语义的划分等于没有划分。
	CodeSubdomainDomainMissing = "SUBDOMAIN_DOMAIN_MISSING"
	CodePBCContextMissing      = "PBC_CONTEXT_MISSING"
	CodeConceptOrphan          = "CONCEPT_ORPHAN"
	// CodeConceptColorMissing 表示阶段 B 产出的领域概念缺少四色原型语义标记（#IL57G6）。
	CodeConceptColorMissing = "CONCEPT_COLOR_MISSING"
	// CodePBCBoundaryViolation 表示 BRD 已锁定既定 PBC 边界，阶段 B 却新增了清单之外的 PBC（#IL5685）。
	CodePBCBoundaryViolation = "PBC_BOUNDARY_VIOLATION"
	// CodeDomainTechnicalComponent 是「把技术组件当领域」的最小确定性判据：
	// 名称里出现明确的实现词就报，判不了的不报。
	CodeDomainTechnicalComponent = "DOMAIN_TECHNICAL_COMPONENT"
	// 以下三条是 C 阶段的确定性判据：聚合没有归属、PBC 漏建聚合、迁移/不变量没有规则来源。
	CodeAggregatePBCMissing      = "AGGREGATE_PBC_MISSING"
	CodePBCAggregateMissing      = "PBC_AGGREGATE_MISSING"
	CodeStateTransitionRuleEmpty = "STATE_TRANSITION_RULE_MISSING"
	CodeInvariantRuleEmpty       = "INVARIANT_RULE_MISSING"
	// 以下三条是 D 阶段的接口确定性判据：接口没有方向、方向与消费方语义错配、多聚合 PBC 南北向接口明显不足。
	CodeAPIDirectionMissing      = "API_DIRECTION_MISSING"
	CodeAPIDirectionMismatch     = "API_DIRECTION_MISMATCH"
	CodeAPINorthSouthCoverageLow = "API_NORTH_SOUTH_COVERAGE_LOW"
	CodeTablePBCMismatch         = "TABLE_PBC_MISMATCH"
	// CodeAPISpecMissing 表示接口没有对应的 apiSpecs 归属记录（同接口键）。
	CodeAPISpecMissing = "API_SPEC_MISSING"
	// CodeTablePBCMissing 表示拥有聚合的 PBC 没有任何物理表。
	CodeTablePBCMissing = "TABLE_PBC_MISSING"
	// CodeTableFKMissing 表示同 PBC 关联物理表缺少完整外键约束（columns/refTable/refColumns/cardinality）（#IL57G6）。
	CodeTableFKMissing = "TABLE_FK_MISSING"
)

// adTechnicalWords 是「属于实现、不属于业务领域」的名称线索。
//
// 只收明确的技术名词；「网关」「服务」这类在业务里也可能有含义的词也收，
// 但对应的判定只给 warn：它提示人去核对，不替人拍板。
var adTechnicalWords = []string{
	"数据库", "中间件", "缓存", "消息队列", "网关", "微服务", "容器", "集群",
	"redis", "kafka", "mysql", "postgres", "http", "api 网关", "service", "microservice",
}

// adBlockEmpty 判一个块是否为空（按 JSON 字段名）。未知块名按空处理：
// 字段名写错时宁可报「必产块为空」，也不要静默放过。
func adBlockEmpty(c ADContract, name string) bool {
	switch name {
	case "requirements":
		return len(c.Requirements) == 0
	case "actors":
		return len(c.Actors) == 0
	case "scenarios":
		return len(c.Scenarios) == 0
	case "businessRules":
		return len(c.BusinessRules) == 0
	case "openQuestions":
		return len(c.OpenQuestions) == 0
	case "domains":
		return len(c.Domains) == 0
	case "subdomains":
		return len(c.Subdomains) == 0
	case "boundedContexts":
		return len(c.BoundedContexts) == 0
	case "contextMappings":
		return len(c.ContextMappings) == 0
	case "pbcs":
		return len(c.PBCs) == 0
	case "concepts":
		return len(c.Concepts) == 0
	case "conceptRelations":
		return len(c.ConceptRelations) == 0
	case "aggregates":
		return len(c.Aggregates) == 0
	case "valueObjects":
		return len(c.ValueObjects) == 0
	case "domainServices":
		return len(c.DomainServices) == 0
	case "commands":
		return len(c.Commands) == 0
	case "invariants":
		return len(c.Invariants) == 0
	case "stateTransitions":
		return len(c.StateTransitions) == 0
	case "domainEvents":
		return len(c.DomainEvents) == 0
	case "components":
		return len(c.Components) == 0
	case "datastores":
		return len(c.Datastores) == 0
	case "middleware":
		return len(c.Middleware) == 0
	case "deployments":
		return len(c.Deployments) == 0
	case "apis":
		return len(c.APIs) == 0
	case "events":
		return len(c.Events) == 0
	case "apiSpecs":
		return len(c.APISpecs) == 0
	case "eventSpecs":
		return len(c.EventSpecs) == 0
	case "tables":
		return len(c.Tables) == 0
	case "indexes":
		return len(c.Indexes) == 0
	case "constraints":
		return len(c.Constraints) == 0
	case "migrations":
		return len(c.Migrations) == 0
	case "systemSequences":
		return len(c.SystemSequences) == 0
	case "pbcSequences":
		return len(c.PBCSequences) == 0
	case "useCases":
		return len(c.UseCases) == 0
	case "activityFlows":
		return len(c.ActivityFlows) == 0
	case "acceptanceScenarios":
		return len(c.AcceptanceScenarios) == 0
	case "traceLinks":
		return len(c.TraceLinks) == 0
	case "atWaivers":
		// 豁免块是必然可空的：它记录「为什么这一类不适用」，没有豁免是常态。
		// 因此它永远按「非必产」判，进不了 RequiredBlocks 的空块判定。
		return false
	case "decisions":
		// 决策记录由 F（整体收敛）阶段补齐并作为必产块；这里给出一条明确的空判，
		// 避免未知块名按「空」处理而掩盖拼写错误。
		return len(c.Decisions) == 0
	}
	return true
}

// ValidateADDesignStage 是每个阶段的确定性闸门。
//
// 返回的诊断既有结构层（ValidateADDesignModel）也有阶段层（必产块、被抹掉的块、
// 跨块一致性）。调用方按 BlockingDesignIssues 判能否进入下一阶段。
func ValidateADDesignStage(stage string, c ADContract) []DesignIssue {
	spec, ok := ADDesignStageSpecOf(stage)
	if !ok {
		return []DesignIssue{{
			Code: CodeStageUnknown, Path: "stage", Severity: ADSeverityBlock,
			Text: fmt.Sprintf("阶段 %q 不在 A–F 之内", stage),
			Hint: "阶段的定义与顺序只在 ADDesignStageOrder 里登记",
		}}
	}

	out := ValidateADDesignModel(c)

	for _, name := range spec.RequiredBlocks {
		if adBlockEmpty(c, name) {
			out = append(out, DesignIssue{
				Code: CodeStageRequiredBlockEmpty, Path: name, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("阶段 %s 应产出 %s，实际为空", stage, name),
				Hint: "按本阶段的输出 Schema 补齐；空块不能当作「这里不需要」",
			})
		}
	}
	for _, name := range spec.CarriedBlocks {
		if adBlockEmpty(c, name) {
			out = append(out, DesignIssue{
				Code: CodeStageCarriedBlockMissing, Path: name, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("阶段 %s 把更早阶段已有的 %s 抹掉了", stage, name),
				Hint: "设计只允许增量追加；后一阶段在已有快照上继续写，不能从空白重画",
			})
		}
	}

	switch stage {
	case ADDesignStageB:
		out = append(out, adValidateStageB(c)...)
		out = append(out, ValidateADContractGinCodeStage(ADDesignStageB, c)...)
		// 阶段 B 生成的领域概念必须带合法四色语义：结构层仍保持 CONCEPT_COLOR_UNKNOWN
		// 为 warn（兼容存量契约与人工手写草稿），但在阶段 B 提升为 block，交给有界修正轮改对。
		out = adUpgradeStageBConceptColors(out)
	case ADDesignStageC:
		out = append(out, adValidateStageC(c)...)
	case ADDesignStageD:
		out = append(out, adValidateStageD(c)...)
		out = append(out, ValidateADContractGinCodeStage(ADDesignStageD, c)...)
		// 阶段 D 是技术投影的落账入口：消息引用必须能回到 apis / events 条目。
		// 结构层仍把 SEQUENCE_REF_UNKNOWN 保持为 warn（旧契约与人工编辑不因一条
		// 时序提示被拦），但阶段 D 生成时引用写错会让后续评测与追溯失真，所以在这里
		// 提升为 block，让有界修正轮把 ref 改对，而不是带着坏引用进入 E/F。
		out = adUpgradeStageDSequenceRefs(out)
	case ADDesignStageE:
		out = append(out, adValidateStageE(c)...)
	case ADDesignStageF:
		out = append(out, adValidateStageF(c)...)
	}
	return sortDesignIssues(out)
}

// adUpgradeStageBConceptColors 把阶段 B 的 CONCEPT_COLOR_UNKNOWN 从 warn 提升为 block。
func adUpgradeStageBConceptColors(issues []DesignIssue) []DesignIssue {
	for i := range issues {
		if issues[i].Code == CodeConceptColorUnknown && issues[i].Severity == ADSeverityWarn {
			issues[i].Severity = ADSeverityBlock
		}
	}
	return issues
}

// adUpgradeStageDSequenceRefs 把阶段 D 的 SEQUENCE_REF_UNKNOWN 从 warn 提升为 block。
func adUpgradeStageDSequenceRefs(issues []DesignIssue) []DesignIssue {
	for i := range issues {
		if issues[i].Code == CodeSequenceRefUnknown && issues[i].Severity == ADSeverityWarn {
			issues[i].Severity = ADSeverityBlock
		}
	}
	return issues
}

// adValidateStageF 判整体收敛阶段的决策完整性（Gitee #IL48ZS 返工轮）。
//
// 四类关键决策（PBC 边界 / 聚合一致性 / 同步异步 / 数据所有权）与已接受决策的
// 取舍记录在确认/授权闸仍是 warn（不给存量设计突然加阻断），但分阶段生成的 F
// 阶段必须把它们补齐：这里把 ValidateADDecisions 与 ADDecisionCoverageOf 的
// 覆盖缺口提升为 block，交给有界修正轮定点补写。判据本身仍只有一套，不另写规则。
func adValidateStageF(c ADContract) []DesignIssue {
	out := append([]DesignIssue{}, ValidateADDecisions(c)...)
	out = append(out, ADDecisionCoverageOf(c).Issues...)
	for i := range out {
		if out[i].Severity == ADSeverityWarn {
			out[i].Severity = ADSeverityBlock
		}
	}
	return out
}

// adValidateStageB：战略模型阶段只判「划分有没有归属」与「有没有把技术当领域」。
func adValidateStageB(c ADContract) []DesignIssue {
	var out []DesignIssue
	for i, s := range c.Subdomains {
		if strings.TrimSpace(s.DomainID) == "" {
			out = append(out, DesignIssue{
				Code: CodeSubdomainDomainMissing, Path: fmt.Sprintf("subdomains[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("子域 %q 没有归属的领域", strings.TrimSpace(s.Name)),
				Hint:     "先有顶层领域，再分子域；没有归属的子域无法回答「它是谁的边界」", Refs: idRef(s.ID),
			})
		}
	}
	hasLockedPBC := false
	for _, p := range c.PBCs {
		if adIsLockedBRDPBC(p) {
			hasLockedPBC = true
			break
		}
	}
	for i, p := range c.PBCs {
		if strings.TrimSpace(p.ContextID) == "" {
			out = append(out, DesignIssue{
				Code: CodePBCContextMissing, Path: fmt.Sprintf("pbcs[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("PBC %q 没有归属的限界上下文", strings.TrimSpace(p.Name)),
				Hint:     "PBC 是部署边界，但仍要说明它承载哪个上下文的业务能力", Refs: idRef(p.ID),
			})
		}
		if hasLockedPBC && !adIsLockedBRDPBC(p) {
			out = append(out, DesignIssue{
				Code: CodePBCBoundaryViolation, Path: fmt.Sprintf("pbcs[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("BRD 已锁定 PBC 边界，阶段 B 不得新增既定清单之外的 PBC %q（%s）", strings.TrimSpace(p.Name), strings.TrimSpace(p.ID)),
				Hint:     "删除该新增 PBC，将其能力与限界上下文归并到 BRD 已锁定的 PBC 中，保持既定 PBC 数量、ID 与名称完全不变",
				Refs:     idRef(p.ID),
			})
		}
	}
	for i, con := range c.Concepts {
		if strings.TrimSpace(con.DomainID) == "" && strings.TrimSpace(con.ContextID) == "" {
			out = append(out, DesignIssue{
				Code: CodeConceptOrphan, Path: fmt.Sprintf("concepts[%d]", i),
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("概念 %q 没有任何领域或上下文归属", strings.TrimSpace(con.Name)),
				Hint:     "孤立概念要么补归属，要么确认它其实不属于本系统", Refs: idRef(con.ID),
			})
		}
		if strings.TrimSpace(con.Color) == "" {
			out = append(out, DesignIssue{
				Code: CodeConceptColorMissing, Path: fmt.Sprintf("concepts[%d].color", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("概念 %q 缺少四色原型语义标记（color）", strings.TrimSpace(con.Name)),
				Hint:     "必须从四色枚举中选择其一：moment_interval（时标与凭证）/ role（角色）/ party_place_thing（参与方、地点与物品）/ description（描述），不得留空",
				Refs:     idRef(con.ID),
			})
		}
	}
	// 技术组件预警：名称里出现实现词时提示人核对，不阻断。
	for i, s := range c.Subdomains {
		if adLooksTechnical(s.Name) {
			out = append(out, DesignIssue{
				Code: CodeDomainTechnicalComponent, Path: fmt.Sprintf("subdomains[%d].name", i),
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("子域名称 %q 看起来是技术组件，不像业务领域", strings.TrimSpace(s.Name)),
				Hint:     "领域按业务能力划分，技术组件放到 D 阶段的组件与资源里", Refs: idRef(s.ID),
			})
		}
	}
	for i, p := range c.PBCs {
		if adLooksTechnical(p.Name) {
			out = append(out, DesignIssue{
				Code: CodeDomainTechnicalComponent, Path: fmt.Sprintf("pbcs[%d].name", i),
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("PBC 名称 %q 看起来是技术组件，不像业务能力", strings.TrimSpace(p.Name)),
				Hint:     "PBC 承载业务能力；技术实现放 D 阶段", Refs: idRef(p.ID),
			})
		}
	}
	return out
}

// adLooksTechnical 判名称里有没有明确的技术词汇（小写比较）。
func adLooksTechnical(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	for _, w := range adTechnicalWords {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

func idRef(id string) []string {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	return []string{id}
}

// adValidateStageC：聚合必须有归属与根，命令/不变量/状态迁移必须有规则来源。
//
// 后面三条在 T1 的结构校验里只在「写了引用」时判悬空；这里把「没写」也判掉：
// 战术模型没有规则来源，就是凭空加的限制，构建出来没人认得出它对应哪条业务规则。
func adValidateStageC(c ADContract) []DesignIssue {
	var out []DesignIssue
	pbcHasAgg := map[string]bool{}
	for i, a := range c.Aggregates {
		p := fmt.Sprintf("aggregates[%d]", i)
		if pbcID := strings.TrimSpace(a.PBCID); pbcID == "" {
			out = append(out, DesignIssue{
				Code: CodeAggregatePBCMissing, Path: p, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("聚合 %q 没有归属的 PBC", strings.TrimSpace(a.Name)),
				Hint: "聚合的一致性边界必须落在某个 PBC 内，否则数据归属漂移", Refs: idRef(a.ID),
			})
		} else {
			pbcHasAgg[pbcID] = true
		}
		for j, st := range a.StateMachine {
			if strings.TrimSpace(st.RuleID) == "" {
				out = append(out, DesignIssue{
					Code: CodeStateTransitionRuleEmpty, Path: fmt.Sprintf("%s.stateMachine[%d]", p, j),
					Severity: ADSeverityBlock,
					Text:     fmt.Sprintf("聚合 %q 的状态迁移 %s→%s 没有规则来源", strings.TrimSpace(a.Name), strings.TrimSpace(st.From), strings.TrimSpace(st.To)),
					Hint:     "每条状态迁移都要回指业务规则；没有规则的迁移是凭空加的流程", Refs: idRef(st.ID),
				})
			}
		}
		for j, inv := range a.Invariants {
			if len(inv.RuleIDs) == 0 {
				out = append(out, DesignIssue{
					Code: CodeInvariantRuleEmpty, Path: fmt.Sprintf("%s.invariants[%d]", p, j),
					Severity: ADSeverityBlock,
					Text:     fmt.Sprintf("聚合 %q 的不变量 %q 没有规则来源", strings.TrimSpace(a.Name), strings.TrimSpace(inv.Statement)),
					Hint:     "不变量必须回指业务规则，否则就是设计者自己加的限制", Refs: idRef(inv.ID),
				})
			}
		}
	}
	for i, inv := range c.Invariants {
		if len(inv.RuleIDs) == 0 {
			out = append(out, DesignIssue{
				Code: CodeInvariantRuleEmpty, Path: fmt.Sprintf("invariants[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("顶层不变量 %q 没有规则来源", strings.TrimSpace(inv.Statement)),
				Hint:     "不变量必须回指业务规则", Refs: idRef(inv.ID),
			})
		}
	}
	for i, st := range c.StateTransitions {
		if strings.TrimSpace(st.RuleID) == "" {
			out = append(out, DesignIssue{
				Code: CodeStateTransitionRuleEmpty, Path: fmt.Sprintf("stateTransitions[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("顶层状态迁移 %s→%s 没有规则来源", strings.TrimSpace(st.From), strings.TrimSpace(st.To)),
				Hint:     "状态迁移必须回指业务规则", Refs: idRef(st.ID),
			})
		}
	}
	// 每个 PBC 在阶段 C 必须至少有 1 个聚合：阶段 D 不允许修改 aggregates，
	// 若此处漏掉某个 PBC 的聚合，阶段 D 落物理表会因无法关联同 PBC 聚合而死锁（#IL53N2）。
	for i, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" || pbcHasAgg[id] {
			continue
		}
		out = append(out, DesignIssue{
			Code: CodePBCAggregateMissing, Path: fmt.Sprintf("pbcs[%d]", i),
			Severity: ADSeverityBlock,
			Text:     fmt.Sprintf("PBC %s《%s》没有任何聚合", id, strings.TrimSpace(p.Name)),
			Hint:     "为该 PBC 至少划分 1 个聚合（写清 pbcId、聚合根与实体），否则进入阶段 D 无法落物理表", Refs: idRef(id),
		})
	}
	return out
}

// adValidateStageD：技术投影阶段判方向与归属一致。
//
// 两条最能确定性判的：每条接口都要有南北/东西方向（否则「跨域协作」与「对外契约」
// 分不开），每张表的 PBC 必须与它所属聚合的 PBC 相同（否则就是跨 PBC 直写库的雏形）。
func adValidateStageD(c ADContract) []DesignIssue {
	var out []DesignIssue
	aggPBC := map[string]string{}
	for _, a := range c.Aggregates {
		aggPBC[strings.TrimSpace(a.ID)] = strings.TrimSpace(a.PBCID)
	}
	actorByID := map[string]ADActor{}
	for _, act := range c.Actors {
		if id := strings.TrimSpace(act.ID); id != "" {
			actorByID[id] = act
		}
	}
	pbcByID := map[string]bool{}
	for _, p := range c.PBCs {
		if id := strings.TrimSpace(p.ID); id != "" {
			pbcByID[id] = true
		}
	}
	for i, a := range c.APIs {
		dir := strings.TrimSpace(a.Direction)
		if dir == "" {
			out = append(out, DesignIssue{
				Code: CodeAPIDirectionMissing, Path: fmt.Sprintf("apis[%d].direction", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("接口 %s %s 没有标明方向", strings.TrimSpace(a.Method), strings.TrimSpace(a.Path)),
				Hint:     "南北向（north_south）仅限端/角色访问服务端，东西向（east_west）覆盖 PBC 间调用及外部后端系统集成（如主数据同步/网关）；两者不能混", Refs: idRef(a.ID),
			})
			continue
		}
		nonEmptyConsumers := []string{}
		for _, cid := range a.Consumers {
			if cid = strings.TrimSpace(cid); cid != "" {
				nonEmptyConsumers = append(nonEmptyConsumers, cid)
			}
		}
		if len(nonEmptyConsumers) == 0 {
			continue
		}
		// 南北向仅限端/角色访问服务端；若全部消费方都是外部后端集成系统（如 SAP/ERP/主数据同步/网关）
		// 或内部 PBC，则必须归属东西向（east_west）（#IL58CT）。
		if dir == ADAPIDirectionNorthSouth {
			allEastWest := true
			names := make([]string, 0, len(nonEmptyConsumers))
			for _, cid := range nonEmptyConsumers {
				if pbcByID[cid] || strings.HasPrefix(strings.ToUpper(cid), ADPrefixPBC+"-") {
					names = append(names, cid)
					continue
				}
				if act, ok := actorByID[cid]; ok && adIsBackendIntegrationActor(act, a) {
					lbl := strings.TrimSpace(act.Name)
					if lbl == "" {
						lbl = cid
					}
					names = append(names, lbl)
					continue
				}
				allEastWest = false
				break
			}
			if allEastWest {
				out = append(out, DesignIssue{
					Code: CodeAPIDirectionMismatch, Path: fmt.Sprintf("apis[%d].direction", i),
					Severity: ADSeverityBlock,
					Text:     fmt.Sprintf("接口 %s %s 的消费方为外部后端系统或内部 PBC（%s），不应标为南北向（north_south）", strings.TrimSpace(a.Method), strings.TrimSpace(a.Path), strings.Join(names, "、")),
					Hint:     "南北向（north_south）仅用于端/门户/工作台/角色访问服务端；主数据同步、外部后端系统集成（SAP/ERP/网关等）及 PBC 间调用请改标为东西向（east_west），并同步更新对应 apiSpecs.direction",
					Refs:     idRef(a.ID),
				})
			}
		} else if dir == ADAPIDirectionEastWest {
			// 反向守卫：全部消费方明确是前端/工作台/门户或人工角色时，应归属南北向（north_south）。
			allNorthSouth := true
			names := make([]string, 0, len(nonEmptyConsumers))
			for _, cid := range nonEmptyConsumers {
				if pbcByID[cid] || strings.HasPrefix(strings.ToUpper(cid), ADPrefixPBC+"-") {
					allNorthSouth = false
					break
				}
				act, ok := actorByID[cid]
				if !ok || adIsBackendIntegrationActor(act, a) || !adIsClientOrHumanActor(act) {
					allNorthSouth = false
					break
				}
				lbl := strings.TrimSpace(act.Name)
				if lbl == "" {
					lbl = cid
				}
				names = append(names, lbl)
			}
			if allNorthSouth {
				out = append(out, DesignIssue{
					Code: CodeAPIDirectionMismatch, Path: fmt.Sprintf("apis[%d].direction", i),
					Severity: ADSeverityBlock,
					Text:     fmt.Sprintf("接口 %s %s 的消费方为端或人工角色（%s），不应标为东西向（east_west）", strings.TrimSpace(a.Method), strings.TrimSpace(a.Path), strings.Join(names, "、")),
					Hint:     "端/门户/工作台/角色访问服务端属于南北向（north_south），请改标方向并同步更新对应 apiSpecs.direction",
					Refs:     idRef(a.ID),
				})
			}
		}
	}
	for i, t := range c.Tables {
		agg := strings.TrimSpace(t.AggregateID)
		pbc := strings.TrimSpace(t.PBCID)
		if agg == "" || pbc == "" {
			continue // 缺字段由 T1 的 TABLE_AGGREGATE_MISSING / 引用校验负责
		}
		if ap := aggPBC[agg]; ap != "" && ap != pbc {
			out = append(out, DesignIssue{
				Code: CodeTablePBCMismatch, Path: fmt.Sprintf("tables[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("表 %q 归属 %s，但它关联的聚合属于 %s", strings.TrimSpace(t.Name), pbc, ap),
				Hint:     "表跟着聚合走；跨 PBC 写库要走接口或事件，不能直接挂到别人的库上", Refs: idRef(t.ID),
			})
		}
	}
	// 接口入参与出参都没写：生成闸会以 API_DTO_MISSING 阻断代码生成，阶段 D 提前
	// 拦下并让模型在有限修正轮里补出 request/response 摘要，避免带着空接口一路收敛到评测。
	for i, a := range c.APIs {
		key := adAPIKey(a.Method, a.Path)
		if key == "" {
			continue
		}
		if strings.TrimSpace(a.Request) == "" && strings.TrimSpace(a.Response) == "" {
			out = append(out, DesignIssue{
				Code: CodeAPIDTOMissing, Path: fmt.Sprintf("apis[%d]", i),
				Severity: ADSeverityBlock,
				Text:     "接口 " + key + " 的入参与出参都没写，生成不出 DTO 骨架",
				Hint:     "至少写出参摘要；接口是代码的入口，没有载荷就落不了 DTO", Refs: idRef(a.ID),
			})
		}
	}
	// 接口归属记录（apiSpecs）必须与接口一一对应：没有归属与消费方的接口，跨 PBC
	// 协作与所有权无法核对，后续评测只能判成接口语义覆盖不完整。
	specKeys := map[string]bool{}
	for _, s := range c.APISpecs {
		if k := strings.TrimSpace(s.APIID); k != "" {
			specKeys[k] = true
		}
	}
	for i, a := range c.APIs {
		key := adAPIKey(a.Method, a.Path)
		if key == "" || specKeys[key] {
			continue
		}
		out = append(out, DesignIssue{
			Code: CodeAPISpecMissing, Path: fmt.Sprintf("apis[%d]", i),
			Severity: ADSeverityBlock,
			Text:     fmt.Sprintf("接口 %s 没有对应的 apiSpecs 归属记录", key),
			Hint:     "apiSpecs 必须与 apis 一一对应（同一接口键、同方向、归属 PBC/组件一致、消费方列全）", Refs: idRef(a.ID),
		})
	}
	// 多聚合 PBC 南北向接口覆盖下限（#IL5BHL）：避免阶段 D 把 4-5 个聚合的 PBC 压成 1 条笼统接口。
	// 2 个聚合至少 2 条 north_south，3 个聚合至少 2 条，N≥4 个聚合至少 N-1 条（留给纯后端聚合 1 条弹性）。
	compPBC := map[string]string{}
	for _, cmp := range c.Components {
		if id := strings.TrimSpace(cmp.ID); id != "" && strings.TrimSpace(cmp.OwnerPBCID) != "" {
			compPBC[id] = strings.TrimSpace(cmp.OwnerPBCID)
		}
	}
	pbcAggCount := map[string]int{}
	for _, a := range c.Aggregates {
		if p := strings.TrimSpace(a.PBCID); p != "" {
			pbcAggCount[p]++
		}
	}
	pbcNSCount := map[string]int{}
	for _, a := range c.APIs {
		if strings.TrimSpace(a.Direction) != ADAPIDirectionNorthSouth {
			continue
		}
		p := strings.TrimSpace(a.ProviderPBCID)
		if p == "" {
			p = compPBC[strings.TrimSpace(a.ProviderComponentID)]
		}
		if p != "" {
			pbcNSCount[p]++
		}
	}
	for i, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		aggN := pbcAggCount[id]
		if id == "" || aggN < 2 {
			continue
		}
		minNS := aggN - 1
		if minNS < 2 {
			minNS = 2
		}
		if gotNS := pbcNSCount[id]; gotNS < minNS {
			out = append(out, DesignIssue{
				Code: CodeAPINorthSouthCoverageLow, Path: fmt.Sprintf("pbcs[%d]", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("PBC %s《%s》拥有 %d 个业务聚合，但仅登记了 %d 条南北向接口（至少需 %d 条）", id, strings.TrimSpace(p.Name), aggN, gotNS, minNS),
				Hint:     "按每个业务聚合拆出面向端/角色的核心写命令接口与关键查询 GET 接口（并同步补全对应的 apiSpecs），避免把多个聚合压成 1 条笼统接口",
				Refs:     idRef(id),
			})
		}
	}
	// 错误码字典一致性前置拦截：避免全流程 A–F 通过后才在 ADGateCodegen 触发 API_ERROR_MEANING_CONFLICT。
	out = append(out, adAPIErrorCodeIssues(c)...)
	// 物理表覆盖：拥有聚合的 PBC 至少要有一张表，否则数据所有权没有落点。
	// 不对「仅建了 datastore 但阶段 C 没有任何聚合」的存量快照强行报缺表：
	// 表必须指向同 PBC 的聚合（TABLE_AGGREGATE_MISSING / TABLE_PBC_MISMATCH），
	// 而阶段 D 禁止改写 aggregates，对无聚合 PBC 强行要求建表会制造不可解死锁（#IL53N2）。
	pbcHasTable := map[string]bool{}
	for _, t := range c.Tables {
		if p := strings.TrimSpace(t.PBCID); p != "" {
			pbcHasTable[p] = true
		}
	}
	pbcNeedsTable := map[string]bool{}
	for _, a := range c.Aggregates {
		if p := strings.TrimSpace(a.PBCID); p != "" {
			pbcNeedsTable[p] = true
		}
	}
	for i, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" || !pbcNeedsTable[id] || pbcHasTable[id] {
			continue
		}
		out = append(out, DesignIssue{
			Code: CodeTablePBCMissing, Path: fmt.Sprintf("pbcs[%d]", i),
			Severity: ADSeverityBlock,
			Text:     fmt.Sprintf("PBC %s《%s》拥有聚合但没有物理表", id, strings.TrimSpace(p.Name)),
			Hint:     "每个拥有聚合的 PBC 至少有一张表（写主键、关键业务列、约束与索引及迁移）", Refs: idRef(id),
		})
	}
	// 物理表外键与基数（#IL57G6）：同 PBC 内含 <目标表名>_id 关联列却未写外键约束，或外键约束
	// 缺源列/目标表/基数（1:1 / 1:N / N:1 / N:M）时阻断阶段 D，避免物理模型 ER 图呈现 0 条关系。
	pbcTables := map[string]map[string]ADTable{}
	for _, t := range c.Tables {
		pbc := strings.TrimSpace(t.PBCID)
		name := strings.ToLower(strings.TrimSpace(t.Name))
		if pbc == "" || name == "" {
			continue
		}
		if pbcTables[pbc] == nil {
			pbcTables[pbc] = map[string]ADTable{}
		}
		pbcTables[pbc][name] = t
	}
	isFK := func(kind string) bool {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "foreign", "foreign_key", "fk", "reference":
			return true
		}
		return false
	}
	validCard := func(v string) bool {
		switch strings.ToUpper(strings.TrimSpace(v)) {
		case "1:1", "1:N", "N:1", "N:M", "0:1", "1:0", "0:N", "N:0":
			return true
		}
		return false
	}
	for i, t := range c.Tables {
		pbc := strings.TrimSpace(t.PBCID)
		tName := strings.ToLower(strings.TrimSpace(t.Name))
		coveredCol := map[string]bool{}
		for j, cons := range t.Constraints {
			if !isFK(cons.Kind) {
				continue
			}
			for _, col := range cons.Columns {
				if cn := strings.ToLower(strings.TrimSpace(col)); cn != "" {
					coveredCol[cn] = true
				}
			}
			missingParts := []string{}
			if len(cons.Columns) == 0 {
				missingParts = append(missingParts, "columns")
			}
			if strings.TrimSpace(cons.RefTable) == "" {
				missingParts = append(missingParts, "refTable")
			}
			if !validCard(cons.Cardinality) {
				missingParts = append(missingParts, "cardinality（如 1:1 / N:1 / 1:N）")
			}
			if len(missingParts) > 0 {
				out = append(out, DesignIssue{
					Code: CodeTableFKMissing, Path: fmt.Sprintf("tables[%d].constraints[%d]", i, j),
					Severity: ADSeverityBlock,
					Text:     fmt.Sprintf("表 %q 的外键约束 %q 缺少 %s", strings.TrimSpace(t.Name), strings.TrimSpace(cons.Name), strings.Join(missingParts, "、")),
					Hint:     "外键约束必须补全 columns、refTable、refColumns（如 [\"id\"]）与 cardinality（1:1 / N:1 / 1:N）",
					Refs:     idRef(t.ID),
				})
			}
		}
		peers := pbcTables[pbc]
		if len(peers) < 2 {
			continue
		}
		for _, col := range t.Columns {
			cn := strings.ToLower(strings.TrimSpace(col.Name))
			if !strings.HasSuffix(cn, "_id") || len(cn) <= 3 || coveredCol[cn] {
				continue
			}
			stem := strings.TrimSuffix(cn, "_id")
			if stem == tName {
				continue
			}
			target, ok := peers[stem]
			if !ok {
				continue
			}
			out = append(out, DesignIssue{
				Code: CodeTableFKMissing, Path: fmt.Sprintf("tables[%d].constraints", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("表 %q 包含同 PBC 关联列 %q（对应表 %q），但未登记外键约束与关系基数", strings.TrimSpace(t.Name), col.Name, target.Name),
				Hint:     fmt.Sprintf("在 tables[%d].constraints 增加 kind=\"foreign_key\" 约束：name=\"fk_%s__%s\"、columns=[%q]、refTable=%q、refColumns=[\"id\"]、cardinality=\"N:1\"（或 \"1:1\"）", i, t.Name, target.Name, col.Name, target.Name),
				Refs:     idRef(t.ID),
			})
		}
	}
	return out
}

// adValidateStageE：每条需求都要有至少一条 AT 场景或用例覆盖，
// 再叠上 T7 的追溯与高风险判据（场景回指、关键需求、四类风险与 waiver）。
//
// 只判「有没有覆盖」，不判覆盖得好不好：后者要人读业务语义。
// 追溯边（requirement → acceptanceScenario）也算覆盖。
func adValidateStageE(c ADContract) []DesignIssue {
	covered := map[string]bool{}
	for _, s := range c.AcceptanceScenarios {
		for _, id := range s.RequirementIDs {
			covered[strings.TrimSpace(id)] = true
		}
	}
	for _, u := range c.UseCases {
		for _, id := range u.RequirementIDs {
			covered[strings.TrimSpace(id)] = true
		}
	}
	for _, tl := range c.TraceLinks {
		from, to := strings.TrimSpace(tl.FromType), strings.TrimSpace(tl.ToType)
		if from == "requirement" && (to == "acceptanceScenario" || to == "useCase") {
			covered[strings.TrimSpace(tl.FromID)] = true
		}
	}
	var out []DesignIssue
	scopedPBC, ownedReqs, otherPBCReqs := PBCDetailRequirementScope(c)
	isPBCDetail := strings.TrimSpace(c.StageScope) == ADStageScopePBCDetail
	anyCovered := len(covered) > 0
	for i, r := range c.Requirements {
		id := strings.TrimSpace(r.ID)
		if id == "" || covered[id] {
			continue
		}
		if scopedPBC {
			// 明确归属其他 PBC 的需求绝不纳入当前 PBC 阶段 E 覆盖检查（不阻断、不误报）。
			if otherPBCReqs[id] {
				continue
			}
			// 契约已明确划分当前 PBC 归属需求子集时，仅校验归属本 PBC 的需求，
			// 且归属本 PBC 的漏覆盖需求保持严格阻断（ADSeverityBlock）。
			if len(ownedReqs) > 0 && !ownedReqs[id] {
				continue
			}
		}
		sev := ADSeverityBlock
		hint := "AT 从同一份 BRD 场景推导；缺覆盖的需求要么补场景，要么说明它不适用并记录理由"
		if isPBCDetail && (!scopedPBC || len(ownedReqs) == 0) && anyCovered {
			// 兜底兼容历史未标注需求归属的单 PBC 契约：至少已覆盖部分需求时降为提示，避免无归属标注的存量快照死锁（#IL5UIB）。
			sev = ADSeverityWarn
			hint = "单 PBC 详细设计仅需覆盖归属本 PBC 的需求及本 PBC PRD/AT 场景；其他 PBC 需求在各自单元覆盖"
		}
		out = append(out, DesignIssue{
			Code: CodeRequirementUncovered, Path: fmt.Sprintf("requirements[%d]", i),
			Severity: sev,
			Text:     fmt.Sprintf("需求 %s《%s》没有用例或验收场景覆盖", id, strings.TrimSpace(r.Title)),
			Hint:     hint, Refs: []string{id},
		})
	}
	// T7：追溯与高风险的确定性判据。与上面的「需求有没有被覆盖」并列给出，
	// 不替换它——两条判据回答的是不同问题，合起来才拼出完整缺口清单。
	// 高风险与 waiver 只到警告级：它们不该把阶段生成反复推进修正轮，
	// 但必须出现在同一份诊断里，让人能逐类看到缺口。
	out = append(out, ValidateATRequirements(c, ValidateATRisks(c))...)
	return out
}

// ADDesignStageAllowedBlocks 返回某阶段允许生成/修正的顶层块（JSON 字段名）。
//
// 它同时是「模型这一阶段该写什么」和「修正回写时能碰什么」的唯一口径：
// 两处分开写，迟早出现「模型改了 C 阶段的聚合，修正却把 D 阶段的表一起覆盖」。
func ADDesignStageAllowedBlocks(stage string) []string {
	switch stage {
	case ADDesignStageA:
		// A 的产出由确定性解析写，模型没有可写的块。
		return nil
	case ADDesignStageB:
		return []string{"domains", "subdomains", "boundedContexts", "contextMappings",
			"pbcs", "concepts", "conceptRelations"}
	case ADDesignStageC:
		return []string{"aggregates", "valueObjects", "domainServices", "commands",
			"invariants", "stateTransitions", "domainEvents"}
	case ADDesignStageD:
		return []string{"components", "datastores", "middleware", "deployments",
			"apis", "events", "apiSpecs", "eventSpecs",
			"tables", "indexes", "constraints", "migrations",
			"systemSequences", "pbcSequences"}
	case ADDesignStageE:
		return []string{"useCases", "activityFlows", "acceptanceScenarios", "traceLinks"}
	case ADDesignStageF:
		// F 收敛既有内容并补齐决策记录、待确认问题与追溯边；不重画已完成的边界与契约。
		return []string{"openQuestions", "traceLinks", "activityFlows", "decisions"}
	}
	return nil
}

// ADDesignStageD1AllowedBlocks 是阶段 D 子步骤 D1（基础设施与物理数据投影）允许写的块。
func ADDesignStageD1AllowedBlocks() []string {
	return []string{"components", "datastores", "middleware", "deployments",
		"tables", "indexes", "constraints", "migrations"}
}

// ADDesignStageD2AllowedBlocks 是阶段 D 子步骤 D2（接口、事件与时序投影）允许写的块。
func ADDesignStageD2AllowedBlocks() []string {
	return []string{"apis", "events", "apiSpecs", "eventSpecs",
		"systemSequences", "pbcSequences"}
}

// ADDesignStageAllowedBlocksFor 按阶段与可选子步骤返回允许写的块。
func ADDesignStageAllowedBlocksFor(stage, subStage string) []string {
	if stage == ADDesignStageD {
		switch subStage {
		case ADDesignStageD1:
			return ADDesignStageD1AllowedBlocks()
		case ADDesignStageD2:
			return ADDesignStageD2AllowedBlocks()
		}
	}
	return ADDesignStageAllowedBlocks(stage)
}

// ValidateADDesignStageD1 校验阶段 D 子步骤 D1（组件/存储/表/外键/迁移与 GinCode 组件门禁），
// 不要求 D2 产出的 apis/events/sequences 此时已存在。
func ValidateADDesignStageD1(c ADContract) []DesignIssue {
	var out []DesignIssue
	// 只保留结构层中非 API/事件/时序的阻断问题。
	for _, iss := range ValidateADDesignModel(c) {
		p := strings.TrimSpace(iss.Path)
		if strings.HasPrefix(p, "apis") || strings.HasPrefix(p, "apiSpecs") ||
			strings.HasPrefix(p, "events") || strings.HasPrefix(p, "eventSpecs") ||
			strings.HasPrefix(p, "systemSequences") || strings.HasPrefix(p, "pbcSequences") {
			continue
		}
		out = append(out, iss)
	}
	for _, reqBlock := range []string{"components", "tables"} {
		if adBlockEmpty(c, reqBlock) {
			out = append(out, DesignIssue{
				Code: CodeStageRequiredBlockEmpty, Path: reqBlock, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("阶段 D1 应产出 %s，实际为空", reqBlock),
				Hint: "补齐 D1 必产块（components 与 tables）",
			})
		}
	}
	for _, carried := range []string{"requirements", "pbcs", "aggregates"} {
		if adBlockEmpty(c, carried) {
			out = append(out, DesignIssue{
				Code: CodeStageCarriedBlockMissing, Path: carried, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("阶段 D1 把更早阶段已有的 %s 抹掉了", carried),
				Hint: "设计只允许增量追加",
			})
		}
	}
	// 复用 Stage D 的表归属、表覆盖与外键基数检查。
	for _, iss := range adValidateStageD(c) {
		switch iss.Code {
		case CodeTablePBCMismatch, CodeTablePBCMissing, CodeTableFKMissing:
			out = append(out, iss)
		}
	}
	out = append(out, ValidateADContractGinCodeStage(ADDesignStageD1, c)...)
	return sortDesignIssues(out)
}

// ADDesignStageDSubStageForIssues 根据阻断诊断判断应路由到 D1、D2 还是完整 D 修正轮。
func ADDesignStageDSubStageForIssues(issues []DesignIssue) string {
	d1Set := map[string]bool{}
	for _, b := range ADDesignStageD1AllowedBlocks() {
		d1Set[b] = true
	}
	d2Set := map[string]bool{}
	for _, b := range ADDesignStageD2AllowedBlocks() {
		d2Set[b] = true
	}
	hasD1, hasD2 := false, false
	for _, is := range issues {
		if is.Severity != ADSeverityBlock {
			continue
		}
		if block, _, ok := cutPathBlock(is.Path); ok {
			if d1Set[block] {
				hasD1 = true
				continue
			}
			if d2Set[block] {
				hasD2 = true
				continue
			}
		}
		switch is.Code {
		case CodeTablePBCMismatch, CodeTablePBCMissing, CodeTableFKMissing,
			CodeTableAggregateMissing, CodeIndexColumnUnknown,
			CodeComponentOwnerMissing, CodeComponentOwnerUnknown, CodePBCComponentEmpty,
			CodeComponentLimitExceeded:
			hasD1 = true
		case CodeAPIDirectionMissing, CodeAPIDirectionConflict, CodeAPIDirectionMismatch,
			CodeAPINorthSouthCoverageLow, CodeAPIDTOMissing, CodeAPISpecMissing,
			CodeAPIErrorDuplicate, CodeAPIErrorMeaningConflict,
			CodeEventNoProducer, CodeSequenceRefUnknown:
			hasD2 = true
		default:
			hasD1, hasD2 = true, true
		}
	}
	switch {
	case hasD1 && !hasD2:
		return ADDesignStageD1
	case hasD2 && !hasD1:
		return ADDesignStageD2
	default:
		return ""
	}
}

// CompactADContractForStageD 为 Stage D（及 D1/D2 子步骤）裁剪只读快照中的冗余元数据与无关大块，
// 显著压缩大规模设计（尤其是 aggregates > 16）时的输入体积，避免单次调用超时。
func CompactADContractForStageD(c ADContract, subStage string) ADContract {
	large := len(c.Aggregates) > 16
	out := ADContract{
		SchemaVersion: c.SchemaVersion,
	}
	// 需求只留 ID 与标题，省掉长正文与源码行号。
	for _, r := range c.Requirements {
		out.Requirements = append(out.Requirements, ADRequirement{ID: r.ID, Title: r.Title})
	}
	// PBC 保留全部核心边界字段，清掉冗余 ADMeta。
	for _, p := range c.PBCs {
		out.PBCs = append(out.PBCs, ADPBC{
			ID: p.ID, Name: p.Name, Responsibility: p.Responsibility,
			Boundary: p.Boundary, ContextID: p.ContextID, DependsOnPBCIDs: p.DependsOnPBCIDs,
		})
	}
	// 业务规则保留 ID 与精简陈述。
	for _, br := range c.BusinessRules {
		stmt := strings.TrimSpace(br.Statement)
		if large {
			rs := []rune(stmt)
			if len(rs) > 90 {
				stmt = string(rs[:90]) + "…"
			}
		}
		out.BusinessRules = append(out.BusinessRules, ADBusinessRule{ID: br.ID, Statement: stmt})
	}
	if subStage == ADDesignStageD1 {
		// D1 只需聚合根、实体、核心字段与不变量以设计物理表、外键与索引，不需要 actors/scenarios/concepts。
		for _, a := range c.Aggregates {
			ca := ADAggregate{ID: a.ID, Name: a.Name, Root: a.Root, PBCID: a.PBCID, ContextID: a.ContextID}
			for _, e := range a.Entities {
				ce := ADAggregateEntity{ID: e.ID, Name: e.Name}
				if !large {
					ce.Fields = e.Fields
				} else if len(e.Fields) > 0 {
					ce.Fields = selectCompactD1Fields(e.Fields, 6)
				}
				ca.Entities = append(ca.Entities, ce)
			}
			for _, inv := range a.Invariants {
				ca.Invariants = append(ca.Invariants, ADInvariant{ID: inv.ID, Statement: inv.Statement})
			}
			out.Aggregates = append(out.Aggregates, ca)
		}
		return out
	}
	// D2 与整段 D：需要 actors、scenarios（含轻量步骤）、openQuestions、聚合命令/状态机/领域事件，
	// 以及 D1 已产出的 components/datastores/middleware/tables 摘要。
	for _, act := range c.Actors {
		out.Actors = append(out.Actors, ADActor{ID: act.ID, Name: act.Name, Kind: act.Kind})
	}
	for _, sc := range c.Scenarios {
		out.Scenarios = append(out.Scenarios, ADScenario{
			ID: sc.ID, Name: sc.Name, Goal: sc.Goal, ActorIDs: sc.ActorIDs, RequirementIDs: sc.RequirementIDs,
		})
	}
	for _, oq := range c.OpenQuestions {
		q := strings.TrimSpace(oq.Question)
		if large {
			if rs := []rune(q); len(rs) > 90 {
				q = string(rs[:90]) + "…"
			}
		}
		out.OpenQuestions = append(out.OpenQuestions, ADOpenQuestion{ID: oq.ID, Question: q})
	}
	for _, a := range c.Aggregates {
		ca := ADAggregate{ID: a.ID, Name: a.Name, Root: a.Root, PBCID: a.PBCID}
		for _, cmd := range a.Commands {
			ca.Commands = append(ca.Commands, ADCommand{ID: cmd.ID, Name: cmd.Name})
		}
		for _, inv := range a.Invariants {
			stmt := strings.TrimSpace(inv.Statement)
			if large {
				if rs := []rune(stmt); len(rs) > 70 {
					stmt = string(rs[:70]) + "…"
				}
			}
			ca.Invariants = append(ca.Invariants, ADInvariant{ID: inv.ID, Statement: stmt, RuleIDs: inv.RuleIDs})
		}
		for _, sm := range a.StateMachine {
			ca.StateMachine = append(ca.StateMachine, ADStateTransition{
				ID: sm.ID, From: sm.From, To: sm.To, Event: sm.Event, RuleID: sm.RuleID,
			})
		}
		for _, dev := range a.DomainEvents {
			ca.DomainEvents = append(ca.DomainEvents, ADDomainEvent{ID: dev.ID, Name: dev.Name, Topic: dev.Topic})
		}
		out.Aggregates = append(out.Aggregates, ca)
	}
	for _, cmp := range c.Components {
		out.Components = append(out.Components, ADComponent{
			ID: cmp.ID, Name: cmp.Name, Type: cmp.Type, Port: cmp.Port, OwnerPBCID: cmp.OwnerPBCID,
		})
	}
	for _, ds := range c.Datastores {
		out.Datastores = append(out.Datastores, ADDatastore{
			ID: ds.ID, Name: ds.Name, Kind: ds.Kind, OwnerPBCID: ds.OwnerPBCID, OwnerComponentID: ds.OwnerComponentID,
		})
	}
	for _, mw := range c.Middleware {
		out.Middleware = append(out.Middleware, ADMiddleware{
			ID: mw.ID, Name: mw.Name, Kind: mw.Kind, OwnerPBCID: mw.OwnerPBCID,
		})
	}
	for _, tbl := range c.Tables {
		// D2 只需表 ID/名/归属用于引用，不带完整列清单避免膨胀。
		out.Tables = append(out.Tables, ADTable{
			ID: tbl.ID, Name: tbl.Name, CnName: tbl.CnName, AggregateID: tbl.AggregateID, PBCID: tbl.PBCID,
		})
	}
	return out
}

// CompactADContractForStageDCorrection 为 Stage D（及 D1/D2 子步骤）的定点修正轮准备只读快照：
// 精简前序 A/B/C 冗余描述的同时，完整保留本轮允许修改的全部既有块，避免整块替换时盲修或丢失未出错对象。
func CompactADContractForStageDCorrection(c ADContract, subStage string) ADContract {
	out := CompactADContractForStageD(c, subStage)
	switch subStage {
	case ADDesignStageD1:
		out.Components = c.Components
		out.Datastores = c.Datastores
		out.Middleware = c.Middleware
		out.Deployments = c.Deployments
		out.Tables = c.Tables
		out.Indexes = c.Indexes
		out.Constraints = c.Constraints
		out.Migrations = c.Migrations
	case ADDesignStageD2:
		out.APIs = c.APIs
		out.APISpecs = c.APISpecs
		out.Events = c.Events
		out.EventSpecs = c.EventSpecs
		out.SystemSequences = c.SystemSequences
		out.PBCSequences = c.PBCSequences
	default:
		out.Components = c.Components
		out.Datastores = c.Datastores
		out.Middleware = c.Middleware
		out.Deployments = c.Deployments
		out.Tables = c.Tables
		out.Indexes = c.Indexes
		out.Constraints = c.Constraints
		out.Migrations = c.Migrations
		out.APIs = c.APIs
		out.APISpecs = c.APISpecs
		out.Events = c.Events
		out.EventSpecs = c.EventSpecs
		out.SystemSequences = c.SystemSequences
		out.PBCSequences = c.PBCSequences
	}
	return out
}

// selectCompactD1Fields 在大规模 D1 裁剪字段时，优先保留必填列及含 id/status/state/code 语义的关键列。
func selectCompactD1Fields(fields []ADField, limit int) []ADField {
	if len(fields) <= limit {
		return fields
	}
	isKey := func(f ADField) bool {
		if f.Required {
			return true
		}
		n := strings.ToLower(strings.TrimSpace(f.Name))
		for _, kw := range []string{"id", "status", "state", "code", "tenant"} {
			if strings.Contains(n, kw) {
				return true
			}
		}
		return false
	}
	out := make([]ADField, 0, limit)
	used := make([]bool, len(fields))
	for i, f := range fields {
		if isKey(f) {
			out = append(out, f)
			used[i] = true
			if len(out) == limit {
				return out
			}
		}
	}
	for i, f := range fields {
		if used[i] {
			continue
		}
		out = append(out, f)
		if len(out) == limit {
			break
		}
	}
	return out
}

// MergeADDesignStage 把模型产出合并进已有快照，只允许改 allowed 里列出的块。
//
// 合并规则：
//   - allowed 之外的块一律保留 base（模型写了也不认，避免「顺手改了别的阶段」）；
//   - allowed 内的块：patch 里非 nil 的整块替换（模型要给出该块的完整写法）；
//     patch 里为 nil 的保留 base；
//   - 已人工确认（DecisionStatus=confirmed）的对象受保护：patch 里同 ID 的同类型对象
//     不覆盖 base 的那一条，base 里有而 patch 里没有的 confirmed 对象补回去。
//
// 为什么整块替换而不是逐对象合并：删掉一个对象也是设计决定（例如合并两个概念），
// 逐对象合并会让「删除」永远无法表达。保护只针对 confirmed，其余按模型给的结果为准。
func MergeADDesignStage(base, patch ADContract, allowed []string) ADContract {
	allow := map[string]bool{}
	for _, a := range allowed {
		allow[a] = true
	}
	out := base
	if allow["domains"] && patch.Domains != nil {
		out.Domains = adProtectConfirmed(base.Domains, patch.Domains, func(x ADDomain) string { return x.ID }, func(x *ADDomain) *ADMeta { return &x.ADMeta })
	}
	if allow["subdomains"] && patch.Subdomains != nil {
		out.Subdomains = adProtectConfirmed(base.Subdomains, patch.Subdomains, func(x ADSubdomain) string { return x.ID }, func(x *ADSubdomain) *ADMeta { return &x.ADMeta })
	}
	if allow["boundedContexts"] && patch.BoundedContexts != nil {
		out.BoundedContexts = adProtectConfirmed(base.BoundedContexts, patch.BoundedContexts, func(x ADBoundedContext) string { return x.ID }, func(x *ADBoundedContext) *ADMeta { return &x.ADMeta })
	}
	if allow["contextMappings"] && patch.ContextMappings != nil {
		out.ContextMappings = adProtectConfirmed(base.ContextMappings, patch.ContextMappings, func(x ADContextMapping) string { return x.ID }, func(x *ADContextMapping) *ADMeta { return &x.ADMeta })
	}
	if allow["pbcs"] && patch.PBCs != nil {
		mergedPBCs := adProtectConfirmed(base.PBCs, patch.PBCs, func(x ADPBC) string { return x.ID }, func(x *ADPBC) *ADMeta { return &x.ADMeta })
		out.PBCs = adEnforceLockedPBCs(base.PBCs, mergedPBCs)
	}
	if allow["concepts"] && patch.Concepts != nil {
		out.Concepts = adProtectConfirmed(base.Concepts, patch.Concepts, func(x ADConcept) string { return x.ID }, func(x *ADConcept) *ADMeta { return &x.ADMeta })
	}
	if allow["conceptRelations"] && patch.ConceptRelations != nil {
		out.ConceptRelations = adProtectConfirmed(base.ConceptRelations, patch.ConceptRelations, func(x ADConceptRelation) string { return x.ID }, func(x *ADConceptRelation) *ADMeta { return &x.ADMeta })
	}
	if allow["aggregates"] && patch.Aggregates != nil {
		out.Aggregates = adProtectConfirmed(base.Aggregates, patch.Aggregates, func(x ADAggregate) string { return x.ID }, func(x *ADAggregate) *ADMeta { return &x.ADMeta })
	}
	if allow["valueObjects"] && patch.ValueObjects != nil {
		out.ValueObjects = adProtectConfirmed(base.ValueObjects, patch.ValueObjects, func(x ADValueObject) string { return x.ID }, func(x *ADValueObject) *ADMeta { return &x.ADMeta })
	}
	if allow["domainServices"] && patch.DomainServices != nil {
		out.DomainServices = adProtectConfirmed(base.DomainServices, patch.DomainServices, func(x ADDomainService) string { return x.ID }, func(x *ADDomainService) *ADMeta { return &x.ADMeta })
	}
	if allow["commands"] && patch.Commands != nil {
		out.Commands = adProtectConfirmed(base.Commands, patch.Commands, func(x ADCommand) string { return x.ID }, func(x *ADCommand) *ADMeta { return &x.ADMeta })
	}
	if allow["invariants"] && patch.Invariants != nil {
		out.Invariants = adProtectConfirmed(base.Invariants, patch.Invariants, func(x ADInvariant) string { return x.ID }, func(x *ADInvariant) *ADMeta { return &x.ADMeta })
	}
	if allow["stateTransitions"] && patch.StateTransitions != nil {
		out.StateTransitions = adProtectConfirmed(base.StateTransitions, patch.StateTransitions, func(x ADStateTransition) string { return x.ID }, func(x *ADStateTransition) *ADMeta { return &x.ADMeta })
	}
	if allow["domainEvents"] && patch.DomainEvents != nil {
		out.DomainEvents = adProtectConfirmed(base.DomainEvents, patch.DomainEvents, func(x ADDomainEvent) string { return x.ID }, func(x *ADDomainEvent) *ADMeta { return &x.ADMeta })
	}
	if allow["components"] && patch.Components != nil {
		// ADComponent 没有 ADMeta（v1 结构保持不动），因此这一块没有「已确认」标记可保护：
		// 确认态只记在 ADContract 顶层。整块按模型产出替换。
		out.Components = patch.Components
	}
	if allow["datastores"] && patch.Datastores != nil {
		out.Datastores = adProtectConfirmed(base.Datastores, patch.Datastores, func(x ADDatastore) string { return x.ID }, func(x *ADDatastore) *ADMeta { return &x.ADMeta })
	}
	if allow["middleware"] && patch.Middleware != nil {
		out.Middleware = adProtectConfirmed(base.Middleware, patch.Middleware, func(x ADMiddleware) string { return x.ID }, func(x *ADMiddleware) *ADMeta { return &x.ADMeta })
	}
	if allow["deployments"] && patch.Deployments != nil {
		out.Deployments = adProtectConfirmed(base.Deployments, patch.Deployments, func(x ADDeployment) string { return x.ID }, func(x *ADDeployment) *ADMeta { return &x.ADMeta })
	}
	if allow["apis"] && patch.APIs != nil {
		out.APIs = adProtectConfirmed(base.APIs, patch.APIs, func(x ADAPI) string { return x.ID }, func(x *ADAPI) *ADMeta { return &x.ADMeta })
	}
	if allow["events"] && patch.Events != nil {
		out.Events = adProtectConfirmed(base.Events, patch.Events, func(x ADEvent) string { return x.ID }, func(x *ADEvent) *ADMeta { return &x.ADMeta })
	}
	if allow["apiSpecs"] && patch.APISpecs != nil {
		out.APISpecs = adProtectConfirmed(base.APISpecs, patch.APISpecs, func(x ADAPISpec) string { return x.ID }, func(x *ADAPISpec) *ADMeta { return &x.ADMeta })
	}
	if allow["eventSpecs"] && patch.EventSpecs != nil {
		out.EventSpecs = adProtectConfirmed(base.EventSpecs, patch.EventSpecs, func(x ADEventSpec) string { return x.ID }, func(x *ADEventSpec) *ADMeta { return &x.ADMeta })
	}
	if allow["tables"] && patch.Tables != nil {
		out.Tables = adProtectConfirmed(base.Tables, patch.Tables, func(x ADTable) string { return x.ID }, func(x *ADTable) *ADMeta { return &x.ADMeta })
	}
	if allow["indexes"] && patch.Indexes != nil {
		out.Indexes = adProtectConfirmed(base.Indexes, patch.Indexes, func(x ADIndex) string { return x.ID }, func(x *ADIndex) *ADMeta { return &x.ADMeta })
	}
	if allow["constraints"] && patch.Constraints != nil {
		out.Constraints = adProtectConfirmed(base.Constraints, patch.Constraints, func(x ADConstraint) string { return x.ID }, func(x *ADConstraint) *ADMeta { return &x.ADMeta })
	}
	if allow["migrations"] && patch.Migrations != nil {
		out.Migrations = adProtectConfirmed(base.Migrations, patch.Migrations, func(x ADMigration) string { return x.ID }, func(x *ADMigration) *ADMeta { return &x.ADMeta })
	}
	if allow["systemSequences"] && patch.SystemSequences != nil {
		out.SystemSequences = adProtectConfirmed(base.SystemSequences, patch.SystemSequences, func(x ADSystemSequence) string { return x.ID }, func(x *ADSystemSequence) *ADMeta { return &x.ADMeta })
	}
	if allow["pbcSequences"] && patch.PBCSequences != nil {
		out.PBCSequences = adProtectConfirmed(base.PBCSequences, patch.PBCSequences, func(x ADPBCSequence) string { return x.ID }, func(x *ADPBCSequence) *ADMeta { return &x.ADMeta })
	}
	if allow["useCases"] && patch.UseCases != nil {
		out.UseCases = adProtectConfirmed(base.UseCases, patch.UseCases, func(x ADUseCase) string { return x.ID }, func(x *ADUseCase) *ADMeta { return &x.ADMeta })
	}
	if allow["activityFlows"] && patch.ActivityFlows != nil {
		// F 阶段「补齐」语义：按 ID 合并，保留快照里已有但 patch 未重写的活动流。
		out.ActivityFlows = adMergeUnion(base.ActivityFlows, patch.ActivityFlows,
			func(x ADActivityFlow) string {
				if id := strings.TrimSpace(x.ID); id != "" {
					return id
				}
				return "name:" + strings.TrimSpace(x.Name)
			},
			func(x *ADActivityFlow) *ADMeta { return &x.ADMeta }, nil)
	}
	if allow["acceptanceScenarios"] && patch.AcceptanceScenarios != nil {
		out.AcceptanceScenarios = adProtectConfirmed(base.AcceptanceScenarios, patch.AcceptanceScenarios, func(x ADAcceptanceScenario) string { return x.ID }, func(x *ADAcceptanceScenario) *ADMeta { return &x.ADMeta })
	}
	if allow["traceLinks"] && patch.TraceLinks != nil {
		// 追溯边按四元组合并：保留 base 中端点仍存在的既有边，避免一次「补齐」
		// 只返回新增边时把 E 阶段已经写好的全部追溯边覆盖掉。
		ids := ADIDSet(out)
		out.TraceLinks = adMergeTraceLinks(base.TraceLinks, patch.TraceLinks, ids)
	}
	if allow["openQuestions"] && patch.OpenQuestions != nil {
		// 待确认问题同样按 ID 合并：F 阶段追加/改写问题时不丢 A 阶段解析出的原始问题。
		out.OpenQuestions = adMergeUnion(base.OpenQuestions, patch.OpenQuestions,
			func(x ADOpenQuestion) string {
				if id := strings.TrimSpace(x.ID); id != "" {
					return id
				}
				return "q:" + strings.TrimSpace(x.Question)
			},
			func(x *ADOpenQuestion) *ADMeta { return &x.ADMeta }, nil)
	}
	if allow["decisions"] && patch.Decisions != nil {
		// 决策记录按 ID 合并而不是整块替换：修正轮往往只补一条覆盖缺口，
		// 整块替换会把人在此前写下的其余决策一起抹掉。已确认决策仍受保护。
		out.Decisions = adMergeDecisions(base.Decisions, patch.Decisions)
	}
	// 业务事实块（requirements/actors/scenarios/businessRules）只来自 A 阶段，
	// 任何阶段的 patch 都不改它们；这里显式保留 base 的值。
	out.Requirements, out.Actors, out.Scenarios, out.BusinessRules = base.Requirements, base.Actors, base.Scenarios, base.BusinessRules
	return StampADSchemaVersion(out)
}

// adMergeUnion 按 key 合并「补齐型」块：patch 同 key 覆盖 base（已确认对象保留 base），
// base 里 patch 没提到的对象保留，patch 新增的对象追加；keep 可过滤 base 的失效对象。
func adMergeUnion[T any](base, patch []T, key func(T) string, meta func(*T) *ADMeta, keep func(T) bool) []T {
	if patch == nil {
		return base
	}
	patchByKey := map[string]T{}
	patchOrder := make([]string, 0, len(patch))
	for _, p := range patch {
		k := key(p)
		if _, exists := patchByKey[k]; !exists {
			patchOrder = append(patchOrder, k)
		}
		patchByKey[k] = p
	}
	out := make([]T, 0, len(base)+len(patch))
	seen := map[string]bool{}
	for _, b := range base {
		if keep != nil && !keep(b) {
			continue
		}
		k := key(b)
		if p, ok := patchByKey[k]; ok {
			if m := meta(&b); m != nil && m.DecisionStatus == ADDecisionConfirmed {
				out = append(out, b)
			} else {
				out = append(out, p)
			}
			seen[k] = true
			continue
		}
		out = append(out, b)
		seen[k] = true
	}
	for _, k := range patchOrder {
		if seen[k] {
			continue
		}
		out = append(out, patchByKey[k])
	}
	return out
}

// adMergeTraceLinks 按四元组合并追溯边，并过滤掉 base 中端点已不存在的悬空旧边。
func adMergeTraceLinks(base, patch []ADTraceLink, ids map[string]bool) []ADTraceLink {
	key := func(l ADTraceLink) string {
		return strings.TrimSpace(l.FromType) + "→" + strings.TrimSpace(l.FromID) + "→" +
			strings.TrimSpace(l.ToType) + "→" + strings.TrimSpace(l.ToID)
	}
	patchByKey := map[string]ADTraceLink{}
	patchOrder := make([]string, 0, len(patch))
	for _, p := range patch {
		k := key(p)
		if _, exists := patchByKey[k]; !exists {
			patchOrder = append(patchOrder, k)
		}
		patchByKey[k] = p
	}
	out := make([]ADTraceLink, 0, len(base)+len(patch))
	seen := map[string]bool{}
	for _, b := range base {
		k := key(b)
		if ids != nil {
			from := strings.TrimSpace(b.FromID)
			to := strings.TrimSpace(b.ToID)
			if from != "" && to != "" && (!ids[from] || !ids[to]) {
				continue // 悬空旧边不让合并继续把它带下去，交给本轮 patch/校验处理
			}
		}
		if p, ok := patchByKey[k]; ok {
			if b.ADMeta.DecisionStatus == ADDecisionConfirmed {
				out = append(out, b)
			} else {
				out = append(out, p)
			}
			seen[k] = true
			continue
		}
		out = append(out, b)
		seen[k] = true
	}
	for _, k := range patchOrder {
		if seen[k] {
			continue
		}
		out = append(out, patchByKey[k])
	}
	return out
}

// adMergeDecisions 按 ID 合并决策：patch 同 ID 覆盖 base（已确认的不覆盖），
// base 里有而 patch 没写的保留（不因一次修正丢掉已写的决策）。
func adMergeDecisions(base, patch []ADDecision) []ADDecision {
	if patch == nil {
		return base
	}
	baseByID := map[string]ADDecision{}
	for _, b := range base {
		if id := strings.TrimSpace(b.ID); id != "" {
			baseByID[id] = b
		}
	}
	out := make([]ADDecision, 0, len(base)+len(patch))
	index := map[string]int{}
	add := func(d ADDecision) {
		if id := strings.TrimSpace(d.ID); id != "" {
			if i, ok := index[id]; ok {
				out[i] = d
				return
			}
			index[id] = len(out)
		}
		out = append(out, d)
	}
	for _, b := range base {
		add(b)
	}
	for _, p := range patch {
		if id := strings.TrimSpace(p.ID); id != "" {
			if b, ok := baseByID[id]; ok && b.ADMeta.DecisionStatus == ADDecisionConfirmed {
				add(b)
				continue
			}
		}
		add(p)
	}
	return out
}

// adProtectConfirmed 合并一个块：patch 覆盖 base，但已确认对象受保护。
//
// key 用 ID（追溯边用四元组拼的字符串）。保护规则见 MergeADDesignStage。
func adProtectConfirmed[T any](base, patch []T, key func(T) string, meta func(*T) *ADMeta) []T {
	if patch == nil {
		return base
	}
	confirmed := map[string]T{}
	for _, b := range base {
		if m := meta(&b); m != nil && m.DecisionStatus == ADDecisionConfirmed {
			confirmed[key(b)] = b
		}
	}
	out := make([]T, 0, len(patch)+len(confirmed))
	for _, p := range patch {
		k := key(p)
		if b, ok := confirmed[k]; ok {
			// 已确认对象不让模型改：保留 base 那一条。
			out = append(out, b)
			delete(confirmed, k)
			continue
		}
		out = append(out, p)
	}
	// base 里有、patch 里没写的已确认对象补回去：删除已确认对象同样需要人工动作。
	missing := make([]string, 0, len(confirmed))
	for k := range confirmed {
		missing = append(missing, k)
	}
	sort.Strings(missing)
	for _, k := range missing {
		out = append(out, confirmed[k])
	}
	return out
}

// adIsLockedBRDPBC 判断一个 PBC 是否来自 BRD「PBC 边界」章节的既定锁定条目（#IL5685）。
// 仅当来源标 source_fact 且带有真实 BRD 起始行号时才视为锁定，避免把普通 BRD 阶段 B 自由推导的 PBC 误当锁定。
func adIsLockedBRDPBC(p ADPBC) bool {
	return p.Provenance == ADProvenanceSourceFact && p.Source != nil && p.Source.LineStart > 0
}

// adEnforceLockedPBCs 在阶段 B 合并 pbcs 时保持 BRD 锁定的 PBC 身份与数量：
//   - 若 base 中没有锁定 PBC，原样返回 merged；
//   - 若 base 中有锁定 PBC：允许阶段 B 补全 contextId / boundary / dependsOnPbcIds / responsibility，
//     但保留锁定 PBC 的 ID、名称、source_fact 标记与原文来源；
//   - 若阶段 B 删掉了某个锁定 PBC，自动补回（缺 contextId 将在阶段 B 校验闸触发阻断）；
//   - 若阶段 B 新增了既定清单之外的 PBC，剥离其 source_fact/source，使其在 adValidateStageB 触发 PBC_BOUNDARY_VIOLATION。
func adEnforceLockedPBCs(base, merged []ADPBC) []ADPBC {
	locked := make([]ADPBC, 0, len(base))
	byID := map[string]ADPBC{}
	byName := map[string]ADPBC{}
	for _, b := range base {
		if !adIsLockedBRDPBC(b) {
			continue
		}
		locked = append(locked, b)
		if id := strings.TrimSpace(b.ID); id != "" {
			byID[id] = b
		}
		if name := strings.ToLower(strings.TrimSpace(b.Name)); name != "" {
			byName[name] = b
		}
	}
	if len(locked) == 0 {
		return merged
	}
	matched := map[string]bool{}
	out := make([]ADPBC, 0, len(merged)+len(locked))
	for _, p := range merged {
		lp, ok := byID[strings.TrimSpace(p.ID)]
		if !ok {
			if cand, found := byName[strings.ToLower(strings.TrimSpace(p.Name))]; found && !matched[cand.ID] {
				lp, ok = cand, true
			}
		}
		if ok && !matched[lp.ID] {
			matched[lp.ID] = true
			p.ID = lp.ID
			p.Name = lp.Name
			p.Provenance = ADProvenanceSourceFact
			p.Source = lp.Source
			if strings.TrimSpace(p.Responsibility) == "" {
				p.Responsibility = lp.Responsibility
			}
			if strings.TrimSpace(p.Boundary) == "" {
				p.Boundary = lp.Boundary
			}
			out = append(out, p)
			continue
		}
		// 清单之外的新增 PBC：剥离伪造的来源定位，交由阶段 B 校验闸阻断。
		p.Source = nil
		if p.Provenance == ADProvenanceSourceFact {
			p.Provenance = ADProvenanceDerived
		}
		out = append(out, p)
	}
	for _, lp := range locked {
		if !matched[lp.ID] {
			out = append(out, lp)
		}
	}
	return out
}

// ADDesignCorrectionTargets 从一组诊断里提取「这一轮只允许改哪些对象」。
//
// 目标 ID 优先取诊断的 Refs（校验器已把对象 ID 放进去）；没有 Refs 时按路径
// 找到对象本身。两者都取不到的对象（例如 schemaVersion）不进入目标列表——
// 修正请求不能变成「整份重写」。
func ADDesignCorrectionTargets(c ADContract, issues []DesignIssue) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, is := range issues {
		for _, r := range is.Refs {
			add(r)
		}
		// 始终按诊断路径定位实际出错对象及其顶层归属对象（例如 aggregates[12].commands[0]
		// 的 REF_TARGET_MISSING 在 Refs 里只带了不存在的 RUL-032，不补路径对象会导致修正
		// 请求的 targets/objects 丢失真正需要修改的聚合，#IL53N2）。
		add(ADObjectIDAtPath(c, is.Path))
		add(adTopLevelObjectIDAtPath(c, is.Path))
	}
	sort.Strings(out)
	return out
}

// ADObjectIDAtPath 按诊断路径找到对象的稳定 ID；找不到返回空串。
//
// 只覆盖校验器实际会产出的路径形状（顶层块 + 下标，聚合下再嵌一层）。找不到时
// 返回空串而不是编一个：目标列表里出现不存在的对象，修正请求就失去意义。
func ADObjectIDAtPath(c ADContract, path string) string {
	block, rest, ok := cutPathBlock(path)
	if !ok {
		return ""
	}
	idx, sub, hasSub := cutPathIndex(rest)
	pick := func(n int) bool { return idx >= 0 && idx < n }
	switch block {
	case "requirements":
		if pick(len(c.Requirements)) {
			return c.Requirements[idx].ID
		}
	case "actors":
		if pick(len(c.Actors)) {
			return c.Actors[idx].ID
		}
	case "scenarios":
		if pick(len(c.Scenarios)) {
			return c.Scenarios[idx].ID
		}
	case "businessRules":
		if pick(len(c.BusinessRules)) {
			return c.BusinessRules[idx].ID
		}
	case "openQuestions":
		if pick(len(c.OpenQuestions)) {
			return c.OpenQuestions[idx].ID
		}
	case "domains":
		if pick(len(c.Domains)) {
			return c.Domains[idx].ID
		}
	case "subdomains":
		if pick(len(c.Subdomains)) {
			return c.Subdomains[idx].ID
		}
	case "boundedContexts":
		if pick(len(c.BoundedContexts)) {
			return c.BoundedContexts[idx].ID
		}
	case "contextMappings":
		if pick(len(c.ContextMappings)) {
			return c.ContextMappings[idx].ID
		}
	case "pbcs":
		if pick(len(c.PBCs)) {
			return c.PBCs[idx].ID
		}
	case "concepts":
		if pick(len(c.Concepts)) {
			return c.Concepts[idx].ID
		}
	case "conceptRelations":
		if pick(len(c.ConceptRelations)) {
			return c.ConceptRelations[idx].ID
		}
	case "aggregates":
		if !pick(len(c.Aggregates)) {
			return ""
		}
		a := c.Aggregates[idx]
		if !hasSub {
			return a.ID
		}
		return adAggregateChildID(a, sub)
	case "valueObjects":
		if pick(len(c.ValueObjects)) {
			return c.ValueObjects[idx].ID
		}
	case "domainServices":
		if pick(len(c.DomainServices)) {
			return c.DomainServices[idx].ID
		}
	case "commands":
		if pick(len(c.Commands)) {
			return c.Commands[idx].ID
		}
	case "invariants":
		if pick(len(c.Invariants)) {
			return c.Invariants[idx].ID
		}
	case "stateTransitions":
		if pick(len(c.StateTransitions)) {
			return c.StateTransitions[idx].ID
		}
	case "domainEvents":
		if pick(len(c.DomainEvents)) {
			return c.DomainEvents[idx].ID
		}
	case "components":
		if pick(len(c.Components)) {
			return c.Components[idx].ID
		}
	case "datastores":
		if pick(len(c.Datastores)) {
			return c.Datastores[idx].ID
		}
	case "middleware":
		if pick(len(c.Middleware)) {
			return c.Middleware[idx].ID
		}
	case "deployments":
		if pick(len(c.Deployments)) {
			return c.Deployments[idx].ID
		}
	case "apis":
		if pick(len(c.APIs)) {
			return c.APIs[idx].ID
		}
	case "events":
		if pick(len(c.Events)) {
			return c.Events[idx].ID
		}
	case "apiSpecs":
		if pick(len(c.APISpecs)) {
			return c.APISpecs[idx].ID
		}
	case "eventSpecs":
		if pick(len(c.EventSpecs)) {
			return c.EventSpecs[idx].ID
		}
	case "tables":
		if !pick(len(c.Tables)) {
			return ""
		}
		t := c.Tables[idx]
		if !hasSub {
			return t.ID
		}
		return adTableChildID(t, sub)
	case "indexes":
		if pick(len(c.Indexes)) {
			return c.Indexes[idx].ID
		}
	case "constraints":
		if pick(len(c.Constraints)) {
			return c.Constraints[idx].ID
		}
	case "migrations":
		if pick(len(c.Migrations)) {
			return c.Migrations[idx].ID
		}
	case "systemSequences":
		if !pick(len(c.SystemSequences)) {
			return ""
		}
		x := c.SystemSequences[idx]
		if !hasSub {
			return x.ID
		}
		return adMessageChildID(x.Messages, sub)
	case "pbcSequences":
		if !pick(len(c.PBCSequences)) {
			return ""
		}
		x := c.PBCSequences[idx]
		if !hasSub {
			return x.ID
		}
		return adMessageChildID(x.Messages, sub)
	case "useCases":
		if pick(len(c.UseCases)) {
			return c.UseCases[idx].ID
		}
	case "activityFlows":
		if pick(len(c.ActivityFlows)) {
			return c.ActivityFlows[idx].ID
		}
	case "acceptanceScenarios":
		if pick(len(c.AcceptanceScenarios)) {
			return c.AcceptanceScenarios[idx].ID
		}
	case "decisions":
		if !pick(len(c.Decisions)) {
			return ""
		}
		d := c.Decisions[idx]
		if !hasSub {
			return d.ID
		}
		return adDecisionChildID(d, sub)
	}
	return ""
}

// adDecisionChildID 解析决策下的子对象路径（options[0]）。空子路径返回决策自身 ID。
func adDecisionChildID(d ADDecision, sub string) string {
	if strings.TrimSpace(sub) == "" {
		return d.ID
	}
	block, rest, ok := cutPathBlock(sub)
	if !ok || block != "options" {
		return ""
	}
	idx, _, _ := cutPathIndex(rest)
	if idx >= 0 && idx < len(d.Options) {
		return d.Options[idx].ID
	}
	return ""
}

// adTopLevelObjectIDAtPath 从嵌套路径（如 aggregates[2].commands[0].ruleIds[0]）
// 提取顶层对象 ID（如 AGG-003），使 ADDesignCorrectionPayload 能把完整父对象带给修正轮。
func adTopLevelObjectIDAtPath(c ADContract, path string) string {
	block, rest, ok := cutPathBlock(path)
	if !ok {
		return ""
	}
	idx, sub, hasSub := cutPathIndex(rest)
	if !hasSub || sub == "" || idx < 0 {
		return ""
	}
	return ADObjectIDAtPath(c, fmt.Sprintf("%s[%d]", block, idx))
}

// cutPathBlock 把 "aggregates[0].commands[1]" 拆成块名与剩余部分。
func cutPathBlock(path string) (block, rest string, ok bool) {
	path = strings.TrimSpace(path)
	i := strings.IndexByte(path, '[')
	if i <= 0 {
		return "", "", false
	}
	return path[:i], path[i:], true
}

// cutPathIndex 从 "[2]" 或 "[2].commands[1]" 里取下标记与剩余部分。
func cutPathIndex(rest string) (idx int, sub string, ok bool) {
	if !strings.HasPrefix(rest, "[") {
		return -1, "", false
	}
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return -1, "", false
	}
	n, err := strconv.Atoi(rest[1:end])
	if err != nil || n < 0 {
		return -1, "", false
	}
	sub = strings.TrimPrefix(rest[end+1:], ".")
	return n, sub, true
}

// adAggregateChildID 解析聚合下的子对象路径（entities[1] / commands[0] 等）。
func adAggregateChildID(a ADAggregate, sub string) string {
	if sub == "" {
		return a.ID
	}
	block, rest, ok := cutPathBlock(sub)
	if !ok {
		return ""
	}
	idx, _, _ := cutPathIndex(rest)
	pick := func(n int) bool { return idx >= 0 && idx < n }
	switch block {
	case "entities":
		if pick(len(a.Entities)) {
			return a.Entities[idx].ID
		}
	case "valueObjects":
		if pick(len(a.ValueObjects)) {
			return a.ValueObjects[idx].ID
		}
	case "commands":
		if pick(len(a.Commands)) {
			return a.Commands[idx].ID
		}
	case "invariants":
		if pick(len(a.Invariants)) {
			return a.Invariants[idx].ID
		}
	case "stateMachine":
		if pick(len(a.StateMachine)) {
			return a.StateMachine[idx].ID
		}
	case "domainServices":
		if pick(len(a.DomainServices)) {
			return a.DomainServices[idx].ID
		}
	case "domainEvents":
		if pick(len(a.DomainEvents)) {
			return a.DomainEvents[idx].ID
		}
	}
	return ""
}

// adTableChildID 解析表下的列/索引/约束路径。
func adTableChildID(t ADTable, sub string) string {
	block, rest, ok := cutPathBlock(sub)
	if !ok {
		return ""
	}
	idx, _, _ := cutPathIndex(rest)
	pick := func(n int) bool { return idx >= 0 && idx < n }
	switch block {
	case "columns":
		if pick(len(t.Columns)) {
			return t.Columns[idx].ID
		}
	case "indexes":
		if pick(len(t.Indexes)) {
			return t.Indexes[idx].ID
		}
	case "constraints":
		if pick(len(t.Constraints)) {
			return t.Constraints[idx].ID
		}
	}
	return ""
}

// adMessageChildID 解析时序消息路径。
func adMessageChildID(msgs []ADSequenceMessage, sub string) string {
	block, rest, ok := cutPathBlock(sub)
	if !ok || block != "messages" {
		return ""
	}
	idx, _, _ := cutPathIndex(rest)
	if idx >= 0 && idx < len(msgs) {
		return msgs[idx].ID
	}
	return ""
}

// ADDesignCorrectionPayload 把「允许改的对象」摘出来，作为修正请求的正文。
//
// 这里返回的是 JSON：调用方把它放进模型请求，模型只看得到这些对象与诊断，
// 看不到整份设计。取不到对象时返回 nil，由调用方如实标注「目标已在快照里不存在」。
func ADDesignCorrectionPayload(c ADContract, targetIDs []string) json.RawMessage {
	if len(targetIDs) == 0 {
		return nil
	}
	want := map[string]bool{}
	for _, id := range targetIDs {
		want[strings.TrimSpace(id)] = true
	}
	blocks := ADDesignBlocksOf(c)
	picked := ADContract{
		Components:          adPickByID(c.Components, want, func(x ADComponent) string { return x.ID }),
		APIs:                adPickByID(c.APIs, want, func(x ADAPI) string { return x.ID }),
		Events:              adPickByID(c.Events, want, func(x ADEvent) string { return x.ID }),
		Requirements:        adPickByID(blocks.Requirements, want, func(x ADRequirement) string { return x.ID }),
		Actors:              adPickByID(blocks.Actors, want, func(x ADActor) string { return x.ID }),
		Scenarios:           adPickByID(blocks.Scenarios, want, func(x ADScenario) string { return x.ID }),
		BusinessRules:       adPickByID(blocks.BusinessRules, want, func(x ADBusinessRule) string { return x.ID }),
		OpenQuestions:       adPickByID(blocks.OpenQuestions, want, func(x ADOpenQuestion) string { return x.ID }),
		Domains:             adPickByID(blocks.Domains, want, func(x ADDomain) string { return x.ID }),
		Subdomains:          adPickByID(blocks.Subdomains, want, func(x ADSubdomain) string { return x.ID }),
		BoundedContexts:     adPickByID(blocks.BoundedContexts, want, func(x ADBoundedContext) string { return x.ID }),
		ContextMappings:     adPickByID(blocks.ContextMappings, want, func(x ADContextMapping) string { return x.ID }),
		PBCs:                adPickByID(blocks.PBCs, want, func(x ADPBC) string { return x.ID }),
		Concepts:            adPickByID(blocks.Concepts, want, func(x ADConcept) string { return x.ID }),
		ConceptRelations:    adPickByID(blocks.ConceptRelations, want, func(x ADConceptRelation) string { return x.ID }),
		Aggregates:          adPickByID(blocks.Aggregates, want, func(x ADAggregate) string { return x.ID }),
		ValueObjects:        adPickByID(blocks.ValueObjects, want, func(x ADValueObject) string { return x.ID }),
		DomainServices:      adPickByID(blocks.DomainServices, want, func(x ADDomainService) string { return x.ID }),
		Commands:            adPickByID(blocks.Commands, want, func(x ADCommand) string { return x.ID }),
		Invariants:          adPickByID(blocks.Invariants, want, func(x ADInvariant) string { return x.ID }),
		StateTransitions:    adPickByID(blocks.StateTransitions, want, func(x ADStateTransition) string { return x.ID }),
		DomainEvents:        adPickByID(blocks.DomainEvents, want, func(x ADDomainEvent) string { return x.ID }),
		Datastores:          adPickByID(blocks.Datastores, want, func(x ADDatastore) string { return x.ID }),
		Middleware:          adPickByID(blocks.Middleware, want, func(x ADMiddleware) string { return x.ID }),
		Deployments:         adPickByID(blocks.Deployments, want, func(x ADDeployment) string { return x.ID }),
		APISpecs:            adPickByID(blocks.APISpecs, want, func(x ADAPISpec) string { return x.ID }),
		EventSpecs:          adPickByID(blocks.EventSpecs, want, func(x ADEventSpec) string { return x.ID }),
		Tables:              adPickByID(blocks.Tables, want, func(x ADTable) string { return x.ID }),
		Indexes:             adPickByID(blocks.Indexes, want, func(x ADIndex) string { return x.ID }),
		Constraints:         adPickByID(blocks.Constraints, want, func(x ADConstraint) string { return x.ID }),
		Migrations:          adPickByID(blocks.Migrations, want, func(x ADMigration) string { return x.ID }),
		SystemSequences:     adPickByID(blocks.SystemSequences, want, func(x ADSystemSequence) string { return x.ID }),
		PBCSequences:        adPickByID(blocks.PBCSequences, want, func(x ADPBCSequence) string { return x.ID }),
		UseCases:            adPickByID(blocks.UseCases, want, func(x ADUseCase) string { return x.ID }),
		ActivityFlows:       adPickByID(blocks.ActivityFlows, want, func(x ADActivityFlow) string { return x.ID }),
		AcceptanceScenarios: adPickByID(blocks.AcceptanceScenarios, want, func(x ADAcceptanceScenario) string { return x.ID }),
		Decisions:           adPickByID(blocks.Decisions, want, func(x ADDecision) string { return x.ID }),
	}
	out, err := json.Marshal(picked)
	if err != nil {
		return nil
	}
	return out
}

func adPickByID[T any](in []T, want map[string]bool, key func(T) string) []T {
	var out []T
	for _, x := range in {
		if want[key(x)] {
			out = append(out, x)
		}
	}
	return out
}

// SortIssuesForRequest 把诊断按稳定顺序排好，供修正请求正文使用。
func SortIssuesForRequest(issues []DesignIssue) []DesignIssue {
	return sortDesignIssues(issues)
}

// adIsClientActorName 判断参与者名称是否明确表示用户交互端（工作台/门户/App/小程序等，属于南北向）。
func adIsClientActorName(name string) bool {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return false
	}
	for _, kw := range []string{
		"端", "工作台", "门户", "小程序", "app", "大屏", "客户端", "浏览器",
		"h5", "web", "portal", "workbench", "console", "控制台", "前端", "移动", "pc",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// adIsBackendIntegrationActor 判断参与者是否为外部后端集成系统（如 SAP/ERP/主数据系统/边缘网关等），
// 这类系统与 PBC 之间的同步/上报/回调属于东西向，而非端到服务的南北向（#IL58CT）。
func adIsBackendIntegrationActor(actor ADActor, api ADAPI) bool {
	if adIsClientActorName(actor.Name) {
		return false
	}
	an := strings.ToLower(strings.TrimSpace(actor.Name))
	for _, kw := range []string{
		"主数据", "sap", "erp", "oa", "crm", "mes", "wms", "hr",
		"财务系统", "支付系统", "税控", "网关", "iot", "物联平台",
		"中台", "数据仓库", "第三方", "外部系统", "推送服务", "短信平台",
		"消息平台", "scada", "plc", "bms", "bim",
	} {
		if strings.Contains(an, kw) {
			return true
		}
	}
	if strings.EqualFold(strings.TrimSpace(actor.Kind), "system") {
		ap := strings.ToLower(strings.TrimSpace(api.Name + " " + api.Path))
		for _, kw := range []string{
			"同步", "/sync", "回调", "webhook", "callback", "上报", "telemetry", "推送", "拉取", "主数据",
		} {
			if strings.Contains(ap, kw) {
				return true
			}
		}
	}
	return false
}

// adIsClientOrHumanActor 判断参与者是否为明确的用户端或人工角色（属于南北向调用方）。
func adIsClientOrHumanActor(actor ADActor) bool {
	if adIsClientActorName(actor.Name) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(actor.Kind), "person")
}
