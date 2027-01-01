package store

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func checkpointStore(t *testing.T) (*Store, *memDapr, *atomic.Int64) {
	m := newMem()
	var gets atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets.Add(1)
		}
		m.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s := New(dapr.New(srv.URL), "mem", "test/")
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 1})
	return s, m, &gets
}

func checkpointJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mixedFacts(t *testing.T) []Fact {
	var fs []Fact
	add := func(typ string, payload any) { fs = append(fs, factOf(t, len(fs)+1, typ, payload)) }
	add(FactPBCCreated, map[string]string{"name": "fee"})
	add(FactItemCreated, ItemCreated{Item: Item{ID: "i", Kind: "Story"}, ConversationLink: &ItemConversation{SessionID: "s"}})
	add(FactItemRunStarted, map[string]string{"id": "i"})
	add(FactArtifactDrafted, domain.Version{T: domain.Proto, V: "1", St: domain.StDraft})
	add(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "c"}, Checks: []domain.Check{{ID: "x"}}, Spec: &SpecCommit{ItemID: "i"}})
	add(FactCheckDecided, map[string]string{"id": "x", "commit": "c", "st": "fail"})
	add(FactDefect, domain.Defect{ID: "d"})
	add(FactItemNote, ItemNote{ID: "i", Kind: "ai", Action: "ai_review", Text: "changes_requested"})
	add(FactTestRun, map[string]any{"id": "i", "commit": "c", "pass": 1, "total": 1})
	add(FactTagCreated, map[string]string{"commit": "c", "tag": "v1"})
	add(FactADAuthorizationGranted, domain.ADAuthorization{Unit: "fee", GrantID: "g"})
	add(FactADEvaluationRecorded, domain.ADEvaluation{Unit: "fee"})
	add(FactADTracebackRecorded, domain.ADTraceback{Unit: "fee"})
	add(FactADEvalCaseRegistered, domain.ADEvalCase{Unit: "fee"})
	add(FactADAuthorizationRevoked, domain.ADAuthorizationRevocation{GrantID: "g"})
	add(FactItemWaiting, map[string]string{"id": "i"})
	add(FactCapabilityManifestSaved, json.RawMessage(`{"manifest":{"apiVersion":"v1","kind":"PBC","metadata":{"id":"fee","slug":"fee","version":"1"},"runtime":{"port":8080,"daprAppId":"fee"}}}`))
	add(FactUnitRepoBaseline, RepoBaseline{Unit: "fee", Proj: "p", Commit: "abc"})
	return fs
}

func assertCheckpointEqual(t *testing.T, want, got any) {
	t.Helper()
	if !bytes.Equal(checkpointJSON(t, want), checkpointJSON(t, got)) {
		t.Fatal("投影 JSON 字节不一致")
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("内部状态不一致：%#v / %#v", want, got)
	}
}

func TestCheckpointEverySplit(t *testing.T) {
	fs := mixedFacts(t)
	want, err := Project("fee", fs)
	if err != nil {
		t.Fatal(err)
	}
	for k := 0; k <= len(fs); k++ {
		_, snap, err := projectViewIncremental(nil, "fee", fs[:k])
		if err != nil {
			t.Fatal(k, err)
		}
		var base viewCheckpointSnapshot
		if err := json.Unmarshal(checkpointJSON(t, snap), &base); err != nil {
			t.Fatal(err)
		}
		got, _, err := projectViewIncremental(&base, "fee", fs[k:])
		if err != nil {
			t.Fatal(k, err)
		}
		assertCheckpointEqual(t, want, got)
	}
}

