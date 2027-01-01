package bff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestMultiRepo(t *testing.T) {
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	h := newHarness(t)
	ctx := t.Context()
	add := func(stream, typ string, data any) { t.Helper(); appendReleaseReviewFact(t, h.st, stream, typ, data) }
	const proj = "ginspace"
	ids := []string{"pbc01", "pbc02", "pbc03"}
	sha := strings.Repeat("a", 40)
	locked := domain.Commit{No: "1", Tag: "v1", TreeSHA: "tree", Digest: "digest"}
	var bad atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "fixture-token" {
			w.WriteHeader(401)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/api/v4/projects/org/")
		id, op, _ := strings.Cut(p, "/")
		switch op {
		case "":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "repository/branches/main":
			fmt.Fprintf(w, `{"commit":{"id":"%s"}}`, strings.Repeat(id[len(id)-1:], 40))
		case "repository/tree":
			if r.URL.Query().Get("ref") != sha {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `[{"type":"blob","path":"src/Dockerfile"},{"type":"blob","path":"src/compose.yaml"},{"type":"blob","path":"src/docs/start.md"},{"type":"blob","path":"src/README.md"},{"type":"blob","path":"src/capability-manifest.yaml"},{"type":"blob","path":"other/.env"}]`)
		case "merge_requests/17":
			state := "merged"
			if bad.Load() == 1 && id == "pbc02" {
				state = "opened"
			}
			json.NewEncoder(w).Encode(map[string]any{"iid": 17, "web_url": "http://" + r.Host + "/org/" + id + "/-/merge_requests/17", "description": deliveryReviewMarker("", id, "v1", locked), "state": state, "source_branch": deliveryBranch(id, "1"), "target_branch": "main", "sha": sha, "project_id": 37, "source_project_id": 37, "target_project_id": 37})
		case "repository/files/src/main.go/raw":
			if r.URL.Query().Get("ref") != sha {
				t.Error(r.URL)
			}
			if bad.Load() == 2 && id == "pbc03" {
				fmt.Fprint(w, "changed")
			} else {
				fmt.Fprint(w, id)
			}
		default:
			t.Errorf("意外访问 %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	add(projectsLog, store.FactProjectCreated, map[string]any{"id": proj, "name": proj})
	add(integrationsLog, store.FactGitCredentialAdded, map[string]string{"id": "gc1", "provider": "gitlab"})
	creds, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	if err = creds.Save(ctx, "gc1", "gitlab", server.URL, "fixture-token"); err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, in any) map[string]any {
		t.Helper()
		resp, out := h.do(t, method, "/api/"+path, in, RoleSA)
		if resp.StatusCode != 200 || strings.Contains(fmt.Sprint(out), "fixture-token") {
			t.Fatalf("%s %d %+v", path, resp.StatusCode, out)
		}
		return out
	}
	input := func(id string) repoInput {
		return repoInput{Provider: "gitlab", Repo: "org/" + id, Subdir: "src", CredentialID: "gc1", AutoPR: true}
	}
	assembly := "projects/ginspace/assembly-repo"
	call("PUT", assembly, input("assembly"))
	var units []store.ReleaseUnit
	snapshots := map[string]releaseReviewSnapshot{}
	for _, id := range ids {
		add(unitsLog, store.FactUnitCreated, store.Unit{ID: id, Name: id, Kind: "pbc", Proj: proj})
		call("PUT", "units/"+id+"/repo", input(id))
		target, ok, err := h.bff.resolveUnitGitTarget(ctx, id)
		if err != nil || !ok || target.SCMRef.Repo != "org/"+id || target.SCMRef.Token != "fixture-token" {
			t.Fatalf("合并队列目标错误 %s %v", id, err)
		}
		add(id, store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1", Files: map[string]string{".i3-state/tmp": "", ".env": ""}})
		add(id, store.FactTagCreated, map[string]string{"tag": "v1", "commit": "1", "treeSha": "tree", "digest": "digest"})
		add(id, store.FactReviewOpened, store.ReviewRef{Unit: id, Tag: "v1", Commit: "1", Provider: "gitlab", Repo: "org/" + id, Number: "17", URL: server.URL + "/org/" + id + "/-/merge_requests/17", Head: deliveryBranch(id, "1"), Base: "main"})
		facts, err := h.st.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, store.ReleaseUnit{ID: id, Tag: "v1", Commit: "1"})
		snapshots[id] = releaseReviewSnapshot{commit: locked, files: map[string]string{"main.go": id}, facts: facts, seq: len(facts)}
	}
	repos := call("GET", "projects/ginspace/repos", nil)
	if repos["repoMode"] != "multi-repo" || repos["assemblyRepo"].(map[string]any)["repo"] != "org/assembly" || len(repos["units"].([]any)) != 3 {
		t.Fatal(repos)
	}
	for _, item := range repos["units"].([]any) {
		row := item.(map[string]any)
		id := row["unitId"].(string)
		if row["effectiveSource"] != "unit" || row["repo"].(map[string]any)["repo"] != "org/"+id || row["baseline"].(map[string]any)["commit"] != strings.Repeat(id[4:], 40) {
			t.Fatal(row)
		}
	}
	validate := "units/pbc01/repo/validate-delivery"
	local := call("POST", validate, nil)
	for _, code := range []string{"FORBIDDEN_INTERNAL_FILE", "FORBIDDEN_SECRET_FILE", "MISSING_DOCKERFILE"} {
		if local["ok"] != false || !strings.Contains(fmt.Sprint(local["errors"]), code) {
			t.Fatal(local)
		}
	}
	if out := call("POST", validate, map[string]string{"commit": sha}); out["ok"] != true {
		t.Fatal(out)
	}
	uv, err := h.bff.loadUnits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"", "pbc02", "pbc03"} {
		bad.Store(int32(i))
		block, err := h.bff.verifyReleaseGitReviews(ctx, proj, "生产", uv.Seq, units, snapshots)
		if err != nil || want == "" && block != nil || want != "" && (block == nil || block.Unit != want || block.Gate.Unknown) {
			t.Fatalf("%d: %+v %v", i, block, err)
		}
	}
	call("DELETE", "units/pbc01/repo", nil)
	if b, err := h.bff.resolveEffectiveUnitRepo(ctx, "pbc01"); err != nil || b != nil {
		t.Fatalf("装配仓不能回落为源码仓 %v %v", b, err)
	}
	add(projectsLog, store.FactProjectRepoBound, map[string]any{"id": proj, "repo": input("legacy")})
	for id, want := range map[string]string{"pbc01": "org/legacy", "pbc02": "org/pbc02"} {
		if b, err := h.bff.resolveEffectiveUnitRepo(ctx, id); err != nil || b == nil || b.Repo != want {
			t.Fatalf("回落错误 %s %v", id, err)
		}
	}
	call("DELETE", assembly, nil)
	if out := call("GET", "projects/ginspace/repos", nil); out["assemblyRepo"] != nil || out["repoMode"] != "multi-repo" {
		t.Fatal(out)
	}
}

func TestMultiRepoAccessAndRevocation(t *testing.T) {
	h := newHarness(t)
	add := func(ledger, typ string, payload any) {
		t.Helper()
		appendReleaseReviewFact(t, h.st, ledger, typ, payload)
	}
	add(projectsLog, store.FactProjectCreated, store.ProjectRow{ID: "private", Name: "private", Owner: RolePA.String(), Private: true})
	add(unitsLog, store.FactUnitCreated, store.Unit{ID: "private-unit", Name: "private", Kind: "agent", Proj: "private"})
	add(integrationsLog, store.FactGitCredentialRevoked, map[string]string{"id": "revoked", "provider": "gitlab"})
	for _, route := range []string{"GET /api/projects/private/repos", "PUT /api/projects/private/assembly-repo", "DELETE /api/projects/private/assembly-repo", "PUT /api/units/private-unit/repo", "DELETE /api/units/private-unit/repo", "POST /api/units/private-unit/repo/validate-delivery"} {
		method, p, _ := strings.Cut(route, " ")
		resp, out := h.do(t, method, p, nil, RoleSA)
		if resp.StatusCode != 403 {
			t.Fatalf("%s %d %v", route, resp.StatusCode, out)
		}
	}
	resp, out := h.do(t, "PUT", "/api/units/private-unit/repo", repoInput{Repo: "group/agent", Provider: "gitlab", CredentialID: "revoked"}, RolePA)
	if resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out), "吊销") {
		t.Fatalf("%d %v", resp.StatusCode, out)
	}
	for ledger, want := range map[string]int{projectsLog: 1, unitsLog: 1, "private-unit": 0} {
		facts, err := h.st.Load(t.Context(), ledger)
		if err != nil || len(facts) != want {
			t.Fatalf("%s %d %v", ledger, len(facts), err)
		}
	}
}
