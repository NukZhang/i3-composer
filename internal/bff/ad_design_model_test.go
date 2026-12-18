package bff

import (
	"net/http"
	"strings"
	"testing"

	"encoding/json"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// decodeADVersionFact 把一条制品事实解成 AD 版本。
func decodeADVersionFact(f store.Fact) (domain.Version, bool) {
	var v domain.Version
	if err := json.Unmarshal(f.Payload, &v); err != nil {
		return domain.Version{}, false
	}
	return v, v.T == domain.AD
}

// 设计模型 v2 在确认路径上的接入（Gitee #IL48ZS T1）。
//
// 两条边界：
//   - 旧契约（只有五块）确认行为不变：不写 schemaVersion，报错口径与原来一致；
//   - v2 契约多一层结构阻断：缺 ID、资源无主这类问题不允许落成已确认的结构，
//     报错里带稳定 code 与对象路径。

func TestADStructureConfirmV1WritesNoSchemaVersion(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	view := adStructureViewOf(t, h, "bpa", RolePA)
	res := view["resolution"].(map[string]any)
	draft, _ := res["draft"].(map[string]any)
	if draft == nil {
		t.Fatalf("抽取后应看得到草稿：%v", res)
	}
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "expected": view["version"], "structure": draft,
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构：%d %v", resp.StatusCode, out)
	}
	// 落账的那一版不带 schemaVersion：旧契约的确认不该被顺手升级。
	facts := bpaFacts(t, h)
	last := facts[len(facts)-1]
	ver, ok := decodeADVersionFact(last)
	if !ok || ver.Structured == nil {
		t.Fatalf("最后一版应是带结构的 AD 版本：%s", last.Payload)
	}
	if ver.Structured.SchemaVersion != 0 {
		t.Fatalf("旧五块的确认不该写 schemaVersion：%d", ver.Structured.SchemaVersion)
	}
	if strings.Contains(string(last.Payload), "schemaVersion") {
		t.Fatalf("旧契约落账字节里不该出现 schemaVersion：%s", last.Payload)
	}
}

func TestADStructureConfirmV2BlocksResourceWithoutOwner(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	// v2 契约：有一个 PBC、一个组件，但组件没有归属 PBC。
	v2 := map[string]any{
		"schemaVersion": 2,
		"pbcs":          []map[string]any{{"id": "PBC-001", "name": "收费", "responsibility": "负责收费"}},
		"components":    []map[string]any{{"id": "CMP-001", "name": "收费服务", "port": 8080}},
	}
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "structure": v2,
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("资源无主的 v2 结构不能确认：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	for _, want := range []string{"PBC_RESOURCE_NO_OWNER", "components[0]"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错要点名 code 与路径（%s），实际 %q", want, msg)
		}
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝确认不该留下事实：%d → %d", before, after)
	}
}

func TestADStructureConfirmV2SucceedsWhenStructureIsClean(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	v2 := map[string]any{
		"schemaVersion": 2,
		"pbcs":          []map[string]any{{"id": "PBC-001", "name": "收费", "responsibility": "负责收费"}},
		"components": []map[string]any{{
			"id": "CMP-001", "name": "收费服务", "port": 8080, "ownerPbcId": "PBC-001",
		}},
	}
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "structure": v2,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("干净 v2 结构应能确认：%d %v", resp.StatusCode, out)
	}
	facts := bpaFacts(t, h)
	last := facts[len(facts)-1]
	ver, ok := decodeADVersionFact(last)
	if !ok || ver.Structured == nil {
		t.Fatalf("应落一版带结构的 AD：%s", last.Payload)
	}
	if ver.Structured.SchemaVersion != domain.ADContractSchemaVersion {
		t.Fatalf("v2 契约落账应带版本号：%+v", ver.Structured)
	}
	if len(ver.Structured.PBCs) != 1 || ver.Structured.PBCs[0].ID != "PBC-001" {
		t.Fatalf("v2 各块应原样落账：%+v", ver.Structured.PBCs)
	}
}
