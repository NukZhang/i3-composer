package bff

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 设计视图与编辑（Gitee #IL48ZS 阶段 P8）。
//
// 这一组用例守四件事：
//   - 视图按「结构 → 草稿 → 正文预填」取契约，三份都没有时 404 而不是空视图；
//   - 每个分区（战略/概念/战术/接口/事件/时序/AT/校验）都带服务端结论，
//     判不了的地方显式写在 coverage / traceAvailable 里；
//   - 编辑走 action=update，与抽取/确认同一套 CAS，落的是未确认草稿；
//   - 迁移口径能显式切到严格口径，切完必须真实授权才能再「已授权」。

// adV2Design 是一份 v2 契约：两个 PBC、一个聚合、一张表、一条南北向与一条
// 未标方向接口、一条事件、一个系统时序与一个域内时序、一条 AT 场景与需求追溯。
//
// 为什么自己造而不是用 cleanDesign：cleanDesign 是领域单测的夹具（单 PBC），
// 这里要验的是「多 PBC 归组与未标方向单独成组」，夹具形状不一样。
func adV2Design() map[string]any {
	return map[string]any{
		"schemaVersion": 2,
		"requirements": []map[string]any{
			{"id": "REQ-001", "title": "提交申请", "text": "承包商提交完工申请"},
			{"id": "REQ-002", "title": "查看结果", "text": "运行主管查看验收结论"},
		},
		"actors":        []map[string]any{{"id": "ACT-001", "name": "承包商"}, {"id": "ACT-002", "name": "运行主管"}},
		"scenarios":     []map[string]any{{"id": "SCN-001", "name": "提交申请", "actorIds": []string{"ACT-001"}, "requirementIds": []string{"REQ-001"}}},
		"businessRules": []map[string]any{{"id": "RUL-001", "statement": "驳回后可再次提交", "requirementIds": []string{"REQ-001"}}},
		"domains":       []map[string]any{{"id": "DOM-001", "name": "工程验收"}},
		"subdomains":    []map[string]any{{"id": "SUB-001", "name": "验收", "kind": "core", "domainId": "DOM-001"}},
		"boundedContexts": []map[string]any{
			{"id": "CTX-001", "name": "验收上下文", "subdomainId": "SUB-001"},
			{"id": "CTX-002", "name": "通知上下文", "subdomainId": "SUB-001"},
		},
		"contextMappings": []map[string]any{{"id": "MAP-001", "fromContextId": "CTX-001", "toContextId": "CTX-002", "kind": "customer_supplier"}},
		"pbcs": []map[string]any{
			{"id": "PBC-001", "name": "验收", "responsibility": "负责验收", "contextId": "CTX-001", "deploymentId": "DEP-001"},
			{"id": "PBC-002", "name": "通知", "responsibility": "负责通知", "contextId": "CTX-002", "deploymentId": "DEP-002"},
		},
		"concepts": []map[string]any{
			{"id": "CON-001", "name": "验收单", "color": "party_place_thing", "domainId": "DOM-001", "contextId": "CTX-001"},
			{"id": "CON-002", "name": "验收结论", "domainId": "DOM-001", "contextId": "CTX-002"},
		},
		"conceptRelations": []map[string]any{{"id": "CREL-001", "fromConceptId": "CON-001", "toConceptId": "CON-002", "kind": "has"}},
		"aggregates": []map[string]any{{
			"id": "AGG-001", "name": "验收单", "root": "验收单", "pbcId": "PBC-001", "contextId": "CTX-001",
			"entities":   []map[string]any{{"id": "ENT-001", "name": "验收单", "fields": []map[string]any{{"name": "id", "type": "bigint"}}}},
			"commands":   []map[string]any{{"id": "CMD-001", "name": "提交验收", "ruleIds": []string{"RUL-001"}}},
			"invariants": []map[string]any{{"id": "INV-001", "statement": "驳回后必须可重提", "ruleIds": []string{"RUL-001"}}},
			"stateMachine": []map[string]any{
				{"id": "ST-001", "from": "draft", "to": "submitted", "ruleId": "RUL-001"},
				{"id": "ST-002", "from": "submitted", "to": "accepted", "ruleId": "RUL-001"},
			},
			"domainEvents": []map[string]any{{"id": "DEV-001", "name": "验收已提交", "topic": "accept.submitted"}},
		}},
		"components": []map[string]any{
			{"id": "CMP-001", "name": "验收服务", "type": "service", "port": 8080, "ownerPbcId": "PBC-001"},
			{"id": "CMP-002", "name": "通知服务", "type": "service", "port": 8081, "ownerPbcId": "PBC-002"},
		},
		"datastores": []map[string]any{{"id": "DST-001", "name": "验收库", "kind": "postgres", "ownerPbcId": "PBC-001"}},
		"middleware": []map[string]any{{"id": "MW-001", "name": "事件总线", "kind": "kafka", "ownerPbcId": "PBC-001"}},
		"deployments": []map[string]any{
			{"id": "DEP-001", "name": "验收服务", "kind": "service", "pbcId": "PBC-001", "componentIds": []string{"CMP-001"}},
			{"id": "DEP-002", "name": "通知服务", "kind": "service", "pbcId": "PBC-002", "componentIds": []string{"CMP-002"}},
		},
		"apis": []map[string]any{
			{"id": "API-001", "name": "提交验收", "method": "POST", "path": "/api/accept", "request": "id", "response": "ok",
				"direction": "north_south", "providerPbcId": "PBC-001", "providerComponentId": "CMP-001",
				"consumers": []string{"PBC-002"}, "schema": "openapi.yaml#/paths/~1api~1accept/post"},
			{"id": "API-002", "name": "未知方向接口", "method": "GET", "path": "/api/accept/status", "response": "state",
				"providerPbcId": "PBC-001"},
		},
		"apiSpecs": []map[string]any{
			{"id": "ASPC-001", "apiId": "POST /api/accept", "direction": "north_south", "ownerPbcId": "PBC-001", "ownerComponentId": "CMP-001"},
			{"id": "ASPC-002", "apiId": "GET /api/accept/status", "ownerPbcId": "PBC-001"},
		},
		"events": []map[string]any{{"id": "EVT-001", "topic": "accept.submitted", "direction": "pub", "payload": "id",
			"producerPbcId": "PBC-001", "consumers": []string{"PBC-002"}}},
		"eventSpecs": []map[string]any{
			{"id": "ESPC-001", "topic": "accept.submitted", "direction": "pub", "producerPbcId": "PBC-001", "ownerComponentId": "CMP-001"},
			{"id": "ESPC-002", "topic": "accept.submitted", "direction": "sub", "consumerPbcIds": []string{"PBC-002"}},
		},
		"tables": []map[string]any{{
			"id": "TBL-001", "name": "acceptance", "aggregateId": "AGG-001", "pbcId": "PBC-001",
			"columns": []map[string]any{
				{"id": "COL-001", "name": "id", "type": "bigint", "primaryKey": true},
				{"id": "COL-002", "name": "state", "type": "text"},
			},
			"indexes":     []map[string]any{{"id": "IDX-001", "name": "idx_state", "columns": []string{"state"}}},
			"constraints": []map[string]any{{"id": "CONS-001", "name": "pk_acceptance", "kind": "primary"}},
		}},
		"migrations": []map[string]any{{"id": "MIG-001", "name": "001_init", "tableIds": []string{"TBL-001"}}},
		"systemSequences": []map[string]any{{
			"id": "SSEQ-001", "name": "提交验收", "scenarioId": "SCN-001",
			"messages": []map[string]any{{"id": "MSG-001", "from": "ACT-001", "to": "CMP-001", "kind": "sync", "ref": "POST /api/accept"}},
		}},
		"pbcSequences": []map[string]any{{
			"id": "PSEQ-001", "name": "域内提交", "pbcId": "PBC-001", "scenarioId": "SCN-001",
			"messages": []map[string]any{{"id": "MSG-002", "from": "CMP-001", "to": "DST-001", "kind": "sync", "ref": "POST /api/accept"}},
		}},
		"useCases": []map[string]any{{"id": "UC-001", "name": "提交验收", "actorIds": []string{"ACT-001"}, "requirementIds": []string{"REQ-001"}}},
		"acceptanceScenarios": []map[string]any{{
			"id": "AT-001", "name": "重复提交被拒绝", "given": "已提交一次", "when": "再次提交", "then": "返回 409，不产生第二条",
			"useCaseId": "UC-001", "requirementIds": []string{"REQ-001"},
		}},
		"traceLinks": []map[string]any{
			{"fromType": "requirement", "fromId": "REQ-001", "toType": "useCase", "toId": "UC-001"},
			{"fromType": "useCase", "fromId": "UC-001", "toType": "acceptanceScenario", "toId": "AT-001"},
			{"fromType": "acceptanceScenario", "fromId": "AT-001", "toType": "aggregate", "toId": "AGG-001"},
			{"fromType": "acceptanceScenario", "fromId": "AT-001", "toType": "table", "toId": "TBL-001"},
			{"fromType": "acceptanceScenario", "fromId": "AT-001", "toType": "api", "toId": "API-001"},
		},
	}
}

