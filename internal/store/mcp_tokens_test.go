package store

import (
	"encoding/json"
	"testing"
)

// MCP 令牌投影（Gitee #IL367H）：轮换是同一个 id 上的新签发，投影只有一行；
// 吊销不改变次序，按项目过滤，载荷解不开按账本损坏处理。

func mcpTokenFact(t *testing.T, typ string, payload any) Fact {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Fact{Type: typ, Actor: "SA", Payload: b}
}

func TestProjectMCPTokensRotationKeepsOneRow(t *testing.T) {
	facts := []Fact{
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt1", Proj: "p1", Mask: "old****mask", By: "SA", At: "12-16 10:00"}),
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt1", Proj: "p1", Mask: "new****mask", By: "SA", At: "12-16 11:00"}),
	}
	v, err := ProjectMCPTokens(facts, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.List) != 1 {
		t.Fatalf("轮换不应追加第二行：%+v", v.List)
	}
	if v.List[0].Mask != "new****mask" || v.List[0].At != "12-16 11:00" {
		t.Fatalf("轮换后应显示新掩码与时间：%+v", v.List[0])
	}
}

func TestProjectMCPTokensRevokeAndFilter(t *testing.T) {
	facts := []Fact{
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt1", Proj: "p1", Mask: "a****a"}),
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt2", Proj: "p2", Mask: "b****b"}),
		mcpTokenFact(t, FactMCPTokenRevoked, map[string]string{"id": "mt1", "revokedBy": "SA", "revokedAt": "12-16 12:00"}),
		// 轮换一个已吊销的令牌不会被允许，但迟到的签发事实也不能让吊销失效。
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt1", Proj: "p1", Mask: "c****c"}),
	}
	v, err := ProjectMCPTokens(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.List) != 1 {
		t.Fatalf("按项目过滤后只应有 p1 的一行：%+v", v.List)
	}
	if !v.List[0].Revoked || v.List[0].RevokedAt != "12-16 12:00" {
		t.Fatalf("吊销状态必须保留：%+v", v.List[0])
	}
	if v.List[0].Mask != "c****c" {
		t.Fatalf("迟到的签发事实覆盖展示字段（吊销不受影响）：%+v", v.List[0])
	}
	if got := v.ActiveMCPTokens("p1"); len(got) != 0 {
		t.Fatalf("已吊销的不算有效：%+v", got)
	}
}

func TestProjectMCPTokensBadPayload(t *testing.T) {
	bad := Fact{Type: FactMCPTokenIssued, Payload: json.RawMessage("{")}
	if _, err := ProjectMCPTokens([]Fact{bad}, ""); err == nil {
		t.Fatal("解不开的载荷应按账本损坏报错")
	}
}

func TestProjectMCPTokensPlatformScopeAndLegacyCompat(t *testing.T) {
	facts := []Fact{
		// 存量单项目事实：无 scope 字段，仅含 proj="p1"。
		mcpTokenFact(t, FactMCPTokenIssued, map[string]any{"id": "mt-legacy", "proj": "p1", "mask": "leg****0001"}),
		// 新版平台级全项目事实：含 scope="all" 与 label。
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt-all", Scope: MCPTokenScopeAll, Label: "张三 · MacBook", Mask: "all****0002"}),
		// 轮换全项目令牌时不传 label 应保留原 label。
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt-all", Scope: MCPTokenScopeAll, Mask: "all****0003"}),
		// 预留多项目白名单字段测试。
		mcpTokenFact(t, FactMCPTokenIssued, MCPToken{ID: "mt-wl", Scope: MCPTokenScopeAll, AllowedProjects: []string{"p1", "p2"}, Mask: "wl****0004"}),
	}

	allView, err := ProjectMCPTokens(facts, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(allView.List) != 3 {
		t.Fatalf("全量查询应返回 3 把令牌：%+v", allView.List)
	}

	leg, ok := allView.MCPTokenByID("mt-legacy")
	if !ok || leg.Scope != MCPTokenScopeProject || leg.IsAllProjects() || leg.Proj != "p1" {
		t.Fatalf("存量单项目令牌应自动归一化为 scope=project：%+v", leg)
	}
	if !leg.AllowsProject("p1") || leg.AllowsProject("p2") {
		t.Fatalf("存量单项目令牌访问边界不对：%+v", leg)
	}

	plat, ok := allView.MCPTokenByID("mt-all")
	if !ok || plat.Scope != MCPTokenScopeAll || !plat.IsAllProjects() || plat.Proj != "" {
		t.Fatalf("平台全项目令牌归一化不对：%+v", plat)
	}
	if plat.Label != "张三 · MacBook" || plat.Mask != "all****0003" {
		t.Fatalf("轮换应保留原 label 并更新 mask：%+v", plat)
	}
	if !plat.AllowsProject("p1") || !plat.AllowsProject("p-any") {
		t.Fatalf("全项目令牌应允许任意活跃项目：%+v", plat)
	}

	wl, ok := allView.MCPTokenByID("mt-wl")
	if !ok || !wl.AllowsProject("p1") || !wl.AllowsProject("p2") || wl.AllowsProject("p3") {
		t.Fatalf("预留 AllowedProjects 白名单边界不对：%+v", wl)
	}

	// 按项目过滤保持兼容：只返回显式绑定 p1 的旧令牌。
	scopedView, err := ProjectMCPTokens(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(scopedView.List) != 1 || scopedView.List[0].ID != "mt-legacy" {
		t.Fatalf("按 proj=p1 过滤应仅返回绑定 p1 的旧令牌：%+v", scopedView.List)
	}
	if got := allView.ActiveMCPTokens(""); len(got) != 3 {
		t.Fatalf("ActiveMCPTokens(\"\") 应返回全部 3 把未吊销令牌：%+v", got)
	}
}