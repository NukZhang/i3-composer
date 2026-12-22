package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// memDapr 是最小可用的 Dapr state store 假件：支持 etag 与 first-write-wins。
// 它的存在是为了在不装 Dapr 的环境里验证 CAS 与哈希链逻辑，
// 而不是为了替代 Dapr —— 真跑起来时用的是真 sidecar。
type memDapr struct {
	mu    sync.Mutex
	data  map[string][]byte
	etags map[string]int
}

func newMem() *memDapr { return &memDapr{data: map[string][]byte{}, etags: map[string]int{}} }

func (m *memDapr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if r.Method == http.MethodDelete {
		key := strings.TrimPrefix(r.URL.Path, "/v1.0/state/mem/")
		key = strings.ReplaceAll(key, "%3A", ":")
		delete(m.data, key)
		delete(m.etags, key)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// GET /v1.0/state/{store}/{key}  —— key 可能含冒号，PathEscape 后仍是 %3A
	if r.Method == http.MethodGet {
		key := strings.TrimPrefix(r.URL.Path, "/v1.0/state/mem/")
		key = strings.ReplaceAll(key, "%3A", ":")
		b, ok := m.data[key]
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("ETag", etagOf(m.etags[key]))
		_, _ = w.Write(b)
		return
	}

	// POST /v1.0/state/{store}/transaction —— 多键 CAS，全成或全不成。
	// 生产上的 Redis 组件就是这个语义，同链凭据靠它一次推进 head。
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/transaction") {
		var tx struct {
			Operations []struct {
				Operation string `json:"operation"`
				Request   struct {
					Key     string          `json:"key"`
					Value   json.RawMessage `json:"value"`
					Etag    string          `json:"etag"`
					Options struct {
						Concurrency string `json:"concurrency"`
					} `json:"options"`
				} `json:"request"`
			} `json:"operations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&tx)
		// 客户端不带 transactional 字段：Dapr 的语义就是「整组一起成或一起不成」，
		// 假件照事务处理，不再另要一个标记。
		if len(tx.Operations) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorCode":"ERR_STATE_TRANSACTION","message":"empty operations"}`))
			return
		}
		for _, op := range tx.Operations {
			req := op.Request
			cur := m.etags[req.Key]
			if op.Operation != "upsert" || (req.Options.Concurrency == dapr.ConcurrencyFirstWrite &&
				req.Etag != "" && req.Etag != etagOf(cur) && !(req.Etag == "0" && cur == 0)) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"errorCode":"ERR_STATE_TRANSACTION","message":"possible etag mismatch. error from state store: ETAGMISMATCH ` + req.Key + `"}`))
				return
			}
		}
		for _, op := range tx.Operations {
			m.data[op.Request.Key] = op.Request.Value
			m.etags[op.Request.Key]++
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method == http.MethodPost {
		var items []struct {
			Key     string          `json:"key"`
			Value   json.RawMessage `json:"value"`
			Etag    string          `json:"etag"`
			Options struct {
				Concurrency string `json:"concurrency"`
			} `json:"options"`
		}
		_ = json.NewDecoder(r.Body).Decode(&items)
		for _, it := range items {
			cur := m.etags[it.Key]
			if it.Options.Concurrency == dapr.ConcurrencyFirstWrite && it.Etag != "" &&
				it.Etag != etagOf(cur) && !(it.Etag == "0" && cur == 0) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			m.data[it.Key] = it.Value
			m.etags[it.Key]++
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

func etagOf(n int) string { return "e" + string(rune('0'+n%10)) }

func newStore(t *testing.T) *Store {
	t.Helper()
	m := newMem()
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	return New(dapr.New(srv.URL), "mem")
}

func TestAppendChainsHashes(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()

	f1, err := s.Append(ctx, "fee", FactPBCCreated, "PA", map[string]string{"name": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if f1.Seq != 1 || f1.Prev != "" {
		t.Fatalf("首条事实 seq=1 prev 为空，实际 %+v", f1)
	}
	f2, err := s.Append(ctx, "fee", FactArtifactDrafted, "x-ba", map[string]string{"v": "1.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if f2.Seq != 2 || f2.Prev != f1.Hash {
		t.Fatalf("第二条事实必须挂在前一条哈希上：prev=%q want %q", f2.Prev, f1.Hash)
	}

	fs, err := s.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 || fs[0].Seq != 1 || fs[1].Seq != 2 {
		t.Fatalf("加载应按 seq 升序返回 2 条，实际 %+v", fs)
	}
}

func TestAppendConditionRequiresCurrentSnapshot(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	snapshot, err := s.Append(ctx, "fee", FactPBCCreated, "PA", nil)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.Append(ctx, "fee", FactArtifactDrafted, "DA", map[string]string{"v": "1.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	notified := 0
	s.Notify = func(string) { notified++ }
	pair := AppendCondition{
		AfterSeq: snapshot.Seq,
		Before:   []PendingFact{{Type: FactGateEvaluated, Payload: GateEvaluation{Tag: "v1.0.0"}}},
	}
	if _, err := s.Append(ctx, "fee", FactTagCreated, "SA", map[string]string{"tag": "v1.0.0"}, pair); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("草稿先落链时，应拒绝基于旧快照的打 tag：%v", err)
	}
	facts, err := s.Load(ctx, "fee")
	if err != nil || len(facts) != draft.Seq || notified != 0 {
		t.Fatalf("被拒的条件写入不能留下事实或通知：facts=%v notify=%d err=%v", facts, notified, err)
	}
	pair.AfterSeq = draft.Seq
	tag, err := s.AppendOp(ctx, "fee", "delivery/tag", FactTagCreated, "SA", map[string]string{"tag": "v1.0.0"}, pair)
	if err != nil {
		t.Fatal(err)
	}
	facts, err = s.Load(ctx, "fee")
	if err != nil || len(facts) != tag.Seq || tag.Seq != draft.Seq+2 || notified != 1 {
		t.Fatalf("成功时应同时落入两条连续事实，并且只通知一次：facts=%v notify=%d err=%v", facts, notified, err)
	}
	ev := facts[len(facts)-2]
	if ev.Type != FactGateEvaluated || ev.Prev != draft.Hash || tag.Prev != ev.Hash {
		t.Fatalf("判定和 tag 必须相邻且保持哈希链：ev=%+v tag=%+v", ev, tag)
	}
	retry, err := s.AppendOp(ctx, "fee", "delivery/tag", FactTagCreated, "SA", nil, pair)
	if err != nil || retry.Hash != tag.Hash || notified != 1 {
		t.Fatalf("重放应复用已写入的 tag 和证据：retry=%+v notify=%d err=%v", retry, notified, err)
	}
}

func TestOpIDIsIdempotent(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()

	a, err := s.AppendOp(ctx, "fee", "inst1/0", FactItemStepDone, "i3", map[string]any{"step": 0})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AppendOp(ctx, "fee", "inst1/0", FactItemStepDone, "i3", map[string]any{"step": 0})
	if err != nil {
		t.Fatal(err)
	}
	if a.Hash != b.Hash || b.Seq != a.Seq {
		t.Fatalf("同一 OpID 重放不得产生第二条事实：第一次 %+v 第二次 %+v", a, b)
	}
	fs, _ := s.Load(ctx, "fee")
	if len(fs) != 1 {
		t.Fatalf("日志应只有 1 条，实际 %d", len(fs))
	}
}

func TestConcurrentAppendsDoNotCorruptChain(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			if _, err := s.Append(ctx, "fee", FactAnnotationAdded, "BA", map[string]int{"i": i}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// 关键断言：并发写后链仍然自洽。如果按 seq 定键，这里会断链。
	fs, err := s.Load(ctx, "fee")
	if err != nil {
		t.Fatalf("并发写后日志不可用：%v", err)
	}
	if len(fs) != n {
		t.Fatalf("应落 %d 条事实，实际 %d", n, len(fs))
	}
	for i := 1; i < len(fs); i++ {
		if fs[i].Prev != fs[i-1].Hash {
			t.Fatalf("seq %d 与 %d 之间链断裂", i, i+1)
		}
	}
}

func TestLoadDetectsTampering(t *testing.T) {
	m := newMem()
	srv := httptest.NewServer(m)
	defer srv.Close()
	s := New(dapr.New(srv.URL), "mem")
	ctx := t.Context()

	if _, err := s.Append(ctx, "fee", FactPBCCreated, "PA", map[string]string{"name": "x"}); err != nil {
		t.Fatal(err)
	}
	// 篡改：直接把第一条事实的 payload 改掉，不动哈希。
	for k, v := range m.data {
		if strings.Contains(k, ":00000001:") {
			m.data[k] = []byte(strings.Replace(string(v), `"x"`, `"y"`, 1))
		}
	}
	if _, err := s.Load(ctx, "fee"); err == nil {
		t.Fatal("篡改后的日志必须加载失败")
	}
}

func TestProjectIsDeterministic(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()

	steps := StepPlan("test")
	it := Item{ID: "US-01", Title: "t", Kind: "Story", PBC: "fee", Type: "feature",
		Env: "test", Run: "idea", Steps: steps}
	if _, err := s.Append(ctx, "fee", FactItemCreated, "BA", it); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, "fee", FactItemRunStarted, "BA", map[string]any{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, "fee", FactItemStepDone, "i3", map[string]any{"id": "US-01", "step": 0, "at": "11-22 15:18"}); err != nil {
		t.Fatal(err)
	}

	fs, err := s.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	a, err := Project("fee", fs)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Project("fee", fs)
	if err != nil {
		t.Fatal(err)
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatal("同样的日志必须投影出同样的状态")
	}
	got := a.Items["US-01"]
	if got.Run != "running" || got.Step != 1 || got.Steps[0].St != "done" {
		t.Fatalf("投影结果不符：run=%s step=%d step0=%s", got.Run, got.Step, got.Steps[0].St)
	}
}

func TestProjectCommitAcceptsTreeVersions(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactArtifactDrafted, map[string]any{"t": "prd", "v": "1.0.1", "st": domain.StDraft}),
		factOf(t, 2, FactCommitCreated, map[string]any{
			"no": "1.0.1", "treeSha": "sha256:x",
			"tree": map[string]string{"prd": "1.0.1"},
		}),
	}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if vs := v.Versions[domain.PRD]; len(vs) != 1 || vs[0].St != domain.StAccepted {
		t.Fatalf("提交后树里的版本应变为 accepted，实际 %+v", vs)
	}
}

func factOf(t *testing.T, seq int, typ string, payload any) Fact {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	f := Fact{Seq: seq, Type: typ, Payload: raw}
	f.Hash = hashFact(f)
	return f
}
func TestRunStartedResetsPreviousRound(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()

	it := Item{ID: "US-01", Title: "t", Kind: "Story", PBC: "fee", Type: "feature",
		Env: "test", Run: "published", Tag: "v1.0.0", Version: "1.0.2",
		URL: "https://x", Steps: StepPlan("test")}
	if _, err := s.Append(ctx, "fee", FactItemCreated, "BA", it); err != nil {
		t.Fatal(err)
	}
	// 第一轮：全部完成并发布。

	if _, err := s.Append(ctx, "fee", FactItemRunStarted, "DA", map[string]any{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := s.Append(ctx, "fee", FactItemStepDone, "i3", map[string]any{"id": "US-01", "step": i, "at": "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Append(ctx, "fee", FactItemPublished, "SA",
		map[string]any{"id": "US-01", "version": "1.0.2", "tag": "v1.0.0", "url": "https://x"}); err != nil {
		t.Fatal(err)
	}
	// 第二轮重新发起。
	if _, err := s.Append(ctx, "fee", FactItemRunStarted, "DA", map[string]any{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}

	fs, err := s.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Project("fee", fs)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Items["US-01"]
	if got.Run != "running" || got.Step != 0 {
		t.Fatalf("重新发起后应为 running/step=0，实际 %s/%d", got.Run, got.Step)
	}
	// 上一轮的发布结果必须清空，否则会出现「running 但已有 tag」的矛盾投影。
	if got.Tag != "" || got.Version != "" || got.URL != "" {
		t.Fatalf("上一轮发布结果应清空，实际 tag=%q ver=%q url=%q", got.Tag, got.Version, got.URL)
	}
	for i, st := range got.Steps {
		if st.St != "todo" || st.At != "" {
			t.Fatalf("第 %d 步应为 todo 且无时间，实际 %s/%q", i, st.St, st.At)
		}
	}
}

func TestRepairRetestUsesLatestLinkedDecision(t *testing.T) {
	const check = "AR-1"
	const item = "US-01"
	facts := []Fact{
		factOf(t, 1, FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}}),
		factOf(t, 2, FactCheckDefined, map[string]any{"items": []domain.Check{{ID: check, ST: domain.CheckTodo}}}),
		factOf(t, 3, FactCheckDecided, map[string]string{"id": check, "st": domain.CheckFail}),
		factOf(t, 4, FactItemCreated, Item{
			ID: item, Kind: "Story", Type: "defect",
			Repair: &RepairRef{Defect: "BUG-118", Check: check, DecisionSeq: 3},
		}),
		factOf(t, 5, FactTestRun, TestResult{ItemID: item, Commit: "1.0.1", Pass: 5, Total: 5}),
	}
	verified := func(seq int) Fact {
		return factOf(t, seq, FactItemVerified, map[string]string{"id": item, "version": "1.0.1"})
	}
	first, err := Project("qa", append(facts, verified(6)))
	if err != nil || len(first.Checks) != 1 || first.Checks[0].ST != domain.CheckTodo || first.Checks[0].RetestItem != item {
		t.Fatalf("修复交付后应标记同一条验收待重验：%+v，%v", first, err)
	}
	newDecision := factOf(t, 6, FactCheckDecided, map[string]string{"id": check, "st": domain.CheckPass})
	current, err := Project("qa", append(facts, newDecision, verified(7)))
	if err != nil || len(current.Checks) != 1 || current.Checks[0].ST != domain.CheckPass || current.Checks[0].RetestItem != "" {
		t.Fatalf("修复交付不能覆盖更新的人工判定：%+v，%v", current, err)
	}
}

// 带 commit 的 check.defined 是「这一版要验哪几条」的整份清单：
// 它顶掉旧的整份，而不是和旧条目混在一起；同 ID 同提交的已判结论要保住，
// 换提交则整份重来（#70）。
func TestCheckDefinedWithCommitReplacesWholeList(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	v1 := map[string]any{"commit": "1.0.1", "items": []domain.Check{
		{ID: "AC-1", N: "健康检查", ST: domain.CheckPass, Commit: "1.0.1"},
		{ID: "AC-2", N: "列表", ST: domain.CheckTodo, Commit: "1.0.1"},
	}}
	if _, err := s.Append(ctx, "fee", FactCheckDefined, "x-qa", v1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, "fee", FactCheckDecided, "BA", map[string]any{"id": "AC-2", "st": domain.CheckPass}); err != nil {
		t.Fatal(err)
	}

	load := func() *View {
		fs, err := s.Load(ctx, "fee")
		if err != nil {
			t.Fatal(err)
		}
		v, err := Project("fee", fs)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := load()
	if len(v.Checks) != 2 || v.Checks[1].ST != domain.CheckPass {
		t.Fatalf("先判的 AC-2 应是 pass：%+v", v.Checks)
	}

	// 同一个提交再出一次清单：AC-2 已经验过，不能被打回 todo。
	if _, err := s.Append(ctx, "fee", FactCheckDefined, "x-qa", v1); err != nil {
		t.Fatal(err)
	}
	v = load()
	if v.Checks[1].ST != domain.CheckPass {
		t.Fatalf("同一提交重出一遍清单不该把已判的改回 todo：%+v", v.Checks)
	}

	// 换了提交：整份重来，旧的 AC-2 结论不顺延。
	v2 := map[string]any{"commit": "1.0.2", "items": []domain.Check{
		{ID: "AC-1", N: "健康检查", ST: domain.CheckTodo, Commit: "1.0.2"},
		{ID: "AC-2", N: "列表", ST: domain.CheckTodo, Commit: "1.0.2"},
		{ID: "AC-3", N: "幂等", ST: domain.CheckTodo, Commit: "1.0.2"},
	}}
	if _, err := s.Append(ctx, "fee", FactCheckDefined, "x-qa", v2); err != nil {
		t.Fatal(err)
	}
	v = load()
	if len(v.Checks) != 3 {
		t.Fatalf("新提交的清单应整份替换（3 条），实际 %d 条：%+v", len(v.Checks), v.Checks)
	}
	for _, c := range v.Checks {
		if c.Commit != "1.0.2" || c.ST != domain.CheckTodo {
			t.Fatalf("新提交的清单每条都该是 1.0.2/待验：%+v", c)
		}
	}
}

func TestEnsureKeepsFactsWrittenByAnotherStore(t *testing.T) {
	backend := newMem()
	waiting := make(chan struct{})
	release := make(chan struct{})
	var delayed atomic.Bool
	var resume sync.Once
	defer resume.Do(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			var writes []struct {
				Key   string
				Value head
			}
			if json.Unmarshal(body, &writes) == nil && len(writes) == 1 &&
				writes[0].Key == "log:invoke:head" && writes[0].Value.Seq == 0 && delayed.CompareAndSwap(false, true) {
				close(waiting)
				<-release
			}
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	ctx := t.Context()
	initial := New(dapr.New(server.URL), "mem")
	other := New(dapr.New(server.URL), "mem")
	pending := make(chan error, 1)
	go func() { pending <- initial.Ensure(ctx, "invoke") }()
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("未收到第一个实例的建账请求")
	}
	record, err := other.Append(ctx, "invoke", FactAgentInvocation, "agent-caller", map[string]int{"bucket": 4})
	if err != nil {
		t.Fatal(err)
	}
	resume.Do(func() { close(release) })
	if err := <-pending; err != nil {
		t.Fatal(err)
	}
	facts, err := initial.Load(ctx, "invoke")
	if err != nil || len(facts) != 1 || facts[0].Hash != record.Hash {
		t.Fatalf("较晚的建账请求覆盖了调用事实：%+v %v", facts, err)
	}
}

// 同一本账本上的凭据写入（registryLog == pbc）：两侧都要落进同一条链，head 只推进一次。
// 以前这里走跨账本那条两步路，给同一个 head 推两次，第二次拿着旧 etag 永远冲突，
// 调用方重试多少轮都是「写入没有成功」。（#161 验收时在隔离实例上暴露）
func TestGuardedAppendOnSameLedgerAdvancesHeadOnce(t *testing.T) {
	s := newStore(t)
	if err := s.Ensure(t.Context(), "fee"); err != nil {
		t.Fatal(err)
	}
	first, err := s.Append(t.Context(), "fee", "item.created", "PA", map[string]string{"id": "US-1"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Append(t.Context(), "fee", FactBacklogInputsLocked, "PA", map[string]string{"pins": "x"},
		AppendCondition{
			AfterSeq: 1,
			Guard:    &AppendGuard{Ledger: "fee", AfterSeq: 1, ProofType: FactBacklogInputsGuard},
		})
	if err != nil {
		t.Fatalf("同链凭据写入不该失败：%v", err)
	}
	facts, err := s.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 3 {
		t.Fatalf("应落三条事实（两条原事实 + 一条凭据），实际 %d：%+v", len(facts), facts)
	}
	proof := facts[2]
	if proof.Type != FactBacklogInputsGuard || proof.Prev != second.Hash || second.Prev != first.Hash {
		t.Fatalf("凭据要挂在被证明的那条事实后面：%+v", facts)
	}
	var recorded AppendProof
	if err := json.Unmarshal(proof.Payload, &recorded); err != nil {
		t.Fatal(err)
	}
	if recorded.Ledger != "fee" || recorded.Seq != second.Seq || recorded.Hash != second.Hash {
		t.Fatalf("凭据要指回本次事实：%+v", recorded)
	}
}

// 隔离实例上凭据的账本名会由调用方按主账本解析后传进来（Ledger 幂等，拼两遍不会叠前缀）。
// 主账本（Shared）用空前缀：本账解析出来的 selftest/units 不能拿去主账本读。
func TestLedgerNameResolution(t *testing.T) {
	cases := []struct{ prefix, in, want string }{
		{"", "units", "units"},
		{"selftest/", "units", "selftest/units"},
		// 调用方已经按本账解析过一遍（sharedLog().Ledger(unitsLog)），再交回来不能拼第二层。
		{"selftest/", "selftest/units", "selftest/units"},
	}
	for _, c := range cases {
		s := New(nil, "mem", c.prefix)
		if got := s.Ledger(c.in); got != c.want {
			t.Errorf("prefix %q Ledger(%q)=%q，应为 %q", c.prefix, c.in, got, c.want)
		}
		if got := s.Shared().Prefix(); got != "" {
			t.Errorf("主账本应不带前缀，实际 %q", got)
		}
	}
}

// 凭据账本在本实例上根本不存在时，要报「凭据账本不在本账上」，也不能凭空给它建一条 seq=0 的空游标：
// 空游标是 head 的 first-write 锁，建下去之后那本账的所有写入都会永远冲突。
func TestGuardedAppendMissingProofLedgerLeavesNoPhantomHead(t *testing.T) {
	base := newStore(t)
	// 名字落在本账前缀下、而主账本上有同名的真账：这是「按本账把名字拼错了」，要说清楚是名字错了。
	if _, err := base.Shared().Append(t.Context(), "units", FactPBCCreated, "PA", map[string]string{"id": "u1"}); err != nil {
		t.Fatal(err)
	}
	s := New(base.Client(), base.StateStore(), "selftest/")
	if _, err := s.Append(t.Context(), "lock-1", FactBacklogInputsLocked, "PA", map[string]string{"pins": "x"},
		AppendCondition{
			AfterSeq: 0,
			Guard:    &AppendGuard{Ledger: s.Ledger("units"), AfterSeq: 1, ProofType: FactBacklogInputsGuard},
		}); !errors.Is(err, ErrGuardLedgerUnreachable) {
		t.Fatalf("凭据账本指向错误的名字时应报「凭据账本不在本账上」，实际 %v", err)
	}
	if _, etag, err := s.Client().GetState(t.Context(), s.StateStore(), s.headKey("selftest/units")); err != nil || etag != "" {
		t.Fatalf("不该给不存在的凭据账本建空游标：etag=%q err=%v", etag, err)
	}
}

// 隔离实例里登记在主账本上：凭据账本名（units，经 Ledger 解析过）不在本账前缀下，
// 凭据要读写到主账本上——本实例带前缀去读只能读到空游标，于是每个预约、锁定都回 500
// 「凭据账本不在本账上」（#161 验收在隔离实例上遇过）。
func TestGuardedAppendWritesProofToSharedLedger(t *testing.T) {
	base := newStore(t)
	if _, err := base.Shared().Append(t.Context(), "units", FactPBCCreated, "PA", map[string]string{"id": "u1"}); err != nil {
		t.Fatal(err)
	}
	s := New(base.Client(), base.StateStore(), "selftest/")
	if _, err := s.Append(t.Context(), "lock-2", FactBacklogInputsLocked, "PA", map[string]string{"pins": "y"},
		AppendCondition{
			AfterSeq: 0,
			Guard:    &AppendGuard{Ledger: "units", AfterSeq: 1, ProofType: FactBacklogInputsGuard},
		}); err != nil {
		t.Fatalf("凭据在主账本上时应写成功，实际 %v", err)
	}
	if facts, err := base.Shared().Load(t.Context(), "units"); err != nil || len(facts) != 2 || facts[1].Type != FactBacklogInputsGuard {
		t.Fatalf("凭据应落在主账本上：err=%v facts=%+v", err, facts)
	}
	// 本账前缀下不能凭空多出一格同名游标。
	if _, etag, err := s.Client().GetState(t.Context(), s.StateStore(), s.headKey("units")); err != nil || etag != "" {
		t.Fatalf("本账前缀下不该有 %q 的游标：etag=%q err=%v", "units", etag, err)
	}
}

// 带条件的同一笔写入重试一次：第一次已经落链，重试读到的 head 就是它本身。
// 预约、修订、确认、生成进度都是「先写事实、再回读」，回读没读到时同一笔会再写一遍，
// 以前这里一律报「账本自读入后已更新」，重试只能换 opID 在同一格写第二条事实（#161 验收）。
func TestGuardedRetryWithSameOpIDReplaysInsteadOfReappending(t *testing.T) {
	s := newStore(t)
	if _, err := s.Append(t.Context(), "fee", FactPBCCreated, "PA", map[string]string{"id": "US-1"}); err != nil {
		t.Fatal(err)
	}
	const op = "backlog-generation/gen1"
	first, err := s.AppendOp(t.Context(), "fee", op, FactBacklogGenerationRequested, "PA", map[string]string{"id": "gen1"})
	if err != nil {
		t.Fatal(err)
	}
	retried, err := s.AppendOp(t.Context(), "fee", op, FactBacklogGenerationRequested, "PA", map[string]string{"id": "gen1"},
		AppendCondition{AfterSeq: 1})
	if err != nil {
		t.Fatalf("同一 opID 的重试应复用已落链的事实：%v", err)
	}
	if retried.Seq != first.Seq || retried.Hash != first.Hash {
		t.Fatalf("重试要返回原来那条事实：first=%d/%s retried=%d/%s", first.Seq, first.Hash, retried.Seq, retried.Hash)
	}
	// 没给 opID 的普通追加不能凭「序号差一」冒充重放：整条链只多了一条。
	if _, err := s.Append(t.Context(), "fee", FactBacklogGenerationRequested, "PA", map[string]string{"id": "gen1"},
		AppendCondition{AfterSeq: 1}); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("没有 opID 的追加读到旧序号时报「账本已更新」，实际 %v", err)
	}
	facts, err := s.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 2 {
		t.Fatalf("重放不该再写事实，链上应有 2 条，实际 %d：%+v", len(facts), facts)
	}
	// 换一个 opID 就是另一笔写入，序号对不上照样拒绝，不会在同一格写第二条。
	if _, err := s.AppendOp(t.Context(), "fee", op+"/other", FactBacklogGenerationRequested, "PA", map[string]string{"id": "gen1"},
		AppendCondition{AfterSeq: 1}); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("另一个 opID 读到旧序号时应报「账本已更新」，实际 %v", err)
	}
}

// 脚手架检查当证据时，机器五步跑完要落在「等打 tag」，而不是一直执行中（#161 验收）。
//
// 执行侧先落测试那一步的完成事实、再落 item.verified。以前判据写的是「Step < 3 才作废」，
// 而 Step 是下一条待做步骤的序号：测试（下标 3）落完后 Step 是 4，这条判据当场作废，
// 工作项停在「第 6/6 步 打 tag 进池」的 running 上，需求池里永远显示执行中。
func TestScaffoldVerifiedWaitsForTag(t *testing.T) {
	const item = "US-04"
	facts := []Fact{
		factOf(t, 1, FactItemCreated, Item{ID: item, Kind: "Story", Run: "idea", St: "todo"}),
		factOf(t, 2, FactItemRunStarted, map[string]string{"id": item}),
		factOf(t, 3, FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}}),
	}
	// 现场顺序就是执行侧的落账顺序：前四步、测试、item.verified、构建那一步的完成事实。
	// 构建在测试之后才产出（执行侧先测后构建），所以 item.verified 到账时 Step 还停在 4。
	seq := 4
	for _, step := range []int{0, 1, 2, 3} {
		facts = append(facts, factOf(t, seq, FactItemStepDone, map[string]any{"id": item, "step": step}))
		seq++
	}
	facts = append(facts,
		factOf(t, seq, FactTestRun, TestResult{ItemID: item, Commit: "1.0.1", Pass: 1, Total: 1, Scope: domain.TestScopeScaffold}),
		factOf(t, seq+1, FactItemVerified, map[string]string{"id": item, "version": "1.0.1"}),
		factOf(t, seq+2, FactItemStepDone, map[string]any{"id": item, "step": 4}),
	)
	v, err := Project("p", facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[item]
	// run 是 waiting：它跑完了，在等人打 tag，不能一直显示执行中。
	// 当前步骤停在打 tag 那一步（最后一步，7 步链表下标 6）：构建那一步的完成事实晚于 item.verified 落账，
	// 也只能把 Step 保持在 n-1，不能回退或再往上推成「已完成」。
	last := len(it.Steps) - 1
	if it.Run != "waiting" || it.Step != last || last != 6 {
		t.Fatalf("脚手架五步跑完应等打 tag（run=waiting、step=6），实际 run=%s st=%s step=%d steps=%d", it.Run, it.St, it.Step, len(it.Steps))
	}
	// 无 review 报告的历史脚手架项，review 步（下标 4）平滑推导为 skipped，build 步（下标 5）保持 done。
	if it.Steps[4].K != "review" || it.Steps[4].St != "skipped" {
		t.Fatalf("无评审报告时 review 步应为 skipped：%+v", it.Steps[4])
	}
	if it.Steps[5].K != "build" || it.Steps[5].St != "done" {
		t.Fatalf("历史 step=4 构建完成事实应映射到 build=done：%+v", it.Steps[5])
	}
	// 打标签本身还没做：最后一步（tag）不能是 done，否则页面上会显示打完 tag 了。
	if it.Steps[last].St == "done" {
		t.Fatalf("还没打 tag，最后一步不应标完成：%+v", it.Steps[last])
	}
}

func TestScaffoldWaitingTagsOnlyMatchingCommit(t *testing.T) {
	const item = "US-04"
	const version = "1.0.1"
	itemRef := map[string]string{"id": item}
	var facts []Fact
	appendFact := func(typ string, payload any) {
		facts = append(facts, factOf(t, len(facts)+1, typ, payload))
	}
	appendFact(FactItemCreated, Item{ID: item, Kind: "Story", Run: "idea", St: "todo"})
	appendFact(FactItemRunStarted, itemRef)
	appendFact(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: version}})
	for step := 0; step < 5; step++ {
		appendFact(FactItemStepDone, map[string]any{"id": item, "step": step})
	}
	appendFact(FactTestRun, TestResult{ItemID: item, Commit: version, Pass: 1, Total: 1, Scope: domain.TestScopeScaffold})
	machineDone := len(facts)
	appendFact(FactItemWaiting, itemRef)
	appendFact(FactItemVerified, map[string]string{"id": item, "version": version})
	appendFact(FactTagCreated, map[string]string{"tag": "v1.0.2", "commit": "1.0.2"})
	project := func() *Item {
		t.Helper()
		view, err := Project("fee", facts)
		if err != nil {
			t.Fatal(err)
		}
		return view.Items[item]
	}
	if got := project(); got.Run != "waiting" || got.Version != version || got.Tag != "" {
		t.Fatalf("未打本次提交的 tag，工作项应绑定原提交并继续等待：%+v", got)
	}
	appendFact(FactTagCreated, map[string]string{"tag": "v1.0.1", "commit": version})
	if got := project(); got.Run != "tagged" || got.Tag != "v1.0.1" || got.Steps[len(got.Steps)-1].St != "done" {
		t.Fatalf("打 tag 应完成本次工作项的人工闸：%+v", got)
	}

	facts = facts[:machineDone]
	appendFact(FactTagCreated, map[string]string{"tag": "v1.0.1", "commit": version})
	const tagTime = "2026-12-03T03:00:00Z"
	tagFact := &facts[len(facts)-1]
	tagFact.At = tagTime
	tagFact.Hash = hashFact(*tagFact)
	appendFact(FactItemWaiting, itemRef)
	appendFact(FactItemVerified, map[string]string{"id": item, "version": version})
	if got := project(); got.Run != "tagged" || got.Tag != "v1.0.1" || got.Steps[len(got.Steps)-1].St != "done" || got.Steps[len(got.Steps)-1].At != tagTime {
		t.Fatalf("人工闸先落账时也应关联实际的 tag 与时间：%+v", got)
	}
	appendFact(FactItemWaiting, itemRef)
	if got := project(); got.Run != "tagged" || got.Tag != "v1.0.1" {
		t.Fatalf("晚到的等待事实不应覆盖已完成的 tag：%+v", got)
	}
}