func TestLoadViewColdTail(t *testing.T) {
	s, m, gets := checkpointStore(t)
	ctx := t.Context()
	fs := mixedFacts(t)
	var h head
	// 直接装入已签链的测试数据，避免将 2000 次写入的 HTTP 耗时混入冷读测试。
	for i := 0; i < 2000; i++ {
		f := fs[i%len(fs)]
		if i >= len(fs) {
			f = fs[8+i%6]
		}
		f.Seq, f.Prev, f.PBC = i+1, h.Hash, "fee"
		f.Hash = hashFact(f)
		h = head{f.Seq, f.Hash}
		m.data[s.factKey("fee", f.Seq, f.Hash)] = checkpointJSON(t, f)
	}
	m.data[s.headKey("fee")] = checkpointJSON(t, h)
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 200})
	if _, err := s.LoadView(ctx, "fee"); err != nil {
		t.Fatal(err)
	}
	cold := New(s.c, s.state, s.prefix)
	gets.Store(0)
	if _, err := cold.LoadView(ctx, "fee"); err != nil || gets.Load() != 2 {
		t.Fatalf("同游标 GET=%d err=%v", gets.Load(), err)
	}
	for _, f := range fs[7:12] {
		if _, err := s.Append(ctx, "fee", f.Type, "seed", f.Payload); err != nil {
			t.Fatal(err)
		}
	}
	gets.Store(0)
	got, err := cold.LoadView(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	if gets.Load() != 7 {
		t.Fatalf("尾链 GET=%d", gets.Load())
	}
	t.Logf("2000 + 5 冷读 GET=%d，同游标 GET=2", gets.Load())
	all, err := cold.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	want, err := Project("fee", all)
	if err != nil {
		t.Fatal(err)
	}
	assertCheckpointEqual(t, want, got)
}

func TestCheckpointRecovery(t *testing.T) {
	for _, fault := range []string{"json", "schema", "future", "checksum", "fork", "headHash", "missing"} {
		t.Run(fault, func(t *testing.T) {
			s, m, gets := checkpointStore(t)
			ctx := t.Context()
			f, err := s.Append(ctx, "fee", FactPBCCreated, "seed", map[string]string{"name": "old"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.LoadView(ctx, "fee"); err != nil {
				t.Fatal(err)
			}
			key := s.checkpointKey("view", "fee")
			var e checkpointEnvelope
			if err := json.Unmarshal(m.data[key], &e); err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "schema":
				e.SchemaVersion++
			case "future":
				e.Seq += 50
			case "checksum":
				e.PayloadSHA256 = "bad"
			case "fork", "headHash":
				e.Hash = "other"
				data, err := base64.StdEncoding.DecodeString(e.InlineB64)
				if err != nil {
					t.Fatal(err)
				}
				e.PayloadSHA256 = e.digest(data)
			}
			m.data[key] = checkpointJSON(t, e)
			if fault == "json" {
				m.data[key] = []byte("{")
			}
			if fault == "missing" {
				delete(m.data, key)
				delete(m.etags, key)
			}
			if fault != "headHash" {
				if _, err := s.Append(ctx, "fee", FactPBCCreated, "seed", map[string]string{"name": "new"}); err != nil {
					t.Fatal(err)
				}
			}
			cold := New(s.c, s.state, s.prefix)
			cold.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 1})
			gets.Store(0)
			got, err := cold.LoadView(ctx, "fee")
			if err != nil || gets.Load() < 3 || (fault != "headHash" && got.Name != "new") {
				t.Fatalf("回落失败 %v GET=%d", err, gets.Load())
			}
			gets.Store(0)
			again, err := cold.LoadView(ctx, "fee")
			if err != nil || gets.Load() != 2 {
				t.Fatalf("重建失败 %v GET=%d", err, gets.Load())
			}
			assertCheckpointEqual(t, got, again)
			m.data[s.factKey("fee", 1, f.Hash)] = []byte("{}")
			m.data[key] = []byte("{")
			if _, err := cold.LoadView(ctx, "fee"); err == nil {
				t.Fatal("损坏的事实链被接受")
			}
		})
	}
}

