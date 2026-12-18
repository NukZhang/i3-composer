package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AT 判据在确认 / 授权入口上的实际效果（Gitee #IL48ZS T7 / PR !234 复核缺陷一）。
//
// 领域层的闸判定在 internal/domain 里有纯函数用例；这里验的是 HTTP 这一侧真的把它
// 翻成了 400、而且没有留下任何事实——「判出来但没人拦」正是复核指出的问题。

// atGateStructure 与 domain 的 atGateDesign 同形状：REQ-002 带业务规则、
// 没有任何验收场景覆盖它。
func atGateStructure() map[string]any {
	return map[string]any{
		"schemaVersion": 2,
		"requirements": []map[string]any{
			{"id": "REQ-001", "title": "承包商提交完工申请"},
			{"id": "REQ-002", "title": "运行主管验收"},
		},
		"businessRules": []map[string]any{
			{"id": "RUL-001", "statement": "同一申请只能验收一次", "requirementIds": []string{"REQ-002"}},
		},
		"pbcs": []map[string]any{{"id": "PBC-001", "name": "验收", "responsibility": "负责验收"}},
		"aggregates": []map[string]any{{
			"id": "AGG-001", "name": "完工申请", "root": "完工申请", "pbcId": "PBC-001",
			"entities": []map[string]any{{"id": "ENT-001", "name": "完工申请"}},
		}},
		"tables":   []map[string]any{{"id": "TBL-001", "name": "acceptance", "aggregateId": "AGG-001", "pbcId": "PBC-001"}},
		"useCases": []map[string]any{{"id": "UC-001", "name": "提交并验收", "requirementIds": []string{"REQ-001"}}},
		"activityFlows": []map[string]any{{"id": "AF-001", "name": "提交", "useCaseId": "UC-001",
			"steps": []string{"承包商提交"}}},
		"acceptanceScenarios": []map[string]any{{
			"id": "AT-001", "name": "提交后待验收", "given": "已完工", "when": "承包商提交", "then": "生成验收单",
			"useCaseId": "UC-001", "requirementIds": []string{"REQ-001"},
		}},
	}
}

// TestADConfirmRejectsUncoveredCriticalRequirement：关键需求没有场景覆盖时，
// 确认入口必须 400 且不落事实。
func TestADConfirmRejectsUncoveredCriticalRequirement(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "structure": atGateStructure(),
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("关键需求没覆盖的设计不能确认：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	for _, want := range []string{domain.CodeATCriticalRequirementUncovered, "REQ-002"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错要点名 %q，实际 %q", want, msg)
		}
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝确认不该留下事实：%d → %d", before, after)
	}
}

// TestADAuthorizeRejectsUncoveredCriticalRequirement：已确认但 AT 有阻断的契约
// 同样授权不了。这里先绕过确认入口把结构直接落成一版已确认的草稿，
// 模拟「从别处导入 / 历史版本回退」——授权闸必须独立判得出来。
func TestADAuthorizeRejectsUncoveredCriticalRequirement(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	// 直接写一版已确认的 AD（绕过确认接口的闸），再走授权入口。
	md := adStructureMD
	ver := seedADStructure(t, h, "bpa", md)
	_ = ver
	// 用 domain 侧构造确认结构，经账本事实写入。
	raw, err := json.Marshal(atGateStructure())
	if err != nil {
		t.Fatal(err)
	}
	var c domain.ADContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c = domain.StampADSchemaVersion(domain.NormalizeADContract(c))
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PO", "12-18 10:00"
	view := adStructureViewOf(t, h, "bpa", RolePA)
	cur := view["version"].(string)
	next, _ := domain.NextVersion(cur)
	if _, err := h.st.Append(t.Context(), "bpa", store.FactArtifactDrafted, "PO", domain.Version{
		T: domain.AD, V: next, At: "12-18 10:00", By: "PO", Source: domain.SourceManual,
		St: domain.StDraft, Note: "绕过确认入口的已确认结构", MD: md, Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	before := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{
		"expected": adStructureViewOf(t, h, "bpa", RolePA)["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("AT 有阻断的契约不能授权：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, domain.CodeATCriticalRequirementUncovered) {
		t.Fatalf("报错要点名 AT 阻断，实际 %q", msg)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝授权不该留下事实：%d → %d", before, after)
	}
}
