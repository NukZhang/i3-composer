package bff

import (
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 项目级整体 AD（Gitee #IL4HNO）：接口聚合单元结构化契约、跨单元作用域、
// 分阶段设计快照回退与无数据时的「判不了」。

func createOverviewProject(t *testing.T, h *harness, name string) string {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/projects", map[string]any{"name": name}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建项目：%d %v", resp.StatusCode, out)
	}
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("创建项目没有 id：%v", out)
	}
	return id
}

func createProjectUnit(t *testing.T, h *harness, proj, id, name string) {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": id, "name": name, "kind": "pbc", "proj": proj,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建单元 %s：%d %v", id, resp.StatusCode, out)
	}
}

func seedProjectUnitAD(t *testing.T, h *harness, unit, name, pbcName, respText string) {
	t.Helper()
	r, out := h.do(t, http.MethodPost, "/api/artifacts?pbc="+unit, map[string]any{
		"artifact": "ad", "text": adStructureMD, "note": "整体 AD 验收正文",
	}, RolePA)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("保存 AD 正文 %s：%d %v", unit, r.StatusCode, out)
	}
	view := adStructureViewOf(t, h, unit, RolePA)
	design := adV2Design()
	pbcs := design["pbcs"].([]map[string]any)
	pbcs[0]["name"] = pbcName
	pbcs[0]["responsibility"] = respText
	design["apis"] = append(design["apis"].([]map[string]any), map[string]any{
		"id": "API-003", "name": "跨 PBC 调用", "method": "POST", "path": "/api/accept/notify",
		"direction": "east_west", "providerPbcId": "PBC-001", "providerComponentId": "CMP-001",
		"consumers": []string{"PBC-002"},
	})
	r, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc="+unit, map[string]any{
		"action": "confirm", "expected": view["etag"], "structure": design, "note": "确认整体 AD 结构",
	}, RolePA)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构 %s：%d %v", unit, r.StatusCode, out)
	}
}

func TestADProjectOverviewAggregatesUnitStructures(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "整体 AD 项目")
	createProjectUnit(t, h, proj, "u-ov-a", "报修受理")
	createProjectUnit(t, h, proj, "u-ov-b", "派单调度")
	seedProjectUnitAD(t, h, "u-ov-a", "报修受理", "报修受理", "受理报修")
	seedProjectUnitAD(t, h, "u-ov-b", "派单调度", "派单调度", "派单调度")

	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ad-overview：%d %v", resp.StatusCode, out)
	}
	ov, _ := out["overview"].(map[string]any)
	if ov == nil {
		t.Fatalf("响应缺少 overview：%v", out)
	}
	if ov["available"] != true {
		t.Fatalf("有单元结构时应 available：%v", ov)
	}
	pbcs, _ := ov["pbcs"].([]any)
	if len(pbcs) != 4 {
		t.Fatalf("两个双 PBC 单元应汇总 4 张卡片：got %d %v", len(pbcs), pbcs)
	}
	keys := map[string]bool{}
	names := map[string]bool{}
	for _, raw := range pbcs {
		p := raw.(map[string]any)
		keys[p["key"].(string)] = true
		names[p["name"].(string)] = true
	}
	if !keys["u-ov-a#PBC-001"] || !keys["u-ov-b#PBC-001"] {
		t.Fatalf("PBC key 应带单元作用域避免 ID 冲突：%v", keys)
	}
	if !names["报修受理"] || !names["派单调度"] {
		t.Fatalf("卡片应带单元契约里的 PBC 名称：%v", names)
	}
	// 东西向接口（消费方 PBC-002 → 提供方 PBC-001）与事件流向各应出现。
	foundAPI, foundEvent := false, false
	deps, _ := ov["dependencies"].([]any)
	for _, raw := range deps {
		d := raw.(map[string]any)
		if d["kind"] == "api" && d["fromKey"] == "u-ov-a#PBC-002" && d["toKey"] == "u-ov-a#PBC-001" {
			foundAPI = true
		}
		if d["kind"] == "event" && d["fromKey"] == "u-ov-a#PBC-001" && d["toKey"] == "u-ov-a#PBC-002" {
			foundEvent = true
		}
	}
	if !foundAPI || !foundEvent {
		t.Fatalf("整体 AD 应包含东西向接口与跨域事件依赖：api=%v event=%v %v", foundAPI, foundEvent, deps)
	}
	sources, _ := ov["sources"].([]any)
	if len(sources) != 2 {
		t.Fatalf("每个有结构的单元一条来源：%v", sources)
	}
	for _, raw := range sources {
		src := raw.(map[string]any)
		if src["source"] != domain.ADProjectSourceStructure || src["confirmed"] != true {
			t.Fatalf("已确认契约来源应标 structure/confirmed：%v", src)
		}
	}

	// 未签名的请求读不了项目级 AD。
	anon, _ := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, "")
	if anon.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名应 403：%d", anon.StatusCode)
	}
	// 不存在的项目回 404。
	missing, _ := h.do(t, http.MethodGet, "/api/projects/no-such/ad-overview", nil, RolePA)
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在项目应 404：%d", missing.StatusCode)
	}
}