func TestCheckpointChunks(t *testing.T) {
	s, m, gets := checkpointStore(t)
	ctx := t.Context()
	buf := make([]byte, 2<<20)
	_, _ = rand.New(rand.NewSource(12)).Read(buf)
	_, err := s.Append(ctx, "fee", FactArtifactDrafted, "seed", domain.Version{T: domain.Proto, V: "1", MD: base64.StdEncoding.EncodeToString(buf)})
	if err != nil {
		t.Fatal(err)
	}
	want, err := s.LoadView(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	var e checkpointEnvelope
	if err := json.Unmarshal(m.data[s.checkpointKey("view", "fee")], &e); err != nil || e.ChunkCount < 2 || e.InlineB64 != "" {
		t.Fatalf("未分片 %d %v", e.ChunkCount, err)
	}
	for i := 0; i < e.ChunkCount; i++ {
		if len(m.data[s.partKey(e, i)]) >= 4<<20 {
			t.Fatal("单键过大")
		}
	}
	gets.Store(0)
	got, err := s.LoadView(ctx, "fee")
	if err != nil || gets.Load() != int64(2+e.ChunkCount) {
		t.Fatalf("分片回读失败 %v", err)
	}
	assertCheckpointEqual(t, want, got)
	k := s.partKey(e, 1)
	delete(m.data, k)
	delete(m.etags, k)
	got, err = s.LoadView(ctx, "fee")
	if err != nil || len(m.data[k]) == 0 {
		t.Fatalf("缺片未恢复 %v", err)
	}
	assertCheckpointEqual(t, want, got)
	t.Logf("gzip 超过 1.5 MiB，分片数 %d", e.ChunkCount)
}

func TestCheckpointOtherProjections(t *testing.T) {
	s, _, _ := checkpointStore(t)
	ctx := t.Context()
	appendOne := func(ledger, typ, payload string) []Fact {
		t.Helper()
		if _, err := s.Append(ctx, ledger, typ, "seed", json.RawMessage(payload)); err != nil {
			t.Fatal(err)
		}
		fs, err := s.Load(ctx, ledger)
		if err != nil {
			t.Fatal(err)
		}
		return fs
	}
	for _, x := range [][2]string{
		{FactUnitCreated, `{"id":"u","proj":"p"}`}, {FactUnitRemoved, `{"id":"u"}`}, {FactUnitCreated, `{"id":"u","proj":"q"}`},
		{FactUnitRepoBound, `{"id":"u","repo":{"repo":"a/b","subdir":"src","role":"source","autoPr":true,"webhookId":"hook"}}`},
		{FactUnitCreated, `{"id":"u","proj":"q"}`},
		{FactUnitRepoUnbound, `{"id":"u"}`},
		{FactUnitRepoBound, `{"id":"u","repo":{"repo":"a/c"}}`},
		{FactUnitRemoved, `{"id":"u"}`}, {FactUnitCreated, `{"id":"u","proj":"q"}`},
	} {
		fs := appendOne("units", x[0], x[1])
		want, err := ProjectUnits(fs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadUnitsView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, want, got)
	}
	for _, x := range [][2]string{
		{FactWorkspaceCreated, `{"id":"w","name":"W"}`}, {FactWorkspaceMemberAdded, `{"ws":"w","id":"m","kind":"user"}`}, {FactRepoBaseline, `{"id":"p","commit":"abc"}`}, {FactProjectCreated, `{"id":"p","name":"P"}`},
		{FactProjectRepoBound, `{"id":"p","repo":{"repo":"org/legacy"}}`},
		{FactProjectAssemblyRepoBound, `{"id":"p","assemblyRepo":{"repo":"org/assembly","branch":"main","autoPr":true}}`},
		{FactProjectJoined, `{"id":"p","name":"P2"}`},
		{FactGatewayReconciled, `{"projectId":"p"}`},
		{FactMeshDLQReplayed, `{"projectId":"p"}`},
		{FactProjectAssemblyRepoUnbound, `{"id":"p"}`},
		{FactProjectRepoUnbound, `{"id":"p"}`},
		{FactProjectAssemblyRepoBound, `{"id":"p","repo":{"repo":"org/assembly"}}`},
		{FactProjectAssemblyRepoUnbound, `{"id":"p"}`},
		{FactProjectArchived, `{"id":"p"}`},
	} {
		fs := appendOne("projects", x[0], x[1])
		want, err := ProjectProjects(fs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadProjectsView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, want, got)
	}
	for _, x := range [][2]string{
		{FactReleaseBatch, `{"id":"b","units":[{"id":"u"}]}`}, {FactReleaseProgress, `{"id":"b","unit":"u","batchIndex":0}`}, {FactReleaseRollback, `{"id":"b"}`},
	} {
		fs := appendOne("releases", x[0], x[1])
		want, err := ProjectReleases(fs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadReleasesView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, want, got)
	}
}

func TestCheckpointConfigAndTailIntegrity(t *testing.T) {
	s, m, gets := checkpointStore(t)
	ctx := t.Context()
	shared := s.Shared()
	if _, err := shared.Append(ctx, "fee", FactPBCCreated, "seed", map[string]string{"name": "u"}); err != nil {
		t.Fatal(err)
	}
	key := shared.checkpointKey("view", "fee")
	for _, cfg := range []CheckpointConfig{{Enabled: false, Interval: 1}, {Enabled: true, Interval: 0}, {Enabled: true, Interval: 2}} {
		s.SetCheckpointConfig(cfg)
		if _, err := s.Shared().LoadView(ctx, "fee"); err != nil || m.data[key] != nil {
			t.Fatalf("不应写入 %+v %v", cfg, err)
		}
	}
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 1})
	if _, err := shared.LoadView(ctx, "fee"); err != nil || m.data[key] == nil || m.data[s.checkpointKey("view", "fee")] != nil {
		t.Fatal("前缀或配置未隔离", err)
	}
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 0})
	f, err := shared.Append(ctx, "fee", FactPBCCreated, "seed", map[string]string{"name": "u2"})
	if err != nil {
		t.Fatal(err)
	}
	gets.Store(0)
	if _, err := shared.LoadView(ctx, "fee"); err != nil || gets.Load() != 3 || m.etags[key] != 1 {
		t.Fatal("只读模式未使用快照或推进了游标", err)
	}
	f.Payload = json.RawMessage(`{}`)
	m.data[shared.factKey("fee", f.Seq, f.Hash)] = checkpointJSON(t, f)
	if _, err := shared.LoadView(ctx, "fee"); err == nil {
		t.Fatal("尾链事实篡改未拦截")
	}
}

