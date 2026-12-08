package bff

import (
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// seedProject 在 projects 账本里建一个项目（/api/projects/{id}/overview 前置）。
func seedProject(t *testing.T, st *store.Store, id, name string) {
	t.Helper()
	ctx := t.Context()
	if err := st.Ensure(ctx, projectsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": id, "name": name,
	}); err != nil {
		t.Fatal(err)
	}
}

// seedUnitIn 把单元登记挂在指定项目下。
func seedUnitIn(t *testing.T, st *store.Store, id, proj string) {
	t.Helper()
	ctx := t.Context()
	if err := st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": id, "name": id, "kind": "pbc", "proj": proj,
	}); err != nil {
		t.Fatal(err)
	}
}

// 空项目：没有 BRD、没有单元，概览给空态入口（create_brd），而不是空白或报错。
func TestProjectOverviewEmptyProject(t *testing.T) {
	h := newHarness(t)
	seedProject(t, h.st, "p2", "空项目")

	resp, out := h.do(t, http.MethodGet, "/api/projects/p2/overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应 200，实际 %d %v", resp.StatusCode, out)
	}
	if out["brd"] != nil {
		t.Errorf("空项目不该有 BRD，实际 %v", out["brd"])
	}
	units, _ := out["units"].([]any)
	if len(units) != 0 {
		t.Errorf("空项目不该有单元，实际 %v", units)
	}
	ns, _ := out["nextStep"].(map[string]any)
	if ns["action"] != "create_brd" {
		t.Errorf("空项目的下一步应是 create_brd，实际 %v", ns)
	}
}

// 有 BRD 无单元：下一步 create_unit；单元内部的制品状态必须与账本一致（同轮对照）。
func TestProjectOverviewArtifactsMatchLedger(t *testing.T) {
	h := newHarness(t)
	seedProject(t, h.st, "p1", "园区")
	// 通过真实 handler 建 BRD 草稿，走生产路径而不是直接灌事实。
	if resp, out := h.do(t, http.MethodPost, "/api/projects/p1/brd", nil, RoleBA); resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("建 BRD 应成功，实际 %d %v", resp.StatusCode, out)
	}

	resp, out := h.do(t, http.MethodGet, "/api/projects/p1/overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应 200，实际 %d %v", resp.StatusCode, out)
	}
	brd, _ := out["brd"].(map[string]any)
	if brd == nil || brd["v"] == "" {
		t.Fatalf("应带上 BRD 版本，实际 %v", out["brd"])
	}
	ns, _ := out["nextStep"].(map[string]any)
	if ns["action"] != "confirm_brd" {
		t.Fatalf("BRD 草稿应先提交确认，实际 %v", ns)
	}
	h.do(t, http.MethodPost, "/api/projects/p1/brd/versions/v0.1/confirm", nil, RoleBA)
	_, out = h.do(t, http.MethodGet, "/api/projects/p1/overview", nil, RolePA)
	ns, _ = out["nextStep"].(map[string]any)
	if ns["action"] != "create_unit" {
		t.Errorf("有 BRD 无单元下一步应 create_unit，实际 %v", ns)
	}

	// 加一个制品全齐的单元：五类应全部 ready，Backlog 版本号与账本一致。
	seedUnitIn(t, h.st, "fee", "p1")
	seedCommit(t, h.st, "fee")

	_, out = h.do(t, http.MethodGet, "/api/projects/p1/overview", nil, RolePA)
	units, _ := out["units"].([]any)
	if len(units) != 1 {
		t.Fatalf("项目下应只有 fee 一个单元，实际 %v", units)
	}
	u := units[0].(map[string]any)
	arts, _ := u["artifacts"].([]any)
	// 五类制品：PRD / 原型 / AD / AT / Backlog。
	if len(arts) != len(domain.OverviewArtifacts) {
		t.Fatalf("应给出 %d 类制品，实际 %d", len(domain.OverviewArtifacts), len(arts))
	}
	want := []string{"prd", "proto", "ad", "at", "backlog"}
	for i, raw := range arts {
		a := raw.(map[string]any)
		if a["t"] != want[i] {
			t.Fatalf("第 %d 类应为 %s，实际 %v", i, want[i], a["t"])
		}
		if a["ready"] != true {
			t.Errorf("%s 应就绪（seedCommit 写了 accepted），实际 %v", want[i], a)
		}
		if a["name"] == "" || a["name"] == nil {
			t.Errorf("%s 应带中文名，实际 %v", want[i], a)
		}
	}
	// 就绪后 Backlog 版本与账本里的 accepted 版本一致（seedCommit 写的是 1.0.1）。
	if u["backlog"] != "1.0.1" {
		t.Errorf("当前 Backlog 版本应 1.0.1，实际 %v", u["backlog"])
	}
	if u["head"] != "1.0.1" {
		t.Errorf("HEAD 应 1.0.1，实际 %v", u["head"])
	}
	// 制品齐、有 HEAD、未打 tag → 下一步 tag。
	ns, _ = out["nextStep"].(map[string]any)
	if ns["action"] != "tag" {
		t.Errorf("有 HEAD 未打 tag 下一步应 tag，实际 %v", ns)
	}
	if ns["unit"] != "fee" {
		t.Errorf("下一步应点名 fee，实际 %v", ns["unit"])
	}
}

