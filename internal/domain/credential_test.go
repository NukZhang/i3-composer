package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// #15 第二步：任务级短时凭据。
//
// 这一组测试守三件事：
//  1. 签发 / 验签往返一致，且摘要稳定；
//  2. 过期、越作用域、被篡改都必须被拒——每一种给不同的错误，调用方据此说清原因；
//  3. token 与摘要不是一回事：账本里只能看到摘要。

func sampleCred(now time.Time) Credential {
	return Credential{
		ID:      "cred-test000001",
		AgentID: "i3-pipeline",
		Unit:    "fee",
		Item:    "US-01",
		Scopes:  DeliveryScopes,
		Issued:  now,
		Exp:     now.Add(30 * time.Minute),
	}
}

func TestIssueVerifyRoundTrip(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	token, digest, err := IssueCredential([]byte("k1"), sampleCred(now))
	if err != nil {
		t.Fatalf("签发失败：%v", err)
	}
	if token == "" || !strings.Contains(token, ".") {
		t.Fatalf("token 应该是 payload.signature 两段，实际 %q", token)
	}
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
		t.Fatalf("摘要口径应是 sha256:<64 hex>，实际 %q", digest)
	}
	// token 与摘要必须不同：账本里落的是摘要，写 token 等于永久存档凭据。
	if token == digest || strings.Contains(digest, token) {
		t.Fatal("摘要不能是 token 本身或包含 token")
	}

	c, err := VerifyCredential([]byte("k1"), token, now.Add(time.Minute), ScopeCommit)
	if err != nil {
		t.Fatalf("有效凭据被拒：%v", err)
	}
	if c.Item != "US-01" || c.Unit != "fee" || c.AgentID != "i3-pipeline" {
		t.Fatalf("解出的声明不对：%+v", c)
	}
	// 摘要必须可复算：账本里的摘要要能与手里的 token 对上。
	if got := DigestToken(token); got != digest {
		t.Fatalf("摘要不可复算：签发 %q，重算 %q", digest, got)
	}
}

func TestVerifyRejectsExpired(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	token, _, err := IssueCredential([]byte("k1"), sampleCred(now))
	if err != nil {
		t.Fatal(err)
	}
	// 到点即失效：exp 那一刻不能再用。
	if _, err := VerifyCredential([]byte("k1"), token, now.Add(30*time.Minute), ScopeCommit); !errors.Is(err, ErrCredentialExpired) {
		t.Fatalf("到期那一刻应判过期，实际 %v", err)
	}
	if _, err := VerifyCredential([]byte("k1"), token, now.Add(31*time.Minute), ScopeCommit); !errors.Is(err, ErrCredentialExpired) {
		t.Fatalf("过了期应判过期，实际 %v", err)
	}
	// 报错要把「哪一枚、到什么时候、过了多久」说清楚，否则页面只能说「失败」。
	_, err = VerifyCredential([]byte("k1"), token, now.Add(31*time.Minute), ScopeCommit)
	for _, want := range []string{"cred-test000001", "2026-01-02 03:34", "1 分钟"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("过期原因应含 %q，实际 %q", want, err.Error())
		}
	}
}

func TestVerifyRejectsScope(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cred := sampleCred(now)
	cred.Scopes = []string{ScopeGenArtifacts}
	token, _, err := IssueCredential([]byte("k1"), cred)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCredential([]byte("k1"), token, now, ScopeGenArtifacts); err != nil {
		t.Fatalf("作用域内的步骤不该被拒：%v", err)
	}
	_, err = VerifyCredential([]byte("k1"), token, now, ScopeBuild)
	if !errors.Is(err, ErrCredentialScope) {
		t.Fatalf("作用域外的步骤应判越权，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "build") {
		t.Fatalf("越权原因应点名缺哪个作用域，实际 %q", err.Error())
	}
}

func TestVerifyRejectsTampering(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	token, _, err := IssueCredential([]byte("k1"), sampleCred(now))
	if err != nil {
		t.Fatal(err)
	}
	body, sig, _ := strings.Cut(token, ".")

	cases := []struct {
		name  string
		key   string
		token string
	}{
		{"换个密钥签的", "k2", token},
		{"载荷被改过", "k1", body + "x." + sig},
		{"签名被截断", "k1", body + "." + sig[:len(sig)-2]},
		{"没有签名段", "k1", body},
		{"空 token", "k1", ""},
	}
	for _, tc := range cases {
		if _, err := VerifyCredential([]byte(tc.key), tc.token, now, ScopeCommit); !errors.Is(err, ErrCredentialInvalid) {
			t.Fatalf("%s：应判无效，实际 %v", tc.name, err)
		}
	}
}

func TestIssueRejectsBadInput(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, _, err := IssueCredential(nil, sampleCred(now)); !errors.Is(err, ErrCredentialInvalid) {
		t.Fatalf("没有密钥应拒绝签发，实际 %v", err)
	}
	c := sampleCred(now)
	c.ID = ""
	if _, _, err := IssueCredential([]byte("k"), c); !errors.Is(err, ErrCredentialInvalid) {
		t.Fatalf("缺 id 应拒绝签发，实际 %v", err)
	}
	c = sampleCred(now)
	c.Exp = c.Issued
	if _, _, err := IssueCredential([]byte("k"), c); !errors.Is(err, ErrCredentialInvalid) {
		t.Fatalf("到期不晚于签发应拒绝签发，实际 %v", err)
	}
}

func TestNewCredentialIDShape(t *testing.T) {
	a, b := NewCredentialID(), NewCredentialID()
	if !strings.HasPrefix(a, "cred-") || len(a) != len("cred-")+12 {
		t.Fatalf("凭据号应是 cred-<12 hex>，实际 %q", a)
	}
	if a == b {
		t.Fatalf("连发两枚号不该相同（都叫 %q）", a)
	}
}
