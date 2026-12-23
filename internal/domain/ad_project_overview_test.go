package domain

import (
	"encoding/json"
	"testing"
)

// 项目级整体 AD 聚合（Gitee #IL4HNO）：只拼既有视图结论，不重写规则。

func overviewTestDesign(pbcID, pbcName, resp string) ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		PBCs: []ADPBC{{
			ID: pbcID, Name: pbcName, Responsibility: resp,
		}},
		Components: []ADComponent{{
			ID: "CMP-001", Name: pbcName + "服务", OwnerPBCID: pbcID,
		}},
		Datastores: []ADDatastore{{
			ID: "DST-001", Name: pbcName + "库", OwnerPBCID: pbcID,
		}},
		APIs: []ADAPI{{
			ID: "API-001", Name: "入口", Method: "POST", Path: "/api/" + pbcID,
			Direction: ADAPIDirectionNorthSouth, ProviderPBCID: pbcID, Consumers: []string{"外部渠道"},
		}},
		Concepts: []ADConcept{{
			ID: "CON-001", Name: "概念-" + pbcName, Color: ADConceptDescription, ContextID: "CTX-001",
		}},
	}
}

func overviewView(t *testing.T, unit string, c ADContract) ADDesignWorkbenchView {
	t.Helper()
	ver := Version{T: AD, V: "1.0.1", Structured: &c}
	view, ok := BuildADDesignWorkbenchView(unit, ver, []Version{ver}, nil, nil, nil)
	if !ok {
		t.Fatalf("BuildADDesignWorkbenchView(%s) 失败", unit)
	}
	return view
}

func TestBuildADProjectOverviewNamespacesAndDerivesEdges(t *testing.T) {
	// 两个单元都写 PBC-001：汇总时按单元作用域，不能并成一个节点。
	a := overviewTestDesign("PBC-001", "报修受理", "受理报修")
	a.Aggregates = []ADAggregate{{
		ID: "AGG-001", Name: "报修单", Root: "报修单", PBCID: "PBC-001",
		Entities:     []ADAggregateEntity{{ID: "ENT-001", Name: "报修单"}},
		DomainEvents: []ADDomainEvent{{ID: "DEV-001", Name: "报修已提交", Topic: "repair.submitted"}},
	}}
	a.Tables = []ADTable{{ID: "TBL-001", Name: "repair_order", AggregateID: "AGG-001", PBCID: "PBC-001"}}
	a.Events = []ADEvent{
		{ID: "EVT-001", Topic: "repair.submitted", Direction: "pub", ProducerPBCID: "PBC-001", Payload: "id"},
	}
	a.SystemSequences = []ADSystemSequence{{
		ID: "SSEQ-001", Name: "报修流程",
		Messages: []ADSequenceMessage{{ID: "MSG-001", From: "CMP-001", To: "DST-001", Kind: "sync", Ref: "POST /api/PBC-001"}},
	}}
	b := overviewTestDesign("PBC-001", "派单调度", "派单")
	c := overviewTestDesign("PBC-001", "归档通知", "归档")
	// 第三个单元：一个契约里有两个 PBC，画东西向调用与事件订阅。
	d := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "交易", Responsibility: "下单"},
			{ID: "PBC-002", Name: "履约", Responsibility: "履约"},
		},
		Components: []ADComponent{
			{ID: "CMP-001", Name: "交易服务", OwnerPBCID: "PBC-001"},
			{ID: "CMP-002", Name: "履约服务", OwnerPBCID: "PBC-002"},
		},
		APIs: []ADAPI{{
			ID: "API-001", Name: "创建履约单", Method: "POST", Path: "/api/fulfill",
			Direction: ADAPIDirectionEastWest, ProviderPBCID: "PBC-001", Consumers: []string{"PBC-002"},
		}},
		Events: []ADEvent{
			{ID: "EVT-001", Topic: "order.paid", Direction: "pub", ProducerPBCID: "PBC-001", Consumers: []string{"PBC-002"}, Payload: "orderId"},
		},
	}

	out := BuildADProjectOverview([]ADProjectUnitInput{
		{Unit: "u1", UnitName: "报修受理", View: overviewView(t, "u1", a), Source: ADProjectSourceStructure, Version: "1.0.1", Confirmed: true},
		{Unit: "u2", UnitName: "派单调度", View: overviewView(t, "u2", b), Source: ADProjectSourceDraft, Version: "1.0.2"},
		{Unit: "u3", UnitName: "归档通知", View: overviewView(t, "u3", c), Source: ADProjectSourceDraft, Version: "1.0.2"},
		{Unit: "u4", UnitName: "交易履约", View: overviewView(t, "u4", d), Source: ADProjectSourceStructure, Version: "1.0.1", Confirmed: true},
	})
	if !out.Available {
		t.Fatalf("有结构化契约时 overview 应可用：%+v", out)
	}
	if len(out.PBCs) != 5 {
		t.Fatalf("5 个 PBC 卡片（3 个单 PBC 单元 + 1 个双 PBC 单元）：got %d", len(out.PBCs))
	}
	seen := map[string]ADOverviewPBC{}
	for _, p := range out.PBCs {
		seen[p.Key] = p
	}
	if _, ok := seen["u1#PBC-001"]; !ok {
		t.Fatalf("u1 的 PBC 应带单元作用域：%+v", out.PBCs)
	}
	if _, ok := seen["u2#PBC-001"]; !ok {
		t.Fatalf("u2 的同名 PBC 不能与 u1 合并：%+v", out.PBCs)
	}
	if p := seen["u1#PBC-001"]; len(p.Components) != 1 || p.Components[0].Name != "报修受理服务" {
		t.Fatalf("卡片应带服务组件：%+v", p.Components)
	}
	if p := seen["u1#PBC-001"]; len(p.Datastores) != 1 || p.AggregateCount != 1 || p.TableCount != 1 {
		t.Fatalf("卡片应带自有数据与计数：%+v", p)
	}
	if len(out.Endpoints) != 1 || out.Endpoints[0] != "外部渠道" {
		t.Fatalf("端去重并按名排序：%+v", out.Endpoints)
	}
	if len(out.EntryEdges) < 3 {
		t.Fatalf("每个南北向接口的消费方应产生入口边：%+v", out.EntryEdges)
	}
	apiDeps := 0
	eventDeps := 0
	for _, d := range out.Dependencies {
		if d.FromKey == "u4#PBC-002" && d.ToKey == "u4#PBC-001" && d.Kind == "api" {
			apiDeps++
		}
		if d.FromKey == "u4#PBC-001" && d.ToKey == "u4#PBC-002" && d.Kind == "event" {
			eventDeps++
		}
	}
	if apiDeps != 1 || eventDeps != 1 {
		t.Fatalf("东西向与事件依赖应各有一条：api=%d event=%d deps=%+v", apiDeps, eventDeps, out.Dependencies)
	}
	if len(out.EventFlows) != 1 || out.EventFlows[0].ProducerKey != "u4#PBC-001" || out.EventFlows[0].ConsumerKey != "u4#PBC-002" {
		t.Fatalf("事件流向应按主题归并：%+v", out.EventFlows)
	}
	if len(out.Concepts) != 3 {
		t.Fatalf("概念应按单元汇总：got %d", len(out.Concepts))
	}
	if len(out.Sequences) != 1 || out.Sequences[0].Key != "u1#SSEQ-001" || out.Sequences[0].Names["CMP-001"] != "报修受理服务" {
		t.Fatalf("跨域时序应带作用域与参与者名字：%+v", out.Sequences)
	}
	if len(out.Checks) == 0 {
		t.Fatalf("缺失块与校验诊断应汇成设计检查：%+v", out.Checks)
	}
	if out.Summary.PBCs != 5 || out.Summary.Units != 4 {
		t.Fatalf("摘要计数不对：%+v", out.Summary)
	}
}

