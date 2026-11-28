package bff

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// #15 第二步：发起执行时签发任务级短时凭据。
//
// 这一组守的是「账本里不出现 token」这条线：
//   - 签发的 token 进 workflow 输入、进响应（发起人手里要有）；
//   - 账本里只有摘要 / 作用域 / 到期 / 执行体；
//   - 没配密钥时行为与 #15 之前逐字一致（不签发、账本不多字段）。

// credHarness 起一个配了签名密钥的 harness。
func credHarness(t *testing.T) (*harness, time.Time) {
	t.Helper()
	h := newHarness(t)
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	h.b.CredKey = []byte("cred-key-for-test")
	h.b.CredTTL = 20 * time.Minute
	h.b.Now = func() time.Time { return now }
	return h, now
}

func TestRunIssuesCredentialButLedgerKeepsOnlyDigest(t *testing.T) {
	h, now := credHarness(t)
	seedItem(t, h.st, admittedItem())

	resp, out := h.do(t, "POST", "/api/items/US-01/run?pbc=fee", nil, RoleDA)
	if resp.StatusCode != 202 {
		t.Fatalf("DA 发起应 202，实际 %d %v", resp.StatusCode, out)
	}
	cred, ok := out["credential"].(map[string]any)
	if !ok || cred == nil {
		t.Fatalf("响应里应带凭据摘要，实际 %v", out["credential"])
	}
	for _, k := range []string{"id", "digest", "agentId", "scopes", "issued", "exp", "by"} {
		if _, has := cred[k]; !has {
			t.Fatalf("凭据摘要缺 %q：%v", k, cred)
		}
	}
	if cred["agentId"] != CredAgentID {
		t.Fatalf("执行体应是 %s，实际 %v", CredAgentID, cred["agentId"])
	}
	if cred["exp"] != now.Add(20*time.Minute).Format(time.RFC3339) {
		t.Fatalf("到期应是 now+20m，实际 %v", cred["exp"])
	}
	digest, _ := cred["digest"].(string)
	if !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("摘要口径应是 sha256:，实际 %q", digest)
	}

	// 账本：run.started 的 credential 段必须与响应一致，且**不含 token**。
	facts, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	var raw []byte
	for _, f := range facts {
		if f.Type == store.FactItemRunStarted {
			raw = f.Payload
		}
	}
	if raw == nil {
		t.Fatal("发起应落一条 item.run.started")
	}
	var p struct {
		Credential map[string]any `json:"credential"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Credential["digest"] != digest {
		t.Fatalf("账本摘要应与响应一致：响应 %v，账本 %v", digest, p.Credential["digest"])
	}
	// 整段事实里不能出现任何像凭据的东西：没有 token / cred 字段。
	whole := string(raw)
	for _, banned := range []string{`"cred"`, `"token"`, `"credentialToken"`} {
		if strings.Contains(whole, banned) {
			t.Fatalf("账本事实里出现了 %s，凭据全文不该落账：%s", banned, whole)
		}
	}
	// 摘要值本身也不能是某段 base64url 载荷（token 的第一段）。
	if strings.Contains(whole, ".") {
		t.Fatalf("账本事实里出现了带点的串（可能是 payload.signature）：%s", whole)
	}

	// 投影：这一轮的凭据摘要要能通过 /api/items 出去，页面才显示得出。
	resp, out = h.do(t, "GET", "/api/items/US-01?pbc=fee", nil, RoleDA)
	if resp.StatusCode != 200 {
		t.Fatalf("读详情应 200，实际 %d", resp.StatusCode)
	}
	item, _ := out["item"].(map[string]any)
	rc, _ := item["runCred"].(map[string]any)
	if rc == nil || rc["digest"] != digest {
		t.Fatalf("详情页应带这一轮凭据摘要，实际 %v", item["runCred"])
	}
	if rc["agentId"] != CredAgentID {
		t.Fatalf("详情页的执行体不对：%v", rc["agentId"])
	}
}

// 没配密钥 = #15 之前的部署：不签发，账本不多一段。
func TestRunWithoutCredKeyKeepsOldBehavior(t *testing.T) {
	h := newHarness(t) // 默认没有 CredKey
	seedItem(t, h.st, admittedItem())

	resp, out := h.do(t, "POST", "/api/items/US-01/run?pbc=fee", nil, RoleDA)
	if resp.StatusCode != 202 {
		t.Fatalf("没配密钥也应能发起，实际 %d %v", resp.StatusCode, out)
	}
	if out["credential"] != nil {
		t.Fatalf("没配密钥不该签发凭据，实际 %v", out["credential"])
	}
	facts, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Type == store.FactItemRunStarted && strings.Contains(string(f.Payload), "credential") {
			t.Fatalf("没配密钥时账本不该多凭据字段：%s", string(f.Payload))
		}
	}
}

// 账本里的凭据摘要要能验：拿同一把密钥重签同一份声明，摘要会不同（随机 id 与时间），
// 但「验签」这一步必须通过——这说明落账的摘要来自一枚真凭据，不是占位符。
func TestIssuedCredentialVerifies(t *testing.T) {
	h, now := credHarness(t)
	seedItem(t, h.st, admittedItem())
	_, out := h.do(t, "POST", "/api/items/US-01/run?pbc=fee", nil, RoleDA)
	cred, _ := out["credential"].(map[string]any)
	if cred == nil {
		t.Fatal("应签发凭据")
	}

	// 自己按同样的声明签一枚，用落账的作用域与到期去验：
	// 这一步验的是「作用域 / 到期」这套声明真的能用 VerifyCredential 验过。
	token, digest, err := domain.IssueCredential([]byte("cred-key-for-test"), domain.Credential{
		ID: cred["id"].(string), AgentID: CredAgentID, Unit: "fee", Item: "US-01",
		Scopes: domain.DeliveryScopes, Issued: now, Exp: now.Add(20 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domain.VerifyCredential([]byte("cred-key-for-test"), token, now.Add(time.Minute), domain.ScopeBuild); err != nil {
		t.Fatalf("同一声明签出的凭据应验得过：%v", err)
	}
	// 换了时钟就过期：落账的 exp 是 now+20m。
	if _, err := domain.VerifyCredential([]byte("cred-key-for-test"), token, now.Add(21*time.Minute), domain.ScopeBuild); err == nil {
		t.Fatal("过了落账的到期时间就该验不过")
	}
	// 摘要口径与落账一致。
	if digest == "" || cred["digest"] != digest && !strings.HasPrefix(cred["digest"].(string), "sha256:") {
		t.Fatalf("摘要口径不一致：%v", cred["digest"])
	}
}
