package observability

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestDashboardsRender(t *testing.T) {
	p := domain.ObservabilityProfile{Proj: "ginspace-heating", Env: "SIT", Grafana: domain.ObsEndpoint{DatasourceUID: "metrics-prod"}}
	p.Middleware.HotTierMount = "/hot/\"quoted"
	for _, key := range DashboardKeys {
		doc, err := RenderDashboard(p, key)
		var dashboard struct {
			SchemaVersion int
			UID           string
			Panels        []struct {
				Type       string
				GridPos    map[string]int
				Datasource struct{ UID string }
			}
		}
		if err != nil || json.Unmarshal(doc, &dashboard) != nil || dashboard.SchemaVersion != 39 || dashboard.UID == "" || len(dashboard.Panels) < 5 {
			t.Fatal(key, err)
		}
		for _, panel := range dashboard.Panels {
			if panel.Datasource.UID != "metrics-prod" || panel.GridPos["w"] <= 0 {
				t.Fatal(panel)
			}
		}
		if key == "heating-iot-tsdb" {
			for _, want := range []string{"26200", "emqx_connections_count", "timescaledb_points_written_total", "1473", "15000", "/hot/", "gauge"} {
				if !bytes.Contains(doc, []byte(want)) {
					t.Fatal(want)
				}
			}
			if bytes.Count(doc, []byte(`"value": 80`)) != 2 {
				t.Fatal(string(doc))
			}
		}
	}
}

func TestDashboardsGrafanaOwnership(t *testing.T) {
	var writes atomic.Int32
	var foreign atomic.Bool
	folder := uid("GinLoop-heat")
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing token")
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/folders"):
			if writes.Load() == 0 && r.Method == "GET" {
				w.WriteHeader(404)
				return
			}
			fmt.Fprintf(w, `{"uid":%q,"title":"GinLoop-heat"}`, folder)
		case strings.HasPrefix(r.URL.Path, "/api/dashboards/uid/"):
			if writes.Load() == 0 {
				w.WriteHeader(404)
				return
			}
			name := folder
			if foreign.Load() {
				name = "customer"
			}
			fmt.Fprintf(w, `{"meta":{"folderUid":%q},"dashboard":{"id":15,"version":3}}`, name)
		case r.URL.Path == "/api/dashboards/db" && r.Method == "POST":
			var body struct {
				FolderUID string
				Dashboard struct{ ID, Version int }
				Overwrite bool
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.FolderUID != folder || body.Overwrite || writes.Load() > 0 && (body.Dashboard.ID != 15 || body.Dashboard.Version != 3) {
				t.Error(body)
			}
			writes.Add(1)
		default:
			t.Error(r.URL)
		}
	}))
	defer mock.Close()
	p := domain.ObservabilityProfile{Proj: "heat", Env: "SIT", Mode: "takeover", Grafana: domain.ObsEndpoint{Enabled: true, BaseURL: mock.URL, AuthType: "bearer", ProvisioningDir: t.TempDir()}}
	for i := range 3 {
		foreign.Store(i == 2)
		r := SyncDashboards(t.Context(), p, "secret", []string{"pbc-services"})
		if r.OK != (i < 2) {
			t.Fatal(r)
		}
	}
	if writes.Load() != 2 {
		t.Fatal(writes.Load())
	}
}
