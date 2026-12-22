package bff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

// latencyFakeDapr 在 fakeDapr 之上统计每次状态读取的键名并可注入单键往返延迟，
// 用于在单测与基准中复现真实 Dapr sidecar 单键 ~1ms 往返开销（Gitee #IL3GBJ）。
type latencyFakeDapr struct {
	*fakeDapr
	perGetDelay time.Duration
	totalGets   atomic.Int64
	eventGets   atomic.Int64
}

func newLatencyFakeDapr(perGetDelay time.Duration) *latencyFakeDapr {
	return &latencyFakeDapr{fakeDapr: newFake(), perGetDelay: perGetDelay}
}

func (l *latencyFakeDapr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.0/state/") {
		l.totalGets.Add(1)
		key := strings.ReplaceAll(strings.TrimPrefix(r.URL.Path, "/v1.0/state/fake/"), "%3A", ":")
		if strings.Contains(key, "log:events") {
			l.eventGets.Add(1)
		}
		if l.perGetDelay > 0 {
			time.Sleep(l.perGetDelay)
		}
	}
	l.fakeDapr.ServeHTTP(w, r)
}

// seedRawEventsLedger 直接向 fakeDapr 写入 n 条合法哈希链的 event.received 事实，
// 用于快速构建 5000+ 条事件账本的冷读测试与基准。
func seedRawEventsLedger(tb testing.TB, fd *fakeDapr, prefix, ledger string, n int, payloadOf func(seq int) map[string]any) {
	tb.Helper()
	fd.mu.Lock()
	defer fd.mu.Unlock()

	headKey := prefix + "log:" + ledger + ":head"
	prev := ""
	for seq := 1; seq <= n; seq++ {
		raw, err := json.Marshal(payloadOf(seq))
		if err != nil {
			tb.Fatal(err)
		}
		f := store.Fact{
			Seq:     seq,
			At:      "2026-12-22T10:00:00Z",
			Type:    store.FactEventReceived,
			Actor:   "dapr",
			PBC:     ledger,
			Payload: raw,
			Prev:    prev,
		}
		f.Hash = hashFactForTest(f)
		short := strings.TrimPrefix(f.Hash, "sha256:")
		if len(short) > 16 {
			short = short[:16]
		}
		key := fmt.Sprintf("%slog:%s:%08d:%s", prefix, ledger, seq, short)
		b, err := json.Marshal(f)
		if err != nil {
			tb.Fatal(err)
		}
		fd.data[key] = b
		fd.etags[key] = 1
		prev = f.Hash
	}
	hb, err := json.Marshal(struct {
		Seq  int    `json:"seq"`
		Hash string `json:"hash"`
	}{Seq: n, Hash: prev})
	if err != nil {
		tb.Fatal(err)
	}
	fd.data[headKey] = hb
	fd.etags[headKey] = n + 1
}

// hashFactForTest 与 internal/store.hashFact 保持同口径，仅用于测试直接批量构造 5000+ 合法链。
func hashFactForTest(f store.Fact) string {
	var v any
	_ = json.Unmarshal(f.Payload, &v)
	canon := canonicalForTest(v)
	h := sha256.New()
	fmt.Fprintf(h, "%s|%d|%s|%s|%s|%s|%s|%s",
		f.Prev, f.Seq, f.At, f.Type, f.Actor, f.PBC, f.OpID, canon)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func canonicalForTest(v any) string {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			b.WriteString(canonicalForTest(t[k]))
		}
		b.WriteByte('}')
		return b.String()
	case []any:
		var b strings.Builder
		b.WriteByte('[')
		for i, x := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(canonicalForTest(x))
		}
		b.WriteByte(']')
		return b.String()
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func newColdServer(tb testing.TB, dsURL, prefix, appID string) (*Server, *httptest.Server) {
	tb.Helper()
	dc := dapr.New(dsURL)
	st := store.New(dc, "fake", prefix)
	s := NewServer(st, dc, NewSessions([]byte("test-key")), "dapr")
	if appID != "" {
		s.SetAppID(appID)
	}
	srv := httptest.NewServer(s.Handler())
	tb.Cleanup(srv.Close)
	return s, srv
}