// seedV2AD 给单元落一版带 v2 结构的 AD，返回版本号。
func seedV2AD(t *testing.T, h *harness, unit string) string {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc="+unit, map[string]any{
		"artifact": "ad", "text": adStructureMD, "note": "v2 设计正文",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 AD：%d %v", resp.StatusCode, out)
	}
	return out["version"].(string)
}

// saveV2Structure 直接落一版 v2 结构（走 confirm 入口，让服务端盖章）。
func saveV2Structure(t *testing.T, h *harness, unit string, design map[string]any) string {
	t.Helper()
	view := adStructureViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc="+unit, map[string]any{
		"action": "confirm", "expected": view["etag"], "structure": design,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("确认 v2 结构：%d %v", resp.StatusCode, out)
	}
	return out["version"].(string)
}

// adDesignViewOf 读设计视图。
func adDesignViewOf(t *testing.T, h *harness, unit string, role Role) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-design?pbc="+unit, nil, role)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读设计视图：%d %v", resp.StatusCode, out)
	}
	return out
}

func TestADDesignViewGroupsByServerSideConclusions(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())

	view := adDesignViewOf(t, h, "bpa", RolePA)
	if view["source"] != domain.ADDesignSourceStructure {
		t.Fatalf("已确认的 v2 结构应作为视图来源：%v", view["source"])
	}
	if view["legacy"] != false || view["schemaVersion"] != float64(2) {
		t.Fatalf("v2 契约不该被标成迁移口径：legacy=%v schema=%v", view["legacy"], view["schemaVersion"])
	}
	// 概念：没写 color 的那条原样留空（不默认成任何一色）。
	concepts, _ := view["concepts"].([]any)
	if len(concepts) != 2 {
		t.Fatalf("应有两个概念：%v", view["concepts"])
	}
	second, _ := concepts[1].(map[string]any)
	if _, has := second["color"]; has {
		t.Fatalf("没写颜色的概念不该被补成某一色：%v", second)
	}
	// 接口：南北向 1 条，未标方向 1 条（不替它猜）。
	apis, _ := view["apis"].(map[string]any)
	if ns, _ := apis["northSouth"].([]any); len(ns) != 1 {
		t.Fatalf("南北向应有 1 条：%v", apis["northSouth"])
	}
	if ew, _ := apis["eastWest"].([]any); len(ew) != 0 {
		t.Fatalf("没有东西向接口：%v", apis["eastWest"])
	}
	if un, _ := apis["unlabeled"].([]any); len(un) != 1 {
		t.Fatalf("未标方向的接口应单独成组：%v", apis["unlabeled"])
	}
	// PBC 分组：两个 PBC 各带自己的服务与资源，不合并成一个框。
	groups, _ := view["pbcGroups"].([]any)
	if len(groups) != 2 {
		t.Fatalf("应有两个 PBC 分组：%v", view["pbcGroups"])
	}
	first, _ := groups[0].(map[string]any)
	if comps, _ := first["components"].([]any); len(comps) != 1 {
		t.Fatalf("PBC-001 应有自己的服务组件：%v", first["components"])
	}
	pbc, _ := first["pbc"].(map[string]any)
	if pbc["id"] != "PBC-001" || pbc["aggregateCount"] != float64(1) || pbc["tableCount"] != float64(1) {
		t.Fatalf("PBC-001 的计数应由服务端算出：%v", pbc)
	}
	// 物理层按 ownerPbcId 归到 PBC 内。
	if ds, _ := first["datastores"].([]any); len(ds) != 1 {
		t.Fatalf("PBC-001 应带自己的数据存储：%v", first["datastores"])
	}
	second2, _ := groups[1].(map[string]any)
	if ds, _ := second2["datastores"].([]any); len(ds) != 0 {
		t.Fatalf("PBC-002 不该拿到别的 PBC 的库：%v", second2["datastores"])
	}
	// AT：场景 + 四类结论 + 追溯表。
	at, _ := view["at"].(map[string]any)
	risks, _ := at["risks"].([]any)
	if len(risks) != 4 {
		t.Fatalf("四类高风险检查应各给一条结论：%v", at["risks"])
	}
	if at["traceAvailable"] != true {
		t.Fatalf("有需求时追溯表应判得了：%v", at)
	}
	rows, _ := at["traceRows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("两条需求应各有一行追溯：%v", at["traceRows"])
	}
	// 校验：三道闸的阻断数都在，且诊断带 blocks。
	val, _ := view["validation"].(map[string]any)
	gates, _ := val["gates"].(map[string]any)
	for _, g := range []string{"draft", "confirm", "authorize", "codegen"} {
		if _, ok := gates[g]; !ok {
			t.Fatalf("应给出 %s 闸的阻断数：%v", g, gates)
		}
	}
	// 动作可用性由服务端给：这一版已确认、没有阻断，所以能授权；账本里没有授权事实，
	// 所以仍是迁移口径，也就能显式转严格口径。
	actions, _ := view["actions"].(map[string]any)
	if actions["canAuthorize"] != true || actions["canTransitionToStrict"] != true {
		t.Fatalf("动作可用性应由服务端算出：%v", actions)
	}
}

