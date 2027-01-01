package store

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
)

type purgeTestMem struct {
	m *memDapr
}

func newPurgeTestStore(t *testing.T) (*Store, *purgeTestMem) {
	t.Helper()
	m := newMem()
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	return New(dapr.New(srv.URL), "mem"), &purgeTestMem{m: m}
}

func (p *purgeTestMem) keysContaining(sub string) []string {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	var out []string
	for k := range p.m.data {
		if strings.Contains(k, sub) {
			out = append(out, k)
		}
	}
	return out
}

func (p *purgeTestMem) deleteKey(k string) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	delete(p.m.data, k)
	delete(p.m.etags, k)
}

func TestPurgeLedgerDeletesFactsCheckpointsIndexesAndSupportsResume(t *testing.T) {
	st, raw := newPurgeTestStore(t)
	st.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 1, AsyncWrite: false})

	ctx := t.Context()
	if err := st.Ensure(ctx, "u-purge"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, "u-purge", FactPBCCreated, "BA", map[string]any{"name": "待删单元", "kind": "pbc"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, "u-purge", FactItemCreated, "PA", map[string]any{"id": "S-1", "title": "工作项 1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, "u-purge", FactCommitCreated, "SA", map[string]any{"no": "1.0.1", "digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}); err != nil {
		t.Fatal(err)
	}
	// 触发同步 Checkpoint 与 4 类派生读索引写入（含 item-facts 分片）。
	if _, err := st.LoadView(ctx, "u-purge"); err != nil {
		t.Fatal(err)
	}
	// 同时写入另一个不相关单元，验证零误伤。
	if err := st.Ensure(ctx, "u-keep"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, "u-keep", FactPBCCreated, "BA", map[string]any{"name": "保留单元", "kind": "pbc"}); err != nil {
		t.Fatal(err)
	}

	beforeKeys := raw.keysContaining("u-purge")
	if len(beforeKeys) < 8 {
		t.Fatalf("expected facts + checkpoint + indexes for u-purge, got %v", beforeKeys)
	}

	// 模拟前一次清理中途删除了 seq=1 后崩溃，再次调用 PurgeLedger 应可完整续清剩余全部键。
	facts, err := st.Load(ctx, "u-purge")
	if err != nil || len(facts) != 3 {
		t.Fatalf("load u-purge: len=%d err=%v", len(facts), err)
	}
	raw.deleteKey(st.factKey("u-purge", facts[0].Seq, facts[0].Hash))

	res, err := st.PurgeLedger(ctx, "u-purge")
	if err != nil {
		t.Fatalf("PurgeLedger failed: %v", err)
	}
	if !res.HeadDeleted || res.FactKeys != 2 || res.CheckpointKeys == 0 || res.IndexKeys < 5 {
		t.Fatalf("unexpected purge stats: %+v", res)
	}

	// u-purge 所有键必须全部物理清空，且读缓存已清除。
	if left := raw.keysContaining("u-purge"); len(left) != 0 {
		t.Fatalf("u-purge keys should be completely purged, remaining: %v", left)
	}
	if loaded, err := st.Load(ctx, "u-purge"); err != nil || len(loaded) != 0 {
		t.Fatalf("Load after purge should return empty, got len=%d err=%v", len(loaded), err)
	}

	// u-keep 完好无损。
	kept, err := st.Load(ctx, "u-keep")
	if err != nil || len(kept) != 1 {
		t.Fatalf("u-keep should be untouched, got len=%d err=%v", len(kept), err)
	}
}

