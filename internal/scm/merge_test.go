package scm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// newGiteeTestClient 将针对固定官方域名 https://gitee.com 的请求转发到本地 httptest.Server，
// 同时断言生产代码没有将凭据发往非官方域或拼入查询串。
func newGiteeTestClient(t *testing.T, srv *httptest.Server, expectedToken string) *http.Client {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse test server url: %v", err)
	}
	baseTransport := srv.Client().Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}
	return &http.Client{
		Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" || r.URL.Host != "gitee.com" {
				t.Errorf("Gitee 请求必须发往固定官方域名，实际为 %s://%s", r.URL.Scheme, r.URL.Host)
			}
			if strings.Contains(r.URL.RawQuery, "access_token") || (expectedToken != "" && strings.Contains(r.URL.String(), expectedToken)) {
				t.Errorf("Gitee 令牌不得出现在 URL 中：%s", r.URL.String())
			}
			if expectedToken != "" && r.Header.Get("Authorization") != "Bearer "+expectedToken {
				t.Errorf("Gitee 认证头不符：got %q", r.Header.Get("Authorization"))
			}
			clone := r.Clone(r.Context())
			clone.URL.Scheme = target.Scheme
			clone.URL.Host = target.Host
			clone.Host = target.Host
			return baseTransport.RoundTrip(clone)
		}),
	}
}

func TestMergeReviewGitLabSquashSuccess(t *testing.T) {
	var gotMethod, gotEscapedPath, gotToken string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotEscapedPath = r.URL.EscapedPath()
		gotToken = r.Header.Get("PRIVATE-TOKEN")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"iid":17,"state":"merged","squash_commit_sha":"1111222233334444555566667777888899990000"}`))
	}))
	defer srv.Close()

	res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
		Ref: ReviewRef{
			Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "glpat-secret"},
			Number: "17",
		},
		// Method 留空应默认 squash
		CommitTitle:        "feat(auth): 补齐自动合入",
		CommitMessage:      "关联 Story US-01",
		ExpectedHeadSHA:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		RemoveSourceBranch: true,
	})
	if err != nil {
		t.Fatalf("MergeReview unexpected error: %v", err)
	}
	if gotMethod != http.MethodPut || gotEscapedPath != "/api/v4/projects/group%2Fdemo/merge_requests/17/merge" {
		t.Fatalf("unexpected request: %s %s", gotMethod, gotEscapedPath)
	}
	if gotToken != "glpat-secret" {
		t.Fatalf("PRIVATE-TOKEN = %q", gotToken)
	}
	if gotBody["squash"] != true {
		t.Fatalf("expected squash=true, got %#v", gotBody["squash"])
	}
	if gotBody["squash_commit_message"] != "feat(auth): 补齐自动合入\n\n关联 Story US-01" {
		t.Fatalf("squash_commit_message = %#v", gotBody["squash_commit_message"])
	}
	if gotBody["sha"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("sha = %#v", gotBody["sha"])
	}
	if gotBody["should_remove_source_branch"] != true {
		t.Fatalf("should_remove_source_branch = %#v", gotBody["should_remove_source_branch"])
	}
	if !res.Merged || res.AlreadyMerged || res.MergeCommitSHA != "1111222233334444555566667777888899990000" {
		t.Fatalf("unexpected MergeResult: %+v", res)
	}
}

func TestMergeReviewGitLabMergeMethodNonSquash(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"iid":18,"state":"merged","merge_commit_sha":"abcdef123456"}`))
	}))
	defer srv.Close()

	res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
		Ref: ReviewRef{
			Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "tok"},
			Number: "18",
		},
		Method:      "merge",
		CommitTitle: "merge story",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody["squash"] != false || gotBody["merge_commit_message"] != "merge story" {
		t.Fatalf("unexpected gitlab merge payload: %#v", gotBody)
	}
	if !res.Merged || res.MergeCommitSHA != "abcdef123456" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestMergeReviewGitLabConflictAndAlreadyMergedAndClosed(t *testing.T) {
	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotAcceptable, http.StatusConflict, http.StatusUnprocessableEntity} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"message":"Branch cannot be merged"}`))
					return
				}
				// 回读仍为 opened，确认是合并冲突而非已合并
				_, _ = w.Write([]byte(`{"iid":21,"state":"opened","web_url":"https://gitlab.example.com/g/d/-/merge_requests/21"}`))
			}))
			defer srv.Close()

			_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
				Ref: ReviewRef{
					Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"},
					Number: "21",
				},
			})
			if !errors.Is(err, ErrMergeConflict) {
				t.Fatalf("status %d: want ErrMergeConflict, got %v", status, err)
			}
		})
	}

	t.Run("already merged via message", func(t *testing.T) {
		var getCalls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				getCalls++
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"message":"Merge request is already merged"}`))
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"},
				Number: "22",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Merged || !res.AlreadyMerged || getCalls != 0 {
			t.Fatalf("unexpected result=%+v getCalls=%d", res, getCalls)
		}
	})

	t.Run("already merged via GetReview readback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"405 Method Not Allowed"}`))
			case http.MethodGet:
				_, _ = w.Write([]byte(`{"iid":23,"state":"merged","merge_commit_sha":"9999888877776666","web_url":"https://gitlab.example.com/g/d/-/merge_requests/23"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"},
				Number: "23",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Merged || !res.AlreadyMerged || res.MergeCommitSHA != "9999888877776666" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("closed MR returns ErrReviewNotMergeable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"405 Method Not Allowed"}`))
			case http.MethodGet:
				_, _ = w.Write([]byte(`{"iid":24,"state":"closed","web_url":"https://gitlab.example.com/g/d/-/merge_requests/24"}`))
			}
		}))
		defer srv.Close()

		_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"},
				Number: "24",
			},
		})
		if !errors.Is(err, ErrReviewNotMergeable) || errors.Is(err, ErrMergeConflict) {
			t.Fatalf("want ErrReviewNotMergeable only, got %v", err)
		}
	})

	t.Run("auth error is not ErrMergeConflict", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
		}))
		defer srv.Close()

		_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "bad"},
				Number: "25",
			},
		})
		if err == nil || errors.Is(err, ErrMergeConflict) || errors.Is(err, ErrReviewNotMergeable) {
			t.Fatalf("want plain auth error, got %v", err)
		}
	})
}