func TestADDesignViewFallsBackToDraftAndSaysUnconfirmed(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	view := adDesignViewOf(t, h, "bpa", RolePA)
	if view["source"] != domain.ADDesignSourceDraft {
		t.Fatalf("未确认的结构应以草稿为来源：%v", view["source"])
	}
	if view["confirmed"] != false {
		t.Fatalf("草稿不能被说成已确认：%v", view["confirmed"])
	}
	if view["legacy"] != true {
		t.Fatalf("旧五块草稿应标成迁移口径（schemaVersion<2）：%v", view["legacy"])
	}
	// 旧五块的块在 coverage 里被判不了：不能显示成「写了 0 条」。
	cov, _ := view["coverage"].(map[string]any)
	missing, _ := cov["missing"].([]any)
	found := false
	for _, m := range missing {
		if m == "pbcs" {
			found = true
		}
	}
	if !found {
		t.Fatalf("旧契约应把 v2 各块列为判不了：%v", missing)
	}
	actions, _ := view["actions"].(map[string]any)
	if actions["canAuthorize"] != false {
		t.Fatalf("草稿不能授权：%v", actions)
	}
}

func TestADDesignViewNotFoundWithoutStructure(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	// 一版纯散文 AD：没有任何可抽的结构，也没有结构化区块。
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=bpa", map[string]any{
		"artifact": "ad", "text": "# 纯散文\n\n只有叙述，没有接口、事件、组件与数据模型。\n",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 AD：%d %v", resp.StatusCode, out)
	}
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-design?pbc=bpa", nil, RolePA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("没有结构时应 404，而不是返一份空视图：%d %v", resp.StatusCode, out)
	}
	if !strings.Contains(out["error"].(string), "没有可展示的结构") {
		t.Fatalf("404 要说清是没有结构：%v", out["error"])
	}
}

func TestADDesignViewUnknownUnitAndNoPermission(t *testing.T) {
	h := newHarness(t)
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-design?pbc=ghost", nil, RolePA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未登记单元应 404：%d %v", resp.StatusCode, out)
	}
	// 未签名会话（访客）能读，但拿不到写动作。
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	view := adDesignViewOf(t, h, "bpa", "")
	actions, _ := view["actions"].(map[string]any)
	if actions["canEdit"] != false || actions["canAuthorize"] != false {
		t.Fatalf("访客不该拿到写动作：%v", actions)
	}
	reason, _ := actions["reason"].(map[string]any)
	if !strings.Contains(reason["authorize"].(string), "权限") {
		t.Fatalf("说清为什么不能点：%v", actions["reason"])
	}
}

func TestADStructureUpdateWritesUnconfirmedDraftAndRespectsCAS(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())

	view := adDesignViewOf(t, h, "bpa", RolePA)
	// 只改一个 PBC 的名称：其余块原样保留（按稳定 ID 对齐合并）。
	patch := map[string]any{"pbcs": []map[string]any{
		{"id": "PBC-001", "name": "验收（改名）", "responsibility": "负责验收", "contextId": "CTX-001", "deploymentId": "DEP-001"},
	}}
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": patch, "note": "改 PBC 名称",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("编辑结构：%d %v", resp.StatusCode, out)
	}
	if out["confirmed"] != false {
		t.Fatalf("编辑落出来的必须是未确认草稿：%v", out)
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	groups, _ := after["pbcGroups"].([]any)
	if len(groups) != 2 {
		t.Fatalf("编辑一块不该删掉别的块：%v", after["pbcGroups"])
	}
	first, _ := groups[0].(map[string]any)
	pbc, _ := first["pbc"].(map[string]any)
	if pbc["name"] != "验收（改名）" {
		t.Fatalf("改名应落账：%v", pbc)
	}
	// 聚合/表/接口没给就不动。
	if aggs, _ := first["aggregates"].([]any); len(aggs) != 1 {
		t.Fatalf("没给聚合块时聚合应原样保留：%v", first["aggregates"])
	}
	// CAS：拿着旧 ETag 再写一次必须 409。
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": patch,
	}, RolePA)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("迟到的编辑应 409：%d %v", resp.StatusCode, out)
	}
	if out["code"] != "AD_STRUCTURE_CONFLICT" || out["retryable"] != true {
		t.Fatalf("冲突要说清可重试：%v", out)
	}
}

func TestADStructureUpdateRejectsUnknownBlock(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	before := len(bpaFacts(t, h))
	view := adDesignViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{"pbcx": []any{}},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("写错块名应 400：%d %v", resp.StatusCode, out)
	}
	if !strings.Contains(out["error"].(string), domain.CodePatchBlockUnknown) {
		t.Fatalf("报错要带稳定 code：%v", out["error"])
	}
	if got := len(bpaFacts(t, h)); got != before {
		t.Fatalf("被拒的编辑不能留事实：%d → %d", before, got)
	}
}

