package bff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
)

type il14f7Reply struct {
	status int
	err    error
	issueSyncResponse
}

func il14f7Sync(url, unit string) il14f7Reply {
	req, err := http.NewRequest(http.MethodPost, url+"/api/projects/il14f7/issues/sync",
		bytes.NewBufferString(fmt.Sprintf(`{"unit":%q}`, unit)))
	if err != nil {
		return il14f7Reply{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	NewSessions([]byte("test-key")).Issue(recorder, RoleBA)
	for _, c := range recorder.Result().Cookies() {
		req.AddCookie(c)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return il14f7Reply{err: err}
	}
	defer resp.Body.Close()
	var out issueSyncResponse
	err = json.NewDecoder(resp.Body).Decode(&out)
	return il14f7Reply{status: resp.StatusCode, err: err, issueSyncResponse: out}
}

func issueNumberServers(t *testing.T, issueNumbers []int, intercept func(http.ResponseWriter, []byte) bool) (*harness, *harness) {
	t.Helper()
	var call atomic.Int32
	gitlab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/group%2Fproj/issues" {
			http.NotFound(w, r)
			return
		}
		index := int(call.Add(1)) - 1
		number := issueNumbers[min(index, len(issueNumbers)-1)]
		if number < 0 {
			http.Error(w, "fixture platform unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"iid":%d,"title":"需求 %d","description":"正文","state":"opened","updated_at":"2026-12-06T10:00:00Z","web_url":"http://example.test/issues/%d"}]`, number, number, number)
	}))
	t.Cleanup(gitlab.Close)
	previous := scmHTTPClient
	scmHTTPClient = gitlab.Client()
	t.Cleanup(func() { scmHTTPClient = previous })

	first, second := itemNumberServers(t, intercept)
	cred := first.addCredential(t, "gitlab", gitlab.URL, "glpat-il14f7")
	if _, err := first.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "il14f7", "name": "回归项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/proj", "credentialId": cred},
	}); err != nil {
		t.Fatal(err)
	}
	for _, unit := range []string{"a", "b"} {
		if _, err := first.st.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "PA", map[string]any{
			"id": unit, "name": unit, "kind": "pbc", "proj": "il14f7",
		}); err != nil {
			t.Fatal(err)
		}
	}
	return first, second
}

func il14f7Parallel(a, b func() il14f7Reply) (il14f7Reply, il14f7Reply) {
	var first, second il14f7Reply
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { <-start; first = a() })
	wg.Go(func() { <-start; second = b() })
	close(start)
	wg.Wait()
	return first, second
}

func il14f7ItemID(t *testing.T, reply il14f7Reply) string {
	t.Helper()
	if reply.err != nil || reply.status != http.StatusOK || len(reply.Items) != 1 {
		t.Fatalf("同步需要返回一个工作项，结果 %+v", reply)
	}
	return reply.Items[0].ID
}

func il14f7Creates(t *testing.T, h *harness, unit string) []store.Item {
	t.Helper()
	var items []store.Item
	for _, fact := range mustRepoFacts(t, h.st, unit) {
		if fact.Type == store.FactItemCreated {
			var item store.Item
			if err := json.Unmarshal(fact.Payload, &item); err != nil {
				t.Fatal(err)
			}
			items = append(items, item)
		}
	}
	return items
}

