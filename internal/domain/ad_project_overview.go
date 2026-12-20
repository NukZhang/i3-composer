package domain

import (
	"sort"
	"strings"
)

// 项目级整体 AD（Gitee #IL4HNO）。
//
// 这一层只做一件新事：把项目内每个单元的**既有设计视图**拼成一张系统上下文图。
// 判定仍然只有一份——分组、方向、事件归属来自 ad_design_workbench.go，校验结论来自
// BuildADDesignWorkbenchView 里的 Validation / Coverage，这里不重写任何规则。
//
// 拼装时只做两件必要的整理：
//   - 单元内 PBC 的 ID 只在本单元契约内唯一，跨单元汇总时按「单元 + PBC」加作用域，
//     避免两个单元都写 PBC-001 被画成一个节点；
//   - 没有任何单元结构时，调用方可以传分阶段设计快照（来源标 design_draft），
//     本层照样按同一套视图规则摆开，不伪造缺失的字段。
//
// 缺数据时返回空列表并写清 Available=false / Reason，让页面显示「判不了 / 未登记」。

// ADProjectUnitInput 是一个单元（或系统级设计快照）喂给项目级整体 AD 的输入。
type ADProjectUnitInput struct {
	// Unit 是交付单元 ID；分阶段设计快照没有对应单元时为空。
	Unit     string `json:"unit,omitempty"`
	UnitName string `json:"unitName,omitempty"`
	// View 是该单元的设计视图（BuildADDesignWorkbenchView 的结论）。
	View ADDesignWorkbenchView `json:"view"`
	// Source 取 structure / draft / design_draft：页面据此说清来源与可信度。
	Source string `json:"source"`
	// Version 是来源版本号（AD 版本或设计运行号）。
	Version string `json:"version,omitempty"`
	// Confirmed 表示这份结构已确认；Authorized 表示当前有效授权覆盖这一版。
	Confirmed     bool   `json:"confirmed"`
	Authorized    bool   `json:"authorized"`
	Authority     string `json:"authority,omitempty"`
	AuthorityText string `json:"authorityText,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// ADProjectOverview 是项目级整体 AD 的只读聚合视图。
type ADProjectOverview struct {
	// Available=false 表示这个项目还没有可展示的结构化 AD；Reason 说明原因。
	Available bool               `json:"available"`
	Reason    string             `json:"reason,omitempty"`
	Sources   []ADOverviewSource `json:"sources"`

	PBCs      []ADOverviewPBC `json:"pbcs"`
	Endpoints []string        `json:"endpoints"`
	// EntryEdges 是端 / 外部系统 → PBC 的入口关系（南北向接口的消费方）。
	EntryEdges []ADOverviewEntry `json:"entryEdges"`
	// Dependencies 是 PBC 之间的有向依赖（东西向接口、跨 PBC 事件、显式 dependsOn）。
	Dependencies []ADOverviewDependency `json:"dependencies"`
	// EventFlows 是按主题归并后的跨域事件流向。
	EventFlows []ADOverviewEventFlow `json:"eventFlows"`

	Concepts         []ADOverviewConcept         `json:"concepts"`
	ConceptRelations []ADOverviewConceptRelation `json:"conceptRelations"`
	Sequences        []ADOverviewSequence        `json:"sequences"`
	Checks           []ADOverviewCheck           `json:"checks"`

	Summary ADOverviewSummary `json:"summary"`
}

// ADOverviewSource 说明整体 AD 每一份数据的来源与可信度。
type ADOverviewSource struct {
	Unit          string `json:"unit,omitempty"`
	UnitName      string `json:"unitName,omitempty"`
	Version       string `json:"version,omitempty"`
	Source        string `json:"source"`
	Confirmed     bool   `json:"confirmed"`
	Authorized    bool   `json:"authorized"`
	Authority     string `json:"authority,omitempty"`
	AuthorityText string `json:"authorityText,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// ADOverviewPBC 是一张 PBC 卡片：责任、独立服务组件、自有数据与中间件、计数。
type ADOverviewPBC struct {
	// Key 是跨单元唯一的键（单元 + PBC ID）；页面用它做图节点与下钻。
	Key            string `json:"key"`
	ID             string `json:"id"`
	Unit           string `json:"unit,omitempty"`
	UnitName       string `json:"unitName,omitempty"`
	Name           string `json:"name"`
	Responsibility string `json:"responsibility,omitempty"`
	Boundary       string `json:"boundary,omitempty"`
	ContextID      string `json:"contextId,omitempty"`
	Source         string `json:"source"`
	Version        string `json:"version,omitempty"`
	Confirmed      bool   `json:"confirmed"`
	Authorized     bool   `json:"authorized"`

	Components []ADComponent         `json:"components"`
	Datastores []ADDatastore         `json:"datastores"`
	Middleware []ADMiddleware        `json:"middleware"`
	Aggregates []ADOverviewAggregate `json:"aggregates"`

	AggregateCount int `json:"aggregateCount"`
	TableCount     int `json:"tableCount"`
	APICount       int `json:"apiCount"`
	EventCount     int `json:"eventCount"`
}

// ADOverviewAggregate 是卡片上的聚合摘要（只给名字与根，不塞整份聚合）。
type ADOverviewAggregate struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Root string `json:"root,omitempty"`
}