func TestADStructureUpdateBlocksConfirmedObjectChange(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	seedConfirmedPBC(t, h, "bpa", "PBC-001")

	// 真实抽屉形状：页面把这一条的对象原样带回来，人只改了名字。没有 decisionStatus，
	// 也不该有——「没写这个字段」不等于「把确认撤了」。
	view := adDesignViewOf(t, h, "bpa", RolePA)
	beforeFacts := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"pbcs": []map[string]any{{
				"id": "PBC-001", "name": "偷偷改名", "responsibility": "负责验收",
				"contextId": "CTX-001", "deploymentId": "DEP-001",
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("改动已确认对象应被拒绝：%d %v", resp.StatusCode, out)
	}
	if !strings.Contains(out["error"].(string), domain.CodeConfirmedObjectChanged) {
		t.Fatalf("报错要带已确认对象保护的 code：%v", out["error"])
	}
	// 被拒的编辑不能落版本：改一个名字不该留下「已保存」的痕迹。
	if got := len(bpaFacts(t, h)); got != beforeFacts {
		t.Fatalf("被拒的编辑不能落事实：%d → %d", beforeFacts, got)
	}
	if v := adDesignViewOf(t, h, "bpa", RolePA); v["version"] != view["version"] {
		t.Fatalf("被拒的编辑不能出新版本：%v → %v", view["version"], v["version"])
	}
}

// TestADStructureUpdatePartialEditKeepsUnwrittenFields 是 PR !235 复核缺陷一的守门用例：
// 抽屉里只回传被改的那一个字段时，其余字段必须保留原值。
//
// 改之前这条会红：块内按 ID 整条替换，patch 里没写的 responsibility / contextId /
// deploymentId 会被清空，接口仍回 201——人会以为「只改了名字」，实际把归属抹掉了。
func TestADStructureUpdatePartialEditKeepsUnwrittenFields(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	seedConfirmedPBC(t, h, "bpa", "PBC-001")

	view := adDesignViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"pbcs": []map[string]any{{"id": "PBC-002", "name": "通知（改名）"}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("改未确认对象不该被拦：%d %v", resp.StatusCode, out)
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	pbc := adPBCOf(t, after, "PBC-002")
	if pbc["name"] != "通知（改名）" {
		t.Fatalf("改名应落账：%v", pbc)
	}
	// 比字段值，不只比版本号：整条替换同样会出新版本，但会把没写的字段清空。
	if pbc["responsibility"] != "负责通知" || pbc["contextId"] != "CTX-002" || pbc["deploymentId"] != "DEP-002" {
		t.Fatalf("patch 没写的字段应保留原值：%v", pbc)
	}
	// 已确认的那一条不受影响：它是另一个对象，没被点名就不动。
	if got := adPBCOf(t, after, "PBC-001"); got["name"] != "验收" || got["decisionStatus"] != "confirmed" {
		t.Fatalf("没点名的已确认对象不该变：%v", got)
	}
}

// TestADStructureUpdateIgnoresStampFields 守「确认状态不能被 patch 改」：
// patch 里带 decisionStatus 既不能让对象变成 open（那是静默撤销确认），
// 也不能让没确认的对象变成 confirmed（那是绕过确认动作）。
func TestADStructureUpdateIgnoresStampFields(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	seedConfirmedPBC(t, h, "bpa", "PBC-001")

	// 只回传 decisionStatus: open（没有内容变化）：不生效，对象仍是已确认。
	view := adDesignViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"pbcs": []map[string]any{{"id": "PBC-001", "decisionStatus": "open"}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("只有盖章字段的补丁不该被拒（那是页面原样回传）：%d %v", resp.StatusCode, out)
	}
	issues, _ := out["patchIssues"].([]any)
	if len(issues) == 0 {
		t.Fatalf("忽略盖章字段要回一条诊断，不能静默：%v", out)
	}
	first, _ := issues[0].(map[string]any)
	if first["code"] != domain.CodePatchStampIgnored {
		t.Fatalf("诊断要带稳定 code：%v", issues[0])
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	if got := adPBCOf(t, after, "PBC-001"); got["decisionStatus"] != "confirmed" {
		t.Fatalf("patch 不能撤销确认：%v", got)
	}
	// 改名 + decisionStatus: open 一起给：改名仍按已确认对象保护被拦，
	// 不能靠「顺手写个 open」把保护绕过去。
	view = adDesignViewOf(t, h, "bpa", RolePA)
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"pbcs": []map[string]any{{"id": "PBC-001", "name": "偷偷改名", "decisionStatus": "open"}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), domain.CodeConfirmedObjectChanged) {
		t.Fatalf("patch 里的 decisionStatus 不能当撤销确认用：%d %v", resp.StatusCode, out)
	}
	// 没确认的对象也不能靠 patch 自称已确认。
	view = adDesignViewOf(t, h, "bpa", RolePA)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"pbcs": []map[string]any{{"id": "PBC-002", "decisionStatus": "confirmed", "confirmedBy": "冒充"}},
		},
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("只带盖章字段的补丁不该被拒：%d %v", resp.StatusCode, out)
	}
	after = adDesignViewOf(t, h, "bpa", RolePA)
	if got := adPBCOf(t, after, "PBC-002"); got["decisionStatus"] == "confirmed" || got["confirmedBy"] != nil {
		t.Fatalf("patch 不能自称已确认：%v", got)
	}
}