// 缺制品时按依赖序点名，且 missing 与 artifacts 的非 ready 项一致。
func TestProjectOverviewMissingArtifacts(t *testing.T) {
	h := newHarness(t)
	seedProject(t, h.st, "p1", "园区")
	// 先建 BRD，否则下一步会停在 create_brd，测不到「补制品」这一档。
	if resp, out := h.do(t, http.MethodPost, "/api/projects/p1/brd", nil, RoleBA); resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("建 BRD 应成功，实际 %d %v", resp.StatusCode, out)
	}
	h.do(t, http.MethodPost, "/api/projects/p1/brd/versions/v0.1/confirm", nil, RoleBA)
	seedUnitIn(t, h.st, "fee", "p1")
	// 只写 PRD 一个 accepted，其余都缺。
	if _, err := h.st.Append(t.Context(), "fee", store.FactArtifactDrafted, "x-ba", domain.Version{
		T: domain.PRD, V: "1.0.1", At: "11-20 17:20", By: "x-ba", Source: "生成", St: domain.StAccepted,
	}); err != nil {
		t.Fatal(err)
	}

	_, out := h.do(t, http.MethodGet, "/api/projects/p1/overview", nil, RolePA)
	u := out["units"].([]any)[0].(map[string]any)
	missing, _ := u["missing"].([]any)
	// 缺：原型 / AD / AT / Backlog（按依赖序，原型在 AD 前）。
	want := []string{"proto", "ad", "at", "backlog"}
	if len(missing) != len(want) {
		t.Fatalf("缺项应为 %v，实际 %v", want, missing)
	}
	for i := range want {
		if missing[i] != want[i] {
			t.Fatalf("缺项应保持依赖序 %v，实际 %v", want, missing)
		}
	}
	ns, _ := out["nextStep"].(map[string]any)
	if ns["action"] != "fill_artifacts" || ns["unit"] != "fee" {
		t.Errorf("应先补首个缺项并点名 fee，实际 %v", ns)
	}
	// Backlog 未就绪时字段被 omitempty 省略，解出来是 nil。
	if b, ok := u["backlog"]; ok && b != "" {
		t.Errorf("Backlog 未就绪时不应填版本，实际 %v", u["backlog"])
	}
}

// 只读语义：概览反复 GET 不应增添任何事实。
func TestProjectOverviewReadOnly(t *testing.T) {
	h := newHarness(t)
	seedProject(t, h.st, "p1", "园区")
	seedUnitIn(t, h.st, "fee", "p1")
	seedCommit(t, h.st, "fee")

	before, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	beforeProj, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		resp, _ := h.do(t, http.MethodGet, "/api/projects/p1/overview", nil, RolePA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("应 200，实际 %d", resp.StatusCode)
		}
	}
	after, _ := h.st.Load(t.Context(), "fee")
	afterProj, _ := h.st.Load(t.Context(), projectsLog)
	if len(before) != len(after) || len(beforeProj) != len(afterProj) {
		t.Fatalf("只读接口不应写事实：fee %d→%d，projects %d→%d", len(before), len(after), len(beforeProj), len(afterProj))
	}
}

// 项目不存在 404（越权语义），且不留事实。
func TestProjectOverviewUnknownProject404(t *testing.T) {
	h := newHarness(t)
	before, _ := h.st.Load(t.Context(), projectsLog)
	resp, _ := h.do(t, http.MethodGet, "/api/projects/nope/overview", nil, RolePA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未知项目应 404，实际 %d", resp.StatusCode)
	}
	after, _ := h.st.Load(t.Context(), projectsLog)
	if len(before) != len(after) {
		t.Fatalf("404 不应写事实：%d → %d", len(before), len(after))
	}
}
