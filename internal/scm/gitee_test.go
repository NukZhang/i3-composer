package scm

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

type giteeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f giteeRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNormalizeGiteeRepository(t *testing.T) {
	for raw, want := range map[string]string{
		"space/repo":                         "space/repo",
		"https://gitee.com/space/repo.git":   "space/repo",
		"https://gitee.com/space/repo":       "space/repo",
		"https://gitee.com/space%2frepo.git": "",
		"https://gitee.com/space/repo?":      "",
		"http://gitee.com/space/repo":        "",
		"https://gitee.com:443/space/repo":   "",
		"https://gitee.com.fake/space/repo":  "",
		"https://name@gitee.com/space/repo":  "",
		"space/..":                           "",
		"space/foo/bar":                      "",
	} {
		got, err := NormalizeGiteeRepository(raw)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("normalize %q = %q, %v, want %q", raw, got, err, want)
		}
	}
}

func TestGiteeRepositoryBranchEvidence(t *testing.T) {
	const public = `{"full_name":"space/repo","public":true,"default_branch":"release/v1"}`
	const head = "1111111111111111111111111111111111111111"
	for _, tc := range []struct {
		name, meta, branch, list, tags, commits string
		branchStatus, listStatus                int
		calls                                   int
		want                                    BranchHead
	}{
		{"known", public, `{"name":"release/v1","commit":{"sha":"` + head + `"}}`, "", "", "", 200, 0, 2, BranchHead{Commit: head}},
		{"empty", public, "", `[]`, `[]`, `[]`, 404, 200, 5, BranchHead{Empty: true}},
		{"tag only", public, "", `[]`, `[{"name":"v1"}]`, "", 404, 200, 4, BranchHead{}},
		{"commit present", public, "", `[]`, `[]`, `[{"sha":"` + head + `"}]`, 404, 200, 5, BranchHead{}},
		{"tags missing", public, "", `[]`, `null`, "", 404, 200, 4, BranchHead{}},
		{"commits missing", public, "", `[]`, `[]`, `null`, 404, 200, 5, BranchHead{}},
		{"branch absent", public, "", `[{"name":"other"}]`, "", "", 404, 200, 3, BranchHead{}},
		{"list null", public, "", `null`, "", "", 404, 200, 3, BranchHead{}},
		{"list denied", public, "", "bearer-value", "", "", 404, 403, 3, BranchHead{}},
		{"branch denied", public, "", "", "", "", 403, 0, 2, BranchHead{}},
		{"missing SHA", public, `{"name":"release/v1","commit":{}}`, "", "", "", 200, 0, 2, BranchHead{}},
		{"unknown privacy", `{"full_name":"space/repo","default_branch":"release/v1"}`, "", "", "", "", 0, 0, 1, BranchHead{}},
		{"private", `{"full_name":"space/repo","public":true,"private":true}`, "", "", "", "", 0, 0, 1, BranchHead{}},
		{"wrong identity", `{"full_name":"elsewhere/repo","public":true}`, "", "", "", "", 0, 0, 1, BranchHead{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			ref := Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo", Token: "bearer-value"}
			client := &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+ref.Token || r.URL.Scheme+"://"+r.URL.Host != "https://gitee.com" {
					t.Fatal("公开仓库必须使用凭据向固定官方域发 GET 请求")
				}
				var status int
				var body string
				switch r.URL.EscapedPath() {
				case "/api/v5/repos/space/repo":
					status, body = 200, tc.meta
				case "/api/v5/repos/space/repo/branches/release%2Fv1":
					status, body = tc.branchStatus, tc.branch
				case "/api/v5/repos/space/repo/branches":
					status, body = tc.listStatus, tc.list
					if r.URL.Query().Get("per_page") != "1" {
						t.Fatal("核对空仓库只需请求一个分支")
					}
				case "/api/v5/repos/space/repo/tags", "/api/v5/repos/space/repo/commits":
					status, body = 200, tc.tags
					if strings.HasSuffix(r.URL.Path, "/commits") {
						body = tc.commits
					}
					if r.URL.Query().Get("per_page") != "1" {
						t.Fatal("只需要一个引用或提交即可否定空仓库")
					}
				default:
					t.Fatalf("unexpected path %s", r.URL.EscapedPath())
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			branch, got, err := RepositoryBranchHead(t.Context(), client, ref, "")
			if got != tc.want || calls != tc.calls || (tc.want == (BranchHead{})) != (err != nil) ||
				(err != nil && strings.Contains(err.Error(), ref.Token)) || (err == nil && branch != "release/v1") {
				t.Fatalf("branch evidence = %q %+v (%v), calls=%d", branch, got, err, calls)
			}
		})
	}
}

func TestGiteeRepositoryAuthenticationHasNoFallback(t *testing.T) {
	const token = "synthetic-repository-token"
	const endpoint = gitcred.GiteeAPIBase + "/repos/space/repo"
	for _, tc := range []struct {
		name, credential, location string
		status, calls              int
	}{
		{name: "missing"},
		{name: "blank", credential: " "},
		{name: "unauthorized", credential: token, status: 401, calls: 1},
		{name: "forbidden", credential: token, status: 403, calls: 1},
		{name: "same host redirect", credential: token, status: 302, calls: 1, location: gitcred.GiteeAPIBase + "/user"},
		{name: "cross host redirect", credential: token, status: 302, calls: 1, location: "https://elsewhere.invalid/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != endpoint || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
					t.Fatal("仓库元信息请求不得转发、回退或把令牌放入 URL")
				}
				return &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Location": {tc.location}},
					Body:       io.NopCloser(strings.NewReader(token)),
				}, nil
			})}
			ref := Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo", Token: tc.credential}
			_, _, err := RepositoryBranchHead(t.Context(), client, ref, "")
			if err == nil || strings.Contains(err.Error(), token) || calls != tc.calls {
				t.Fatalf("失败时不得读取后续数据、泄露令牌或匿名重试，请求次数 %d", calls)
			}
		})
	}
}

func TestGiteeTreeRequiresCompletenessEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		ok             bool
		files          int
		truncated      bool
	}{
		{"complete empty tree", `{"tree":[],"truncated":false}`, true, 0, false},
		{"complete tree", `{"tree":[{"path":"go.mod","type":"blob"}],"truncated":false}`, true, 1, false},
		{"partial tree", `{"tree":[{"path":"go.mod","type":"blob"}],"truncated":true}`, true, 1, true},
		{"missing completeness", `{"tree":[]}`, false, 0, false},
		{"null completeness", `{"tree":[],"truncated":null}`, false, 0, false},
		{"no visible entries in partial tree", `{"tree":[],"truncated":true}`, false, 0, false},
		{"missing tree", `{"truncated":false}`, false, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const commit = "1111111111111111111111111111111111111111"
			const token = "synthetic-tree-token"
			client := &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
					t.Fatal("树和公开身份复核都应使用绑定凭据")
				}
				if r.URL.Path == "/api/v5/repos/space/repo" {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"full_name":"space/repo","public":true}`))}, nil
				}
				if r.URL.Path != "/api/v5/repos/space/repo/git/trees/"+commit || r.URL.Query().Get("recursive") != "1" {
					t.Fatal("树证据必须对应已经核定的提交")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})}
			got, err := Tree(t.Context(), client, Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo", Token: token}, commit)
			if (err == nil) != tc.ok || got.Files != tc.files || got.Truncated != tc.truncated {
				t.Fatalf("仓库树 = %+v, err %v", got, err)
			}
		})
	}
}

func TestGiteeUnsupportedSCMOperationsDoNotRequestPlatform(t *testing.T) {
	client := &http.Client{Transport: giteeRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("超出 Gitee 首批能力的操作不应访问平台")
		return nil, nil
	})}
	ctx := t.Context()
	ref := Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo"}
	_, commitErr := Commit(ctx, client, CommitRequest{Ref: ref})
	_, issuesErr := Issues(ctx, client, ref, 1)
	_, createErr := CreateReview(ctx, client, ReviewRequest{Ref: ref})
	_, listErr := FindDeliveryReview(ctx, client, ReviewRequest{Ref: ref}, "marker")
	_, getErr := GetReview(ctx, client, ReviewRef{Ref: ref})
	for _, err := range []error{commitErr, issuesErr, createErr, listErr, getErr} {
		if !errors.Is(err, gitcred.ErrGiteeReadOnly) {
			t.Errorf("unsupported operation error = %v", err)
		}
	}
}