// ADOverviewUnregisteredEndpoint 是南北向接口没写消费方时的占位端名。
//
// 为什么不直接丢掉这条入口：真实模型生成的契约经常不写 consumers，丢掉会让
// 整体 AD 顶部的「端 / 外部系统 → PBC」整块为空；旧系统图同样回落到「端」节点。
// 占位名明确写出「未登记」，不伪造具体端名，同一占位端合并成一个节点。
const ADOverviewUnregisteredEndpoint = "未登记端（契约未写消费方）"

// ADOverviewEntry 是一条端 / 外部系统 → PBC 的入口关系。
type ADOverviewEntry struct {
	Endpoint     string `json:"endpoint"`
	APIID        string `json:"apiId,omitempty"`
	Name         string `json:"name,omitempty"`
	Method       string `json:"method,omitempty"`
	Path         string `json:"path,omitempty"`
	ProviderKey  string `json:"providerKey"`
	ProviderName string `json:"providerName,omitempty"`
	ProviderID   string `json:"providerId,omitempty"`
	Unit         string `json:"unit,omitempty"`
	Direction    string `json:"direction,omitempty"`
	// UnregisteredConsumer 表示这条入口来自「南北向接口未写消费者」的回落，
	// 不是契约里登记过的真实端；页面据此标明，不把它当成真实端名。
	UnregisteredConsumer bool `json:"unregisteredConsumer,omitempty"`
}

// ADOverviewDependency 是一条 PBC 之间的有向依赖。
type ADOverviewDependency struct {
	Kind     string `json:"kind"` // api | event | depends_on
	FromKey  string `json:"fromKey"`
	FromName string `json:"fromName,omitempty"`
	ToKey    string `json:"toKey"`
	ToName   string `json:"toName,omitempty"`
	Label    string `json:"label,omitempty"`
	Method   string `json:"method,omitempty"`
	Path     string `json:"path,omitempty"`
	Topic    string `json:"topic,omitempty"`
	Unit     string `json:"unit,omitempty"`
	APIID    string `json:"apiId,omitempty"`
	EventID  string `json:"eventId,omitempty"`
}

// ADOverviewEventFlow 是一条按主题归并后的跨 PBC 事件流向。
type ADOverviewEventFlow struct {
	Topic        string `json:"topic"`
	ProducerKey  string `json:"producerKey"`
	ProducerID   string `json:"producerId,omitempty"`
	ProducerName string `json:"producerName,omitempty"`
	ConsumerKey  string `json:"consumerKey"`
	ConsumerID   string `json:"consumerId,omitempty"`
	ConsumerName string `json:"consumerName,omitempty"`
	Unit         string `json:"unit,omitempty"`
	EventID      string `json:"eventId,omitempty"`
	Payload      string `json:"payload,omitempty"`
	Schema       string `json:"schema,omitempty"`
}

// ADOverviewConcept 是跨单元汇总后的领域概念（ID 加作用域）。
type ADOverviewConcept struct {
	Key        string `json:"key"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	Definition string `json:"definition,omitempty"`
	Color      string `json:"color,omitempty"`
	ContextID  string `json:"contextId,omitempty"`
	DomainID   string `json:"domainId,omitempty"`
	Unit       string `json:"unit,omitempty"`
	UnitName   string `json:"unitName,omitempty"`
}

// ADOverviewConceptRelation 是概念之间的一条关系。
type ADOverviewConceptRelation struct {
	ID       string `json:"id,omitempty"`
	FromKey  string `json:"fromKey"`
	FromName string `json:"fromName,omitempty"`
	ToKey    string `json:"toKey"`
	ToName   string `json:"toName,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Unit     string `json:"unit,omitempty"`
}

// ADOverviewSequence 是系统级跨域时序（只收 SystemSequences）。
type ADOverviewSequence struct {
	Key        string              `json:"key"`
	ID         string              `json:"id"`
	Name       string              `json:"name,omitempty"`
	Unit       string              `json:"unit,omitempty"`
	UnitName   string              `json:"unitName,omitempty"`
	ScenarioID string              `json:"scenarioId,omitempty"`
	Messages   []ADSequenceMessage `json:"messages"`
	Names      map[string]string   `json:"names,omitempty"`
}

