package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func portalHarness(t *testing.T) *harness {
	h := newHarness(t)
	appendReleaseReviewFact(t, h.st, projectsLog, store.FactProjectCreated, map[string]string{"id": "p1", "name": "项目"})
	return h
}

func portalGet(t *testing.T, h *harness, path, etag string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", h.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", etag)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestPortalManifestHTTP(t *testing.T) {
	h := portalHarness(t)
	p, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.bff.Pipe = p
	b := store.ReleaseBatch{ID: "b1", Proj: "p1", Env: "UAT", Status: "active"}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("PBC-%02d", i)
		slug := fmt.Sprintf("pbc%02d", i)
		registerUnitInProject(t, h.st, id, "pbc", "p1")
		m := fmt.Sprintf(`apiVersion: ginloop.io/v1alpha1
kind: CapabilityManifest
metadata: {id: %s, slug: %s, name: 示例, version: 1.0.0, assetKind: pbc}
northSouth: {prefix: /api/v1/%s, routes: []}
portal:
  entry: /apps/%s/
  menus: [{page: orders, title: 工单, group: 运维, groupOrder: 1, menuOrder: %d}]
`, id, slug, slug, slug, 4-i)
		digest, _, err := p.Store.Put(makeZipBytes(t, map[string]string{"capability-manifest.yaml": m}))
		if err != nil {
			t.Fatal(err)
		}
		b.Units = append(b.Units, store.ReleaseUnit{ID: id, Tag: "v1", Kind: "pbc", Digest: digest, ManifestDigest: artifacts.DigestOf([]byte(m)), ImageDigest: artifacts.DigestOf([]byte(id))})
	}
	appendReleaseReviewFact(t, h.st, releasesLog, store.FactReleaseBatch, b)
	const path = "/portal-manifest.json?project=p1&env=uat"
	resp, out := h.do(t, "GET", path, nil, RoleSA)
	tag := resp.Header.Get("ETag")
	if resp.StatusCode != 200 || len(out["menus"].([]any)) != 3 || len(out["microApps"].([]any)) != 3 || out["menus"].([]any)[0].(map[string]any)["unitId"] != "PBC-03" || tag != fmt.Sprintf("%q", out["etag"]) {
		t.Fatal(resp.Status, out)
	}
	if r := portalGet(t, h, path, tag); r.StatusCode != 304 || r.Header.Get("ETag") != tag {
		t.Fatal(r)
	}
	t.Log("三单元与菜单", out["menus"], tag, "304")
	appendReleaseReviewFact(t, h.st, releasesLog, store.FactReleaseRollback, map[string]string{"id": "b1", "proj": "p1"})
	resp, out = h.do(t, "GET", path, nil, RoleSA)
	if resp.Header.Get("ETag") == tag || len(out["menus"].([]any)) != 0 || len(out["microApps"].([]any)) != 0 {
		t.Fatal(out)
	}
	b.ID = "b2"
	b.Units = b.Units[:2]
	b.Units[0].Digest = ""
	b.Units[1].Digest, _, err = p.Store.Put(makeZipBytes(t, map[string]string{"capability-manifest.yaml": "bad: ["}))
	if err != nil {
		t.Fatal(err)
	}
	appendReleaseReviewFact(t, h.st, releasesLog, store.FactReleaseBatch, b)
	_, out = h.do(t, "GET", path, nil, RoleSA)
	if len(out["menus"].([]any)) != 0 || len(out["degradedUnits"].([]any)) != 2 || out["microApps"].([]any)[0].(map[string]any)["manifestStatus"] != "unknown" {
		t.Fatal(out)
	}
	t.Log("回滚后替换批次", out["degradedUnits"])
}

