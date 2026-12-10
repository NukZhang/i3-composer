package gitcred

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const GiteeProvider = "gitee"
const GiteeAPIBase = "https://gitee.com/api/v5"

var ErrGiteeReadOnly = errors.New("Gitee 目前仅支持公开仓库的静态读取")

// GiteeGET 用凭据请求固定的官方 HTTPS 接口，令牌只放在 Authorization 头中。
func GiteeGET(ctx context.Context, client *http.Client, endpoint, token string) (*http.Response, error) {
	return giteeRequest(ctx, client, http.MethodGet, endpoint, token, nil)
}

// GiteeCreatePullRequest 只开放同仓库 PR 的创建端点，沿用固定 HTTPS 与凭据传输边界。
func GiteeCreatePullRequest(ctx context.Context, client *http.Client, endpoint, token string, form url.Values) (*http.Response, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.RawQuery != "" || u.ForceQuery || form.Has("access_token") {
		return nil, errors.New("Gitee PR 地址无效")
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/api/v5/repos/"), "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] != "pulls" || !strings.HasPrefix(u.Path, "/api/v5/repos/") {
		return nil, errors.New("Gitee PR 地址无效")
	}
	return giteeRequest(ctx, client, http.MethodPost, endpoint, token, strings.NewReader(form.Encode()))
}

func giteeRequest(ctx context.Context, client *http.Client, method, endpoint, token string, body io.Reader) (*http.Response, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host != "gitee.com" || u.User != nil || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/api/v5/") || u.Query().Has("access_token") {
		return nil, errors.New("Gitee 请求地址无效")
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("Gitee 凭据为空")
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, errors.New("Gitee 请求无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		// 创建没有平台幂等键，重用连接出错时也不能自动重放 POST。
		req.GetBody = nil
	}
	// 默认客户端会跟随重定向，包括目标是同域时。固定端点只接受首个响应。
	locked := http.Client{Timeout: 15 * time.Second}
	if client != nil {
		locked.Transport = client.Transport
		if client.Timeout > 0 {
			locked.Timeout = client.Timeout
		}
	}
	locked.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := locked.Do(req)
	if err != nil {
		return nil, errors.New("Gitee 请求失败，请检查网络或凭据")
	}
	return resp, nil
}
