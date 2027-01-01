package bff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const specRoute = "/api/units/sync-unit/items/US-01/spec-sync"
const specBranch = "i3/spec/US-01"

func specHarness(t *testing.T, provider, url string) *harness {
	t.Helper()
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	h := newHarness(t)
	add := func(stream, typ string, data any) { appendReleaseReviewFact(t, h.st, stream, typ, data) }
	add(projectsLog, store.FactProjectCreated, map[string]string{"id": "sync-proj", "name": "测试项目"})
	add(integrationsLog, store.FactGitCredentialAdded, map[string]string{"id": "gc", "provider": provider})
	creds, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	if err = creds.Save(t.Context(), "gc", provider, url, "fixture-secret"); err != nil {
		t.Fatal(err)
	}
	add(unitsLog, store.FactUnitCreated, store.Unit{ID: "sync-unit", Proj: "sync-proj", Name: "测试单元", Kind: "pbc", Repo: &store.UnitRepoBinding{Provider: provider, Repo: "org/code", CredentialID: "gc", Subdir: "src", Branch: "main"}})
	add("sync-unit", store.FactItemCreated, store.Item{ID: "US-01", Kind: "Story", Title: "同步测试", PBC: "sync-unit"})
	for _, action := range []string{"ai_specify", "ai_plan"} {
		add("sync-unit", store.FactItemNote, store.ItemNote{ID: "US-01", Kind: "ai", Action: action, Text: "原始内容 " + action})
	}
	return h
}

