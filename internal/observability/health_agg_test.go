package observability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestHealthAgg(t *testing.T) {
	var high, empty atomic.Bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expr := r.URL.Query().Get("query")
		if !strings.Contains(expr, `ginloop_project="p",ginloop_env="SIT"`) {
			t.Error(expr)
		}
		if empty.Load() {
			fmt.Fprint(w, `{"status":"success","data":{"result":[]}}`)
			return
		}
		v := "0"
		switch {
		case strings.Contains(expr, `mountpoint="/"`) && high.Load():
			v = "0.82"
		case strings.Contains(expr, "probe_success"), strings.HasPrefix(expr, "up{"):
			v = "1"
		case strings.Contains(expr, "emqx_connections"):
			v = "26200"
		}
		fmt.Fprintf(w, `{"status":"success","data":{"result":[{"metric":{"ginloop_unit":"u"},"value":[1,"%s"]}]}}`, v)
	}))
	defer mock.Close()
	p := domain.ObservabilityProfile{Proj: "p", Env: "SIT", Mode: "managed"}
	c := QueryClient{Endpoint: domain.ObsEndpoint{Enabled: true, BaseURL: mock.URL}}
	query := func() ProjectObservabilityHealth {
		return Aggregate(t.Context(), p, c, func(context.Context) Evidence { ok := true; return Evidence{Platform: Platform{&ok, 1, 1, 23}} })
	}
	if h := query(); h.Overall != "ok" || len(h.Layers) != 4 {
		t.Fatal(h)
	}
	high.Store(true)
	if h := query(); h.Overall != "critical" || h.Layers[2].Metrics["hotTierRedlineBreached"] != true || h.Layers[2].Metrics["hotTierDiskUsagePct"] != 82.0 {
		t.Fatal(h)
	}
	empty.Store(true)
	for i := 0; i < 2; i++ {
		h := query()
		for _, l := range h.Layers[:3] {
			if l.Known || l.Status != "unknown" || l.Reason == "" {
				t.Fatal(l)
			}
		}
		if _, ok := h.Layers[2].Metrics["hotTierDiskUsagePct"].(float64); ok {
			t.Fatal("空向量不应有数值")
		}
		mock.Close()
	}
}

func TestAlertEngine(t *testing.T) {
	r := HeatingRules(domain.ObservabilityProfile{Proj: "heat", Env: "SIT"}, nil)[3]
	if !ValidRule(r) {
		t.Fatal(r)
	}
	now := time.Now()
	value := .83
	var timer Timer
	check := func(d time.Duration, active bool, v *float64, state string, notify bool) {
		t.Helper()
		s, n := timer.Step(now.Add(d), r, active, v)
		if s != state || n != notify {
			t.Fatal(s, n)
		}
	}
	check(0, false, &value, "pending", false)
	check(time.Minute, false, nil, "ok", false)
	check(2*time.Minute, false, &value, "pending", false)
	check(7*time.Minute, false, &value, "firing", true)
	timer.LastNotifiedAt = now.Add(7 * time.Minute)
	check(8*time.Minute, true, &value, "firing", false)
	check(37*time.Minute, true, &value, "firing", true)
	check(38*time.Minute, true, nil, "firing", false)
	value = .6
	r.MutedUntil = now.Add(time.Hour).Format(time.RFC3339)
	check(39*time.Minute, true, &value, "firing", false)
	check(time.Hour, true, &value, "resolved", true)
}
