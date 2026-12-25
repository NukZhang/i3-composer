package domain

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// 医美五域夹具（Gitee #IL4IG5）：验证跨单元依赖、事件方向、订阅生产者解析与计数。
func loadIG5Fixture(t *testing.T) map[string]ADContract {
	t.Helper()
	raw, err := os.ReadFile("testdata/il4ig5_five_pbc_drafts.json")
	if err != nil {
		t.Fatalf("读取夹具失败：%v", err)
	}
	var drafts map[string]ADContract
	if err := json.Unmarshal(raw, &drafts); err != nil {
		t.Fatalf("解析夹具失败：%v", err)
	}
	return drafts
}

func ig5Inputs(t *testing.T, drafts map[string]ADContract) []ADProjectUnitInput {
	t.Helper()
	order := []string{"md20-ads", "md20-trade", "md20-fulfill", "md20-member", "md20-org"}
	names := map[string]string{
		"md20-ads": "投放域", "md20-trade": "交易域", "md20-fulfill": "履约域",
		"md20-member": "会员域", "md20-org": "供应链域",
	}
	inputs := []ADProjectUnitInput{}
	for _, unit := range order {
		c := drafts[unit]
		draft := NormalizeADContract(c)
		ver := Version{T: AD, V: "1.0.3", Structured: &draft}
		view, ok := BuildADDesignWorkbenchView(unit, ver, []Version{ver}, nil, nil, nil)
		if !ok {
			t.Fatalf("单元 %s 构建设计视图失败", unit)
		}
		inputs = append(inputs, ADProjectUnitInput{
			Unit: unit, UnitName: names[unit], View: view,
			Source: ADProjectSourceDraft, Version: "1.0.3",
		})
	}
	return inputs
}

