// Package observability 负责组件健康探测与监控同步，不持久化请求或响应原文。
package observability

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type Client struct {
	HTTP    *http.Client
	Timeout time.Duration
}
type Result struct {
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Version   string `json:"version"`
	Error     string `json:"error,omitempty"`
}
type status struct {
	Status   string
	Database string
	Version  string
	Data     struct{ Version string }
}

var versionPattern = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+){1,3}([-+][a-zA-Z0-9.-]+)?$`)

func (c Client) Probe(ctx context.Context, name string, e domain.ObsEndpoint, secret string) (out Result) {
	start := time.Now()
	defer func() { out.LatencyMs = time.Since(start).Milliseconds() }()
	path := map[string]string{"prometheus": "/api/v1/status/runtimeinfo", "grafana": "/api/health", "loki": "/ready"}[name]
	if path == "" || !e.Enabled {
		out.Error = "端点未启用"
		return
	}
	if c.Timeout <= 0 {
		c.Timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	client, closeClient := c.httpClient(e)
	defer closeClient()
	get := func(path string) ([]byte, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.BaseURL+path, nil)
		if err != nil {
			return nil, "地址无效"
		}
		switch e.AuthType {
		case "basic":
			req.SetBasicAuth(e.Username, secret)
		case "bearer":
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		if name == "loki" && e.TenantHeader != "" {
			req.Header.Set("X-Scope-OrgID", e.TenantHeader)
		}
		resp, err := client.Do(req)
		if err != nil {
			var dns *net.DNSError
			var cert *tls.CertificateVerificationError
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				return nil, "请求超时"
			case errors.As(err, &dns):
				return nil, "DNS 解析失败"
			case errors.As(err, &cert):
				return nil, "TLS 证书校验失败"
			default:
				return nil, "连接失败"
			}
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if err != nil || len(b) > 65536 {
			return nil, "响应读取失败或超过限制"
		}
		return b, ""
	}
	b, reason := get(path)
	if reason != "" {
		out.Error = reason
		return
	}
	var st status
	if name == "loki" {
		if strings.TrimSpace(string(b)) != "ready" {
			out.Error = "Loki 未就绪"
			return
		}
	} else if json.Unmarshal(b, &st) != nil || name == "prometheus" && st.Status != "success" || name == "grafana" && st.Database != "ok" {
		out.Error = "健康响应异常"
		return
	}
	out.OK = true
	// runtimeinfo 和 ready 通常不含版本，补查失败仍保留实测健康结论。
	if st.Version == "" && st.Data.Version == "" && name != "grafana" {
		path = "/api/v1/status/buildinfo"
		if name == "loki" {
			path = "/loki/api/v1/status/buildinfo"
		}
		if data, errText := get(path); errText == "" {
			var build status
			if json.Unmarshal(data, &build) == nil {
				st = build
			}
		}
	}
	for _, v := range []string{st.Version, st.Data.Version} {
		if versionPattern.MatchString(v) && len(v) <= 64 && (secret == "" || !strings.Contains(v, secret)) {
			out.Version = v
			break
		}
	}
	return
}

func (c Client) httpClient(e domain.ObsEndpoint) (*http.Client, func()) {
	var client http.Client
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if e.TLSInsecureSkip {
		tr := client.Transport
		if tr == nil {
			tr = http.DefaultTransport
		}
		if base, ok := tr.(*http.Transport); ok {
			clone := base.Clone()
			if clone.TLSClientConfig == nil {
				clone.TLSClientConfig = &tls.Config{}
			}
			clone.TLSClientConfig.InsecureSkipVerify = true // 仅本次探测，不能改动共享 Transport。
			client.Transport = clone
			return &client, clone.CloseIdleConnections
		}
	}
	return &client, func() {}
}
