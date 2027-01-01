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
	"time"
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

func TestCommitGitLabReplaceAllDeletesStaleFilesOnly(t *testing.T) {
	type commitAction struct {
		Action   string `json:"action"`
		FilePath string `json:"file_path"`
	}
	var gotActions []commitAction

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/repository/tree"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"path": "README.md", "type": "blob"},
				{"path": "README.scaffold.md", "type": "blob"},
				{"path": "go.mod", "type": "blob"},
				{"path": "main.go", "type": "blob"},
				{"path": "main_test.go", "type": "blob"},
				{"path": ".gitlab-ci.yml", "type": "blob"},
			})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/repository/commits"):
			var req struct {
				Actions []commitAction `json:"actions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			gotActions = req.Actions
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "sha-clean-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1) ReplaceAll=true：应删除已不在本次 Files 里的旧 Go 脚手架文件，但保留 .gitlab-ci.yml
	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref: Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/demo", Token: "tok"},
		Branch: "main",
		Message: "清理历史残留脚手架文件",
		Files: map[string]string{
			"README.md":       "# Java + Vue 3",
			"backend/pom.xml": "<project/>",
		},
		ReplaceAll: true,
	})
	if err != nil || sha != "sha-clean-1" {
		t.Fatalf("ReplaceAll commit failed: sha=%q err=%v", sha, err)
	}
	byPath := map[string]string{}
	for _, a := range gotActions {
		byPath[a.FilePath] = a.Action
	}
	for _, stale := range []string{"README.scaffold.md", "go.mod", "main.go", "main_test.go"} {
		if byPath[stale] != "delete" {
			t.Fatalf("残留文件 %s 应产生 delete 动作，实际 %q（全部：%v）", stale, byPath[stale], byPath)
		}
	}
	if byPath["README.md"] != "update" || byPath["backend/pom.xml"] != "create" {
		t.Fatalf("正常文件应为 update/create，实际：%v", byPath)
	}
	if _, touched := byPath[".gitlab-ci.yml"]; touched {
		t.Fatalf(".gitlab-ci.yml 应受保护不被误删，实际：%v", byPath)
	}

	// 2) ReplaceAll=false（默认）：绝不删除远端已有文件
	gotActions = nil
	if _, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:     Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/demo", Token: "tok"},
		Branch:  "main",
		Message: "普通增量提交",
		Files:   map[string]string{"README.md": "# only update"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, a := range gotActions {
		if a.Action == "delete" {
			t.Fatalf("ReplaceAll=false 不应触发 delete 动作：%v", gotActions)
		}
	}
}

func TestDeleteGitLabProjectScenarios(t *testing.T) {
	oldBackoffs := gitlabDeletePollBackoffs
	gitlabDeletePollBackoffs = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { gitlabDeletePollBackoffs = oldBackoffs }()

	t.Run("404幂等成功", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		cfg := &DefaultGitLab{BaseURL: srv.URL, Group: "i3-products", Token: "tok"}
		res, err := DeleteGitLabProject(t.Context(), srv.Client(), cfg, "i3-products/pbc-gone")
		if err != nil {
			t.Fatalf("404 应幂等成功，got err: %v", err)
		}
		if !res.Deleted || !res.AlreadyGone || !res.PermanentlyRemoved {
			t.Fatalf("unexpected 404 result: %+v", res)
		}
	})

	t.Run("无延迟删除立即消失", func(t *testing.T) {
		var mu sync.Mutex
		deleted := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodGet && (r.URL.EscapedPath() == "/api/v4/projects/i3-products%2Fpbc-fast" || r.URL.Path == "/api/v4/projects/42"):
				if deleted {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(`{"id":42,"path_with_namespace":"i3-products/pbc-fast"}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v4/projects/42":
				deleted = true
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"message":"202 Accepted"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		cfg := &DefaultGitLab{BaseURL: srv.URL, Group: "i3-products", Token: "tok"}
		res, err := DeleteGitLabProject(t.Context(), srv.Client(), cfg, "i3-products/pbc-fast")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.Deleted || !res.PermanentlyRemoved || res.AlreadyGone || res.ScheduledForDeletion || res.ProjectID != 42 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("延迟删除改名后二次permanently_remove成功", func(t *testing.T) {
		var mu sync.Mutex
		stage := 0 // 0=active, 1=marked_for_deletion_renamed, 2=purged
		var gotPermQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/i3-products%2Fpbc-delay":
				if stage == 0 {
					_, _ = w.Write([]byte(`{"id":77,"path_with_namespace":"i3-products/pbc-delay"}`))
					return
				}
				w.WriteHeader(http.StatusNotFound)
			case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/77":
				if stage == 1 {
					_, _ = w.Write([]byte(`{"id":77,"path_with_namespace":"i3-products/pbc-delay-deleted-77","marked_for_deletion_on":"2027-01-02"}`))
					return
				}
				w.WriteHeader(http.StatusNotFound)
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v4/projects/77":
				if r.URL.Query().Get("permanently_remove") == "true" {
					gotPermQuery = r.URL.Query().Get("full_path")
					stage = 2
					w.WriteHeader(http.StatusAccepted)
					return
				}
				stage = 1
				w.WriteHeader(http.StatusAccepted)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		cfg := &DefaultGitLab{BaseURL: srv.URL, Group: "i3-products", Token: "tok"}
		res, err := DeleteGitLabProject(t.Context(), srv.Client(), cfg, "i3-products/pbc-delay")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.Deleted || !res.PermanentlyRemoved || res.ScheduledForDeletion {
			t.Fatalf("expected permanently removed, got %+v", res)
		}
		if gotPermQuery != "i3-products/pbc-delay-deleted-77" {
			t.Fatalf("二次永久清除必须使用改名后的 full_path，got %q", gotPermQuery)
		}
	})

	t.Run("二次永久清除被实例策略禁止返回ScheduledForDeletion", func(t *testing.T) {
		var mu sync.Mutex
		marked := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodGet && (r.URL.EscapedPath() == "/api/v4/projects/i3-products%2Fpbc-policy" || r.URL.Path == "/api/v4/projects/88"):
				if !marked {
					_, _ = w.Write([]byte(`{"id":88,"path_with_namespace":"i3-products/pbc-policy"}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":88,"path_with_namespace":"i3-products/pbc-policy-deleted-88","marked_for_deletion_at":"2027-01-02T00:00:00Z"}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v4/projects/88":
				if r.URL.Query().Get("permanently_remove") == "true" {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"message":"immediate deletion is disabled"}`))
					return
				}
				marked = true
				w.WriteHeader(http.StatusAccepted)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		cfg := &DefaultGitLab{BaseURL: srv.URL, Group: "i3-products", Token: "tok"}
		res, err := DeleteGitLabProject(t.Context(), srv.Client(), cfg, "i3-products/pbc-policy")
		if err != nil {
			t.Fatalf("政策禁止立即清除时应如实返回 ScheduledForDeletion 而非报错，got err: %v", err)
		}
		if !res.Deleted || res.PermanentlyRemoved || !res.ScheduledForDeletion || !strings.Contains(res.Detail, "immediate deletion is disabled") {
			t.Fatalf("unexpected scheduled result: %+v", res)
		}
	})

	t.Run("403权限不足返回明确错误提示Token", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"id":91,"path_with_namespace":"i3-products/pbc-noauth"}`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"403 Forbidden"}`))
		}))
		defer srv.Close()
		cfg := &DefaultGitLab{BaseURL: srv.URL, Group: "i3-products", Token: "tok"}
		_, err := DeleteGitLabProject(t.Context(), srv.Client(), cfg, "i3-products/pbc-noauth")
		if err == nil || !strings.Contains(err.Error(), "I3_DEFAULT_GITLAB_TOKEN") {
			t.Fatalf("403 必须返回带 I3_DEFAULT_GITLAB_TOKEN 提示的权限错误，got: %v", err)
		}
	})

	t.Run("越界非托管群组路径硬拦截", func(t *testing.T) {
		cfg := &DefaultGitLab{BaseURL: "http://127.0.0.1:8929", Group: "i3-products", Token: "tok"}
		_, err := DeleteGitLabProject(t.Context(), http.DefaultClient, cfg, "other-group/prod-service")
		if err == nil || !strings.Contains(err.Error(), "安全拦截") {
			t.Fatalf("非托管群组路径必须硬拦截，got: %v", err)
		}
	})
}
