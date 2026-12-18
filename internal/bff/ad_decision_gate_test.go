package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 决策记录的结构判据在确认 / 授权 / 生成三道闸上的实际效果
// （Gitee #IL48ZS T10 / PR !236 复核缺陷）。
//
// 领域层的闸判定在 internal/domain 有纯函数用例；这里验的是 HTTP 这一侧真的把
// block 级决策问题翻成 400、并且没有留下事实，而 warn 级的覆盖缺口只提示不拦。
// 「判出来但没人拦」正是复核指出的问题：决策诊断曾经只活在设计工作台视图里。

// decisionGateDesign 是 adV2Design 加一份给定的决策清单。
func decisionGateDesign(decisions []map[string]any) map[string]any {
	d := adV2Design()
	if decisions != nil {
		d["decisions"] = decisions
	}
	return d
}

// decisionGateFixture 是「四类都覆盖、无悬空引用」的干净决策清单。
func decisionGateFixture() []map[string]any {
	return []map[string]any{
		{"id": "ADR-001", "kind": "pbc_boundary", "title": "验收独立成 PBC", "status": "accepted",
			"options": []map[string]any{
				{"id": "ADO-001", "name": "并入计量", "pros": []string{"对象少"}, "cons": []string{"权限混"}},
				{"id": "ADO-002", "name": "独立", "pros": []string{"边界清晰"}, "cons": []string{"多一个服务"}},
			},
			"choice": "独立", "rationale": "角色分离要求边界独立", "affects": []string{"PBC-001"}},
		{"id": "ADR-002", "kind": "pbc_boundary", "title": "通知独立成 PBC", "status": "accepted",
			"options": []map[string]any{{"id": "ADO-003", "name": "并入验收", "pros": []string{"少一个服务"}, "cons": []string{"通知重试拖累验收"}}},
			"choice":  "独立", "rationale": "通知失败不能影响验收写入", "affects": []string{"PBC-002"}},
		{"id": "ADR-003", "kind": "aggregate_consistency", "title": "结论与状态同聚合", "status": "accepted",
			"options": []map[string]any{{"id": "ADO-004", "name": "同聚合", "pros": []string{"一致"}, "cons": []string{"聚合大"}}},
			"choice":  "同聚合", "rationale": "RUL-001 要求不可撤销", "affects": []string{"AGG-001"}},
		{"id": "ADR-004", "kind": "data_ownership", "title": "验收库只归验收 PBC", "status": "accepted",
			"options": []map[string]any{{"id": "ADO-005", "name": "独立库", "pros": []string{"边界"}, "cons": []string{"跨域查询"}}},
			"choice":  "独立库", "rationale": "禁止跨 PBC 写库", "affects": []string{"PBC-001", "DST-001", "TBL-001"}},
	}
}

// contractOfDesign 把 HTTP 夹具翻成领域契约（判生成闸用）。
func contractOfDesign(t *testing.T, design map[string]any) domain.ADContract {
	t.Helper()
	raw, err := json.Marshal(design)
	if err != nil {
		t.Fatal(err)
	}
	var c domain.ADContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return domain.StampADSchemaVersion(domain.NormalizeADContract(c))
}

