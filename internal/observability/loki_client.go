package observability

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
)

var label = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
var ErrQuery = errors.New("查询参数无效")
var errUpstream = errors.New("监控查询失败或响应超限")

type QueryClient struct {
	Endpoint domain.ObsEndpoint
	Secret   string
}

// 禁止跟随跳转，错误中不回显地址、认证信息或上游响应。
func (c QueryClient) get(ctx context.Context, path string, args url.Values, dst any) error {
	e := c.Endpoint
	if !e.Enabled {
		return errUpstream
	}
	req, err := http.NewRequestWithContext(ctx, "GET", e.BaseURL+path+"?"+args.Encode(), nil)
	if err != nil {
		return errUpstream
	}
	switch e.AuthType {
	case "basic":
		req.SetBasicAuth(e.Username, c.Secret)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	if e.TenantHeader != "" {
		req.Header.Set("X-Scope-OrgID", e.TenantHeader)
	}
	hc := http.Client{CheckRedirect: noRedirect}
	if e.TLSInsecureSkip {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		defer tr.CloseIdleConnections()
		hc.Transport = tr
	}
	resp, err := hc.Do(req)
	if err != nil {
		return errUpstream
	}
	defer resp.Body.Close()
	const maxBody = 2 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || resp.StatusCode != 200 || len(b) > maxBody || json.Unmarshal(b, dst) != nil {
		return errUpstream
	}
	return nil
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type LogEntry struct {
	Timestamp string            `json:"timestamp"`
	Labels    map[string]string `json:"labels"`
	Line      string            `json:"line"`
	ns        int64
}

func (c QueryClient) Logs(ctx context.Context, proj, env string, q url.Values) ([]LogEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if !label.MatchString(proj) || !label.MatchString(env) {
		return nil, ErrQuery
	}
	expr := fmt.Sprintf(`{ginloop_project=%q,ginloop_env=%q`, proj, env)
	for _, k := range []string{"unit", "level"} {
		if v := q.Get(k); v != "" {
			if !label.MatchString(v) {
				return nil, ErrQuery
			}
			if k == "unit" {
				k = "ginloop_unit"
			}
			expr += "," + k + "=" + strconv.Quote(v)
		}
	}
	expr += "}"
	if term := q.Get("q"); term != "" {
		if !utf8.ValidString(term) || utf8.RuneCountInString(term) > 256 {
			return nil, ErrQuery
		}
		expr += " |= " + strconv.Quote(term)
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, ErrQuery
		}
		limit = min(n, 500)
	}
	args := url.Values{"query": {expr}, "limit": {strconv.Itoa(limit)}, "direction": {"backward"}}
	for _, k := range []string{"start", "end"} {
		if v := q.Get(k); v != "" {
			args.Set(k, v)
		}
	}
	var data struct {
		Status string
		Data   struct {
			Result []struct {
				Stream map[string]string
				Values [][]json.RawMessage
			}
		}
	}
	if c.get(ctx, "/loki/api/v1/query_range", args, &data) != nil || data.Status != "success" || data.Data.Result == nil {
		return nil, errUpstream
	}
	out := []LogEntry{}
	for _, s := range data.Data.Result {
		if s.Stream["ginloop_project"] != proj || s.Stream["ginloop_env"] != env {
			return nil, errUpstream
		}
		for _, v := range s.Values {
			row := LogEntry{Labels: s.Stream}
			if len(v) < 2 || json.Unmarshal(v[0], &row.Timestamp) != nil || json.Unmarshal(v[1], &row.Line) != nil {
				return nil, errUpstream
			}
			n, err := strconv.ParseInt(row.Timestamp, 10, 64)
			if err != nil {
				return nil, errUpstream
			}
			row.ns = n
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ns > out[j].ns })
	return out[:min(limit, len(out))], nil
}