func doRequest(tb testing.TB, srv *httptest.Server, b *Server, method, path string, body any) (*http.Response, map[string]any) {
	tb.Helper()
	var rd *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			tb.Fatal(err)
		}
		rd = strings.NewReader(string(raw))
	} else {
		rd = strings.NewReader("")
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	if err != nil {
		tb.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.Sess.Issue(rec, RoleBA)
	req.AddCookie(rec.Result().Cookies()[0])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		tb.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

// TestStateColdReadWith5000EventsUnder500ms 验证 IL3GBJ 验收项 2：
// 在 5132 条 events 且单键往返延迟 ~1ms 时，/api/state 与 /api/events 冷读均远低于 500ms，
// 且读取事件键数受限于尾部窗口而非整本 5132 条。
func TestStateColdReadWith5000EventsUnder500ms(t *testing.T) {
	const totalEvents = 5132
	lf := newLatencyFakeDapr(time.Millisecond)
	ds := httptest.NewServer(lf)
	defer ds.Close()

	// 先在零延迟下造好单元登记与 5132 条事件（末尾 25 条属于 fee，其余属于其他单元）
	lf.perGetDelay = 0
	seedSt := store.New(dapr.New(ds.URL), "fake")
	registerUnit(t, seedSt, "fee")
	registerUnit(t, seedSt, "quiet")
	seedRawEventsLedger(t, lf.fakeDapr, "", "events:inst-a", totalEvents, func(seq int) map[string]any {
		pbc := "other"
		if seq > totalEvents-25 {
			pbc = "fee"
		}
		return map[string]any{
			"topic":   "item.changed",
			"eventId": fmt.Sprintf("evt-%d", seq),
			"source":  "inst-a",
			"ledger":  "",
			"at":      "12-22 10:00:00",
			"pbc":     pbc,
			"data":    map[string]any{"pbc": pbc, "seq": seq},
		}
	})

	// 注入真实侧车单键 ~1ms 往返延迟，并用全新的冷 Server/Store 发起请求（零缓存命中）
	lf.perGetDelay = time.Millisecond

	// 场景 A：目标单元 fee 在尾部有 25 条匹配事件 → 凑满 20 条立刻停止，仅读 1(head)+20=21 键
	sCold1, srv1 := newColdServer(t, ds.URL, "", "inst-a")
	lf.eventGets.Store(0)
	start := time.Now()
	resp, body := doRequest(t, srv1, sCold1, http.MethodGet, "/api/state?pbc=fee", nil)
	elapsedHit := time.Since(start)
	eventGetsHit := lf.eventGets.Load()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/state?pbc=fee 失败：%d %v", resp.StatusCode, body)
	}
	evs, _ := body["events"].([]any)
	if len(evs) != stateEventsLimit {
		t.Fatalf("应返回最近 %d 条事件，实际 %d", stateEventsLimit, len(evs))
	}
	firstEv := evs[0].(map[string]any)
	if firstEv["eventId"] != fmt.Sprintf("evt-%d", totalEvents) {
		t.Fatalf("首条应为最新事件 evt-%d，实际 %v", totalEvents, firstEv["eventId"])
	}
	if eventGetsHit != stateEventsLimit+1 {
		t.Fatalf("尾部命中 20 条时应只读 %d 个事件键（1 head + 20 facts），实际 %d", stateEventsLimit+1, eventGetsHit)
	}
	if elapsedHit >= 500*time.Millisecond {
		t.Fatalf("5132 条 events 冷读（命中尾部）应 < 500ms，实际 %v", elapsedHit)
	}

	// 场景 B：最坏情况（目标单元 quiet 在最近 5132 条里全不匹配）→ 最多扫 stateEventsMaxScan=128 条即停
	sCold2, srv2 := newColdServer(t, ds.URL, "", "inst-a")
	lf.eventGets.Store(0)
	start = time.Now()
	resp, body = doRequest(t, srv2, sCold2, http.MethodGet, "/api/state?pbc=quiet", nil)
	elapsedWorst := time.Since(start)
	eventGetsWorst := lf.eventGets.Load()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/state?pbc=quiet 失败：%d %v", resp.StatusCode, body)
	}
	if eventGetsWorst != stateEventsMaxScan+1 {
		t.Fatalf("最坏情况应只读 %d 个事件键（1 head + %d maxScan），实际 %d", stateEventsMaxScan+1, stateEventsMaxScan, eventGetsWorst)
	}
	if elapsedWorst >= 500*time.Millisecond {
		t.Fatalf("5132 条 events 冷读（最坏扫描）应 < 500ms，实际 %v", elapsedWorst)
	}

	// 场景 C：GET /api/events 冷读也走 LoadRecent 有界读取（默认 100 条）
	sCold3, srv3 := newColdServer(t, ds.URL, "", "inst-a")
	lf.eventGets.Store(0)
	start = time.Now()
	resp, body = doRequest(t, srv3, sCold3, http.MethodGet, "/api/events", nil)
	elapsedList := time.Since(start)
	eventGetsList := lf.eventGets.Load()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/events 失败：%d %v", resp.StatusCode, body)
	}
	list, _ := body["events"].([]any)
	if len(list) != receivedEventsDefault {
		t.Fatalf("/api/events 默认应返回 %d 条，实际 %d", receivedEventsDefault, len(list))
	}
	if eventGetsList != receivedEventsDefault+1 {
		t.Fatalf("/api/events 应只读 %d 键，实际 %d", receivedEventsDefault+1, eventGetsList)
	}
	if elapsedList >= 500*time.Millisecond {
		t.Fatalf("/api/events 冷读应 < 500ms，实际 %v", elapsedList)
	}

	t.Logf("5132 条 events（单键 1ms 模拟 RTT）冷读实测：命中尾部=%v(%d 键)，最坏扫描=%v(%d 键)，/api/events=%v(%d 键)",
		elapsedHit, eventGetsHit, elapsedWorst, eventGetsWorst, elapsedList, eventGetsList)
}