func TestIL14F7IssueSyncIDs(t *testing.T) {
	t.Run("sequential_units", func(t *testing.T) {
		h, _ := issueNumberServers(t, []int{11, 12}, nil)
		a := il14f7ItemID(t, il14f7Sync(h.srv.URL, "a"))
		b := il14f7ItemID(t, il14f7Sync(h.srv.URL, "b"))
		factsA, factsB := il14f7Creates(t, h, "a"), il14f7Creates(t, h, "b")
		if len(factsA) != 1 || len(factsB) != 1 || factsA[0].ID != a || factsB[0].ID != b {
			t.Fatalf("响应与创建事实不一致：a=%s (%v), b=%s (%v)", a, factsA, b, factsB)
		}
		if a == b {
			t.Errorf("不同单元的 issue #11 和 #12 同为 %s，两个账本各有一条创建事实", a)
		}
	})
	t.Run("manual_then_sync", func(t *testing.T) {
		h, other := issueNumberServers(t, []int{21}, nil)
		manual, response := h.do(t, http.MethodPost, "/api/tasks?pbc=a", map[string]string{"title": "已有手工作业"}, RoleBA)
		if manual.StatusCode != http.StatusCreated {
			t.Fatalf("手工建单 HTTP %d: %v", manual.StatusCode, response)
		}
		synced := il14f7ItemID(t, il14f7Sync(other.srv.URL, "b"))
		factsA, factsB := il14f7Creates(t, h, "a"), il14f7Creates(t, h, "b")
		if len(factsA) != 1 || len(factsB) != 1 || factsA[0].Source != nil || factsB[0].Source == nil ||
			factsA[0].ID != response["id"] || factsB[0].ID != synced {
			t.Fatalf("响应或来源与创建事实不一致：手工 %v，Issue %s，两账 %v / %v", response, synced, factsA, factsB)
		}
		if response["id"] == synced {
			t.Errorf("现有手工工作项和另一单元同步的 #21 同为 %s", synced)
		}
	})
	t.Run("sequential_retry", func(t *testing.T) {
		h, _ := issueNumberServers(t, []int{31}, nil)
		first := il14f7Sync(h.srv.URL, "a")
		a := il14f7ItemID(t, first)
		next := il14f7Sync(h.srv.URL, "a")
		b := il14f7ItemID(t, next)
		if a != b || first.Created != 1 || next.Created != 0 || next.Unchanged != 1 || !next.Items[0].Existing || len(il14f7Creates(t, h, "a")) != 1 {
			t.Fatalf("顺序重试应返回同一编号与 unchanged，首次 %+v，重试 %+v", first, next)
		}
		t.Logf("%s，第一次 created=%d，重试 unchanged=%d，只有一条 item.created", a, first.Created, next.Unchanged)
	})
	t.Run("concurrent", func(t *testing.T) {
		cases := []struct {
			name           string
			issueNumbers   []int
			sameUnit       bool
			secondInstance bool
		}{
			{"units", []int{41, 42}, false, false},
			{"same_source_two_bff_instances", []int{51}, true, true},
			{"different_sources_same_unit", []int{61, 62}, true, false},
			{"units_two_bff_instances", []int{71, 72}, false, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h, second := issueNumberServers(t, tc.issueNumbers, overlapItemCreates())
				secondURL := h.srv.URL
				if tc.secondInstance {
					secondURL = second.srv.URL
				}
				secondUnit := "b"
				if tc.sameUnit {
					secondUnit = "a"
				}
				a, b := il14f7Parallel(func() il14f7Reply { return il14f7Sync(h.srv.URL, "a") },
					func() il14f7Reply { return il14f7Sync(secondURL, secondUnit) })
				idA, idB := il14f7ItemID(t, a), il14f7ItemID(t, b)
				facts := il14f7Creates(t, h, "a")
				if !tc.sameUnit {
					facts = append(facts, il14f7Creates(t, h, "b")...)
				}
				bySource := make(map[string]string)
				for _, item := range facts {
					bySource[item.Source.Number] = item.ID
				}
				if len(tc.issueNumbers) == 1 {
					if idA != idB || len(facts) != 1 || bySource[a.Items[0].Number] != idA ||
						a.Created+b.Created != 1 || a.Unchanged+b.Unchanged != 1 {
						t.Errorf("并发同来源应只报告一次创建、一次 unchanged：返回 %s/%s，created=%d/%d，unchanged=%d/%d，创建事实 %d (%v)",
							idA, idB, a.Created, b.Created, a.Unchanged, b.Unchanged, len(facts), bySource)
					}
					return
				}
				if idA == idB || len(facts) != 2 || bySource[a.Items[0].Number] != idA || bySource[b.Items[0].Number] != idB {
					view, err := store.Project("a", mustRepoFacts(t, h.st, "a"))
					if err != nil {
						t.Fatal(err)
					}
					t.Errorf("并发不同 issue 应各有唯一编号：返回 %s/%s，创建事实 %d (%v)，单元 a 投影 %d 项", idA, idB, len(facts), bySource, len(view.Items))
				}
			})
		}
	})
	t.Run("read_failure_then_retry", func(t *testing.T) {
		h, _ := issueNumberServers(t, []int{-1, 81}, nil)
		failed := il14f7Sync(h.srv.URL, "a")
		if failed.err != nil || failed.status != http.StatusBadGateway || len(mustRepoFacts(t, h.st, "a")) != 0 {
			t.Fatalf("仓库读失败应返回 502 且无单元事实，结果 %+v", failed)
		}
		good := il14f7Sync(h.srv.URL, "a")
		if il14f7ItemID(t, good) != "US-01" || good.Created != 1 || len(il14f7Creates(t, h, "a")) != 1 {
			t.Fatalf("失败后首次成功应得到 US-01 和唯一创建事实，结果 %+v", good)
		}
		t.Log("平台 503 转成 502，无事实；重试只创建 US-01")
	})
	t.Run("write_failure_then_retry", func(t *testing.T) {
		first, second := issueNumberServers(t, []int{91}, failFirstItemCreate())
		failed := il14f7Sync(first.srv.URL, "a")
		if failed.err != nil || failed.status != http.StatusInternalServerError || len(mustRepoFacts(t, first.st, "a")) != 0 {
			t.Fatalf("单元写入失败应回报错误且无可见事实，结果 %+v", failed)
		}
		status, manual, err := requestItemNumber(second.srv.URL, "/api/tasks?pbc=b", "", `{"title":"并行建单"}`)
		if status != 201 || err != nil || manual["id"] != "US-02" {
			t.Fatalf("预留的 US-01 不得被另一条工作项领取，实际 %d %v %v", status, manual, err)
		}
		retry := il14f7Sync(second.srv.URL, "a")
		if il14f7ItemID(t, retry) != "US-01" || retry.Created != 1 {
			t.Fatalf("另一实例重试应复用预留的 US-01，实际 %+v", retry)
		}
		if items := il14f7Creates(t, first, "a"); len(items) != 1 || items[0].ID != "US-01" {
			t.Fatalf("恢复回执应匹配唯一的创建事实：%+v", items)
		}
	})
	t.Run("three_digit_issue_number", func(t *testing.T) {
		first, second := issueNumberServers(t, []int{101}, nil)
		if _, err := first.st.Append(t.Context(), "a", store.FactItemCreated, "BA",
			store.Item{ID: "US-99", PBC: "a", Kind: "Story", Title: "旧版工作项"}); err != nil {
			t.Fatal(err)
		}
		reply := il14f7Sync(second.srv.URL, "b")
		if il14f7ItemID(t, reply) != "US-100" || reply.Created != 1 {
			t.Fatalf("同步应支持超过手工上限的编号，实际 %+v", reply)
		}
	})
}
