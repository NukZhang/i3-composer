package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestPrivateDemoOrch(t *testing.T) {
	h := newHarness(t)
	log := store.New(h.st.Client(), "fake", "private/")
	h.bff.Log = log
	lease := &orchLease{log: log}
	if err := seed.RunPrivateDemo(t.Context(), log, seed.Options{}, lease, true); err != nil {
		t.Fatal(err)
	}
	checkDemoOrch(t, h)
	before, err := h.st.Load(t.Context(), "units")
	if err != nil || len(before) != 7 {
		t.Fatalf("私库登记与 BRD: %d %v", len(before), err)
	}
	brd, err := h.bff.loadBRD(t.Context(), "p1")
	if err != nil || brd.V != "v1.2" || len(brd.Vers) != 3 || brd.By != seed.ActorSeed {
		t.Fatalf("BRD 版本线不符: %v", err)
	}
	t.Logf("私库 units 序号 1–7，p1 BRD %s 共 %d 版", brd.V, len(brd.Vers))
	for i, f := range before {
		want := store.FactUnitCreated
		if i >= 4 {
			want = store.FactBRDSaved
		}
		if f.Actor != seed.ActorSeed || f.Type != want || f.Seq != i+1 {
			t.Fatalf("units #%d %s %s", f.Seq, f.Type, f.Actor)
		}
	}
	for _, name := range []string{"projects", "agents", "fee", "qa", "dun", "dunx"} {
		local, err := log.Load(t.Context(), name)
		if err != nil || len(local) == 0 {
			t.Fatalf("实例 %s: %v", name, err)
		}
		root, err := h.st.Load(t.Context(), name)
		if err != nil || len(root) != 0 {
			t.Fatalf("根账不应有 %s", name)
		}
	}
	checkDemoAgents(t, h)
	if f, err := log.Load(t.Context(), "units"); err != nil || len(f) != 0 {
		t.Fatal("不能双写登记")
	}
	if err := seed.RunPrivateDemo(t.Context(), log, seed.Options{}, lease, true); err != nil {
		t.Fatal(err)
	}
	after, err := h.st.Load(t.Context(), "units")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("重启改变了登记或 BRD")
	}
	checkDemoOrch(t, h)
	checkDemoAgents(t, h)
	// 正常作废、重登后再重启，旧序号仍不能作废后续登记。
	path := "/api/units/fee?createdSeq=1"
	if resp, body := h.do(t, http.MethodDelete, path, nil, RolePA); resp.StatusCode != 200 {
		t.Fatalf("作废 %d %v", resp.StatusCode, body)
	}
	if err := seed.RunPrivateDemo(t.Context(), log, seed.Options{}, lease, true); err != nil {
		t.Fatal(err)
	}
	if resp, body := h.do(t, http.MethodPost, "/api/units", map[string]string{"id": "fee", "name": "人工重登", "kind": "pbc", "proj": "p1"}, RolePA); resp.StatusCode != 201 {
		t.Fatalf("重登 %d %v", resp.StatusCode, body)
	}
	if resp, body := h.do(t, http.MethodDelete, path, nil, RolePA); resp.StatusCode != 409 {
		t.Fatalf("迟到作废 %d %v", resp.StatusCode, body)
	}
	if resp, body := h.do(t, http.MethodPost, "/api/brd", map[string]string{"text": "人工需求"}, RolePA); resp.StatusCode != 201 {
		t.Fatalf("BRD %d %v", resp.StatusCode, body)
	}
	before, err = h.st.Load(t.Context(), "units")
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.RunPrivateDemo(t.Context(), log, seed.Options{}, lease, true); err != nil {
		t.Fatal(err)
	}
	after, err = h.st.Load(t.Context(), "units")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("重启改变了人工登记或 BRD")
	}
	checkDemoOrch(t, h)
}