// TestEventsCrossInstanceIsolation 验证 IL3GBJ 验收项 3：
// 同一共享存储与 pubsub 上运行另一个实例持续发事件，本实例 /api/state 内容与读键开销均不受干扰。
func TestEventsCrossInstanceIsolation(t *testing.T) {
	t.Run("同空前缀不同AppID：他实例灌入事件既不落本账也不拖慢本实例冷读", func(t *testing.T) {
		lf := newLatencyFakeDapr(0)
		ds := httptest.NewServer(lf)
		defer ds.Close()

		seedSt := store.New(dapr.New(ds.URL), "fake")
		registerUnit(t, seedSt, "fee")

		instA, srvA := newColdServer(t, ds.URL, "", "inst-a")
		instB, srvB := newColdServer(t, ds.URL, "", "inst-b")

		// instA 收到 2 条自己的事件
		for i := 1; i <= 2; i++ {
			resp, out := doRequest(t, srvA, instA, http.MethodPost, "/api/events/tag.created", map[string]any{
				"id": fmt.Sprintf("a-%d", i), "source": "inst-a",
				"data": map[string]any{"pbc": "fee", "tag": fmt.Sprintf("v1.0.%d", i), "ledger": ""},
			})
			if resp.StatusCode != http.StatusOK || out["ignored"] == true {
				t.Fatalf("instA 自己的事件应正常入账：%d %v", resp.StatusCode, out)
			}
		}

		// instB 往共享 Redis 灌入 500 条事件（先写到 instB 自己的隔离账本），同时模拟共享 Redis pubsub
		// 把 instB 的事件扇出投递给 instA
		seedRawEventsLedger(t, lf.fakeDapr, "", "events:inst-b", 500, func(seq int) map[string]any {
			return map[string]any{
				"topic": "item.changed", "eventId": fmt.Sprintf("b-%d", seq),
				"source": "inst-b", "ledger": "", "pbc": "fee",
			}
		})
		respB, outB := doRequest(t, srvB, instB, http.MethodPost, "/api/events/item.changed", map[string]any{
			"id": "b-live", "source": "inst-b",
			"data": map[string]any{"pbc": "fee", "item": "US-99", "ledger": ""},
		})
		if respB.StatusCode != http.StatusOK || outB["ignored"] == true {
			t.Fatalf("instB 自己的事件应入 instB 账本：%d %v", respB.StatusCode, outB)
		}
		// 共享 pubsub 把同一条 instB 事件投递给 instA
		respCross, outCross := doRequest(t, srvA, instA, http.MethodPost, "/api/events/item.changed", map[string]any{
			"id": "b-live", "source": "inst-b",
			"data": map[string]any{"pbc": "fee", "item": "US-99", "ledger": ""},
		})
		if respCross.StatusCode != http.StatusOK || outCross["ignored"] != true {
			t.Fatalf("instA 收到 instB 事件应返回 200+ignored，实际 %d %v", respCross.StatusCode, outCross)
		}

		// 启动全新的冷 instA 实例读 /api/state?pbc=fee：只看到 instA 的 2 条事件，且只读 1+2=3 个事件键
		lf.perGetDelay = time.Millisecond
		coldA, srvColdA := newColdServer(t, ds.URL, "", "inst-a")
		lf.eventGets.Store(0)
		start := time.Now()
		respState, body := doRequest(t, srvColdA, coldA, http.MethodGet, "/api/state?pbc=fee", nil)
		elapsed := time.Since(start)
		if respState.StatusCode != http.StatusOK {
			t.Fatalf("冷读 /api/state 失败：%d %v", respState.StatusCode, body)
		}
		evs, _ := body["events"].([]any)
		if len(evs) != 2 {
			t.Fatalf("instA 应只看到自己的 2 条事件，实际 %d：%v", len(evs), evs)
		}
		for _, raw := range evs {
			e := raw.(map[string]any)
			if !strings.HasPrefix(fmt.Sprint(e["eventId"]), "a-") {
				t.Fatalf("instA 视图混入了他实例事件：%v", e)
			}
		}
		if got := lf.eventGets.Load(); got != 3 {
			t.Fatalf("instA 冷读事件应只读 3 键（1 head + 2 facts），不受 instB 的 501 条影响，实际 %d", got)
		}
		if elapsed >= 200*time.Millisecond {
			t.Fatalf("instA 冷读耗时异常：%v", elapsed)
		}
	})

	t.Run("同AppID不同LEDGER_PREFIX：按data.ledger严格隔离", func(t *testing.T) {
		lf := newLatencyFakeDapr(0)
		ds := httptest.NewServer(lf)
		defer ds.Close()

		seedSt := store.New(dapr.New(ds.URL), "fake")
		registerUnit(t, seedSt, "fee")

		instA, srvA := newColdServer(t, ds.URL, "demo-a/", "shared-app")
		// 同 app-id 但不同 ledger 前缀（模拟两套 LEDGER_PREFIX 复用同一 sidecar / 同一 Redis pubsub）
		respSkip, outSkip := doRequest(t, srvA, instA, http.MethodPost, "/api/events/item.changed", map[string]any{
			"id": "from-b", "source": "shared-app",
			"data": map[string]any{"pbc": "fee", "ledger": "demo-b/"},
		})
		if respSkip.StatusCode != http.StatusOK || outSkip["ignored"] != true || outSkip["reason"] != "ledger mismatch" {
			t.Fatalf("不同 LEDGER_PREFIX 事件应被忽略：%d %v", respSkip.StatusCode, outSkip)
		}
		// 根账本（ledger=""）事件也不得落入隔离实例 demo-a/
		respRoot, outRoot := doRequest(t, srvA, instA, http.MethodPost, "/api/events/item.changed", map[string]any{
			"id": "from-root", "source": "shared-app",
			"data": map[string]any{"pbc": "fee", "ledger": ""},
		})
		if respRoot.StatusCode != http.StatusOK || outRoot["ignored"] != true {
			t.Fatalf("根账本事件不得混入前缀实例：%d %v", respRoot.StatusCode, outRoot)
		}
		// 本前缀事件正常入账
		respOk, outOk := doRequest(t, srvA, instA, http.MethodPost, "/api/events/item.changed", map[string]any{
			"id": "from-a", "source": "shared-app",
			"data": map[string]any{"pbc": "fee", "ledger": "demo-a/"},
		})
		if respOk.StatusCode != http.StatusOK || outOk["ignored"] == true {
			t.Fatalf("本前缀事件应正常入账：%d %v", respOk.StatusCode, outOk)
		}

		_, stBody := doRequest(t, srvA, instA, http.MethodGet, "/api/state?pbc=fee", nil)
		evs, _ := stBody["events"].([]any)
		if len(evs) != 1 || evs[0].(map[string]any)["eventId"] != "from-a" {
			t.Fatalf("demo-a/ 只应看到自己的事件 from-a，实际 %v", evs)
		}
	})

	t.Run("读路径兜底过滤历史共享账本里的他实例事件", func(t *testing.T) {
		lf := newLatencyFakeDapr(0)
		ds := httptest.NewServer(lf)
		defer ds.Close()

		seedSt := store.New(dapr.New(ds.URL), "fake")
		registerUnit(t, seedSt, "fee")

		// 模拟历史账本中混杂了 inst-b 与 inst-a 的事件
		seedRawEventsLedger(t, lf.fakeDapr, "", "events:inst-a", 10, func(seq int) map[string]any {
			src := "inst-b"
			if seq%5 == 0 {
				src = "inst-a"
			}
			return map[string]any{
				"topic": "item.changed", "eventId": fmt.Sprintf("hist-%d", seq),
				"source": src, "pbc": "fee",
			}
		})
		instA, srvA := newColdServer(t, ds.URL, "", "inst-a")
		_, stBody := doRequest(t, srvA, instA, http.MethodGet, "/api/state?pbc=fee", nil)
		evs, _ := stBody["events"].([]any)
		if len(evs) != 2 {
			t.Fatalf("读路径应过滤掉 inst-b 的历史事件，仅保留 2 条 inst-a，实际 %d：%v", len(evs), evs)
		}
	})
}

