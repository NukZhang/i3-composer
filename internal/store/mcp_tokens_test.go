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