// TestADStructureUpdateBlocksConfirmedNestedEntity 守「保护对嵌套对象同样成立」：
// 聚合下的实体/命令、表下的列也是可被单独确认的对象，抽屉整块回传集合时不能借
// 「子对象没带 decisionStatus」把它们改掉或删掉。
func TestADStructureUpdateBlocksConfirmedNestedEntity(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	seedConfirmedPBC(t, h, "bpa", "ENT-001")

	// 抽屉形状：只给被点的聚合与它下面那条实体，实体的名字改掉、其余字段不回传。
	view := adDesignViewOf(t, h, "bpa", RolePA)
	beforeFacts := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"aggregates": []map[string]any{{
				"id": "AGG-001", "name": "验收单",
				"entities": []map[string]any{{"id": "ENT-001", "name": "偷偷改名"}},
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), domain.CodeConfirmedObjectChanged) {
		t.Fatalf("改动已确认的嵌套实体应被拒绝：%d %v", resp.StatusCode, out)
	}
	// 被拒的编辑不能落版本：改一个名字不该留下「已保存」的痕迹。
	if got := len(bpaFacts(t, h)); got != beforeFacts {
		t.Fatalf("被拒的编辑不能落事实：%d → %d", beforeFacts, got)
	}
	if after := adDesignViewOf(t, h, "bpa", RolePA); after["version"] != view["version"] {
		t.Fatalf("被拒的编辑不能出新版本：%v → %v", view["version"], after["version"])
	}
	// 删除同样要拦：整块 entities 给空不等于「撤销确认」。
	view = adDesignViewOf(t, h, "bpa", RolePA)
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"aggregates": []map[string]any{{"id": "AGG-001", "name": "验收单", "entities": []any{}}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), domain.CodeConfirmedObjectChanged) {
		t.Fatalf("删除已确认的嵌套实体应被拒绝：%d %v", resp.StatusCode, out)
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	design, _ := after["design"].(map[string]any)
	for _, raw := range design["aggregates"].([]any) {
		agg, _ := raw.(map[string]any)
		for _, e := range agg["entities"].([]any) {
			ent, _ := e.(map[string]any)
			if ent["id"] != "ENT-001" {
				continue
			}
			if ent["name"] != "验收单" || ent["decisionStatus"] != "confirmed" || ent["confirmedBy"] == nil {
				t.Fatalf("被拒的编辑不该动到嵌套实体：%v", ent)
			}
			return
		}
	}
	t.Fatalf("嵌套实体不该被删掉：%v", design["aggregates"])
}

