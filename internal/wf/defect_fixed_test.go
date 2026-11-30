package wf_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// seedRepairable 落一个「修复项 + 已提交 + 全过测试」的最小快照：
// 缺陷 → 修复项 → 一次修复提交 → 这次提交的测试全过。返回修复项号与提交号。
func seedRepairable(t *testing.T, log *store.Store, defect, repair, commit string) {
	t.Helper()
	ctx := context.Background()
	if err := log.Ensure(ctx, "fee"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "fee", store.FactItemCreated, "BA", store.Item{
		ID: repair, PBC: "fee", Kind: "Task", Type: "defect", Title: "修复 " + defect,
		Repair: &store.RepairRef{Defect: defect, Check: "AT-01", Commit: "1.0.1"},
	}); err != nil {
		t.Fatal(err)
	}
	// 修复提交：测试挂在同一 itemId 上，满足 verifySnapshot 对修复项的强约束。
	if _, err := log.Append(ctx, "fee", store.FactCommitCreated, "DA", store.CommitCreated{
		Commit: domain.Commit{No: commit, Msg: "修复 " + defect, Digest: "sha256:deadbeef"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "fee", store.FactTestRun, "x-qa", store.TestResult{
		ItemID: repair, Commit: commit, Pass: 3, Total: 3,
	}); err != nil {
		t.Fatal(err)
	}
}

// 修复项验过之后，账本里补一条「这个缺陷由这次提交修好」的关系事实（#137）。
func TestVerifiedRepairWritesDefectFixed(t *testing.T) {
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()
	log := store.New(dapr.New(ds.URL), "fake")
	acts := &wf.Activities{D: wf.Deps{Log: log}}

	seedRepairable(t, log, "BUG-118", "US-02", "1.0.2")
	in := wf.Input{ItemID: "US-02", PBC: "fee", Title: "修复账单", Type: "defect", Env: "test"}
	res, err := acts.Verified(context.Background(), wf.StepInput{Input: in, Step: 4, OpID: "op/v"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("修复项应验过：%s", res.Detail)
	}

	facts, err := log.Load(context.Background(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	var fixed *store.Fact
	for i := range facts {
		if facts[i].Type == store.FactDefectFixed {
			fixed = &facts[i]
		}
	}
	if fixed == nil {
		t.Fatal("修复项验过后应落 defect.fixed")
	}
	var p store.DefectFixed
	if err := json.Unmarshal(fixed.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.ID != "US-02" || p.Defect != "BUG-118" || p.Commit != "1.0.2" {
		t.Fatalf("关系事实应指向修复项、原缺陷与提交，实际 %+v", p)
	}
}

// Dapr 重放同一 activity：幂等键保证 defect.fixed 只落一条。
func TestVerifiedRepairDefectFixedIsIdempotent(t *testing.T) {
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()
	log := store.New(dapr.New(ds.URL), "fake")
	acts := &wf.Activities{D: wf.Deps{Log: log}}

	seedRepairable(t, log, "BUG-118", "US-02", "1.0.2")
	in := wf.Input{ItemID: "US-02", PBC: "fee", Title: "修复账单", Type: "defect", Env: "test"}
	step := wf.StepInput{Input: in, Step: 4, OpID: "op/v"}
	for range 2 {
		res, err := acts.Verified(context.Background(), step)
		if err != nil {
			t.Fatal(err)
		}
		if !res.OK {
			t.Fatalf("重放也应成功：%s", res.Detail)
		}
	}
	facts, err := log.Load(context.Background(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range facts {
		if f.Type == store.FactDefectFixed {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("重放后 defect.fixed 应只有一条，实际 %d", n)
	}
}

// 普通（非修复）工作项验过不写 defect.fixed：关系只在真有缺陷时成立。
func TestVerifiedOrdinaryItemWritesNoDefectFixed(t *testing.T) {
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()
	log := store.New(dapr.New(ds.URL), "fake")
	acts := &wf.Activities{D: wf.Deps{Log: log}}

	ctx := context.Background()
	if err := log.Ensure(ctx, "fee"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "fee", store.FactItemCreated, "BA", store.Item{
		ID: "US-01", PBC: "fee", Kind: "Story", Type: "feature", Title: "账单一览",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "fee", store.FactCommitCreated, "DA", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1", Digest: "sha256:feedface"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "fee", store.FactTestRun, "x-qa", store.TestResult{
		ItemID: "US-01", Commit: "1.0.1", Pass: 2, Total: 2,
	}); err != nil {
		t.Fatal(err)
	}
	in := wf.Input{ItemID: "US-01", PBC: "fee", Title: "账单一览", Type: "feature", Env: "test"}
	res, err := acts.Verified(ctx, wf.StepInput{Input: in, Step: 4, OpID: "op/v"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("普通项应验过：%s", res.Detail)
	}
	facts, err := log.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Type == store.FactDefectFixed {
			t.Fatalf("非修复项不应落 defect.fixed：%+v", f)
		}
	}
}
