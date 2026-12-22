package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

// countingMemDapr 包装 memDapr，统计 GET / DELETE / 409 冲突次数并允许在测试中注入故障。
type countingMemDapr struct {
	*memDapr
	gets      atomic.Int64
	deletes   atomic.Int64
	conflicts atomic.Int64

	onPost func(w http.ResponseWriter, r *http.Request) bool // 返回 true 表示已自行响应
}

func newCountingMem() *countingMemDapr {
	return &countingMemDapr{memDapr: newMem()}
}

func (c *countingMemDapr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		c.gets.Add(1)
	}
	if r.Method == http.MethodDelete {
		c.deletes.Add(1)
	}
	if r.Method == http.MethodPost && c.onPost != nil {
		if c.onPost(w, r) {
			return
		}
	}
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	c.memDapr.ServeHTTP(rec, r)
	if rec.status == http.StatusConflict {
		c.conflicts.Add(1)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (c *countingMemDapr) keys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.data))
	for k := range c.data {
		out = append(out, k)
	}
	return out
}

// seedChain 直接写入 n 条合法哈希链事实，避免 5000+ 条测试初始化耗时。
func seedChain(t *testing.T, m *memDapr, prefix, pbc string, n int, payloadOf func(seq int) any) {
	t.Helper()
	s := &Store{prefix: prefix}
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := ""
	for seq := 1; seq <= n; seq++ {
		raw, err := json.Marshal(payloadOf(seq))
		if err != nil {
			t.Fatal(err)
		}
		f := Fact{
			Seq:     seq,
			At:      "2026-12-22T10:00:00Z",
			Type:    FactEventReceived,
			Actor:   "dapr",
			PBC:     pbc,
			Payload: raw,
			Prev:    prev,
		}
		f.Hash = hashFact(f)
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		m.data[s.factKey(pbc, seq, f.Hash)] = b
		m.etags[s.factKey(pbc, seq, f.Hash)] = 1
		prev = f.Hash
	}
	hb, err := json.Marshal(head{Seq: n, Hash: prev})
	if err != nil {
		t.Fatal(err)
	}
	m.data[s.headKey(pbc)] = hb
	m.etags[s.headKey(pbc)] = n + 1
}

