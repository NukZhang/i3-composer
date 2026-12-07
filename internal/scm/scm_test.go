package scm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestGitLabCommitSendsSingleCommitWithActions(t *testing.T) {
	var paths []string
	var branch, message string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.EscapedPath() != "/api/v4/projects/group%2Fdemo/repository/commits" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("PRIVATE-TOKEN") != "glpat" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Branch  string `json:"branch"`
			Message string `json:"commit_message"`
			Actions []struct {
				Path string `json:"file_path"`
			} `json:"actions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		branch, message = body.Branch, body.Message
		for _, a := range body.Actions {
			paths = append(paths, a.Path)
		}
		_, _ = w.Write([]byte(`{"id":"abcdef123456"}`))
	}))
	defer srv.Close()

	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:     Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "glpat"},
		Branch:  "feature/x",
		Message: "提交生成代码",
		Files:   map[string]string{"b.go": "package b", "a.go": "package a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "abcdef123456" || branch != "feature/x" || message != "提交生成代码" {
		t.Fatalf("sha=%q branch=%q msg=%q", sha, branch, message)
	}
	if strings.Join(paths, ",") != "a.go,b.go" {
		t.Fatalf("actions should be sorted: %v", paths)
	}
}

func TestGitHubCommitCreatesBlobsTreeCommitAndMovesBranch(t *testing.T) {
	var mu sync.Mutex
	var moved string
	var blobCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer ghp" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/repos/o/r/git/ref/heads/main":
			_, _ = w.Write([]byte(`{"object":{"sha":"commit0"}}`))
		case r.Method == http.MethodGet && path == "/repos/o/r/git/commits/commit0":
			_, _ = w.Write([]byte(`{"tree":{"sha":"tree0"}}`))
		case r.Method == http.MethodPost && path == "/repos/o/r/git/blobs":
			blobCount++
			_, _ = w.Write([]byte(`{"sha":"blob` + string(rune('0'+blobCount)) + `"}`))
		case r.Method == http.MethodPost && path == "/repos/o/r/git/trees":
			_, _ = w.Write([]byte(`{"sha":"tree1"}`))
		case r.Method == http.MethodPost && path == "/repos/o/r/git/commits":
			_, _ = w.Write([]byte(`{"sha":"commit1"}`))
		case r.Method == http.MethodPatch && path == "/repos/o/r/git/refs/heads/main":
			var body struct {
				SHA string `json:"sha"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			moved = body.SHA
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:     Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "ghp"},
		Branch:  "main",
		Message: "提交生成代码",
		Files:   map[string]string{"main.go": "package main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "commit1" || moved != "commit1" || blobCount != 1 {
		t.Fatalf("sha=%q moved=%q blobs=%d", sha, moved, blobCount)
	}
}

func TestTestRepoReportsAccessErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r" && r.Header.Get("Authorization") == "Bearer ok" {
			_, _ = w.Write([]byte(`{"full_name":"o/r"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	if err := TestRepo(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "ok"}); err != nil {
		t.Fatalf("ok repo: %v", err)
	}
	if err := TestRepo(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "bad"}); err == nil {
		t.Fatal("bad token should fail")
	}
}

func TestIssuesGitHubFiltersPullRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/o/r/issues" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// GitHub 共用 Issue 编号和列表，PR 通过 pull_request 字段识别。
		_, _ = io.WriteString(w, `[
			{"number":7,"title":"需求一","state":"open"},
			{"number":8,"title":"交付评审","state":"open","pull_request":{"url":"https://api.github.com/repos/o/r/pulls/8"}},
			{"number":9,"title":"需求二","state":"closed"}
		]`)
	}))
	defer srv.Close()

	ref := Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}
	list, err := Issues(t.Context(), srv.Client(), ref, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Issues) != 2 || list.Issues[0].Number != "7" || list.Issues[1].Number != "9" {
		t.Fatalf("want issues #7 and #9 only, got %+v", list.Issues)
	}
}

func TestIssuesGitLabReadsRequestedPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/api/v4/projects/group%2Fdemo/issues" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.URL.Query().Get("page") {
		case "1":
			w.Header().Set("X-Next-Page", "2")
			_, _ = io.WriteString(w, `[{"id":1001,"iid":11,"title":"第一页","state":"opened"}]`)
		case "2":
			_, _ = io.WriteString(w, `[{"id":1002,"iid":12,"title":"第二页","state":"closed"}]`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	ref := Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "t"}
	// Issues 每次只读一页，由调用方根据 More 决定是否继续。
	for _, tc := range []struct {
		page   int
		number string
		more   bool
	}{
		{page: 1, number: "11", more: true},
		{page: 2, number: "12", more: false},
	} {
		list, err := Issues(t.Context(), srv.Client(), ref, tc.page)
		if err != nil {
			t.Fatalf("page %d: %v", tc.page, err)
		}
		if list.More != tc.more || len(list.Issues) != 1 || list.Issues[0].Number != tc.number {
			t.Fatalf("page %d: want issue #%s and More=%t, got %+v", tc.page, tc.number, tc.more, list)
		}
	}
}

func TestIssueTypeUsesLabelsCaseInsensitivelyAndDefaultsToFeature(t *testing.T) {
	for _, tc := range []struct {
		name     string
		labels   []string
		wantType string
		wantFrom string
	}{
		{name: "bug", labels: []string{"BuG"}, wantType: "defect", wantFrom: "label"},
		{name: "defect", labels: []string{"DEFECT"}, wantType: "defect", wantFrom: "label"},
		{name: "bugfix", labels: []string{"BugFix"}, wantType: "defect", wantFrom: "label"},
		{name: "no labels", wantType: "feature", wantFrom: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typ, from := IssueType(Issue{Labels: tc.labels})
			if typ != tc.wantType || from != tc.wantFrom {
				t.Fatalf("IssueType(%v) = (%q, %q), want (%q, %q)", tc.labels, typ, from, tc.wantType, tc.wantFrom)
			}
		})
	}
}

func TestCommitValidatesInput(t *testing.T) {
	if _, err := Commit(t.Context(), nil, CommitRequest{Branch: "main", Message: "m"}); err == nil {
		t.Fatal("empty files must fail")
	}
	if _, err := Commit(t.Context(), nil, CommitRequest{Files: map[string]string{"a": "b"}, Message: "m"}); err == nil {
		t.Fatal("empty branch must fail")
	}
}

// doRaw 存在的理由：GitLab 的「还有下一页」在响应头里、文件原文是裸字节。
// 这两条只测 doRaw 自己的约定——鉴权头、请求体编码、非 2xx 带原文、成功返回头与字节。
//
// 与上游 !5 实现的对齐点：那边的 doRaw 把超过 1 MiB 当作错误（多读一个字节用于区分
// 「刚好等于上限」与「被截断」），所以这里也断言「超限即错误」，不假设一定会拿到完整字节。
func TestDoRawSendsAuthHeadersPerProvider(t *testing.T) {
	var gotAuth, gotToken, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotToken = r.Header.Get("Authorization"), r.Header.Get("PRIVATE-TOKEN")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("X-Next-Page", "2")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	cases := []struct {
		name string
		ref  Ref
	}{
		{"github", Ref{Provider: "github", Repo: "o/r", Token: "gh-token"}},
		{"gitlab", Ref{Provider: "gitlab", BaseURL: srv.URL + "/api/v4", Repo: "g/d", Token: "gl-token"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotAuth, gotToken, gotBody = "", "", ""
			raw, hdr, err := tc.ref.doRaw(t.Context(), srv.Client(), http.MethodPost, srv.URL+"/x", map[string]string{"a": "b"})
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != `{"ok":true}` {
				t.Fatalf("raw=%q", raw)
			}
			// 头必须原样交回：树分页靠它判「还有下一页」。
			if hdr.Get("X-Next-Page") != "2" {
				t.Fatalf("header lost: %v", hdr)
			}
			if gotBody != `{"a":"b"}` {
				t.Fatalf("body=%q", gotBody)
			}
			if tc.name == "github" {
				if gotAuth != "Bearer gh-token" || gotToken != "" {
					t.Fatalf("github auth: authorization=%q private-token=%q", gotAuth, gotToken)
				}
				return
			}
			// GitLab 只认 PRIVATE-TOKEN；两者都发出去会让自建实例按 Bearer 误判。
			if gotToken != "gl-token" || gotAuth != "" {
				t.Fatalf("gitlab auth: authorization=%q private-token=%q", gotAuth, gotToken)
			}
		})
	}
}

func TestDoRawPassesPlatformErrorTextThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"branch protection"} ` + "\n" + ` `))
	}))
	defer srv.Close()

	_, _, err := Ref{Provider: "gitlab", BaseURL: srv.URL + "/api/v4", Repo: "g/d", Token: "t"}.
		doRaw(t.Context(), srv.Client(), http.MethodPost, srv.URL+"/mrs", nil)
	if err == nil {
		t.Fatal("422 must be an error")
	}
	// 原文要能看到平台说了什么，不能只剩一个状态码；首尾空白被裁掉。
	if !strings.Contains(err.Error(), "branch protection") || !strings.Contains(err.Error(), "422") {
		t.Fatalf("err=%q", err.Error())
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("error text should be trimmed: %q", err.Error())
	}
}

// 多读一个字节的边界：上游实现把「超过 1 MiB」判为错误，这里锁住这个约定，
// 以免后续有人把上限改成「截断返回」，让仓库比对拿到残缺文件还以为读全了。
func TestDoRawRejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), (1<<20)+1))
	}))
	defer srv.Close()

	if _, _, err := (Ref{Provider: "github", Repo: "o/r", Token: "t"}).
		doRaw(t.Context(), srv.Client(), http.MethodGet, srv.URL+"/file", nil); err == nil ||
		!strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("oversized body must fail with limit in message, got %v", err)
	}
}