func TestMergeReviewGitHubSquashConflictAndIdempotent(t *testing.T) {
	t.Run("squash success", func(t *testing.T) {
		var gotMethod, gotPath, gotAuth, gotVer string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			gotVer = r.Header.Get("X-GitHub-Api-Version")
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_, _ = w.Write([]byte(`{"sha":"6dcb09b5b57875f334f61aebed695e2e4193db5e","merged":true,"message":"Pull Request successfully merged"}`))
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "github", BaseURL: srv.URL, Repo: "octocat/hello-world", Token: "ghp-token"},
				Number: "42",
			},
			CommitTitle:     "feat: merge story",
			CommitMessage:   "details",
			ExpectedHeadSHA: "deadbeef",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotMethod != http.MethodPut || gotPath != "/repos/octocat/hello-world/pulls/42/merge" {
			t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
		}
		if gotAuth != "Bearer ghp-token" || gotVer != "2022-11-28" {
			t.Fatalf("unexpected headers: auth=%q ver=%q", gotAuth, gotVer)
		}
		if gotBody["merge_method"] != "squash" || gotBody["commit_title"] != "feat: merge story" ||
			gotBody["commit_message"] != "details" || gotBody["sha"] != "deadbeef" {
			t.Fatalf("unexpected github body: %#v", gotBody)
		}
		if !res.Merged || res.AlreadyMerged || res.MergeCommitSHA != "6dcb09b5b57875f334f61aebed695e2e4193db5e" ||
			res.Detail != "Pull Request successfully merged" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"405 not mergeable", http.StatusMethodNotAllowed, `{"message":"Pull Request is not mergeable"}`},
		{"409 head modified", http.StatusConflict, `{"message":"Head branch was modified. Review and try the merge again."}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				_, _ = w.Write([]byte(`{"number":42,"state":"open","merged":false,"html_url":"https://github.com/o/r/pull/42"}`))
			}))
			defer srv.Close()

			_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
				Ref: ReviewRef{
					Ref:    Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"},
					Number: "42",
				},
			})
			if !errors.Is(err, ErrMergeConflict) {
				t.Fatalf("want ErrMergeConflict, got %v", err)
			}
		})
	}

	t.Run("already merged via GetReview readback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"Pull Request is not mergeable"}`))
			case http.MethodGet:
				_, _ = w.Write([]byte(`{"number":42,"state":"closed","merged":true,"merge_commit_sha":"cafe1234","html_url":"https://github.com/o/r/pull/42"}`))
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"},
				Number: "42",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Merged || !res.AlreadyMerged || res.MergeCommitSHA != "cafe1234" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("closed PR returns ErrReviewNotMergeable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"Pull Request is not mergeable"}`))
			case http.MethodGet:
				_, _ = w.Write([]byte(`{"number":42,"state":"closed","merged":false,"html_url":"https://github.com/o/r/pull/42"}`))
			}
		}))
		defer srv.Close()

		_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"},
				Number: "42",
			},
		})
		if !errors.Is(err, ErrReviewNotMergeable) {
			t.Fatalf("want ErrReviewNotMergeable, got %v", err)
		}
	})
}

