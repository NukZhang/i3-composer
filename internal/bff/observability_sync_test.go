package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestReleaseTriggersObservabilityDiscovery(t *testing.T) {
	for _, mode := range []string{"online", "offline", "absent"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			_, srv, pipe := canaryServer(t, h)
			dir := t.TempDir()
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "offline" {
					http.Error(w, "private-error", 503)
				}
			}))
			defer mock.Close()
			if mode != "absent" {
				appendReleaseReviewFact(t, h.st, store.ObservabilityLog, store.FactObservabilityProfileSaved, domain.ObservabilityProfile{Proj: "p1", Env: "SIT", Mode: "managed", RuntimeMode: "compose", Prometheus: domain.ObsEndpoint{Enabled: true, BaseURL: mock.URL, ReloadEndpoint: mock.URL, FileSDDir: dir}, Grafana: domain.ObsEndpoint{Enabled: true, BaseURL: mock.URL, ProvisioningDir: filepath.Join(dir, "dash")}})
			}
			digest, _, err := pipe.Store.Put([]byte(canaryStubBinary))
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{"asset", "energy", "maint", "agent"}
			for _, id := range ids {
				kind := "pbc"
				if id == "agent" {
					kind = "agent"
				}
				registerUnitInProject(t, h.st, id, kind, "p1")
				manifest := fmt.Sprintf(`apiVersion: ginloop.io/v1alpha1
kind: CapabilityManifest
metadata: {id: %s, slug: %s, name: 示例, version: 1.0.0, assetKind: pbc}
runtime: {daprAppId: %s}
observability: {metricsPath: /custom, metricsPort: 8181}
northSouth: {prefix: /api/v1/%s, routes: []}
`, id, id, id, id)
				appendReleaseReviewFact(t, h.st, id, store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1", St: domain.StAccepted, Files: map[string]string{"capability-manifest.yaml": manifest}})
				appendReleaseReviewFact(t, h.st, id, store.FactCommitCreated, domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: "1"}, Digest: digest})
				appendReleaseReviewFact(t, h.st, id, store.FactBuildSucceeded, map[string]any{"commit": "1.0.1", "digest": digest, "binary": kind == "pbc"})
				appendReleaseReviewFact(t, h.st, id, store.FactTagCreated, map[string]string{"commit": "1.0.1", "digest": digest, "tag": "v1"})
			}
			check := func(n, count int) {
				t.Helper()
				deadline := time.Now().Add(6 * time.Second)
				for {
					facts, err := h.st.Load(t.Context(), store.ObservabilityLog)
					if err != nil {
						t.Fatal(err)
					}
					var d, g int
					for _, f := range facts {
						if strings.Contains(string(f.Payload), "private-error") {
							t.Fatal("泄露远端错误正文")
						}
						switch f.Type {
						case store.FactObservabilityDiscoverySynced:
							d++
						case store.FactObservabilityDashboardSynced:
							g++
						}
					}
					if d == n && g == n {
						last := store.ObservabilityReceipts(facts, "p1", "SIT")
						var receipt observability.DiscoverySyncReceipt
						if json.Unmarshal(last.Discovery, &receipt) != nil || receipt.OK != (mode == "online") || receipt.TargetCount != count*2 || receipt.BatchID == "" || !receipt.OK && receipt.Error == "" {
							t.Fatal(string(last.Discovery))
						}
						if mode == "absent" {
							return
						}
						if !strings.Contains(string(last.Dashboard), `"synced":4`) {
							t.Fatal(string(last.Dashboard))
						}
						for _, key := range []string{"app", "blackbox"} {
							data, err := os.ReadFile(filepath.Join(dir, "ginloop-"+key+"-p1-SIT.json"))
							var groups []observability.PrometheusFileSDGroup
							if err != nil || json.Unmarshal(data, &groups) != nil || len(groups) != count || strings.Contains(string(data), "agent") || count > 0 && key == "app" && (!strings.Contains(string(data), "/custom") || !strings.Contains(string(data), ":8181")) {
								t.Fatal(err, string(data))
							}
						}
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("回执超时 discovery=%d dashboards=%d", d, g)
					}
					time.Sleep(15 * time.Millisecond)
				}
			}
			resp, out := h.doOn(t, srv, "POST", "/api/projects/p1/orch/release", map[string]any{"env": "SIT", "units": ids}, RoleSA)
			if resp.StatusCode != 201 {
				t.Fatal(resp.StatusCode, out)
			}
			check(1, 6)
			resp, out = h.doOn(t, srv, "POST", "/api/projects/p1/orch/rollback", map[string]any{"id": out["id"]}, RoleSA)
			if resp.StatusCode != 200 {
				t.Fatal(resp.StatusCode, out)
			}
			check(2, 0)
		})
	}
}

func TestObservabilityDashboardSync(t *testing.T) {
	h := newHarness(t)
	proj := "ginspace-heating"
	appendReleaseReviewFact(t, h.st, projectsLog, store.FactProjectCreated, map[string]string{"id": proj, "name": "供热"})
	root := "/api/projects/" + proj + "/observability/"
	dir := t.TempDir()
	call := func(method, path string, body any, role Role, status int) map[string]any {
		t.Helper()
		resp, out := h.do(t, method, root+path, body, role)
		if resp.StatusCode != status {
			t.Fatal(path, resp.StatusCode, out)
		}
		return out
	}
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/-/ready" {
			t.Error(r.URL)
		}
	}))
	defer prom.Close()
	call("PUT", "profiles/SIT", domain.ObservabilityProfile{Mode: "managed", RuntimeMode: "compose", Prometheus: domain.ObsEndpoint{Enabled: true, BaseURL: prom.URL, FileSDDir: dir}, Grafana: domain.ObsEndpoint{Enabled: true, BaseURL: "http://grafana", ProvisioningDir: dir}}, RoleSA, 200)
	body := map[string]any{"env": "SIT"}
	call("POST", "dashboards/sync", body, RolePA, 403)
	call("POST", "dashboards/sync", map[string]any{"env": "SIT", "keys": []string{"invalid"}}, RoleSA, 400)
	if out := call("POST", "dashboards/sync", body, RoleSA, 200); out["synced"] != float64(4) {
		t.Fatal(out)
	}
	if out := call("GET", "dashboards?env=SIT", nil, RolePA, 200); out["lastSync"] == nil {
		t.Fatal(out)
	}
	for _, key := range observability.DashboardKeys {
		if out := call("GET", "dashboards/"+key+"/json?env=SIT", nil, RolePA, 200); out["panels"] == nil {
			t.Fatal(out)
		}
	}
	if out := call("POST", "discovery/sync", body, RoleSA, 200); out["ok"] != true {
		t.Fatal(out)
	}
	if out := call("GET", "targets?env=SIT", nil, RolePA, 200); out["lastSync"] == nil || out["targets"] == nil {
		t.Fatal(out)
	}
}
