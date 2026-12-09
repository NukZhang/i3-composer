package gitcred

import (
	"context"
	"errors"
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
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host != "gitee.com" || u.User != nil || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/api/v5/") || u.Query().Has("access_token") {
		return nil, errors.New("Gitee 请求地址无效")
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("Gitee 凭据为空")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("Gitee 请求无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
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