func TestIG5FixtureOverviewFidelity(t *testing.T) {
	drafts := loadIG5Fixture(t)
	out := BuildADProjectOverview(ig5Inputs(t, drafts))
	if !out.Available {
		t.Fatalf("夹具应有整体 AD：%+v", out.Reason)
	}
	if out.Summary.Endpoints != 5 || out.Summary.EntryEdges != 28 || out.Summary.PBCs != 5 {
		t.Fatalf("端/入口/PBC 计数不对：%+v", out.Summary)
	}
	// 5 端名称由全局 actor 解析，北向 ACT-201 必须解析为 小程序，不能留下原始 ID。
	for _, ep := range out.Endpoints {
		if strings.HasPrefix(ep, "ACT-") {
			t.Fatalf("端名称里不应留下未解析 actor ID：%v", out.Endpoints)
		}
	}
	foundMini := false
	for _, ep := range out.Endpoints {
		if ep == "小程序" {
			foundMini = true
		}
	}
	if !foundMini {
		t.Fatalf("ACT-201 应解析为「小程序」：%v", out.Endpoints)
	}
	// 5 个服务域共 19 个组件、43 张表。
	services, tables := 0, 0
	for _, p := range out.PBCs {
		services += len(p.Components)
		tables += p.TableCount
	}
	if services != 19 || tables != 43 {
		t.Fatalf("服务/表计数不对：services=%d tables=%d", services, tables)
	}
	if out.Summary.Concepts != 37 || len(out.ConceptRelations) != 31 || out.Summary.Sequences != 5 {
		t.Fatalf("概念/关系/时序计数不对：concepts=%d relations=%d sequences=%d",
			len(out.Concepts), len(out.ConceptRelations), len(out.Sequences))
	}
	if out.Summary.Checks != 92 || out.Summary.Blocking != 0 {
		t.Fatalf("设计检查计数不对：%+v", out.Summary)
	}
	// 事件流向：11 条；依赖里事件边 11 条且方向与事件流一致，总依赖 18（7 API + 11 事件）。
	apiDeps, eventDeps := 0, 0
	depByKey := map[string]ADOverviewDependency{}
	for _, d := range out.Dependencies {
		switch d.Kind {
		case "api":
			apiDeps++
		case "event":
			eventDeps++
			depByKey[d.FromKey+"->"+d.ToKey+"|"+d.Topic] = d
		}
	}
	if apiDeps != 7 || eventDeps != 11 || len(out.Dependencies) != 18 {
		t.Fatalf("依赖计数不对：api=%d event=%d total=%d", apiDeps, eventDeps, len(out.Dependencies))
	}
	if len(out.EventFlows) != 11 {
		t.Fatalf("应有 11 条事件流：%d", len(out.EventFlows))
	}
	for _, f := range out.EventFlows {
		k := f.ProducerKey + "->" + f.ConsumerKey + "|" + f.Topic
		if _, ok := depByKey[k]; !ok {
			t.Fatalf("事件依赖方向应与事件流一致：flow=%+v", f)
		}
	}
	// 交易域 4 条出站 API 依赖齐全（调用方 → 提供方）。
	tradeOut := map[string]bool{}
	for _, d := range out.Dependencies {
		if d.Kind == "api" && d.FromKey == "md20-trade#PBC-002" {
			tradeOut[d.Path] = true
		}
	}
	for _, path := range []string{"/attribution/{id}", "/benefits/redeem", "/inventory/{sku}", "/inventory/reserve"} {
		if !tradeOut[path] {
			t.Fatalf("交易域缺出站依赖 %s：%v", path, tradeOut)
		}
	}
	// lead.captured.v1 项目已知投放域发布，交易域订阅应解析出生产者。
	foundLead := false
	for _, s := range out.EventSubscriptions {
		if s.Topic == "lead.captured.v1" && s.ConsumerKey == "md20-trade#PBC-002" {
			if !s.Resolved || s.ProducerName != "投放域" {
				t.Fatalf("lead.captured.v1 应解析到投放域生产者：%+v", s)
			}
			foundLead = true
		}
	}
	if !foundLead {
		t.Fatalf("缺少交易域对 lead.captured.v1 的订阅：%+v", out.EventSubscriptions)
	}
	if len(out.Diagnostics) != 0 {
		t.Fatalf("夹具不应有未解析诊断：%+v", out.Diagnostics)
	}
	// 时序详情应映射到接口与可追溯 AT。
	hasAT := false
	for _, s := range out.Sequences {
		for _, d := range s.Details {
			if d.Missing {
				t.Fatalf("夹具时序消息不应缺映射：%+v", d)
			}
			if len(d.ATs) > 0 {
				hasAT = true
			}
		}
	}
	if !hasAT {
		t.Fatalf("时序应有可追溯 AT")
	}
	// 下钻上下文：交易域出站 4 条、订阅 5 条且 producer 全部解析。
	ctx := BuildADUnitProjectContext(out, "md20-trade")
	if len(ctx.OutboundAPIs) != 4 || len(ctx.InboundAPIs) != 0 {
		t.Fatalf("交易域上下文出站/入站不对：out=%d in=%d", len(ctx.OutboundAPIs), len(ctx.InboundAPIs))
	}
	if len(ctx.Subscriptions) != 5 {
		t.Fatalf("交易域上下文订阅应为 5 条：%d", len(ctx.Subscriptions))
	}
	for _, s := range ctx.Subscriptions {
		if !s.Resolved || s.ProducerName == "" {
			t.Fatalf("交易域订阅生产者未解析：%+v", s)
		}
	}
}

