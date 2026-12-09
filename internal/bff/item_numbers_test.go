package bff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestItemNumbersAcrossBFFInstances(t *testing.T) {
	first, second := itemNumberServers(t, overlapItemCreates())
	seedNewCommit(t, second.st, "repair", "1.0.1", domain.Check{ID: "AC-1", N: "验单", ST: "todo"})
	type result struct {
		status int
		body   map[string]any
		err    error
	}
	start := make(chan struct{})
	manual, repair := make(chan result, 1), make(chan result, 1)
	go func() {
		<-start
		status, body, err := requestItemNumber(first.srv.URL, "/api/tasks?pbc=manual", "manual-1", `{"title":"手工建单"}`)
		manual <- result{status, body, err}
	}()
	go func() {
		<-start
		status, body, err := requestItemNumber(second.srv.URL, "/api/checks/AC-1/decide?pbc=repair", "repair-1", `{"commit":"1.0.1","st":"fail","title":"验收修复"}`)
		repair <- result{status, body, err}
	}()
	close(start)
	created, decided := <-manual, <-repair
	if created.status != 201 || decided.status != 201 || created.err != nil || decided.err != nil {
		t.Fatalf("手工建单与验收不通过应落账：%+v %+v", created, decided)
	}
	manualID := created.body["id"].(string)
	repairID := decided.body["defect"].(map[string]any)["repairItem"].(string)
	if manualID == repairID {
		t.Errorf("不同 BFF 的手工工作项与修复工作项使用了相同编号 %s", manualID)
	}
	for unit, id := range map[string]string{"manual": manualID, "repair": repairID} {
		view, err := store.Project(unit, mustRepoFacts(t, first.st, unit))
		if err != nil || len(view.Items) != 1 || view.Items[id] == nil {
			t.Fatalf("%s 响应 %s 与真实投影不一致：%+v %v", unit, id, view, err)
		}
	}
}

// 让两个请求都基于落链前的单元快照写入。串行化的实现也能在限时后继续。
func overlapItemCreates() func(http.ResponseWriter, []byte) bool {
	var writes atomic.Int32
	ready := make(chan struct{})
	return func(_ http.ResponseWriter, body []byte) bool {
		if bytes.Contains(body, []byte(`"type":"item.created"`)) {
			switch writes.Add(1) {
			case 1:
				select {
				case <-ready:
				case <-time.After(2 * time.Second):
				}
			case 2:
				close(ready)
			}
		}
		return false
	}
}