func TestADProjectOverviewEmptyProjectSaysUnavailable(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "空整体 AD 项目")
	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("空项目 overview 应 200：%d %v", resp.StatusCode, out)
	}
	ov := out["overview"].(map[string]any)
	if ov["available"] != false || ov["reason"] == "" || ov["reason"] == nil {
		t.Fatalf("没有结构化 AD 时 available=false 并写原因：%v", ov)
	}
}

func TestADProjectOverviewFallsBackToDoneDesignSnapshot(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "快照回退项目")
	createProjectUnit(t, h, proj, "u-ov-snap", "验收")
	// 单元没有任何结构化 AD：往分阶段设计账本落一次 done 运行与快照。
	design := domain.NormalizeADContract(domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		PBCs: []domain.ADPBC{{
			ID: "PBC-001", Name: "验收", Responsibility: "负责验收",
		}},
		Components: []domain.ADComponent{{ID: "CMP-001", Name: "验收服务", OwnerPBCID: "PBC-001"}},
		Concepts:   []domain.ADConcept{{ID: "CON-001", Name: "验收单", Color: domain.ADConceptDescription}},
	})
	ctx := t.Context()
	if err := h.st.Ensure(ctx, store.ADDesignLedger); err != nil {
		t.Fatal(err)
	}
	runID := "adrun-snap"
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect",
		domain.ADDesignRun{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
			BRDVersion: "v0.1", State: domain.ADDesignStateRunning, Stage: domain.ADDesignStageA}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
		domain.ADDesignStageFact{RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageF,
			State: "finished", Design: &design}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect",
		domain.ADDesignRunResult{RunID: runID, ProjectID: proj, State: domain.ADDesignStateDone,
			Stage: domain.ADDesignStageF}); err != nil {
		t.Fatal(err)
	}

	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ad-overview：%d %v", resp.StatusCode, out)
	}
	ov := out["overview"].(map[string]any)
	if ov["available"] != true {
		t.Fatalf("done 运行快照应能撑起整体 AD：%v", ov)
	}
	sources := ov["sources"].([]any)
	src := sources[0].(map[string]any)
	if src["source"] != domain.ADProjectSourceDesignDraft || src["confirmed"] != false {
		t.Fatalf("回退来源应标 design_draft 且未确认：%v", src)
	}
	pbcs := ov["pbcs"].([]any)
	if len(pbcs) != 1 {
		t.Fatalf("快照里的 PBC 应合成卡片：%v", pbcs)
	}
	card := pbcs[0].(map[string]any)
	if card["unit"] != "u-ov-snap" {
		t.Fatalf("快照 PBC 应按名称对上项目单元，供页面下钻：%v", card)
	}
}

func TestADStructureUpdateAddsAndDeletesObjectsWithFacts(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	before := adDesignViewOf(t, h, "bpa", RolePA)

	// 新增组件（不带 ID）：补稳定 ID，落新版本。
	addCmp := map[string]any{"name": "临时服务", "ownerPbcId": "PBC-001"}
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": before["etag"], "note": "新增服务",
		"structure": map[string]any{"components": []any{addCmp}},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("新增组件应 201：%d %v", resp.StatusCode, out)
	}
	added := adDesignViewOf(t, h, "bpa", RolePA)
	comps := added["design"].(map[string]any)["components"].([]any)
	if len(comps) != 3 {
		t.Fatalf("新增后应有 3 个组件：%v", comps)
	}
	newID, _ := comps[2].(map[string]any)["id"].(string)
	if newID == "" {
		t.Fatalf("新增组件应由服务端补稳定 ID：%v", comps[2])
	}

	// 删除刚新增的未确认组件：显式 $delete，落另一个新版本并真的移除。
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": added["etag"], "note": "删除服务",
		"structure": map[string]any{"components": []any{
			map[string]any{"id": newID, "$delete": true},
		}},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("删除未确认组件应 201：%d %v", resp.StatusCode, out)
	}
	deleted := adDesignViewOf(t, h, "bpa", RolePA)
	comps = deleted["design"].(map[string]any)["components"].([]any)
	if len(comps) != 2 {
		t.Fatalf("删除后应剩 2 个组件：%v", comps)
	}
	for _, raw := range comps {
		if raw.(map[string]any)["id"] == newID {
			t.Fatalf("被删除组件不应留在契约里：%v", comps)
		}
	}

	// 删除已确认对象仍被保护（CONFIRMED_OBJECT_CHANGED），不弱化门禁。
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": deleted["etag"], "note": "删除已确认聚合",
		"structure": map[string]any{"aggregates": []any{
			map[string]any{"id": "AGG-001", "$delete": true},
		}},
	}, RolePA)
	// 已确认对象在确认快照里受保护（对象级确认后落 CONFIRMED_OBJECT_CHANGED）；
	// 未做对象级确认时也会被「被引用对象不能直接删除」拦下——两条保护都不弱化。
	if resp.StatusCode != http.StatusBadRequest ||
		(!contains(out["error"], domain.CodeConfirmedObjectChanged) && !contains(out["error"], "被引用的对象不能直接删除")) {
		t.Fatalf("删已确认聚合应被拒绝：%d %v", resp.StatusCode, out)
	}
}

