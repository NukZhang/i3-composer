package store

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

func TestBacklogProgressHonorsReservationAndAppendFailures(t *testing.T) {
	mem := newMem()
	var refuseWrites atomic.Bool
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && refuseWrites.Load() {
			http.Error(w, "存储暂不可写", http.StatusUnprocessableEntity)
			return
		}
		mem.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	log := New(dapr.New(sidecar.URL), "mem")
	ctx := t.Context()
	request := BacklogGenerationRequest{
		ID: "job", ProjectID: "project", UnitID: "fee", RegistrySeq: 1,
		SnapshotSeq: 1, SnapshotHash: "locked", WorkflowVersion: 2,
	}
	legacy := request
	legacy.ID, legacy.WorkflowVersion = "legacy", 0
	for _, in := range []BacklogGenerationRequest{request, legacy} {
		f, err := log.Append(ctx, "fee", FactBacklogGenerationRequested, "PA", in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := log.Append(ctx, "units", FactBacklogGenerationGuard, "PA",
			AppendProof{Ledger: "fee", Seq: f.Seq, Hash: f.Hash}); err != nil {
			t.Fatal(err)
		}
	}

	var notifications []string
	log.Notify = func(unit string) { notifications = append(notifications, unit) }
	other := request
	other.ProjectID = "another"
	if err := log.RecordBacklogGenerationProgress(ctx, "units", other, "plan"); err == nil {
		t.Fatal("项目不匹配时写入了执行进度")
	}
	if err := log.RecordBacklogGenerationProgress(ctx, "units", legacy, "plan"); err == nil {
		t.Fatal("旧执行没有进度活动，不能为它追加新的进度证据")
	}
	if err := log.RecordBacklogGenerationProgress(ctx, "units", request, "checks"); err == nil {
		t.Fatal("缺少 PA 输出时开始了 DA 阶段")
	}
	refuseWrites.Store(true)
	if err := log.RecordBacklogGenerationProgress(ctx, "units", request, "plan"); err == nil {
		t.Fatal("进度写入失败被吞掉")
	}
	facts, err := log.Load(ctx, "fee")
	if err != nil || len(facts) != 2 || len(notifications) != 0 {
		t.Fatalf("未提交的进度不应可见或通知订阅者：%+v，%+v，%v", facts, notifications, err)
	}
	refuseWrites.Store(false)

	for range 2 {
		if err := log.RecordBacklogGenerationProgress(ctx, "units", request, "plan"); err != nil {
			t.Fatal(err)
		}
	}
	artifacts := []BacklogGenerationArtifact{{Kind: "stories", Count: 1}, {Kind: "tasks", Count: 0}}
	if err := log.RecordBacklogGenerationProgress(ctx, "units", request, "plan", artifacts...); err != nil {
		t.Fatal(err)
	}
	if err := log.RecordBacklogGenerationProgress(ctx, "units", request, "checks"); err != nil {
		t.Fatal(err)
	}
	job, err := log.FinishBacklogGeneration(ctx, "units", request, BacklogGenerationResult{
		Error: "锁定的 AT 中有重复编号", Stage: "checks",
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != BacklogGenerationFailed || job.Stage != "checks" || job.StartedAt == "" ||
		job.Progress.Agent != "DA" || job.Progress.StartedAt == "" || !slices.Equal(job.Progress.Artifacts, artifacts) {
		t.Fatalf("记录终态时应保留已落账的进度和制品：%+v", job)
	}
	for _, stage := range []string{"plan", "checks"} {
		if err := log.RecordBacklogGenerationProgress(ctx, "units", request, stage); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.RecordBacklogGenerationProgress(ctx, "units", request, "checks", BacklogGenerationArtifact{
		Kind: "tests", Count: 2,
	}); err != nil {
		t.Fatal(err)
	}
	facts, err = log.Load(ctx, "fee")
	if err != nil || len(facts) != 6 || !slices.Equal(notifications, []string{"fee", "fee", "fee", "fee"}) {
		t.Fatalf("活动重放与迟到结果不得重复写入或通知：%+v，%+v，%v", facts, notifications, err)
	}
	for _, fact := range facts[2:5] {
		if fact.Type != FactBacklogGenerationProgressed || fact.OpID == "" {
			t.Fatalf("进度事实缺少活动幂等键：%+v", fact)
		}
	}
}