func checkDemoOrch(t *testing.T, h *harness) {
	t.Helper()
	resp, body := h.do(t, http.MethodGet, "/api/projects/p1/orch", nil, RolePA)
	if resp.StatusCode != 200 || body["proj"] != "p1" {
		t.Fatalf("orch %d %v", resp.StatusCode, body)
	}
	counts := map[string]int{}
	for _, raw := range body["units"].([]any) {
		u := raw.(map[string]any)
		id := u["id"].(string)
		counts[id]++
		if u["kind"] == "agent" {
			gates, _ := u["gates"].([]any)
			if len(gates) == 0 {
				t.Fatalf("Agent 单元 %s 缺少门禁投影", id)
			}
			for _, g := range gates {
				detail, _ := g.(map[string]any)["detail"].(string)
				if strings.Contains(detail, "未找到") || strings.Contains(detail, "没有定义") {
					t.Fatalf("Agent 单元 %s 门禁静默降级：%s", id, detail)
				}
			}
		}
	}
	t.Logf("GET /api/projects/p1/orch %d units=%v batches=%v", resp.StatusCode, counts, body["batches"])
	if !reflect.DeepEqual(counts, map[string]int{"fee": 1, "qa": 1, "dun": 1, "dunx": 1}) || len(body["batches"].([]any)) != 0 {
		t.Fatalf("GET /api/projects/p1/orch %d units=%v batches=%v", resp.StatusCode, counts, body["batches"])
	}
}

func checkDemoAgents(t *testing.T, h *harness) {
	t.Helper()
	av, err := h.bff.loadAgents(t.Context())
	if err != nil {
		t.Fatalf("读取 Agent 投影失败：%v", err)
	}
	wantAgents, err := seed.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range wantAgents {
		got := av.Agents[want.ID]
		if got == nil || got.Flow == nil || got.BuiltDigest == "" {
			t.Fatalf("冷重启后 Agent 投影缺失或不完整：%s -> %+v", want.ID, got)
		}
	}
}

// BFF 夹具保存全部受保护账本的封存头，验证缺失、回退与损坏均在重启时被拦截。
type orchLease struct {
	log    *store.Store
	done   bool
	sealed map[string][2]string
}

func (l *orchLease) Begin(ctx context.Context, st *store.Store) (seed.DemoStart, error) {
	if err := l.Check(ctx, st); err != nil {
		return 0, err
	}
	if l.done {
		return seed.DemoRestart, nil
	}
	return seed.DemoFresh, nil
}
func (l *orchLease) Check(_ context.Context, st *store.Store) error {
	if st != l.log || st.StateStore() != "fake" {
		return fmt.Errorf("非本次内存组件")
	}
	return nil
}

func (l *orchLease) sealCurrent(ctx context.Context, st *store.Store) error {
	tips := make(map[string][2]string, len(seed.PrivateDemoLedgers))
	for _, name := range seed.PrivateDemoLedgers {
		target := st
		if name == store.UnitsLog || name == "releases" {
			target = st.Shared()
		}
		facts, err := target.Load(ctx, name)
		if err != nil {
			return err
		}
		tip := [2]string{"0", "empty"}
		if len(facts) > 0 {
			last := facts[len(facts)-1]
			tip = [2]string{fmt.Sprintf("%d", last.Seq), last.Hash}
		}
		tips[name] = tip
	}
	l.sealed = tips
	return nil
}

func (l *orchLease) VerifyRestart(ledgers map[string][]store.Fact) error {
	if !l.done {
		return fmt.Errorf("演示账未封存或缺失")
	}
	for _, name := range seed.PrivateDemoLedgers {
		facts, ok := ledgers[name]
		if !ok {
			return fmt.Errorf("演示账缺失 %s", name)
		}
		if len(l.sealed) > 0 {
			tip := [2]string{"0", "empty"}
			if len(facts) > 0 {
				last := facts[len(facts)-1]
				tip = [2]string{fmt.Sprintf("%d", last.Seq), last.Hash}
			}
			if tip != l.sealed[name] {
				return fmt.Errorf("演示账封存头不符 %s", name)
			}
		} else if (name == store.UnitsLog || name == "projects" || name == "agents") && len(facts) == 0 {
			return fmt.Errorf("演示账未封存或缺失 %s", name)
		}
	}
	return nil
}
func (l *orchLease) Complete(ctx context.Context, st *store.Store, enabled bool) error {
	if err := l.Check(ctx, st); err != nil {
		return err
	}
	l.done = enabled
	return nil
}

type coldDemoLease struct {
	orchLease
	claimed bool
}