// TestADStructureUpdateNestedPartialEditKeepsSiblingFields 守嵌套合并的另一半：
// 改未确认子对象的一个字段时，同一子对象的其余字段保留；同一数组里被一起回传的
// 已确认子对象也不因「patch 没写 decisionStatus」失去确认。
func TestADStructureUpdateNestedPartialEditKeepsSiblingFields(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2DesignWithSecondEntity())
	seedConfirmedPBC(t, h, "bpa", "ENT-001")

	// 真实抽屉形状：聚合下两条实体一起回传，ENT-001 原样带回（没写盖章），
	// ENT-002 只改名字。
	view := adDesignViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"aggregates": []map[string]any{{
				"id": "AGG-001", "name": "验收单",
				"entities": []map[string]any{
					{"id": "ENT-001", "name": "验收单"},
					{"id": "ENT-002", "name": "验收明细（改名）"},
				},
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("改未确认的嵌套实体不该被拦：%d %v", resp.StatusCode, out)
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	ents := adEntitiesOf(t, after, "AGG-001")
	if len(ents) != 2 {
		t.Fatalf("没点名的子对象应保留：%v", ents)
	}
	if ents[0]["name"] != "验收单" || ents[0]["decisionStatus"] != "confirmed" || ents[0]["confirmedBy"] == nil {
		t.Fatalf("一起回传的已确认子对象不该失去确认：%v", ents[0])
	}
	// 比字段值，不只比版本号：整体替换同样会出新版本，但会把没写的字段清空。
	if ents[1]["name"] != "验收明细（改名）" {
		t.Fatalf("改名应落账：%v", ents[1])
	}
	if ents[1]["provenance"] != "derived" || ents[1]["confidence"] != 0.6 {
		t.Fatalf("patch 没写的字段应保留原值：%v", ents[1])
	}
	if fields, _ := ents[1]["fields"].([]any); len(fields) != 1 {
		t.Fatalf("只改名字却把子对象的字段清空了：%v", ents[1])
	}
	// 同一聚合下没被 patch 提到的集合原样保留。
	agg := adAggregateOf(t, after, "AGG-001")
	if cmds, _ := agg["commands"].([]any); len(cmds) != 1 {
		t.Fatalf("只改 entities 却把聚合的 commands 抹掉了：%v", agg)
	}
}

// TestADStructureUpdateNestedNewEntityCannotSelfConfirm 守「新增子对象不能自称已确认」：
// 在已有聚合下新增一条带 decisionStatus=confirmed 的实体，字段被剥掉并回 warn。
func TestADStructureUpdateNestedNewEntityCannotSelfConfirm(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	view := adDesignViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"aggregates": []map[string]any{{
				"id": "AGG-001", "name": "验收单",
				"entities": []map[string]any{
					{"id": "ENT-003", "name": "新实体", "decisionStatus": "confirmed", "confirmedBy": "冒名"},
				},
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("新增嵌套实体应 201：%d %v", resp.StatusCode, out)
	}
	issues, _ := out["patchIssues"].([]any)
	if len(issues) == 0 || issues[0].(map[string]any)["code"] != domain.CodePatchStampIgnored {
		t.Fatalf("剥掉盖章要回 warn：%v", out["patchIssues"])
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	ents := adEntitiesOf(t, after, "AGG-001")
	if len(ents) != 2 {
		t.Fatalf("已有实体应保留、新增一条追加：%v", ents)
	}
	if ents[1]["id"] != "ENT-003" || ents[1]["name"] != "新实体" {
		t.Fatalf("新增实体应按 patch 落账：%v", ents[1])
	}
	if ents[1]["decisionStatus"] == "confirmed" || ents[1]["confirmedBy"] != nil {
		t.Fatalf("新增子对象不能自称已确认：%v", ents[1])
	}
}

// TestADStructureUpdateMixedArrayKeepsConfirmation 守第三轮复核那条：同一数组里
// 「改一条 + 加一条还没填 ID 的」是抽屉的正常形状，不能因为有一条没 ID 就整条数组
// 退回整体替换——那会把被改的那条确认状态清掉、保护判定放行。
func TestADStructureUpdateMixedArrayKeepsConfirmation(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	seedConfirmedPBC(t, h, "bpa", "ENT-001")

	// 复现：已确认的 ENT-001 改名 + 一条没有 id 的新实体，一条 patch 里一起给。
	view := adDesignViewOf(t, h, "bpa", RolePA)
	beforeFacts := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"aggregates": []map[string]any{{
				"id": "AGG-001", "name": "验收单",
				"entities": []map[string]any{
					{"id": "ENT-001", "name": "绕过改名"},
					{"name": "没有稳定 ID 的新实体"},
				},
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), domain.CodeConfirmedObjectChanged) {
		t.Fatalf("无 ID 新实体不能把已确认的改名一起带过去：%d %v", resp.StatusCode, out)
	}
	// 被拒的编辑不落版本：改一个名字不该留下「已保存」的痕迹。
	if got := len(bpaFacts(t, h)); got != beforeFacts {
		t.Fatalf("被拒的编辑不能落事实：%d → %d", beforeFacts, got)
	}
	if after := adDesignViewOf(t, h, "bpa", RolePA); after["version"] != view["version"] {
		t.Fatalf("被拒的编辑不能出新版本：%v → %v", view["version"], after["version"])
	}
	after := adDesignViewOf(t, h, "bpa", RolePA)
	ents := adEntitiesOf(t, after, "AGG-001")
	if len(ents) != 1 || ents[0]["name"] != "验收单" || ents[0]["decisionStatus"] != "confirmed" {
		t.Fatalf("被拒的编辑不该动到已确认实体：%v", ents)
	}

	// 只追加无 ID 新实体、不改任何已确认对象 → 201，旧实体原样保留。
	view = adDesignViewOf(t, h, "bpa", RolePA)
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{
			"aggregates": []map[string]any{{
				"id": "AGG-001", "name": "验收单",
				"entities": []map[string]any{{"name": "没有稳定 ID 的新实体"}},
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("只追加无 ID 新实体应 201：%d %v", resp.StatusCode, out)
	}
	after = adDesignViewOf(t, h, "bpa", RolePA)
	ents = adEntitiesOf(t, after, "AGG-001")
	if len(ents) != 2 {
		t.Fatalf("旧实体应保留、新实体追加：%v", ents)
	}
	if ents[0]["id"] != "ENT-001" || ents[0]["name"] != "验收单" ||
		ents[0]["decisionStatus"] != "confirmed" || ents[0]["confirmedBy"] == nil {
		t.Fatalf("只追加新实体不该动到已确认实体：%v", ents[0])
	}
	if fields, _ := ents[0]["fields"].([]any); len(fields) != 1 {
		t.Fatalf("已确认实体的字段应保留：%v", ents[0])
	}
	// Gitee #IL4HNO：无 ID 的新增对象由补丁层生成稳定 ID，便于后续编辑/引用。
	if ents[1]["name"] != "没有稳定 ID 的新实体" || ents[1]["id"] != "ENT-002" {
		t.Fatalf("无 ID 新实体应按 patch 追加并补稳定 ID：%v", ents[1])
	}
}

// adV2DesignWithSecondEntity 在同一聚合下加一条未确认实体（带来源标记与字段），
// 用于验证「改一个子对象不牵连另一个」。
func adV2DesignWithSecondEntity() map[string]any {
	d := adV2Design()
	aggs := d["aggregates"].([]map[string]any)
	aggs[0]["entities"] = append(aggs[0]["entities"].([]map[string]any), map[string]any{
		"id": "ENT-002", "name": "验收明细",
		"fields":     []map[string]any{{"name": "id", "type": "bigint"}},
		"provenance": "derived", "confidence": 0.6,
	})
	return d
}

// adEntitiesOf 取一个聚合下的实体原样对象（顺序即契约顺序）。
func adEntitiesOf(t *testing.T, view map[string]any, aggID string) []map[string]any {
	t.Helper()
	agg := adAggregateOf(t, view, aggID)
	raw, _ := agg["entities"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, e := range raw {
		ent, _ := e.(map[string]any)
		out = append(out, ent)
	}
	return out
}

// adAggregateOf 从设计视图里取一个聚合的原样对象（按稳定 ID）。
func adAggregateOf(t *testing.T, view map[string]any, id string) map[string]any {
	t.Helper()
	design, _ := view["design"].(map[string]any)
	for _, raw := range design["aggregates"].([]any) {
		agg, _ := raw.(map[string]any)
		if agg["id"] == id {
			return agg
		}
	}
	t.Fatalf("视图里没有聚合 %s：%v", id, design["aggregates"])
	return nil
}

// seedConfirmedPBC 把点名的对象标成已确认，再整份确认一版：
// 这样「上一份已确认快照」里就有它，编辑保护才生效。
func seedConfirmedPBC(t *testing.T, h *harness, unit, id string) {
	t.Helper()
	view := adDesignViewOf(t, h, unit, RolePA)
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-design/confirm-objects?pbc="+unit, map[string]any{
		"ids": []string{id}, "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("对象级确认 %s：%d %v", id, resp.StatusCode, out)
	}
	view2 := adStructureViewOf(t, h, unit, RolePA)
	res := view2["resolution"].(map[string]any)
	draft, _ := res["draft"].(map[string]any)
	if draft == nil {
		t.Fatalf("对象级确认后应是一版未确认草稿：%v", res)
	}
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc="+unit, map[string]any{
		"action": "confirm", "expected": view2["etag"], "structure": draft,
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("整份确认：%d %v", resp.StatusCode, out)
	}
}

// adPBCOf 从设计视图里取一个 PBC 的原样对象（按稳定 ID）。
func adPBCOf(t *testing.T, view map[string]any, id string) map[string]any {
	t.Helper()
	design, _ := view["design"].(map[string]any)
	pbcs, _ := design["pbcs"].([]any)
	for _, raw := range pbcs {
		pbc, _ := raw.(map[string]any)
		if pbc["id"] == id {
			return pbc
		}
	}
	t.Fatalf("视图里没有 PBC %s：%v", id, design["pbcs"])
	return nil
}

func TestADRevokeConfirmWritesNewDraft(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	view := adDesignViewOf(t, h, "bpa", RolePA)
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-design/confirm-objects?pbc=bpa", map[string]any{
		"ids": []string{"PBC-001"}, "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("对象级确认：%d %v", resp.StatusCode, out)
	}
	v1 := adDesignViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-design/revoke-confirm?pbc=bpa", map[string]any{
		"objectIds": []string{"PBC-001"}, "reason": "边界要重议", "expected": v1["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("撤销确认：%d %v", resp.StatusCode, out)
	}
	v2 := adDesignViewOf(t, h, "bpa", RolePA)
	design, _ := v2["design"].(map[string]any)
	pbcs, _ := design["pbcs"].([]any)
	pbc, _ := pbcs[0].(map[string]any)
	if pbc["decisionStatus"] == "confirmed" {
		t.Fatalf("撤销后对象不该还是已确认：%v", pbc)
	}
	// 缺原因必须拒绝：撤销是明确动作。
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-design/revoke-confirm?pbc=bpa", map[string]any{
		"objectIds": []string{"PBC-001"}, "expected": v2["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("撤销确认必须写原因：%d %v", resp.StatusCode, out)
	}
}

// TestADLegacyTransitionToStrict 是 P8 的迁移口径切换用例：
// legacy 单元 → transition(201) → 读结构 authorized=false、legacy=false → authorize(201) → authorized=true。
func TestADLegacyTransitionToStrict(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)

	view := adStructureViewOf(t, h, "bpa", RolePA)
	auth := view["authorization"].(map[string]any)
	if auth["legacy"] != true || auth["authorized"] != true {
		t.Fatalf("没有任何授权事实的旧单元按迁移口径读：%v", auth)
	}
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize/transition?pbc=bpa", map[string]any{
		"expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("转严格口径：%d %v", resp.StatusCode, out)
	}
	if out["legacy"] != false {
		t.Fatalf("切完不该再是迁移口径：%v", out)
	}
	after := out["authorization"].(map[string]any)
	if after["authorized"] != false {
		t.Fatalf("切完应显示未授权、需重新授权：%v", after)
	}
	// 读结构：同样说未授权，且 legacy=false。
	view2 := adStructureViewOf(t, h, "bpa", RolePA)
	auth2 := view2["authorization"].(map[string]any)
	if auth2["authorized"] != false || auth2["legacy"] == true {
		t.Fatalf("结构视图应显示严格口径下的未授权：%v", auth2)
	}
	if auth2["code"] != domain.CodeADAuthorizationRequired {
		t.Fatalf("未授权要给稳定 code：%v", auth2)
	}
	// 再切一次必须 400：已经没有可切换的东西。
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize/transition?pbc=bpa", map[string]any{
		"expected": view2["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("已经是严格口径时应 400：%d %v", resp.StatusCode, out)
	}
	// 真实授权后回到已授权。
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{
		"expected": view2["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("重新授权：%d %v", resp.StatusCode, out)
	}
	view3 := adStructureViewOf(t, h, "bpa", RolePA)
	auth3 := view3["authorization"].(map[string]any)
	if auth3["authorized"] != true || auth3["source"] != domain.ADAuthorizationSourceGrant {
		t.Fatalf("授权后应回到已授权（来源 grant）：%v", auth3)
	}
	// 账本上应有一条指向迁移口径合成 ID 的撤销事实。
	facts := bpaFacts(t, h)
	found := false
	for _, f := range facts {
		if f.Type != store.FactADAuthorizationRevoked {
			continue
		}
		if strings.Contains(string(f.Payload), domain.ADLegacyGrantID("bpa")) {
			found = true
		}
	}
	if !found {
		t.Fatalf("切换应落一条指向 %s 的撤销事实：%+v", domain.ADLegacyGrantID("bpa"), facts)
	}
}

func TestADDesignEditInputRejectsOversizeBody(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	view := adDesignViewOf(t, h, "bpa", RolePA)
	big := strings.Repeat("x", 2<<20)
	resp, _ := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "update", "expected": view["etag"], "structure": map[string]any{"pbcs": []any{map[string]any{"id": "PBC-001", "name": big}}},
	}, RolePA)
	if resp.StatusCode == http.StatusCreated {
		t.Fatalf("超限请求体不该被接受")
	}
}

