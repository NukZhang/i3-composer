package bff

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gateway"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGatewayLifecycle(t *testing.T) {
	h := newHarness(t)
	id := newBRDProject(t, h, "网关验收")
	base := "/api/projects/" + id + "/gateway/"
	m := domain.NormalizeCapabilityManifest(domain.CapabilityManifest{Metadata: domain.ManifestMetadata{Slug: "pbc02"}, NorthSouth: domain.ManifestNorthSouth{Prefix: "/api/v1/pbc02", Routes: []domain.ManifestRoute{{ID: "metrics", Method: "GET", ExternalPath: "/api/v1/pbc02/metrics/{code}"}}}})
	s := gateway.ReconcileSpec{Mode: gateway.Compose, Env: "SIT", Manifests: []domain.CapabilityManifest{m}}
	post := func(op string, in any, role Role, want int) map[string]any {
		t.Helper()
		resp, out := h.do(t, "POST", base+op, in, role)
		if resp.StatusCode != want {
			t.Fatalf("%s %d %v", op, resp.StatusCode, out)
		}
		return out
	}
	_, status := h.do(t, "GET", base+"status", nil, RolePA)
	if status["health"] != "unknown" {
		t.Fatal(status)
	}
	post("reconcile", s, "", 403)
	post("rollback", s, "", 403)
	post("reconcile", s, RolePA, 503)
	preview := post("render", s, RolePA, 200)
	path := filepath.Join(t.TempDir(), "apisix.yaml")
	t.Setenv("I3_APISIX_MODE", gateway.Compose)
	t.Setenv("I3_APISIX_YAML_PATH", path)
	t.Setenv("I3_APISIX_ADMIN_URL", "")
	h.bff.ConfigureGatewayFromEnv()
	facts := func() []store.Fact {
		fs, e := h.st.Load(context.Background(), gatewayLog)
		if e != nil {
			t.Fatal(e)
		}
		return fs
	}
	if len(facts()) != 0 {
		t.Fatal("预览产生事实")
	}
	one := post("reconcile", s, RolePA, 200)
	if one["bundleDigest"] != preview["bundleDigest"] {
		t.Fatal(one)
	}
	first, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	s.Manifests = append(s.Manifests, m)
	post("reconcile", s, RolePA, 400)
	after, _ := os.ReadFile(path)
	if !bytes.Equal(first, after) || len(facts()) != 1 {
		t.Fatal("冲突写入")
	}
	s.Manifests = s.Manifests[:1]
	s.Host = "second.example.org"
	post("reconcile", s, RolePA, 200)
	second, _ := os.ReadFile(path)
	if bytes.Equal(first, second) {
		t.Fatal("未切换")
	}
	rb := map[string]any{"bundleDigest": one["bundleDigest"], "env": "UAT", "mode": gateway.Compose}
	post("rollback", rb, RolePA, 404)
	rb["env"] = "SIT"
	post("rollback", rb, RolePA, 200)
	restored, _ := os.ReadFile(path)
	fs := facts()
	if !bytes.Equal(first, restored) || len(fs) != 3 || fs[2].Type != store.FactGatewayRolledBack {
		t.Fatal("回滚失败")
	}
	_, status = h.do(t, "GET", base+"status", nil, RolePA)
	if status["latest"].(map[string]any)["bundleDigest"] != one["bundleDigest"] {
		t.Fatal(status)
	}
}