func (l *coldDemoLease) Begin(ctx context.Context, s *store.Store) (seed.DemoStart, error) {
	if l.claimed && !l.done {
		return 0, errors.New("frozen")
	}
	l.claimed = true
	return l.orchLease.Begin(ctx, s)
}
func TestPrivateDemoColdRead(t *testing.T) {
	for _, mode := range []string{"body", "trace", "agents-missing", "agents-truncated", "fee-rollback", "fee-postseed-rollback", "dun-tag-rollback", "beforeseal", "lose", "omit", "error", "cas", "clean"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			ctx := t.Context()
			var hit atomic.Bool
			ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					raw, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(raw))
					var a []struct {
						Key   string
						Value struct{ Seq int }
					}
					_ = json.Unmarshal(raw, &a)
					if len(a) == 1 {
						if a[0].Key == "private/log:projects:head" && a[0].Value.Seq == 2 && (mode == "omit" || mode == "error") {
							hit.Store(true)
							if mode == "omit" {
								w.WriteHeader(204)
							} else {
								w.WriteHeader(500)
							}
							return
						}
						if a[0].Key == "log:units:head" && a[0].Value.Seq == 7 && mode == "cas" && hit.CompareAndSwap(false, true) {
							_, err := h.st.Append(ctx, "units", store.FactBRDSaved, "BA", map[string]string{"proj": "p2", "text": "manual", "v": "v1.0"})
							if err != nil {
								t.Error(err)
							}
						}
					}
				}
				h.fake.ServeHTTP(w, r)
				if mode == "beforeseal" && r.Method == "GET" && strings.HasSuffix(r.URL.Path, "log:units:head") {
					h.fake.mu.Lock()
					if bytes.Contains(h.fake.data["log:units:head"], []byte(`"seq":7`)) && hit.CompareAndSwap(false, true) {
						delete(h.fake.data, "private/log:projects:head")
						delete(h.fake.etags, "private/log:projects:head")
					}
					h.fake.mu.Unlock()
				}
			}))
			defer ds.Close()
			s := store.New(dapr.New(ds.URL), "fake", "private/")
			h.bff.Log = s
			l := &coldDemoLease{orchLease: orchLease{log: s}}
			run := func() error { return seed.RunPrivateDemo(ctx, s, seed.Options{}, l, true) }
			e := run()
			t.Logf("first=%v injected=%v", e, hit.Load())

			if mode == "error" || mode == "cas" || mode == "omit" || mode == "beforeseal" {
				if !hit.Load() || e == nil || l.done {
					t.Fatal("missing rejection")
				}
				if mode == "cas" {
					f, _ := h.st.Load(ctx, "units")
					if len(f) != 1 || f[0].Actor != "BA" {
						t.Fatal("manual lost")
					}
					t.Logf("winner=%s", f[0].Payload)
				}
			} else {
				if e != nil {
					t.Fatal(e)
				}
				checkDemoOrch(t, h)
				if mode == "clean" {
					for _, x := range []struct {
						m, p string
						b    any
						code int
					}{{"DELETE", "/api/units/fee?createdSeq=1", nil, 200}, {"POST", "/api/brd", map[string]string{"text": "manual"}, 201}} {
						r, b := h.do(t, x.m, x.p, x.b, RolePA)
						if r.StatusCode != x.code {
							t.Fatal(b)
						}
					}
				}
				if mode == "body" {
					h.fake.mu.Lock()
					for k := range h.fake.data {
						if strings.HasPrefix(k, "log:units:00000007:") {
							delete(h.fake.data, k)
							delete(h.fake.etags, k)
							hit.Store(true)
						}
					}
					h.fake.mu.Unlock()
					if !hit.Load() {
						t.Fatal("not removed")
					}
				}
				if mode == "trace" {
					h.fake.mu.Lock()
					delete(h.fake.data, "private/log:fee:head")
					delete(h.fake.etags, "private/log:fee:head")
					h.fake.mu.Unlock()
				}
				if mode == "agents-missing" {
					h.fake.mu.Lock()
					delete(h.fake.data, "private/log:agents:head")
					delete(h.fake.etags, "private/log:agents:head")
					h.fake.mu.Unlock()
				}
				if mode == "agents-truncated" {
					agentFacts, err := s.Load(ctx, "agents")
					if err != nil || len(agentFacts) < 4 {
						t.Fatalf("读取 agents 失败：%v %d", err, len(agentFacts))
					}
					headJSON, _ := json.Marshal(map[string]any{"seq": 2, "hash": agentFacts[1].Hash})
					h.fake.mu.Lock()
					h.fake.data["private/log:agents:head"] = headJSON
					h.fake.mu.Unlock()
				}
				if mode == "fee-rollback" {
					feeFacts, err := s.Load(ctx, "fee")
					if err != nil || len(feeFacts) < 10 {
						t.Fatalf("读取 fee 失败：%v %d", err, len(feeFacts))
					}
					// 回退到 baseline/commit 所在序号（丢弃全部工作项与验收清单），此前会被漏放行。
					commitIdx := -1
					for i, f := range feeFacts {
						if f.OpID == "seed/fee/baseline/commit" {
							commitIdx = i
							break
						}
					}
					if commitIdx < 0 {
						t.Fatal("未找到 fee baseline/commit")
					}
					headJSON, _ := json.Marshal(map[string]any{"seq": feeFacts[commitIdx].Seq, "hash": feeFacts[commitIdx].Hash})
					h.fake.mu.Lock()
					h.fake.data["private/log:fee:head"] = headJSON
					h.fake.mu.Unlock()
				}
				if mode == "fee-postseed-rollback" {
					h.fake.mu.Lock()
					seedHead := bytes.Clone(h.fake.data["private/log:fee:head"])
					h.fake.mu.Unlock()
					if _, err := s.Append(ctx, "fee", store.FactItemNote, "BA", store.ItemNote{ID: "US-01", Text: "重启前新增记录"}); err != nil {
						t.Fatal(err)
					}
					if err := l.sealCurrent(ctx, s); err != nil {
						t.Fatal(err)
					}
					// 回退到种子尾（抹掉重启前新增的业务事实）：必须被封存头拦截。
					h.fake.mu.Lock()
					h.fake.data["private/log:fee:head"] = seedHead
					h.fake.mu.Unlock()
				}
				if mode == "dun-tag-rollback" {
					dunFacts, err := s.Load(ctx, "dun")
					if err != nil {
						t.Fatal(err)
					}
					commitIdx := -1
					for i, f := range dunFacts {
						if f.OpID == "seed/dun/baseline/commit" {
							commitIdx = i
							break
						}
					}
					if commitIdx < 0 {
						t.Fatal("未找到 dun baseline/commit")
					}
					headJSON, _ := json.Marshal(map[string]any{"seq": dunFacts[commitIdx].Seq, "hash": dunFacts[commitIdx].Hash})
					h.fake.mu.Lock()
					h.fake.data["private/log:dun:head"] = headJSON
					h.fake.mu.Unlock()
				}
				if mode == "lose" {
					h.fake.mu.Lock()
					delete(h.fake.data, "log:units:head")
					delete(h.fake.etags, "log:units:head")
					h.fake.mu.Unlock()
				}
			}
			s = store.New(dapr.New(ds.URL), "fake", "private/")
			l.log = s
			h.bff.Log = s

			h.fake.mu.Lock()
			before := maps.Clone(h.fake.etags)
			h.fake.mu.Unlock()
			e = run()
			t.Logf("restart=%v", e)
			h.fake.mu.Lock()
			unchanged := maps.Equal(before, h.fake.etags)
			h.fake.mu.Unlock()
			if !unchanged {
				t.Fatal("重启不应补写")
			}
			if mode != "clean" {
				if e == nil {
					t.Fatal("损坏或中断后仍放行")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			r, b := h.do(t, "GET", "/api/projects/p1/orch", nil, RolePA)
			brd, err := h.bff.loadBRD(ctx, "p1")
			if r.StatusCode != 200 || len(b["units"].([]any)) != 3 || err != nil || brd == nil || brd.V != "v1.3" || brd.By != "PA" || brd.Text != "manual" {
				t.Fatalf("未保留合法作废和人工 BRD %v %v", b, err)
			}
			checkDemoAgents(t, h)
		})
	}
}
