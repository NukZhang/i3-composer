package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
)

func obsCall(t *testing.T, h *harness, proj string) func(Role, string, string, string, int) string {
	t.Helper()
	handler := h.bff.Handler()
	return func(role Role, method, path, body string, code int) string {
		t.Helper()
		rec := archiveRequest(t, handler, role, method, "/api/projects/"+proj+"/observability/"+path, body)
		raw := rec.Body.String()
		if strings.Contains(raw, "secret-hook") || strings.Contains(raw, "private-sign") {
			t.Fatal("响应泄露密钥")
		}
		if rec.Code != code {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, raw)
		}
		return raw
	}
}

func TestObservabilityHealthAndLogsAPI(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	proj := newBRDProject(t, h, "供热健康")
	call := obsCall(t, h, proj)
	if !strings.Contains(call(RolePA, "GET", "health?env=SIT", "", 200), `"status":"unknown"`) {
		t.Fatal("未配置时缺少 unknown")
	}
	attack := `"} or {ginloop_project="other"} |~ ".*`
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loki/api/v1/query_range" {
			if r.URL.Query().Get("query") != fmt.Sprintf(`{ginloop_project=%q,ginloop_env="SIT"} |= `, proj)+strconv.Quote(attack) || r.Header.Get("X-Scope-OrgID") != "tenant" || r.Header.Get("Authorization") != "Bearer top-secret" {
				t.Error("日志隔离失败")
			}
			fmt.Fprintf(w, `{"status":"success","data":{"result":[{"stream":{"ginloop_project":%q,"ginloop_env":"SIT"},"values":[["1","hello"]]}]}}`, proj)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{"result":[{"value":[1,"0.83"]}]}}`)
	}))
	defer mock.Close()
	call(RoleSA, "PUT", "profiles/SIT", fmt.Sprintf(`{"mode":"managed","runtimeMode":"compose","loki":{"enabled":true,"baseUrl":%[1]q,"authType":"bearer","token":"top-secret","tenantHeader":"tenant"},"prometheus":{"enabled":true,"baseUrl":%[1]q}}`, mock.URL), 200)
	raw := call(RolePA, "GET", "health?env=SIT", "", 200)
	if !strings.Contains(raw, `"hotTierRedlineBreached":true`) || !strings.Contains(raw, `"layer":"middleware","known":true,"status":"critical"`) {
		t.Fatal(raw)
	}
	if !strings.Contains(call(RolePA, "GET", "logs?env=SIT&q="+url.QueryEscape(attack), "", 200), "hello") {
		t.Fatal("日志缺失")
	}
	call(RolePA, "GET", "logs?env=SIT&level="+url.QueryEscape(attack), "", 400)
	_, ws := h.do(t, "POST", "/api/workspaces", map[string]any{"name": "保密", "use": "team", "private": true}, RolePA)
	_, priv := h.do(t, "POST", "/api/projects", map[string]any{"name": "私有", "ws": ws["id"], "private": true}, RolePA)
	other := obsCall(t, h, priv["id"].(string))
	for _, path := range []string{"logs?env=SIT", "health?env=SIT", "alerts", "alert-channels", "alert-rules"} {
		other(RoleSA, "GET", path, "", 403)
	}
	other(RoleSA, "POST", "alert-rules/seed-heating", `{"env":"SIT"}`, 403)
}

func TestObservabilityAlertLifecycle(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	proj := newBRDProject(t, h, "供热告警")
	call := obsCall(t, h, proj)
	var low atomic.Bool
	var sent atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if r.URL.Query().Get("token") != "secret-hook" {
				t.Error("凭据解密失败")
			}
			sent.Add(1)
			fmt.Fprint(w, `{"code":0}`)
			return
		}
		if !strings.Contains(r.URL.Query().Get("query"), `mountpoint="/"`) {
			fmt.Fprint(w, `{"status":"success","data":{"result":[]}}`)
			return
		}
		n := .83
		if low.Load() {
			n = .7
		}
		fmt.Fprintf(w, `{"status":"success","data":{"result":[{"value":[1,"%g"]}]}}`, n)
	}))
	defer mock.Close()
	call(RoleSA, "PUT", "profiles/SIT", fmt.Sprintf(`{"mode":"managed","runtimeMode":"compose","prometheus":{"enabled":true,"baseUrl":%q}}`, mock.URL), 200)
	for _, p := range []string{"feishu", "wecom", "dingtalk"} {
		body := fmt.Sprintf(`{"id":%[1]q,"provider":%[1]q,"name":%[1]q,"enabled":true,"webhookUrl":"%[2]s?token=secret-hook","secret":"private-sign"}`, p, mock.URL)
		call(RolePA, "POST", "alert-channels", body, 403)
		call("", "POST", "alert-channels", body, 403)
		call(RoleSA, "POST", "alert-channels", body, 200)
	}
	call(RolePA, "GET", "alert-channels", "", 200)
	for i := 0; i < 2; i++ {
		call(RoleSA, "POST", "alert-rules/seed-heating", `{"env":"SIT","channelIds":["feishu","wecom","dingtalk"]}`, 200)
	}
	load := func() *store.AlertView {
		f, err := h.st.Load(t.Context(), store.ObservabilityLog)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(f)
		if strings.Contains(string(b), "secret-hook") || strings.Contains(string(b), "private-sign") {
			t.Fatal("账本泄露密钥")
		}
		v := store.ProjectAlerts(f)[proj]
		if len(v.Rules) != 5 || !reflect.DeepEqual(v, store.ProjectAlerts(f)[proj]) {
			t.Fatal("重放异常")
		}
		return v
	}
	now := time.Now()
	step := func(d time.Duration) {
		t.Helper()
		if err := h.bff.evalAlerts(t.Context(), now.Add(d)); err != nil {
			t.Fatal(err)
		}
	}
	step(0)
	step(299 * time.Second)
	if len(load().Active) != 0 || sent.Load() != 0 {
		t.Fatal("提前触发")
	}
	step(5 * time.Minute)
	step(6 * time.Minute)
	if len(load().Active) != 1 || sent.Load() != 3 {
		t.Fatal(load(), sent.Load())
	}
	if !strings.Contains(call(RolePA, "GET", "alerts?state=firing&env=SIT", "", 200), "heating-tsdb-hot-tier-80") {
		t.Fatal("活跃列表缺失")
	}
	low.Store(true)
	step(7 * time.Minute)
	v := load()
	if len(v.Active) != 0 || len(v.History) != 8 || sent.Load() != 6 || v.History[0].Type != store.FactAlertEventTriggered || v.History[4].Type != store.FactAlertEventResolved {
		t.Fatal(v)
	}
	for _, e := range v.History {
		if e.Type == store.FactAlertDeliveryRecorded && (e.Delivered == nil || !*e.Delivered) {
			t.Fatal(e)
		}
	}
	call(RoleSA, "POST", "alert-channels/feishu/test", "", 200)
	rule := `{"env":"SIT","id":"svc","name":"服务","severity":"P1","source":"health_layer","expr":"service","op":"gte","threshold":2,"enabled":true}`
	call(RoleSA, "POST", "alert-rules", rule, 200)
	call(RoleSA, "PUT", "alert-rules/svc", rule, 200)
	call(RoleSA, "DELETE", "alert-rules/svc", "", 200)
	call(RoleSA, "DELETE", "alert-channels/wecom", "", 200)
	if len(load().Channels) != 2 {
		t.Fatal("通道未删除")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); h.bff.RunObservabilityAlerts(ctx) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("告警循环未停止")
	}
}

func TestObservabilityAlertHistoryAndWorkers(t *testing.T) {
	h := newHarness(t)
	var before []store.PendingFact
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for i := 0; i < 201; i++ {
		before = append(before, store.PendingFact{Type: store.FactWorkerRunRecorded, Payload: map[string]any{"runId": strconv.Itoa(i), "agentId": "x-ba", "finishedAt": now, "tokens": 2, "success": true}})
	}
	if _, err := h.st.Append(t.Context(), agentsLog, store.FactWorkerRunRecorded, "x-ba", before[0].Payload, store.AppendCondition{Before: before}); err != nil {
		t.Fatal(err)
	}
	runs, err := h.bff.workerMetricsHistory(t.Context())
	if err != nil || len(runs["x-ba"]) != 201 {
		t.Fatal(err, len(runs["x-ba"]))
	}
	var facts []store.Fact
	for i := 0; i <= 200; i++ {
		b, _ := json.Marshal(store.AlertEvent{Proj: "p", RuleID: strconv.Itoa(i)})
		facts = append(facts, store.Fact{Seq: i + 1, Type: store.FactAlertEventTriggered, Payload: b})
	}
	v := store.ProjectAlerts(facts)["p"]
	if len(v.Active) != 201 || len(v.History) != 200 || v.History[0].RuleID != "1" {
		t.Fatal("历史截断不应丢失活跃告警")
	}
}
