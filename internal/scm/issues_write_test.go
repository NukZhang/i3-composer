package scm

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// Issue 写回的边界（Gitee #IL2RJ4）：
//   - 两家平台的建单请求形状不同，回执给出的编号与链接必须能直接回写；
//   - 权限失败要带平台原文，401 与 403 分开说；
//   - 同一幂等键重复提交不得建出第二条；
//   - Gitee 只读：建单被拒，且真的没有发出写请求。

func TestCreateIssueSendsEachPlatformShape(t *testing.T) {
	type captured struct {
		path string
		body map[string]any
	}
	var gitlabReq, githubReq captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/issues":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/projects/group/demo/issues":
			_ = json.NewDecoder(r.Body).Decode(&gitlabReq.body)
			gitlabReq.path = r.URL.Path
			_, _ = w.Write([]byte(`{"iid":42,"web_url":"http://gitlab.example/group/demo/-/issues/42","state":"opened"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users":
			_, _ = w.Write([]byte(`[{"id":7,"username":"alice"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/owner/demo/issues":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/owner/demo/issues":
			_ = json.NewDecoder(r.Body).Decode(&githubReq.body)
			githubReq.path = r.URL.Path
			_, _ = w.Write([]byte(`{"number":9,"html_url":"https://github.example/owner/demo/issues/9","state":"open"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gitlab, err := CreateIssue(t.Context(), srv.Client(), IssueWriteRequest{
		Ref:   Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "tok"},
		Title: "验证页提的缺陷", Body: "正文", Labels: []string{"bug", "bug"}, Assignees: []string{"alice"},
		Key: "BUG-118",
	})
	if err != nil {
		t.Fatal(err)
	}
	if gitlab.Number != "42" || gitlab.URL == "" || !gitlab.Created {
		t.Fatalf("GitLab 回执不符：%+v", gitlab)
	}
	if gitlabReq.path == "" || gitlabReq.body["title"] != "验证页提的缺陷" {
		t.Fatalf("GitLab 建单请求不符：%+v", gitlabReq)
	}
	if gitlabReq.body["labels"] != "bug" {
		t.Fatalf("GitLab 标签应去重后逗号分隔：%v", gitlabReq.body["labels"])
	}
	if ids, _ := gitlabReq.body["assignee_ids"].([]any); len(ids) != 1 || ids[0].(float64) != 7 {
		t.Fatalf("GitLab 指派应换成用户 ID：%v", gitlabReq.body["assignee_ids"])
	}
	if desc, _ := gitlabReq.body["description"].(string); !strings.Contains(desc, IssueMarker("BUG-118")) {
		t.Fatalf("正文应带幂等标记：%q", desc)
	}

	github, err := CreateIssue(t.Context(), srv.Client(), IssueWriteRequest{
		Ref:   Ref{Provider: "github", BaseURL: srv.URL, Repo: "owner/demo", Token: "tok"},
		Title: "验证页提的缺陷", Body: "正文", Labels: []string{"bug"}, Assignees: []string{"alice"},
		Key: "BUG-118",
	})
	if err != nil {
		t.Fatal(err)
	}
	if github.Number != "9" || github.State != "open" || !github.Created {
		t.Fatalf("GitHub 回执不符：%+v", github)
	}
	if labels, _ := githubReq.body["labels"].([]any); len(labels) != 1 || labels[0] != "bug" {
		t.Fatalf("GitHub 标签形状不符：%v", githubReq.body["labels"])
	}
	if assignees, _ := githubReq.body["assignees"].([]any); len(assignees) != 1 || assignees[0] != "alice" {
		t.Fatalf("GitHub 指派人形状不符：%v", githubReq.body["assignees"])
	}
}

// 回执缺编号时不能假装建好了：没有编号就没法把 issue 回写到缺陷上。
func TestCreateIssueRejectsReceiptWithoutNumber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`{"title":"x"}`))
		}
	}))
	defer srv.Close()

	if _, err := CreateIssue(t.Context(), srv.Client(), IssueWriteRequest{
		Ref: Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo"}, Title: "缺陷", Key: "BUG-1",
	}); err == nil || !strings.Contains(err.Error(), "未返回编号") {
		t.Fatalf("缺少编号的回执应被拒：%v", err)
	}
}

func TestCreateIssueReportsPermissionFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{name: "凭据失效", status: http.StatusUnauthorized, want: "HTTP 401"},
		{name: "无权限", status: http.StatusForbidden, want: "HTTP 403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"message":"denied"}`))
			}))
			defer srv.Close()
			_, err := CreateIssue(t.Context(), srv.Client(), IssueWriteRequest{
				Ref:   Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "tok"},
				Title: "缺陷", Key: "BUG-1",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应带平台状态与原文：%v", err)
			}
		})
	}
}

