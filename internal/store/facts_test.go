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
