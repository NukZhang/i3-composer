package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	assetPath    = regexp.MustCompile(`^/assets/[A-Za-z0-9_.-]+$`)
	goalsPath    = regexp.MustCompile(`^/api/projects/[A-Za-z0-9_-]{1,64}/goals$`)
	sessionPath  = regexp.MustCompile(`^/api/sessions/[A-Z2-7]{26,64}(/events)?$`)
	dispatchRead = regexp.MustCompile(`^/api/dispatches/super-[A-Z2-7]{26,64}/decisions$`)
	dispatchSend = regexp.MustCompile(`^/api/dispatches/super-[A-Z2-7]{26,64}/messages$`)
)

func newGateway(password, ingress string) http.Handler {
	upstream := &url.URL{Scheme: "http", Host: strings.TrimPrefix(appURL, "http://")}
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
			ResponseHeaderTimeout: 10 * time.Second,
			IdleConnTimeout:       30 * time.Second,
		},
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(upstream)
			req.Out.Host = publicHost
			// 浏览器口令和外来身份头不进入 BFF。保留同源证据，由 BFF 再验证。
			req.Out.Header = make(http.Header)
			for _, name := range []string{"Accept", "Origin", "Sec-Fetch-Site", "Content-Type", "Last-Event-ID"} {
				if val := req.In.Header.Get(name); val != "" {
					req.Out.Header.Set(name, val)
				}
			}
			if cookie, err := req.In.Cookie("i3_sess"); err == nil {
				req.Out.AddCookie(cookie)
			}
			if trustedRoute(req.In.Method, req.In.URL.Path) {
				req.Out.Header.Set("X-I3-Session-Key", ingress)
				req.Out.Header.Set("X-I3-Session-Principal", principal)
				req.Out.Header.Set("X-I3-Session-Role", role)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			res.Header.Set("Cache-Control", "private, no-store")
			return nil
		},
	}
	passwordDigest := sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		// 固定 Host 将浏览器来源限定为这次演示的回环地址和端口。
		if r.Host != publicHost || r.URL.IsAbs() || r.URL.EscapedPath() != r.URL.Path ||
			r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		user, pass, ok := r.BasicAuth()
		digest := sha256.Sum256([]byte(pass))
		if !ok || user != "demo" || subtle.ConstantTimeCompare(passwordDigest[:], digest[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="i3 local conversation demo", charset="UTF-8"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/item-decisions" {
			origin := r.Header.Get("Origin")
			if (origin != "" && origin != "http://"+publicHost) || r.Header.Get("Sec-Fetch-Site") == "same-site" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			// 普通工作台会请求所有活跃单元的待办，演示只提供 Goal 和会话。
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !allowedRoute(r.Method, r.URL.Path) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			if r.Header.Get("Origin") != "http://"+publicHost || r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 100<<10)
			if r.URL.Path == "/api/role" && !fixedRole(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	})
}

func trustedRoute(method, path string) bool {
	switch method {
	case http.MethodGet:
		return path == "/api/projects" || goalsPath.MatchString(path) || sessionPath.MatchString(path) || dispatchRead.MatchString(path)
	case http.MethodPost:
		return goalsPath.MatchString(path) || dispatchSend.MatchString(path)
	}
	return false
}

func allowedRoute(method, path string) bool {
	if trustedRoute(method, path) {
		return true
	}
	switch method {
	case http.MethodGet:
		switch path {
		case "/", "/conversation", "/conversation/", "/favicon.ico",
			"/api/health", "/api/inbox", "/api/units", "/api/agents",
			"/api/notifications", "/api/brd", "/api/timeline/stream":
			return true
		}
		return assetPath.MatchString(path)
	case http.MethodPost:
		return path == "/api/role"
	}
	return false
}

func fixedRole(r *http.Request) bool {
	data, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(data) > 4096 {
		return false
	}
	var in struct{ Role string }
	if err := json.Unmarshal(data, &in); err != nil || in.Role != role {
		return false
	}
	body := `{"role":"` + role + `"}`
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	return true
}
