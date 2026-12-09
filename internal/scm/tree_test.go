package scm

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// 树的读取有两条容易出错的边界，各一条用例：
//   - GitHub 的树可能被平台截断（truncated=true），不得声称读全；
//   - GitLab 的下一页在响应头 X-Next-Page 里，不读头就只能读到第一页。
//
// BranchHeadAt 保留分支 404 的旧约定。仓库绑定用独立的证据判定。

func base64Body(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestTreeGitHubRecursiveAndTruncated(t *testing.T) {
	entries := 4500
	var body strings.Builder
	body.WriteString(`{"truncated":true,"tree":[`)
	for i := 0; i < entries; i++ {
		if i > 0 {
			body.WriteString(",")
		}
		// 一半是目录、一半是文件，且都在两个顶层目录下。
		if i%2 == 0 {
			body.WriteString(`{"path":"internal/pkg` + strings.Repeat("x", i%3) + `","type":"tree"}`)
			continue
		}
		body.WriteString(`{"path":"internal/file` + strconv.Itoa(i) + `.go","type":"blob"}`)
	}
	body.WriteString(`]}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r/git/trees/main" && r.URL.Query().Get("recursive") == "1" {
			_, _ = w.Write([]byte(body.String()))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	tr, err := Tree(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}, "main")
	if err != nil {
		t.Fatal(err)
	}
	// 平台自己说截断了，就必须如实标出来，哪怕条目还没到我们的上限。
	if !tr.Truncated {
		t.Fatal("platform truncated=true must be reported")
	}
	if tr.Files != TreeFileLimit {
		t.Fatalf("entry count should stop at the limit, got %d", tr.Files)
	}
	if len(tr.Sample) != 20 {
		t.Fatalf("sample size: %d", len(tr.Sample))
	}
	if len(tr.Dirs) != 1 || tr.Dirs[0] != "internal/" {
		t.Fatalf("top dirs should be collapsed to the first segment: %v", tr.Dirs)
	}
}

func TestTreeGitLabFollowsNextPageHeader(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/group%2Fdemo/repository/tree" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		switch page {
		case "1":
			w.Header().Set("X-Next-Page", "2")
			_, _ = w.Write([]byte(`[{"path":"cmd","type":"tree"},{"path":"go.mod","type":"blob"}]`))
		case "2":
			// 最后一页：没有 X-Next-Page 头。
			_, _ = w.Write([]byte(`[{"path":"web","type":"tree"},{"path":"cmd/main.go","type":"blob"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tr, err := Tree(t.Context(), srv.Client(), Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "t"}, "main")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pages, ",") != "1,2" {
		t.Fatalf("pagination: %v", pages)
	}
	if tr.Truncated {
		t.Fatal("two small pages are not truncated")
	}
	// cmd/main.go 是二级路径，不能把它的父目录再记一次顶层目录。
	if strings.Join(tr.Dirs, ",") != "cmd/,web/" {
		t.Fatalf("dirs: %v", tr.Dirs)
	}
	if len(tr.Paths) != 2 {
		t.Fatalf("paths: %v", tr.Paths)
	}
}

// 空仓库：GitHub 的 ref 404、GitLab 的 commits 404（实测是 404 而不是空数组）。
func TestBranchHeadEmptyRepositoryIsNotAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	for _, ref := range []Ref{
		{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"},
		{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"},
	} {
		h, err := BranchHeadAt(t.Context(), srv.Client(), ref, "main")
		if err != nil {
			t.Fatalf("%s: empty repo must not error: %v", ref.Provider, err)
		}
		if !h.Empty {
			t.Fatalf("%s: should report empty", ref.Provider)
		}
	}
}

func TestBranchHeadReadsCommit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/git/ref/heads/"):
			_, _ = w.Write([]byte(`{"object":{"sha":"abc123"}}`))
		case strings.HasPrefix(r.URL.EscapedPath(), "/api/v4/projects/g%2Fd/repository/commits"):
			_, _ = w.Write([]byte(`[{"id":"def456"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gh, err := BranchHeadAt(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}, "main")
	if err != nil || gh.Commit != "abc123" || gh.Empty {
		t.Fatalf("github head: %+v %v", gh, err)
	}
	gl, err := BranchHeadAt(t.Context(), srv.Client(), Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"}, "main")
	if err != nil || gl.Commit != "def456" || gl.Empty {
		t.Fatalf("gitlab head: %+v %v", gl, err)
	}
}

func TestRepositoryBranchHead(t *testing.T) {
	for _, provider := range []string{"github", "gitlab"} {
		t.Run(provider, func(t *testing.T) {
			metadataURL := "/repos/group/repo"
			branchURL := metadataURL + "/git/ref/heads/"
			branchesURL := metadataURL + "/branches"
			headBody := `{"object":{"sha":"head1"}}`
			if provider == "gitlab" {
				metadataURL = "/api/v4/projects/group%2Frepo"
				branchesURL = metadataURL + "/repository/branches"
				branchURL = branchesURL + "/"
				headBody = `{"commit":{"id":"head1"}}`
			}
			const metadata = `{"default_branch":"develop"}`
			const empty = `{"default_branch":null,"empty_repo":true}`
			cases := []struct {
				name, branch, resolved     string
				metadata, branchBody, list string
				branchStatus, listStatus   int
				want                       BranchHead
				wantError                  string
			}{
				{name: "default", resolved: "develop", metadata: metadata, branchStatus: 200, branchBody: headBody, want: BranchHead{Commit: "head1"}},
				{name: "explicit", branch: "feature/sub", resolved: "feature/sub", metadata: metadata, branchStatus: 200, branchBody: headBody, want: BranchHead{Commit: "head1"}},
				{name: "missing explicit", branch: "typo", resolved: "typo", metadata: metadata, branchStatus: 404, listStatus: 200, list: `[{"name":"develop"}]`, wantError: "HTTP 404"},
				{name: "empty explicit", branch: "main", resolved: "main", metadata: empty, branchStatus: 404, listStatus: 200, list: `[]`, want: BranchHead{Empty: true}},
				{name: "empty without default", metadata: empty, listStatus: 200, list: `[]`, want: BranchHead{Empty: true}},
				{name: "code hidden", branch: "main", resolved: "main", metadata: empty, branchStatus: 404, listStatus: 404, wantError: "核实仓库是否为空"},
				{name: "code forbidden", branch: "main", resolved: "main", metadata: empty, branchStatus: 403, branchBody: "HTTP 404", wantError: "HTTP 403"},
				{name: "missing commit", resolved: "develop", metadata: metadata, branchStatus: 200, branchBody: `{}`, wantError: "缺少提交"},
				{name: "missing branch list", metadata: empty, listStatus: 200, list: `null`, wantError: "缺少仓库分支列表"},
			}
			if provider == "github" {
				cases[3].name = "empty explicit with conflict"
				cases[3].branchStatus = http.StatusConflict
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						switch r.URL.EscapedPath() {
						case metadataURL:
							_, _ = w.Write([]byte(tc.metadata))
						case branchURL + url.PathEscape(tc.resolved):
							if tc.branchStatus == 0 {
								t.Error("unexpected branch lookup")
								http.NotFound(w, r)
								return
							}
							w.WriteHeader(tc.branchStatus)
							_, _ = w.Write([]byte(tc.branchBody))
						case branchesURL:
							if tc.listStatus == 0 || r.URL.RawQuery != "per_page=1" {
								t.Errorf("unexpected list query %s", r.URL.RawQuery)
								http.NotFound(w, r)
								return
							}
							w.WriteHeader(tc.listStatus)
							_, _ = w.Write([]byte(tc.list))
						default:
							t.Errorf("unexpected path %s", r.URL.EscapedPath())
							http.NotFound(w, r)
						}
					}))
					defer srv.Close()
					ref := Ref{Provider: provider, BaseURL: srv.URL, Repo: "group/repo", Token: "local-fixture"}
					branch, head, err := RepositoryBranchHead(t.Context(), srv.Client(), ref, tc.branch)
					if branch != tc.resolved || head != tc.want || (err == nil) != (tc.wantError == "") ||
						(err != nil && !strings.Contains(err.Error(), tc.wantError)) {
						t.Fatalf("head = %q %+v, error = %v", branch, head, err)
					}
				})
			}
		})
	}
}

// GitHub 的 contents 接口把 base64 按 60 字符折行；不去换行就解不出来。
func TestFileGitHubDecodesFoldedBase64(t *testing.T) {
	content := "module github.com/x/y\n\ngo 1.22\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/repos/o/r/contents/go.mod") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// 每 10 个字符插一个换行，模拟平台的折行。
		var b strings.Builder
		for i := 0; i < len(base64Body(content)); i += 10 {
			end := i + 10
			if end > len(base64Body(content)) {
				end = len(base64Body(content))
			}
			b.WriteString(base64Body(content)[i:end])
			b.WriteString("\\n")
		}
		_, _ = w.Write([]byte(`{"encoding":"base64","content":"` + b.String() + `"}`))
	}))
	defer srv.Close()

	raw, err := File(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}, "abc", "go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != content {
		t.Fatalf("decoded content mismatch: %q", raw)
	}
}

func TestFileGitLabReadsRawBytes(t *testing.T) {
	content := "{\"name\":\"demo\"}\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/g%2Fd/repository/files/package.json/raw" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(content))
	}))
	defer srv.Close()

	raw, err := File(t.Context(), srv.Client(), Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"}, "main", "package.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != content {
		t.Fatalf("raw mismatch: %q", raw)
	}
}
