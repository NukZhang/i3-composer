package gitlab

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxReply = 4 << 20

var ownedRef = regexp.MustCompile(`^i3-sit-[a-zA-Z0-9_-]{1,200}$`)

// Client 将 SIT 操作约束在一个受管 GitLab 项目中。
type Client struct {
	projectURL string
	token      string
	http       *http.Client
	startMu    sync.Mutex
}

func New(baseURL string, project int64, token string, hc *http.Client) (*Client, error) {
	base, err := url.Parse(baseURL)
	if err != nil || !validWebURL(base) || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || project <= 0 || !validToken(token) {
		return nil, errors.New("GitLab 地址、项目 ID 或访问令牌无效")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	// PRIVATE-TOKEN 是自定义请求头，Go 的默认重定向策略可能将它转发到其他域。
	transport := &http.Client{
		Transport: hc.Transport,
		Timeout:   hc.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	prefix := strings.TrimRight(base.String(), "/")
	if !strings.HasSuffix(prefix, "/api/v4") {
		prefix += "/api/v4"
	}
	return &Client{projectURL: prefix + "/projects/" + strconv.FormatInt(project, 10), token: token, http: transport}, nil
}

func validWebURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func validToken(token string) bool {
	return token != "" && strings.IndexFunc(token, func(r rune) bool { return r < '!' || r > '~' }) < 0
}

type statusError struct{ code int }

func (e statusError) Error() string { return fmt.Sprintf("GitLab API 返回 HTTP %d", e.code) }

type permanentError string

func (e permanentError) Error() string { return string(e) }

// IsPermanent 区分已证实的失败与仍需查询 GitLab 的请求。
func IsPermanent(err error) bool {
	var permanent permanentError
	if errors.As(err, &permanent) {
		return true
	}
	var status statusError
	if !errors.As(err, &status) {
		return false
	}
	switch status.code {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooEarly, http.StatusTooManyRequests:
		return false
	}
	return status.code >= 300 && status.code < 500
}

func reconciliationError(createErr, lookupErr error) error {
	// 一次读取被拒绝不能证明先前的未知写入失败。仍可使用查到的内容冲突证据。
	var status statusError
	if createErr != nil && !IsPermanent(createErr) && errors.As(lookupErr, &status) {
		return createErr
	}
	return lookupErr
}

func (c *Client) request(ctx context.Context, method, endpoint string, q url.Values, body, result any) (http.Header, error) {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, errors.New("无法编码 GitLab API 请求")
		}
		payload = bytes.NewReader(data)
	}
	address := c.projectURL + endpoint
	if len(q) > 0 {
		address += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, payload)
	if err != nil {
		return nil, errors.New("无法构造 GitLab API 请求")
	}
	req.Header.Set("PRIVATE-TOKEN", c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// 跳过来自代理和服务端的原始错误文案，避免其中的地址或凭据进入账本。
		return nil, errors.New("GitLab API 请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, statusError{resp.StatusCode}
	}
	if result != nil {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
		if err != nil || len(data) > maxReply || json.Unmarshal(data, result) != nil {
			return nil, errors.New("GitLab API 响应无效")
		}
	}
	return resp.Header, nil
}

func validHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