func TestBuildADProjectOverviewEmptyIsUnavailable(t *testing.T) {
	out := BuildADProjectOverview(nil)
	if out.Available || out.Reason == "" {
		t.Fatalf("没有输入时应不可用并写原因：%+v", out)
	}
}

func TestMergeADStructureDeletesAndGeneratesIDs(t *testing.T) {
	base := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		PBCs:          []ADPBC{{ID: "PBC-001", Name: "验收"}},
		Components: []ADComponent{
			{ID: "CMP-001", Name: "服务甲", OwnerPBCID: "PBC-001"},
			{ID: "CMP-002", Name: "服务乙", OwnerPBCID: "PBC-001"},
		},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
		}},
	}
	// 顶层字段级编辑 + 显式删除同块里另一条。
	deleted, issues := MergeADStructure(base, json.RawMessage(
		`{"components":[{"id":"CMP-001","name":"服务甲改"},{"id":"CMP-002","$delete":true}]}`))
	if len(issues) != 0 {
		t.Fatalf("删除补丁不该有诊断：%+v", issues)
	}
	if len(deleted.Components) != 1 || deleted.Components[0].ID != "CMP-001" || deleted.Components[0].Name != "服务甲改" {
		t.Fatalf("按 ID 删除后应只剩被改的那条：%+v", deleted.Components)
	}
	// 新增顶层对象没带 ID → 自动补下一个未占用稳定 ID。
	added, issues := MergeADStructure(base, json.RawMessage(
		`{"components":[{"name":"服务丙","ownerPbcId":"PBC-001"}]}`))
	if len(issues) != 0 {
		t.Fatalf("新增补丁不该有诊断：%+v", issues)
	}
	if len(added.Components) != 3 || added.Components[2].ID != "CMP-003" {
		t.Fatalf("新增组件应补 CMP-003：%+v", added.Components)
	}
	// 嵌套数组：新增无 ID 实体补 ENT-002，删除显式标记生效。
	nested, issues := MergeADStructure(base, json.RawMessage(
		`{"aggregates":[{"id":"AGG-001","entities":[{"id":"ENT-001","$delete":true},{"name":"明细"}]}]}`))
	if len(issues) != 0 {
		t.Fatalf("嵌套删除/新增不该有诊断：%+v", issues)
	}
	ents := nested.Aggregates[0].Entities
	if len(ents) != 1 || ents[0].Name != "明细" || ents[0].ID != "ENT-002" {
		t.Fatalf("嵌套删除 ENT-001 并给新实体补 ENT-002：%+v", ents)
	}
}