func TestCheckpointAsyncSingleFlight(t *testing.T) {
	ctx := t.Context()
	m := newMem()
	started, release := make(chan struct{}), make(chan struct{})
	var block atomic.Bool
	var posts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if block.Load() && r.Method == http.MethodPost {
			if posts.Add(1) == 1 {
				close(started)
			}
			<-release
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		m.ServeHTTP(w, r)
	}))
	defer srv.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	s := New(dapr.New(srv.URL), "mem", "test/")
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 1, AsyncWrite: true})
	if _, err := s.Shared().Append(ctx, "units", FactUnitCreated, "seed", Unit{ID: "u"}); err != nil {
		t.Fatal(err)
	}
	block.Store(true)
	v, err := s.Shared().LoadUnitsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v.Units[0].Name = "BFF"
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("未触发异步写入")
	}
	for range 5 {
		v, err := s.Shared().LoadUnitsView(ctx)
		if err != nil || v.Units[0].Name != "" {
			t.Fatal("异步写入影响读取", err)
		}
	}
	unblock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.ckptMu.Lock()
		done := len(s.ckptInflight) == 0
		s.ckptMu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("失败后未释放刷写标记")
		}
		time.Sleep(time.Millisecond)
	}
	if posts.Load() != 1 {
		t.Fatalf("并发刷写 %d 次", posts.Load())
	}
}

