package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayKeepsItemDecisionsLocal(t *testing.T) {
	const endpoint = "/api/item-decisions"
	const password = "演示验证口令"
	gateway := newGateway(password, "unused-ingress-key")
	if allowedRoute(http.MethodGet, endpoint) || trustedRoute(http.MethodGet, endpoint) {
		t.Fatal("工作项决策路径不能加入 BFF 转发或信任头名单")
	}

	tests := []struct {
		name, method, target, host, origin, fetchSite string
		auth                                          bool
		want                                          int
	}{
		{"有口令的同源 GET", http.MethodGet, endpoint, publicHost, "http://" + publicHost, "same-origin", true, http.StatusNoContent},
		{"普通 GET 不带来源头", http.MethodGet, endpoint, publicHost, "", "", true, http.StatusNoContent},
		{"匿名", http.MethodGet, endpoint, publicHost, "", "", false, http.StatusUnauthorized},
		{"跨站", http.MethodGet, endpoint, publicHost, "", "cross-site", true, http.StatusForbidden},
		{"同站不同源", http.MethodGet, endpoint, publicHost, "", "same-site", true, http.StatusForbidden},
		{"跨源", http.MethodGet, endpoint, publicHost, "http://localhost:18797", "", true, http.StatusForbidden},
		{"其他 Host", http.MethodGet, endpoint, "localhost:18797", "", "", true, http.StatusForbidden},
		{"绝对地址", http.MethodGet, "http://" + publicHost + endpoint, publicHost, "", "", true, http.StatusForbidden},
		{"编码路径", http.MethodGet, "/api/item%2Ddecisions", publicHost, "", "", true, http.StatusForbidden},
		{"子路径", http.MethodGet, endpoint + "/extra", publicHost, "", "", true, http.StatusForbidden},
		{"POST", http.MethodPost, endpoint, publicHost, "http://" + publicHost, "", true, http.StatusForbidden},
		{"HEAD", http.MethodHead, endpoint, publicHost, "", "", true, http.StatusForbidden},
		{"OPTIONS", http.MethodOptions, endpoint, publicHost, "", "", true, http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			if tc.auth {
				req.SetBasicAuth("demo", password)
			}
			out := httptest.NewRecorder()
			gateway.ServeHTTP(out, req)
			if out.Code != tc.want || out.Body.Len() != 0 {
				t.Fatalf("得到 HTTP %d 和 %d 字节，期望 HTTP %d 无正文", out.Code, out.Body.Len(), tc.want)
			}
			if out.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal("响应须保留网关的私有缓存约束")
			}
			if tc.want == http.StatusUnauthorized && !strings.HasPrefix(out.Header().Get("WWW-Authenticate"), "Basic ") {
				t.Fatal("匿名请求须收到口令挑战")
			}
		})
	}
}
