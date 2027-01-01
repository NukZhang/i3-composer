package observability

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestObservabilityClientProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status/runtimeinfo":
			if r.Header.Get("Authorization") != "Bearer sensitive" {
				t.Error("Bearer 认证缺失")
			}
			fmt.Fprint(w, `{"status":"success"}`)
		case "/api/v1/status/buildinfo":
			fmt.Fprint(w, `{"data":{"version":"3.2.1"}}`)
		case "/api/health":
			http.Redirect(w, r, "/leak", 302)
		case "/ready":
			<-r.Context().Done()
		default:
			t.Error("不应重定向")
		}
	}))
	defer srv.Close()
	c := Client{HTTP: srv.Client(), Timeout: time.Second}
	e := domain.ObsEndpoint{Enabled: true, BaseURL: srv.URL, AuthType: "bearer"}
	if r := c.Probe(t.Context(), "prometheus", e, "sensitive"); !r.OK || r.Version != "3.2.1" {
		t.Fatal(r)
	}
	if r := c.Probe(t.Context(), "grafana", e, "sensitive"); r.OK || r.Error != "HTTP 302" {
		t.Fatal(r)
	}
	c.Timeout = 50 * time.Millisecond
	if r := c.Probe(t.Context(), "loki", e, "sensitive"); r.OK || r.Error != "请求超时" {
		t.Fatal(r)
	}
}