func TestIG5EventDirectionKeepsOneFlowAndDiagnosesConflicts(t *testing.T) {
	// 两个单元：A 发布 topic，B 订阅；另有 C 消费且 D 反向发布另一主题（真实反向事件保留）。
	// 同时放一个没有任何发布方的订阅与一个同主题多发布方冲突。
	mk := func(unit, pbcID, pbcName string, events []ADEvent, deps []ADDependency) ADProjectUnitInput {
		c := ADContract{
			SchemaVersion: ADContractSchemaVersion,
			PBCs:          []ADPBC{{ID: pbcID, Name: pbcName, Responsibility: pbcName}},
			Events:        events,
			Dependencies:  deps,
		}
		ver := Version{T: AD, V: "1.0.1", Structured: &c}
		view, ok := BuildADDesignWorkbenchView(unit, ver, []Version{ver}, nil, nil, nil)
		if !ok {
			t.Fatalf("view %s 失败", unit)
		}
		return ADProjectUnitInput{Unit: unit, UnitName: pbcName, View: view, Source: ADProjectSourceDraft, Version: "1.0.1"}
	}
	inputs := []ADProjectUnitInput{
		mk("a", "PBC-001", "甲域", []ADEvent{
			{ID: "E1", Topic: "a.done.v1", Direction: "pub", ProducerPBCID: "PBC-001"},
			{ID: "E2", Topic: "a.back.v1", Direction: "pub", ProducerPBCID: "PBC-001"},
			{ID: "E3", Topic: "a.dup.v1", Direction: "pub", ProducerPBCID: "PBC-001"},
		}, []ADDependency{{Unit: "b", Kind: "event", Ref: "b.back.v1"}}),
		mk("b", "PBC-002", "乙域", []ADEvent{
			{ID: "E4", Topic: "a.done.v1", Direction: "sub", Consumers: []string{"PBC-002"}},
			{ID: "E5", Topic: "b.back.v1", Direction: "pub", ProducerPBCID: "PBC-002"},
			{ID: "E6", Topic: "ghost.topic.v1", Direction: "sub", Consumers: []string{"PBC-002"}},
			{ID: "E7", Topic: "a.dup.v1", Direction: "sub", Consumers: []string{"PBC-002"}},
		}, []ADDependency{{Unit: "a", Kind: "event", Ref: "a.back.v1"}, {Unit: "a", Kind: "event", Ref: "a.done.v1"}}),
		mk("c", "PBC-003", "丙域", []ADEvent{
			{ID: "E8", Topic: "a.done.v1", Direction: "sub", Consumers: []string{"PBC-003"}},
			{ID: "E9", Topic: "a.dup.v1", Direction: "pub", ProducerPBCID: "PBC-003"},
		}, nil),
	}
	out := BuildADProjectOverview(inputs)
	// a.done.v1: 甲 → 乙、甲 → 丙（一对多保留），且设计里的订阅声明不重复成第二条边。
	flows := map[string]ADOverviewEventFlow{}
	for _, f := range out.EventFlows {
		flows[f.Topic+"|"+f.ProducerKey+"|"+f.ConsumerKey] = f
	}
	if _, ok := flows["a.done.v1|a#PBC-001|b#PBC-002"]; !ok {
		t.Fatalf("缺甲→乙事件流：%+v", out.EventFlows)
	}
	if _, ok := flows["a.done.v1|a#PBC-001|c#PBC-003"]; !ok {
		t.Fatalf("缺甲→丙一对多事件流：%+v", out.EventFlows)
	}
	// a.back.v1 的订阅声明应解析为唯一有向流 甲 → 乙，依赖里只出现一次且方向为甲→乙。
	if _, ok := flows["a.back.v1|a#PBC-001|b#PBC-002"]; !ok {
		t.Fatalf("设计依赖订阅应解析出甲→乙事件流：%+v", out.EventFlows)
	}
	reverseFound := false
	for _, f := range out.EventFlows {
		if f.Topic == "b.back.v1" && f.ProducerKey == "b#PBC-002" && f.ConsumerKey == "a#PBC-001" {
			reverseFound = true
		}
	}
	if !reverseFound {
		t.Fatalf("真实反向事件应保留：%+v", out.EventFlows)
	}
	eventDeps := []ADOverviewDependency{}
	for _, d := range out.Dependencies {
		if d.Kind == "event" {
			eventDeps = append(eventDeps, d)
		}
	}
	if len(eventDeps) != len(out.EventFlows) {
		t.Fatalf("事件依赖不应重复计数：deps=%d flows=%d", len(eventDeps), len(out.EventFlows))
	}
	// ghost.topic.v1 无发布方：诊断存在，不生成猜测流。
	codes := map[string]int{}
	for _, d := range out.Diagnostics {
		codes[d.Code]++
	}
	if codes["EVENT_PRODUCER_UNKNOWN"] == 0 {
		t.Fatalf("未知生产者应有诊断：%+v", out.Diagnostics)
	}
	// a.dup.v1 有两个发布方（甲、丙）：冲突诊断，不猜。
	if codes["EVENT_PRODUCER_CONFLICT"] == 0 {
		t.Fatalf("同主题多发布方应有冲突诊断：%+v", out.Diagnostics)
	}
	for _, f := range out.EventFlows {
		if f.Topic == "a.dup.v1" || f.Topic == "ghost.topic.v1" {
			t.Fatalf("未知/冲突主题不应生成猜测流：%+v", f)
		}
	}
}