func TestPortalRedirectHTTP(t *testing.T) {
	h := portalHarness(t)
	const base = "/api/projects/p1/environments/uat/redirects"
	const resolve = "/api/portal/resolve-redirect?project=p1&env=uat&path="
	from, to := "/app/pbc01/assets/:id", "/portal/pbc01/devices/:id"
	rule := map[string]any{"id": "r", "sourcePattern": from, "targetTemplate": to}
	resp, out := h.do(t, "POST", base, rule, RoleSA)
	if resp.StatusCode != 200 || out["preserveQuery"] != true {
		t.Fatal(resp.Status, out)
	}
	const path = "/app/pbc01/assets/DEV-09"
	const want = "/portal/pbc01/devices/DEV-09?tab=sensor"
	for _, raw := range []string{path + "&tab=sensor", url.QueryEscape(path + "?tab=sensor")} {
		resp, out = h.do(t, "GET", resolve+raw, nil, RoleSA)
		if resp.StatusCode != 200 || out["target"] != want {
			t.Fatal(resp.Status, out)
		}
	}
	resp = portalGet(t, h, resolve+path+"&tab=sensor&mode=redirect", "")
	if resp.StatusCode != 301 || resp.Header.Get("Location") != want {
		t.Fatal(resp)
	}
	t.Log(resp.Status, resp.Header.Get("Location"))
	for _, bad := range []string{from, "https://evil.example", "//evil.example"} {
		resp, out = h.do(t, "POST", base, map[string]string{"id": "bad", "sourcePattern": to, "targetTemplate": bad}, RoleSA)
		if resp.StatusCode != 400 {
			t.Fatal(resp.Status, out)
		}
	}
	rule["preserveQuery"] = false
	resp, _ = h.do(t, "POST", base, rule, RoleSA)
	if resp.StatusCode != 200 {
		t.Fatal(resp)
	}
	_, out = h.do(t, "GET", resolve+path+"&tab=sensor", nil, RoleSA)
	if out["target"] != strings.Split(want, "?")[0] {
		t.Fatal(out)
	}
	resp, _ = h.do(t, "DELETE", base+"/r", nil, RoleSA)
	if resp.StatusCode != 200 {
		t.Fatal(resp)
	}
	_, out = h.do(t, "GET", base, nil, RoleSA)
	if len(out["redirects"].([]any)) != 0 {
		t.Fatal(out)
	}
}

func TestNonProdContextHTTP(t *testing.T) {
	h := portalHarness(t)
	const base = "/api/projects/p1/environments/"
	const headers = "/api/portal/test-context/headers?project=p1&env="
	cfg := map[string]any{"enabled": true, "activePresetId": "a", "presets": []map[string]any{{"id": "a", "userId": "u", "roles": []string{"buyer", "director"}, "orgScope": "east"}, {"id": "b", "userId": "v", "orgScope": "west"}}}
	for _, id := range []string{"a", "b"} {
		cfg["activePresetId"] = id
		resp, out := h.do(t, "PUT", base+"uat/test-context", cfg, RoleSA)
		if resp.StatusCode != 200 {
			t.Fatal(resp.Status, out)
		}
		_, out = h.do(t, "GET", headers+"uat", nil, RoleSA)
		if id == "b" && out["headers"].(map[string]any)["X-Org-Scope"] != "west" {
			t.Fatal(out)
		}
	}
	_, out := h.do(t, "GET", headers+"uat&preset=a", nil, RoleSA)
	if !reflect.DeepEqual(out["headers"], map[string]any{"X-Tenant-Id": "default", "X-User-Id": "u", "X-Org-Scope": "east", "X-Project-Id": "p1", "X-User-Roles": "buyer,director"}) {
		t.Fatal(out)
	}
	t.Log(out)
	for _, env := range []string{"prod", "PRODUCTION", "生产", "生产环境"} {
		for _, op := range []struct{ method, path string }{{"GET", base + env + "/test-context"}, {"PUT", base + env + "/test-context"}, {"GET", headers + env}} {
			resp, out := h.do(t, op.method, op.path, cfg, RoleSA)
			if resp.StatusCode != 403 || !strings.Contains(fmt.Sprint(out), "生产环境严禁启用测试角色与站点上下文切换") {
				t.Fatal(resp.Status, out)
			}
		}
		t.Log(env, "GET PUT headers 403")
	}
}

