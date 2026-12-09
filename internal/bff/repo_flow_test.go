package bff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 005 的现状读取：用本地假 GitLab 跑通「读仓库 → 落事实 → 读投影」。
//
// 为什么用假服务而不是打真平台：这里验的是「i3 怎么读、怎么判、怎么落账」，
// 与平台可不可达无关；真平台的接线在 playtest 与快速上手文档里单列。

// fakeGitLab 是最小可用的 GitLab 替身：元信息、树分页、文件原文、分支提交。
type fakeGitLab struct {
	mu          sync.Mutex
	defaultBr   string
	commits     []string // 分支上的提交（最后一个视为 head）；空表示空仓库
	issues      []map[string]any
	files       map[string]string
	treePages   [][](map[string]string) // 每页的条目（path/type）
	nextPages   []string                // 对应每页的 X-Next-Page；空串表示没有下一页
	lastAuth    string
	lastTreeRef string
}

func (f *fakeGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAuth = r.Header.Get("PRIVATE-TOKEN")
	esc := r.URL.EscapedPath()
	switch {
	case esc == "/api/v4/projects/group%2Fproj":
		_, _ = fmt.Fprintf(w, `{"default_branch":%q,"empty_repo":%t}`, f.defaultBr, len(f.commits) == 0)
	case esc == "/api/v4/projects/group%2Fproj/repository/branches":
		if len(f.commits) == 0 {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = fmt.Fprintf(w, `[{"name":%q}]`, f.defaultBr)
	case strings.HasPrefix(esc, "/api/v4/projects/group%2Fproj/repository/branches/"):
		if len(f.commits) == 0 || esc != "/api/v4/projects/group%2Fproj/repository/branches/"+f.defaultBr {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintf(w, `{"commit":{"id":%q}}`, f.commits[len(f.commits)-1])
	case esc == "/api/v4/projects/group%2Fproj/repository/commits":
		if len(f.commits) == 0 {
			// 实测：GitLab 的空仓库在这里回 404，而不是空数组。
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"id":%q}]`, f.commits[len(f.commits)-1])
	case esc == "/api/v4/projects/group%2Fproj/repository/tree":
		if len(f.commits) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		page := 1
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		if page < 1 || page > len(f.treePages) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.lastTreeRef = r.URL.Query().Get("ref")
		// nextPages 按页序存：下标 0 是第 1 页指向的下一页。
		if page-1 < len(f.nextPages) && f.nextPages[page-1] != "" {
			w.Header().Set("X-Next-Page", f.nextPages[page-1])
		}
		body, _ := json.Marshal(f.treePages[page-1])
		_, _ = w.Write(body)
	case esc == "/api/v4/projects/group%2Fproj/issues":
		body, _ := json.Marshal(f.issues)
		_, _ = w.Write(body)
	case strings.HasPrefix(esc, "/api/v4/projects/group%2Fproj/repository/files/"):
		path := strings.TrimSuffix(strings.TrimPrefix(esc, "/api/v4/projects/group%2Fproj/repository/files/"), "/raw")
		path = strings.ReplaceAll(path, "%2F", "/")
		content, ok := f.files[path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(content))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// addCredential 落一条已加密的 Git 凭据，返回它的 id。
//
// 走和真实入口一样的 gitcred.Store：测试要验的是「解密后能读到仓库」，
// 用假 token 结构会绕过这条链路的真实行为。
func (h *harness) addCredential(t *testing.T, provider, baseURL, token string) string {
	t.Helper()
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	ctx := t.Context()
	if err := h.st.Ensure(ctx, integrationsLog); err != nil {
		t.Fatal(err)
	}
	cs, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	id := "cred-1"
	if _, err := h.st.Append(ctx, integrationsLog, store.FactGitCredentialAdded, "SA", map[string]any{
		"id": id, "provider": provider, "label": "测试仓库", "masked": "****",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cs.Save(ctx, id, provider, baseURL, token); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRepoBaselineFromFakeGitLab(t *testing.T) {
	h := newHarness(t)
	svc := &fakeGitLab{
		defaultBr: "develop",
		commits:   []string{"c1", "c2head"},
		files: map[string]string{
			"go.mod":               "module demo\n\ngo 1.22\n\nrequire (\n\tgithub.com/go-chi/chi/v5 v5.1.0\n)\n",
			"cmd/demo/main.go":     "package main\n",
			"internal/a/a.go":      "package a\n",
			"internal/a/a_test.go": "package a\n",
		},
		// 两页：第 1 页指向第 2 页，第 2 页是最后一页。
		treePages: [][](map[string]string){
			{{"path": "cmd", "type": "tree"}, {"path": "internal", "type": "tree"}, {"path": "go.mod", "type": "blob"}},
			{{"path": "cmd/demo/main.go", "type": "blob"}, {"path": "internal/a/a.go", "type": "blob"}, {"path": "internal/a/a_test.go", "type": "blob"}},
		},
		nextPages: []string{"2"},
	}
	srv := httptest.NewServer(svc)
	defer srv.Close()
	// BFF 的 scm 客户端在测试里指向假服务，生产为 nil。
	old := scmHTTPClient
	scmHTTPClient = srv.Client()
	t.Cleanup(func() { scmHTTPClient = old })

	cred := h.addCredential(t, "gitlab", srv.URL, "glpat-test")
	got := postTestProject(NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler(),
		RolePA, "repo-one", `{"name":"仓库项目","repo":{"provider":"gitlab","repo":"group/proj","credentialId":"`+cred+`"}}`)
	if got.Code != http.StatusCreated {
		t.Fatalf("create project: %+v", got)
	}

	// 决定了分支就要按仓库实际默认分支读，不假设 main。
	if svc.lastTreeRef != "c2head" {
		t.Fatalf("tree should be read at the head commit, got ref=%q", svc.lastTreeRef)
	}

	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	var baseline *store.RepoBaseline
	for _, f := range facts {
		if f.Type != store.FactRepoBaseline {
			continue
		}
		var b store.RepoBaseline
		if err := json.Unmarshal(f.Payload, &b); err != nil {
			t.Fatal(err)
		}
		baseline = &b
	}
	if baseline == nil {
		t.Fatal("project.repo.baseline not appended")
	}
	if baseline.State != "read" || baseline.Commit != "c2head" || baseline.Branch != "develop" {
		t.Fatalf("baseline shape: %+v", baseline)
	}
	if baseline.Tree == nil || baseline.Tree.Files != 4 || baseline.Tree.Truncated {
		t.Fatalf("tree: %+v", baseline.Tree)
	}
	if baseline.Stack == nil || baseline.Stack.Language != "Go" || len(baseline.Stack.Frameworks) != 1 {
		t.Fatalf("stack: %+v", baseline.Stack)
	}
	// 没有执行侧（Pipe 为 nil）时不得编造 pass。
	if baseline.Test == nil || baseline.Test.Result != "unknown" || baseline.Test.Reason == "" {
		t.Fatalf("test conclusion must be unknown with a reason: %+v", baseline.Test)
	}

	// GET 带回投影，并现查 head：假仓库推进一个提交后应标「落后」。
	resp, body := h.do(t, http.MethodGet, "/api/projects/"+got.ID+"/repo/baseline", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET baseline: %d %v", resp.StatusCode, body)
	}
	if behind, ok := body["behind"].(bool); !ok || behind {
		t.Fatalf("fresh baseline should not be behind: %v", body["behind"])
	}

	svc.mu.Lock()
	svc.commits = append(svc.commits, "c3new")
	svc.mu.Unlock()
	_, body = h.do(t, http.MethodGet, "/api/projects/"+got.ID+"/repo/baseline", nil, RolePA)
	if behind, ok := body["behind"].(bool); !ok || !behind {
		t.Fatalf("baseline should be behind after a new push: %v checked=%v", body["behind"], body["checkedError"])
	}

	// 重新读取落一条新结论，project 行上的 Baseline 跟着更新。
	if resp, _ := h.do(t, http.MethodPost, "/api/projects/"+got.ID+"/repo/baseline", nil, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST baseline: %d", resp.StatusCode)
	}
	facts, _ = h.st.Load(t.Context(), projectsLog)
	count := 0
	for _, f := range facts {
		if f.Type == store.FactRepoBaseline {
			count++
		}
	}
	// 历史结论不删：建项目一条 + 手动重读一条。
	if count != 2 {
		t.Fatalf("baseline facts should append, got %d", count)
	}
}

func TestRepoBaselineEmptyRepository(t *testing.T) {
	h := newHarness(t)
	svc := &fakeGitLab{defaultBr: "main"} // commits 为空 = 空仓库
	srv := httptest.NewServer(svc)
	defer srv.Close()
	old := scmHTTPClient
	scmHTTPClient = srv.Client()
	t.Cleanup(func() { scmHTTPClient = old })

	cred := h.addCredential(t, "gitlab", srv.URL, "glpat-test")
	proj := mustProjectWithRepo(t, h, cred)
	resp, body := h.do(t, http.MethodPost, "/api/projects/"+proj+"/repo/baseline", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty repo baseline: %d %v", resp.StatusCode, body)
	}
	base, _ := body["baseline"].(map[string]any)
	if base == nil || base["state"] != "empty" {
		t.Fatalf("empty repo must record state=empty: %v", body)
	}
	// 空仓库不写任何提交。
	if base["commit"] != nil && base["commit"] != "" {
		t.Fatalf("empty repo must not invent a commit: %v", base["commit"])
	}
}

func TestRepoBindingRequiresRepositoryEvidence(t *testing.T) {
	for _, provider := range []string{"github", "gitlab"} {
		for _, code := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusUnauthorized} {
			t.Run(fmt.Sprintf("%s/%d", provider, code), func(t *testing.T) {
				h := newHarness(t)
				repo := "group/inaccessible"
				metadataPath := "/repos/" + repo
				if provider == "gitlab" {
					metadataPath = "/api/v4/projects/group%2Finaccessible"
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.EscapedPath() != metadataPath {
						http.Error(w, "missing ref", http.StatusNotFound)
						return
					}
					http.Error(w, "repository unavailable", code)
				}))
				defer srv.Close()
				cred := h.addCredential(t, provider, srv.URL, "synthetic-token")
				_, project := h.do(t, http.MethodPost, "/api/projects", map[string]any{"name": "待绑定项目"}, RolePA)
				root := "/api/projects/" + project["id"].(string) + "/repo"
				binding := repoInput{Provider: provider, Repo: repo, Branch: "main", CredentialID: cred}
				resp, body := h.do(t, http.MethodPost, root, binding, RolePA)
				if resp.StatusCode != http.StatusBadGateway || !strings.Contains(fmt.Sprint(body["error"]), fmt.Sprintf("HTTP %d repository unavailable", code)) {
					t.Fatalf("bind = %d %v", resp.StatusCode, body)
				}
				if _, got := h.do(t, http.MethodGet, root, nil, RolePA); got["repo"] != nil {
					t.Fatalf("failed bind changed the project: %v", got)
				}
				resp, body = h.do(t, http.MethodPost, "/api/projects", map[string]any{"name": "新建时绑定", "repo": binding}, RolePA)
				if resp.StatusCode != http.StatusBadGateway || !strings.Contains(fmt.Sprint(body["error"]), fmt.Sprintf("HTTP %d repository unavailable", code)) {
					t.Fatalf("create with repo = %d %v", resp.StatusCode, body)
				}
				facts, err := h.st.Load(t.Context(), projectsLog)
				if err != nil {
					t.Fatal(err)
				}
				for _, fact := range facts {
					if fact.Type == store.FactProjectRepoBound || fact.Type == store.FactRepoBaseline ||
						fact.Type == store.FactProjectCreated && strings.Contains(string(fact.Payload), "新建时绑定") {
						t.Fatalf("unexpected fact after refused binding: %s %s", fact.Type, fact.Payload)
					}
				}
			})
		}
	}
}

func TestRepoBaselineReadbackChecksCurrentEvidence(t *testing.T) {
	for _, provider := range []string{"github", "gitlab"} {
		t.Run(provider, func(t *testing.T) {
			h := newHarness(t)
			var mode atomic.Int32
			var metadata, branch, branches, tree string
			if provider == "github" {
				metadata = "/repos/group/repo"
				branches = metadata + "/branches"
				branch = metadata + "/git/ref/heads/main"
				tree = metadata + "/git/trees/head1"
			} else {
				metadata = "/api/v4/projects/group%2Frepo"
				branches = metadata + "/repository/branches"
				branch = branches + "/main"
				tree = metadata + "/repository/tree"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stage := mode.Load()
				switch r.URL.EscapedPath() {
				case metadata:
					if stage == 1 {
						http.Error(w, "repository unavailable", http.StatusNotFound)
						return
					}
					_, _ = fmt.Fprintf(w, `{"default_branch":"main","empty_repo":%t}`, stage == 0)
				case branches:
					if stage == 0 {
						_, _ = w.Write([]byte(`[]`))
						return
					}
					_, _ = w.Write([]byte(`[{"name":"other"}]`))
				case branch:
					if stage != 2 {
						http.Error(w, "branch unavailable", http.StatusNotFound)
						return
					}
					if provider == "github" {
						_, _ = w.Write([]byte(`{"object":{"sha":"head1"}}`))
					} else {
						_, _ = w.Write([]byte(`{"commit":{"id":"head1"}}`))
					}
				case tree:
					if provider == "github" {
						_, _ = w.Write([]byte(`{"tree":[]}`))
					} else {
						_, _ = w.Write([]byte(`[]`))
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cred := h.addCredential(t, provider, srv.URL, "local-fixture")
			_, project := h.do(t, http.MethodPost, "/api/projects", map[string]any{"name": "仓库读回"}, RolePA)
			root := "/api/projects/" + project["id"].(string) + "/repo"
			binding := repoInput{Provider: provider, Repo: "group/repo", Branch: "main", CredentialID: cred}
			resp, body := h.do(t, http.MethodPost, root, binding, RolePA)
			if base, _ := body["repoBaseline"].(map[string]any); resp.StatusCode != http.StatusOK || base["state"] != "empty" {
				t.Fatalf("bind empty repo = %d %v", resp.StatusCode, body)
			}
			path := root + "/baseline"
			if _, got := h.do(t, http.MethodGet, path, nil, RolePA); got["behind"] != false {
				t.Fatalf("confirmed empty repo = %v", got)
			}
			mode.Store(1)
			if _, got := h.do(t, http.MethodGet, path, nil, RolePA); got["baseline"] != nil || got["behind"] != nil ||
				!strings.Contains(fmt.Sprint(got["checkedError"]), "HTTP 404 repository unavailable") {
				t.Fatalf("unverified empty baseline = %v", got)
			}
			mode.Store(2)
			if _, got := h.do(t, http.MethodGet, path, nil, RolePA); got["behind"] != true {
				t.Fatalf("first push = %v", got)
			}
			resp, body = h.do(t, http.MethodPost, path, nil, RolePA)
			if base, _ := body["baseline"].(map[string]any); resp.StatusCode != http.StatusOK || base["state"] != "read" || base["commit"] != "head1" {
				t.Fatalf("refresh after first push = %d %v", resp.StatusCode, body)
			}
			mode.Store(3)
			if _, got := h.do(t, http.MethodGet, path, nil, RolePA); got["behind"] != nil ||
				!strings.Contains(fmt.Sprint(got["checkedError"]), "HTTP 404 branch unavailable") {
				t.Fatalf("readback without branch = %v", got)
			}
			resp, body = h.do(t, http.MethodPost, path, nil, RolePA)
			if resp.StatusCode != http.StatusBadGateway || !strings.Contains(fmt.Sprint(body["error"]), "HTTP 404 branch unavailable") {
				t.Fatalf("refresh without branch = %d %v", resp.StatusCode, body)
			}
			facts, err := h.st.Load(t.Context(), projectsLog)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, fact := range facts {
				if fact.Type == store.FactRepoBaseline {
					count++
				}
			}
			if count != 2 {
				t.Fatalf("only verified reads should append baselines, got %d", count)
			}
		})
	}
}

func TestRepoBaselineTruncatedTreeIsNotClaimedComplete(t *testing.T) {
	h := newHarness(t)
	svc := &fakeGitLab{
		defaultBr: "main",
		commits:   []string{"head1"},
		// 四页，每页 100 条文件：超过 TreeFileLimit=2000 之前就应停下并标 truncated。
		treePages: func() [][](map[string]string) {
			var pages [][](map[string]string)
			for p := 0; p < 25; p++ {
				page := make([]map[string]string, 0, 100)
				for i := 0; i < 100; i++ {
					page = append(page, map[string]string{
						"path": fmt.Sprintf("f/%d-%d.go", p, i), "type": "blob",
					})
				}
				pages = append(pages, page)
			}
			return pages
		}(),
		nextPages: func() []string {
			var n []string
			for i := 0; i < 25; i++ {
				n = append(n, fmt.Sprint(i+2))
			}
			return n
		}(),
		// 提供一个测试文件，让「读到上限」也能看出是仓库规模问题而不是没识别出栈。
		files: map[string]string{"go.mod": "module demo\n"},
	}
	srv := httptest.NewServer(svc)
	defer srv.Close()
	old := scmHTTPClient
	scmHTTPClient = srv.Client()
	t.Cleanup(func() { scmHTTPClient = old })

	cred := h.addCredential(t, "gitlab", srv.URL, "glpat-test")
	svc.mu.Lock()
	svc.files["f/0-0.go"] = "package f\n"
	svc.mu.Unlock()
	proj := mustProjectWithRepo(t, h, cred)
	resp, body := h.do(t, http.MethodPost, "/api/projects/"+proj+"/repo/baseline", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("truncated baseline: %d %v", resp.StatusCode, body)
	}
	base, _ := body["baseline"].(map[string]any)
	tree, _ := base["tree"].(map[string]any)
	if tree == nil {
		t.Fatalf("tree missing: %v", base)
	}
	if trunc, _ := tree["truncated"].(bool); !trunc {
		t.Fatalf("tree hitting the limit must be marked truncated: %v", tree)
	}
	if files, _ := tree["files"].(float64); int(files) != 2000 {
		t.Fatalf("files should stop at the limit, got %v", tree["files"])
	}
}

// mustProjectWithRepo 建一个已绑定假仓库的项目，返回 id。
//
// 用带仓库的创建入口而不是「先建后绑」：两条入口都读一次现状，
// 这里验的是读取本身，选哪条入口不影响结论。
func mustProjectWithRepo(t *testing.T, h *harness, cred string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"name": "仓库项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/proj", "credentialId": cred},
	})
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	got := postTestProject(handler, RolePA, "proj-"+t.Name(), string(body))
	if got.Code != http.StatusCreated {
		t.Fatalf("create project with repo: %+v", got)
	}
	return got.ID
}

// 打 tag 之后自动开评审：成功带回 review；平台失败只写 reviewError，
// tag 仍然在 —— tag 是已发生的事实，评审失败不能把它撤掉。
func TestTagUnitOpensReviewWhenAutoPR(t *testing.T) {
	h := newHarness(t)
	var failCreate atomic.Bool
	var createCalls atomic.Int32
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/group%2Fproj/merge_requests" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/v4/projects/group%2Fproj/merge_requests" {
			if failCreate.Load() {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"No commits between main and i3/svc2/1.0.1"}`))
				return
			}
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"iid":17,"web_url":"https://gitlab.example.com/group/proj/-/merge_requests/17","state":"opened"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer repo.Close()

	old := scmHTTPClient
	scmHTTPClient = repo.Client()
	t.Cleanup(func() { scmHTTPClient = old })
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))

	ctx := t.Context()
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"svc", "svc2"} {
		if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
			"id": id, "name": "服务", "kind": "pbc", "proj": "p1",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/proj", "branch": "main", "autoPr": true, "credentialId": "gc1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, integrationsLog, store.FactGitCredentialAdded, "SA", map[string]any{
		"id": "gc1", "provider": "gitlab", "mask": "****",
	}); err != nil {
		t.Fatal(err)
	}
	credStore, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := credStore.Save(ctx, "gc1", "gitlab", repo.URL, "glpat"); err != nil {
		t.Fatal(err)
	}

	// 两条单元都用仓库里既有的「可打 tag」夹具：六类制品 accepted、提交带 digest、
	// 测试全过、验收清单全验。区别只在仓库侧开评审成功还是失败。
	seedTagCandidate(t, h, "svc")
	seedTagCandidate(t, h, "svc2")
	for _, id := range []string{"svc", "svc2"} {
		if _, err := h.st.Append(ctx, id, store.FactCheckDefined, "x-qa", map[string]any{
			"commit": "1.0.1",
			"items": []domain.Check{
				{ID: "AC-1", N: "健康检查可用", ST: domain.CheckPass, Commit: "1.0.1"},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	resp, body := h.do(t, http.MethodPost, "/api/units/svc/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("tag: %d %v", resp.StatusCode, body)
	}
	review, _ := body["review"].(map[string]any)
	if review == nil || review["number"] != "17" {
		t.Fatalf("auto review should be opened and returned: %v", body)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("review should be created once, got %d", createCalls.Load())
	}

	// 失败路径：仓库 422 时 tag 仍成功，失败原因带回，账本上多一条 review.failed。
	failCreate.Store(true)
	resp, body = h.do(t, http.MethodPost, "/api/units/svc2/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("tag must survive review failure: %d %v", resp.StatusCode, body)
	}
	if msg, _ := body["reviewError"].(string); msg == "" {
		t.Fatalf("failed review should be reported, not hidden: %v", body)
	}
	facts, _ := h.st.Load(ctx, "svc2")
	var tagged, failed bool
	for _, f := range facts {
		if f.Type == store.FactTagCreated {
			tagged = true
		}
		if f.Type == store.FactReviewFailed {
			failed = true
		}
	}
	if !tagged || !failed {
		t.Fatalf("tag and review failure must both stay on the ledger: tagged=%v failed=%v", tagged, failed)
	}
}

// issue 同步的三条判读：二次同步不重复建、关闭后来源标 closed 且交付历史不动、
// 与 i3 内手工建的工作项共存。断言落在账本事实与响应计数上，不看 DOM。
func TestIssueSyncIdempotentClosedAndCoexistsWithManualItems(t *testing.T) {
	h := newHarness(t)
	svc := &fakeGitLab{
		defaultBr: "main",
		commits:   []string{"head1"},
		issues: []map[string]any{
			{"iid": 12, "title": "重复提交不重复入账", "state": "opened",
				"updated_at": "2026-12-06T10:00:00Z", "labels": []string{"bug"},
				"web_url": "https://gitlab.example.com/group/proj/-/issues/12"},
			{"iid": 13, "title": "导出账单", "state": "opened",
				"updated_at": "2026-12-06T11:00:00Z", "labels": []string{"feature"},
				"web_url": "https://gitlab.example.com/group/proj/-/issues/13"},
		},
	}
	srv := httptest.NewServer(svc)
	defer srv.Close()
	old := scmHTTPClient
	scmHTTPClient = srv.Client()
	t.Cleanup(func() { scmHTTPClient = old })

	ctx := t.Context()
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费", "kind": "pbc", "proj": "p1",
	}); err != nil {
		t.Fatal(err)
	}
	cred := h.addCredential(t, "gitlab", srv.URL, "glpat-test")
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/proj", "credentialId": cred},
	}); err != nil {
		t.Fatal(err)
	}
	// 一条 i3 内手工创建的工作项：同步之后两类要共存，各自标明来源。
	if _, err := h.st.Append(ctx, "fee", store.FactItemCreated, "BA", map[string]any{
		"id": "US-01", "t": "手工提的需求", "kind": "Story", "pbc": "fee", "type": "feature",
		"env": "test", "run": "idea",
	}); err != nil {
		t.Fatal(err)
	}

	sync := func() map[string]any {
		t.Helper()
		resp, body := h.do(t, http.MethodPost, "/api/projects/p1/issues/sync", map[string]any{"unit": "fee"}, RoleBA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("sync: %d %v", resp.StatusCode, body)
		}
		return body
	}
	resp := sync()
	if resp["created"] != float64(2) || resp["unchanged"] != float64(0) {
		t.Fatalf("first sync should create two items: %v", resp)
	}
	// 类型：标了 bug 的是缺陷，其余默认功能，并如实标出来源规则。
	items, _ := resp["items"].([]any)
	byNumber := map[string]map[string]any{}
	for _, raw := range items {
		it := raw.(map[string]any)
		byNumber[fmt.Sprint(it["number"])] = it
	}
	if byNumber["12"]["type"] != "defect" || byNumber["13"]["type"] != "feature" {
		t.Fatalf("issue types: %v", byNumber)
	}
	if byNumber["13"]["typeFrom"] != "default" && byNumber["13"]["typeFrom"] != "label" {
		t.Fatalf("typeFrom should say how it was decided: %v", byNumber["13"])
	}

	// 二次同步：内容未变，不新建也不写事实。
	before, _ := h.st.Load(ctx, "fee")
	resp = sync()
	if resp["created"] != float64(0) || resp["unchanged"] != float64(2) {
		t.Fatalf("second sync must be a no-op: %v", resp)
	}
	after, _ := h.st.Load(ctx, "fee")
	if len(after) != len(before) {
		t.Fatalf("unchanged sync should not append facts: %d → %d", len(before), len(after))
	}

	// 关闭一条 issue 并改一个工作项的交付状态，再同步：
	// 来源标 closed，交付状态不被抹掉（FR-009）。
	svc.mu.Lock()
	svc.issues[0]["state"] = "closed"
	svc.issues[0]["updated_at"] = "2026-12-07T09:00:00Z"
	svc.mu.Unlock()
	if _, err := h.st.Append(ctx, "fee", store.FactItemPublished, "x", map[string]any{"id": "US-02"}); err != nil {
		t.Fatal(err)
	}
	resp = sync()
	if resp["updated"] != float64(1) {
		t.Fatalf("closing an issue should update its item: %v", resp)
	}
	v, err := store.Project("fee", mustRepoFacts(t, h.st, "fee"))
	if err != nil {
		t.Fatal(err)
	}
	var issueItem *store.Item
	for _, it := range v.Items {
		if it.Source != nil && it.Source.Number == "12" {
			issueItem = it
		}
	}
	if issueItem == nil {
		t.Fatal("issue item missing")
	}
	if issueItem.Source.State != "closed" {
		t.Fatalf("source should be marked closed: %+v", issueItem.Source)
	}
	if issueItem.Run != "published" {
		t.Fatalf("delivery history must survive an issue closing: %+v", issueItem)
	}
	// 手工工作项还在，且没有来源。
	if v.Items["US-01"] == nil || v.Items["US-01"].Source != nil {
		t.Fatalf("manual item should coexist without a source: %+v", v.Items["US-01"])
	}
}