func TestLoadRecentAndWalkRecentBoundsAndVerification(t *testing.T) {
	cm := newCountingMem()
	srv := httptest.NewServer(cm)
	defer srv.Close()
	s := New(dapr.New(srv.URL), "mem")
	ctx := t.Context()

	// 1. 空账本与 limit<=0 边界
	if got, err := s.LoadRecent(ctx, "empty", 10); err != nil || len(got) != 0 {
		t.Fatalf("空账本 LoadRecent 应返回空：got=%v err=%v", got, err)
	}
	if err := s.WalkRecent(ctx, "empty", 10, func(Fact) bool { t.Fatal("空账本不应回调 visit"); return true }); err != nil {
		t.Fatalf("空账本 WalkRecent 不应报错：%v", err)
	}
	seedChain(t, cm.memDapr, "", "events", 200, func(seq int) any {
		return map[string]any{"n": seq}
	})
	if got, err := s.LoadRecent(ctx, "events", 0); err != nil || len(got) != 0 {
		t.Fatalf("limit<=0 应返回 nil：got=%v err=%v", got, err)
	}

	// 2. 冷读 LoadRecent(20)：只能发生 1(head) + 20(facts) = 21 次 GetState
	cm.gets.Store(0)
	recent, err := s.LoadRecent(ctx, "events", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 20 || recent[0].Seq != 181 || recent[19].Seq != 200 {
		t.Fatalf("LoadRecent(20) 应按升序返回 181..200，实际 len=%d first=%d last=%d",
			len(recent), recent[0].Seq, recent[len(recent)-1].Seq)
	}
	if got := cm.gets.Load(); got != 21 {
		t.Fatalf("LoadRecent(20) 期望 21 次 GetState，实际 %d", got)
	}

	// 3. WalkRecent 提前停止：只收 5 条就返回 false，应只读 1 + 5 = 6 键
	cm.gets.Store(0)
	var walked []int
	err = s.WalkRecent(ctx, "events", 100, func(f Fact) bool {
		walked = append(walked, f.Seq)
		return len(walked) < 5
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(walked) != 5 || walked[0] != 200 || walked[4] != 196 {
		t.Fatalf("WalkRecent 应倒序返回 200..196，实际 %v", walked)
	}
	if got := cm.gets.Load(); got != 6 {
		t.Fatalf("WalkRecent 提前停止期望 6 次 GetState，实际 %d", got)
	}

	// 4. WalkRecent 受 maxScan 约束：全不停止时最多扫 maxScan=15 条（1 + 15 = 16 次 GetState）
	cm.gets.Store(0)
	count := 0
	if err := s.WalkRecent(ctx, "events", 15, func(Fact) bool { count++; return true }); err != nil {
		t.Fatal(err)
	}
	if count != 15 || cm.gets.Load() != 16 {
		t.Fatalf("WalkRecent(maxScan=15) 期望访问 15 条 / 16 次 GetState，实际 count=%d gets=%d", count, cm.gets.Load())
	}

	// 5. 全本缓存命中后，LoadRecent 与 WalkRecent 都只需 1 次 GetState(head)
	if _, err := s.Load(ctx, "events"); err != nil {
		t.Fatal(err)
	}
	cm.gets.Store(0)
	cachedRecent, err := s.LoadRecent(ctx, "events", 10)
	if err != nil || len(cachedRecent) != 10 || cachedRecent[0].Seq != 191 || cachedRecent[9].Seq != 200 {
		t.Fatalf("缓存命中 LoadRecent 异常：len=%d err=%v", len(cachedRecent), err)
	}
	if cm.gets.Load() != 1 {
		t.Fatalf("命中缓存时 LoadRecent 应只读 1 次 head，实际 %d", cm.gets.Load())
	}

	// 6. 尾部篡改仍会被 LoadRecent / WalkRecent 立即检出
	sCold := New(dapr.New(srv.URL), "mem")
	cm.mu.Lock()
	for k, v := range cm.data {
		if strings.Contains(k, ":00000200:") {
			cm.data[k] = []byte(strings.Replace(string(v), `200`, `999`, 1))
		}
	}
	cm.mu.Unlock()
	if _, err := sCold.LoadRecent(ctx, "events", 5); err == nil {
		t.Fatal("尾部事实被篡改时 LoadRecent 必须报错")
	}
	if err := sCold.WalkRecent(ctx, "events", 5, func(Fact) bool { return true }); err == nil {
		t.Fatal("尾部事实被篡改时 WalkRecent 必须报错")
	}
}

func TestOrphanRollbackOnConcurrentAppend(t *testing.T) {
	cm := newCountingMem()
	srv := httptest.NewServer(cm)
	defer srv.Close()
	s := New(dapr.New(srv.URL), "mem")
	ctx := t.Context()

	if err := s.Ensure(ctx, "events"); err != nil {
		t.Fatal(err)
	}
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			if _, err := s.Append(ctx, "events", FactEventReceived, "dapr", map[string]any{"worker": i}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	facts, err := s.Load(ctx, "events")
	if err != nil {
		t.Fatalf("并发追加后读链失败：%v", err)
	}
	if len(facts) != workers {
		t.Fatalf("应落 %d 条事实，实际 %d", workers, len(facts))
	}

	// 关键断言：CAS 失败的孤儿键已被安全回收，物理键总数 = 1(head) + workers(事实)
	allKeys := cm.keys()
	orphans, err := s.FindOrphanKeys(ctx, "events", allKeys)
	if err != nil {
		t.Fatal(err)
	}
	if len(orphans) != 0 {
		t.Fatalf("并发 CAS 竞争后不应残留孤儿键：conflicts=%d deletes=%d orphans=%v",
			cm.conflicts.Load(), cm.deletes.Load(), orphans)
	}
	if len(allKeys) != 1+workers {
		t.Fatalf("物理键总数应为 %d（1 head + %d 事实），实际 %d", 1+workers, workers, len(allKeys))
	}
}

func TestOrphanRollbackPreservesIdenticalWinnerFact(t *testing.T) {
	cm := newCountingMem()
	srv := httptest.NewServer(cm)
	defer srv.Close()
	s := New(dapr.New(srv.URL), "mem")
	ctx := t.Context()

	if err := s.Ensure(ctx, "dup"); err != nil {
		t.Fatal(err)
	}
	// 构造两个同秒同内容同哈希的候选事实：模拟两个并发写入者在同一秒对相同 payload 竞争同一个 seq。
	raw, _ := json.Marshal(map[string]any{"same": true})
	winner := Fact{
		Seq: 1, At: "2026-12-22T10:00:00Z", Type: FactEventReceived,
		Actor: "dapr", PBC: "dup", Payload: raw, Prev: "",
	}
	winner.Hash = hashFact(winner)
	wb, _ := json.Marshal(winner)
	hb, _ := json.Marshal(head{Seq: 1, Hash: winner.Hash})

	cm.mu.Lock()
	cm.data[s.factKey("dup", 1, winner.Hash)] = wb
	cm.etags[s.factKey("dup", 1, winner.Hash)] = 1
	cm.data[s.headKey("dup")] = hb
	cm.etags[s.headKey("dup")] = 2
	cm.mu.Unlock()

	// 输家恰好算出了与赢家一模一样的 factKey；cleanupOrphanFacts 核对链上 seq=1 的哈希后必须拒绝删键。
	s.cleanupOrphanFacts(ctx, []writtenFact{{store: s, fact: winner, unique: false}})
	if cm.deletes.Load() != 0 {
		t.Fatalf("赢家与输家同哈希时绝不能调用 DeleteState，实际 deletes=%d", cm.deletes.Load())
	}
	loaded, err := s.Load(ctx, "dup")
	if err != nil || len(loaded) != 1 || loaded[0].Hash != winner.Hash {
		t.Fatalf("赢家事实必须完整保留：loaded=%+v err=%v", loaded, err)
	}
}

func TestOrphanRollbackSkipsOnNetworkErrorAndCleansBeforeGuard(t *testing.T) {
	cm := newCountingMem()
	srv := httptest.NewServer(cm)
	defer srv.Close()
	s := New(dapr.New(srv.URL), "mem")
	ctx := t.Context()

	// 1. 模拟 head CAS 遇 500（结果不明），此时绝不能删除已写的候选事实键。
	if err := s.Ensure(ctx, "neterr"); err != nil {
		t.Fatal(err)
	}
	cm.onPost = func(w http.ResponseWriter, r *http.Request) bool {
		// 仅拦截写 head 的请求返回 500
		var items []struct {
			Key string `json:"key"`
		}
		// 让普通事实键正常写入，只在带 etag 推 head 时返回 500
		if err := json.NewDecoder(r.Body).Decode(&items); err == nil && len(items) == 1 && strings.HasSuffix(items[0].Key, ":head") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("injected 500"))
			return true
		}
		return false
	}
	// 用带超短 retry 的 Store 直接调 appendOnce 验证单次 500 不触发 DeleteState
	raw, _ := json.Marshal(map[string]any{"x": 1})
	// 需要重新把 body 传给 memDapr，因此改用独立测试 server 验证
	cm.onPost = nil

	// 单独启一个可拦截 head 写 500 的 server
	cm500 := newCountingMem()
	var headAttempts atomic.Int32
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1.0/state/") && !strings.HasSuffix(r.URL.Path, "/transaction") {
			var rawBody []byte
			rawBody, _ = json.Marshal(nil)
			_ = rawBody
			buf := new(strings.Builder)
			var tmp [4096]byte
			for {
				n, err := r.Body.Read(tmp[:])
				if n > 0 {
					buf.Write(tmp[:n])
				}
				if err != nil {
					break
				}
			}
			bodyStr := buf.String()
			if strings.Contains(bodyStr, `log:neterr:head`) && headAttempts.Add(1) >= 2 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("simulated sidecar 500"))
				return
			}
			r.Body = http.NoBody
			req2 := r.Clone(r.Context())
			req2.Body = ioNopCloser(bodyStr)
			cm500.ServeHTTP(w, req2)
			return
		}
		cm500.ServeHTTP(w, r)
	}))
	defer srv500.Close()
	s500 := New(dapr.New(srv500.URL), "mem")
	if err := s500.Ensure(ctx, "neterr"); err != nil {
		t.Fatal(err)
	}
	if _, err := s500.appendOnce(ctx, "neterr", "", FactEventReceived, "dapr", raw, nil, nil); err == nil {
		t.Fatal("注入 500 时 appendOnce 应失败")
	}
	if cm500.deletes.Load() != 0 {
		t.Fatalf("非 CAS 冲突（500 结果不明）时绝不删键，实际 deletes=%d", cm500.deletes.Load())
	}

	// 2. 同链 Guard 与 AppendCondition.Before 发生单链 CAS 冲突：输家候选键全部安全回收
	var sameLedgerIntercepted atomic.Bool
	cmSame := newCountingMem()
	srvSame := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1.0/state/") && !strings.HasSuffix(r.URL.Path, "/transaction") {
			buf := new(strings.Builder)
			var tmp [4096]byte
			for {
				n, err := r.Body.Read(tmp[:])
				if n > 0 {
					buf.Write(tmp[:n])
				}
				if err != nil {
					break
				}
			}
			bodyStr := buf.String()
			if strings.Contains(bodyStr, `log:sameguard:head`) && strings.Contains(bodyStr, `"seq":3`) && sameLedgerIntercepted.CompareAndSwap(false, true) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			req2 := r.Clone(r.Context())
			req2.Body = ioNopCloser(bodyStr)
			cmSame.ServeHTTP(w, req2)
			return
		}
		cmSame.ServeHTTP(w, r)
	}))
	defer srvSame.Close()
	sSame := New(dapr.New(srvSame.URL), "mem")
	if _, err := sSame.Append(ctx, "sameguard", FactPBCCreated, "PA", map[string]any{"name": "sg"}); err != nil {
		t.Fatal(err)
	}
	sameCond := AppendCondition{
		AfterSeq: 1,
		Guard:    &AppendGuard{Ledger: "sameguard", AfterSeq: 1, ProofType: "guard.proof"},
	}
	if _, err := sSame.Append(ctx, "sameguard", FactTagCreated, "SA", map[string]any{"tag": "v1"}, sameCond); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("同链 Guard CAS 冲突应返回 ErrSnapshotChanged，实际 %v", err)
	}
	if cmSame.deletes.Load() != 2 {
		t.Fatalf("同链 Guard CAS 冲突后应回收 2 个带随机 nonce 的孤儿键，实际 deletes=%d", cmSame.deletes.Load())
	}
	if orphans, err := sSame.FindOrphanKeys(ctx, "sameguard", cmSame.keys()); err != nil || len(orphans) != 0 {
		t.Fatalf("sameguard 不应残留孤儿键：orphans=%v err=%v", orphans, err)
	}

	// 3. 跨账本 Guard（CompareAndSetState）在旧版 Redis 组件上可能半提交，冲突时不自动删候选键，
	//    交由 FindOrphanKeys 离线核对清理，避免删掉另一侧已提交凭据所引用的哈希。
	var txIntercepted atomic.Bool
	cmTx := newCountingMem()
	srvTx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/transaction") && txIntercepted.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"errorCode":"ERR_STATE_TRANSACTION","message":"ETAGMISMATCH"}`))
			return
		}
		cmTx.ServeHTTP(w, r)
	}))
	defer srvTx.Close()
	sTx := New(dapr.New(srvTx.URL), "mem")
	if _, err := sTx.Append(ctx, "guarded", FactPBCCreated, "PA", map[string]any{"name": "g"}); err != nil {
		t.Fatal(err)
	}
	if _, err := sTx.Append(ctx, "units", FactUnitCreated, "PA", map[string]any{"id": "guarded"}); err != nil {
		t.Fatal(err)
	}
	cond := AppendCondition{
		AfterSeq: 1,
		Guard:    &AppendGuard{Ledger: "units", AfterSeq: 1, ProofType: "guard.proof"},
	}
	if _, err := sTx.Append(ctx, "guarded", FactTagCreated, "SA", map[string]any{"tag": "v1"}, cond); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("跨账本 Guard 事务冲突应返回 ErrSnapshotChanged，实际 %v", err)
	}
	if cmTx.deletes.Load() != 0 {
		t.Fatalf("跨账本 CompareAndSetState 冲突保守不自动删键，实际 deletes=%d", cmTx.deletes.Load())
	}
	if orphans, err := sTx.FindOrphanKeys(ctx, "guarded", cmTx.keys()); err != nil || len(orphans) != 1 {
		t.Fatalf("FindOrphanKeys 应能识别跨账本冲突遗留的 1 个孤儿键：orphans=%v err=%v", orphans, err)
	}
}

