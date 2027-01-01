package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const envAPI = "/api/projects/p1/environments"

func envHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("I3_SECRET_KEY", strings.Repeat("z", 32))
	h := newHarness(t)
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]string{"id": "p1", "name": "项目"}); err != nil {
		t.Fatal(err)
	}
	return h
}
func envCall(t *testing.T, h *harness, role Role, method, path, body string, status int) string {
	t.Helper()
	rec := archiveRequest(t, h.bff.Handler(), role, method, path, body)
	if rec.Code != status {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestReleaseEnvAdmin(t *testing.T) {
	h := envHarness(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if r.URL.Path == "/v2/" && user == "oci" && password == "secret-token" || r.URL.Path == "/apisix/admin/routes" && r.Header.Get("X-API-KEY") == "secret-key" {
			w.WriteHeader(200)
			return
		}
		http.Error(w, "secret-key", 401)
	}))
	defer api.Close()
	body := fmt.Sprintf(`{"id":"uat","name":"联调","tier":"uat","order":20,"deployMode":"helm","namespace":"team","registry":{"url":%q},"gateway":{"provider":"apisix","adminUrl":%q},"publicDomain":"https://test.example"}`, api.URL, api.URL)
	envCall(t, h, RolePA, "POST", envAPI, body, 403)
	envCall(t, h, RoleSA, "POST", envAPI, body, 201)
	envCall(t, h, RoleSA, "POST", envAPI, body, 400)
	path := envAPI + "/uat"
	for _, a := range []struct{ method, suffix string }{{"PUT", ""}, {"DELETE", ""}, {"POST", "/credentials"}, {"POST", "/test"}} {
		envCall(t, h, RoleBA, a.method, path+a.suffix, "{}", 403)
	}
	envCall(t, h, RoleSA, "PUT", path, strings.Replace(body, "https://test.example", "https://user:secret@test.example", 1), 400)
	envCall(t, h, RoleSA, "PUT", path, strings.Replace(body, "20", "21", 1), 200)
	secrets := `{"kubeconfig":"secret-config","sshPrivateKey":"secret-private","registryAuth":{"username":"oci","token":"secret-token"},"apisixAdminKey":"secret-key","dbAdminDSN":"postgres://user:secret-password@database"}`
	response := envCall(t, h, RoleSA, "POST", path+"/credentials", secrets, 200)
	response += envCall(t, h, RolePA, "GET", envAPI, "", 200)
	probe := envCall(t, h, RoleSA, "POST", path+"/test", "", 200)
	if strings.Count(probe, `"status":"pass"`) != 2 || !strings.Contains(probe, "k8s_helm") {
		t.Fatal(probe)
	}
	facts, err := h.bff.sharedLog().Load(t.Context(), releaseConfigLog)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(facts)
	if strings.Contains(response+probe+string(raw), "secret-") || !strings.Contains(response, "credentialMask") {
		t.Fatal("凭据泄露或缺少指纹")
	}
	envCall(t, h, RoleSA, "DELETE", path, "", 200)
	targets, err := h.bff.resolveProjectReleaseEnvs(t.Context(), "p1")
	if err != nil || len(targets.names) != 0 || !targets.Envs[0].Disabled {
		t.Fatal(targets, err)
	}
	other, err := h.bff.resolveProjectReleaseEnvs(t.Context(), "p2")
	if err != nil || len(other.names) != len(ReleaseEnvs) {
		t.Fatal(other, err)
	}
}
func TestReleaseEnvAdminProd(t *testing.T) {
	h := envHarness(t)
	for _, pair := range [][2]string{{"prod", "PROD-华北"}, {"dev", "生产"}, {"sit", "集成"}, {"uat", "验收"}} {
		body := fmt.Sprintf(`{"id":%q,"name":%q,"tier":%q,"deployMode":"local"}`, pair[0], pair[1], pair[0])
		envCall(t, h, RoleSA, "POST", envAPI, body, 201)
		if pair[0] == "prod" || pair[1] == "生产" {
			for op, request := range map[string]string{"release": `{"env":%q,"units":["x"]}`, "advance": `{"to":%q,"from":"source"}`, "preflight": `{"env":%q,"units":[{"unitId":"x"}]}`} {
				envCall(t, h, RoleSA, "POST", "/api/projects/p1/orch/"+op, fmt.Sprintf(request, pair[1]), 403)
			}
		}
	}
}

func TestReleaseEnvAdminProdReview(t *testing.T) {
	h := envHarness(t)
	envCall(t, h, RoleSA, "POST", envAPI, `{"id":"prod","name":"PROD-华北","tier":"prod","deployMode":"local"}`, 201)
	grantProdReleaseForTest(t, h.st, RoleSA, "p1")
	registerUnitInProject(t, h.st, "svc", "pbc", "p1")
	appendReleaseReviewFact(t, h.st, "svc", store.FactCommitCreated, domain.Commit{No: "c1", Digest: "sha256:fixture"})
	appendReleaseReviewFact(t, h.st, "svc", store.FactTagCreated, map[string]string{"tag": "v1", "commit": "c1", "digest": "sha256:fixture"})
	body := envCall(t, h, RoleSA, "POST", "/api/projects/p1/orch/release", `{"env":"PROD-华北","units":["svc"]}`, 400)
	if !strings.Contains(body, "git-review") {
		t.Fatal(body)
	}
	facts, err := h.bff.sharedLog().Load(t.Context(), releasesLog)
	if err != nil || len(facts) > 0 {
		t.Fatal(err, len(facts))
	}
}