func TestSharedLedgerTombstonesPreserveOtherProjectsSeqAndConsistency(t *testing.T) {
	st, _ := newPurgeTestStore(t)
	st.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 2, AsyncWrite: false})
	ctx := t.Context()

	for _, name := range []string{"projects", "units", "releases"} {
		if err := st.Ensure(ctx, name); err != nil {
			t.Fatal(err)
		}
	}

	// 两个项目 p-del 与 p-keep 交替写入，确认删除 p-del 绝不影响 p-keep 的 DraftSeq、RegistrySeq 与哈希链一致性。
	_, _ = st.Append(ctx, "projects", FactProjectCreated, "BA", map[string]any{"id": "p-del", "name": "待删项目"})
	_, _ = st.Append(ctx, "projects", FactProjectCreated, "BA", map[string]any{"id": "p-keep", "name": "保留项目"})
	_, _ = st.Append(ctx, "projects", FactRepoBaseline, "BA", RepoBaseline{Proj: "p-del", Commit: "abc"})
	_, _ = st.Append(ctx, "projects", FactRepoBaseline, "BA", RepoBaseline{Proj: "p-keep", Commit: "def"})
	_, _ = st.Append(ctx, "projects", FactADDesignPBCBound, "BA", ADDesignBinding{ProjectID: "p-keep", RunID: "r1", PBCID: "c1", UnitID: "u-keep-1"})
	_, _ = st.Append(ctx, "projects", FactADDesignPBCBound, "BA", ADDesignBinding{ProjectID: "p-keep", RunID: "r1", PBCID: "c2", UnitID: "u-keep-2"})

	fUDel, _ := st.Append(ctx, "units", FactUnitCreated, "BA", Unit{ID: "u-del-1", Name: "待删单元", Kind: "pbc", Proj: "p-del"})
	fUKeep1, _ := st.Append(ctx, "units", FactUnitCreated, "BA", Unit{ID: "u-keep-1", Name: "保留单元1", Kind: "pbc", Proj: "p-keep"})
	fUKeep2, _ := st.Append(ctx, "units", FactUnitCreated, "BA", Unit{ID: "u-keep-2", Name: "保留单元2", Kind: "pbc", Proj: "p-keep"})
	fBRD, _ := st.Append(ctx, "units", FactBRDSaved, "BA", map[string]any{"proj": "p-keep", "v": "v1.0", "st": domain.StDraft, "text": "保留项目 BRD"})
	_, _ = st.Append(ctx, "units", FactBRDConfirmed, "BA", BRDConfirmation{Proj: "p-keep", V: "v1.0", DraftSeq: fBRD.Seq})
	_, _ = st.Append(ctx, "units", FactBRDSaved, "BA", map[string]any{"proj": "p-del", "v": "v1.0", "st": domain.StDraft, "text": "待删项目 BRD"})
	_, _ = st.Append(ctx, "units", FactBlueprintEdge, "SA", BlueprintEdgeSet{
		Proj:  "p-keep",
		Edges: []BlueprintEdgeFact{{From: "u-keep-2", To: "u-keep-1", Via: "OrderAPI"}},
	})

	_, _ = st.Append(ctx, "releases", FactReleaseBatch, "SA", ReleaseBatch{
		ID: "rel-del", Proj: "p-del", Env: "test", Status: "active", Units: []ReleaseUnit{{ID: "u-del-1", Status: "deployed"}},
	})
	_, _ = st.Append(ctx, "releases", FactReleaseBatch, "SA", ReleaseBatch{
		ID: "rel-keep", Proj: "p-keep", Env: "test", Status: "active", Units: []ReleaseUnit{{ID: "u-keep-1", Status: "deployed"}},
	})

	// 先触发一次检查点落盘。
	if _, err := st.LoadProjectsView(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadUnitsView(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadReleasesView(ctx); err != nil {
		t.Fatal(err)
	}

	// 1) 删除单个单元 u-keep-1（先写 deleting 栅栏再落 unit.purged）。
	_, _ = st.Append(ctx, "units", FactUnitPurgeStarted, "BA", UnitPurgeStartedPayload{ID: "u-keep-1", Proj: "p-keep", CreatedSeq: fUKeep1.Seq, JobID: "job-u1"})
	uvMid, err := st.LoadUnitsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundDeleting := false
	for _, u := range uvMid.Units {
		if u.ID == "u-keep-1" && u.Deleting {
			foundDeleting = true
		}
	}
	if !foundDeleting {
		t.Fatalf("expected u-keep-1 Deleting=true after unit.purge.started")
	}

	_, _ = st.Append(ctx, "units", FactUnitPurged, "BA", UnitPurgedPayload{ID: "u-keep-1", Proj: "p-keep", CreatedSeq: fUKeep1.Seq, JobID: "job-u1"})
	_, _ = st.Append(ctx, "projects", FactUnitPurged, "BA", UnitPurgedPayload{ID: "u-keep-1", Proj: "p-keep", CreatedSeq: fUKeep1.Seq, JobID: "job-u1"})

	// 验证 u-keep-1 已从 Units 和 Removed 同时移除，且宏观 AD 绑定已释放，蓝图悬空边已清除。
	uvAfterUnit, err := st.LoadUnitsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, inRemoved := uvAfterUnit.Removed["u-keep-1"]; inRemoved {
		t.Fatalf("purged unit must NOT remain in UnitsView.Removed")
	}
	for _, u := range uvAfterUnit.Units {
		if u.ID == "u-keep-1" {
			t.Fatalf("purged unit still in UnitsView.Units")
		}
		if u.ID == "u-keep-2" && u.RegistrySeq != fUKeep2.Seq {
			t.Fatalf("u-keep-2 RegistrySeq mutated: got %d want %d", u.RegistrySeq, fUKeep2.Seq)
		}
	}
	projFacts, _ := st.Load(ctx, "projects")
	if _, bound := UnitADDesignBinding(projFacts, "p-keep", "u-keep-1"); bound {
		t.Fatalf("u-keep-1 AD binding should be cleared after unit.purged")
	}
	if _, bound := UnitADDesignBinding(projFacts, "p-keep", "u-keep-2"); !bound {
		t.Fatalf("u-keep-2 AD binding should remain intact")
	}
	unitFacts, _ := st.Load(ctx, "units")
	bpKeep, err := ProjectBlueprint(unitFacts, "p-keep")
	if err != nil || len(bpKeep.Edges) != 0 {
		t.Fatalf("dangling blueprint edge to purged u-keep-1 should be cleared: %+v err=%v", bpKeep.Edges, err)
	}

	// 同名/同 ID 重建 u-keep-1 不再被标记为 Reregistered！
	_, _ = st.Append(ctx, "units", FactUnitCreated, "BA", Unit{ID: "u-keep-1", Name: "重建单元", Kind: "pbc", Proj: "p-keep"})
	uvRecreated, err := st.LoadUnitsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range uvRecreated.Units {
		if u.ID == "u-keep-1" && (u.Reregistered || u.ScopeStartSeq != 0) {
			t.Fatalf("recreated unit after purge should have clean ID without Reregistered/ScopeStartSeq: %+v", u)
		}
	}

	// 2) 删除整个项目 p-del。
	_, _ = st.Append(ctx, "projects", FactProjectDeleteStarted, "BA", ProjectDeleteStartedPayload{ID: "p-del", JobID: "job-pdel"})
	pvMid, err := st.LoadProjectsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	projDeleting := false
	for _, p := range pvMid.Projects {
		if p.ID == "p-del" && p.Deleting {
			projDeleting = true
		}
	}
	if !projDeleting {
		t.Fatalf("expected p-del Deleting=true")
	}

	_, _ = st.Append(ctx, "units", FactUnitPurged, "BA", UnitPurgedPayload{ID: "u-del-1", Proj: "p-del", CreatedSeq: fUDel.Seq})
	_, _ = st.Append(ctx, "units", FactProjectDeleted, "BA", ProjectDeletedPayload{ID: "p-del"})
	_, _ = st.Append(ctx, "releases", FactProjectDeleted, "BA", ProjectDeletedPayload{ID: "p-del"})
	_, _ = st.Append(ctx, "projects", FactProjectDeleted, "BA", ProjectDeletedPayload{ID: "p-del"})

	pvAfter, err := st.LoadProjectsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pvAfter.Projects) != 1 || pvAfter.Projects[0].ID != "p-keep" {
		t.Fatalf("only p-keep should remain in ProjectsView, got %+v", pvAfter.Projects)
	}

	// 验证 p-keep 的 BRDConfirmation.DraftSeq 完整可重放无报错，而 p-del 的 BRD 已清空。
	unitFactsAfter, _ := st.Load(ctx, "units")
	brdKeep, err := ProjectBRD(unitFactsAfter, "p-keep")
	if err != nil || brdKeep.ConfirmedVersion != "v1.0" {
		t.Fatalf("p-keep BRD replay failed or lost confirmation: %+v err=%v", brdKeep, err)
	}
	brdDel, err := ProjectBRD(unitFactsAfter, "p-del")
	if err != nil || len(brdDel.Vers) != 0 {
		t.Fatalf("p-del BRD should be empty after project.deleted: %+v err=%v", brdDel, err)
	}

	rvAfter, err := st.LoadReleasesView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rvAfter.Batches) != 1 || rvAfter.Batches[0].ID != "rel-keep" {
		t.Fatalf("only rel-keep should remain in ReleasesView, got %+v", rvAfter.Batches)
	}

	// 验证三大共享账本的一致性报告 100% ByteEqual && IndexEqual！
	for _, ledger := range []string{"projects", "units", "releases"} {
		report, err := VerifyLedgerConsistency(ctx, st, ledger, ledger)
		if err != nil {
			t.Fatalf("VerifyLedgerConsistency(%s) err: %v", ledger, err)
		}
		if !report.ByteEqual || !report.IndexEqual {
			t.Fatalf("VerifyLedgerConsistency(%s) mismatch: %+v", ledger, report)
		}
	}
}

