package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 稳定 ID 规则（Gitee #IL48ZS T1）。
//
// ID 只由「类型前缀 + 序号」构成，序号来自对象在契约里的位置，不用随机数、
// 不用时间戳、不用名字哈希：同一份输入重跑必须得到同一组 ID，否则账本每次
// 重放都会产出一条「新事实」。
//
// 为什么序号按位置而不是按名字排序后编：位置是契约自己的顺序（人写 AD 时的
// 顺序），改名不该改变它指向的对象；按名字排序会在改名时把后续 ID 全挪一遍，
// 追溯链接就全断了。
//
// 这一处同时提供两种能力：
//   - AssignADStableIDs：给缺 ID 的对象补 ID（只补缺的，不覆盖已有）；
//   - ValidateADStableIDs：判缺 ID、重复 ID、悬空引用。

// AD 设计对象的类型前缀。新增一类对象就在这张表里加一行，
// 前缀必须是「大写字母，最多 6 个」，它在 ID 里以 REQ-001 的形式出现。
const (
	ADPrefixRequirement        = "REQ"
	ADPrefixActor              = "ACT"
	ADPrefixScenario           = "SCN"
	ADPrefixBusinessRule       = "RUL"
	ADPrefixOpenQuestion       = "OQ"
	ADPrefixDomain             = "DOM"
	ADPrefixSubdomain          = "SUB"
	ADPrefixBoundedContext     = "CTX"
	ADPrefixContextMapping     = "MAP"
	ADPrefixPBC                = "PBC"
	ADPrefixConcept            = "CON"
	ADPrefixConceptRelation    = "CREL"
	ADPrefixAggregate          = "AGG"
	ADPrefixValueObject        = "VO"
	ADPrefixDomainService      = "DSV"
	ADPrefixCommand            = "CMD"
	ADPrefixInvariant          = "INV"
	ADPrefixStateTransition    = "ST"
	ADPrefixDomainEvent        = "DEV"
	ADPrefixDatastore          = "DST"
	ADPrefixMiddleware         = "MW"
	ADPrefixDeployment         = "DEP"
	ADPrefixAPI                = "API"
	ADPrefixEvent              = "EVT"
	ADPrefixTable              = "TBL"
	ADPrefixColumn             = "COL"
	ADPrefixIndex              = "IDX"
	ADPrefixConstraint         = "CONS"
	ADPrefixMigration          = "MIG"
	ADPrefixSystemSequence     = "SSEQ"
	ADPrefixPBCSequence        = "PSEQ"
	ADPrefixUseCase            = "UC"
	ADPrefixActivityFlow       = "AF"
	ADPrefixAcceptanceScenario = "AT"
	ADPrefixComponent          = "CMP"
	ADPrefixEntity             = "ENT"
	ADPrefixAPISpec            = "ASPC"
	ADPrefixEventSpec          = "ESPC"
	ADPrefixSeqMessage         = "MSG"
	// ADPrefixDecision 是设计决策记录的稳定 ID 前缀（Gitee #IL48ZS T10）。
	ADPrefixDecision = "ADR"
)

// adIDWidth 是序号的最小位数：新生成的 ID 用三位（够一个单元的设计模型，
// 不到一千个同类对象）。读取时允许两位及以上（REQ-001 与 ACT-01 都合法），
// 因为 issue 里的示例既有三位也有两位，收紧会把已写下的 ID 判成非法。
const adIDWidth = 3

// adIDMinDigits 是校验时允许的最少序号位数。
const adIDMinDigits = 2

var adIDPrefixRe = regexp.MustCompile(`^[A-Z]{2,6}$`)

// ADStableID 按「前缀 + 三位序号」生成一个 ID。序号从 1 开始。
//
// 这是生成 ID 的唯一入口：任何地方自己拼字符串都会绕过格式校验。
func ADStableID(prefix string, seq int) string {
	if seq < 1 {
		seq = 1
	}
	return fmt.Sprintf("%s-%0*d", prefix, adIDWidth, seq)
}

