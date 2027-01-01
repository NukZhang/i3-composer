package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestObservabilityProfileLifecycle(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	proj := newBRDProject(t, h, "监控测试")
	root := "/api/projects/" + proj + "/observability/profiles"
	path := root + "/SIT"
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status/runtimeinfo":
			if r.Header.Get("Authorization") != "Bearer secret-token-1234" {
				t.Error("token 未解密")
			}
			fmt.Fprint(w, `{"status":"success","data":{"version":"3.1.0"}}`)
		case "/api/health":
			u, p, ok := r.BasicAuth()
			if !ok || u != "user" || p != "private-password" {
				t.Error("Basic 认证错误")
			}
			fmt.Fprint(w, `{"database":"ok","version":"11.0.0"}`)
		case "/ready":
			if r.Header.Get("X-Scope-OrgID") != "tenant" {
				t.Error("租户头错误")
			}
			http.Error(w, "private-password", 503)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer mock.Close()
	body := fmt.Sprintf(`{"mode":"takeover","runtimeMode":"k8s","middleware":{"postgresDsn":"postgres://ops:private-password@db/app"},"prometheus":{"enabled":true,"baseUrl":"%[1]s/","authType":"bearer","token":"secret-token-1234","credentialId":"forged"},"grafana":{"enabled":true,"baseUrl":"%[1]s","authType":"basic","username":"user","password":"private-password"},"loki":{"enabled":true,"baseUrl":"%[1]s","tenantHeader":"tenant"}}`, mock.URL)
	check := func(text string) {
		if strings.Contains(text, "secret-token-1234") || strings.Contains(text, "private-password") || strings.Contains(text, "forged") {
			t.Fatal("泄露凭据或采信外部凭据 ID")
		}
	}
	call := func(role Role, method, url, data string, code int) string {
		t.Helper()
		rec := archiveRequest(t, h.bff.Handler(), role, method, url, data)
		check(rec.Body.String())
		if rec.Code != code {
			t.Fatalf("%s %s = %d %s", method, url, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	load := func() []store.Fact {
		f, err := h.st.Load(t.Context(), store.ObservabilityLog)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(f)
		check(string(b))
		return f
	}
	for _, role := range []Role{"", RolePA} {
		call(role, "PUT", path, body, 403)
		call(role, "POST", path+"/test", "", 403)
	}
	call(RoleSA, "PUT", path, `{"mode":"takeover","runtimeMode":"k8s"}`, 400)
	call(RoleSA, "PUT", path, `{"mode":"managed","runtimeMode":"compose","middleware":{"hotTierRedlinePct":96}}`, 400)
	call(RoleSA, "PUT", path, strings.Replace(body, mock.URL, "https://foo:bar@example.org", 1), 400)
	if len(load()) != 0 {
		t.Fatal("拒绝后有写入")
	}
	call(RoleSA, "PUT", root+"/DEV", `{"mode":"managed","runtimeMode":"compose"}`, 200)
	saved := call(RoleSA, "PUT", path, body, 200)
	if !strings.Contains(saved, "secr****1234") {
		t.Fatal("缺掩码")
	}
	call(RolePA, "GET", "/api/facts?pbc=observability", "", 404)
	before := store.ProjectObservability(load())
	p := before[proj]["SIT"]
	if p.Middleware.PostgresCredentialID == "" || p.Prometheus.CredentialID == "" || p.Prometheus.BaseURL != mock.URL || p.Middleware.HotTierRedlinePct != 80 || p.Middleware.EMQXExpectedPoints != 26200 || before[proj]["DEV"].Mode != "managed" {
		t.Fatal("投影错误")
	}
	call(RoleSA, "PUT", path, strings.Replace(saved, mock.URL, "https://other.invalid", 1), 400)
	result := call(RoleSA, "POST", path+"/test", "", 200)
	for _, want := range []string{"3.1.0", "11.0.0", "HTTP 503", "latencyMs"} {
		if !strings.Contains(result, want) {
			t.Fatal(result)
		}
	}
	facts := load()
	if len(facts) != 3 || facts[2].Type != store.FactObservabilityProfileTested || !reflect.DeepEqual(before, store.ProjectObservability(facts)) {
		t.Fatal("重放不一致")
	}
	if !strings.Contains(call(RolePA, "GET", root, "", 200), p.Prometheus.CredentialID) {
		t.Fatal("缺少配置")
	}
	if !strings.Contains(call(RolePA, "GET", path+"/render?format=helm", "", 200), "enabled: false") {
		t.Fatal("未禁用部署")
	}
	if !strings.Contains(call(RolePA, "GET", root+"/DEV/render?format=compose", "", 200), "GINLOOP_ENV=DEV") {
		t.Fatal("缺环境")
	}
	call(RoleSA, "PUT", path, `{"mode":"disabled"}`, 200)
	if store.ProjectObservability(load())[proj]["SIT"].Mode != "disabled" {
		t.Fatal("未停用")
	}
	call(RoleSA, "POST", path+"/test", "", 400)
	pv, err := h.bff.loadProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	audits, err := h.bff.collectOpsConfigAudits(t.Context(), reqCtx{Role: RoleSA, Signed: true}, pv, proj, &store.OpsAuthView{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range audits {
		if a.Category == "observability_config" {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("监控审计数 %d", n)
	}
}

func TestObservabilityTakeoverRender(t *testing.T) {
	p := domain.ObservabilityProfile{Mode: "takeover", Proj: "demo", Env: "SIT"}
	text, err := p.Render("helm")
	if err != nil || strings.Count(text, "enabled: false") != 3 || !strings.Contains(text, "serviceMonitor:") {
		t.Fatal(text, err)
	}
	if _, err := p.Render("json"); err == nil {
		t.Fatal("不支持的格式")
	}
}
