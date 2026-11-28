package wf_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// #15 第二步：activity 每一步都验任务凭据。
//
// 这一组守三件事：
//   - 有效期内的凭据放行，链路照跑；
//   - 过期 / 没带 / 越作用域都在**第一步之前**停住，并落一条 credential.expired；
//   - 停住是「业务受阻」（StepResult.OK=false），不是 error——否则 Dapr 会一直重试。

// credFixture 起一套最小活动环境：只有账本，执行侧按需给。
func credFixture(t *testing.T, acts *wf.Activities) (*store.Store, *httptest.Server) {
	t.Helper()
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	log := store.New(dapr.New(ds.URL), "fake")
	acts.D.Log = log
	return log, ds
}

func TestGuardStopsExpiredCredentialAndLogsFact(t *testing.T) {
	issued := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	token, _, err := domain.IssueCredential([]byte("secret"), domain.Credential{
		ID: "cred-expired0001", AgentID: "i3-pipeline", Unit: "fee", Item: "US-01",
		Scopes: domain.DeliveryScopes, Issued: issued, Exp: issued.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 执行侧故意留空：过了校验才会用到它。被挡下时不碰 Exec，是断言的一部分。
	acts := &wf.Activities{CredKey: []byte("secret")}
	acts.Now = func() time.Time { return issued.Add(2 * time.Minute) }
	log, ds := credFixture(t, acts)
	defer ds.Close()

	in := wf.Input{ItemID: "US-01", PBC: "fee", Title: "批量生成缴费单", Type: "feature",
		Env: "test", Mode: "fast", Cred: token, CredID: "cred-expired0001"}
	res, err := acts.GenArtifacts(context.Background(), wf.StepInput{Input: in, Step: 0, OpID: "op/0"})
	if err != nil {
		t.Fatalf("过期是业务受阻，不该返回 error（会被 Dapr 重试）：%v", err)
	}
	if res.OK {
		t.Fatal("过期凭据不该放行")
	}
	for _, want := range []string{"过期", "cred-expired0001"} {
		if !strings.Contains(res.Detail, want) {
			t.Fatalf("受阻原因应含 %q，实际 %q", want, res.Detail)
		}
	}

	facts, err := log.Load(context.Background(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	for _, f := range facts {
		if f.Type == store.FactCredentialExpired {
			if err := json.Unmarshal(f.Payload, &got); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got == nil {
		t.Fatal("过期被挡应落一条 credential.expired，账本里没有")
	}
	if got["reason"] != "expired" {
		t.Fatalf("原因应记为 expired，实际 %v", got["reason"])
	}
	if got["credId"] != "cred-expired0001" {
		t.Fatalf("事实里应点名是哪一枚凭据，实际 %v", got["credId"])
	}
	if got["by"] != wf.CredActor {
		t.Fatalf("写事实的 actor 应是执行侧，实际 %v", got["by"])
	}
}

func TestGuardRejectsMissingCredential(t *testing.T) {
	acts := &wf.Activities{CredKey: []byte("secret"), Now: time.Now}
	_, ds := credFixture(t, acts)
	defer ds.Close()

	in := wf.Input{ItemID: "US-02", PBC: "fee", Title: "x", Type: "feature", Env: "test", Mode: "fast"}
	res, err := acts.Commit(context.Background(), wf.StepInput{Input: in, Step: 2, OpID: "op/2"})
	if err != nil {
		t.Fatalf("没带凭据是业务受阻，不该返回 error：%v", err)
	}
	if res.OK {
		t.Fatal("配了密钥却没带凭据，不该放行")
	}
	if !strings.Contains(res.Detail, "没有带任务凭据") {
		t.Fatalf("原因应说清是没带凭据，实际 %q", res.Detail)
	}
}

func TestGuardRejectsScopeAndTamper(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	scoped, _, err := domain.IssueCredential([]byte("secret"), domain.Credential{
		ID: "cred-scope00001", AgentID: "i3-pipeline", Unit: "fee", Item: "US-03",
		Scopes: []string{domain.ScopeGenArtifacts}, Issued: now, Exp: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	valid, _, err := domain.IssueCredential([]byte("secret"), domain.Credential{
		ID: "cred-valid00001", AgentID: "i3-pipeline", Unit: "fee", Item: "US-03",
		Scopes: domain.DeliveryScopes, Issued: now, Exp: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	tampered := valid[:len(valid)-2] // 签名被截断

	cases := []struct {
		name string
		cred string
		want string
	}{
		{"越作用域", scoped, "作用域"},
		{"签名被改", tampered, "签名"},
	}
	for _, tc := range cases {
		acts := &wf.Activities{CredKey: []byte("secret"), Now: func() time.Time { return now }}
		_, ds := credFixture(t, acts)
		in := wf.Input{ItemID: "US-03", PBC: "fee", Title: "x", Type: "defect", Env: "test", Mode: "fast", Cred: tc.cred}
		res, err := acts.Test(context.Background(), wf.StepInput{Input: in, Step: 3, OpID: "op/3"})
		ds.Close()
		if err != nil {
			t.Fatalf("%s：业务受阻不该返回 error：%v", tc.name, err)
		}
		if res.OK {
			t.Fatalf("%s：不该放行", tc.name)
		}
		if !strings.Contains(res.Detail, tc.want) {
			t.Fatalf("%s：原因应含 %q，实际 %q", tc.name, tc.want, res.Detail)
		}
	}
}

// TestGuardLetsValidCredentialThrough 是「验得过」的正面证据：
// 同一枚有效期内的凭据，第一步真的跑起来了（真生成制品），账本里也真的落了事实。
func TestGuardLetsValidCredentialThrough(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()

	log := store.New(dapr.New(ds.URL), "fake")
	exec, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exec.Store = artifacts.New(t.TempDir())
	defer exec.StopAll()
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec},
		CredKey: []byte("secret"), Now: func() time.Time { return now }}
	token, _, err := domain.IssueCredential([]byte("secret"), domain.Credential{
		ID: "cred-pass000001", AgentID: "i3-pipeline", Unit: "fee", Item: "US-04",
		Scopes: domain.DeliveryScopes, Issued: now, Exp: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	in := wf.Input{ItemID: "US-04", PBC: "fee", Title: "批量生成缴费单", Type: "feature",
		Env: "test", Mode: "fast", Cred: token, CredID: "cred-pass000001"}
	res, err := acts.GenArtifacts(context.Background(), wf.StepInput{Input: in, Step: 0, OpID: "op/0"})
	if err != nil {
		t.Fatalf("有效凭据不该出错：%v", err)
	}
	if !res.OK {
		t.Fatalf("有效凭据应放行：%s", res.Detail)
	}
	facts, err := log.Load(context.Background(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Type == store.FactCredentialExpired {
			t.Fatalf("有效凭据不该落 credential.expired：%s", string(f.Payload))
		}
	}
}