func TestSpecSyncGitLab(t *testing.T) {
	var mu sync.Mutex
	const root = "src/specs/003-demo/"
	docs := map[string]string{"src/" + domain.SpecFeaturePath: `{"feature_directory":"specs/003-demo","other":true}`}
	head := ""
	commits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/api/v4/projects/org/code")
		switch {
		case p == "":
			fmt.Fprint(w, `{"default_branch":"main","empty_repo":false}`)
		case p == "/repository/branches/main":
			fmt.Fprint(w, `{"commit":{"id":"base"}}`)
		case p == "/repository/branches/"+specBranch:
			if head == "" {
				w.WriteHeader(404)
				return
			}
			fmt.Fprintf(w, `{"commit":{"id":%q}}`, head)
		case p == "/repository/tree":
			if r.URL.Query().Get("ref") == specBranch && head == "" {
				w.WriteHeader(404)
				return
			}
			var entries []map[string]string
			for path := range docs {
				entries = append(entries, map[string]string{"path": path, "type": "blob"})
			}
			json.NewEncoder(w).Encode(entries)
		case strings.HasPrefix(p, "/repository/files/"):
			path := strings.TrimSuffix(strings.TrimPrefix(p, "/repository/files/"), "/raw")
			if ref := r.URL.Query().Get("ref"); ref != head && ref != "base" {
				t.Errorf("未固定提交 %s", ref)
			}
			io.WriteString(w, docs[path])
		case p == "/repository/commits" && r.Method == "POST":
			var payload struct {
				Branch  string
				Start   string `json:"start_branch"`
				Actions []map[string]string
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			if payload.Branch != specBranch || commits == 0 && payload.Start != "main" {
				t.Errorf("分支错误 %+v", payload)
			}
			for _, a := range payload.Actions {
				docs[a["file_path"]] = a["content"]
			}
			commits++
			head = fmt.Sprintf("push%d", commits)
			fmt.Fprintf(w, `{"id":%q}`, head)
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	h := specHarness(t, "gitlab", server.URL)
	post := func(dir, branch, resolve string, code int) map[string]any {
		t.Helper()
		resp, out := h.do(t, "POST", specRoute, specSyncRequest{dir, branch, resolve}, RoleBA)
		if resp.StatusCode != code || strings.Contains(fmt.Sprint(out), "fixture-secret") {
			t.Fatalf("%s %d: %+v", dir, resp.StatusCode, out)
		}
		return out
	}
	facts := func() []store.Fact {
		f, err := h.st.Load(t.Context(), "sync-unit")
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	edit := func(name, text, sha string) { mu.Lock(); defer mu.Unlock(); docs[root+name] = text; head = sha }
	if resp, _ := h.do(t, "POST", specRoute, specSyncRequest{Direction: "push"}, ""); resp.StatusCode != 403 {
		t.Fatal(resp.StatusCode)
	}
	for _, branch := range []string{"main", "master", "MAIN"} {
		post("push", branch, "", 400)
	}
	out := post("push", "", "", 200)
	if out["repoCommit"] != "push1" || out["branch"] != specBranch {
		t.Fatal(out)
	}
	func() {
		mu.Lock()
		defer mu.Unlock()
		if len(docs) != 5 || !strings.Contains(docs["src/"+domain.SpecManifestPath], "baseSha256") || !strings.Contains(docs["src/"+domain.SpecFeaturePath], "other") {
			t.Fatal(docs)
		}
		for _, name := range domain.SpecNames() {
			if !strings.Contains(docs[root+name], "<!-- i3-spec-sync:") {
				t.Fatal(name)
			}
		}
	}()
	edit("spec.md", domain.AttachSpecSyncHeader("新增条款：保留原始温度", "US-01", 0), "engineer1")
	before := len(facts())
	resp, out := h.do(t, "GET", specRoute+"?branch="+specBranch, nil, RoleBA)
	if resp.StatusCode != 200 || !strings.Contains(fmt.Sprint(out), "pull_ready") || len(facts()) != before {
		t.Fatal(out)
	}
	post("pull", specBranch, "", 200)
	fs := facts()
	if len(fs) != before+2 || fs[before].Type != store.FactItemNote || fs[before+1].Type != store.FactSpecRepoSynced {
		t.Fatal(fs)
	}
	v, err := store.Project("sync-unit", fs)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := store.SpecNote(v.Items["US-01"], "spec.md")
	if n.SourceCommit != "engineer1" || n.SourcePath != root+"spec.md" || n.Kind != "user" || n.Text != "新增条款：保留原始温度" {
		t.Fatal(n)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		for _, want := range []string{"engineer1", "新增条款：保留原始温度"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("提示词缺少 %s", want)
			}
		}
		fmt.Fprint(w, `{"id":"test-call","usage":{"total_tokens":12},"model":"test","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"完成"}}]}`)
	}))
	defer model.Close()
	h.bff.WorkerModel, err = agentexec.NewChatModel(model.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	runner := h.bff.SpecKitRunner()
	if _, err = runner.GeneratePlan(t.Context(), "sync-unit", "US-01", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = runner.GenerateSpec(t.Context(), "sync-unit", "US-01", nil); err != nil {
		t.Fatal(err)
	}
	changePlan := func(text string) {
		appendReleaseReviewFact(t, h.st, "sync-unit", store.FactItemNote, store.ItemNote{ID: "US-01", Kind: "ai", Action: "ai_plan", Text: text})
	}
	changePlan("平台方案")
	edit("plan.md", "仓库方案", "engineer2")
	before = len(facts())
	out = post("pull", specBranch, "", 409)
	f := out["files"].([]any)[1].(map[string]any)
	if f["state"] != "conflict" || f["name"] != "plan.md" || len(facts()) != before {
		t.Fatal(out)
	}
	post("push", "", "abort", 409)
	post("pull", specBranch, "repo", 200)
	v, err = store.Project("sync-unit", facts())
	if err != nil || v.Items["US-01"].SpecSync.Files["plan.md"].BaseSHA256 != domain.SpecSHA("仓库方案") || v.Items["US-01"].SpecSync.Resolve != "repo" {
		t.Fatal(err, v)
	}
	if got := post("pull", specBranch, "", 200); got["status"] != "noop" {
		t.Fatal(got)
	}
	changePlan("保留平台方案")
	edit("plan.md", "另一方案", "engineer3")
	post("push", "", "platform", 200)
	edit("tasks.md", "仓库任务", "engineer4")
	post("pull", specBranch, "", 200)
	edit("spec.md", strings.Repeat("a", 1<<20+1), "large")
	post("pull", specBranch, "", 400)
	mu.Lock()
	defer mu.Unlock()
	if commits != 2 || !strings.Contains(docs[root+"plan.md"], "保留平台方案") {
		t.Fatal(commits)
	}
}

func TestSpecSyncGitHub(t *testing.T) {
	var mu sync.Mutex
	blobs := map[string]string{}
	files := map[string]string{}
	created := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/repos/org/code")
		switch p {
		case "":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/git/ref/heads/" + specBranch:
			if !created {
				w.WriteHeader(404)
				return
			}
			fmt.Fprint(w, `{"object":{"sha":"commit"}}`)
		case "/branches":
			fmt.Fprint(w, `[{"name":"main"}]`)
		case "/git/ref/heads/main":
			fmt.Fprint(w, `{"object":{"sha":"parent"}}`)
		case "/git/trees/parent":
			fmt.Fprint(w, `{"tree":[]}`)
		case "/git/trees/commit":
			entries := []map[string]string{}
			for path := range files {
				entries = append(entries, map[string]string{"type": "blob", "path": path})
			}
			json.NewEncoder(w).Encode(map[string]any{"tree": entries})
		case "/git/commits/parent":
			fmt.Fprint(w, `{"tree":{"sha":"tree"}}`)
		case "/git/blobs":
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			sha := domain.SpecSHA(b["content"])
			blobs[sha] = b["content"]
			fmt.Fprintf(w, `{"sha":%q}`, sha)
		case "/git/trees":
			var req struct{ Tree []map[string]string }
			json.NewDecoder(r.Body).Decode(&req)
			for _, entry := range req.Tree {
				files[entry["path"]] = blobs[entry["sha"]]
			}
			fmt.Fprint(w, `{"sha":"newtree"}`)
		case "/git/commits":
			fmt.Fprint(w, `{"sha":"commit"}`)
		case "/git/refs":
			var req map[string]string
			json.NewDecoder(r.Body).Decode(&req)
			if req["ref"] != "refs/heads/"+specBranch || len(files) != 5 {
				t.Error(req, files)
			}
			created = true
			fmt.Fprint(w, "{}")
		default:
			if strings.HasPrefix(p, "/contents/") {
				path := strings.TrimPrefix(p, "/contents/")
				text := files[path]
				if path == "src/specs/US-01/spec.md" {
					text = "GitHub 修改"
				}
				fmt.Fprintf(w, `{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(text)))
				return
			}
			t.Error(r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	h := specHarness(t, "github", server.URL)
	for _, dir := range []string{"push", "pull"} {
		resp, out := h.do(t, "POST", specRoute, specSyncRequest{Direction: dir, Branch: specBranch}, RoleBA)
		if resp.StatusCode != 200 || out["status"] != "synced" {
			t.Fatalf("%s %d %+v", dir, resp.StatusCode, out)
		}
	}
}

func TestSpecSyncGiteeReadOnly(t *testing.T) {
	h := specHarness(t, "gitee", "")
	old := scmHTTPClient
	t.Cleanup(func() { scmHTTPClient = old })
	sha := strings.Repeat("a", 40)
	scmHTTPClient = &http.Client{Transport: giteeFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" {
			t.Error(r.Method)
		}
		var body string
		switch strings.TrimPrefix(r.URL.Path, "/api/v5/repos/org/code") {
		case "":
			body = `{"full_name":"org/code","public":true,"default_branch":"main"}`
		case "/branches/main":
			body = fmt.Sprintf(`{"name":"main","commit":{"sha":%q}}`, sha)
		case "/git/trees/" + sha:
			body = `{"truncated":false,"tree":[{"type":"blob","path":"src/specs/US-01/spec.md"}]}`
		case "/contents/src/specs/US-01/spec.md":
			body = `{"type":"file","encoding":"base64","content":"YWJj"}`
		default:
			t.Error(r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	resp, out := h.do(t, "POST", specRoute, specSyncRequest{Direction: "push"}, RoleBA)
	if resp.StatusCode != 400 {
		t.Fatal(out)
	}
	resp, out = h.do(t, "POST", specRoute, specSyncRequest{Direction: "pull", Resolve: "repo"}, RoleBA)
	if resp.StatusCode != 200 || out["status"] != "synced" {
		t.Fatal(out)
	}
}

func TestSpecSyncReplayAndBundle(t *testing.T) {
	var facts []store.Fact
	add := func(kind string, payload any) {
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		facts = append(facts, store.Fact{Seq: len(facts) + 1, Type: kind, Payload: data})
	}
	add(store.FactItemCreated, store.Item{ID: "US-01", Kind: "Story"})
	for _, name := range domain.SpecNames() {
		add(store.FactItemNote, store.ItemNote{ID: "US-01", Kind: "user", Action: domain.SpecAction(name), Text: "原文 " + name, Source: "repo-pull", SourceCommit: "commit", SourcePath: "specs/US-01/" + name})
	}
	for _, branch := range []string{"main", "spec"} {
		add(store.FactSpecRepoSynced, store.ItemSpecSyncState{ID: "US-01", Target: "repo", Branch: branch, RepoCommit: "sha-" + branch, SpecFeature: domain.SpecFeature{FeatureDir: "specs/US-01"}})
	}
	for i := 0; i < 105; i++ {
		add(store.FactItemNote, store.ItemNote{ID: "US-01", Kind: "user", Text: "讨论"})
	}
	var previous string
	for i := 0; i < 2; i++ {
		v, err := store.Project("unit", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-01"]
		if len(it.Notes) != 100 || it.SpecSync.Branch != "spec" || it.SpecBase("repo", "main", "specs/US-01").RepoCommit != "sha-main" {
			t.Fatal(it.SpecSync)
		}
		bundle := store.BuildUnitRepoFiles(store.UnitRepoBundleInput{View: v})
		manifest := bundle[domain.SpecManifestPath]
		if manifest == "" || i > 0 && manifest != previous || !strings.Contains(bundle[domain.SpecFeaturePath], "specs/US-01") {
			t.Fatal(bundle)
		}
		previous = manifest
		for _, name := range domain.SpecNames() {
			text := "原文 " + name
			if domain.StripSpecSyncHeader(bundle["specs/US-01/"+name]) != text || !strings.Contains(manifest, domain.SpecSHA(text)) || !strings.Contains(specRepoSyncContext(it), text) {
				t.Fatal(name)
			}
		}
	}
}