func TestPortalRedirectIsolation(t *testing.T) {
	h := portalHarness(t)
	const base = "/api/projects/p1/environments/UAT/redirects"
	rule := map[string]any{"sourcePattern": "/a", "targetTemplate": "/b?x=1", "statusCode": 307}
	resp, _ := h.do(t, "POST", base, rule, "")
	if resp.StatusCode != 403 {
		t.Fatal(resp.Status)
	}
	resp, _ = h.do(t, "POST", base, rule, RoleSA)
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	resp, _ = h.do(t, "POST", base, rule, RoleSA)
	if resp.StatusCode != 400 {
		t.Fatal(resp.Status)
	}
	resp = portalGet(t, h, "/api/portal/resolve-redirect?project=p1&env=UAT&mode=redirect&path=%2Fa%3Fy%3D2&z=3", "")
	if resp.StatusCode != 307 || resp.Header.Get("Location") != "/b?x=1&y=2&z=3" {
		t.Fatal(resp)
	}
	_, out := h.do(t, "GET", "/api/portal/resolve-redirect?project=p1&env=SIT&path=/a", nil, RoleSA)
	if out["matched"] != false {
		t.Fatal(out)
	}
	resp, _ = h.do(t, "GET", "/api/facts?pbc="+portalLedger(portalEnvironment("p1", "UAT")), nil, RoleSA)
	if resp.StatusCode != 404 {
		t.Fatal(resp.Status)
	}
}

func TestNonProdContextConfiguredTier(t *testing.T) {
	h := portalHarness(t)
	for _, e := range []store.ReleaseEnvConfig{{ID: "live", Name: "线上", Tier: "prod"}, {ID: "sandbox", Name: "非生产环境", Tier: "uat"}} {
		e.ProjectID = "p1"
		appendReleaseReviewFact(t, h.st, releaseConfigLog, store.FactReleaseEnvSaved, e)
	}
	for _, id := range []string{"live", "线上"} {
		for _, op := range []string{"GET", "PUT", "headers"} {
			path := "/api/projects/p1/environments/" + id + "/test-context"
			if op == "headers" {
				path = "/api/portal/test-context/headers?project=p1&env=" + id
				op = "GET"
			}
			resp, out := h.do(t, op, path, nil, RoleSA)
			if resp.StatusCode != 403 || !strings.Contains(fmt.Sprint(out), "生产环境严禁启用测试角色与站点上下文切换") {
				t.Fatal(resp.Status, out)
			}
		}
	}
	resp, _ := h.do(t, "GET", "/api/projects/p1/environments/sandbox/test-context", nil, RoleSA)
	if resp.StatusCode != 200 {
		t.Fatal(resp)
	}
}
func TestPortalRedirectGatewaySync(t *testing.T) {
	h := portalHarness(t)
	t.Setenv("I3_PORTAL_BFF_NODE", "composer:8080")
	var mu sync.Mutex
	routes := map[string]map[string]any{}
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "DELETE" {
			delete(routes, r.URL.Path)
			return
		}
		var route map[string]any
		if r.Method != "PUT" || json.NewDecoder(r.Body).Decode(&route) != nil {
			w.WriteHeader(400)
			return
		}
		routes[r.URL.Path] = route
	}))
	defer admin.Close()
	e := store.ReleaseEnvConfig{ProjectID: "p1", ID: "qa", Name: "联调", Tier: "uat", PublicDomain: "https://qa.example", Gateway: store.EnvGatewayConfig{Provider: "apisix", AdminURL: admin.URL}}
	appendReleaseReviewFact(t, h.st, releaseConfigLog, store.FactReleaseEnvSaved, e)
	h.bff.GatewaySync = apisixAdmin{targetSecrets{APISIXAdminKey: "test"}}
	const base = "/api/projects/p1/environments/qa/redirects"
	resp, out := h.do(t, "POST", base, map[string]string{"id": "rule", "sourcePattern": "/old/:id", "targetTemplate": "/new/:id"}, RoleSA)
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status, out)
	}
	syncRoutes := func(id string) string {
		t.Helper()
		if err := h.bff.syncGateway(t.Context(), e, store.ReleaseBatch{ID: id, Proj: "p1", Env: "联调", By: "SA"}, nil); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		data, _ := json.Marshal(routes)
		return string(data)
	}
	body := syncRoutes("first")
	for _, want := range []string{"/portal-manifest.json", "composer:8080", "qa.example", `"X-Portal-Env":"qa"`, `"X-Portal-Project":"p1"`, `"redirect"`, `"ret_code":301`, "/new/$1"} {
		if !strings.Contains(body, want) {
			t.Fatal(want, body)
		}
	}
	resp, _ = h.do(t, "DELETE", base+"/rule", nil, RoleSA)
	if resp.StatusCode != 200 || strings.Contains(syncRoutes("next"), "/new/$1") {
		t.Fatal("网关残留已删除规则")
	}
}