// ADOverviewCheck 是设计检查的一条观察（校验诊断或未登记块）。
type ADOverviewCheck struct {
	Unit      string   `json:"unit,omitempty"`
	UnitName  string   `json:"unitName,omitempty"`
	ScopeKey  string   `json:"scopeKey,omitempty"`
	ScopeName string   `json:"scopeName,omitempty"`
	Code      string   `json:"code"`
	Path      string   `json:"path,omitempty"`
	Severity  string   `json:"severity"`
	Text      string   `json:"text"`
	Hint      string   `json:"hint,omitempty"`
	Blocks    []string `json:"blocks,omitempty"`
}

// ADOverviewSummary 是首页统计（只数真的汇总出来的条目）。
type ADOverviewSummary struct {
	Units      int `json:"units"`
	PBCs       int `json:"pbcs"`
	Endpoints  int `json:"endpoints"`
	EntryEdges int `json:"entryEdges"`
	Edges      int `json:"edges"`
	EventFlows int `json:"eventFlows"`
	Concepts   int `json:"concepts"`
	Sequences  int `json:"sequences"`
	Checks     int `json:"checks"`
	Blocking   int `json:"blocking"`
}

// 项目级来源取值：单元结构 / 草稿 / 分阶段设计快照。
const (
	ADProjectSourceStructure   = "structure"
	ADProjectSourceDraft       = "draft"
	ADProjectSourceDesignDraft = "design_draft"
)

// ADProjectSourceText 把来源翻成页面文案，不替来源添加可信度。
func ADProjectSourceText(source string) string {
	switch source {
	case ADProjectSourceStructure:
		return "单元已确认结构"
	case ADProjectSourceDraft:
		return "单元结构草稿（未确认）"
	case ADProjectSourceDesignDraft:
		return "分阶段设计快照（只读草案）"
	}
	return "来源未知"
}

// scopeADKey 给跨单元汇总的 ID 加作用域；没有单元时保留原 ID。
func scopeADKey(unit, local string) string {
	local = strings.TrimSpace(local)
	if unit == "" {
		return local
	}
	if local == "" {
		return unit + "#"
	}
	return unit + "#" + local
}

