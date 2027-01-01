package observability

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"go.yaml.in/yaml/v3"
)

func TestDiscoveryBatchAndRollback(t *testing.T) {
	p := domain.ObservabilityProfile{Proj: "heat", Env: "SIT", Namespace: "ops", Mode: "managed", RuntimeMode: "compose"}
	b := store.ReleaseBatch{ID: "b", Proj: p.Proj, Env: p.Env, Status: "active", Remote: &store.RemoteRelease{PublicURL: "https://gateway/base", UnitURLs: map[string]string{"a": "http://asset:8080"}}}
	for _, id := range []string{"c", "a", "b", "agent"} {
		b.Units = append(b.Units, store.ReleaseUnit{ID: id, Binary: id != "agent", Tag: "v1", Commit: "c1", DaprEnabled: true, ArtifactKind: "jar"})
	}
	b.Units[1].Metrics = &domain.ManifestObservability{MetricsPath: "/custom", MetricsPort: 9091}
	s := Discover(p, b)
	raw, _ := json.Marshal(s)
	if len(s.Targets) != 12 || bytes.Contains(raw, []byte("agent")) || s.Targets[0].Address != "asset:9091" || s.Targets[0].MetricsPath != "/custom" || !bytes.Contains(raw, []byte("/base/actuator/prometheus")) {
		t.Fatal(string(raw))
	}
	for _, target := range s.Targets {
		for _, key := range []string{"project", "env", "unit", "tag", "commit", "batch"} {
			if target.Labels["ginloop_"+key] == "" {
				t.Fatal(target)
			}
		}
	}
	dir := t.TempDir()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/-/reload" {
			t.Error(r.URL)
		}
	}))
	defer mock.Close()
	p.Prometheus = domain.ObsEndpoint{Enabled: true, BaseURL: mock.URL, FileSDDir: dir, ReloadEndpoint: mock.URL + "/-/reload"}
	if r := s.Sync(t.Context(), p, ""); !r.OK || !r.ReloadTriggered || !strings.HasPrefix(r.SnapshotDigest, "sha256:") {
		t.Fatal(r)
	}
	check := func(n int) {
		t.Helper()
		entries, _ := os.ReadDir(dir)
		if len(entries) != 2 {
			t.Fatal(entries)
		}
		for _, k := range []string{"app", "blackbox"} {
			data, err := os.ReadFile(filepath.Join(dir, "ginloop-"+k+"-heat-SIT.json"))
			var groups []PrometheusFileSDGroup
			if err != nil || json.Unmarshal(data, &groups) != nil || groups == nil || len(groups) != n {
				t.Fatal(err, string(data))
			}
		}
	}
	check(6)
	b.Status = "rolledback"
	if err := Discover(p, b).WriteFileSD(dir); err != nil {
		t.Fatal(err)
	}
	check(0)
	p.RuntimeMode = "k8s"
	data, err := s.Kubernetes(p)
	if err != nil {
		t.Fatal(err)
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	counts := map[string]int{}
	for {
		var doc struct {
			Kind string
			Spec map[string]any
		}
		if err := d.Decode(&doc); err == io.EOF {
			break
		} else if err != nil || doc.Spec == nil {
			t.Fatal(err)
		}
		counts[doc.Kind]++
	}
	if counts["Probe"] != 6 || counts["ServiceMonitor"] != 6 || !bytes.Contains(data, []byte("ginloop_commit")) {
		t.Fatal(string(data))
	}
}
func TestDiscoveryMiddleware(t *testing.T) {
	m := domain.ObsMiddlewareTarget{PostgresExporterURL: "http://pg:9187", RedisExporterURL: "http://cache:9121", EMQXMetricsURL: "http://broker:18083", TSDBExporterURL: "http://tsdb:9100", TSDBType: "tdengine"}
	s := Discover(domain.ObservabilityProfile{Middleware: m}, store.ReleaseBatch{})
	for i, want := range []string{"broker:1883", "cache:6379", "pg:5432", "tsdb:6030"} {
		if s.Targets[i].Address != want {
			t.Fatal(s)
		}
	}
}
