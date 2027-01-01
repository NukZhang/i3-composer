package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGatewayPreview(t *testing.T) {
	h := envHarness(t)
	t.Setenv("I3_JOINT_SIT_ROOT", "../..")
	h.bff.jointRunner = &jointTestCLI{}
	var mu sync.Mutex
	routes := map[string]bool{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var route struct {
			URI     string
			Plugins map[string]any
		}
		if r.Method != "PUT" || !strings.HasPrefix(r.URL.Path, "/apisix/admin/routes/") || r.Header.Get("X-API-KEY") != "admin-secret" || json.NewDecoder(r.Body).Decode(&route) != nil || route.Plugins["proxy-rewrite"] == nil {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		routes[route.URI] = true
		mu.Unlock()
		w.WriteHeader(201)
	}))
	defer api.Close()
	body := fmt.Sprintf(`{"id":"sit","name":"SIT","tier":"sit","deployMode":"compose","publicDomain":"https://public.example","internalBaseUrl":"http://internal:9080","gateway":{"provider":"apisix","adminUrl":%q}}`, api.URL)
	envCall(t, h, RoleSA, "POST", envAPI, body, 201)
	envCall(t, h, RoleSA, "POST", envAPI+"/sit/credentials", `{"apisixAdminKey":"admin-secret"}`, 200)
	targets, err := h.bff.resolveProjectReleaseEnvs(t.Context(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := targets.lookup("SIT")
	b := store.ReleaseBatch{Proj: "p1", Env: "SIT", Mode: "full", By: "SA"}
	for i, id := range []string{"asset", "maint", "energy"} {
		registerUnitInProject(t, h.st, id, "pbc", "p1")
		add := func(kind string, x any) { appendReleaseReviewFact(t, h.st, id, kind, x) }
		add(store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1", St: domain.StAccepted})
		add(store.FactCommitCreated, domain.Commit{No: "c1", Tree: domain.Tree{domain.Code: "1"}})
		digest := artifacts.DigestOf([]byte("registry/" + id))
		add(store.FactBuildSucceeded, map[string]any{"commit": "c1", "digest": digest, "binary": true})
		add(store.FactTagCreated, map[string]any{"commit": "c1", "tag": "v1", "digest": digest})
		b.Units = append(b.Units, store.ReleaseUnit{ID: id, Kind: "pbc", Tag: "v1", Commit: "c1", Binary: true, Digest: digest, ImageDigest: digest, ImageRef: jointImage(id), DeployOrder: i + 1})
	}
	req := withReleaseTarget(httptest.NewRequest("POST", "https://remote.example/", nil), cfg)
	rec := httptest.NewRecorder()
	if err = h.bff.executeJoint(rec, req, b, "compose", nil); err != nil {
		t.Fatal(err)
	}
	view, err := h.bff.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	live := view.Batches[0]
	if live.Remote.GatewaySyncedAt == "" || len(live.Remote.GatewayRouteIDs) != 8 || strings.Contains(rec.Body.String(), "admin-secret") {
		t.Fatal(live.Remote)
	}
	mu.Lock()
	defer mu.Unlock()
	if !routes["/"] || !routes["/portal-manifest.json"] {
		t.Fatal(routes)
	}
	for _, u := range h.bff.releaseBatchView(req, live, nil).Units {
		path := "/app/" + u.ID + "/"
		if !routes[path+"*"] || !routes["/api/v1/"+u.ID+"/*"] || u.PublicPreviewURL != "https://public.example"+path || u.InternalPreviewURL != "http://internal:9080"+path || u.BrowserURL != u.PublicPreviewURL {
			t.Fatal(routes, u)
		}
		app := h.bff.pbcTestView(req, store.Unit{ID: u.ID, Proj: "p1"}, &store.View{Commits: []domain.Commit{{No: u.Commit, Digest: u.Digest}}})
		if app.URL != u.PublicPreviewURL {
			t.Fatal(app)
		}
	}
}

func TestGatewayPreviewFailedSync(t *testing.T) {
	h := envHarness(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "sensitive upstream detail", 401) }))
	defer api.Close()
	cfg := store.ReleaseEnvConfig{ID: "qa", PublicDomain: "https://qa.example", Gateway: store.EnvGatewayConfig{Provider: "apisix", AdminURL: api.URL}}
	h.bff.GatewaySync = apisixAdmin{targetSecrets{APISIXAdminKey: "private"}}
	b := store.ReleaseBatch{Proj: "p1", ID: "b1", Units: []store.ReleaseUnit{{ID: "svc"}}}
	if err := h.bff.syncGateway(t.Context(), cfg, b, nil); err != errGatewaySync {
		t.Fatal(err)
	}
	facts, err := h.bff.sharedLog().Load(t.Context(), releasesLog)
	if err != nil || len(facts) != 0 {
		t.Fatal(err, len(facts))
	}
}
