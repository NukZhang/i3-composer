package bff

import (
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 派单改成 x-architect 之后，历史账本里 by=x-fe 的 AD 版本必须照旧可读、
// 可编辑、可确认、可用作构建输入（IL48ZS 验收口径：历史记录保留实际执行人，不回填）。
//
// 这条用例故意用旧事实造账：By 写 x-fe，确认与编辑都走人的角色（PA），
// 证明系统没有拿「当前派单表」去反查或改写历史版本的归属。
func TestLegacyADVersionOwnedByFEStaysUsable(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "legacy-ad")
	md := adStructureMD
	// 模拟旧账本：这一版 AD 是当时 x-fe 生成的。
	facts, err := h.st.Load(t.Context(), "legacy-ad")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "legacy-ad", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.AD, V: "1.0.1", At: "12-01 10:00", By: "x-fe", Source: domain.SourceSpecGenerated,
		St: domain.StDraft, MD: md,
	}, store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}

	// 1. 版本列表照实读回 by=x-fe：不回填成当前派单的 x-architect。
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/versions?pbc=legacy-ad&artifact=ad", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读 AD 版本列表：%d %v", resp.StatusCode, out)
	}
	rows, _ := out["versions"].([]any)
	if len(rows) != 1 {
		t.Fatalf("应有 1 版 AD，实际 %d", len(rows))
	}
	row, _ := rows[0].(map[string]any)
	if row["by"] != "x-fe" {
		t.Fatalf("历史版本的执行人必须保留原值 x-fe，实际 %v", row["by"])
	}

	// 2. 编辑：人改的是正文，新版本记人的角色，不是任何 X worker。
	resp, out = h.do(t, http.MethodPost, "/api/artifacts?pbc=legacy-ad", map[string]any{
		"artifact": "ad", "text": md + "\n## 5. 补充\n人工补一句。\n", "note": "人工修订",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("编辑历史 AD：%d %v", resp.StatusCode, out)
	}
	fresh := out["version"].(string)

	// 3. 确认：走结构化确认（人拍板），服务端记确认人而不是生成者。
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=legacy-ad", map[string]any{
		"action": "extract", "expected": fresh,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	view := adStructureViewOf(t, h, "legacy-ad", RolePA)
	res := view["resolution"].(map[string]any)
	draft, _ := res["draft"].(map[string]any)
	if draft == nil {
		t.Fatalf("抽取后应有未确认草稿：%v", res)
	}
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=legacy-ad", map[string]any{
		"action": "confirm", "expected": view["version"].(string), "structure": draft,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构：%d %v", resp.StatusCode, out)
	}
	if out["confirmedBy"] != "PA" {
		t.Fatalf("确认人应是 PA：%v", out["confirmedBy"])
	}

	// 4. 构建输入：确认版 AD 结构可被既有代码生成入口消费。
	v := mustView(t, h, "legacy-ad")
	latest, ok := adLatestVersion(v)
	if !ok {
		t.Fatal("应有 AD 版本")
	}
	resolved := domain.ResolveADStructure("legacy-ad", latest)
	if resolved.Structure == nil {
		t.Fatalf("确认后应以结构为准：%+v", resolved)
	}
	c, ok := domain.ConfirmedADContract("legacy-ad", latest)
	if !ok || c == nil {
		t.Fatalf("确认版应能作为代码生成输入：%+v", resolved)
	}
	files := codegen.DDDGoFiles(codegen.Spec{UnitID: "legacy-ad", UnitName: "历史 AD 单元", Kind: "pbc", ADContract: c})
	if len(files) == 0 {
		t.Fatal("已确认契约应能产出 DDD 代码骨架")
	}
}

func mustView(t *testing.T, h *harness, unit string) *store.View {
	t.Helper()
	facts, err := h.st.Load(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
