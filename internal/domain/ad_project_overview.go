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
	// EntryEdges 是外部调用方 → PBC 的关系：north_south 为端/角色入口，east_west 为外部后端系统集成。
	EntryEdges []ADOverviewEntry `json:"entryEdges"`
	// Dependencies 是 PBC 之间的有向依赖（东西向接口、跨 PBC 事件、显式 dependsOn）。
	Dependencies []ADOverviewDependency `json:"dependencies"`
	// EventFlows 是按「生产者 × 消费者 × Topic × 版本」归并后的有向事件流。
	// 同一对端点的订阅声明不在 Dependencies 里重复成第二条「事件」边。
	EventFlows []ADOverviewEventFlow `json:"eventFlows"`
	// EventSubscriptions 保留订阅声明与生产者解析结论（含未解析诊断），
	// 与 EventFlows 区分：前者回答「谁订阅了谁」，后者是唯一的有向事件流。
	EventSubscriptions []ADOverviewSubscription `json:"eventSubscriptions"`
	// Diagnostics 是跨单元解析里的未知 / 冲突诊断（不猜测补齐）。
	Diagnostics []ADOverviewDiagnostic `json:"diagnostics"`
	// ActorNames 是项目内所有单元汇总的参与者 ID → 名称，供下钻面板跨单元解析。
	ActorNames map[string]string `json:"actorNames,omitempty"`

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
	Responsibility string   `json:"responsibility,omitempty"`
	Boundary       string   `json:"boundary,omitempty"`
	ContextID      string   `json:"contextId,omitempty"`
	ContextName    string   `json:"contextName,omitempty"`
	ContextNames   []string `json:"contextNames,omitempty"`
	Source         string   `json:"source"`
	StageScope     string `json:"stageScope,omitempty"`
	Version        string `json:"version,omitempty"`
	Confirmed      bool   `json:"confirmed"`
	Authorized     bool   `json:"authorized"`

	Components []ADComponent         `json:"components"`
	Datastores []ADDatastore         `json:"datastores"`
	Middleware []ADMiddleware        `json:"middleware"`
	Aggregates []ADOverviewAggregate `json:"aggregates"`
	// Tables 保留该 PBC 的物理表投影（含列/约束），供 PBC AD 下钻推导跨域逻辑引用时核对证据。
	Tables []ADTable `json:"tables,omitempty"`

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
	Endpoint            string `json:"endpoint"`
	APIID               string `json:"apiId,omitempty"`
	Name                string `json:"name,omitempty"`
	Method              string `json:"method,omitempty"`
	Path                string `json:"path,omitempty"`
	ProviderKey         string `json:"providerKey"`
	ProviderName        string `json:"providerName,omitempty"`
	ProviderID          string `json:"providerId,omitempty"`
	ProviderComponentID string `json:"providerComponentId,omitempty"`
	ConsumerID          string `json:"consumerId,omitempty"`
	Unit                string `json:"unit,omitempty"`
	Direction           string `json:"direction,omitempty"`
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
	Version  string `json:"version,omitempty"`
}

// ADOverviewEventFlow 是一条按主题归并后的跨 PBC 事件流向。
type ADOverviewEventFlow struct {
	Topic        string `json:"topic"`
	Version      string `json:"version,omitempty"`
	ProducerKey  string `json:"producerKey"`
	ProducerID   string `json:"producerId,omitempty"`
	ProducerName string `json:"producerName,omitempty"`
	ProducerUnit string `json:"producerUnit,omitempty"`
	ConsumerKey  string `json:"consumerKey"`
	ConsumerID   string `json:"consumerId,omitempty"`
	ConsumerName string `json:"consumerName,omitempty"`
	ConsumerUnit string `json:"consumerUnit,omitempty"`
	Unit         string `json:"unit,omitempty"`
	EventID      string `json:"eventId,omitempty"`
	Payload      string `json:"payload,omitempty"`
	Schema       string `json:"schema,omitempty"`
}

// ADOverviewSubscription 是一条订阅依赖：消费者 PBC 订阅了 Topic（版本）。
//
// ProducerKey 为空表示项目内找不到发布方（Resolved=false + Diagnostic 写明原因），
// 不把「本地缺失」当成「项目无数据」，也不替它猜一个生产者。
type ADOverviewSubscription struct {
	Topic        string `json:"topic"`
	Version      string `json:"version,omitempty"`
	ConsumerKey  string `json:"consumerKey,omitempty"`
	ConsumerID   string `json:"consumerId,omitempty"`
	ConsumerName string `json:"consumerName,omitempty"`
	ProducerKey  string `json:"producerKey,omitempty"`
	ProducerID   string `json:"producerId,omitempty"`
	ProducerName string `json:"producerName,omitempty"`
	Unit         string `json:"unit,omitempty"`
	SourceUnit   string `json:"sourceUnit,omitempty"`
	TargetUnit   string `json:"targetUnit,omitempty"`
	EventID      string `json:"eventId,omitempty"`
	Resolved     bool   `json:"resolved"`
	Diagnostic   string `json:"diagnostic,omitempty"`
}

// ADOverviewDiagnostic 是整体 AD 解析里的未知 / 冲突诊断。
type ADOverviewDiagnostic struct {
	Code     string `json:"code"`
	Topic    string `json:"topic,omitempty"`
	Version  string `json:"version,omitempty"`
	Severity string `json:"severity"`
	Text     string `json:"text"`
	Unit     string `json:"unit,omitempty"`
	FromKey  string `json:"fromKey,omitempty"`
	ToKey    string `json:"toKey,omitempty"`
}

// ADOverviewATRef 是序列消息可追溯到的验收场景。
type ADOverviewATRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ADOverviewSequenceMessage 是一条时序消息的契约映射结论：对应接口/事件与可追溯 AT。
// Missing=true 表示契约里找不到对应接口或事件，页面据此提示，不补造链路。
type ADOverviewSequenceMessage struct {
	Index         int               `json:"index"`
	MessageID     string            `json:"messageId,omitempty"`
	Ref           string            `json:"ref,omitempty"`
	ObjectType    string            `json:"objectType,omitempty"`
	ObjectID      string            `json:"objectId,omitempty"`
	ObjectName    string            `json:"objectName,omitempty"`
	Missing       bool              `json:"missing,omitempty"`
	MissingReason string            `json:"missingReason,omitempty"`
	ATs           []ADOverviewATRef `json:"ats"`
}

// ADOverviewConcept 是跨单元汇总后的领域概念（ID 加作用域）。
type ADOverviewConcept struct {
	Key         string       `json:"key"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Definition  string       `json:"definition,omitempty"`
	Color       string       `json:"color,omitempty"`
	ContextID   string       `json:"contextId,omitempty"`
	ContextName string       `json:"contextName,omitempty"`
	DomainID    string       `json:"domainId,omitempty"`
	DomainName  string       `json:"domainName,omitempty"`
	Unit        string       `json:"unit,omitempty"`
	UnitName    string       `json:"unitName,omitempty"`
	Provenance  string       `json:"provenance,omitempty"`
	Source      *ADSourceLoc `json:"source,omitempty"`
}

// ADOverviewConceptRelation 是概念之间的一条关系。
type ADOverviewConceptRelation struct {
	ID       string `json:"id,omitempty"`
	FromKey  string `json:"fromKey"`
	FromName string `json:"fromName,omitempty"`
	ToKey    string `json:"toKey"`
	ToName   string `json:"toName,omitempty"`
	Kind     string `json:"kind,omitempty"`
	CnLabel  string `json:"cnLabel,omitempty"`
	Unit     string `json:"unit,omitempty"`
}

// ADOverviewSequence 是系统级跨域时序（只收 SystemSequences）。
type ADOverviewSequence struct {
	Key        string                      `json:"key"`
	ID         string                      `json:"id"`
	Name       string                      `json:"name,omitempty"`
	Unit       string                      `json:"unit,omitempty"`
	UnitName   string                      `json:"unitName,omitempty"`
	ScenarioID string                      `json:"scenarioId,omitempty"`
	Messages   []ADSequenceMessage         `json:"messages"`
	Details    []ADOverviewSequenceMessage `json:"details"`
	Names      map[string]string           `json:"names,omitempty"`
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
	Units         int `json:"units"`
	PBCs          int `json:"pbcs"`
	Endpoints     int `json:"endpoints"`
	EntryEdges    int `json:"entryEdges"`
	Edges         int `json:"edges"`
	EventFlows    int `json:"eventFlows"`
	Concepts      int `json:"concepts"`
	Sequences     int `json:"sequences"`
	Checks        int `json:"checks"`
	Blocking      int `json:"blocking"`
	Subscriptions int `json:"subscriptions"`
	Diagnostics   int `json:"diagnostics"`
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

// adOverviewNormAPI 把方法与路径归一成稳定的接口键（方法大写，单空格分隔）。
func adOverviewNormAPI(method, path string) string {
	m := strings.ToUpper(strings.TrimSpace(method))
	p := strings.TrimSpace(path)
	if m == "" || p == "" {
		return ""
	}
	return m + " " + p
}

// adOverviewSplitAPIRef 解析「METHOD /path」形式的引用。
func adOverviewSplitAPIRef(ref string) (method, path, norm string) {
	ref = strings.Trim(strings.TrimSpace(ref), "`")
	fields := strings.Fields(ref)
	if len(fields) < 2 {
		return "", "", strings.TrimSpace(ref)
	}
	method = strings.ToUpper(fields[0])
	path = strings.TrimSpace(strings.Join(fields[1:], " "))
	return method, path, adOverviewNormAPI(method, path)
}

