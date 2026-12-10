package scm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCommitGitLabSelectsCreateOrUpdateActions(t *testing.T) {
	var (
		gotActions     map[string]string
		gotStartBranch string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/i3-products%2Fdemo/repository/tree":
			if r.URL.Query().Get("ref") == "main" {
				_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"},{"path":"docs/prd.md","type":"blob"}]`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/v4/projects/i3-products%2Fdemo/repository/commits":
			var body struct {
				StartBranch string `json:"start_branch"`
				Actions     []struct {
					Action string `json:"action"`
					Path   string `json:"file_path"`
				} `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotStartBranch = body.StartBranch
			gotActions = map[string]string{}
			for _, a := range body.Actions {
				gotActions[a.Path] = a.Action
			}
			_, _ = w.Write([]byte(`{"id":"sha-new-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:      Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/demo", Token: "tok"},
		Branch:   "main",
		ForkFrom: "main", // 分支已存在时不得再传 start_branch
		Message:  "同步工程与源码",
		Files: map[string]string{
			"README.md":       "updated readme",
			"docs/prd.md":     "updated prd",
			"backend/pom.xml": "<project/>",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "sha-new-1" {
		t.Fatalf("sha = %q, want sha-new-1", sha)
	}
	if gotStartBranch != "" {
		t.Fatalf("existing branch must not send start_branch, got %q", gotStartBranch)
	}
	if gotActions["README.md"] != "update" || gotActions["docs/prd.md"] != "update" || gotActions["backend/pom.xml"] != "create" {
		t.Fatalf("unexpected actions: %+v", gotActions)
	}
}

func TestEnsureGitLabProjectCreatesUnderGroupAndIsIdempotent(t *testing.T) {
	var (
		mu      sync.Mutex
		created bool
		gotBody map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("PRIVATE-TOKEN") != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/i3-products%2Fpbc-demo":
			if !created {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":99,"name":"智慧监管平台 - pbc-demo","path":"pbc-demo","path_with_namespace":"i3-products/pbc-demo","web_url":"http://gitlab/i3-products/pbc-demo","default_branch":"main"}`))
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/groups/i3-products":
			_, _ = w.Write([]byte(`{"id":7,"full_path":"i3-products"}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/v4/projects":
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			created = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":99,"name":"智慧监管平台 - pbc-demo","path":"pbc-demo","path_with_namespace":"i3-products/pbc-demo","web_url":"http://gitlab/i3-products/pbc-demo","default_branch":"main"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	req := GitLabProjectRequest{
		BaseURL:       srv.URL,
		Token:         "tok",
		GroupPath:     "i3-products",
		Slug:          GitLabRepoSlug("pbc-demo"),
		Name:          GitLabProjectDisplayName("智慧监管平台 / 核心", "pbc-demo"),
		Description:   "unit repo",
		Visibility:    "private",
		DefaultBranch: "main",
	}
	first, err := EnsureGitLabProject(t.Context(), srv.Client(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created || first.PathWithNamespace != "i3-products/pbc-demo" || first.DefaultBranch != "main" {
		t.Fatalf("unexpected first create result: %+v", first)
	}
	if first.WebURL != srv.URL+"/i3-products/pbc-demo" {
		t.Fatalf("WebURL must use reachable BaseURL, got %q", first.WebURL)
	}
	if gotBody["namespace_id"] != float64(7) || gotBody["initialize_with_readme"] != true {
		t.Fatalf("unexpected create payload: %+v", gotBody)
	}
	if strings.Contains(req.Name, "/") {
		t.Fatalf("sanitized GitLab display name should not contain slash: %q", req.Name)
	}

	second, err := EnsureGitLabProject(t.Context(), srv.Client(), req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Created || second.PathWithNamespace != "i3-products/pbc-demo" {
		t.Fatalf("second call should reuse existing repo: %+v", second)
	}
}

func TestLoadDefaultGitLabFromEnv(t *testing.T) {
	t.Setenv("I3_DEFAULT_GITLAB_URL", "")
	t.Setenv("I3_DEFAULT_GITLAB_GROUP", "")
	t.Setenv("I3_DEFAULT_GITLAB_TOKEN", "")
	t.Setenv("I3_DEFAULT_GITLAB_TOKEN_FILE", "")
	if cfg, err := LoadDefaultGitLabFromEnv(); err != nil || cfg != nil {
		t.Fatalf("unset env should return nil, nil; got %+v %v", cfg, err)
	}

	tokFile := filepath.Join(t.TempDir(), "gitlab.token")
	if err := os.WriteFile(tokFile, []byte("glpat-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_DEFAULT_GITLAB_URL", "http://49.233.223.86:8929/")
	t.Setenv("I3_DEFAULT_GITLAB_GROUP", "/i3-products/")
	t.Setenv("I3_DEFAULT_GITLAB_TOKEN_FILE", tokFile)
	cfg, err := LoadDefaultGitLabFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.BaseURL != "http://49.233.223.86:8929" || cfg.Group != "i3-products" || cfg.Token != "glpat-test-token" || cfg.Branch != "main" || cfg.Visibility != "private" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}