func TestMergeReviewGiteeAutoApproveSquashConflictAndIdempotent(t *testing.T) {
	const token = "gitee-secret-token-value"

	t.Run("auto approve review and test before squash merge", func(t *testing.T) {
		var mu sync.Mutex
		var calls []string
		var reviewBody, testBody, mergeBody map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, r.Method+" "+r.URL.Path)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch r.URL.Path {
			case "/api/v5/repos/tombegin/i3-composer/pulls/155/review":
				reviewBody = body
				w.WriteHeader(http.StatusNoContent)
			case "/api/v5/repos/tombegin/i3-composer/pulls/155/test":
				testBody = body
				w.WriteHeader(http.StatusNoContent)
			case "/api/v5/repos/tombegin/i3-composer/pulls/155/merge":
				mergeBody = body
				_, _ = w.Write([]byte(`{"sha":"abcdef0123456789","merged":true,"message":"Pull Request successfully merged"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		client := newGiteeTestClient(t, srv, token)
		res, err := MergeReview(t.Context(), client, MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
				Number: "155",
			},
			CommitTitle:        "feat(scm): 三平台合入",
			CommitMessage:      "Phase 2A",
			RemoveSourceBranch: true,
			AutoApproveGitee:   true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantCalls := []string{
			"POST /api/v5/repos/tombegin/i3-composer/pulls/155/review",
			"POST /api/v5/repos/tombegin/i3-composer/pulls/155/test",
			"PUT /api/v5/repos/tombegin/i3-composer/pulls/155/merge",
		}
		if !slices.Equal(calls, wantCalls) {
			t.Fatalf("call order = %v, want %v", calls, wantCalls)
		}
		if reviewBody["force"] != true || testBody["force"] != true {
			t.Fatalf("auto approve payloads must send force=true: review=%#v test=%#v", reviewBody, testBody)
		}
		if mergeBody["merge_method"] != "squash" || mergeBody["title"] != "feat(scm): 三平台合入" ||
			mergeBody["description"] != "Phase 2A" || mergeBody["prune_source_branch"] != true {
			t.Fatalf("unexpected gitee merge body: %#v", mergeBody)
		}
		if !res.Merged || res.AlreadyMerged || res.MergeCommitSHA != "abcdef0123456789" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("auto approve tolerates non-fatal gate 4xx and still merges", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v5/repos/tombegin/i3-composer/pulls/156/review":
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"审查已通过"}`))
			case "/api/v5/repos/tombegin/i3-composer/pulls/156/test":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"未开启测试门禁"}`))
			case "/api/v5/repos/tombegin/i3-composer/pulls/156/merge":
				_, _ = w.Write([]byte(`{"sha":"fedcba987654","merged":true,"message":"ok"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), newGiteeTestClient(t, srv, token), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
				Number: "156",
			},
			AutoApproveGitee: true,
		})
		if err != nil || !res.Merged || res.MergeCommitSHA != "fedcba987654" {
			t.Fatalf("want merge success after non-fatal gate response, got res=%+v err=%v", res, err)
		}
	})

	t.Run("auto approve disabled skips review and test endpoints", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v5/repos/tombegin/i3-composer/pulls/157/merge" {
				t.Fatalf("unexpected endpoint when AutoApproveGitee=false: %s %s", r.Method, r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"sha":"123456","merged":true}`))
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), newGiteeTestClient(t, srv, token), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
				Number: "157",
			},
			Method: "rebase",
		})
		if err != nil || !res.Merged || res.MergeCommitSHA != "123456" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotAcceptable, http.StatusConflict, http.StatusUnprocessableEntity} {
		t.Run("conflict "+http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"message":"存在合并冲突，无法自动合并 ` + token + `"}`))
					return
				}
				_, _ = w.Write([]byte(`{"number":158,"state":"open"}`))
			}))
			defer srv.Close()

			_, err := MergeReview(t.Context(), newGiteeTestClient(t, srv, token), MergeReviewRequest{
				Ref: ReviewRef{
					Ref:    Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
					Number: "158",
				},
			})
			if !errors.Is(err, ErrMergeConflict) {
				t.Fatalf("status %d: want ErrMergeConflict, got %v", status, err)
			}
			if strings.Contains(err.Error(), token) {
				t.Fatalf("Gitee 错误信息不得泄露凭据：%q", err.Error())
			}
		})
	}

	t.Run("already merged via Chinese detail message", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"message":"该 Pull Request 已经合并"}`))
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), newGiteeTestClient(t, srv, token), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
				Number: "159",
			},
		})
		if err != nil || !res.Merged || !res.AlreadyMerged {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("already merged via readback without GiteeRepoID", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusNotAcceptable)
				_, _ = w.Write([]byte(`{"message":"不可合并"}`))
			case http.MethodGet:
				_, _ = w.Write([]byte(`{"number":160,"state":"merged","merged_at":"2026-12-12T10:00:00+08:00","merge_commit_sha":"aabbccdd"}`))
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), newGiteeTestClient(t, srv, token), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
				Number: "160",
			},
		})
		if err != nil || !res.Merged || !res.AlreadyMerged || res.MergeCommitSHA != "aabbccdd" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("already merged via GetReview with GiteeRepoID", func(t *testing.T) {
		sha := strings.Repeat("b", 40)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v5/repos/tombegin/i3-composer/pulls/161/merge":
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"405"}`))
			case "/api/v5/repos/tombegin/i3-composer":
				_, _ = w.Write([]byte(`{"id":99,"full_name":"tombegin/i3-composer","public":true,"default_branch":"main"}`))
			case "/api/v5/repos/tombegin/i3-composer/pulls/161":
				_, _ = w.Write([]byte(`{"number":161,"html_url":"https://gitee.com/tombegin/i3-composer/pulls/161","state":"merged","merged_at":"2026-12-12T10:00:00+08:00","merge_commit_sha":"eeff0011","head":{"ref":"i3/u/1","sha":"` + sha + `","repo":{"id":99,"full_name":"tombegin/i3-composer"}},"base":{"ref":"main","repo":{"id":99,"full_name":"tombegin/i3-composer"}}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), newGiteeTestClient(t, srv, token), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:         Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token},
				Number:      "161",
				GiteeRepoID: 99,
			},
		})
		if err != nil || !res.Merged || !res.AlreadyMerged || res.MergeCommitSHA != "eeff0011" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("rejects custom BaseURL for Gitee", func(t *testing.T) {
		_, err := MergeReview(t.Context(), http.DefaultClient, MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: gitcred.GiteeProvider, BaseURL: "https://evil.example.com", Repo: "tombegin/i3-composer", Token: token},
				Number: "162",
			},
		})
		if err == nil {
			t.Fatal("expected error when custom BaseURL is supplied for Gitee")
		}
	})
}

func TestMergeReviewInputValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  MergeReviewRequest
	}{
		{
			name: "invalid method",
			req: MergeReviewRequest{
				Ref:    ReviewRef{Ref: Ref{Provider: "github", Repo: "o/r", Token: "t"}, Number: "1"},
				Method: "fast-forward",
			},
		},
		{
			name: "empty repo",
			req: MergeReviewRequest{
				Ref: ReviewRef{Ref: Ref{Provider: "github", Repo: "", Token: "t"}, Number: "1"},
			},
		},
		{
			name: "invalid number",
			req: MergeReviewRequest{
				Ref: ReviewRef{Ref: Ref{Provider: "github", Repo: "o/r", Token: "t"}, Number: "../1"},
			},
		},
		{
			name: "unsupported provider",
			req: MergeReviewRequest{
				Ref: ReviewRef{Ref: Ref{Provider: "bitbucket", Repo: "o/r", Token: "t"}, Number: "1"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := MergeReview(t.Context(), http.DefaultClient, tc.req); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestDeleteBranchAllProvidersAndGuards(t *testing.T) {
	t.Run("rejects empty and protected branches without network call", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		ref := Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}
		for _, branch := range []string{"", "   ", "main", "MAIN", "master", "Master", "refs/heads/main", "refs/heads/master", "../bad"} {
			if err := DeleteBranch(t.Context(), srv.Client(), ref, branch); err == nil {
				t.Fatalf("expected DeleteBranch(%q) to fail", branch)
			}
		}
		if calls != 0 {
			t.Fatalf("protected/invalid branch checks must not trigger HTTP calls, got %d", calls)
		}
	})

	t.Run("gitlab success and 404 idempotent", func(t *testing.T) {
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.Header.Get("PRIVATE-TOKEN") != "glpat" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			paths = append(paths, r.URL.EscapedPath())
			switch r.URL.EscapedPath() {
			case "/api/v4/projects/group%2Fdemo/repository/branches/feat%2Fstory-1":
				w.WriteHeader(http.StatusNoContent)
			case "/api/v4/projects/group%2Fdemo/repository/branches/feat%2Falready-gone":
				w.WriteHeader(http.StatusNotFound)
			case "/api/v4/projects/group%2Fdemo/repository/branches/feat%2Fdenied":
				w.WriteHeader(http.StatusForbidden)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		}))
		defer srv.Close()

		ref := Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "glpat"}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/story-1"); err != nil {
			t.Fatalf("gitlab delete success failed: %v", err)
		}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/already-gone"); err != nil {
			t.Fatalf("gitlab delete 404 must be idempotent nil, got: %v", err)
		}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/denied"); err == nil {
			t.Fatal("gitlab delete 403 must return error")
		}
		if len(paths) != 3 {
			t.Fatalf("unexpected paths: %v", paths)
		}
	})

	t.Run("github success and 404/422 idempotent", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer ghp" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/repos/octo/repo/git/refs/heads/feat/story-2":
				w.WriteHeader(http.StatusNoContent)
			case "/repos/octo/repo/git/refs/heads/feat/gone-404":
				w.WriteHeader(http.StatusNotFound)
			case "/repos/octo/repo/git/refs/heads/feat/gone-422":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"Reference does not exist"}`))
			default:
				w.WriteHeader(http.StatusForbidden)
			}
		}))
		defer srv.Close()

		ref := Ref{Provider: "github", BaseURL: srv.URL, Repo: "octo/repo", Token: "ghp"}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/story-2"); err != nil {
			t.Fatalf("github delete success failed: %v", err)
		}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/gone-404"); err != nil {
			t.Fatalf("github delete 404 must be idempotent nil, got: %v", err)
		}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/gone-422"); err != nil {
			t.Fatalf("github delete 422 reference-missing must be idempotent nil, got: %v", err)
		}
		if err := DeleteBranch(t.Context(), srv.Client(), ref, "feat/denied"); err == nil {
			t.Fatal("github delete 403 must return error")
		}
	})

	t.Run("gitee success and 404 idempotent", func(t *testing.T) {
		const token = "gitee-delete-token"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch r.URL.EscapedPath() {
			case "/api/v5/repos/tombegin/i3-composer/branches/feat%2Fstory-3":
				w.WriteHeader(http.StatusNoContent)
			case "/api/v5/repos/tombegin/i3-composer/branches/feat%2Fmissing":
				w.WriteHeader(http.StatusNotFound)
			case "/api/v5/repos/tombegin/i3-composer/branches/feat%2Fdenied":
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"forbidden ` + token + `"}`))
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		}))
		defer srv.Close()

		client := newGiteeTestClient(t, srv, token)
		ref := Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token}
		if err := DeleteBranch(t.Context(), client, ref, "feat/story-3"); err != nil {
			t.Fatalf("gitee delete success failed: %v", err)
		}
		if err := DeleteBranch(t.Context(), client, ref, "feat/missing"); err != nil {
			t.Fatalf("gitee delete 404 must be idempotent nil, got: %v", err)
		}
		err := DeleteBranch(t.Context(), client, ref, "feat/denied")
		if err == nil {
			t.Fatal("gitee delete 403 must return error")
		}
		if strings.Contains(err.Error(), token) {
			t.Fatalf("gitee delete error leaked token: %q", err.Error())
		}
	})
}

func TestMergeReviewGitLab405CheckingRetryAndZeroDiffAndConflict(t *testing.T) {
	origBackoffs := gitlabMergeRetryBackoffs
	gitlabMergeRetryBackoffs = []time.Duration{
		2 * time.Millisecond,
		2 * time.Millisecond,
		2 * time.Millisecond,
		2 * time.Millisecond,
		2 * time.Millisecond,
	}
	t.Cleanup(func() { gitlabMergeRetryBackoffs = origBackoffs })

	t.Run("405 checking retries and succeeds", func(t *testing.T) {
		var putCalls, getCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/11/merge"):
				n := putCalls.Add(1)
				if n <= 2 {
					w.WriteHeader(http.StatusMethodNotAllowed)
					_, _ = w.Write([]byte(`{"message":"Branch cannot be merged"}`))
					return
				}
				_, _ = w.Write([]byte(`{"iid":11,"state":"merged","squash_commit_sha":"sha-after-checking-retry"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/11"):
				n := getCalls.Add(1)
				status := "checking"
				if n == 2 {
					status = "preparing"
				}
				_, _ = w.Write([]byte(`{"iid":11,"state":"opened","merge_status":"checking","detailed_merge_status":"` + status + `","has_conflicts":false}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "tok"},
				Number: "11",
			},
		})
		if err != nil {
			t.Fatalf("checking 重试后应成功合并，实际 err=%v", err)
		}
		if !res.Merged || res.AlreadyMerged || res.MergeCommitSHA != "sha-after-checking-retry" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if putCalls.Load() != 3 || getCalls.Load() != 2 {
			t.Fatalf("期望 PUT=3 GET=2，实际 PUT=%d GET=%d", putCalls.Load(), getCalls.Load())
		}
	})

	t.Run("405 commits_status closes empty MR and converges idempotently", func(t *testing.T) {
		var closeCalled atomic.Bool
		var closeBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/1/merge"):
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"405 Method Not Allowed"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/1"):
				_, _ = w.Write([]byte(`{"iid":1,"state":"opened","merge_status":"cannot_be_merged","detailed_merge_status":"commits_status","has_conflicts":false,"sha":"headsha123","diff_refs":{"base_sha":"headsha123","head_sha":"headsha123"}}`))
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/1"):
				closeCalled.Store(true)
				_ = json.NewDecoder(r.Body).Decode(&closeBody)
				_, _ = w.Write([]byte(`{"iid":1,"state":"closed"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "tok"},
				Number: "1",
			},
		})
		if err != nil {
			t.Fatalf("commits_status 0-diff 不应报错（更不能报 ErrMergeConflict），实际 err=%v", err)
		}
		if !res.Merged || !res.AlreadyMerged || res.MergeCommitSHA != "headsha123" || !strings.Contains(res.Detail, "0 diff") {
			t.Fatalf("unexpected 0-diff convergence result: %+v", res)
		}
		if !closeCalled.Load() || closeBody["state_event"] != "close" {
			t.Fatalf("应调用 state_event=close 关闭空 MR，实际 called=%v body=%v", closeCalled.Load(), closeBody)
		}
	})

	t.Run("405 equal diff_refs base_sha and head_sha converges even without commits_status", func(t *testing.T) {
		var closeCalled atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/2/merge"):
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"Cannot merge"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/2"):
				_, _ = w.Write([]byte(`{"iid":2,"state":"opened","merge_status":"can_be_merged","detailed_merge_status":"mergeable","has_conflicts":false,"diff_refs":{"base_sha":"samesha999","head_sha":"samesha999"}}`))
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/2"):
				closeCalled.Store(true)
				// 关闭失败也不应阻断 0-diff 收敛
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "tok"},
				Number: "2",
			},
		})
		if err != nil {
			t.Fatalf("base_sha==head_sha 0-diff 收敛不应因关闭失败而阻断，实际 err=%v", err)
		}
		if !res.Merged || !res.AlreadyMerged || res.MergeCommitSHA != "samesha999" || !closeCalled.Load() {
			t.Fatalf("unexpected result=%+v closeCalled=%v", res, closeCalled.Load())
		}
	})

	t.Run("405 has_conflicts true returns ErrMergeConflict without retry", func(t *testing.T) {
		var putCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/3/merge"):
				putCalls.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"Branch cannot be merged"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/3"):
				_, _ = w.Write([]byte(`{"iid":3,"state":"opened","merge_status":"cannot_be_merged","detailed_merge_status":"conflict","has_conflicts":true,"diff_refs":{"base_sha":"aaa","head_sha":"bbb"}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "tok"},
				Number: "3",
			},
		})
		if !errors.Is(err, ErrMergeConflict) {
			t.Fatalf("has_conflicts=true 应准确返回 ErrMergeConflict，实际 err=%v", err)
		}
		if putCalls.Load() != 1 {
			t.Fatalf("真实冲突不应浪费重试，PUT 次数=%d", putCalls.Load())
		}
	})

	t.Run("405 non-conflict detailed status does not misreport ErrMergeConflict", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/4/merge"):
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"405 Method Not Allowed"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/4"):
				_, _ = w.Write([]byte(`{"iid":4,"state":"opened","merge_status":"can_be_merged","detailed_merge_status":"not_approved","has_conflicts":false,"diff_refs":{"base_sha":"aaa","head_sha":"bbb"}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		_, err := MergeReview(t.Context(), srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "tok"},
				Number: "4",
			},
		})
		if err == nil || errors.Is(err, ErrMergeConflict) {
			t.Fatalf("not_approved 不应误报 ErrMergeConflict，实际 err=%v", err)
		}
	})

	t.Run("405 checking respects context cancellation", func(t *testing.T) {
		gitlabMergeRetryBackoffs = []time.Duration{2 * time.Second}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"message":"405"}`))
				return
			}
			_, _ = w.Write([]byte(`{"iid":5,"state":"opened","detailed_merge_status":"checking","has_conflicts":false}`))
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := MergeReview(ctx, srv.Client(), MergeReviewRequest{
			Ref: ReviewRef{
				Ref:    Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "tok"},
				Number: "5",
			},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("期望超时取消错误，实际 err=%v", err)
		}
		if time.Since(start) > 800*time.Millisecond {
			t.Fatalf("退避等待未尊重 ctx.Done()，耗时 %v", time.Since(start))
		}
	})
}

func TestCloseReviewAllProviders(t *testing.T) {
	t.Run("gitlab close and 404 idempotent", func(t *testing.T) {
		var gotMethod, gotPath string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.EscapedPath()
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			if strings.HasSuffix(gotPath, "/99") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"iid":12,"state":"closed"}`))
		}))
		defer srv.Close()

		ref := ReviewRef{Ref: Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"}, Number: "12"}
		if err := CloseReview(t.Context(), srv.Client(), ref); err != nil {
			t.Fatalf("gitlab CloseReview failed: %v", err)
		}
		if gotMethod != http.MethodPut || gotPath != "/api/v4/projects/g%2Fd/merge_requests/12" || gotBody["state_event"] != "close" {
			t.Fatalf("unexpected gitlab close request: %s %s %v", gotMethod, gotPath, gotBody)
		}
		ref.Number = "99"
		if err := CloseReview(t.Context(), srv.Client(), ref); err != nil {
			t.Fatalf("gitlab CloseReview 404 must be idempotent: %v", err)
		}
	})

	t.Run("github close and 404 idempotent", func(t *testing.T) {
		var gotMethod, gotPath string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			if strings.HasSuffix(gotPath, "/99") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"number":7,"state":"closed"}`))
		}))
		defer srv.Close()

		ref := ReviewRef{Ref: Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}, Number: "7"}
		if err := CloseReview(t.Context(), srv.Client(), ref); err != nil {
			t.Fatalf("github CloseReview failed: %v", err)
		}
		if gotMethod != http.MethodPatch || gotPath != "/repos/o/r/pulls/7" || gotBody["state"] != "closed" {
			t.Fatalf("unexpected github close request: %s %s %v", gotMethod, gotPath, gotBody)
		}
		ref.Number = "99"
		if err := CloseReview(t.Context(), srv.Client(), ref); err != nil {
			t.Fatalf("github CloseReview 404 must be idempotent: %v", err)
		}
	})

	t.Run("gitee close and 404 idempotent", func(t *testing.T) {
		const token = "gitee-close-tok"
		var gotMethod, gotPath string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			if strings.HasSuffix(gotPath, "/99") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"number":3,"state":"closed"}`))
		}))
		defer srv.Close()

		client := newGiteeTestClient(t, srv, token)
		ref := ReviewRef{Ref: Ref{Provider: gitcred.GiteeProvider, Repo: "tombegin/i3-composer", Token: token}, Number: "3"}
		if err := CloseReview(t.Context(), client, ref); err != nil {
			t.Fatalf("gitee CloseReview failed: %v", err)
		}
		if gotMethod != http.MethodPatch || gotPath != "/api/v5/repos/tombegin/i3-composer/pulls/3" || gotBody["state"] != "closed" {
			t.Fatalf("unexpected gitee close request: %s %s %v", gotMethod, gotPath, gotBody)
		}
		ref.Number = "99"
		if err := CloseReview(t.Context(), client, ref); err != nil {
			t.Fatalf("gitee CloseReview 404 must be idempotent: %v", err)
		}
	})
}