// adOverviewATRefs 按稳定追溯边找出与某个契约对象关联的 AT 场景。
// 事件没有直接的 AT 边时，沿 event → aggregate 一跳继续找；仍找不到就返回空，
// 由页面提示「缺 AT 映射」，不补造链路。
func adOverviewATRefs(design *ADContract, objType, objID string) []ADOverviewATRef {
	out := []ADOverviewATRef{}
	if design == nil || objID == "" {
		return out
	}
	names := map[string]string{}
	for _, s := range design.AcceptanceScenarios {
		if id := strings.TrimSpace(s.ID); id != "" {
			names[id] = s.Name
		}
	}
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, ADOverviewATRef{ID: id, Name: names[id]})
	}
	for _, l := range design.TraceLinks {
		fromType, toType := strings.TrimSpace(l.FromType), strings.TrimSpace(l.ToType)
		fromID, toID := strings.TrimSpace(l.FromID), strings.TrimSpace(l.ToID)
		if fromType == "acceptanceScenario" && toType == objType && toID == objID {
			add(fromID)
		}
		if toType == "acceptanceScenario" && fromType == objType && fromID == objID {
			add(toID)
		}
	}
	if objType == "event" && len(out) == 0 {
		aggregates := []string{}
		for _, l := range design.TraceLinks {
			if strings.TrimSpace(l.FromType) == "event" && strings.TrimSpace(l.FromID) == objID &&
				strings.TrimSpace(l.ToType) == "aggregate" && strings.TrimSpace(l.ToID) != "" {
				aggregates = append(aggregates, strings.TrimSpace(l.ToID))
			}
		}
		for _, aggID := range aggregates {
			for _, l := range design.TraceLinks {
				if strings.TrimSpace(l.FromType) == "acceptanceScenario" &&
					strings.TrimSpace(l.ToType) == "aggregate" && strings.TrimSpace(l.ToID) == aggID {
					add(l.FromID)
				}
				if strings.TrimSpace(l.ToType) == "acceptanceScenario" &&
					strings.TrimSpace(l.FromType) == "aggregate" && strings.TrimSpace(l.FromID) == aggID {
					add(l.ToID)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// adOverviewSequenceDetails 解析一条时序消息引用的接口/事件与可追溯 AT。
func adOverviewSequenceDetails(design *ADContract, msgs []ADSequenceMessage) []ADOverviewSequenceMessage {
	out := make([]ADOverviewSequenceMessage, 0, len(msgs))
	if design == nil {
		for i, m := range msgs {
			out = append(out, ADOverviewSequenceMessage{
				Index: i, MessageID: m.ID, Ref: m.Ref, Missing: true,
				MissingReason: "这一版没有结构化契约，时序消息无法映射到接口或事件",
				ATs:           []ADOverviewATRef{},
			})
		}
		return out
	}
	apiByKey := map[string]ADAPI{}
	apiByName := map[string]ADAPI{}
	apiByID := map[string]ADAPI{}
	for _, a := range design.APIs {
		if k := adOverviewNormAPI(a.Method, a.Path); k != "" {
			apiByKey[k] = a
		}
		if n := strings.TrimSpace(a.Name); n != "" {
			apiByName[n] = a
		}
		if id := strings.TrimSpace(a.ID); id != "" {
			apiByID[id] = a
		}
	}
	eventByTopic := map[string]ADEvent{}
	eventByName := map[string]ADEvent{}
	eventByID := map[string]ADEvent{}
	for _, e := range design.Events {
		if t := strings.TrimSpace(e.Topic); t != "" {
			eventByTopic[t] = e
		}
		if n := strings.TrimSpace(e.Name); n != "" {
			eventByName[n] = e
		}
		if id := strings.TrimSpace(e.ID); id != "" {
			eventByID[id] = e
		}
	}
	for i, m := range msgs {
		ref := strings.TrimSpace(m.Ref)
		item := ADOverviewSequenceMessage{Index: i, MessageID: m.ID, Ref: ref, ATs: []ADOverviewATRef{}}
		if ref == "" {
			item.Missing = true
			item.MissingReason = "消息没有登记接口或事件引用"
			out = append(out, item)
			continue
		}
		_, _, norm := adOverviewSplitAPIRef(ref)
		if a, ok := apiByKey[norm]; ok {
			item.ObjectType, item.ObjectID, item.ObjectName = "api", a.ID, a.Name
		} else if a, ok := apiByName[ref]; ok {
			item.ObjectType, item.ObjectID, item.ObjectName = "api", a.ID, a.Name
		} else if a, ok := apiByID[ref]; ok {
			item.ObjectType, item.ObjectID, item.ObjectName = "api", a.ID, a.Name
		} else if e, ok := eventByTopic[ref]; ok {
			item.ObjectType, item.ObjectID, item.ObjectName = "event", e.ID, e.Name
		} else if e, ok := eventByName[ref]; ok {
			item.ObjectType, item.ObjectID, item.ObjectName = "event", e.ID, e.Name
		} else if e, ok := eventByID[ref]; ok {
			item.ObjectType, item.ObjectID, item.ObjectName = "event", e.ID, e.Name
		} else {
			item.Missing = true
			item.MissingReason = "契约里找不到引用「" + ref + "」对应的接口或事件"
		}
		if !item.Missing && item.ObjectID != "" {
			item.ATs = adOverviewATRefs(design, item.ObjectType, item.ObjectID)
		}
		out = append(out, item)
	}
	return out
}

type adOverviewPubRec struct {
	Unit, ProducerKey, ProducerID, ProducerName, Topic, Version, EventID, Payload, Schema string
}

type adOverviewSubRec struct {
	Unit, ConsumerKey, ConsumerID, ConsumerName, Topic, Version, EventID, Payload, Schema string
	SourceUnit, TargetUnit                                                                string
}

type adOverviewEventDecl struct {
	SourceUnit, TargetUnit, Topic string
}

type adOverviewAPIDecl struct {
	SourceUnit, TargetUnit, Kind, Ref, Method, Path, Norm string
}

// BuildADProjectOverview 把各单元设计视图拼成项目级整体 AD。
//
// 纯函数：不读时钟、不读账本。相同输入永远得到相同顺序的输出。
func BuildADProjectOverview(inputs []ADProjectUnitInput) ADProjectOverview {
	out := ADProjectOverview{
		Available:          false,
		Sources:            []ADOverviewSource{},
		PBCs:               []ADOverviewPBC{},
		Endpoints:          []string{},
		EntryEdges:         []ADOverviewEntry{},
		Dependencies:       []ADOverviewDependency{},
		EventFlows:         []ADOverviewEventFlow{},
		EventSubscriptions: []ADOverviewSubscription{},
		Diagnostics:        []ADOverviewDiagnostic{},
		ActorNames:         map[string]string{},
		Concepts:           []ADOverviewConcept{},
		ConceptRelations:   []ADOverviewConceptRelation{},
		Sequences:          []ADOverviewSequence{},
		Checks:             []ADOverviewCheck{},
	}
	if len(inputs) == 0 {
		out.Reason = "项目内还没有已确认或草稿形态的结构化 AD 契约，也没有可用的分阶段设计快照"
		return out
	}

	// 全局参与者名称与已登记外部参与方索引：跨单元汇总，北向接口与事件消费方里的 actor ID 不再只查本单元。
	knownActorIDs := map[string]bool{}
	knownActorNames := map[string]bool{}
	for _, in := range inputs {
		if in.View.Design == nil {
			continue
		}
		for _, a := range in.View.Design.Actors {
			id, name := strings.TrimSpace(a.ID), strings.TrimSpace(a.Name)
			if id != "" {
				knownActorIDs[id] = true
				knownActorIDs[strings.ToUpper(id)] = true
			}
			if name != "" {
				knownActorNames[name] = true
			}
			if id != "" && name != "" {
				if _, exists := out.ActorNames[id]; !exists {
					out.ActorNames[id] = name
				}
			}
		}
	}
	isRegisteredActor := func(ref string) bool {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return false
		}
		return knownActorIDs[ref] || knownActorIDs[strings.ToUpper(ref)] || knownActorNames[ref]
	}

	// 卡片索引：key → 卡片；同一作用域内可能缺 PBC 声明，用单元本身合成一张，
	// 使组件/接口/事件仍有归属，而不是全部变成「无主」。
	cards := map[string]*ADOverviewPBC{}
	cardKeys := []string{}
	names := map[string]string{}
	unitCards := map[string][]string{}
	cardUnit := map[string]string{}
	addUnitCard := func(unit, key string) {
		if key == "" {
			return
		}
		for _, k := range unitCards[unit] {
			if k == key {
				return
			}
		}
		unitCards[unit] = append(unitCards[unit], key)
	}
	addCard := func(in ADProjectUnitInput, key, id, name, responsibility, boundary, contextID string, g *ADPBCGroup, synth bool) {
		if key == "" {
			return
		}
		stageScope := ""
		if in.View.Design != nil {
			stageScope = strings.TrimSpace(in.View.Design.StageScope)
		}
		card := &ADOverviewPBC{
			Key: key, ID: id, Unit: in.Unit, UnitName: in.UnitName,
			Name: name, Responsibility: responsibility, Boundary: boundary, ContextID: contextID,
			Source: in.Source, StageScope: stageScope, Version: in.Version, Confirmed: in.Confirmed, Authorized: in.Authorized,
			Components: []ADComponent{}, Datastores: []ADDatastore{}, Middleware: []ADMiddleware{},
			Aggregates: []ADOverviewAggregate{},
		}
		if in.View.Design != nil {
			bcNameByID := map[string]string{}
			bcSubByID := map[string]string{}
			for _, bc := range in.View.Design.BoundedContexts {
				bid := strings.TrimSpace(bc.ID)
				if bid == "" {
					continue
				}
				bcNameByID[bid] = strings.TrimSpace(bc.Name)
				bcSubByID[bid] = strings.TrimSpace(bc.SubdomainID)
			}
			otherPBCContexts := map[string]bool{}
			for _, p := range in.View.Design.PBCs {
				pid := strings.TrimSpace(p.ID)
				cid := strings.TrimSpace(p.ContextID)
				if cid != "" && pid != "" && pid != strings.TrimSpace(id) {
					otherPBCContexts[cid] = true
				}
			}
			ctxSeen := map[string]bool{}
			ctxNames := []string{}
			addCtx := func(cid string) {
				cid = strings.TrimSpace(cid)
				if cid == "" {
					return
				}
				label := bcNameByID[cid]
				if label == "" {
					label = cid
				}
				if ctxSeen[label] {
					return
				}
				ctxSeen[label] = true
				ctxNames = append(ctxNames, label)
			}
			primaryCID := strings.TrimSpace(contextID)
			if primaryCID != "" {
				if n := bcNameByID[primaryCID]; n != "" {
					card.ContextName = n
				}
				addCtx(primaryCID)
			}
			if g != nil {
				for _, agg := range g.Aggregates {
					addCtx(agg.ContextID)
				}
			}
			// 若同一子域下存在未归属其他 PBC 的同源上下文，一并归集为辅助上下文标签。
			if primarySub := bcSubByID[primaryCID]; primarySub != "" {
				extra := []string{}
				for _, bc := range in.View.Design.BoundedContexts {
					bid := strings.TrimSpace(bc.ID)
					if bid == "" || bid == primaryCID || otherPBCContexts[bid] {
						continue
					}
					if strings.TrimSpace(bc.SubdomainID) == primarySub {
						extra = append(extra, bid)
					}
				}
				sort.Strings(extra)
				for _, bid := range extra {
					addCtx(bid)
				}
			}
			if len(ctxNames) > 0 {
				card.ContextNames = ctxNames
			}
		}
		if g != nil {
			card.Components = nonNilADComponents(g.Components)
			card.Datastores = nonNilADDatastores(g.Datastores)
			card.Middleware = nonNilADMiddleware(g.Middleware)
			card.Tables = g.Tables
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
			card.Tables = in.View.Design.Tables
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
		cardUnit[key] = strings.TrimSpace(in.Unit)
		addUnitCard(strings.TrimSpace(in.Unit), key)
	}

	endpointSet := map[string]bool{}
	depSeen := map[string]bool{}
	addDep := func(d ADOverviewDependency) {
		if d.FromKey == "" || d.ToKey == "" || d.FromKey == d.ToKey {
			return
		}
		k := d.Kind + "|" + d.FromKey + "|" + d.ToKey + "|" + d.APIID + d.EventID + "|" + d.Label + "|" + d.Version
		if depSeen[k] {
			return
		}
		depSeen[k] = true
		out.Dependencies = append(out.Dependencies, d)
	}
	diagSeen := map[string]bool{}
	addDiag := func(d ADOverviewDiagnostic) {
		if d.Severity == "" {
			d.Severity = ADSeverityWarn
		}
		k := d.Code + "|" + d.Topic + "|" + d.Version + "|" + d.FromKey + "|" + d.ToKey + "|" + d.Text
		if diagSeen[k] {
			return
		}
		diagSeen[k] = true
		out.Diagnostics = append(out.Diagnostics, d)
	}
	subSeen := map[string]int{}
	addSubscription := func(sub ADOverviewSubscription) {
		key := sub.Topic + "|" + sub.Version + "|" + sub.ConsumerKey + "|" + sub.ProducerKey
		if idx, ok := subSeen[key]; ok {
			// 保留更完整的一条：声明来源带出的 SourceUnit/TargetUnit 与诊断。
			cur := &out.EventSubscriptions[idx]
			if cur.SourceUnit == "" && sub.SourceUnit != "" {
				cur.SourceUnit = sub.SourceUnit
			}
			if cur.TargetUnit == "" && sub.TargetUnit != "" {
				cur.TargetUnit = sub.TargetUnit
			}
			if cur.Diagnostic == "" && sub.Diagnostic != "" {
				cur.Diagnostic = sub.Diagnostic
			}
			if sub.Resolved && !cur.Resolved {
				cur.Resolved = true
			}
			if cur.ProducerKey == "" && sub.ProducerKey != "" {
				cur.ProducerKey, cur.ProducerID, cur.ProducerName = sub.ProducerKey, sub.ProducerID, sub.ProducerName
			}
			if cur.ConsumerKey == "" && sub.ConsumerKey != "" {
				cur.ConsumerKey, cur.ConsumerID, cur.ConsumerName = sub.ConsumerKey, sub.ConsumerID, sub.ConsumerName
			}
			return
		}
		subSeen[key] = len(out.EventSubscriptions)
		out.EventSubscriptions = append(out.EventSubscriptions, sub)
	}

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
		if in.Source == ADProjectSourceDesignDraft && name == "" {
			name = "系统设计草案"
		}
		if name == "" {
			name = unit
		}
		addCard(in, key, displayID, name, "", "", "", nil, true)
	}

	// resolveKey 先按本单元作用域解析；找不到时依次按 PBC ID、已绑定 unit ID、
	// PBC 规范名 / 绑定单元名在项目内唯一匹配，有歧义就判不了、不猜。
	resolveKey := func(unit, local string) string {
		local = strings.TrimSpace(local)
		if local == "" {
			return ""
		}
		k := scopeADKey(unit, local)
		if _, ok := cards[k]; ok {
			return k
		}
		uniqueMatch := func(pred func(*ADOverviewPBC) bool) string {
			match, n := "", 0
			for _, ck := range cardKeys {
				c := cards[ck]
				if c != nil && pred(c) {
					match = ck
					n++
				}
			}
			if n == 1 {
				return match
			}
			return ""
		}
		if hit := uniqueMatch(func(c *ADOverviewPBC) bool {
			return strings.EqualFold(strings.TrimSpace(c.ID), local) || strings.TrimSpace(c.Unit) == local
		}); hit != "" {
			return hit
		}
		if hit := uniqueMatch(func(c *ADOverviewPBC) bool {
			return strings.TrimSpace(c.Name) == local || strings.TrimSpace(c.UnitName) == local
		}); hit != "" {
			return hit
		}
		// 兼容带名称的「PBC-002 告警工单域」或「PBC-002《告警工单域》」写法。
		if hit := uniqueMatch(func(c *ADOverviewPBC) bool {
			cid := strings.TrimSpace(c.ID)
			if cid == "" {
				return false
			}
			return strings.HasPrefix(strings.ToUpper(local), strings.ToUpper(cid)+" ") ||
				strings.HasPrefix(strings.ToUpper(local), strings.ToUpper(cid)+"《")
		}); hit != "" {
			return hit
		}
		return ""
	}

	type adOverviewUnitRef struct {
		unit     string
		unitName string
	}
	// 同一次分阶段设计运行绑定多个 PBC 单元时，每个单元草稿都保留全量战略概念；
	// 先按各单元自有 PBC / 聚合声明的 contextId 汇总上下文的唯一归属单元，避免把
	// 后续 PBC 的上下文概念全部误标成首个单元名（#IL57G6）。
	runContextOwner := map[string]adOverviewUnitRef{}
	runContextAmbig := map[string]bool{}
	recordRunContextOwner := func(runOrigin, ctxID, u, uName string) {
		if runOrigin == "" || ctxID == "" || u == "" {
			return
		}
		k := runOrigin + "|" + ctxID
		if runContextAmbig[k] {
			return
		}
		if prev, ok := runContextOwner[k]; ok {
			if prev.unit != u {
				runContextAmbig[k] = true
				delete(runContextOwner, k)
			}
			return
		}
		runContextOwner[k] = adOverviewUnitRef{unit: u, unitName: uName}
	}
	for _, in := range inputs {
		u := strings.TrimSpace(in.Unit)
		design := in.View.Design
		if u == "" || design == nil {
			continue
		}
		ro := adDesignRunOriginKey(design)
		if ro == "" {
			continue
		}
		for _, p := range design.PBCs {
			recordRunContextOwner(ro, strings.TrimSpace(p.ContextID), u, in.UnitName)
		}
		for _, a := range design.Aggregates {
			recordRunContextOwner(ro, strings.TrimSpace(a.ContextID), u, in.UnitName)
		}
	}

	pubs := []adOverviewPubRec{}
	subs := []adOverviewSubRec{}
	eventDecls := []adOverviewEventDecl{}
	apiDecls := []adOverviewAPIDecl{}
	type adStrategicDepAgg struct {
		FromKey      string
		ToKey        string
		Unit         string
		HasDeclared  bool
		HasMapping   bool
		MappingKinds map[string]bool
		OtherLabels  map[string]bool
	}
	strategicDeps := map[string]*adStrategicDepAgg{}
	recordStrategicDep := func(fromKey, toKey, unit string, declared, mapping bool, mappingKind, otherLabel string) {
		if fromKey == "" || toKey == "" || fromKey == toKey {
			return
		}
		pairKey := fromKey + "\x00" + toKey
		agg := strategicDeps[pairKey]
		if agg == nil {
			agg = &adStrategicDepAgg{
				FromKey:      fromKey,
				ToKey:        toKey,
				Unit:         unit,
				MappingKinds: map[string]bool{},
				OtherLabels:  map[string]bool{},
			}
			strategicDeps[pairKey] = agg
		}
		if agg.Unit == "" && unit != "" {
			agg.Unit = unit
		}
		if declared {
			agg.HasDeclared = true
		}
		if mapping {
			agg.HasMapping = true
			if cn := adContextMappingKindCN(mappingKind); cn != "" {
				agg.MappingKinds[cn] = true
			}
		}
		if ol := strings.TrimSpace(otherLabel); ol != "" {
			agg.OtherLabels[ol] = true
		}
	}
	runConceptKey := map[string]string{}
	runConceptIdx := map[string]int{}
	runConceptRelSeen := map[string]bool{}
	runSeqSeen := map[string]bool{}

	// 第二遍：接口/事件/依赖/概念/时序/检查。
	for _, in := range inputs {
		unit := strings.TrimSpace(in.Unit)
		view := in.View
		design := view.Design
		if design == nil && len(view.PBCGroups) == 0 {
			continue
		}
		// 2) 入口关系：南北向接口的端/外部系统 → 提供方 PBC。
		//    consumers 为空（或全空白）时回落到一个明确的「未登记端」占位节点，
		//    不丢整条入口、也不伪造具体端名；若误填了内部 PBC ID（非角色），
		//    归入 PBC 间接口调用而不是渲染成顶层端节点。
		for _, a := range view.APIs.NorthSouth {
			providerKey := resolveKey(unit, a.ProviderPBCID)
			if _, ok := cards[providerKey]; !ok {
				continue
			}
			extConsumers := []string{}
			for _, c := range a.Consumers {
				c = strings.TrimSpace(c)
				if c == "" {
					continue
				}
				if _, isActor := out.ActorNames[c]; !isActor {
					if fromKey := resolveKey(unit, c); fromKey != "" {
						if _, ok := cards[fromKey]; ok {
							addDep(ADOverviewDependency{
								Kind: "api", FromKey: fromKey, FromName: names[fromKey],
								ToKey: providerKey, ToName: names[providerKey],
								Label: strings.TrimSpace(a.Method + " " + a.Path), Method: a.Method, Path: a.Path,
								Unit: unit, APIID: a.ID,
							})
							continue
						}
					}
				}
				extConsumers = append(extConsumers, c)
			}
			if len(extConsumers) == 0 {
				endpointSet[ADOverviewUnregisteredEndpoint] = true
				out.EntryEdges = append(out.EntryEdges, ADOverviewEntry{
					Endpoint: ADOverviewUnregisteredEndpoint, APIID: a.ID, Name: a.Name,
					Method: a.Method, Path: a.Path,
					ProviderKey: providerKey, ProviderName: names[providerKey],
					ProviderID: a.ProviderPBCID, ProviderComponentID: a.ProviderComponentID,
					Unit: unit, Direction: a.Direction,
					UnregisteredConsumer: true,
				})
				continue
			}
			for _, consumer := range extConsumers {
				display := consumer
				if n, ok := out.ActorNames[consumer]; ok && n != "" {
					display = n
				}
				endpointSet[display] = true
				out.EntryEdges = append(out.EntryEdges, ADOverviewEntry{
					Endpoint: display, APIID: a.ID, Name: a.Name, Method: a.Method, Path: a.Path,
					ProviderKey: providerKey, ProviderName: names[providerKey],
					ProviderID: a.ProviderPBCID, ProviderComponentID: a.ProviderComponentID,
					ConsumerID: consumer, Unit: unit, Direction: a.Direction,
				})
			}
		}
		// 3) 东西向接口：caller PBC → provider PBC（先本单元，再跨单元唯一匹配）；
		//    消费方不是项目内 PBC 时视为外部后端系统集成（保留 Direction=east_west，不混入南北向端列表）。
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
						display := caller
						if n, ok := out.ActorNames[caller]; ok && n != "" {
							display = n
						}
						out.EntryEdges = append(out.EntryEdges, ADOverviewEntry{
							Endpoint: display, APIID: a.ID, Name: a.Name, Method: a.Method, Path: a.Path,
							ProviderKey: providerKey, ProviderName: names[providerKey],
							ProviderID: a.ProviderPBCID, ProviderComponentID: a.ProviderComponentID,
							ConsumerID: caller, Unit: unit, Direction: a.Direction,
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
		// 4) 事件：收集发布与消费证据，跨单元按 Topic + 版本统一归并。
		for _, e := range view.Events.Published {
			topic := strings.TrimSpace(e.Topic)
			if topic == "" {
				continue
			}
			version := strings.TrimSpace(e.Version)
			producerKey := resolveKey(unit, e.ProducerPBCID)
			if producerKey != "" {
				pubs = append(pubs, adOverviewPubRec{
					Unit: unit, ProducerKey: producerKey, ProducerID: strings.TrimSpace(e.ProducerPBCID),
					ProducerName: names[producerKey], Topic: topic, Version: version,
					EventID: e.ID, Payload: e.Payload, Schema: e.Schema,
				})
			} else if strings.TrimSpace(e.ProducerPBCID) != "" {
				addDiag(ADOverviewDiagnostic{
					Code: "EVENT_PRODUCER_UNKNOWN", Topic: topic, Version: version,
					Severity: ADSeverityWarn, Unit: unit,
					Text: "事件 " + topic + " 的发布方 " + e.ProducerPBCID + " 无法解析为项目内 PBC",
				})
			}
			for _, cID := range e.Consumers {
				cID = strings.TrimSpace(cID)
				if cID == "" {
					continue
				}
				consumerKey := resolveKey(unit, cID)
				if _, ok := cards[consumerKey]; !ok {
					// 已在宏观 AD / BRD 中登记的外部参与方/外部系统（如 ACT-018）属于合法外部通知/集成消费方，
					// 不误报为 EVENT_CONSUMER_UNKNOWN；仅对既非已知 PBC 又非已登记 Actor 的未知消费方报诊断。
					if isRegisteredActor(cID) {
						continue
					}
					addDiag(ADOverviewDiagnostic{
						Code: "EVENT_CONSUMER_UNKNOWN", Topic: topic, Version: version,
						Severity: ADSeverityWarn, Unit: unit,
						Text: "事件 " + topic + " 的消费方 " + cID + " 无法解析为项目内 PBC 或已登记外部参与方",
					})
					continue
				}
				subs = append(subs, adOverviewSubRec{
					Unit: unit, ConsumerKey: consumerKey, ConsumerID: cID,
					ConsumerName: names[consumerKey], Topic: topic, Version: version,
					EventID: e.ID, Payload: e.Payload, Schema: e.Schema,
				})
			}
		}
		for _, e := range view.Events.Subscribed {
			topic := strings.TrimSpace(e.Topic)
			if topic == "" {
				continue
			}
			version := strings.TrimSpace(e.Version)
			// 某些契约把生产者写在订阅条目上；没有发布条目时也能对上两端。
			if p := strings.TrimSpace(e.ProducerPBCID); p != "" {
				if pKey := resolveKey(unit, p); pKey != "" {
					pubs = append(pubs, adOverviewPubRec{
						Unit: unit, ProducerKey: pKey, ProducerID: p,
						ProducerName: names[pKey], Topic: topic, Version: version,
						EventID: e.ID, Payload: e.Payload, Schema: e.Schema,
					})
				}
			}
			consumers := []string{}
			for _, cID := range e.Consumers {
				if cID = strings.TrimSpace(cID); cID != "" {
					consumers = append(consumers, cID)
				}
			}
			// 单 PBC 单元的订阅条目若未重复填 consumers，默认归属本单元唯一 PBC，确保跨 PBC 发布/订阅双向可连线。
			if len(consumers) == 0 && len(unitCards[unit]) == 1 {
				if c := cards[unitCards[unit][0]]; c != nil && strings.TrimSpace(c.ID) != "" {
					consumers = append(consumers, strings.TrimSpace(c.ID))
				}
			}
			if len(consumers) == 0 {
				addDiag(ADOverviewDiagnostic{
					Code: "EVENT_CONSUMER_UNKNOWN", Topic: topic, Version: version,
					Severity: ADSeverityWarn, Unit: unit,
					Text: "订阅事件 " + topic + " 没有登记消费方 PBC",
				})
				continue
			}
			for _, cID := range consumers {
				consumerKey := resolveKey(unit, cID)
				if _, ok := cards[consumerKey]; !ok {
					if isRegisteredActor(cID) {
						continue
					}
					addDiag(ADOverviewDiagnostic{
						Code: "EVENT_CONSUMER_UNKNOWN", Topic: topic, Version: version,
						Severity: ADSeverityWarn, Unit: unit,
						Text: "订阅事件 " + topic + " 的消费方 " + cID + " 无法解析为项目内 PBC 或已登记外部参与方",
					})
					continue
				}
				subs = append(subs, adOverviewSubRec{
					Unit: unit, ConsumerKey: consumerKey, ConsumerID: cID,
					ConsumerName: names[consumerKey], Topic: topic, Version: version,
					EventID: e.ID, Payload: e.Payload, Schema: e.Schema,
				})
			}
		}
		// 5) 显式 PBC 依赖与宏观上下文映射统一按「下游/依赖方 fromKey → 上游/被依赖方 toKey」归并去重：
		//    - DependsOnPBCIDs：当前 PBC（依赖方）→ 目标 PBC（被依赖方）；
		//    - ContextMappings：DDD 中 FromContextID 为上游（提供方）、ToContextID 为下游（消费方/依赖方），
		//      下游依赖上游，因此统一折算为 toContextId 对应 PBC（fromKey）→ fromContextId 对应 PBC（toKey），
		//      消除同一对 PBC 生成反向重复边，并保留更丰富的中文映射模式标签。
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
				recordStrategicDep(fromKey, toKey, unit, true, false, "", "")
			}
		}
		if design != nil && len(design.ContextMappings) > 0 {
			ctxToCards := map[string][]string{}
			for _, ck := range cardKeys {
				if cid := strings.TrimSpace(cards[ck].ContextID); cid != "" {
					ctxToCards[cid] = append(ctxToCards[cid], ck)
				}
			}
			for _, m := range design.ContextMappings {
				upstreamCtx := strings.TrimSpace(m.FromContextID)
				downstreamCtx := strings.TrimSpace(m.ToContextID)
				if upstreamCtx == "" || downstreamCtx == "" || upstreamCtx == downstreamCtx {
					continue
				}
				for _, fk := range ctxToCards[downstreamCtx] {
					for _, tk := range ctxToCards[upstreamCtx] {
						if fk == tk {
							continue
						}
						recordStrategicDep(fk, tk, unit, false, true, m.Kind, "")
					}
				}
			}
		}
		if design != nil {
			for _, dep := range design.Dependencies {
				targetUnit := strings.TrimSpace(dep.Unit)
				ref := strings.TrimSpace(dep.Ref)
				if targetUnit == "" || ref == "" {
					continue
				}
				switch dep.Kind {
				case ADDepAPI:
					method, path, norm := adOverviewSplitAPIRef(ref)
					apiDecls = append(apiDecls, adOverviewAPIDecl{
						SourceUnit: unit, TargetUnit: targetUnit, Kind: dep.Kind,
						Ref: ref, Method: method, Path: path, Norm: norm,
					})
				case ADDepEvent:
					eventDecls = append(eventDecls, adOverviewEventDecl{
						SourceUnit: unit, TargetUnit: targetUnit, Topic: strings.Trim(ref, "`"),
					})
				default:
					// 不认识的依赖类型按声明依赖保留，不冒充接口或事件。
					if toKeys := matchTargetCards(cards, cardKeys, targetUnit); len(toKeys) > 0 {
						fromKeys := unitCards[unit]
						if len(fromKeys) == 1 {
							recordStrategicDep(fromKeys[0], toKeys[0], unit, true, false, "", ref)
						}
					}
				}
			}
		}
		// 6) 概念与概念关系：带上限界上下文/领域名称与来源定位，供图形视图分区与抽屉使用。
		//    来自同一次分阶段设计运行（design-run:<runId>/...）的多单元绑定草稿保留了全量概念，
		//    按同一次运行 + 概念 ID 去重，避免 N 个绑定单元把概念模型放大 N 倍；手工单元不受影响。
		runOrigin := adDesignRunOriginKey(design)
		contextNames := map[string]string{}
		domainNames := map[string]string{}
		if design != nil {
			for _, x := range design.BoundedContexts {
				if id := strings.TrimSpace(x.ID); id != "" {
					contextNames[id] = x.Name
				}
			}
			for _, x := range design.Domains {
				if id := strings.TrimSpace(x.ID); id != "" {
					domainNames[id] = x.Name
				}
			}
		}
		for _, c := range view.Concepts {
			ownerUnit, ownerUnitName := unit, in.UnitName
			if runOrigin != "" {
				ctxID := strings.TrimSpace(c.ContextID)
				if owner, ok := runContextOwner[runOrigin+"|"+ctxID]; ok {
					ownerUnit, ownerUnitName = owner.unit, owner.unitName
				} else if ctxID != "" && len(runContextOwner) > 0 {
					// 宏观同源运行中未归属到单一 PBC 的共享/项目级上下文，留空归属为系统级上下文，
					// 避免在遍历首个单元时被误标成首个 PBC 名称（#IL5VF2）。
					ownerUnit, ownerUnitName = "", ""
				}
			}
			key := scopeADKey(ownerUnit, c.ID)
			if key == "" {
				key = scopeADKey(ownerUnit, c.Name)
			}
			var src *ADSourceLoc
			if c.Source != nil {
				copied := *c.Source
				src = &copied
			}
			item := ADOverviewConcept{
				Key: key, ID: c.ID, Name: c.Name, Definition: c.Definition, Color: c.Color,
				ContextID: c.ContextID, ContextName: contextNames[strings.TrimSpace(c.ContextID)],
				DomainID: c.DomainID, DomainName: domainNames[strings.TrimSpace(c.DomainID)],
				Unit: ownerUnit, UnitName: ownerUnitName,
				Provenance: c.Provenance, Source: src,
			}
			if runOrigin != "" && strings.TrimSpace(c.ID) != "" {
				rk := runOrigin + "|" + strings.TrimSpace(c.ID)
				if idx, dup := runConceptIdx[rk]; dup {
					// 优先保留归属单元自身的最新编辑（例如补录四色语义），
					// 若原条目缺色而当前单元带有效四色也一并补上。
					cur := &out.Concepts[idx]
					if unit == ownerUnit {
						if strings.TrimSpace(item.Color) != "" {
							cur.Color = item.Color
						}
						if strings.TrimSpace(item.Definition) != "" {
							cur.Definition = item.Definition
						}
						if cur.ContextName == "" {
							cur.ContextName = item.ContextName
						}
						if cur.DomainName == "" {
							cur.DomainName = item.DomainName
						}
					} else if strings.TrimSpace(cur.Color) == "" && strings.TrimSpace(item.Color) != "" {
						cur.Color = item.Color
					}
					continue
				}
				runConceptKey[rk] = key
				runConceptIdx[rk] = len(out.Concepts)
			}
			out.Concepts = append(out.Concepts, item)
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
			if runOrigin != "" {
				if rk := strings.TrimSpace(r.ID); rk != "" {
					dedupKey := runOrigin + "|" + rk
					if runConceptRelSeen[dedupKey] {
						continue
					}
					runConceptRelSeen[dedupKey] = true
				}
				if ck, ok := runConceptKey[runOrigin+"|"+strings.TrimSpace(r.FromConceptID)]; ok {
					from = ck
				}
				if ck, ok := runConceptKey[runOrigin+"|"+strings.TrimSpace(r.ToConceptID)]; ok {
					to = ck
				}
			}
			out.ConceptRelations = append(out.ConceptRelations, ADOverviewConceptRelation{
				ID: r.ID, FromKey: from, FromName: conceptNames[r.FromConceptID],
				ToKey: to, ToName: conceptNames[r.ToConceptID], Kind: r.Kind, CnLabel: r.CnLabel, Unit: unit,
			})
		}
		// 7) 跨域时序（系统级）：附上每条消息的接口/事件映射与可追溯 AT。
		var designNames map[string]string
		if design != nil {
			designNames = adDesignParticipantNames(*design)
		}
		for _, s := range view.Sequences.System {
			if runOrigin != "" && strings.TrimSpace(s.ID) != "" {
				sk := runOrigin + "|" + strings.TrimSpace(s.ID)
				if runSeqSeen[sk] {
					continue
				}
				runSeqSeen[sk] = true
			}
			msgs := s.Messages
			if msgs == nil {
				msgs = []ADSequenceMessage{}
			}
			nameCopy := map[string]string{}
			for k, v := range out.ActorNames {
				nameCopy[k] = v
			}
			for k, v := range designNames {
				if v != "" {
					nameCopy[k] = v
				}
			}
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
				UnitName: in.UnitName, ScenarioID: s.ScenarioID, Messages: msgs,
				Details: adOverviewSequenceDetails(design, msgs), Names: nameCopy,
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

	// 6a) 输出合并去重后的跨 PBC 战略依赖（按 pairKey 确定性排序）。
	if len(strategicDeps) > 0 {
		pairKeys := make([]string, 0, len(strategicDeps))
		for pk := range strategicDeps {
			pairKeys = append(pairKeys, pk)
		}
		sort.Strings(pairKeys)
		for _, pk := range pairKeys {
			agg := strategicDeps[pk]
			lbl := "战略依赖"
			if len(agg.MappingKinds) > 0 {
				kinds := make([]string, 0, len(agg.MappingKinds))
				for k := range agg.MappingKinds {
					kinds = append(kinds, k)
				}
				sort.Strings(kinds)
				lbl = "战略依赖 · " + strings.Join(kinds, "、")
			} else if len(agg.OtherLabels) > 0 {
				others := make([]string, 0, len(agg.OtherLabels))
				for o := range agg.OtherLabels {
					others = append(others, o)
				}
				sort.Strings(others)
				lbl = strings.Join(others, "、")
			} else if agg.HasMapping {
				lbl = "战略依赖 · 上下文映射"
			} else if agg.HasDeclared {
				lbl = "战略依赖 · 声明依赖"
			}
			addDep(ADOverviewDependency{
				Kind: "depends_on", FromKey: agg.FromKey, FromName: names[agg.FromKey],
				ToKey: agg.ToKey, ToName: names[agg.ToKey], Label: lbl, Unit: agg.Unit,
			})
		}
	}

	// 6b) 单元级 API 依赖：按「项目 → 单元 → 契约」解析提供方接口，
	//     调用方 → 提供方保留真实双向调用，解析不了就写诊断、不落猜测边。
	for _, decl := range apiDecls {
		targetCards := matchTargetCards(cards, cardKeys, decl.TargetUnit)
		if len(targetCards) == 0 {
			addDiag(ADOverviewDiagnostic{
				Code: "DEP_API_UNRESOLVED", Topic: decl.Ref, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, Text: "依赖目标单元 " + decl.TargetUnit + " 不在项目内，接口 " + decl.Ref + " 无法解析",
			})
			continue
		}
		targetCardSet := map[string]bool{}
		targetUnits := map[string]bool{}
		for _, ck := range targetCards {
			targetCardSet[ck] = true
			targetUnits[cardUnit[ck]] = true
		}
		providers := map[string]string{} // provider card key -> api ID
		for _, in := range inputs {
			inUnit := strings.TrimSpace(in.Unit)
			if !targetUnits[inUnit] || in.View.Design == nil {
				continue
			}
			for _, a := range in.View.Design.APIs {
				norm := adOverviewNormAPI(a.Method, a.Path)
				if norm != decl.Norm && strings.TrimSpace(a.Name) != decl.Ref && strings.TrimSpace(a.ID) != decl.Ref {
					continue
				}
				pk := resolveKey(inUnit, a.ProviderPBCID)
				if pk == "" {
					if len(targetCards) == 1 {
						pk = targetCards[0]
					}
				}
				if pk == "" || !targetCardSet[pk] {
					continue
				}
				if _, exists := providers[pk]; !exists {
					providers[pk] = a.ID
				}
			}
		}
		if len(providers) == 0 {
			addDiag(ADOverviewDiagnostic{
				Code: "DEP_API_UNRESOLVED", Topic: decl.Ref, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, Text: "依赖目标单元 " + decl.TargetUnit + " 的契约里找不到接口 " + decl.Ref,
			})
			continue
		}
		if len(providers) > 1 {
			addDiag(ADOverviewDiagnostic{
				Code: "DEP_TARGET_AMBIGUOUS", Topic: decl.Ref, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, Text: "接口 " + decl.Ref + " 在目标单元 " + decl.TargetUnit + " 的多个 PBC 里提供，无法确定提供方",
			})
			continue
		}
		sourceKeys := unitCards[decl.SourceUnit]
		if len(sourceKeys) != 1 {
			addDiag(ADOverviewDiagnostic{
				Code: "DEP_CALLER_AMBIGUOUS", Topic: decl.Ref, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, Text: "单元 " + decl.SourceUnit + " 有多个 PBC，依赖 " + decl.Ref + " 无法确定调用方 PBC",
			})
			continue
		}
		for providerKey, apiID := range providers {
			addDep(ADOverviewDependency{
				Kind: "api", FromKey: sourceKeys[0], FromName: names[sourceKeys[0]],
				ToKey: providerKey, ToName: names[providerKey],
				Label: decl.Ref, Method: decl.Method, Path: decl.Path,
				Unit: decl.SourceUnit, APIID: apiID,
			})
		}
	}

	// 6c) 单元级事件依赖：解析为「订阅依赖」，同主题生产者 / 消费者证据进入事件流归并。
	pubsByUnitTopic := map[string]map[string][]adOverviewPubRec{}
	for _, pub := range pubs {
		if pubsByUnitTopic[pub.Unit] == nil {
			pubsByUnitTopic[pub.Unit] = map[string][]adOverviewPubRec{}
		}
		pubsByUnitTopic[pub.Unit][pub.Topic] = append(pubsByUnitTopic[pub.Unit][pub.Topic], pub)
	}
	subsByUnitTopic := map[string]map[string][]adOverviewSubRec{}
	for _, sub := range subs {
		if subsByUnitTopic[sub.Unit] == nil {
			subsByUnitTopic[sub.Unit] = map[string][]adOverviewSubRec{}
		}
		subsByUnitTopic[sub.Unit][sub.Topic] = append(subsByUnitTopic[sub.Unit][sub.Topic], sub)
	}
	for _, decl := range eventDecls {
		topic := strings.TrimSpace(decl.Topic)
		if topic == "" {
			continue
		}
		targetPubs := dedupePubs(pubsByUnitTopic[decl.TargetUnit][topic])
		if len(targetPubs) == 0 {
			if targetCards := matchTargetCards(cards, cardKeys, decl.TargetUnit); len(targetCards) > 0 {
				tSet := map[string]bool{}
				for _, ck := range targetCards {
					tSet[ck] = true
				}
				matched := []adOverviewPubRec{}
				for _, pub := range pubs {
					if pub.Topic == topic && tSet[pub.ProducerKey] {
						matched = append(matched, pub)
					}
				}
				targetPubs = dedupePubs(matched)
			}
		}
		// 先找声明消费方：源单元里同主题的订阅条目；没有时只有源单元唯一 PBC 才回落。
		consumerKeys := []string{}
		consumerIDs := []string{}
		for _, sub := range subsByUnitTopic[decl.SourceUnit][topic] {
			consumerKeys = append(consumerKeys, sub.ConsumerKey)
			consumerIDs = append(consumerIDs, sub.ConsumerID)
		}
		if len(consumerKeys) == 0 && len(unitCards[decl.SourceUnit]) == 1 {
			consumerKeys = append(consumerKeys, unitCards[decl.SourceUnit][0])
			consumerIDs = append(consumerIDs, unitCards[decl.SourceUnit][0])
		}
		if len(consumerKeys) == 0 {
			addDiag(ADOverviewDiagnostic{
				Code: "EVENT_SUBSCRIPTION_UNRESOLVED", Topic: topic, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, Text: "单元 " + decl.SourceUnit + " 依赖事件 " + topic + "，但找不到消费方 PBC",
			})
			addSubscription(ADOverviewSubscription{
				Topic: topic, Unit: decl.SourceUnit, SourceUnit: decl.SourceUnit, TargetUnit: decl.TargetUnit,
				Resolved: false, Diagnostic: "找不到消费方 PBC",
			})
			continue
		}
		if len(targetPubs) == 0 {
			addDiag(ADOverviewDiagnostic{
				Code: "EVENT_PRODUCER_UNKNOWN", Topic: topic, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, FromKey: decl.SourceUnit, ToKey: decl.TargetUnit,
				Text: "事件 " + topic + " 在目标单元 " + decl.TargetUnit + " 的契约里没有发布方",
			})
			for i, ck := range consumerKeys {
				cid := ""
				if i < len(consumerIDs) {
					cid = consumerIDs[i]
				}
				addSubscription(ADOverviewSubscription{
					Topic: topic, ConsumerKey: ck, ConsumerID: cid, ConsumerName: names[ck],
					Unit: decl.SourceUnit, SourceUnit: decl.SourceUnit, TargetUnit: decl.TargetUnit,
					Resolved: false, Diagnostic: "目标单元契约里没有发布方",
				})
			}
			continue
		}
		if len(targetPubs) > 1 {
			addDiag(ADOverviewDiagnostic{
				Code: "EVENT_PRODUCER_CONFLICT", Topic: topic, Severity: ADSeverityWarn,
				Unit: decl.SourceUnit, FromKey: decl.SourceUnit, ToKey: decl.TargetUnit,
				Text: "事件 " + topic + " 在目标单元 " + decl.TargetUnit + " 有多个发布方，无法确定唯一生产者",
			})
			continue
		}
		prod := targetPubs[0]
		for _, ck := range consumerKeys {
			var foundSub *adOverviewSubRec
			for i := range subs {
				if subs[i].Unit == decl.SourceUnit && subs[i].Topic == topic && subs[i].ConsumerKey == ck {
					foundSub = &subs[i]
					break
				}
			}
			if foundSub == nil {
				subs = append(subs, adOverviewSubRec{
					Unit: decl.SourceUnit, ConsumerKey: ck, ConsumerID: ck, ConsumerName: names[ck],
					Topic: topic, Version: prod.Version, EventID: prod.EventID,
					SourceUnit: decl.SourceUnit, TargetUnit: decl.TargetUnit,
				})
				if subsByUnitTopic[decl.SourceUnit] == nil {
					subsByUnitTopic[decl.SourceUnit] = map[string][]adOverviewSubRec{}
				}
				subsByUnitTopic[decl.SourceUnit][topic] = append(subsByUnitTopic[decl.SourceUnit][topic], adOverviewSubRec{
					Unit: decl.SourceUnit, ConsumerKey: ck, ConsumerID: ck, ConsumerName: names[ck],
					Topic: topic, Version: prod.Version, EventID: prod.EventID,
					SourceUnit: decl.SourceUnit, TargetUnit: decl.TargetUnit,
				})
			} else {
				if foundSub.Version == "" {
					foundSub.Version = prod.Version
				}
				foundSub.SourceUnit, foundSub.TargetUnit = decl.SourceUnit, decl.TargetUnit
			}
			addSubscription(ADOverviewSubscription{
				Topic: topic, Version: prod.Version,
				ConsumerKey: ck, ConsumerID: ck, ConsumerName: names[ck],
				ProducerKey: prod.ProducerKey, ProducerID: prod.ProducerID, ProducerName: prod.ProducerName,
				Unit: decl.SourceUnit, SourceUnit: decl.SourceUnit, TargetUnit: decl.TargetUnit,
				EventID: prod.EventID, Resolved: true,
			})
		}
	}

	// 跨域事件流：按生产者、消费者、Topic 和版本区分。
	//   - 一个 (producer, consumer, topic, version) 只有一条有向事件流；
	//   - 一对多消费保留每个消费者一条；真实反向事件（不同 topic 或不同版本）各自保留；
	//   - 同 topic/version 多个生产者是冲突，写诊断、不猜；
	//   - 只有消费者没有生产者写诊断，不补造生产者。
	pubsByTopicVer := map[string]map[string]map[string]adOverviewPubRec{}
	for _, pub := range pubs {
		if pub.Topic == "" || pub.ProducerKey == "" {
			continue
		}
		if pubsByTopicVer[pub.Topic] == nil {
			pubsByTopicVer[pub.Topic] = map[string]map[string]adOverviewPubRec{}
		}
		if pubsByTopicVer[pub.Topic][pub.Version] == nil {
			pubsByTopicVer[pub.Topic][pub.Version] = map[string]adOverviewPubRec{}
		}
		cur, exists := pubsByTopicVer[pub.Topic][pub.Version][pub.ProducerKey]
		if !exists {
			pubsByTopicVer[pub.Topic][pub.Version][pub.ProducerKey] = pub
		} else {
			if cur.EventID == "" && pub.EventID != "" {
				cur.EventID = pub.EventID
			}
			if cur.Payload == "" && pub.Payload != "" {
				cur.Payload = pub.Payload
			}
			if cur.Schema == "" && pub.Schema != "" {
				cur.Schema = pub.Schema
			}
			pubsByTopicVer[pub.Topic][pub.Version][pub.ProducerKey] = cur
		}
	}
	subsByTopicVer := map[string]map[string]map[string]adOverviewSubRec{}
	for _, sub := range subs {
		if sub.Topic == "" || sub.ConsumerKey == "" {
			continue
		}
		if subsByTopicVer[sub.Topic] == nil {
			subsByTopicVer[sub.Topic] = map[string]map[string]adOverviewSubRec{}
		}
		if subsByTopicVer[sub.Topic][sub.Version] == nil {
			subsByTopicVer[sub.Topic][sub.Version] = map[string]adOverviewSubRec{}
		}
		if _, exists := subsByTopicVer[sub.Topic][sub.Version][sub.ConsumerKey]; !exists {
			subsByTopicVer[sub.Topic][sub.Version][sub.ConsumerKey] = sub
		}
	}
	topics := make([]string, 0, len(pubsByTopicVer))
	for t := range pubsByTopicVer {
		topics = append(topics, t)
	}
	for t := range subsByTopicVer {
		if _, ok := pubsByTopicVer[t]; !ok {
			topics = append(topics, t)
		}
	}
	sort.Strings(topics)
	flowSeen := map[string]bool{}
	for _, topic := range topics {
		versions := []string{}
		verSeen := map[string]bool{}
		for v := range pubsByTopicVer[topic] {
			verSeen[v] = true
			versions = append(versions, v)
		}
		for v := range subsByTopicVer[topic] {
			if !verSeen[v] {
				verSeen[v] = true
				versions = append(versions, v)
			}
		}
		// 订阅未写版本、发布方只有唯一版本时跟随该版本（按版本区分，不合并不同版本）。
		if len(versions) == 1 && versions[0] != "" {
			if _, hasEmpty := subsByTopicVer[topic][""]; hasEmpty {
				if subsByTopicVer[topic][versions[0]] == nil {
					subsByTopicVer[topic][versions[0]] = map[string]adOverviewSubRec{}
				}
				for ck, sub := range subsByTopicVer[topic][""] {
					sub.Version = versions[0]
					subsByTopicVer[topic][versions[0]][ck] = sub
				}
				delete(subsByTopicVer[topic], "")
				versions = []string{versions[0]}
			}
		}
		if len(versions) > 1 {
			if _, hasEmpty := subsByTopicVer[topic][""]; hasEmpty {
				addDiag(ADOverviewDiagnostic{
					Code: "EVENT_VERSION_AMBIGUOUS", Topic: topic, Severity: ADSeverityWarn,
					Text: "事件 " + topic + " 有多个版本，未标版本的订阅无法唯一匹配",
				})
			}
		}
		sort.Strings(versions)
		for _, ver := range versions {
			prodMap := pubsByTopicVer[topic][ver]
			consMap := subsByTopicVer[topic][ver]
			if len(consMap) == 0 {
				continue
			}
			// 按消费者解析唯一生产者：
			//   1) 同单元若已有本地发布方，先按本地成对（避免两份同主题契约把图连成完全图）；
			//   2) 否则在项目内找发布方：唯一才连边，多个写冲突诊断，零个写未知生产者。
			consumerKeys := make([]string, 0, len(consMap))
			for k := range consMap {
				consumerKeys = append(consumerKeys, k)
			}
			sort.Strings(consumerKeys)
			for _, ck := range consumerKeys {
				cons := consMap[ck]
				candidates := []adOverviewPubRec{}
				for _, p := range prodMap {
					if strings.TrimSpace(p.Unit) == strings.TrimSpace(cons.Unit) {
						candidates = append(candidates, p)
					}
				}
				if len(candidates) != 1 {
					// 本地没有或本地有歧义时，再在项目内找交叉单元发布方。
					if len(candidates) == 0 {
						for _, p := range prodMap {
							candidates = append(candidates, p)
						}
					}
				}
				sort.SliceStable(candidates, func(i, j int) bool {
					if candidates[i].ProducerKey != candidates[j].ProducerKey {
						return candidates[i].ProducerKey < candidates[j].ProducerKey
					}
					return candidates[i].Unit < candidates[j].Unit
				})
				if len(candidates) == 0 {
					addDiag(ADOverviewDiagnostic{
						Code: "EVENT_PRODUCER_UNKNOWN", Topic: topic, Version: ver,
						Severity: ADSeverityWarn, Unit: cons.Unit,
						Text: "事件 " + topic + " 的消费方 " + cons.ConsumerName + " 找不到项目内发布方",
					})
					addSubscription(ADOverviewSubscription{
						Topic: topic, Version: ver, ConsumerKey: cons.ConsumerKey, ConsumerID: cons.ConsumerID,
						ConsumerName: cons.ConsumerName, Unit: cons.Unit, SourceUnit: cons.SourceUnit, TargetUnit: cons.TargetUnit,
						Resolved: false, Diagnostic: "项目内找不到发布方",
					})
					continue
				}
				if len(candidates) > 1 {
					keys := []string{}
					for _, p := range candidates {
						keys = append(keys, p.ProducerKey)
					}
					addDiag(ADOverviewDiagnostic{
						Code: "EVENT_PRODUCER_CONFLICT", Topic: topic, Version: ver,
						Severity: ADSeverityWarn, Unit: cons.Unit,
						Text: "事件 " + topic + " 的消费方 " + cons.ConsumerName + " 找到多个发布方（" + strings.Join(keys, "、") + "），无法确定唯一事件流",
					})
					addSubscription(ADOverviewSubscription{
						Topic: topic, Version: ver, ConsumerKey: cons.ConsumerKey, ConsumerID: cons.ConsumerID,
						ConsumerName: cons.ConsumerName, Unit: cons.Unit, SourceUnit: cons.SourceUnit, TargetUnit: cons.TargetUnit,
						Resolved: false, Diagnostic: "事件生产者冲突",
					})
					continue
				}
				prod := candidates[0]
				if cons.ConsumerKey == prod.ProducerKey {
					continue // 自消费不是跨域事件流
				}
				key := prod.ProducerKey + "|" + cons.ConsumerKey + "|" + topic + "|" + ver
				if !flowSeen[key] {
					flowSeen[key] = true
					out.EventFlows = append(out.EventFlows, ADOverviewEventFlow{
						Topic: topic, Version: ver,
						ProducerKey: prod.ProducerKey, ProducerID: prod.ProducerID,
						ProducerName: prod.ProducerName, ProducerUnit: prod.Unit,
						ConsumerKey: cons.ConsumerKey, ConsumerID: cons.ConsumerID,
						ConsumerName: cons.ConsumerName, ConsumerUnit: cons.Unit,
						Unit: prod.Unit, EventID: prod.EventID, Payload: prod.Payload, Schema: prod.Schema,
					})
					addDep(ADOverviewDependency{
						Kind: "event", FromKey: prod.ProducerKey, FromName: prod.ProducerName,
						ToKey: cons.ConsumerKey, ToName: cons.ConsumerName, Label: topic,
						Topic: topic, Version: ver, Unit: prod.Unit, EventID: prod.EventID,
					})
				}
				addSubscription(ADOverviewSubscription{
					Topic: topic, Version: ver,
					ConsumerKey: cons.ConsumerKey, ConsumerID: cons.ConsumerID, ConsumerName: cons.ConsumerName,
					ProducerKey: prod.ProducerKey, ProducerID: prod.ProducerID, ProducerName: prod.ProducerName,
					Unit: cons.Unit, SourceUnit: cons.SourceUnit, TargetUnit: cons.TargetUnit,
					EventID: cons.EventID, Resolved: true,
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
		if a.FromKey != b.FromKey {
			return a.FromKey < b.FromKey
		}
		if a.ToKey != b.ToKey {
			return a.ToKey < b.ToKey
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		return a.Version < b.Version
	})
	sort.SliceStable(out.EventFlows, func(i, j int) bool {
		a, b := out.EventFlows[i], out.EventFlows[j]
		if a.Topic != b.Topic {
			return a.Topic < b.Topic
		}
		if a.Version != b.Version {
			return a.Version < b.Version
		}
		if a.ProducerKey != b.ProducerKey {
			return a.ProducerKey < b.ProducerKey
		}
		return a.ConsumerKey < b.ConsumerKey
	})
	sort.SliceStable(out.EventSubscriptions, func(i, j int) bool {
		a, b := out.EventSubscriptions[i], out.EventSubscriptions[j]
		if a.Topic != b.Topic {
			return a.Topic < b.Topic
		}
		if a.Version != b.Version {
			return a.Version < b.Version
		}
		if a.ConsumerKey != b.ConsumerKey {
			return a.ConsumerKey < b.ConsumerKey
		}
		return a.ProducerKey < b.ProducerKey
	})
	sort.SliceStable(out.Diagnostics, func(i, j int) bool {
		a, b := out.Diagnostics[i], out.Diagnostics[j]
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Topic != b.Topic {
			return a.Topic < b.Topic
		}
		return a.Text < b.Text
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
		Subscriptions: len(out.EventSubscriptions), Diagnostics: len(out.Diagnostics),
	}
	for _, c := range out.Checks {
		if c.Severity == ADSeverityBlock {
			out.Summary.Blocking++
		}
	}
	out.Available = len(out.PBCs) > 0 || len(out.Concepts) > 0 || len(out.Sequences) > 0 ||
		len(out.Dependencies) > 0 || len(out.EntryEdges) > 0 || len(out.EventFlows) > 0
	if !out.Available {
		out.Reason = "结构化 AD 契约里没有可汇总的 PBC、接口、事件或概念"
	}
	return out
}

// adDesignRunOriginPrefix 提取分阶段设计绑定草稿的运行来源前缀（design-run:<runId>）。
// 用于判断多单元是否出自同一次系统设计快照；非设计运行来源返回空串。
func adDesignRunOriginPrefix(extractedFrom string) string {
	s := strings.TrimSpace(extractedFrom)
	if !strings.HasPrefix(s, "design-run:") {
		return ""
	}
	idx := strings.LastIndex(s, "/")
	if idx <= len("design-run:") {
		return ""
	}
	return s[:idx]
}

// adDesignRunOriginKey 返回用于跨单元概念模型去重的宏观运行同源前缀。
// 两段式 AD 中，部分 PBC 已完成阶段二 pbc_detail（ExtractedFrom 变为详细运行号），
// 其余 PBC 仍为阶段一 macro_skeleton（ExtractedFrom 为宏观运行号）；两者通过
// SourceVersions.MacroRunID 归一同源前缀，避免概念与上下文被按两份重复汇总（#IL5VF2）。
func adDesignRunOriginKey(design *ADContract) string {
	if design == nil {
		return ""
	}
	if design.SourceVersions != nil {
		if macroID := strings.TrimSpace(design.SourceVersions.MacroRunID); macroID != "" {
			return "design-run:" + macroID
		}
	}
	return adDesignRunOriginPrefix(design.ExtractedFrom)
}

// matchTargetCards 找出依赖目标单元对应的 PBC 卡片；先按单元 ID，再按卡片 ID / 名称。
func matchTargetCards(cards map[string]*ADOverviewPBC, cardKeys []string, targetUnit string) []string {
	targetUnit = strings.TrimSpace(targetUnit)
	if targetUnit == "" {
		return nil
	}
	out := []string{}
	for _, ck := range cardKeys {
		c := cards[ck]
		if c == nil {
			continue
		}
		if strings.TrimSpace(c.Unit) == targetUnit {
			out = append(out, ck)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, ck := range cardKeys {
		c := cards[ck]
		if c != nil && (c.ID == targetUnit || c.Name == targetUnit) {
			out = append(out, ck)
		}
	}
	return out
}

// dedupePubs 按「生产者 + 版本」去重发布证据；同主题多生产者保留多条以便报冲突。
func dedupePubs(in []adOverviewPubRec) []adOverviewPubRec {
	seen := map[string]bool{}
	out := []adOverviewPubRec{}
	for _, p := range in {
		k := p.ProducerKey + "|" + p.Version
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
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

// adContextMappingKindCN 将常见 DDD 上下文映射模式转为可读中文标签。
func adContextMappingKindCN(kind string) string {
	raw := strings.TrimSpace(kind)
	if raw == "" {
		return ""
	}
	norm := strings.ToLower(strings.NewReplacer("-", "_", " ", "_").Replace(raw))
	switch norm {
	case "customer_supplier", "customer/supplier", "cs":
		return "客户/供应方"
	case "conformist", "cf":
		return "遵奉者"
	case "acl", "anti_corruption_layer", "anticorruptionlayer":
		return "防腐层"
	case "open_host", "open_host_service", "ohs":
		return "开放主机"
	case "published_language", "pl":
		return "发布语言"
	case "shared_kernel", "sk":
		return "共享内核"
	case "partnership":
		return "合作关系"
	case "separate_ways":
		return "各行其道"
	case "upstream_downstream", "u_d":
		return "上下游协作"
	default:
		return raw
	}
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
