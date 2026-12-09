package gitcred

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type giteeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f giteeRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGiteeCredentialChecksOnlyFixedUserEndpoint(t *testing.T) {
	const token = "synthetic-gitee-private-value"
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"ok", 200, `{"id":42}`},
		{"not a user", 200, `{}`},
		{"redirect", 302, token},
		{"denied", 403, token},
		{"network", 0, token},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != GiteeAPIBase+"/user" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
					t.Fatal("请求证据、认证位置或目标域不符")
				}
				if tc.status == 0 {
					return nil, errors.New(token)
				}
				return &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Location": {"https://gitee.com/api/v5/elsewhere"}},
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				}, nil
			})}
			err := TestConnection(t.Context(), client, GiteeProvider, "", token)
			if (err == nil) != (tc.name == "ok") || (err != nil && strings.Contains(err.Error(), token)) || calls != 1 {
				t.Fatal("连接验证、重定向或错误脱敏结果不符")
			}
			if err := TestConnection(t.Context(), client, GiteeProvider, "https://elsewhere.invalid", token); err == nil || calls != 1 {
				t.Fatal("自定义 API 地址不应产生请求")
			}
		})
	}
}