func mustRepoFacts(t *testing.T, st *store.Store, pbc string) []store.Fact {
	t.Helper()
	facts, err := st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// 隔离实例（LEDGER_PREFIX 非空）里单元登记在共享账本（units 日志不带前缀）上。
// 打 tag 后的自动评审要按「单元 → 项目」反查仓库绑定，读本实例账本只会读到空单元表，
// 于是评审整段被静默跳过、响应里连 reviewError 都没有——页面显示「已打 tag」，
// 仓库里却没有 PR/MR。这条用例钉住该口径：s.Log 带前缀时也必须找到绑定。
func TestTagUnitOpensReviewInIsolatedLedger(t *testing.T) {
	h := newHarness(t)
	// 换成隔离账本：本实例账本带前缀，单元登记仍在共享账本上。
	h.st = store.New(dapr.New(h.ds.URL), "fake", "iso/")
	h.st.Notify = h.bff.NotifyChange
	h.bff.Log = h.st
	var createCalls atomic.Int32
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/group%2Fproj/merge_requests" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/v4/projects/group%2Fproj/merge_requests" {
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"iid":8,"web_url":"https://gitlab.example.com/group/proj/-/merge_requests/8","state":"opened"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer repo.Close()
	oldClient := scmHTTPClient
	scmHTTPClient = repo.Client()
	t.Cleanup(func() { scmHTTPClient = oldClient })
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))

	ctx := t.Context()
	// units 登记走共享账本（不带前缀）——与 createUnit 的写入路径一致。
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	shared := store.New(dapr.New(h.ds.URL), "fake")
	if _, err := shared.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "iso", "name": "隔离单元", "kind": "pbc", "proj": "p1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/proj", "branch": "main", "autoPr": true, "credentialId": "gc1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, integrationsLog, store.FactGitCredentialAdded, "SA", map[string]any{
		"id": "gc1", "provider": "gitlab", "mask": "****",
	}); err != nil {
		t.Fatal(err)
	}
	credStore, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := credStore.Save(ctx, "gc1", "gitlab", repo.URL, "glpat"); err != nil {
		t.Fatal(err)
	}
	seedTagCandidate(t, h, "iso")
	if _, err := h.st.Append(ctx, "iso", store.FactCheckDefined, "x-qa", map[string]any{
		"commit": "1.0.1",
		"items": []domain.Check{
			{ID: "AC-1", N: "健康检查可用", ST: domain.CheckPass, Commit: "1.0.1"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	resp, body := h.do(t, http.MethodPost, "/api/units/iso/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("tag: %d %v", resp.StatusCode, body)
	}
	if review, _ := body["review"].(map[string]any); review == nil || review["number"] != "8" {
		t.Fatalf("隔离账本里也要开评审并把编号带回：%v", body)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("评审应只开一次，实际 %d", createCalls.Load())
	}
}
