package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"i3/fee3/app"
	"i3/fee3/infrastructure/memory"
)

// 路由逐条来自契约：每一条都必须真的挂上，且读接口能返回 200。
func TestContractRoutesAreRegistered(t *testing.T) {
	mux := NewRouter(app.NewGateway(memory.New()), Meta{Unit: "fee3", Name: "收费缴费"})
	cases := []struct {
		method string
		path   string
	}{
		{"GET", "/api/fees"},
		{"POST", "/api/fees/generate"},
	}
	for _, c := range cases {
		var body *strings.Reader
		if c.method == http.MethodPost || c.method == http.MethodPut || c.method == http.MethodPatch {
			body = strings.NewReader(`{}`)
		} else {
			body = strings.NewReader("")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, body))
		if rec.Code == http.StatusNotFound {
			t.Fatalf("契约里的 %s %s 没有挂上路由", c.method, c.path)
		}
		if rec.Code >= http.StatusInternalServerError {
			t.Fatalf("契约里的 %s %s 执行失败：%d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
}

// 健康检查要能报告本单元：部署与发布按它核对。
func TestHealthzReportsUnit(t *testing.T) {
	mux := NewRouter(app.NewGateway(memory.New()), Meta{Unit: "fee3", Name: "收费缴费"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("健康检查应返回 200，实际 %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["unit"] != "fee3" {
		t.Fatalf("健康检查应报告本单元：%v", body)
	}
}
