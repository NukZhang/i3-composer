package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const scopeHeader = "X-Pilot-Scope"

var (
	messageIDPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)
	signaturePattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func (s scope) digest() string {
	return stable(s.AppID, s.Tenant, s.OpenID, s.ChatID, s.Project, s.Principal, s.Role)
}

func (s scope) goalRequest() string {
	return stable(s.digest(), "goal")
}

// 与 BFF 的 session-goal/v1 派生规则一致，旧试点卷和代理重启继续绑定同一会话。
func canonicalSession(s scope) session {
	principal := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s.Principal)))
	raw, _ := json.Marshal([]string{"session-goal/v1", s.Project, principal, s.goalRequest()})
	hash := sha256.Sum256(raw)
	id := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash[:])
	return session{ID: id, Dispatch: "super-" + id}
}

func cookieForRole(cookie, role string) bool {
	head, signature, ok := strings.Cut(cookie, ".")
	return ok && head == base64.RawURLEncoding.EncodeToString([]byte(role)) && signaturePattern.MatchString(signature)
}

type pilotProxy struct {
	base, secrets, ingress string
	scope                  scope
	session                session
	client                 *http.Client
}

func newPilotProxy(base, secrets string, s scope, ingress string) *pilotProxy {
	return &pilotProxy{base: base, secrets: secrets, ingress: ingress, scope: s,
		session: canonicalSession(s), client: newPilotClient(1650 * time.Millisecond)}
}

func (p *pilotProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && r.RequestURI == "/ready" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Header.Get(scopeHeader) != p.scope.digest() || r.URL.IsAbs() || r.URL.EscapedPath() != r.URL.Path {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	lease, err := readLease(p.secrets, p.scope, time.Now())
	if err != nil || !cookieForRole(lease.Cookie, p.scope.Role) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet && r.RequestURI == "/lease" {
		_ = json.NewEncoder(w).Encode(leaseWindow{Expires: lease.Expires})
		return
	}
	upstreamPath := r.URL.Path
	preflight := r.Method == http.MethodGet && r.RequestURI == "/preflight"
	body, query, ok := p.route(w, r)
	if preflight {
		// 使用与受管签发工具相同的只读接口，首个 Session 尚未建立时也可核验。
		upstreamPath, ok = "/api/projects/"+p.scope.Project+"/goals", true
	}
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), lease.Expires)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, p.base+upstreamPath+query, bytes.NewReader(body))
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	// 重新构造出站请求。来路身份、Host、Cookie 和 Origin 均不参与 BFF 认证。
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-I3-Session-Key", p.ingress)
	req.Header.Set("X-I3-Session-Principal", p.scope.Principal)
	req.Header.Set("X-I3-Session-Role", p.scope.Role)
	req.AddCookie(&http.Cookie{Name: "i3_sess", Value: lease.Cookie})
	if r.Method == http.MethodPost {
		req.Header.Set("Origin", p.base)
	}
	// 体积检查后重新读回租约，撤销或更换时禁止发出这次调用。
	current, err := readLease(p.secrets, p.scope, time.Now())
	if err != nil || !current.same(lease) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	result, err := p.client.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer result.Body.Close()
	if result.StatusCode >= 300 && result.StatusCode < 400 {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	payload, err := io.ReadAll(io.LimitReader(result.Body, (2<<20)+1))
	if err != nil || len(payload) > 2<<20 {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	current, err = readLease(p.secrets, p.scope, time.Now())
	if err != nil || !current.same(lease) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if preflight {
		var goals struct{ Goals []json.RawMessage }
		if result.StatusCode == http.StatusForbidden || result.StatusCode == http.StatusNotFound {
			w.WriteHeader(http.StatusForbidden)
		} else if result.StatusCode != http.StatusOK || json.Unmarshal(payload, &goals) != nil || goals.Goals == nil {
			w.WriteHeader(http.StatusBadGateway)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	w.WriteHeader(result.StatusCode)
	_, _ = w.Write(payload)
}

func (p *pilotProxy) route(w http.ResponseWriter, r *http.Request) ([]byte, string, bool) {
	path := r.URL.Path
	dispatch := "/api/dispatches/" + p.session.Dispatch
	if r.Method == http.MethodGet {
		if path == dispatch+"/decisions" && r.URL.RawQuery == "" {
			return nil, "", true
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		if path == "/api/sessions/"+p.session.ID+"/events" && err == nil && len(query) == 2 &&
			len(query["after"]) == 1 && len(query["after"][0]) <= 1024 &&
			len(query["limit"]) == 1 && query.Get("limit") == "25" {
			return nil, "?" + query.Encode(), true
		}
		return nil, "", false
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" {
		return nil, "", false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if err != nil {
		return nil, "", false
	}
	switch path {
	case "/api/projects/" + p.scope.Project + "/goals":
		var body struct {
			RequestID string `json:"requestId"`
		}
		return data, "", decode(data, &body) == nil && body.RequestID == p.scope.goalRequest()
	case dispatch + "/messages":
		var body struct{ MessageID, Text string }
		return data, "", decode(data, &body) == nil && messageIDPattern.MatchString(body.MessageID) &&
			len(body.Text) <= 4096 && utf8.ValidString(body.Text) && strings.TrimSpace(body.Text) != ""
	}
	id, ok := strings.CutPrefix(path, dispatch+"/decisions/")
	id, resolve := strings.CutSuffix(id, "/resolve")
	if !ok || !resolve || !decisionIDPattern.MatchString(id) {
		return nil, "", false
	}
	var body struct{ Resolution, Reason string }
	return data, "", decode(data, &body) == nil && (body.Resolution == "approved" || body.Resolution == "rejected") &&
		utf8.ValidString(body.Reason) && strings.TrimSpace(body.Reason) != "" && utf8.RuneCountInString(body.Reason) <= 500
}

func runProxy(secrets string) error {
	s, err := loadScope(secrets)
	ingress, keyErr := privateFile(secrets, "ingress-key")
	if err != nil || keyErr != nil || len(strings.TrimSpace(string(ingress))) < 32 {
		return errors.New("试点代理授权配置不可用")
	}
	server := &http.Server{Addr: ":8081", Handler: newPilotProxy("http://app:8080", secrets, s, strings.TrimSpace(string(ingress))),
		ReadHeaderTimeout: time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, MaxHeaderBytes: 8 << 10}
	if err := server.ListenAndServe(); err != nil {
		return errors.New("试点代理无法监听")
	}
	return nil
}
