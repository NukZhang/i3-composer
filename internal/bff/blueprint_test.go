package bff

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 蓝图的写入路径（Gitee #IL2RJ5）。
//
// 这里验的是「能不能落账、越权会不会留事实、环会不会拦下」，
// 判定本身的纯函数单测在 internal/domain/blueprint_test.go。

// blueprintProject 建一个项目并登记两个单元，返回项目 id。
func blueprintProject(t *testing.T, h *harness, name string, units ...string) string {
	t.Helper()
	created, project := h.do(t, http.MethodPost, "/api/projects", map[string]string{"name": name}, RolePA)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("创建项目：%d %v", created.StatusCode, project)
	}
	proj := project["id"].(string)
	for _, id := range units {
		resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
			"id": id, "name": id, "kind": "pbc", "proj": proj,
		}, RolePA)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("登记单元 %s：%d %v", id, resp.StatusCode, out)
		}
	}
	return proj
}

func blueprintFacts(t *testing.T, h *harness) []store.Fact {
	t.Helper()
	facts, err := h.st.Load(t.Context(), store.UnitsLog)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func TestBlueprintEdgesLedgerAndProjectionRebuild(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图落账", "bpweb", "bpfee")
	path := "/api/projects/" + proj + "/blueprint/edges"
	resp, out := h.do(t, http.MethodPut, path, map[string]any{
		"edges": []map[string]string{{"from": "bpweb", "to": "bpfee", "via": "GET /api/fees"}},
	}, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登记依赖边：%d %v", resp.StatusCode, out)
	}
	facts := blueprintFacts(t, h)
	var edgeFact *store.Fact
	for i := range facts {
		if facts[i].Type == store.FactBlueprintEdge {
			edgeFact = &facts[i]
		}
	}
	if edgeFact == nil {
		t.Fatal("依赖边没有落账")
	}
	if edgeFact.Actor != "PA" {
		t.Fatalf("落账要带角色归因，实际 %q", edgeFact.Actor)
	}
	// 从账本重建投影：读接口与直接重放必须一致。
	view, err := store.ProjectBlueprint(facts, proj)
	if err != nil {
		t.Fatalf("重放失败：%v", err)
	}
	if len(view.Edges) != 1 || view.Edges[0].From != "bpweb" || view.Edges[0].To != "bpfee" {
		t.Fatalf("重放出的边不符：%+v", view.Edges)
	}
	resp, got := h.do(t, http.MethodGet, "/api/projects/"+proj+"/blueprint", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读蓝图：%d %v", resp.StatusCode, got)
	}
	edges, _ := got["edges"].([]any)
	if len(edges) != 1 {
		t.Fatalf("蓝图读接口应回一条边，实际 %v", got["edges"])
	}
	plan, _ := got["plan"].(map[string]any)
	if has, _ := plan["hasCycle"].(bool); has {
		t.Fatalf("一条边不该被判成环：%v", plan)
	}
	order, _ := plan["order"].([]any)
	if len(order) != 2 || order[0] != "bpfee" {
		t.Fatalf("顺序应是被调用方在前，实际 %v", order)
	}
}

func TestBlueprintEdgesCycleRejectedWithoutFact(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图成环", "bpa", "bpb", "bpc")
	path := "/api/projects/" + proj + "/blueprint/edges"
	before := len(blueprintFacts(t, h))
	resp, out := h.do(t, http.MethodPut, path, map[string]any{
		"edges": []map[string]string{
			{"from": "bpa", "to": "bpb", "via": "x"},
			{"from": "bpb", "to": "bpc", "via": "y"},
			{"from": "bpc", "to": "bpa", "via": "z"},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("三元环应保存失败：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	for _, want := range []string{"bpa", "bpb", "bpc", "→", "环"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错应指出环上的单元链（缺 %q）：%s", want, msg)
		}
	}
	chain, _ := out["cyclePath"].([]any)
	if len(chain) != 4 || chain[0] != chain[3] {
		t.Fatalf("cyclePath 应是首尾相同的闭环，实际 %v", chain)
	}
	if after := len(blueprintFacts(t, h)); after != before {
		t.Fatalf("成环的保存不该留下事实：before=%d after=%d", before, after)
	}
}

func TestBlueprintEdgesRequireSessionAndRegisteredUnits(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图权限", "bpx", "bpy")
	path := "/api/projects/" + proj + "/blueprint/edges"
	before := len(blueprintFacts(t, h))
	// 未签名会话：403 且不留事实。
	resp, _ := h.do(t, http.MethodPut, path, map[string]any{
		"edges": []map[string]string{{"from": "bpx", "to": "bpy"}},
	}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403，实际 %d", resp.StatusCode)
	}
	if after := len(blueprintFacts(t, h)); after != before {
		t.Fatalf("越权请求不该留下事实：before=%d after=%d", before, after)
	}
	// 引用未登记的单元：400 且不留事实。
	resp, out := h.do(t, http.MethodPut, path, map[string]any{
		"edges": []map[string]string{{"from": "bpx", "to": "bpnope"}},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("引用未登记单元应 400，实际 %d %v", resp.StatusCode, out)
	}
	if !strings.Contains(fmt.Sprint(out["error"]), "bpnope") {
		t.Fatalf("报错应点名那个没登记的单元：%v", out)
	}
	if after := len(blueprintFacts(t, h)); after != before {
		t.Fatalf("非法引用不该留下事实：before=%d after=%d", before, after)
	}
	// 自环：400。
	resp, _ = h.do(t, http.MethodPut, path, map[string]any{
		"edges": []map[string]string{{"from": "bpx", "to": "bpx"}},
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("自环应 400，实际 %d", resp.StatusCode)
	}
}

func TestBlueprintUnitMetaUnknownWhenNothingExtractable(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图接口", "bpm")
	// 单元还没有 AD：契约判不了，并且说清缺什么。
	resp, got := h.do(t, http.MethodGet, "/api/projects/"+proj+"/blueprint", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读蓝图：%d %v", resp.StatusCode, got)
	}
	units, _ := got["units"].([]any)
	if len(units) != 1 {
		t.Fatalf("应只列本项目一个单元：%v", got["units"])
	}
	u, _ := units[0].(map[string]any)
	contract, _ := u["contract"].(map[string]any)
	if unknown, _ := contract["unknown"].(bool); !unknown {
		t.Fatalf("没有 AD 也没有登记时应判不了：%v", contract)
	}
	if missing, _ := contract["missing"].(string); !strings.Contains(missing, "判不了") {
		t.Fatalf("缺证据说明要写清「判不了」：%v", contract)
	}
	// 手填一条：来源标手工登记、已确认。
	resp, out := h.do(t, http.MethodPut, "/api/projects/"+proj+"/units/bpm/blueprint", map[string]any{
		"apis": []map[string]string{{"name": "列表", "method": "get", "path": "/api/items"}},
	}, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登记接口：%d %v", resp.StatusCode, out)
	}
	resp, got = h.do(t, http.MethodGet, "/api/projects/"+proj+"/blueprint", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("复读蓝图：%d %v", resp.StatusCode, got)
	}
	units, _ = got["units"].([]any)
	u, _ = units[0].(map[string]any)
	contract, _ = u["contract"].(map[string]any)
	apis, _ := contract["apis"].([]any)
	if len(apis) != 1 {
		t.Fatalf("登记后应有一条接口：%v", contract)
	}
	api, _ := apis[0].(map[string]any)
	if api["source"] != domain.SourceManualRegister || api["confirmed"] != true || api["method"] != "GET" {
		t.Fatalf("手填条目应标手工登记且已确认：%v", api)
	}
	if unknown, _ := contract["unknown"].(bool); unknown {
		t.Fatalf("登记后不该再判不了：%v", contract)
	}
}

func TestBlueprintContractPrefilledFromADIsUnconfirmed(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图 AD 预填", "bpad")
	// 给这个单元落一版 AD：接口写在表格里、事件写在正文里。
	ad := "# bpad · 技术设计\n\n## 3. 接口\n| 方法 | 路径 | 说明 |\n|---|---|---|\n" +
		"| GET | `/api/bpad` | 列表 |\n| POST | `/api/bpad/generate` | 批量生成 |\n\n" +
		"## 5. 事件\n发布事件主题 `bpad.item.created`，供下游订阅。\n"
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=bpad", map[string]any{
		"artifact": "ad", "text": ad, "note": "抽取用 AD",
	}, RolePA)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 AD 草稿：%d %v", resp.StatusCode, out)
	}
	resp, got := h.do(t, http.MethodGet, "/api/projects/"+proj+"/blueprint", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读蓝图：%d %v", resp.StatusCode, got)
	}
	units, _ := got["units"].([]any)
	if len(units) != 1 {
		t.Fatalf("应只列本项目一个单元：%v", got["units"])
	}
	u, _ := units[0].(map[string]any)
	contract, _ := u["contract"].(map[string]any)
	if unknown, _ := contract["unknown"].(bool); unknown {
		t.Fatalf("AD 里有接口声明，不该判不了：%v", contract)
	}
	apis, _ := contract["apis"].([]any)
	if len(apis) != 2 {
		t.Fatalf("应从 AD 抽到两条接口：%v", contract)
	}
	for _, row := range apis {
		api, _ := row.(map[string]any)
		if api["source"] != domain.SourceADExtract || api["confirmed"] != false {
			t.Fatalf("抽自 AD 的条目必须标抽自 AD 且未确认：%v", api)
		}
		if api["adVersion"] == "" {
			t.Fatalf("抽自 AD 的条目要带版本供回查：%v", api)
		}
	}
	events, _ := contract["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("应从 AD 抽到一个事件：%v", contract)
	}
	ev, _ := events[0].(map[string]any)
	if ev["topic"] != "bpad.item.created" || ev["direction"] != "pub" || ev["confirmed"] != false {
		t.Fatalf("事件抽取不符：%v", ev)
	}
}

func TestBlueprintUnitMetaRequiresSession(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图接口权限", "bpz")
	before := len(blueprintFacts(t, h))
	resp, _ := h.do(t, http.MethodPut, "/api/projects/"+proj+"/units/bpz/blueprint", map[string]any{
		"apis": []map[string]string{{"name": "x", "method": "GET", "path": "/x"}},
	}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403，实际 %d", resp.StatusCode)
	}
	if after := len(blueprintFacts(t, h)); after != before {
		t.Fatalf("越权请求不该留下事实：before=%d after=%d", before, after)
	}
}

func TestReleaseBlockedByBlueprintDependency(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "蓝图发布", "bpw", "bpd")
	// 登记依赖：bpw 调 bpd。两者都只有 tag、没上线。
	if resp, out := h.do(t, http.MethodPut, "/api/projects/"+proj+"/blueprint/edges", map[string]any{
		"edges": []map[string]string{{"from": "bpw", "to": "bpd", "via": "GET /api/d"}},
	}, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("登记依赖：%d %v", resp.StatusCode, out)
	}
	// 给 bpd 一个 tag（但没有部署事实）：单发 bpw 必须被蓝图拦下。
	if _, err := h.st.Append(t.Context(), "bpd", store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No: "1.0.1", By: "fast", At: "2026-12-15 10:00:00",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "bpd", store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "bpw", store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No: "1.0.1", By: "fast", At: "2026-12-15 10:01:00",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "bpw", store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"bpw"},
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("依赖未上线时发调用方应被蓝图拦下：%d %v", resp.StatusCode, out)
	}
	if !strings.Contains(fmt.Sprint(out["error"]), "还没上线") {
		t.Fatalf("拒绝原因应说清依赖还没上线：%v", out)
	}
	blockers, _ := out["blockers"].([]any)
	if len(blockers) == 0 {
		t.Fatalf("拒绝时应带 blockers 供页面展示：%v", out)
	}
}