// ADIDPrefixValid 判断前缀是否符合 ID 规则（大写字母 2-6 个）。
func ADIDPrefixValid(prefix string) bool { return adIDPrefixRe.MatchString(prefix) }

// ADIDWellFormed 判断一个 ID 是否符合「前缀-序号」格式。
//
// 序号至少两位：一位序号（PBC-1）和带名字的 ID（PBC-fee）都不认，
// 因为它们无法保证「同一类型内的序号」与「顺序」对得上。
func ADIDWellFormed(id string) bool {
	prefix, seq, ok := strings.Cut(strings.TrimSpace(id), "-")
	if !ok || !ADIDPrefixValid(prefix) {
		return false
	}
	if len(seq) < adIDMinDigits {
		return false
	}
	for _, r := range seq {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// AssignADStableIDs 给设计模型里缺 ID 的对象补上稳定 ID，返回补了多少个。
//
// 只补空 ID：已有的 ID 一律不动（人可能引用过它）。补的顺序就是切片顺序，
// 因此同一份输入重跑得到同一组 ID；已有 ID 不参与序号计算，避免「删掉一个
// 中间对象导致后面全部重编号」。
func AssignADStableIDs(c *ADContract) int {
	if c == nil {
		return 0
	}
	assigned := 0
	taken := ADIDSet(*c)
	// fill 只处理空 ID：已有 ID 一律不动（人可能引用过它）。序号从 1 起，
	// 已被占用的号跳过，避免新补的 ID 撞上已有 ID。
	fill := func(prefix string, n int, get func(i int) string, set func(i int, id string)) {
		next := 1
		for i := 0; i < n; i++ {
			if strings.TrimSpace(get(i)) != "" {
				continue
			}
			for taken[ADStableID(prefix, next)] {
				next++
			}
			id := ADStableID(prefix, next)
			taken[id] = true
			next++
			set(i, id)
			assigned++
		}
	}

	fill(ADPrefixRequirement, len(c.Requirements),
		func(i int) string { return c.Requirements[i].ID },
		func(i int, id string) { c.Requirements[i].ID = id })

	fill(ADPrefixActor, len(c.Actors),
		func(i int) string { return c.Actors[i].ID },
		func(i int, id string) { c.Actors[i].ID = id })

	fill(ADPrefixScenario, len(c.Scenarios),
		func(i int) string { return c.Scenarios[i].ID },
		func(i int, id string) { c.Scenarios[i].ID = id })

	fill(ADPrefixBusinessRule, len(c.BusinessRules),
		func(i int) string { return c.BusinessRules[i].ID },
		func(i int, id string) { c.BusinessRules[i].ID = id })

	fill(ADPrefixOpenQuestion, len(c.OpenQuestions),
		func(i int) string { return c.OpenQuestions[i].ID },
		func(i int, id string) { c.OpenQuestions[i].ID = id })

	fill(ADPrefixDomain, len(c.Domains),
		func(i int) string { return c.Domains[i].ID },
		func(i int, id string) { c.Domains[i].ID = id })

	fill(ADPrefixSubdomain, len(c.Subdomains),
		func(i int) string { return c.Subdomains[i].ID },
		func(i int, id string) { c.Subdomains[i].ID = id })

	fill(ADPrefixBoundedContext, len(c.BoundedContexts),
		func(i int) string { return c.BoundedContexts[i].ID },
		func(i int, id string) { c.BoundedContexts[i].ID = id })

	fill(ADPrefixContextMapping, len(c.ContextMappings),
		func(i int) string { return c.ContextMappings[i].ID },
		func(i int, id string) { c.ContextMappings[i].ID = id })

	fill(ADPrefixPBC, len(c.PBCs),
		func(i int) string { return c.PBCs[i].ID },
		func(i int, id string) { c.PBCs[i].ID = id })

	fill(ADPrefixConcept, len(c.Concepts),
		func(i int) string { return c.Concepts[i].ID },
		func(i int, id string) { c.Concepts[i].ID = id })

	fill(ADPrefixConceptRelation, len(c.ConceptRelations),
		func(i int) string { return c.ConceptRelations[i].ID },
		func(i int, id string) { c.ConceptRelations[i].ID = id })

	fill(ADPrefixAggregate, len(c.Aggregates),
		func(i int) string { return c.Aggregates[i].ID },
		func(i int, id string) { c.Aggregates[i].ID = id })

	fill(ADPrefixDatastore, len(c.Datastores),
		func(i int) string { return c.Datastores[i].ID },
		func(i int, id string) { c.Datastores[i].ID = id })

	fill(ADPrefixMiddleware, len(c.Middleware),
		func(i int) string { return c.Middleware[i].ID },
		func(i int, id string) { c.Middleware[i].ID = id })

	fill(ADPrefixDeployment, len(c.Deployments),
		func(i int) string { return c.Deployments[i].ID },
		func(i int, id string) { c.Deployments[i].ID = id })

	fill(ADPrefixAPI, len(c.APIs),
		func(i int) string { return c.APIs[i].ID },
		func(i int, id string) { c.APIs[i].ID = id })

	fill(ADPrefixEvent, len(c.Events),
		func(i int) string { return c.Events[i].ID },
		func(i int, id string) { c.Events[i].ID = id })

	fill(ADPrefixTable, len(c.Tables),
		func(i int) string { return c.Tables[i].ID },
		func(i int, id string) { c.Tables[i].ID = id })

	fill(ADPrefixIndex, len(c.Indexes),
		func(i int) string { return c.Indexes[i].ID },
		func(i int, id string) { c.Indexes[i].ID = id })

	fill(ADPrefixConstraint, len(c.Constraints),
		func(i int) string { return c.Constraints[i].ID },
		func(i int, id string) { c.Constraints[i].ID = id })

	fill(ADPrefixMigration, len(c.Migrations),
		func(i int) string { return c.Migrations[i].ID },
		func(i int, id string) { c.Migrations[i].ID = id })

	fill(ADPrefixSystemSequence, len(c.SystemSequences),
		func(i int) string { return c.SystemSequences[i].ID },
		func(i int, id string) { c.SystemSequences[i].ID = id })

	fill(ADPrefixPBCSequence, len(c.PBCSequences),
		func(i int) string { return c.PBCSequences[i].ID },
		func(i int, id string) { c.PBCSequences[i].ID = id })

	fill(ADPrefixUseCase, len(c.UseCases),
		func(i int) string { return c.UseCases[i].ID },
		func(i int, id string) { c.UseCases[i].ID = id })

	fill(ADPrefixActivityFlow, len(c.ActivityFlows),
		func(i int) string { return c.ActivityFlows[i].ID },
		func(i int, id string) { c.ActivityFlows[i].ID = id })

	fill(ADPrefixAcceptanceScenario, len(c.AcceptanceScenarios),
		func(i int) string { return c.AcceptanceScenarios[i].ID },
		func(i int, id string) { c.AcceptanceScenarios[i].ID = id })

	fill(ADPrefixComponent, len(c.Components),
		func(i int) string { return c.Components[i].ID },
		func(i int, id string) { c.Components[i].ID = id })

	// 决策记录（T10）：序号按在 decisions 块里的顺序，与其它对象同一条规则。
	fill(ADPrefixDecision, len(c.Decisions),
		func(i int) string { return c.Decisions[i].ID },
		func(i int, id string) { c.Decisions[i].ID = id })

	// 数据模型实体（v1 五块里的 entities）与聚合内的成员：
	// 它们在 v2 里要能被追溯链接引用，所以也补 ID。序号按块内顺序。
	fill(ADPrefixEntity, len(c.Entities),
		func(i int) string { return c.Entities[i].ID },
		func(i int, id string) { c.Entities[i].ID = id })

	for i := range c.Aggregates {
		a := &c.Aggregates[i]
		fill(ADPrefixEntity, len(a.Entities),
			func(j int) string { return a.Entities[j].ID },
			func(j int, id string) { a.Entities[j].ID = id })
		fill(ADPrefixValueObject, len(a.ValueObjects),
			func(j int) string { return a.ValueObjects[j].ID },
			func(j int, id string) { a.ValueObjects[j].ID = id })
		fill(ADPrefixCommand, len(a.Commands),
			func(j int) string { return a.Commands[j].ID },
			func(j int, id string) { a.Commands[j].ID = id })
		fill(ADPrefixInvariant, len(a.Invariants),
			func(j int) string { return a.Invariants[j].ID },
			func(j int, id string) { a.Invariants[j].ID = id })
		fill(ADPrefixStateTransition, len(a.StateMachine),
			func(j int) string { return a.StateMachine[j].ID },
			func(j int, id string) { a.StateMachine[j].ID = id })
		fill(ADPrefixDomainService, len(a.DomainServices),
			func(j int) string { return a.DomainServices[j].ID },
			func(j int, id string) { a.DomainServices[j].ID = id })
		fill(ADPrefixDomainEvent, len(a.DomainEvents),
			func(j int) string { return a.DomainEvents[j].ID },
			func(j int, id string) { a.DomainEvents[j].ID = id })
	}

	fill(ADPrefixValueObject, len(c.ValueObjects),
		func(i int) string { return c.ValueObjects[i].ID },
		func(i int, id string) { c.ValueObjects[i].ID = id })
	fill(ADPrefixDomainService, len(c.DomainServices),
		func(i int) string { return c.DomainServices[i].ID },
		func(i int, id string) { c.DomainServices[i].ID = id })
	fill(ADPrefixCommand, len(c.Commands),
		func(i int) string { return c.Commands[i].ID },
		func(i int, id string) { c.Commands[i].ID = id })
	fill(ADPrefixInvariant, len(c.Invariants),
		func(i int) string { return c.Invariants[i].ID },
		func(i int, id string) { c.Invariants[i].ID = id })
	fill(ADPrefixStateTransition, len(c.StateTransitions),
		func(i int) string { return c.StateTransitions[i].ID },
		func(i int, id string) { c.StateTransitions[i].ID = id })
	fill(ADPrefixDomainEvent, len(c.DomainEvents),
		func(i int) string { return c.DomainEvents[i].ID },
		func(i int, id string) { c.DomainEvents[i].ID = id })

	fill(ADPrefixAPISpec, len(c.APISpecs),
		func(i int) string { return c.APISpecs[i].ID },
		func(i int, id string) { c.APISpecs[i].ID = id })
	fill(ADPrefixEventSpec, len(c.EventSpecs),
		func(i int) string { return c.EventSpecs[i].ID },
		func(i int, id string) { c.EventSpecs[i].ID = id })

	for i := range c.Tables {
		t := &c.Tables[i]
		fill(ADPrefixColumn, len(t.Columns),
			func(j int) string { return t.Columns[j].ID },
			func(j int, id string) { t.Columns[j].ID = id })
		fill(ADPrefixIndex, len(t.Indexes),
			func(j int) string { return t.Indexes[j].ID },
			func(j int, id string) { t.Indexes[j].ID = id })
		fill(ADPrefixConstraint, len(t.Constraints),
			func(j int) string { return t.Constraints[j].ID },
			func(j int, id string) { t.Constraints[j].ID = id })
	}

	for i := range c.SystemSequences {
		s := &c.SystemSequences[i]
		fill(ADPrefixSeqMessage, len(s.Messages),
			func(j int) string { return s.Messages[j].ID },
			func(j int, id string) { s.Messages[j].ID = id })
	}
	for i := range c.PBCSequences {
		s := &c.PBCSequences[i]
		fill(ADPrefixSeqMessage, len(s.Messages),
			func(j int) string { return s.Messages[j].ID },
			func(j int, id string) { s.Messages[j].ID = id })
	}

	return assigned
}

// ADIndexID 是一份契约里所有对象的 ID（按出现顺序，不去重），供查重使用。
func ADIndexID(c ADContract) []string { return adAllIDs(&c) }

func adAllIDs(c *ADContract) []string {
	if c == nil {
		return nil
	}
	out := make([]string, 0, 64)
	push := func(ids ...string) {
		for _, id := range ids {
			if strings.TrimSpace(id) != "" {
				out = append(out, strings.TrimSpace(id))
			}
		}
	}
	for _, x := range c.Requirements {
		push(x.ID)
	}
	for _, x := range c.Actors {
		push(x.ID)
	}
	for _, x := range c.Scenarios {
		push(x.ID)
	}
	for _, x := range c.BusinessRules {
		push(x.ID)
	}
	for _, x := range c.OpenQuestions {
		push(x.ID)
	}
	for _, x := range c.Domains {
		push(x.ID)
	}
	for _, x := range c.Subdomains {
		push(x.ID)
	}
	for _, x := range c.BoundedContexts {
		push(x.ID)
	}
	for _, x := range c.ContextMappings {
		push(x.ID)
	}
	for _, x := range c.PBCs {
		push(x.ID)
	}
	for _, x := range c.Concepts {
		push(x.ID)
	}
	for _, x := range c.ConceptRelations {
		push(x.ID)
	}
	for _, a := range c.Aggregates {
		push(a.ID)
		for _, x := range a.Entities {
			push(x.ID)
		}
		for _, x := range a.ValueObjects {
			push(x.ID)
		}
		for _, x := range a.Commands {
			push(x.ID)
		}
		for _, x := range a.Invariants {
			push(x.ID)
		}
		for _, x := range a.StateMachine {
			push(x.ID)
		}
		for _, x := range a.DomainServices {
			push(x.ID)
		}
		for _, x := range a.DomainEvents {
			push(x.ID)
		}
	}
	for _, x := range c.ValueObjects {
		push(x.ID)
	}
	for _, x := range c.DomainServices {
		push(x.ID)
	}
	for _, x := range c.Commands {
		push(x.ID)
	}
	for _, x := range c.Invariants {
		push(x.ID)
	}
	for _, x := range c.StateTransitions {
		push(x.ID)
	}
	for _, x := range c.DomainEvents {
		push(x.ID)
	}
	for _, x := range c.Datastores {
		push(x.ID)
	}
	for _, x := range c.Middleware {
		push(x.ID)
	}
	for _, x := range c.Deployments {
		push(x.ID)
	}
	for _, x := range c.Components {
		push(x.ID)
	}
	for _, x := range c.APIs {
		push(x.ID)
	}
	for _, x := range c.APISpecs {
		push(x.ID)
	}
	for _, x := range c.Events {
		push(x.ID)
	}
	for _, x := range c.EventSpecs {
		push(x.ID)
	}
	for _, x := range c.Tables {
		push(x.ID)
		for _, col := range x.Columns {
			push(col.ID)
		}
		for _, idx := range x.Indexes {
			push(idx.ID)
		}
		for _, cons := range x.Constraints {
			push(cons.ID)
		}
	}
	for _, x := range c.Indexes {
		push(x.ID)
	}
	for _, x := range c.Constraints {
		push(x.ID)
	}
	for _, x := range c.Migrations {
		push(x.ID)
	}
	for _, x := range c.SystemSequences {
		push(x.ID)
		for _, m := range x.Messages {
			push(m.ID)
		}
	}
	for _, x := range c.PBCSequences {
		push(x.ID)
		for _, m := range x.Messages {
			push(m.ID)
		}
	}
	for _, x := range c.UseCases {
		push(x.ID)
	}
	for _, x := range c.ActivityFlows {
		push(x.ID)
	}
	for _, x := range c.AcceptanceScenarios {
		push(x.ID)
	}
	for _, x := range c.Decisions {
		push(x.ID)
		for _, opt := range x.Options {
			push(opt.ID)
		}
	}
	for _, x := range c.Entities {
		push(x.ID)
	}
	return out
}

// ADIDSet 把一份契约的全部 ID 收成集合，引用解析统一用它。
func ADIDSet(c ADContract) map[string]bool {
	out := map[string]bool{}
	for _, id := range adAllIDs(&c) {
		out[id] = true
	}
	return out
}

// SortedADIDs 返回排序后的 ID 列表：诊断里给 refs 时顺序稳定。
func SortedADIDs(ids map[string]bool) []string {
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
