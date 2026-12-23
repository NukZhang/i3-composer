package bff

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSPACacheControlHeaders 锁住 SPA 入口 HTML 禁缓存与带哈希静态资源不误伤的契约（Gitee #IL5F7T）。
func TestSPACacheControlHeaders(t *testing.T) {
	dir := t.TempDir()
	const indexBody = "<!doctype html><html><body><div id=\"app\"></div></body></html>"
	const assetJS = "console.log('bundle-v2');"
	const assetCSS = "body{color:#111}"

	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(indexBody), 0644); err != nil {
		t.Fatal(err)
	}
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "index-abc123.js"), []byte(assetJS), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "index-abc123.css"), []byte(assetCSS), 0644); err != nil {
		t.Fatal(err)
	}

	h := spa(http.Dir(dir))

	// 入口 HTML 与 SPA 前端路由回落必须下发禁缓存头，防止升级后浏览器继续沿用旧 index.html。
	for _, reqPath := range []string{"/", "/index.html", "/plan", "/project/example", "/conversation"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, reqPath, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s 状态码 = %d，期望 200", reqPath, rec.Code)
			continue
		}
		if rec.Body.String() != indexBody {
			t.Errorf("GET %s 返回正文不是 index.html：%q", reqPath, rec.Body.String())
		}
		cc := strings.ToLower(rec.Header().Get("Cache-Control"))
		if !strings.Contains(cc, "no-cache") || !strings.Contains(cc, "no-store") || !strings.Contains(cc, "must-revalidate") {
			t.Errorf("GET %s 缺少禁缓存 Cache-Control，实际 %q", reqPath, rec.Header().Get("Cache-Control"))
		}
	}

	// /assets/* 带内容哈希静态文件不得被误加 no-cache / no-store。
	for _, tc := range []struct {
		path string
		body string
	}{
		{path: "/assets/index-abc123.js", body: assetJS},
		{path: "/assets/index-abc123.css", body: assetCSS},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s 状态码 = %d，期望 200", tc.path, rec.Code)
			continue
		}
		if rec.Body.String() != tc.body {
			t.Errorf("GET %s 正文不匹配：%q", tc.path, rec.Body.String())
		}
		cc := strings.ToLower(rec.Header().Get("Cache-Control"))
		if strings.Contains(cc, "no-cache") || strings.Contains(cc, "no-store") {
			t.Errorf("GET %s 静态资源不应携带 no-cache/no-store，实际 %q", tc.path, rec.Header().Get("Cache-Control"))
		}
	}

	// 未匹配的 /api/* 路径仍必须返回 404 JSON，不回落到 index.html。
	apiRec := httptest.NewRecorder()
	h.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	if apiRec.Code != http.StatusNotFound {
		t.Errorf("GET /api/does-not-exist 状态码 = %d，期望 404", apiRec.Code)
	}
	if !strings.Contains(apiRec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("GET /api/does-not-exist 应返回 JSON，实际 Content-Type=%q", apiRec.Header().Get("Content-Type"))
	}
}
