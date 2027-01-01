package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"go.yaml.in/yaml/v3"
)

func heating(mode string) ReconcileSpec {
	s := ReconcileSpec{ProjectID: "p-ginspace", Env: "SIT", Mode: mode, Namespace: "ginspace-sit", Host: "*", AuthProfile: Stub}
	for _, slug := range []string{"pbc01", "pbc02", "pbc03", "agent-wo"} {
		prefix := "/api/v1/" + slug
		path, kind := "/metrics/{code}", "pbc"
		if slug == "pbc01" {
			path = "/assets"
		}
		if slug == "agent-wo" {
			path, kind = "/chat", "agent"
		}
		m := domain.CapabilityManifest{Metadata: domain.ManifestMetadata{ID: slug, Slug: slug, AssetKind: kind}, NorthSouth: domain.ManifestNorthSouth{Prefix: prefix, Rewrite: &domain.ManifestRewrite{StripPrefix: true, UpstreamPrefix: "/api"}, RateLimit: &domain.ManifestRateLimit{Count: 200, TimeWindowSec: 1}, Routes: []domain.ManifestRoute{{ID: "get", Method: "GET", ExternalPath: prefix + path, InternalPath: "/api" + path, SSE: kind == "agent"}}}}
		s.Manifests = append(s.Manifests, domain.NormalizeCapabilityManifest(m))
	}
	return s
}
func checkRender(t *testing.T, a Reconciler, mode, name string) RenderedBundle {
	t.Helper()
	s := heating(mode)
	b, e := a.Render(s)
	if e != nil {
		t.Fatal(e)
	}
	slices.Reverse(s.Manifests)
	again, e := a.Render(s)
	data := b.Files[name]
	if e != nil || again.Files[name] != data || digest(data) != b.BundleDigest || !strings.HasSuffix(data, "#END\n") {
		t.Fatal("不稳定的渲染", e)
	}
	for _, expected := range []string{"^/api/v1/pbc02/(.*)$", "^/api/v1/pbc03/(.*)$", "/api/$1", "ginloop-auth-profile", "X-Accel-Buffering", "300", "limit-count", "/healthz"} {
		if !strings.Contains(data, expected) {
			t.Error(expected)
		}
	}
	s.Manifests[0].NorthSouth.Routes[0].ExternalPath = "/api/chat"
	if bad, e := a.Render(s); e == nil || len(bad.Files) != 0 || len(bad.Conflicts.Errors) == 0 {
		t.Fatal("未阻断冲突")
	}
	return b
}
func TestCompose(t *testing.T) {
	b := checkRender(t, &ComposeStandaloneAdapter{}, Compose, "apisix.yaml")
	var obj object
	if err := yaml.Unmarshal([]byte(b.Files["apisix.yaml"]), &obj); err != nil {
		t.Fatal(err)
	}
	if len(obj["global_rules"].([]any)) != 1 || len(obj["routes"].([]any)) != 4 {
		t.Fatal(obj)
	}
	for _, route := range obj["routes"].([]any) {
		if route.(object)["plugin_config_id"] != profileID {
			t.Fatal(route)
		}
	}
	plugins := obj["plugin_configs"].([]any)[0].(object)["plugins"].(object)
	headers := plugins["proxy-rewrite"].(object)["headers"].(object)
	for _, k := range []string{"X-Tenant-Id", "X-User-Id", "X-User-Roles", "X-Org-Scope", "X-Project-Id", "X-Agent-Id", "X-Trace-Id"} {
		if !slices.Contains(headers["remove"].([]any), any(k)) || headers["set"].(object)[k] == nil {
			t.Fatal(k)
		}
	}
}
func TestAuth(t *testing.T) {
	s := heating(Compose)
	s.AuthProfile = "keycloak-oidc"
	if _, e := render(s, Compose); e == nil || !strings.Contains(e.Error(), "P0-06 Keycloak 尚未配置") {
		t.Fatal(e)
	}
	s.AuthProfile = Stub
	s.DevContextSwitchEnabled = true
	s.DevContext = map[string]string{"X-User-Id": "dev-test"}
	for _, env := range []string{"生产", "SIT"} {
		s.Env = env
		b, e := render(s, Compose)
		if e != nil || strings.Contains(b.Files["apisix.yaml"], "dev-test") != (env == "SIT") {
			t.Fatal(env, e)
		}
	}
}
func TestAtomicFile(t *testing.T) {
	a := &ComposeStandaloneAdapter{YAMLPath: filepath.Join(t.TempDir(), "apisix.yaml")}
	ctx := context.Background()
	s := heating(Compose)
	first, _ := a.Render(s)
	s.Host = "example.org"
	second, _ := a.Render(s)
	for _, b := range []RenderedBundle{first, second} {
		if _, e := a.Apply(ctx, b); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := a.Rollback(ctx, first.BundleDigest); e != nil {
		t.Fatal(e)
	}
	content, _ := os.ReadFile(a.YAMLPath)
	if string(content) != first.Files["apisix.yaml"] {
		t.Fatal("回滚内容不符")
	}
	if _, e := a.Rollback(ctx, "../invalid"); e == nil {
		t.Fatal("非法摘要")
	}
}
func TestPush(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte("test-only\n"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "test-only" || r.URL.Path != "/apisix/admin/configs" {
			t.Error("管理请求错误")
		}
		if r.Method == "GET" {
			return
		}
		data, _ := io.ReadAll(r.Body)
		if r.Method != "PUT" || r.Header.Get("X-Digest") == "" || !strings.Contains(string(data), profileID) || !strings.Contains(string(data), "routes_conf_version") || r.URL.Query().Get("wait") == "" {
			t.Error("推送错误")
		}
	}))
	defer srv.Close()
	a := &ComposeStandaloneAdapter{APIKeyFile: key, AdminURL: srv.URL, HistoryDir: dir}
	b, _ := a.Render(heating(Compose))
	ctx := context.Background()
	if _, err := a.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Rollback(ctx, b.BundleDigest); err != nil || a.Health(ctx) != Healthy {
		t.Fatal(err)
	}
}

func TestPushAcceptedRequiresDigest(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte("test-only"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := render(heating(Compose), Compose)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"wrong", b.BundleDigest} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "PUT" {
				if r.Header.Get("X-Digest") != b.BundleDigest {
					t.Error("缺少内容摘要")
				}
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.Header().Set("X-Digest", value)
		}))
		a := &ComposeStandaloneAdapter{AdminURL: srv.URL, APIKeyFile: key, HistoryDir: dir}
		_, err = a.Apply(t.Context(), b)
		srv.Close()
		if (err == nil) != (value == b.BundleDigest) {
			t.Fatal(value, err)
		}
	}
}
