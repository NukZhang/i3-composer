package bff

import (
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 单元轨迹只读自己的账本：站点来自这个单元的 facts，标题与线路名按 units 登记补上。
func TestUnitTraceReadsOwnLedger(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	seedCommit(t, h.st, "fee") // 落 artifact.drafted × N + commit.created

	resp, out := h.do(t, http.MethodGet, "/api/units/fee/trace", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应 200，实际 %d %v", resp.StatusCode, out)
	}
	lines, _ := out["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("单单元轨迹应只有一条线路，实际 %v", lines)
	}
	line := lines[0].(map[string]any)
	if line["id"] != "fee" || line["name"] != "fee" {
		t.Fatalf("线路应是单元 id 与登记名，实际 %v", line)
	}
	// 至少有一个提交站点，且能指回 seq。
	stations, _ := out["stations"].([]any)
	var sawCommit bool
	for _, raw := range stations {
		s := raw.(map[string]any)
		if s["kind"] == "commit" {
			sawCommit = true
			if s["line"] != "fee" {
				t.Fatalf("站点 line 应是事实所在账本 fee，实际 %v", s["line"])
			}
		}
	}
	if !sawCommit {
		t.Fatalf("应出现提交站点，实际 %v", stations)
	}
}

// 未登记的单元 404，且不增添事实（只读语义）。
func TestUnitTraceUnknownUnit404(t *testing.T) {
	h := newHarness(t)
	before, _ := h.st.Load(t.Context(), "fee")
	resp, _ := h.do(t, http.MethodGet, "/api/units/nope/trace", nil, RoleSA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未知单元应 404，实际 %d", resp.StatusCode)
	}
	after, _ := h.st.Load(t.Context(), "fee")
	if len(before) != len(after) {
		t.Fatalf("只读接口不应写事实：%d → %d", len(before), len(after))
	}
}

// 项目级轨迹合并该项目下各单元账本与共享 releases 账本。
func TestProjectTraceMergesLedgers(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	// 项目 p1 + 两个单元挂在 p1 下。
	if err := h.st.Ensure(ctx, projectsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "园区",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ua", "ub"} {
		if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
			"id": id, "name": id, "kind": "pbc", "proj": "p1",
		}); err != nil {
			t.Fatal(err)
		}
		seedCommit(t, h.st, id)
	}
	// 共享账本里落一个批次，锁 ua 的 tag。
	if err := h.st.Ensure(ctx, releasesLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, releasesLog, store.FactReleaseBatch, "SA", store.ReleaseBatch{
		ID: "B-1", Proj: "p1", Env: "SIT", Units: []store.ReleaseUnit{{ID: "ua", Name: "ua", Tag: "v1.0.0"}},
	}); err != nil {
		t.Fatal(err)
	}

	resp, out := h.do(t, http.MethodGet, "/api/projects/p1/trace", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应 200，实际 %d %v", resp.StatusCode, out)
	}
	lines, _ := out["lines"].([]any)
	// ua、ub 两个单元 + releases 发布线路。
	if len(lines) != 3 {
		t.Fatalf("应合并 3 条线路（ua/ub/releases），实际 %v", lines)
	}
	stations, _ := out["stations"].([]any)
	// 两个提交 + 一个批次站点。
	if len(stations) < 3 {
		t.Fatalf("应至少 3 个站点（两提交 + 批次），实际 %v", stations)
	}
}

// 项目不存在 404。
func TestProjectTraceUnknownProject404(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.do(t, http.MethodGet, "/api/projects/nope/trace", nil, RoleSA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未知项目应 404，实际 %d", resp.StatusCode)
	}
}

// limit 透传到投影：截断时带 truncated 标记。
func TestUnitTraceLimitTruncates(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	seedCommit(t, h.st, "fee")
	resp, out := h.do(t, http.MethodGet, "/api/units/fee/trace?limit=1", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应 200，实际 %d %v", resp.StatusCode, out)
	}
	if out["truncated"] != true {
		t.Fatalf("limit=1 时应标记 truncated，实际 %v", out["truncated"])
	}
	stations, _ := out["stations"].([]any)
	if len(stations) != 1 {
		t.Fatalf("limit=1 应只留 1 个站点，实际 %d", len(stations))
	}
}
