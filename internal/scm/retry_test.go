package scm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func setFastSCMRetryBackoffs(t *testing.T, backoffs []time.Duration) {
	t.Helper()
	orig := scmTransientRetryBackoffs
	scmTransientRetryBackoffs = backoffs
	t.Cleanup(func() { scmTransientRetryBackoffs = orig })
}

type fakeTimeoutError struct{}

func (fakeTimeoutError) Error() string   { return "dial tcp: i/o timeout" }
func (fakeTimeoutError) Timeout() bool   { return true }
func (fakeTimeoutError) Temporary() bool { return true }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type failingReadCloser struct {
	prefix []byte
	err    error
	sent   bool
}

func (f *failingReadCloser) Read(p []byte) (int, error) {
	if !f.sent && len(f.prefix) > 0 {
		f.sent = true
		n := copy(p, f.prefix)
		return n, nil
	}
	return 0, f.err
}

func (f *failingReadCloser) Close() error { return nil }

// TestDoRawRetriesTransientEOFAcrossHijackedConnections 模拟自建 GitLab 对 /repository/tree 前两次直接断连（EOF）、
// 第 3 次返回 200 的真实 TCP 场景，验证自动退避重试并成功返回树内容。
func TestDoRawRetriesTransientEOFAcrossHijackedConnections(t *testing.T) {
	setFastSCMRetryBackoffs(t, []time.Duration{5 * time.Millisecond, 10 * time.Millisecond})

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n <= 2 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not support Hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack failed: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"},{"path":"main.go","type":"blob"}]`))
	}))
	defer srv.Close()

	ref := Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02-project-review", Token: "glpat"}
	tr, err := Tree(t.Context(), srv.Client(), ref, "main")
	if err != nil {
		t.Fatalf("前两次瞬时 EOF 后第 3 次成功应通过重试恢复，实际失败：%v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("应重试至第 3 次成功，实际请求次数=%d", attempts.Load())
	}
	if tr.Files != 2 {
		t.Fatalf("应解析到 2 个文件，实际 %+v", tr)
	}
}

// TestCommitGitLabRetriesTransientTreeAndCommitEOFWithBodyRebuild 验证 GitLab Commit 链路：
// GET /repository/tree 遭遇两次 TCP 断连（EOF）与 POST /repository/commits 遭遇两次断连后，
// 均能自动重建请求体并完成提交。
func TestCommitGitLabRetriesTransientTreeAndCommitEOFWithBodyRebuild(t *testing.T) {
	setFastSCMRetryBackoffs(t, []time.Duration{5 * time.Millisecond, 10 * time.Millisecond})

	var treeAttempts, commitAttempts atomic.Int32
	var gotMessage string
	var gotActionCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.EscapedPath(), "/repository/tree"):
			if treeAttempts.Add(1) <= 2 {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"}]`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.EscapedPath(), "/repository/commits"):
			if commitAttempts.Add(1) <= 2 {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			var body struct {
				Message string `json:"commit_message"`
				Actions []struct {
					Action string `json:"action"`
					Path   string `json:"file_path"`
				} `json:"actions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("第 3 次重试的 POST 请求体应保持完整可解码：%v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			gotMessage = body.Message
			gotActionCount = len(body.Actions)
			_, _ = w.Write([]byte(`{"id":"sha-recovered-3"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:     Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "i3-products/pbc02", Token: "glpat"},
		Branch:  "main",
		Message: "同步交付源码",
		Files: map[string]string{
			"README.md": "# updated",
			"main.go":   "package main",
		},
	})
	if err != nil {
		t.Fatalf("GitLab Commit 遭遇瞬时 EOF 应自动重试成功：%v", err)
	}
	if sha != "sha-recovered-3" {
		t.Fatalf("sha = %q, want sha-recovered-3", sha)
	}
	if treeAttempts.Load() != 3 || commitAttempts.Load() != 3 {
		t.Fatalf("treeAttempts=%d commitAttempts=%d, want both 3", treeAttempts.Load(), commitAttempts.Load())
	}
	if gotMessage != "同步交付源码" || gotActionCount != 2 {
		t.Fatalf("重试重建的请求体不完整：msg=%q actions=%d", gotMessage, gotActionCount)
	}
}

