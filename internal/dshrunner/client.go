package dshrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type Client struct {
	url   string
	token string
	http  *http.Client
	store *artifacts.Store
}

func NewClient(endpoint, token string, store *artifacts.Store) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "http" && u.Scheme != "https") || len(token) < 24 || store == nil {
		return nil, fmt.Errorf("DSH Runner 需要私有 HTTP 地址、至少 24 字节的令牌和制品库")
	}
	return &Client{
		url: strings.TrimRight(u.String(), "/") + "/v1/run", token: token, store: store,
		http: &http.Client{Timeout: RunTimeout + time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (c *Client) run(ctx context.Context, input request) (response, error) {
	if err := input.validate(); err != nil {
		return response{}, err
	}
	data, err := json.Marshal(input)
	if err != nil || len(data) > maxRequest {
		return response{}, fmt.Errorf("DSH 执行请求过大或无法编码")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(data))
	if err != nil {
		return response{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return response{}, fmt.Errorf("DSH 隔离执行器不可达：%w", err)
	}
	defer res.Body.Close()
	var out response
	if err := decodeOne(io.LimitReader(res.Body, maxResponse+1), &out); err != nil {
		return out, fmt.Errorf("DSH 执行器返回无效结果（HTTP %d）", res.StatusCode)
	}
	if out.Error != "" {
		return out, fmt.Errorf("%s", out.Error)
	}
	if res.StatusCode != http.StatusOK || out.Sandbox == "" {
		return out, fmt.Errorf("DSH 执行器未提供容器证据（HTTP %d）", res.StatusCode)
	}
	return out, nil
}

func (c *Client) Implement(ctx context.Context, approved wf.CodingRequest) (wf.CodingResult, error) {
	out, err := c.run(ctx, request{Operation: "implement", Approved: &approved})
	if err != nil {
		return wf.CodingResult{}, err
	}
	if out.Coding == nil || out.Coding.Model != Model || out.Coding.Version != Version || len(out.Coding.Files) == 0 {
		return wf.CodingResult{}, fmt.Errorf("DSH 源码或模型版本证据不完整")
	}
	if err := validateFiles(out.Coding.Files); err != nil {
		return wf.CodingResult{}, err
	}
	out.Coding.Sandbox = out.Sandbox
	return *out.Coding, nil
}

func (c *Client) Test(ctx context.Context, files map[string]string) (wf.TestOut, error) {
	out, err := c.run(ctx, request{Operation: "test", Files: files})
	if out.Test == nil {
		if err == nil {
			err = fmt.Errorf("隔离容器没有返回测试结果")
		}
		return wf.TestOut{}, err
	}
	out.Test.Sandbox = out.Sandbox
	return *out.Test, err
}

func (c *Client) Build(ctx context.Context, files map[string]string) (wf.BuildOut, error) {
	out, err := c.run(ctx, request{Operation: "build", Files: files})
	if err != nil {
		return wf.BuildOut{}, err
	}
	if len(out.Binary) == 0 {
		return wf.BuildOut{}, fmt.Errorf("隔离容器没有返回构建制品")
	}
	digest, size, err := c.store.PutIsolated(out.Binary)
	if err != nil {
		return wf.BuildOut{}, err
	}
	return wf.BuildOut{Digest: digest, Size: size, Binary: true, Detail: out.Detail, Sandbox: out.Sandbox}, nil
}