func TestFindOrphanKeysFiltersProperly(t *testing.T) {
	cm := newCountingMem()
	srv := httptest.NewServer(cm)
	defer srv.Close()
	s := New(dapr.New(srv.URL), "mem", "il2rjg/")
	ctx := t.Context()

	f1, err := s.Append(ctx, "events", FactEventReceived, "dapr", map[string]any{"seq": 1})
	if err != nil {
		t.Fatal(err)
	}
	f2, err := s.Append(ctx, "events", FactEventReceived, "dapr", map[string]any{"seq": 2})
	if err != nil {
		t.Fatal(err)
	}

	orphan1 := "il2rjg||il2rjg/log:events:00000001:deadbeefdeadbeef"
	orphan2 := "il2rjg/log:events:00000002:0123456789abcdef"
	siblingLedgerKey := "il2rjg||il2rjg/log:events:inst-a:00000001:abcdef0123456789"
	siblingHead := "il2rjg||il2rjg/log:events:inst-a:head"
	otherUnitKey := "il2rjg||il2rjg/log:fee:00000001:abcdef0123456789"

	allKeys := []string{
		"il2rjg||" + s.headKey("events"),
		"il2rjg||" + s.factKey("events", f1.Seq, f1.Hash),
		s.factKey("events", f2.Seq, f2.Hash),
		orphan1,
		orphan2,
		siblingLedgerKey,
		siblingHead,
		otherUnitKey,
	}

	orphans, err := s.FindOrphanKeys(ctx, "events", allKeys)
	if err != nil {
		t.Fatal(err)
	}
	if len(orphans) != 2 || orphans[0] != orphan1 || orphans[1] != orphan2 {
		t.Fatalf("FindOrphanKeys 应精准返回 2 个孤儿键且不误伤 head/活键/子账本，实际 %v", orphans)
	}
}