// 同一缺陷重复点「建 issue」：回查到已建的那条，就不再发第二次写请求。
func TestCreateIssueIsIdempotentByMarker(t *testing.T) {
	var posts atomic.Int64
	const marker = "<!-- i3-issue-key:BUG-118 -->"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/issues":
			// 第一次回查读不到（还没建），第二次回查读到已建的那条。
			if posts.Load() == 0 {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"iid": 42, "title": "缺陷", "description": "正文\n\n" + marker, "state": "opened",
				"web_url": "https://gitlab.example/group/demo/-/issues/42", "updated_at": "r2",
			}})
		case r.Method == http.MethodPost:
			posts.Add(1)
			_, _ = w.Write([]byte(`{"iid":42,"web_url":"https://gitlab.example/group/demo/-/issues/42","state":"opened"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	req := IssueWriteRequest{
		Ref:   Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "tok"},
		Title: "缺陷", Body: "正文", Key: "BUG-118",
	}
	first, err := CreateIssue(t.Context(), srv.Client(), req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CreateIssue(t.Context(), srv.Client(), req)
	if err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 {
		t.Fatalf("重复提交只能建一次，实际写了 %d 次", posts.Load())
	}
	if second.Number != first.Number || second.URL != first.URL || second.State != "open" {
		t.Fatalf("重复提交应回同一条 issue：first=%+v second=%+v", first, second)
	}
}

// GitHub 的列表也含 PR，回查不能把 PR 当成已建的 issue。
func TestCreateIssueIgnoresPullRequestsWhenLookingUp(t *testing.T) {
	var posts atomic.Int64
	const marker = "<!-- i3-issue-key:BUG-2 -->"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/owner/demo/issues":
			_, _ = w.Write([]byte(`[{"number":5,"title":"PR","body":"` + marker + `","state":"open","html_url":"https://github.example/owner/demo/pull/5","pull_request":{}}]`))
		case r.Method == http.MethodPost:
			posts.Add(1)
			_, _ = w.Write([]byte(`{"number":9,"html_url":"https://github.example/owner/demo/issues/9","state":"open"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	res, err := CreateIssue(t.Context(), srv.Client(), IssueWriteRequest{
		Ref:   Ref{Provider: "github", BaseURL: srv.URL, Repo: "owner/demo", Token: "tok"},
		Title: "缺陷", Body: "正文", Key: "BUG-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 || res.Number != "9" {
		t.Fatalf("PR 不算已建 issue，应照常建单：posts=%d res=%+v", posts.Load(), res)
	}
}

// Gitee 只读：写接口直接拒，且不向仓库发任何请求。
func TestIssueWritesRejectGiteeReadOnly(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ref := Ref{Provider: gitcred.GiteeProvider, BaseURL: srv.URL, Repo: "owner/demo", Token: "tok"}
	if _, err := CreateIssue(t.Context(), srv.Client(), IssueWriteRequest{Ref: ref, Title: "缺陷", Key: "BUG-1"}); !errors.Is(err, ErrIssueWriteReadOnly) {
		t.Fatalf("Gitee 建单应被拒：%v", err)
	}
	if err := CommentIssue(t.Context(), srv.Client(), IssueRef{Ref: ref, Number: "1"}, "已修复"); !errors.Is(err, ErrIssueWriteReadOnly) {
		t.Fatalf("Gitee 评论应被拒：%v", err)
	}
	if err := CloseIssue(t.Context(), srv.Client(), IssueRef{Ref: ref, Number: "1"}); !errors.Is(err, ErrIssueWriteReadOnly) {
		t.Fatalf("Gitee 关闭应被拒：%v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("只读仓库不应收到任何请求，实际 %d 次", hits.Load())
	}
	if !errors.Is(ErrIssueWriteReadOnly, gitcred.ErrGiteeReadOnly) && !errors.Is(gitcred.ErrGiteeReadOnly, ErrIssueWriteReadOnly) {
		// 页面按 ErrIssueWriteReadOnly 给提示；两者不要求相等，但都必须能对外说清。
		t.Log("ErrIssueWriteReadOnly 与 gitcred.ErrGiteeReadOnly 是两条独立错误，只要求都带明确文案")
	}
}

func TestCommentAndCloseIssueSendPlatformRequests(t *testing.T) {
	type call struct {
		method, path string
		body         map[string]any
	}
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, call{method: r.Method, path: r.URL.Path, body: body})
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	if err := CommentIssue(t.Context(), srv.Client(), IssueRef{
		Ref: Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "tok"}, Number: "42",
	}, "已交付"); err != nil {
		t.Fatal(err)
	}
	if err := CloseIssue(t.Context(), srv.Client(), IssueRef{
		Ref: Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "tok"}, Number: "42",
	}); err != nil {
		t.Fatal(err)
	}
	if err := CommentIssue(t.Context(), srv.Client(), IssueRef{
		Ref: Ref{Provider: "github", BaseURL: srv.URL, Repo: "owner/demo", Token: "tok"}, Number: "9",
	}, "已交付"); err != nil {
		t.Fatal(err)
	}
	if err := CloseIssue(t.Context(), srv.Client(), IssueRef{
		Ref: Ref{Provider: "github", BaseURL: srv.URL, Repo: "owner/demo", Token: "tok"}, Number: "9",
	}); err != nil {
		t.Fatal(err)
	}

	want := []call{
		{http.MethodPost, "/api/v4/projects/group/demo/issues/42/notes", map[string]any{"body": "已交付"}},
		{http.MethodPut, "/api/v4/projects/group/demo/issues/42", map[string]any{"state_event": "close"}},
		{http.MethodPost, "/repos/owner/demo/issues/9/comments", map[string]any{"body": "已交付"}},
		{http.MethodPatch, "/repos/owner/demo/issues/9", map[string]any{"state": "closed"}},
	}
	if len(calls) != len(want) {
		t.Fatalf("请求条数不符：%+v", calls)
	}
	for i := range want {
		if calls[i].method != want[i].method || calls[i].path != want[i].path {
			t.Fatalf("第 %d 条请求不符：got %+v want %+v", i, calls[i], want[i])
		}
		for k, v := range want[i].body {
			if calls[i].body[k] != v {
				t.Fatalf("第 %d 条请求体不符：got %+v want %+v", i, calls[i].body, want[i].body)
			}
		}
	}
}

func TestCloseIssueRejectsNonNumericNumber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("编号无效时不应发出请求：%s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	if err := CloseIssue(t.Context(), srv.Client(), IssueRef{
		Ref: Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo"}, Number: "../users",
	}); err == nil {
		t.Fatal("非数字编号应被拒")
	}
}
