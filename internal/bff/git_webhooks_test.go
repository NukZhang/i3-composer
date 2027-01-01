package bff

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

const hooksPath = "/api/integrations/git-webhooks"
const hookPush = `{"project":{"path_with_namespace":"Group/App"},"ref":"refs/heads/main","after":"abcd"}`

func createTestHook(t *testing.T, h *harness, provider string) webhookResponse {
	t.Helper()
	rec := archiveRequest(t, h.bff.Handler(), RoleSA, "POST", hooksPath, `{"provider":"`+provider+`","repo":"/GROUP/app.git/","projectId":"proj","unitId":"u1"}`)
	var cfg webhookResponse
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &cfg) != nil || len(cfg.Secret) != 64 || cfg.SecretMask == "" || cfg.ProjectID != "proj" || cfg.UnitID != "u1" || cfg.SecretID != cfg.ID || cfg.CallbackPath != "/api/webhooks/git/"+provider+"/"+cfg.ID {
		t.Fatal("创建失败", rec.Code)
	}
	return cfg
}

func sendTestHook(handler http.Handler, path, body string, headers http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header = headers.Clone()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestGitWebhookLifecycle(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	h.bff.PublicURL = "https://demo.example/"
	handler := h.bff.Handler()
	for _, role := range []Role{"", RolePA, RoleBA, RoleDA} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			path := hooksPath
			if method == "DELETE" {
				path += "/id"
			}
			if rec := archiveRequest(t, handler, role, method, path, "{}"); rec.Code != 403 {
				t.Fatal(role, method, rec.Code)
			}
		}
	}
	if len(connectorFacts(t, h)) != 0 {
		t.Fatal("越权落账")
	}
	cfg := createTestHook(t, h, "gitlab")
	if cfg.CallbackURL != "https://demo.example"+cfg.CallbackPath {
		t.Fatal("回调 URL")
	}
	headers := http.Header{}
	headers.Set("X-Gitlab-Event", "Push Hook")
	headers.Set("X-Gitlab-Event-UUID", "id-1")
	headers.Set("X-Gitlab-Token", "wrong")
	send := func(path, body string, status int) string {
		t.Helper()
		rec := sendTestHook(handler, path, body, headers)
		if rec.Code != status {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	send(cfg.CallbackPath, hookPush, 401)
	headers.Set("X-Gitlab-Token", cfg.Secret)
	send(cfg.CallbackPath+"x", hookPush, 404)
	send(strings.Replace(cfg.CallbackPath, "gitlab", "github", 1), hookPush, 404)
	send(cfg.CallbackPath, strings.Replace(hookPush, "Group", "other", 1), 403)
	send(cfg.CallbackPath, "{", 400)
	send(cfg.CallbackPath, strings.Repeat("x", 1<<20+1), 413)
	headers.Set("X-Gitlab-Event", "Note Hook")
	if !strings.Contains(send(cfg.CallbackPath, "{}", 200), `"ignored":true`) {
		t.Fatal("未忽略")
	}
	headers.Set("X-Gitlab-Event", "Push Hook")
	audit := func(n int) {
		t.Helper()
		facts, err := h.st.Load(t.Context(), "webhooks:"+cfg.ID)
		if err != nil || len(facts) != n {
			t.Fatal(len(facts), err)
		}
	}
	audit(0)
	if len(connectorFacts(t, h)) != 1 {
		t.Fatal("拒绝路径落账")
	}
	const replacement = "new-secret-012345678"
	rec := archiveRequest(t, handler, RoleSA, "POST", hooksPath, `{"id":"`+cfg.ID+`","secret":"`+replacement+`"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), replacement) {
		t.Fatal("轮换失败", rec.Code)
	}
	send(cfg.CallbackPath, hookPush, 401)
	headers.Set("X-Gitlab-Token", replacement)
	if !strings.Contains(send(cfg.CallbackPath, hookPush, 200), "accepted") {
		t.Fatal("未受理")
	}
	if !strings.Contains(send(cfg.CallbackPath, hookPush, 200), `"duplicate":true`) {
		t.Fatal("未去重")
	}
	audit(1)
	rec = archiveRequest(t, handler, RoleSA, "DELETE", hooksPath+"/"+cfg.ID, "")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	send(cfg.CallbackPath, hookPush, 404)
	audit(1)
	rec = archiveRequest(t, handler, RoleSA, "GET", hooksPath, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"revoked":true`) {
		t.Fatal("未吊销")
	}
	facts := connectorFacts(t, h)
	data, _ := json.Marshal(facts)
	if len(facts) != 3 {
		t.Fatal(len(facts))
	}
	for _, secret := range []string{cfg.Secret, replacement} {
		if strings.Contains(string(data), secret) || strings.Contains(rec.Body.String(), secret) {
			t.Fatal("密钥泄漏")
		}
	}
}

func TestGitWebhookProviders(t *testing.T) {
	for _, tc := range []struct{ provider, event, kind, body string }{
		{"github", "push", "push", `{"repository":{"full_name":"group/app"},"ref":"refs/heads/dev","after":"abcd"}`},
		{"gitlab", "Merge Request Hook", "review", `{"project":{"path_with_namespace":"group/app"},"object_attributes":{"iid":4,"state":"merged"}}`},
		{"gitee", "Issue Hook", "issue", `{"hook_id":123,"repository":{"full_name":"group/app"},"issue":{"number":"I123","body":"private-body","state":"closed"}}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			h := newHarness(t)
			setSecretKey(t)
			cfg := createTestHook(t, h, tc.provider)
			handler := h.bff.Handler()
			var calls atomic.Int32
			h.bff.webhookDispatcher = func(ctx context.Context, c store.GitWebhookConfig, ev scm.WebhookEvent) webhookDispatchResult {
				calls.Add(1)
				if c.ID != cfg.ID || ev.Kind != tc.kind {
					t.Error("分发错误")
				}
				return webhookDispatchResult{Status: "accepted"}
			}
			headers := http.Header{}
			headers.Set("X-"+tc.provider+"-Event", tc.event)
			mac := func(body string) []byte {
				m := hmac.New(sha256.New, []byte(cfg.Secret))
				m.Write([]byte(body))
				return m.Sum(nil)
			}
			switch tc.provider {
			case "github":
				headers.Set("X-GitHub-Delivery", "delivery")
				headers.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac(tc.body)))
				if sendTestHook(handler, cfg.CallbackPath, tc.body+" ", headers).Code != 401 {
					t.Fatal("篡改未拒绝")
				}
			case "gitlab":
				headers.Set("X-Gitlab-Token", cfg.Secret)
			case "gitee":
				sign := func(now time.Time) {
					ts := strconv.FormatInt(now.UnixMilli(), 10)
					headers.Set("X-Gitee-Timestamp", ts)
					headers.Set("X-Gitee-Token", base64.StdEncoding.EncodeToString(mac(ts+"\n"+cfg.Secret)))
				}
				sign(time.Now().Add(-2 * time.Hour))
				if sendTestHook(handler, cfg.CallbackPath, tc.body, headers).Code != 401 {
					t.Fatal("超时未拒绝")
				}
				sign(time.Now())
			}
			var wg sync.WaitGroup
			var dup atomic.Int32
			for range 6 {
				wg.Go(func() {
					rec := sendTestHook(handler, cfg.CallbackPath, tc.body, headers)
					if rec.Code != 200 {
						t.Error(rec.Code, rec.Body.String())
					}
					if strings.Contains(rec.Body.String(), `"duplicate":true`) {
						dup.Add(1)
					}
				})
			}
			wg.Wait()
			facts, err := h.st.Load(t.Context(), "webhooks:"+cfg.ID)
			if err != nil || len(facts) != 1 || calls.Load() != 1 || dup.Load() != 5 {
				t.Fatal(err, len(facts), calls.Load(), dup.Load())
			}
			var d store.GitWebhookDelivery
			if facts[0].Type != store.FactWebhookReceived || json.Unmarshal(facts[0].Payload, &d) != nil || d.Status != "accepted" || d.Kind != tc.kind || strings.Contains(string(facts[0].Payload), "private-body") {
				t.Fatal("审计摘要错误")
			}
		})
	}
}