func TestCheckpointEverySevenFacts(t *testing.T) {
	s, m, gets := checkpointStore(t)
	ctx := t.Context()
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 7})
	for i, f := range mixedFacts(t) {
		if _, err := s.Append(ctx, "fee", f.Type, "seed", f.Payload); err != nil {
			t.Fatal(err)
		}
		gets.Store(0)
		fs, err := s.Load(ctx, "fee")
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 && gets.Load() != 1 {
			t.Fatalf("第 %d 条写入后未沿旧游标推进缓存，GET=%d", i+1, gets.Load())
		}
		want, err := Project("fee", fs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadView(ctx, "fee")
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, want, got)
		if m.etags[s.checkpointKey("view", "fee")] != (i+1)/7 {
			t.Fatalf("第 %d 条刷写次数不符", i+1)
		}
	}
}

func TestSpecSyncCheckpointEverySplit(t *testing.T) {
	var fs []Fact
	add := func(typ string, p any) { fs = append(fs, factOf(t, len(fs)+1, typ, p)) }
	add(FactItemCreated, Item{ID: "i", Kind: "Story"})
	syncRepo := func(branch, sha, name string) {
		add(FactItemNote, ItemNote{ID: "i", Kind: "user", Action: domain.SpecAction(name), Text: "正文 " + sha, Source: "repo-pull", SourceCommit: sha, SourcePath: "specs/i/" + name})
		add(FactSpecRepoSynced, ItemSpecSyncState{ID: "i", Target: "repo", Branch: branch, RepoCommit: sha, Direction: "pull", Resolve: "repo", SpecFeature: domain.SpecFeature{FeatureDir: "specs/i", Files: map[string]domain.SpecFileBase{name: {BaseSHA256: domain.SpecSHA("正文 " + sha), PlatformNoteSeq: len(fs), RepoCommitSHA: sha}}}})
	}
	syncRepo("main", "a", "spec.md")
	syncRepo("review", "b", "plan.md")
	for range 101 {
		add(FactItemNote, ItemNote{ID: "i", Kind: "user", Text: "讨论"})
	}
	syncRepo("main", "c", "tasks.md")
	want, err := Project("fee", fs)
	if err != nil {
		t.Fatal(err)
	}
	for k := 0; k <= len(fs); k++ {
		_, snap, err := projectViewIncremental(nil, "fee", fs[:k])
		if err != nil {
			t.Fatal(k, err)
		}
		var restored viewCheckpointSnapshot
		if err = json.Unmarshal(checkpointJSON(t, snap), &restored); err != nil {
			t.Fatal(err)
		}
		got, _, err := projectViewIncremental(&restored, "fee", fs[k:])
		if err != nil {
			t.Fatal(k, err)
		}
		it := got.Items["i"]
		base := it.SpecBase("repo", "review", "specs/i")
		if base == nil || base.RepoCommit != "b" || SpecDocuments(got, it)["spec.md"] != "正文 a" {
			t.Fatalf("切分点 %d 丢失分支基线或窗口外规格", k)
		}
		assertCheckpointEqual(t, want, got)
	}
}

