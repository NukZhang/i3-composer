package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/bff"
)

func TestDefaultProjectGoalsRemainForbidden(t *testing.T) {
	h := bff.NewServer(nil, nil, bff.NewSessions([]byte("il1o7n-default-test-session-key")), "").Handler()
	sign := httptest.NewRequest(http.MethodPost, "/api/role", strings.NewReader(`{"role":"BA"}`))
	signed := httptest.NewRecorder()
	h.ServeHTTP(signed, sign)
	cookies := signed.Result().Cookies()
	if signed.Code != http.StatusOK || len(cookies) != 1 {
		t.Fatal("默认 BFF 未通过正常入口签发角色")
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/api/projects/il1o7n-demo/goals", strings.NewReader(`{"requestId":"default"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookies[0])
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != http.StatusForbidden {
			t.Errorf("%s 默认 Goal 权限 = %d，期望 403", method, out.Code)
		}
	}
}
