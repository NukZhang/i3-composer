package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

var errUpstream = errors.New("i3 试点接口未确认")

type backend struct {
	base   string
	scope  scope
	client *http.Client
}

func newPilotClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func newBackend(base string, scope scope) backend {
	return backend{base: base, scope: scope, client: newPilotClient(1800 * time.Millisecond)}
}

func (b backend) check(ctx context.Context, path string) error {
	status, err := b.call(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return errUpstream
	}
	return nil
}

type leaseWindow struct {
	Expires time.Time `json:"expires_at"`
}

func (b backend) lease(ctx context.Context) (time.Time, error) {
	var out leaseWindow
	status, err := b.call(ctx, http.MethodGet, "/lease", nil, &out)
	if err != nil {
		return time.Time{}, err
	}
	if status != http.StatusOK || !out.Expires.After(time.Now()) {
		return time.Time{}, errGrant
	}
	return out.Expires, nil
}

func (b backend) call(ctx context.Context, method, path string, in, out any) (int, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return 0, errUpstream
	}
	var body io.Reader
	if in != nil {
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, body)
	if err != nil {
		return 0, errUpstream
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(scopeHeader, b.scope.digest())
	resp, err := b.client.Do(req)
	if err != nil {
		return 0, errUpstream
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, errGrant
	}
	if out != nil && resp.StatusCode == http.StatusConflict {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(out)
	} else if out != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out) != nil {
			return resp.StatusCode, errUpstream
		}
	}
	return resp.StatusCode, nil
}

type sessionEvent struct {
	ID      string
	Type    string
	Data    map[string]string
	Unknown bool
}

func renderEvent(event sessionEvent) string {
	d := event.Data
	switch event.Type {
	case "text":
		if d["speaker"] == "superagent" {
			return d["text"]
		}
	case "tool":
		return "工具 " + d["name"] + " · " + d["state"]
	case "artifact":
		return "制品 " + d["kind"] + " · " + d["digest"]
	case "decision":
		state := d["state"]
		if state == "resolved" {
			switch level, resolution := d["level"], d["resolution"]; {
			case level == "L0" && resolution == "auto":
				state = "自动结论"
			case level == "L1" && resolution == "continued":
				state = "到期继续"
			case level == "L2" && resolution == "approved":
				state = "批准"
			case level == "L2" && resolution == "rejected":
				state = "驳回"
			default:
				state = "已拍板 · 结论判不了"
			}
		}
		return "拍板 " + d["decisionId"] + " · " + d["level"] + " · " + state
	case "error":
		if event.Unknown {
			return "判不了 · " + d["code"]
		}
		return "执行失败 · " + d["code"]
	}
	return ""
}