func TestCheckpointBrowserAcceptanceEverySplit(t *testing.T) {
	var facts []Fact
	add := func(typ string, payload any) { facts = append(facts, factOf(t, len(facts)+1, typ, payload)) }
	add(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "c", Digest: "build"}})
	add(FactPrototypeImported, PrototypeImport{MediaType: "text/html", Digest: "proto"})
	add(FactVisualDiffRun, VisualDiffResult{Commit: "c", Digest: "build", PrototypeDigest: "proto", Status: "completed", MaxDiffRatio: .005, Pages: []VisualPageDiff{
		{PageID: "home", Route: "/", Viewport: [2]int{1680, 1000}, DiffPixels: 16800, TotalPixels: 1680000, DiffRatio: .01, MaxDiffRatio: .005, BaselineDigest: "baseline", ActualDigest: "actual", DiffDigest: "diff"},
	}})
	add(FactAcceptanceE2ERun, E2EVerifyResult{Commit: "c", Digest: "build", Status: "completed", Pass: 1, Total: 2, Failures: []string{"case2"}})
	add(FactVisualDiffWaived, VisualWaiver{Commit: "c", PageID: "home", Reason: "动态列已复核"})
	want, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if n := want.VisualUnhandledFor("c"); n == nil || *n != 0 || !want.VisualDiff.Pages[0].Waived || want.E2E.Pass != 1 {
		t.Fatal("全量重放未保留豁免和 E2E 证据")
	}
	for k := 0; k <= len(facts); k++ {
		_, snap, err := projectViewIncremental(nil, "fee", facts[:k])
		if err != nil {
			t.Fatal(k, err)
		}
		var base viewCheckpointSnapshot
		if err = json.Unmarshal(checkpointJSON(t, snap), &base); err != nil {
			t.Fatal(k, err)
		}
		got, _, err := projectViewIncremental(&base, "fee", facts[k:])
		if err != nil {
			t.Fatal(k, err)
		}
		t.Logf("检查点位于第 %d 条事实之后", k)
		assertCheckpointEqual(t, want, got)
	}
}

func TestCheckpointMigrationEverySplit(t *testing.T) {
	var facts []Fact
	add := func(typ string, payload any) { facts = append(facts, factOf(t, len(facts)+1, typ, payload)) }
	add(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "old"}})
	add(FactMigrationVerified, MigrationVerifyResult{Commit: "old", Status: "passed", BaselineDB: MigrationDBCheck{Status: "initial_no_prior_tag"}})
	add(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "head"}})
	add(FactMigrationVerified, MigrationVerifyResult{Commit: "head", Status: "unknown"})
	add(FactMigrationVerified, MigrationVerifyResult{Commit: "head", Dialect: "postgres", Status: "passed",
		EmptyDB:       MigrationDBCheck{Status: "passed", AppliedVersions: []string{"V001", "V002"}, History: []MigrationHistory{{Version: "V001", Checksum: -1, Success: true}, {Version: "V002", Checksum: 2, Success: true}}},
		BaselineDB:    MigrationDBCheck{Status: "passed", BaselineTag: "v1", BaselineCommit: "old", PreservedRows: 1, SentinelHashes: []string{"biz:hash"}},
		SeedIsolation: SeedIsolationCheck{Passed: true, CheckedTables: 1}, PGConstraints: &PGConstraintCheck{Extensions: []string{"btree_gist"}, PartialIndexes: 1, ExclusionCount: 1, CheckConstraints: 1}})
	// 旧提交晚归的结果只能更新旧提交，不能覆盖 HEAD。
	add(FactMigrationVerified, MigrationVerifyResult{Commit: "old", Status: "failed", SeedIsolation: SeedIsolationCheck{LeakedTables: []string{"biz"}}})
	for end := 1; end <= len(facts); end++ {
		want, err := Project("fee", facts[:end])
		if err != nil {
			t.Fatal(err)
		}
		if end == 3 && want.MigrationVerify != nil {
			t.Fatal("新提交不得继承旧迁移结果")
		}
		if end == len(facts) && (want.MigrationVerify.Status != "passed" || want.MigrationVerifyByCommit["old"].Status != "failed") {
			t.Fatal("迁移结果串版")
		}
		for k := 0; k <= end; k++ {
			_, snap, err := projectViewIncremental(nil, "fee", facts[:k])
			if err != nil {
				t.Fatal(err)
			}
			var base viewCheckpointSnapshot
			if err = json.Unmarshal(checkpointJSON(t, snap), &base); err != nil {
				t.Fatal(err)
			}
			got, _, err := projectViewIncremental(&base, "fee", facts[k:end])
			if err != nil {
				t.Fatal(err)
			}
			assertCheckpointEqual(t, want, got)
			if got.MigrationVerify != got.MigrationVerifyByCommit[got.Commits[0].No] {
				t.Fatalf("切分 %d/%d 后 HEAD 引用不一致", k, end)
			}
		}
	}
}