func TestCASMarkAndSweepGCRespectsSharedBlobsAndGracePeriod(t *testing.T) {
	st, _ := newPurgeTestStore(t)
	ctx := t.Context()

	artDir := filepath.Join(t.TempDir(), "artifacts")
	artStore := artifacts.New(artDir)
	sharedDigest, _, err := artStore.PutIsolated([]byte("shared-blob-content"))
	if err != nil {
		t.Fatal(err)
	}
	deadDigest, _, err := artStore.PutIsolated([]byte("dead-blob-content"))
	if err != nil {
		t.Fatal(err)
	}
	freshDigest, _, err := artStore.Put([]byte("fresh-inflight-content"))
	if err != nil {
		t.Fatal(err)
	}

	// 把 sharedDigest 和 deadDigest 改旧，模拟已过宽限期；freshDigest 保持最新（宽限期内）。
	oldTime := time.Now().Add(-10 * time.Minute)
	for _, d := range []string{sharedDigest, deadDigest} {
		hexPart := d[len("sha256:"):]
		_ = os.Chtimes(filepath.Join(artDir, "blobs", "sha256", hexPart), oldTime, oldTime)
		_ = os.Chtimes(filepath.Join(artDir, "isolated", hexPart), oldTime, oldTime)
	}

	for _, name := range []string{"projects", "units", "releases", "agents", "u-alive"} {
		if err := st.Ensure(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = st.Append(ctx, "u-alive", FactBuildSucceeded, "SA", map[string]any{"digest": sharedDigest})

	live, err := st.CollectLiveArtifactDigests(ctx, []string{"u-alive"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !live[sharedDigest] || live[deadDigest] {
		t.Fatalf("unexpected live set: shared=%v dead=%v", live[sharedDigest], live[deadDigest])
	}

	sweep, err := artStore.SweepUnreferenced(live, 5*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if sweep.Deleted != 1 || sweep.Kept != 1 || sweep.GraceSkipped != 1 {
		t.Fatalf("unexpected sweep stats: %+v", sweep)
	}
	if !artStore.Exists(sharedDigest) {
		t.Fatalf("shared live blob must NOT be deleted")
	}
	if artStore.Exists(deadDigest) {
		t.Fatalf("dead unreferenced blob should be deleted")
	}
	if isolated, _ := artStore.RequiresIsolatedRuntime(deadDigest); isolated {
		t.Fatalf("dead isolated marker should also be removed")
	}
	if !artStore.Exists(freshDigest) {
		t.Fatalf("fresh blob within grace period must NOT be deleted")
	}

	// 私有会话转录目录 GC 验证。
	sessDir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	privStore, err := artifacts.NewPrivate(sessDir)
	if err != nil {
		t.Fatal(err)
	}
	keepSessDigest, _, err := privStore.Put([]byte("alive-session-msg"))
	if err != nil {
		t.Fatal(err)
	}
	deadSessDigest, _, err := privStore.Put([]byte("purged-session-msg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Ensure(ctx, SessionLedger("S-ALIVE")); err != nil {
		t.Fatal(err)
	}
	_, _ = st.Append(ctx, SessionLedger("S-ALIVE"), FactSessionAppended, "BA", map[string]any{
		"ref": map[string]any{"digest": keepSessDigest, "bytes": 17},
	})
	liveSess, err := st.CollectLiveSessionDigests(ctx, []string{"S-ALIVE"})
	if err != nil {
		t.Fatal(err)
	}
	sessSweep, err := privStore.SweepUnreferenced(liveSess, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if sessSweep.Deleted != 1 || !privStore.Exists(keepSessDigest) || privStore.Exists(deadSessDigest) {
		t.Fatalf("unexpected private session sweep: %+v", sessSweep)
	}
}