func TestIG5BidirectionalAPIDependenciesAndAggregateMeta(t *testing.T) {
	mk := func(unit, pbcID, pbcName, apiPath string, deps []ADDependency, meta ADAggregate) ADProjectUnitInput {
		c := ADContract{
			SchemaVersion: ADContractSchemaVersion,
			PBCs:          []ADPBC{{ID: pbcID, Name: pbcName, Responsibility: pbcName}},
			APIs: []ADAPI{{
				ID: "API-" + pbcID, Method: "GET", Path: apiPath, Response: "ok",
				Direction: ADAPIDirectionEastWest, ProviderPBCID: pbcID,
			}},
			Aggregates:   []ADAggregate{meta},
			Dependencies: deps,
		}
		ver := Version{T: AD, V: "1.0.1", Structured: &c}
		view, ok := BuildADDesignWorkbenchView(unit, ver, []Version{ver}, nil, nil, nil)
		if !ok {
			t.Fatalf("view %s 失败", unit)
		}
		return ADProjectUnitInput{Unit: unit, UnitName: pbcName, View: view, Source: ADProjectSourceDraft, Version: "1.0.1"}
	}
	mkMeta := func(id, pbcID, identity string) ADAggregate {
		return ADAggregate{
			ID: id, Name: id, Root: id, PBCID: pbcID,
			Responsibility: "负责" + id, Identity: identity, Lifecycle: "draft → active → closed",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: id, Responsibility: "维护" + id, Identity: identity + "-root", Lifecycle: "born → retired"}},
		}
	}
	inputs := []ADProjectUnitInput{
		mk("a", "PBC-001", "甲域", "/a", []ADDependency{{Unit: "b", Kind: "api", Ref: "GET /b"}}, mkMeta("AGG-001", "PBC-001", "order")),
		mk("b", "PBC-002", "乙域", "/b", []ADDependency{{Unit: "a", Kind: "api", Ref: "GET /a"}}, mkMeta("AGG-002", "PBC-002", "refund")),
	}
	out := BuildADProjectOverview(inputs)
	hasAB, hasBA := false, false
	for _, d := range out.Dependencies {
		if d.Kind != "api" {
			continue
		}
		if d.FromKey == "a#PBC-001" && d.ToKey == "b#PBC-002" && d.Path == "/b" {
			hasAB = true
		}
		if d.FromKey == "b#PBC-002" && d.ToKey == "a#PBC-001" && d.Path == "/a" {
			hasBA = true
		}
	}
	if !hasAB || !hasBA {
		t.Fatalf("真正双向调用应两个方向都保留：%+v", out.Dependencies)
	}
	ctxA := BuildADUnitProjectContext(out, "a")
	if len(ctxA.OutboundAPIs) != 1 || len(ctxA.InboundAPIs) != 1 {
		t.Fatalf("甲域上下文应同时有出站与入站：out=%d in=%d", len(ctxA.OutboundAPIs), len(ctxA.InboundAPIs))
	}
	// 新增的业务职责/身份/生命周期字段在结构化模型里可读可写。
	agg := draftsViewForTest(t, inputs[0], "AGG-001")
	if agg.Responsibility == "" || agg.Identity != "order" || agg.Lifecycle == "" {
		t.Fatalf("聚合业务职责/身份/生命周期应可读：%+v", agg)
	}
	if len(agg.Entities) == 0 || agg.Entities[0].Identity != "order-root" || agg.Entities[0].Lifecycle == "" {
		t.Fatalf("实体业务职责/身份/生命周期应可读：%+v", agg.Entities)
	}
	// 补丁可写入这三个字段。
	patched, issues := MergeADStructure(*inputs[0].View.Design, json.RawMessage(
		`{"aggregates":[{"id":"AGG-001","responsibility":"新职责","identity":"order-v2","lifecycle":"open → closed"}]}`))
	if len(BlockingDesignIssues(issues)) != 0 {
		t.Fatalf("聚合元数据补丁应可写入：%+v", issues)
	}
	got := patched.Aggregates[0]
	if got.Responsibility != "新职责" || got.Identity != "order-v2" || got.Lifecycle != "open → closed" {
		t.Fatalf("聚合元数据补丁结果不对：%+v", got)
	}
}