// TestDoRetriesTransientTransportErrorKinds 覆盖 UnexpectedEOF（响应体读取中断）、
// connection reset by peer、broken pipe、HTTP/2 断流与 net.Error Timeout，
// 并验证超过最大重试次数（3 次）后按预期返回错误。
func TestDoRetriesTransientTransportErrorKinds(t *testing.T) {
	setFastSCMRetryBackoffs(t, []time.Duration{time.Millisecond, 2 * time.Millisecond})

	cases := []struct {
		name     string
		failResp func() (*http.Response, error)
	}{
		{
			name: "io.EOF",
			failResp: func() (*http.Response, error) {
				return nil, io.EOF
			},
		},
		{
			name: "io.ErrUnexpectedEOF during body read",
			failResp: func() (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       &failingReadCloser{prefix: []byte(`{"ok":`), err: io.ErrUnexpectedEOF},
				}, nil
			},
		},
		{
			name: "connection reset by peer",
			failResp: func() (*http.Response, error) {
				return nil, syscall.ECONNRESET
			},
		},
		{
			name: "broken pipe",
			failResp: func() (*http.Response, error) {
				return nil, syscall.EPIPE
			},
		},
		{
			name: "http2 client connection lost",
			failResp: func() (*http.Response, error) {
				return nil, errors.New("http2: client connection lost")
			},
		},
		{
			name: "net.Error timeout",
			failResp: func() (*http.Response, error) {
				return nil, fakeTimeoutError{}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/succeeds on 3rd attempt", func(t *testing.T) {
			var attempts atomic.Int32
			var retryClosed []bool
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				retryClosed = append(retryClosed, r.Close)
				if n <= 2 {
					return tc.failResp()
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				}, nil
			})}
			ref := Ref{Provider: "gitlab", BaseURL: "http://gitlab.local", Repo: "g/p", Token: "tok"}
			var out map[string]bool
			if err := ref.do(t.Context(), client, http.MethodGet, "http://gitlab.local/api/v4/projects/g%2Fp", nil, &out); err != nil {
				t.Fatalf("expected recovery on 3rd attempt, got err: %v", err)
			}
			if attempts.Load() != 3 || !out["ok"] {
				t.Fatalf("attempts=%d out=%+v", attempts.Load(), out)
			}
			if retryClosed[0] || !retryClosed[1] || !retryClosed[2] {
				t.Fatalf("首轮保持连接复用，重试应关闭复用连接(req.Close=true)，实际 %v", retryClosed)
			}
		})

		t.Run(tc.name+"/fails after 3 attempts", func(t *testing.T) {
			var attempts atomic.Int32
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return tc.failResp()
			})}
			ref := Ref{Provider: "gitlab", BaseURL: "http://gitlab.local", Repo: "g/p", Token: "tok"}
			var out map[string]bool
			if err := ref.do(t.Context(), client, http.MethodGet, "http://gitlab.local/api/v4/projects/g%2Fp", nil, &out); err == nil {
				t.Fatal("all 3 attempts failed, expected error")
			}
			if attempts.Load() != 3 {
				t.Fatalf("应严格限制最多尝试 3 次，实际 %d 次", attempts.Load())
			}
		})
	}
}

// TestDoDoesNotRetryDeterministic4xxErrors 验证所有确定性 4xx 业务错误绝不盲目重试。
func TestDoDoesNotRetryDeterministic4xxErrors(t *testing.T) {
	setFastSCMRetryBackoffs(t, []time.Duration{time.Millisecond, 2 * time.Millisecond})

	for _, status := range []int{
		http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusConflict,
		http.StatusUnprocessableEntity,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"deterministic client error"}`))
			}))
			defer srv.Close()

			ref := Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/p", Token: "tok"}
			_, _, err := ref.doRaw(t.Context(), srv.Client(), http.MethodGet, srv.URL+"/api/v4/projects/g%2Fp", nil)
			if err == nil {
				t.Fatalf("HTTP %d 必须返回错误", status)
			}
			if !hasHTTPStatus(err, status) {
				t.Fatalf("应保留 HTTP 状态码 %d，实际 err=%v", status, err)
			}
			if attempts.Load() != 1 {
				t.Fatalf("确定性 HTTP %d 错误不得重试，实际请求次数=%d", status, attempts.Load())
			}
		})
	}
}

// TestDoStopsImmediatelyOnContextCancel 验证 ctx 已取消或在退避等待期间取消时立即终止，不再发起多余重试。
func TestDoStopsImmediatelyOnContextCancel(t *testing.T) {
	t.Run("cancel during backoff sleep", func(t *testing.T) {
		setFastSCMRetryBackoffs(t, []time.Duration{5 * time.Second, 5 * time.Second})

		ctx, cancel := context.WithCancel(t.Context())
		var attempts atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempts.Add(1)
			// 首轮返回瞬时 EOF 后，在极短时间内取消 ctx，退避睡眠应立即中断。
			go func() {
				time.Sleep(15 * time.Millisecond)
				cancel()
			}()
			return nil, io.EOF
		})}

		start := time.Now()
		ref := Ref{Provider: "gitlab", BaseURL: "http://gitlab.local", Repo: "g/p", Token: "tok"}
		_, _, err := ref.doRaw(ctx, client, http.MethodGet, "http://gitlab.local/api/v4/projects/g%2Fp", nil)
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("退避等待被取消应返回 context.Canceled，实际 %v", err)
		}
		if attempts.Load() != 1 {
			t.Fatalf("退避期间 ctx 取消不得发起第 2 次请求，实际请求次数=%d", attempts.Load())
		}
		if elapsed > 1*time.Second {
			t.Fatalf("ctx 取消应立即唤醒退避计时器，实际耗时=%v", elapsed)
		}
	})

	t.Run("already canceled context makes zero requests", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var attempts atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return nil, io.EOF
		})}
		ref := Ref{Provider: "gitlab", BaseURL: "http://gitlab.local", Repo: "g/p", Token: "tok"}
		_, _, err := ref.doRaw(ctx, client, http.MethodGet, "http://gitlab.local/api/v4/projects/g%2Fp", nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("已取消的 ctx 应返回 context.Canceled，实际 %v", err)
		}
		if attempts.Load() != 0 {
			t.Fatalf("已取消的 ctx 不应发出网络请求，实际请求次数=%d", attempts.Load())
		}
	})

	t.Run("in-flight context cancel does not retry", func(t *testing.T) {
		setFastSCMRetryBackoffs(t, []time.Duration{time.Millisecond, 2 * time.Millisecond})

		ctx, cancel := context.WithCancel(t.Context())
		var attempts atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempts.Add(1)
			cancel()
			return nil, io.EOF
		})}
		ref := Ref{Provider: "gitlab", BaseURL: "http://gitlab.local", Repo: "g/p", Token: "tok"}
		_, _, err := ref.doRaw(ctx, client, http.MethodGet, "http://gitlab.local/api/v4/projects/g%2Fp", nil)
		if err == nil {
			t.Fatal("expected error when ctx canceled in flight")
		}
		if attempts.Load() != 1 {
			t.Fatalf("请求执行期间 ctx 取消不得重试，实际请求次数=%d", attempts.Load())
		}
	})
}