func TestADRemovedIDReferencesBlocksDanglingReference(t *testing.T) {
	before := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		PBCs:          []ADPBC{{ID: "PBC-001", Name: "验收"}},
		Aggregates:    []ADAggregate{{ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001"}},
		Tables:        []ADTable{{ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-001"}},
	}
	after := before
	after.Aggregates = nil
	issues := ADRemovedIDReferences(before, after)
	if len(BlockingDesignIssues(issues)) == 0 {
		t.Fatalf("删除被表引用的聚合应报阻断诊断：%+v", issues)
	}
	// 删除表本身（没有被引用）不报。
	after2 := before
	after2.Tables = nil
	if got := BlockingDesignIssues(ADRemovedIDReferences(before, after2)); len(got) != 0 {
		t.Fatalf("删除未被引用的表不该报：%+v", got)
	}
}

func TestBuildADProjectOverviewNorthSouthWithoutConsumersUsesUnregisteredEndpoint(t *testing.T) {
	// 真实模型常不写 consumers：不能整条丢掉入口边，也不能伪造具体端名。
	c := overviewTestDesign("PBC-001", "报修受理", "受理报修")
	c.APIs = []ADAPI{
		{ID: "API-001", Name: "提交报修", Method: "POST", Path: "/api/repair", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001"},
		{ID: "API-002", Name: "查询进度", Method: "GET", Path: "/api/repair/status", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", Consumers: []string{"  ", ""}},
	}
	out := BuildADProjectOverview([]ADProjectUnitInput{{
		Unit: "u1", UnitName: "报修受理", View: overviewView(t, "u1", c),
		Source: ADProjectSourceStructure, Version: "1.0.1", Confirmed: true,
	}})
	if len(out.Endpoints) != 1 || out.Endpoints[0] != ADOverviewUnregisteredEndpoint {
		t.Fatalf("无消费者的南北向接口应合并成一个未登记端占位节点：%+v", out.Endpoints)
	}
	if len(out.EntryEdges) != 2 {
		t.Fatalf("两条南北向接口各应生成一条入口边：%+v", out.EntryEdges)
	}
	for _, e := range out.EntryEdges {
		if e.Endpoint != ADOverviewUnregisteredEndpoint || !e.UnregisteredConsumer {
			t.Fatalf("入口边应标明是未登记消费方回落：%+v", e)
		}
		if e.ProviderKey != "u1#PBC-001" || e.ProviderName != "报修受理" {
			t.Fatalf("入口边应指向提供方 PBC：%+v", e)
		}
	}
}

func TestBuildADProjectOverviewEastWestExternalSystemExcludedFromNorthEndpoints(t *testing.T) {
	c := overviewTestDesign("PBC-001", "设备与物联域", "管理空间与设备")
	c.Actors = []ADActor{
		{ID: "ACT-011", Name: "SAP PM 主数据系统", Kind: "system"},
		{ID: "ACT-012", Name: "管理工作台", Kind: "system"},
	}
	c.APIs = []ADAPI{
		{ID: "API-001", Name: "维护空间台账", Method: "POST", Path: "/api/v1/spaces", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", Consumers: []string{"ACT-012"}},
		{ID: "API-002", Name: "同步设备主数据", Method: "POST", Path: "/api/v1/devices/sync", Direction: ADAPIDirectionEastWest, ProviderPBCID: "PBC-001", Consumers: []string{"ACT-011"}},
	}
	out := BuildADProjectOverview([]ADProjectUnitInput{{
		Unit: "u1", UnitName: "设备与物联域", View: overviewView(t, "u1", c),
		Source: ADProjectSourceDraft, Version: "1.0.1",
	}})
	if len(out.Endpoints) != 1 || out.Endpoints[0] != "管理工作台" {
		t.Fatalf("南北向端列表仅应含用户端，不应混入东西向外部系统：%+v", out.Endpoints)
	}
	var gotNS, gotEW bool
	for _, e := range out.EntryEdges {
		if e.Endpoint == "管理工作台" && e.Direction == ADAPIDirectionNorthSouth {
			gotNS = true
		}
		if e.Endpoint == "SAP PM 主数据系统" && e.Direction == ADAPIDirectionEastWest {
			gotEW = true
		}
	}
	if !gotNS || !gotEW {
		t.Fatalf("EntryEdges 应保留方向以区分南北向端与东西向外部系统集成：%+v", out.EntryEdges)
	}
}