func draftsViewForTest(t *testing.T, in ADProjectUnitInput, id string) ADAggregate {
	t.Helper()
	if in.View.Design == nil {
		t.Fatal("设计为空")
	}
	for _, a := range in.View.Design.Aggregates {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("未找到聚合 %s", id)
	return ADAggregate{}
}

// TestBuildADProjectOverviewTwoStageMixedConceptDedupAndOwnership 验证两段式 AD 中
// macro_skeleton 与已完成 pbc_detail 混排时，共享 MacroRunID 的概念/关系只计一次，
// 且未归属到单一 PBC 的宏观共享上下文不再误冠首个单元名称（Gitee #IL5VF2）。
func TestBuildADProjectOverviewTwoStageMixedConceptDedupAndOwnership(t *testing.T) {
	bcs := []ADBoundedContext{
		{ID: "CTX-001", Name: "物联接入上下文"},
		{ID: "CTX-002", Name: "能碳管理上下文"},
		{ID: "CTX-003", Name: "安全管理上下文"},
	}
	concepts := []ADConcept{
		{ID: "CON-001", Name: "采集网关", Color: ADConceptPartyPlaceThing, ContextID: "CTX-001"},
		{ID: "CON-002", Name: "能耗账单", Color: ADConceptMomentInterval, ContextID: "CTX-002"},
		{ID: "CON-003", Name: "作业许可", Color: ADConceptMomentInterval, ContextID: "CTX-003"},
	}
	rels := []ADConceptRelation{
		{ID: "CREL-001", FromConceptID: "CON-001", ToConceptID: "CON-002", Kind: "上报 · 1:N"},
		{ID: "CREL-002", FromConceptID: "CON-003", ToConceptID: "CON-001", Kind: "约束 · 1:N"},
	}

	c1 := NormalizeADContract(ADContract{
		ExtractedFrom:    "design-run:adrun-macro1/PBC-001",
		StageScope:       ADStageScopeMacroSkeleton,
		SourceVersions:   &ADSourceVersions{BRD: "v0.1", MacroRunID: "adrun-macro1", MacroAD: "adrun-macro1"},
		BoundedContexts:  bcs,
		PBCs:             []ADPBC{{ID: "PBC-001", Name: "物联接入域", ContextID: "CTX-001"}},
		Concepts:         concepts,
		ConceptRelations: rels,
	})
	c2 := NormalizeADContract(ADContract{
		ExtractedFrom:    "design-run:adrun-detail2/PBC-002",
		StageScope:       ADStageScopePBCDetail,
		SourceVersions:   &ADSourceVersions{BRD: "v0.1", MacroRunID: "adrun-macro1", MacroAD: "adrun-macro1", PRD: "1.0.1"},
		BoundedContexts:  bcs,
		PBCs:             []ADPBC{{ID: "PBC-002", Name: "能碳管理域", ContextID: "CTX-002"}},
		Concepts:         concepts,
		ConceptRelations: rels,
	})

	ver1 := Version{T: AD, V: "1.0.1", Structured: &c1}
	v1, ok1 := BuildADDesignWorkbenchView("u-iot", ver1, []Version{ver1}, nil, nil, nil)
	if !ok1 {
		t.Fatal("构造 v1 失败")
	}
	ver2 := Version{T: AD, V: "1.0.2", Structured: &c2}
	v2, ok2 := BuildADDesignWorkbenchView("u-ecm", ver2, []Version{ver2}, nil, nil, nil)
	if !ok2 {
		t.Fatal("构造 v2 失败")
	}

	out := BuildADProjectOverview([]ADProjectUnitInput{
		{Unit: "u-iot", UnitName: "物联接入域", Version: "1.0.1", Source: ADProjectSourceDraft, View: v1},
		{Unit: "u-ecm", UnitName: "能碳管理域", Version: "1.0.2", Source: ADProjectSourceDraft, View: v2},
	})

	if len(out.Concepts) != 3 {
		t.Fatalf("同源宏观+详细 PBC 混合时概念不应重复：期望 3，实得 %d (%+v)", len(out.Concepts), out.Concepts)
	}
	if len(out.ConceptRelations) != 2 {
		t.Fatalf("同源宏观+详细 PBC 混合时概念关系不应重复：期望 2，实得 %d", len(out.ConceptRelations))
	}
	byID := map[string]ADOverviewConcept{}
	for _, c := range out.Concepts {
		byID[c.ID] = c
	}
	if byID["CON-001"].Unit != "u-iot" || byID["CON-001"].UnitName != "物联接入域" {
		t.Fatalf("CON-001 应归属物联接入域：%+v", byID["CON-001"])
	}
	if byID["CON-002"].Unit != "u-ecm" || byID["CON-002"].UnitName != "能碳管理域" {
		t.Fatalf("CON-002 应归属能碳管理域：%+v", byID["CON-002"])
	}
	if byID["CON-003"].Unit != "" || byID["CON-003"].UnitName != "" {
		t.Fatalf("共享上下文 CTX-003 不应误标为首个单元名：%+v", byID["CON-003"])
	}
}