// seedConfirmedDesign 绕过确认入口直接落一版已确认结构：确认闸拦下的坏决策，
// 还要验授权闸能独立判得出来（从别处导入 / 历史版本回退的路径）。
func seedConfirmedDesign(t *testing.T, h *harness, unit string, design map[string]any) {
	t.Helper()
	c := contractOfDesign(t, design)
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PO", "12-18 10:00"
	view := adStructureViewOf(t, h, unit, RolePA)
	next, _ := domain.NextVersion(view["version"].(string))
	if _, err := h.st.Append(t.Context(), unit, store.FactArtifactDrafted, "PO", domain.Version{
		T: domain.AD, V: next, At: "12-18 10:00", By: "PO", Source: domain.SourceManual,
		St: domain.StDraft, Note: "绕过确认入口的已确认结构", MD: adStructureMD, Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
}

// assertDecisionGatesBlock 验一条 block 级决策问题在三道闸上都被拦：
// 确认 400、授权 400，生成闸有阻断，且三道都点名同一个 code。
func assertDecisionGatesBlock(t *testing.T, h *harness, unit string, design map[string]any, code string) {
	t.Helper()
	// ---------- 确认闸 ----------
	before := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc="+unit, map[string]any{
		"action": "confirm", "structure": design,
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("决策有 %s 的设计不能确认：%d %v", code, resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, code) {
		t.Fatalf("确认报错要点名 %s，实际 %q", code, msg)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝确认不该留下事实：%d → %d", before, after)
	}

	// ---------- 生成闸 ----------
	c := contractOfDesign(t, design)
	if blocking := domain.CodegenBlockingADIssues(
		domain.ValidateADContractForCodegen(unit, c, nil, true)); !containsADIssue(blocking, code) {
		t.Fatalf("生成闸应拦下 %s：%+v", code, blocking)
	}

	// ---------- 授权闸 ----------
	seedConfirmedDesign(t, h, unit, design)
	before = len(bpaFacts(t, h))
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc="+unit, map[string]any{
		"expected": adStructureViewOf(t, h, unit, RolePA)["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("决策有 %s 的构造不能授权：%d %v", code, resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, code) {
		t.Fatalf("授权报错要点名 %s，实际 %q", code, msg)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝授权不该留下事实：%d → %d", before, after)
	}
}

// containsADIssue 按生成闸的 Where（CODE @ 路径）匹配 code。
func containsADIssue(issues []domain.ADIssue, code string) bool {
	for _, i := range issues {
		if strings.HasPrefix(i.Where, code+" @ ") {
			return true
		}
	}
	return false
}

// TestADDecisionDanglingAffectsBlocksAllGates：affects 指向不存在的对象是 block 级。
func TestADDecisionDanglingAffectsBlocksAllGates(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	decisions := decisionGateFixture()
	decisions[0]["affects"] = []string{"PBC-404"}
	assertDecisionGatesBlock(t, h, "bpa", decisionGateDesign(decisions), domain.CodeDecisionAffectsUnknown)
}

// TestADDecisionDanglingSupersededByBlocksAllGates：取代关系指向不存在的决策是 block 级。
func TestADDecisionDanglingSupersededByBlocksAllGates(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	decisions := decisionGateFixture()
	decisions[0]["supersededBy"] = "ADR-404"
	assertDecisionGatesBlock(t, h, "bpa", decisionGateDesign(decisions), domain.CodeDecisionSupersededUnknown)
}

// TestADDecisionDuplicateIDBlocksAllGates：两条决策同一个 ID 是 block 级
// （decisions 不在 ValidateADDesignModel 的 ID 查重范围里，由决策结构校验自己判）。
func TestADDecisionDuplicateIDBlocksAllGates(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	decisions := decisionGateFixture()
	decisions[1]["id"] = decisions[0]["id"]
	assertDecisionGatesBlock(t, h, "bpa", decisionGateDesign(decisions), domain.CodeIDDuplicate)
}

// TestADDecisionCoverageGapsDoNotBlockGates 是反向用例：只有四类覆盖缺口与
// warn 级决策问题时，确认、授权都放行，生成闸也没有阻断。
//
// 这条防的是「顺手把 warn 升成 block」：覆盖缺口是「还没补」，不是「补错了」。
// 一上来就拦会让所有旧单元确认不了。
func TestADDecisionCoverageGapsDoNotBlockGates(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedV2AD(t, h, "bpa")
	// 一条决策都不写 + 一条状态/类别写错、已接受却缺方案与理由的决策：全是 warn。
	design := decisionGateDesign([]map[string]any{{
		"id": "ADR-001", "kind": "not_a_kind", "title": "未分类的决策", "status": "approved",
		"affects": []string{"PBC-001"},
	}})

	// ---------- 确认闸：放行 ----------
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "structure": design,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("只有覆盖缺口的设计应能确认（warn 不拦）：%d %v", resp.StatusCode, out)
	}

	// ---------- 生成闸：有诊断但不阻断 ----------
	c := contractOfDesign(t, design)
	gated := domain.ValidateADContractForCodegen("bpa", c, nil, true)
	if blocking := domain.CodegenBlockingADIssues(gated); len(blocking) != 0 {
		t.Fatalf("覆盖缺口不该拦生成：%+v", blocking)
	}
	if !containsADIssue(gated, domain.CodeDecisionPBCBoundaryMissing) {
		t.Fatalf("生成闸的诊断里应看得见覆盖缺口（不拦，但不是看不见）：%+v", gated)
	}

	// ---------- 授权闸：放行 ----------
	before := len(bpaFacts(t, h))
	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{
		"expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("只有覆盖缺口的设计应能授权（warn 不拦）：%d %v", resp.StatusCode, out)
	}
	if after := len(bpaFacts(t, h)); after != before+1 {
		t.Fatalf("授权应落一条事实：%d → %d", before, after)
	}
}