type stringReadCloser struct{ *strings.Reader }

func (stringReadCloser) Close() error { return nil }

func ioNopCloser(s string) stringReadCloser {
	return stringReadCloser{strings.NewReader(s)}
}

// BenchmarkLoadVsLoadRecent5000 对比 5000 条账本冷读全本 Load 与有界 LoadRecent(20) 的读键数与耗时。
func BenchmarkLoadVsLoadRecent5000(b *testing.B) {
	cm := newCountingMem()
	srv := httptest.NewServer(cm)
	defer srv.Close()

	// 直接构造 5132 条事实（对齐 IL3GBJ 实测规模）
	sSeed := &Store{}
	cm.mu.Lock()
	prev := ""
	for seq := 1; seq <= 5132; seq++ {
		raw := []byte(fmt.Sprintf(`{"topic":"item.changed","pbc":"fee","eventId":"e-%d"}`, seq))
		f := Fact{Seq: seq, At: "2026-12-22T10:00:00Z", Type: FactEventReceived, Actor: "dapr", PBC: "events", Payload: raw, Prev: prev}
		f.Hash = hashFact(f)
		buf, _ := json.Marshal(f)
		cm.data[sSeed.factKey("events", seq, f.Hash)] = buf
		prev = f.Hash
	}
	hb, _ := json.Marshal(head{Seq: 5132, Hash: prev})
	cm.data[sSeed.headKey("events")] = hb
	cm.mu.Unlock()

	ctx := context.Background()
	b.Run("FullLoad_5132", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			s := New(dapr.New(srv.URL), "mem")
			cm.gets.Store(0)
			facts, err := s.Load(ctx, "events")
			if err != nil || len(facts) != 5132 {
				b.Fatalf("Load 失败：len=%d err=%v", len(facts), err)
			}
			b.ReportMetric(float64(cm.gets.Load()), "gets/op")
		}
	})
	b.Run("LoadRecent20_5132", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			s := New(dapr.New(srv.URL), "mem")
			cm.gets.Store(0)
			facts, err := s.LoadRecent(ctx, "events", 20)
			if err != nil || len(facts) != 20 {
				b.Fatalf("LoadRecent 失败：len=%d err=%v", len(facts), err)
			}
			b.ReportMetric(float64(cm.gets.Load()), "gets/op")
		}
	})
}