// BenchmarkStateColdRead5000Events 对比 5132 条 events 下旧路径（整本 Load）与新路径（eventsFor 有界倒序读）
// 在模拟 1ms 单键侧车往返下的冷读耗时与读键数。
func BenchmarkStateColdRead5000Events(b *testing.B) {
	const totalEvents = 5132
	lf := newLatencyFakeDapr(0)
	ds := httptest.NewServer(lf)
	defer ds.Close()

	seedRawEventsLedger(b, lf.fakeDapr, "", "events:bench", totalEvents, func(seq int) map[string]any {
		pbc := "other"
		if seq > totalEvents-20 {
			pbc = "fee"
		}
		return map[string]any{
			"topic":   "item.changed",
			"eventId": fmt.Sprintf("evt-%d", seq),
			"source":  "bench",
			"ledger":  "",
			"at":      "12-22 10:00:00",
			"pbc":     pbc,
		}
	})

	ctx := context.Background()
	b.Run("LegacyFullLoad_1msRTT", func(b *testing.B) {
		lf.perGetDelay = time.Millisecond
		for i := 0; i < b.N; i++ {
			st := store.New(dapr.New(ds.URL), "fake")
			lf.eventGets.Store(0)
			facts, err := st.Load(ctx, "events:bench")
			if err != nil || len(facts) != totalEvents {
				b.Fatalf("Load 失败：%d %v", len(facts), err)
			}
			b.ReportMetric(float64(lf.eventGets.Load()), "event_gets/op")
		}
	})
	b.Run("BoundedEventsFor_TailHit_1msRTT", func(b *testing.B) {
		lf.perGetDelay = time.Millisecond
		for i := 0; i < b.N; i++ {
			dc := dapr.New(ds.URL)
			s := NewServer(store.New(dc, "fake"), dc, NewSessions([]byte("bench")), "dapr")
			s.SetAppID("bench")
			lf.eventGets.Store(0)
			got := s.eventsFor(ctx, "fee")
			if len(got) != stateEventsLimit {
				b.Fatalf("eventsFor 应返回 %d 条，实际 %d", stateEventsLimit, len(got))
			}
			b.ReportMetric(float64(lf.eventGets.Load()), "event_gets/op")
		}
	})
	b.Run("BoundedEventsFor_WorstScan_1msRTT", func(b *testing.B) {
		lf.perGetDelay = time.Millisecond
		for i := 0; i < b.N; i++ {
			dc := dapr.New(ds.URL)
			s := NewServer(store.New(dc, "fake"), dc, NewSessions([]byte("bench")), "dapr")
			s.SetAppID("bench")
			lf.eventGets.Store(0)
			got := s.eventsFor(ctx, "no-match-unit")
			if len(got) != 0 {
				b.Fatalf("不匹配单元应返回 0 条，实际 %d", len(got))
			}
			b.ReportMetric(float64(lf.eventGets.Load()), "event_gets/op")
		}
	})
}