func TestADStructureUpdateRejectsDeletingReferencedObject(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	view := adDesignViewOf(t, h, "bpa", RolePA)

	// 新增一个未确认聚合 AGG-002。
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "note": "新增聚合",
		"structure": map[string]any{"aggregates": []any{map[string]any{
			"name": "临时聚合", "root": "临时聚合", "pbcId": "PBC-001",
			"entities": []any{map[string]any{"name": "临时聚合"}},
		}}},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("新增聚合应 201：%d %v", resp.StatusCode, out)
	}
	view = adDesignViewOf(t, h, "bpa", RolePA)
	aggs := view["design"].(map[string]any)["aggregates"].([]any)
	var newAggID string
	for _, raw := range aggs {
		a := raw.(map[string]any)
		if a["name"] == "临时聚合" {
			newAggID, _ = a["id"].(string)
		}
	}
	if newAggID == "" {
		t.Fatalf("新增聚合应补稳定 ID：%v", aggs)
	}

	// 新增一张表引用该聚合。
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "note": "新增表",
		"structure": map[string]any{"tables": []any{map[string]any{
			"name": "temp_table", "aggregateId": newAggID, "pbcId": "PBC-001",
			"columns": []any{map[string]any{"name": "id", "type": "bigint", "primaryKey": true}},
		}}},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("新增表应 201：%d %v", resp.StatusCode, out)
	}
	view = adDesignViewOf(t, h, "bpa", RolePA)

	// 删除仍被表引用的聚合：拒绝，且不落版本。
	beforeFacts := len(bpaFacts(t, h))
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "note": "删除被引用聚合",
		"structure": map[string]any{"aggregates": []any{
			map[string]any{"id": newAggID, "$delete": true},
		}},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("删除被引用聚合应 400：%d %v", resp.StatusCode, out)
	}
	if got := len(bpaFacts(t, h)); got != beforeFacts {
		t.Fatalf("被拒绝的删除不能落事实：%d → %d", beforeFacts, got)
	}
}

func contains(v any, sub string) bool {
	s, _ := v.(string)
	return s != "" && len(sub) > 0 && (s == sub || len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestADProjectOverviewNorthSouthWithoutConsumersFallsBackToUnregisteredEndpoint(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "无消费方入口项目")
	createProjectUnit(t, h, proj, "u-ov-open", "报修受理")
	r, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=u-ov-open", map[string]any{
		"artifact": "ad", "text": adStructureMD, "note": "无消费方验收正文",
	}, RolePA)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("保存 AD 正文：%d %v", r.StatusCode, out)
	}
	view := adStructureViewOf(t, h, "u-ov-open", RolePA)
	design := adV2Design()
	apis := design["apis"].([]map[string]any)
	delete(apis[0], "consumers") // 去掉南北向接口的消费者：真实模型常不写
	r, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=u-ov-open", map[string]any{
		"action": "confirm", "expected": view["etag"], "structure": design, "note": "确认无消费方契约",
	}, RolePA)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构：%d %v", r.StatusCode, out)
	}
	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ad-overview：%d %v", resp.StatusCode, out)
	}
	ov := out["overview"].(map[string]any)
	endpoints, _ := ov["endpoints"].([]any)
	foundEP, foundEdge := false, false
	for _, raw := range endpoints {
		if raw == domain.ADOverviewUnregisteredEndpoint {
			foundEP = true
		}
	}
	edges, _ := ov["entryEdges"].([]any)
	for _, raw := range edges {
		e := raw.(map[string]any)
		if e["endpoint"] == domain.ADOverviewUnregisteredEndpoint && e["unregisteredConsumer"] == true &&
			e["providerName"] == "验收" {
			foundEdge = true
		}
	}
	if !foundEP || !foundEdge {
		t.Fatalf("无 consumers 的南北向接口应回落为未登记端入口：endpoints=%v edges=%v", endpoints, edges)
	}
	if ov["available"] != true {
		t.Fatalf("有其它结构时 overview 仍应 available：%v", ov)
	}
}