// BuildADProjectOverview 把各单元设计视图拼成项目级整体 AD。
//
// 纯函数：不读时钟、不读账本。相同输入永远得到相同顺序的输出。
func BuildADProjectOverview(inputs []ADProjectUnitInput) ADProjectOverview {
	out := ADProjectOverview{
		Available:        false,
		Sources:          []ADOverviewSource{},
		PBCs:             []ADOverviewPBC{},
		Endpoints:        []string{},
		EntryEdges:       []ADOverviewEntry{},
		Dependencies:     []ADOverviewDependency{},
		EventFlows:       []ADOverviewEventFlow{},
		Concepts:         []ADOverviewConcept{},
		ConceptRelations: []ADOverviewConceptRelation{},
		Sequences:        []ADOverviewSequence{},
		Checks:           []ADOverviewCheck{},
	}
	if len(inputs) == 0 {
		out.Reason = "项目内还没有已确认或草稿形态的结构化 AD 契约，也没有可用的分阶段设计快照"
		return out
	}

	// 卡片索引：key → 卡片；同一作用域内可能缺 PBC 声明，用单元本身合成一张，
	// 使组件/接口/事件仍有归属，而不是全部变成「无主」。
	cards := map[string]*ADOverviewPBC{}
	cardKeys := []string{}
	names := map[string]string{}
	addCard := func(in ADProjectUnitInput, key, id, name, responsibility, boundary, contextID string, g *ADPBCGroup, synth bool) {
		if key == "" {
			return
		}
		card := &ADOverviewPBC{
			Key: key, ID: id, Unit: in.Unit, UnitName: in.UnitName,
			Name: name, Responsibility: responsibility, Boundary: boundary, ContextID: contextID,
			Source: in.Source, Version: in.Version, Confirmed: in.Confirmed, Authorized: in.Authorized,
			Components: []ADComponent{}, Datastores: []ADDatastore{}, Middleware: []ADMiddleware{},
			Aggregates: []ADOverviewAggregate{},
		}
		if g != nil {
			card.Components = nonNilADComponents(g.Components)
			card.Datastores = nonNilADDatastores(g.Datastores)
			card.Middleware = nonNilADMiddleware(g.Middleware)
			card.AggregateCount = g.PBC.AggregateCount
			card.TableCount = g.PBC.TableCount
			card.APICount = g.PBC.APICount
			card.EventCount = g.PBC.EventCount
			for _, a := range g.Aggregates {
				card.Aggregates = append(card.Aggregates, ADOverviewAggregate{ID: a.ID, Name: a.Name, Root: a.Root})
			}
		}
		if synth && in.View.Design != nil {
			card.Components = nonNilADComponents(in.View.Design.Components)
			card.Datastores = nonNilADDatastores(in.View.Design.Datastores)
			card.Middleware = nonNilADMiddleware(in.View.Design.Middleware)
			card.AggregateCount = len(in.View.Design.Aggregates)
			card.TableCount = len(in.View.Design.Tables)
			for _, a := range in.View.Design.Aggregates {
				card.Aggregates = append(card.Aggregates, ADOverviewAggregate{ID: a.ID, Name: a.Name, Root: a.Root})
			}
		}
		if card.Name == "" {
			card.Name = card.ID
		}
		if _, exists := cards[key]; !exists {
			cardKeys = append(cardKeys, key)
		}
		cards[key] = card
		names[key] = card.Name
	}

	endpointSet := map[string]bool{}
	depSeen := map[string]bool{}
	addDep := func(d ADOverviewDependency) {
		if d.FromKey == "" || d.ToKey == "" || d.FromKey == d.ToKey {
			return
		}
		k := d.Kind + "|" + d.FromKey + "|" + d.ToKey + "|" + d.APIID + d.EventID + "|" + d.Label
		if depSeen[k] {
			return
		}
		depSeen[k] = true
		out.Dependencies = append(out.Dependencies, d)
	}
	eventProducers := map[string][]ADOverviewEventFlow{}
	eventConsumers := map[string][]ADOverviewEventFlow{}

	// 第一遍：来源与 PBC 卡片先建全，第二遍解析跨单元引用时才能按原 ID / 名称唯一匹配。
	for _, in := range inputs {
		unit := strings.TrimSpace(in.Unit)
		out.Sources = append(out.Sources, ADOverviewSource{
			Unit: unit, UnitName: in.UnitName, Version: in.Version, Source: in.Source,
			Confirmed: in.Confirmed, Authorized: in.Authorized,
			Authority: in.Authority, AuthorityText: in.AuthorityText, Reason: in.Reason,
		})
		view := in.View
		if view.Design == nil && len(view.PBCGroups) == 0 {
			continue
		}
		if len(view.PBCGroups) > 0 {
			for i := range view.PBCGroups {
				g := &view.PBCGroups[i]
				p := g.PBC
				addCard(in, scopeADKey(unit, p.ID), p.ID, p.Name, p.Responsibility, p.Boundary, p.ContextID, g, false)
			}
			continue
		}
		key := scopeADKey(unit, "")
		displayID := unit
		name := in.UnitName
		if in.Source == ADProjectSourceDesignDraft {
			if name == "" {
				name = "系统设计草案"
			}
		}
		if name == "" {
			name = unit
		}
		addCard(in, key, displayID, name, "", "", "", nil, true)
	}

	// resolveKey 先按本单元作用域解析；找不到时按原始 PBC ID / 名称在其它单元里
	// 唯一匹配（跨单元依赖常见写法），有歧义就判不了、不猜。
	resolveKey := func(unit, local string) string {
		local = strings.TrimSpace(local)
		if local == "" {
			return ""
		}
		k := scopeADKey(unit, local)
		if _, ok := cards[k]; ok {
			return k
		}
		match, n := "", 0
		for ck, c := range cards {
			if c.ID == local || c.Name == local {
				match = ck
				n++
			}
		}
		if n == 1 {
			return match
		}
		return ""
	}

	// 第二遍：接口/事件/依赖/概念/时序/检查。
	for _, in := range inputs {
		unit := strings.TrimSpace(in.Unit)
		view := in.View
		design := view.Design
		if design == nil && len(view.PBCGroups) == 0 {
			continue
		}
		// 设计里参与者的名字：南北向接口的消费方常写成 actor ID（ACT-001），
		// 入口关系上显示人能读的名字；查不到就原样显示 ID，不编名字。
		actorNames := map[string]string{}
		if design != nil {
			for _, a := range design.Actors {
				if a.ID != "" && a.Name != "" {
					actorNames[a.ID] = a.Name
				}
			}
		}
		// 2) 入口关系：南北向接口的端/外部系统 → 提供方 PBC。
		//    consumers 为空（或全空白）时回落到一个明确的「未登记端」占位节点，
		//    不丢整条入口、也不伪造具体端名；有真实消费者时行为不变。
		for _, a := range view.APIs.NorthSouth {
			providerKey := resolveKey(unit, a.ProviderPBCID)
			if _, ok := cards[providerKey]; !ok {
				continue
			}
			consumers := []string{}
			for _, c := range a.Consumers {
				if c = strings.TrimSpace(c); c != "" {
					consumers = append(consumers, c)
				}
			}
			if len(consumers) == 0 {
				endpointSet[ADOverviewUnregisteredEndpoint] = true
				out.EntryEdges = append(out.EntryEdges, ADOverviewEntry{
					Endpoint: ADOverviewUnregisteredEndpoint, APIID: a.ID, Name: a.Name,
					Method: a.Method, Path: a.Path,
					ProviderKey: providerKey, ProviderName: names[providerKey],
					ProviderID: a.ProviderPBCID, Unit: unit, Direction: a.Direction,
					UnregisteredConsumer: true,
				})
				continue
			}
			for _, consumer := range consumers {
				display := consumer
				if n, ok := actorNames[consumer]; ok {
					display = n
				}
				// 方向由接口自己声明（南北向）；这里不改写方向，照实画端 → PBC。
				endpointSet[display] = true
				out.EntryEdges = append(out.EntryEdges, ADOverviewEntry{
					Endpoint: display, APIID: a.ID, Name: a.Name, Method: a.Method, Path: a.Path,
					ProviderKey: providerKey, ProviderName: names[providerKey],
					ProviderID: a.ProviderPBCID, Unit: unit, Direction: a.Direction,
				})
			}
		}
		// 3) 东西向接口：caller PBC → provider PBC（先本单元，再跨单元唯一匹配）。
		for _, a := range view.APIs.EastWest {
			providerKey := resolveKey(unit, a.ProviderPBCID)
			if _, ok := cards[providerKey]; !ok {
				continue
			}
			for _, caller := range a.Consumers {
				caller = strings.TrimSpace(caller)
				fromKey := resolveKey(unit, caller)
				if _, ok := cards[fromKey]; !ok {
					if caller != "" {
						endpointSet[caller] = true
						out.EntryEdges = append(out.EntryEdges, ADOverviewEntry{
							Endpoint: caller, APIID: a.ID, Name: a.Name, Method: a.Method, Path: a.Path,
							ProviderKey: providerKey, ProviderName: names[providerKey],
							ProviderID: a.ProviderPBCID, Unit: unit, Direction: a.Direction,
						})
					}
					continue
				}
				addDep(ADOverviewDependency{
					Kind: "api", FromKey: fromKey, FromName: names[fromKey],
					ToKey: providerKey, ToName: names[providerKey],
					Label: strings.TrimSpace(a.Method + " " + a.Path), Method: a.Method, Path: a.Path,
					Unit: unit, APIID: a.ID,
				})
			}
		}
		// 4) 事件：按主题收集生产者与消费者，跨单元也按主题合并。
		for _, e := range view.Events.Published {
			producerLocal := strings.TrimSpace(e.ProducerPBCID)
			producerKey := resolveKey(unit, producerLocal)
			entry := ADOverviewEventFlow{
				Topic: e.Topic, ProducerKey: producerKey, ProducerID: producerLocal,
				ProducerName: names[producerKey], Unit: unit, EventID: e.ID,
				Payload: e.Payload, Schema: e.Schema,
			}
			if producerKey != "" {
				eventProducers[e.Topic] = append(eventProducers[e.Topic], entry)
			}
			for _, cID := range e.Consumers {
				cID = strings.TrimSpace(cID)
				if cID == "" {
					continue
				}
				consumerKey := resolveKey(unit, cID)
				if _, ok := cards[consumerKey]; !ok {
					continue
				}
				eventConsumers[e.Topic] = append(eventConsumers[e.Topic], ADOverviewEventFlow{
					Topic: e.Topic, ConsumerKey: consumerKey, ConsumerID: cID,
					ConsumerName: names[consumerKey], Unit: unit, EventID: e.ID,
					Payload: e.Payload, Schema: e.Schema,
				})
			}
		}
		for _, e := range view.Events.Subscribed {
			for _, cID := range e.Consumers {
				cID = strings.TrimSpace(cID)
				if cID == "" {
					continue
				}
				consumerKey := resolveKey(unit, cID)
				if _, ok := cards[consumerKey]; !ok {
					continue
				}
				entry := ADOverviewEventFlow{
					Topic: e.Topic, ConsumerKey: consumerKey, ConsumerID: cID,
					ConsumerName: names[consumerKey], Unit: unit, EventID: e.ID,
					Payload: e.Payload, Schema: e.Schema,
				}
				// 某些契约把生产者写在订阅条目上；没有发布条目时也能对上两端。
				if p := strings.TrimSpace(e.ProducerPBCID); p != "" {
					pKey := resolveKey(unit, p)
					if _, ok := cards[pKey]; ok {
						entry.ProducerKey, entry.ProducerID, entry.ProducerName = pKey, p, names[pKey]
						eventProducers[e.Topic] = append(eventProducers[e.Topic], entry)
					}
				}
				eventConsumers[e.Topic] = append(eventConsumers[e.Topic], entry)
			}
		}
		// 5) 显式 PBC 依赖
		for _, g := range view.PBCGroups {
			fromKey := resolveKey(unit, g.PBC.ID)
			if _, ok := cards[fromKey]; !ok {
				continue
			}
			for _, target := range g.PBC.DependsOnPBCIDs {
				toKey := resolveKey(unit, strings.TrimSpace(target))
				if _, ok := cards[toKey]; !ok {
					continue
				}
				addDep(ADOverviewDependency{
					Kind: "depends_on", FromKey: fromKey, FromName: names[fromKey],
					ToKey: toKey, ToName: names[toKey], Label: "声明依赖", Unit: unit,
				})
			}
		}
		// 5b) 单元级依赖（ADContract.Dependencies：本单元依赖另一个交付单元）。
		// 源卡片按 kind+ref 找到本单元里提供该接口/事件的 PBC；找不到就用本单元
		// 第一张 PBC 卡片。目标按目标单元 ID / PBC ID / 名称匹配，不编边。
		if design != nil && len(design.Dependencies) > 0 {
			unitCards := []string{}
			for _, g := range view.PBCGroups {
				if k := resolveKey(unit, g.PBC.ID); cards[k] != nil {
					unitCards = append(unitCards, k)
				}
			}
			if len(unitCards) == 0 {
				if k := scopeADKey(unit, ""); cards[k] != nil {
					unitCards = append(unitCards, k)
				}
			}
			if len(unitCards) > 0 {
				for _, dep := range design.Dependencies {
					targetUnit := strings.TrimSpace(dep.Unit)
					ref := strings.TrimSpace(dep.Ref)
					if targetUnit == "" || ref == "" {
						continue
					}
					fromKey := unitCards[0]
					for _, g := range view.PBCGroups {
						k := resolveKey(unit, g.PBC.ID)
						if cards[k] == nil {
							continue
						}
						if dep.Kind == ADDepAPI {
							for _, a := range g.APIs {
								if strings.EqualFold(strings.TrimSpace(a.Method+" "+a.Path), ref) {
									fromKey = k
								}
							}
						}
						if dep.Kind == ADDepEvent {
							for _, e := range g.Events {
								if strings.TrimSpace(e.Topic) == ref {
									fromKey = k
								}
							}
						}
					}
					toKey := ""
					for _, ck := range cardKeys {
						c := cards[ck]
						if c.Unit == targetUnit || c.ID == targetUnit || c.Name == targetUnit {
							toKey = ck
							break
						}
					}
					if toKey == "" {
						continue
					}
					kind := dep.Kind
					if kind != ADDepAPI && kind != ADDepEvent {
						kind = "depends_on"
					}
					d := ADOverviewDependency{
						Kind: kind, FromKey: fromKey, FromName: names[fromKey],
						ToKey: toKey, ToName: names[toKey], Label: ref, Unit: unit,
					}
					if kind == ADDepEvent {
						d.Topic = ref
					} else if kind == ADDepAPI {
						if m, path, ok := strings.Cut(ref, " "); ok {
							d.Method, d.Path = m, strings.TrimSpace(path)
						}
					}
					addDep(d)
				}
			}
		}
		// 6) 概念与概念关系
		for _, c := range view.Concepts {
			key := scopeADKey(unit, c.ID)
			if key == "" {
				key = scopeADKey(unit, c.Name)
			}
			out.Concepts = append(out.Concepts, ADOverviewConcept{
				Key: key, ID: c.ID, Name: c.Name, Definition: c.Definition, Color: c.Color,
				ContextID: c.ContextID, DomainID: c.DomainID, Unit: unit, UnitName: in.UnitName,
			})
		}
		conceptNames := map[string]string{}
		for _, c := range view.Concepts {
			if c.ID != "" {
				conceptNames[c.ID] = c.Name
			}
		}
		for _, r := range view.ConceptRelations {
			from := scopeADKey(unit, r.FromConceptID)
			to := scopeADKey(unit, r.ToConceptID)
			out.ConceptRelations = append(out.ConceptRelations, ADOverviewConceptRelation{
				ID: r.ID, FromKey: from, FromName: conceptNames[r.FromConceptID],
				ToKey: to, ToName: conceptNames[r.ToConceptID], Kind: r.Kind, Unit: unit,
			})
		}
		// 7) 跨域时序（系统级）
		var designNames map[string]string
		if design != nil {
			designNames = adDesignParticipantNames(*design)
		}
		for _, s := range view.Sequences.System {
			msgs := s.Messages
			if msgs == nil {
				msgs = []ADSequenceMessage{}
			}
			nameCopy := map[string]string{}
			for k, v := range designNames {
				nameCopy[k] = v
			}
			// 把消息里没登记名字的端点也列出来，页面至少能显示原始 ID。
			for _, m := range msgs {
				for _, p := range []string{m.From, m.To} {
					if p != "" {
						if _, ok := nameCopy[p]; !ok {
							nameCopy[p] = p
						}
					}
				}
			}
			out.Sequences = append(out.Sequences, ADOverviewSequence{
				Key: scopeADKey(unit, s.ID), ID: s.ID, Name: s.Name, Unit: unit,
				UnitName: in.UnitName, ScenarioID: s.ScenarioID, Messages: msgs, Names: nameCopy,
			})
		}
		// 8) 设计检查：validation 诊断原样带上，未登记块单独记为提示。
		designID := scopeADKey(unit, "")
		for _, issue := range view.Validation.Issues {
			out.Checks = append(out.Checks, ADOverviewCheck{
				Unit: unit, UnitName: in.UnitName, ScopeKey: designID, ScopeName: in.UnitName,
				Code: issue.Code, Path: issue.Path, Severity: issue.Severity,
				Text: issue.Text, Hint: issue.Hint, Blocks: issue.Blocks,
			})
		}
		for _, missing := range view.Coverage.Missing {
			out.Checks = append(out.Checks, ADOverviewCheck{
				Unit: unit, UnitName: in.UnitName, ScopeKey: designID, ScopeName: in.UnitName,
				Code: "COVERAGE_MISSING", Path: "structure." + missing, Severity: ADSeverityWarn,
				Text: "未登记设计块：" + missing,
			})
		}
	}

	// 跨域事件流向：同一 topic 的发布者 × 消费者。
	topics := make([]string, 0, len(eventProducers))
	for topic := range eventProducers {
		topics = append(topics, topic)
	}
	sort.Strings(topics)
	flowSeen := map[string]bool{}
	// 跨单元同主题合并时，先看每个单元自己有没有本地生产/消费；两边各自都能在本地
	// 成对时不再跨单元重复连线，避免两份同主题契约把图连成完全图。
	topicUnitHasProducer := map[string]map[string]bool{}
	topicUnitHasConsumer := map[string]map[string]bool{}
	for topic, ps := range eventProducers {
		if topicUnitHasProducer[topic] == nil {
			topicUnitHasProducer[topic] = map[string]bool{}
		}
		for _, p := range ps {
			topicUnitHasProducer[topic][p.Unit] = true
		}
	}
	for topic, cs := range eventConsumers {
		if topicUnitHasConsumer[topic] == nil {
			topicUnitHasConsumer[topic] = map[string]bool{}
		}
		for _, c := range cs {
			topicUnitHasConsumer[topic][c.Unit] = true
		}
	}
	for _, topic := range topics {
		for _, prod := range eventProducers[topic] {
			if prod.ProducerKey == "" {
				continue
			}
			prodUnit := prod.Unit
			for _, cons := range eventConsumers[topic] {
				if cons.ConsumerKey == "" || cons.ConsumerKey == prod.ProducerKey {
					continue
				}
				if prod.Unit != cons.Unit &&
					topicUnitHasConsumer[topic][prod.Unit] && topicUnitHasProducer[topic][cons.Unit] {
					continue
				}
				key := prod.ProducerKey + "|" + cons.ConsumerKey + "|" + topic
				if flowSeen[key] {
					continue
				}
				flowSeen[key] = true
				flow := ADOverviewEventFlow{
					Topic: topic, ProducerKey: prod.ProducerKey, ProducerID: prod.ProducerID,
					ProducerName: prod.ProducerName, ConsumerKey: cons.ConsumerKey,
					ConsumerID: cons.ConsumerID, ConsumerName: cons.ConsumerName,
					Unit: prodUnit, EventID: prod.EventID, Payload: prod.Payload, Schema: prod.Schema,
				}
				out.EventFlows = append(out.EventFlows, flow)
				addDep(ADOverviewDependency{
					Kind: "event", FromKey: prod.ProducerKey, FromName: prod.ProducerName,
					ToKey: cons.ConsumerKey, ToName: cons.ConsumerName, Label: topic,
					Topic: topic, Unit: prodUnit, EventID: prod.EventID,
				})
			}
		}
	}

	// 输出排序：卡片按来源顺序，其余按稳定键排序。
	cardOrder := []string{}
	seenCard := map[string]bool{}
	for _, in := range inputs {
		unit := strings.TrimSpace(in.Unit)
		if len(in.View.PBCGroups) > 0 {
			for _, g := range in.View.PBCGroups {
				k := scopeADKey(unit, g.PBC.ID)
				if cards[k] != nil && !seenCard[k] {
					seenCard[k] = true
					cardOrder = append(cardOrder, k)
				}
			}
		} else if cards[scopeADKey(unit, "")] != nil && !seenCard[scopeADKey(unit, "")] {
			k := scopeADKey(unit, "")
			seenCard[k] = true
			cardOrder = append(cardOrder, k)
		}
	}
	for _, k := range cardOrder {
		out.PBCs = append(out.PBCs, *cards[k])
	}
	for ep := range endpointSet {
		out.Endpoints = append(out.Endpoints, ep)
	}
	sort.Strings(out.Endpoints)
	sort.SliceStable(out.EntryEdges, func(i, j int) bool {
		a, b := out.EntryEdges[i], out.EntryEdges[j]
		if a.ProviderKey != b.ProviderKey {
			return a.ProviderKey < b.ProviderKey
		}
		if a.Endpoint != b.Endpoint {
			return a.Endpoint < b.Endpoint
		}
		return a.Path < b.Path
	})
	sort.SliceStable(out.Dependencies, func(i, j int) bool {
		a, b := out.Dependencies[i], out.Dependencies[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.FromKey != b.FromKey {
			return a.FromKey < b.FromKey
		}
		if a.ToKey != b.ToKey {
			return a.ToKey < b.ToKey
		}
		return a.Label < b.Label
	})
	sort.SliceStable(out.EventFlows, func(i, j int) bool {
		a, b := out.EventFlows[i], out.EventFlows[j]
		if a.Topic != b.Topic {
			return a.Topic < b.Topic
		}
		if a.ProducerKey != b.ProducerKey {
			return a.ProducerKey < b.ProducerKey
		}
		return a.ConsumerKey < b.ConsumerKey
	})
	sort.SliceStable(out.Concepts, func(i, j int) bool {
		if out.Concepts[i].Unit != out.Concepts[j].Unit {
			return out.Concepts[i].Unit < out.Concepts[j].Unit
		}
		return out.Concepts[i].Key < out.Concepts[j].Key
	})
	sort.SliceStable(out.Sequences, func(i, j int) bool {
		if out.Sequences[i].Unit != out.Sequences[j].Unit {
			return out.Sequences[i].Unit < out.Sequences[j].Unit
		}
		return out.Sequences[i].Key < out.Sequences[j].Key
	})
	sort.SliceStable(out.Checks, func(i, j int) bool {
		a, b := out.Checks[i], out.Checks[j]
		if a.Unit != b.Unit {
			return a.Unit < b.Unit
		}
		if a.Severity != b.Severity {
			return a.Severity < b.Severity
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Code < b.Code
	})

	out.Summary = ADOverviewSummary{
		Units: len(inputs), PBCs: len(out.PBCs), Endpoints: len(out.Endpoints),
		EntryEdges: len(out.EntryEdges), Edges: len(out.Dependencies),
		EventFlows: len(out.EventFlows), Concepts: len(out.Concepts),
		Sequences: len(out.Sequences), Checks: len(out.Checks),
	}
	for _, c := range out.Checks {
		if c.Severity == ADSeverityBlock {
			out.Summary.Blocking++
		}
	}
	out.Available = len(out.PBCs) > 0 || len(out.Concepts) > 0 || len(out.Sequences) > 0 ||
		len(out.Dependencies) > 0 || len(out.EntryEdges) > 0
	if !out.Available {
		out.Reason = "结构化 AD 契约里没有可汇总的 PBC、接口、事件或概念"
	}
	return out
}

// adDesignParticipantNames 把设计对象 ID 映射成页面可读的名字。
func adDesignParticipantNames(c ADContract) map[string]string {
	out := map[string]string{}
	for _, x := range c.Components {
		if x.ID != "" {
			out[x.ID] = x.Name
		}
	}
	for _, x := range c.PBCs {
		if x.ID != "" {
			out[x.ID] = x.Name
		}
	}
	for _, x := range c.Actors {
		if x.ID != "" {
			out[x.ID] = x.Name
		}
	}
	for _, x := range c.Aggregates {
		if x.ID != "" {
			out[x.ID] = x.Name
		}
	}
	for _, x := range c.Datastores {
		if x.ID != "" {
			out[x.ID] = x.Name
		}
	}
	for _, x := range c.Middleware {
		if x.ID != "" {
			out[x.ID] = x.Name
		}
	}
	return out
}

func nonNilADComponents(in []ADComponent) []ADComponent {
	if in == nil {
		return []ADComponent{}
	}
	return in
}

func nonNilADDatastores(in []ADDatastore) []ADDatastore {
	if in == nil {
		return []ADDatastore{}
	}
	return in
}

func nonNilADMiddleware(in []ADMiddleware) []ADMiddleware {
	if in == nil {
		return []ADMiddleware{}
	}
	return in
}