func TestItemNumberResumesAfterUnitAppendFailure(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		body        string
		changedBody string
	}{
		{"manual", "/api/tasks?pbc=manual", `{"title":"手工建单"}`, `{"title":"另一项需求"}`},
		{"repair", "/api/checks/AC-1/decide?pbc=repair", `{"commit":"1.0.1","st":"fail","title":"验收修复"}`,
			`{"commit":"1.0.1","st":"fail","title":"另一项修复"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first, second := itemNumberServers(t, failFirstItemCreate())
			registerUnit(t, first.st.Shared(), "other")
			seedNewCommit(t, first.st, "repair", "1.0.1", domain.Check{ID: "AC-1", ST: "todo"})
			const key = "recover-request"
			status, out, err := requestItemNumber(first.srv.URL, tc.path, key, tc.body)
			if status != 500 || err != nil || out["error"] == nil {
				t.Fatalf("应注入单元写入失败，实际 %d %v %v", status, out, err)
			}
			view, err := store.Project(tc.name, mustRepoFacts(t, first.st, tc.name))
			if err != nil || len(view.Items) != 0 || len(view.Defects) != 0 {
				t.Fatalf("落链失败不得留下工作项或缺陷：%+v %v", view, err)
			}
			// 另一实例在故障期间可继续用后续编号，待重试的那个号不会被回收。
			status, out, err = requestItemNumber(second.srv.URL, "/api/tasks?pbc=other", "other", `{"title":"另一单元"}`)
			if status != 201 || err != nil || out["id"] != "US-02" {
				t.Fatalf("预留后下一笔应使用 US-02，实际 %d %v %v", status, out, err)
			}
			for _, app := range []*harness{second, first} {
				status, out, err = requestItemNumber(app.srv.URL, tc.path, key, tc.body)
				if status != 201 || err != nil {
					t.Fatalf("恢复和再次重试应返回同一工作项，实际 %d %v %v", status, out, err)
				}
				id := out["id"]
				if tc.name == "repair" {
					id = out["defect"].(map[string]any)["repairItem"]
				}
				if id != "US-01" {
					t.Fatalf("重试应使用预留的 US-01，实际 %v", out)
				}
			}
			status, out, err = requestItemNumber(second.srv.URL, tc.path, key, tc.changedBody)
			if status != 409 || err != nil {
				t.Fatalf("同一个键提交不同内容应返回 409，实际 %d %v %v", status, out, err)
			}
			view, err = store.Project(tc.name, mustRepoFacts(t, first.st, tc.name))
			if err != nil || len(view.Items) != 1 || view.Items["US-01"] == nil {
				t.Fatalf("工作项应只落一条：%+v %v", view, err)
			}
			if tc.name == "repair" && (len(view.Defects) != 1 || view.Defects[0].RepairItem != "US-01") {
				t.Fatalf("修复项与缺陷应同时且只落一次：%+v", view.Defects)
			}
		})
	}
}

func failFirstItemCreate() func(http.ResponseWriter, []byte) bool {
	var failed atomic.Bool
	return func(w http.ResponseWriter, body []byte) bool {
		if bytes.Contains(body, []byte(`"type":"item.created"`)) && failed.CompareAndSwap(false, true) {
			http.Error(w, "fixture: 单元创建事实写入失败", http.StatusBadRequest)
			return true
		}
		return false
	}
}

func TestItemNumbersPreserveHistoryAndManualLimit(t *testing.T) {
	first, second := itemNumberServers(t, nil)
	registerUnit(t, first.st.Shared(), "historical")
	oldItem, err := first.st.Append(t.Context(), "historical", store.FactItemCreated, "BA",
		store.Item{ID: "US-98", Kind: "Story", Title: "已有的工作项"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.st.Shared().Append(t.Context(), unitsLog, store.FactUnitRemoved, "PA", map[string]string{"id": "historical"}); err != nil {
		t.Fatal(err)
	}
	if _, err := first.st.Shared().Append(t.Context(), "manual", store.FactItemCreated, "BA",
		store.Item{ID: "US-100", Kind: "Story", Title: "另一前缀的历史"}); err != nil {
		t.Fatal(err)
	}
	const path = "/api/tasks?pbc=manual"
	const body = `{"title":"保留手工编号边界"}`
	for _, app := range []*harness{first, second} {
		status, out, err := requestItemNumber(app.srv.URL, path, "last-manual-number", body)
		if status != 201 || err != nil || out["id"] != "US-99" {
			t.Fatalf("应含作废历史且隔离其他前缀，实际 %d %v %v", status, out, err)
		}
	}
	status, out, err := requestItemNumber(second.srv.URL, path, "over-limit", body)
	if status != 400 || err != nil {
		t.Fatalf("手工编号上限仍为 99，实际 %d %v %v", status, out, err)
	}
	if fs := mustRepoFacts(t, second.st, "historical"); len(fs) != 1 || fs[0].Hash != oldItem.Hash {
		t.Fatalf("历史事实发生变化：%+v", fs)
	}
}

func itemNumberServers(t *testing.T, intercept func(http.ResponseWriter, []byte) bool) (*harness, *harness) {
	t.Helper()
	fake := newFake()
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if intercept != nil && r.Method == http.MethodPost && r.URL.Path == "/v1.0/state/fake" {
			body, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if intercept(w, body) {
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	newBFF := func() *harness {
		d := dapr.New(sidecar.URL)
		st := store.New(d, "fake", "item-numbers-test/")
		server := NewServer(st, d, NewSessions([]byte("test-key")), "dapr")
		st.Notify = server.NotifyChange
		app := httptest.NewServer(server.Handler())
		t.Cleanup(app.Close)
		return &harness{srv: app, bff: server, fake: fake, st: st, ds: sidecar}
	}
	first, second := newBFF(), newBFF()
	for _, id := range []string{"manual", "repair"} {
		registerUnit(t, first.st.Shared(), id)
	}
	return first, second
}

func requestItemNumber(baseURL, path, idempotencyKey, body string) (int, map[string]any, error) {
	req, err := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewBufferString(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	rec := httptest.NewRecorder()
	NewSessions([]byte("test-key")).Issue(rec, RoleBA)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return resp.StatusCode, nil, fmt.Errorf("解码响应：%w", err)
	}
	return resp.StatusCode, result, nil
}