// 决策记录分区（Gitee #IL48ZS T10）：GET /api/artifacts/ad-design 要带出 decisions 块。
//
// 三件事必须由服务端给、页面只摆：
//   - 四类覆盖（缺哪类、哪个对象缺）；
//   - 决策本身（原样）；
//   - 与上一版 AD 的设计比，哪些决策变了、哪些 AT 场景需要复核。
func TestADDesignViewCarriesDecisions(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	design := adV2Design()
	design["decisions"] = []map[string]any{
		{"id": "ADR-001", "kind": "pbc_boundary", "title": "验收独立成 PBC", "status": "accepted",
			"requirementIds": []string{"REQ-001"},
			"options": []map[string]any{
				{"id": "ADO-001", "name": "并入计量", "pros": []string{"对象少"}, "cons": []string{"权限混"}},
				{"id": "ADO-002", "name": "独立", "pros": []string{"边界清晰"}, "cons": []string{"多一个服务"}},
			},
			"choice": "独立", "rationale": "角色分离要求边界独立", "affects": []string{"PBC-001"}},
		{"id": "ADR-002", "kind": "aggregate_consistency", "title": "审核结论与状态同聚合", "status": "accepted",
			"options": []map[string]any{{"id": "ADO-003", "name": "同聚合", "pros": []string{"一致"}, "cons": []string{"聚合大"}}},
			"choice":  "同聚合", "rationale": "RUL-001 要求不可撤销", "affects": []string{"AGG-001"}},
		{"id": "ADR-003", "kind": "data_ownership", "title": "验收库只归验收 PBC", "status": "accepted",
			"options": []map[string]any{{"id": "ADO-004", "name": "独立库", "pros": []string{"边界"}, "cons": []string{"跨域查询"}}},
			"choice":  "独立库", "rationale": "禁止跨 PBC 写库", "affects": []string{"PBC-001", "DST-001", "TBL-001"}},
		// 第二个 PBC 也要有一条边界决策：覆盖判定是按对象逐个判的。
		{"id": "ADR-004", "kind": "pbc_boundary", "title": "通知独立成 PBC", "status": "accepted",
			"options": []map[string]any{{"id": "ADO-005", "name": "并入验收", "pros": []string{"少一个服务"}, "cons": []string{"通知重试拖累验收"}}},
			"choice":  "独立", "rationale": "通知失败不能影响验收写入", "affects": []string{"PBC-002"}},
	}
	saveV2Structure(t, h, "bpa", design)

	view := adDesignViewOf(t, h, "bpa", RolePA)
	dec, _ := view["decisions"].(map[string]any)
	if dec == nil {
		t.Fatalf("设计视图应带出 decisions 分区：%v", view)
	}
	items, _ := dec["items"].([]any)
	if len(items) != 4 {
		t.Fatalf("四条决策要原样带出：%v", dec["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != "ADR-001" || first["rationale"] != "角色分离要求边界独立" {
		t.Fatalf("决策内容不能丢：%v", first)
	}
	// 四类覆盖：PBC 边界 / 聚合一致性 / 数据所有权有记录；没有东西向接口 → 同步/异步判不了。
	cov, _ := dec["coverage"].(map[string]any)
	if cov == nil || cov["available"] != true {
		t.Fatalf("有 PBC / 聚合 / 表时应能判覆盖：%v", dec["coverage"])
	}
	kinds, _ := cov["kinds"].([]any)
	byKind := map[string]map[string]any{}
	for _, raw := range kinds {
		k, _ := raw.(map[string]any)
		byKind[k["kind"].(string)] = k
	}
	if byKind["pbc_boundary"]["recorded"] != float64(2) {
		t.Fatalf("PBC 边界应有 2 条记录（两个 PBC 各一条）：%v", byKind["pbc_boundary"])
	}
	if byKind["data_ownership"]["recorded"] != float64(1) {
		t.Fatalf("数据所有权应有 1 条记录：%v", byKind["data_ownership"])
	}
	// 有接口但没有东西向：同步/异步不需要决策，缺口为空（不是判不了——对象在，
	// 只是没有一条需要说明方向的协作契约）。
	if missing, _ := byKind["sync_async"]["missing"].([]any); len(missing) != 0 {
		t.Fatalf("没有东西向接口时不该报同步/异步缺口：%v", byKind["sync_async"])
	}
	// 冲突判据：PBC-001 有自己的库与表，没有同名冲突。
	if issues, _ := cov["issues"].([]any); len(issues) != 0 {
		t.Fatalf("四类都有记录时不该报缺口：%v", cov["issues"])
	}

	// 第一版没有上一版可比：决策影响判不了并写原因（不是空清单、也不是「没有变化」）。
	impact, _ := dec["impact"].(map[string]any)
	if impact == nil || impact["available"] != false {
		t.Fatalf("没有上一版结构时决策影响应判不了：%v", dec["impact"])
	}
	if s, _ := impact["reason"].(string); !strings.Contains(s, "旧设计") {
		t.Fatalf("判不了要写原因：%v", impact)
	}

	// 第二版：改一条决策的理由 → 人读到「哪些 AT 场景需要复核」。
	changed := adV2Design()
	changed["decisions"] = design["decisions"].([]map[string]any)
	changed["decisions"].([]map[string]any)[1]["rationale"] = "改成：审核结论可以延后写入"
	saveV2Structure(t, h, "bpa", changed)
	view2 := adDesignViewOf(t, h, "bpa", RolePA)
	dec2, _ := view2["decisions"].(map[string]any)
	impact2, _ := dec2["impact"].(map[string]any)
	if impact2 == nil || impact2["available"] != true {
		t.Fatalf("有上一版结构后应能算影响：%v", dec2["impact"])
	}
	changedIDs, _ := impact2["changedDecisions"].([]any)
	if len(changedIDs) != 1 || changedIDs[0] != "ADR-002" {
		t.Fatalf("应只报 ADR-002 变化：%v", impact2["changedDecisions"])
	}
	scenarios, _ := impact2["scenarios"].([]any)
	if len(scenarios) != 1 || scenarios[0] != "AT-001" {
		t.Fatalf("改聚合一致性决策应列出 AT-001：%v", impact2["scenarios"])
	}
}

func TestADDesignViewGzipCompression(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	saveV2Structure(t, h, "bpa", adV2Design())
	handler := h.bff.Handler()

	issueCookie := func(req *http.Request) {
		rec := httptest.NewRecorder()
		NewSessions([]byte("test-key")).Issue(rec, RolePA)
		for _, c := range rec.Result().Cookies() {
			req.AddCookie(c)
		}
	}

	// 不带 Accept-Encoding 时返回明文 JSON
	plainReq := httptest.NewRequest(http.MethodGet, "/api/artifacts/ad-design?pbc=bpa", nil)
	issueCookie(plainReq)
	plainRec := httptest.NewRecorder()
	handler.ServeHTTP(plainRec, plainReq)
	if plainRec.Code != http.StatusOK {
		t.Fatalf("明文请求应返回 200，实得 %d: %s", plainRec.Code, plainRec.Body.String())
	}
	if enc := plainRec.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("未声明 gzip 时不应设置 Content-Encoding，实得 %q", enc)
	}
	if !strings.Contains(plainRec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("应声明 Vary: Accept-Encoding，实得 %q", plainRec.Header().Get("Vary"))
	}

	// 带 Accept-Encoding: gzip 时返回 gzip 压缩体，解压后与明文完全等价且显著变小
	gzReq := httptest.NewRequest(http.MethodGet, "/api/artifacts/ad-design?pbc=bpa", nil)
	gzReq.Header.Set("Accept-Encoding", "gzip, deflate")
	issueCookie(gzReq)
	gzRec := httptest.NewRecorder()
	handler.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusOK {
		t.Fatalf("gzip 请求应返回 200，实得 %d", gzRec.Code)
	}
	if enc := gzRec.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("大体积 ad-design 响应应启用 gzip，实得 Content-Encoding=%q (raw=%d)", enc, plainRec.Body.Len())
	}
	if gzRec.Body.Len() >= plainRec.Body.Len() {
		t.Fatalf("gzip 压缩后体积应小于明文：gz=%d raw=%d", gzRec.Body.Len(), plainRec.Body.Len())
	}
	gr, err := gzip.NewReader(bytes.NewReader(gzRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip 解压初始化失败：%v", err)
	}
	defer gr.Close()
	unzipped, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gzip 读取解压内容失败：%v", err)
	}
	var gotPlain, gotGz map[string]any
	if err := json.Unmarshal(plainRec.Body.Bytes(), &gotPlain); err != nil {
		t.Fatalf("明文 JSON 解析失败：%v", err)
	}
	if err := json.Unmarshal(unzipped, &gotGz); err != nil {
		t.Fatalf("解压 JSON 解析失败：%v", err)
	}
	if gotPlain["version"] != gotGz["version"] || gotPlain["unit"] != gotGz["unit"] {
		t.Fatalf("解压后字段与明文不一致：plain=%v/%v gz=%v/%v", gotPlain["version"], gotPlain["unit"], gotGz["version"], gotGz["unit"])
	}
}