func TestCheckpointContractDaprSecurityEverySplit(t *testing.T) {
	var facts []Fact
	add := func(typ string, payload any) { facts = append(facts, factOf(t, len(facts)+1, typ, payload)) }
	add(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "old"}})
	add(FactContractDaprVerified, ContractDaprVerifyResult{Commit: "old", OpenAPI: "failed", Missing: []string{"GET /old"}, Status: "not_applicable"})
	add(FactSecurityScanRun, SecurityScanResult{Commit: "old", Status: "unknown"})
	add(FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "head"}})
	add(FactContractDaprVerified, ContractDaprVerifyResult{Commit: "head", OpenAPI: "passed", Status: "passed", HasOutbox: true, Messages: []DaprMessageEvidence{{Topic: "meter.created", EventID: "e1", Source: "pbc-01", Type: "meter.created", SpecVersion: "1.0", OutboxDrained: true, CloudEventDigest: "sha256:fixture"}}})
	add(FactSecurityScanRun, SecurityScanResult{Commit: "head", Status: "completed", Counts: map[string]int{"HIGH": 1}, Findings: []SecurityFinding{{Tool: "trivy-vuln", ID: "CVE-1", Severity: "HIGH"}}})
	add(FactSecurityScanRun, SecurityScanResult{Commit: "old", Status: "completed"})
	add(FactContractDaprVerified, ContractDaprVerifyResult{Commit: "old", OpenAPI: "unknown", Status: "unknown"})
	for end := 1; end <= len(facts); end++ {
		want, err := Project("fee", facts[:end])
		if err != nil {
			t.Fatal(err)
		}
		if end == 4 && (want.ContractDapr != nil || want.SecurityScan != nil) {
			t.Fatal("新提交继承了旧证据")
		}
		if end == len(facts) && (want.ContractDapr.Messages[0].EventID != "e1" || want.SecurityScan.Counts["HIGH"] != 1 || want.SecurityScan.Unit != "fee") {
			t.Fatal("迟到证据覆盖了 HEAD")
		}
		for k := 0; k <= end; k++ {
			_, snap, err := projectViewIncremental(nil, "fee", facts[:k])
			if err != nil {
				t.Fatal(err)
			}
			var base viewCheckpointSnapshot
			if err = json.Unmarshal(checkpointJSON(t, snap), &base); err != nil {
				t.Fatal(err)
			}
			got, _, err := projectViewIncremental(&base, "fee", facts[k:end])
			if err != nil {
				t.Fatal(err)
			}
			assertCheckpointEqual(t, want, got)
			head := got.Commits[0].No
			if got.ContractDapr != got.ContractDaprByCommit[head] || got.SecurityScan != got.SecurityScansByCommit[head] {
				t.Fatalf("切分 %d/%d 后 HEAD 引用不一致", k, end)
			}
		}
	}
}

func TestProjectSecurityPolicy(t *testing.T) {
	p := domain.DefaultSecurityPolicy()
	p.ProjectID = "heating"
	p.RequireScanBeforeTag = true
	global := domain.DefaultSecurityPolicy()
	global.BlockSeverities = []string{"HIGH", "CRITICAL"}
	facts := []Fact{factOf(t, 1, FactOpsSecurityPolicyUpdated, p), factOf(t, 2, FactOpsSecurityPolicyUpdated, global)}
	want := map[string]domain.SecurityGatePolicy{"heating": p, "": global}
	assertCheckpointEqual(t, want, ProjectSecurityPolicy(facts))
}
