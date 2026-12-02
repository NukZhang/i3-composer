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
		// 预约与它的凭据是一笔跨账本追加：凭据落在登记那本账（units）上，
		// 拆成两次普通写入的话，凭据本身的序号对不上，重放时谁也认不出这条预约。
		// 登记账本要先有游标（服务启动时由种子/自检建），凭据才有地方落。
		if err := log.Ensure(ctx, "units"); err != nil {
			t.Fatal(err)
		}
		// AfterSeq 指的是**写之前**登记账本的序号：上一条凭据落下去之后它已经变了，
		// 每条预约都要重新读一次，不能拿循环外读到的旧值。
		units, err := log.Load(ctx, "units")
		if err != nil {
			t.Fatal(err)
		}
		if in.ID == "legacy" {
			// 旧版本（WorkflowVersion=0）的预约是普通追加，没有凭据。
			if _, err := log.Append(ctx, "fee", FactBacklogGenerationRequested, "PA", in); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := log.Append(ctx, "fee", FactBacklogGenerationRequested, "PA", in, AppendCondition{
			Guard: &AppendGuard{Ledger: "units", AfterSeq: len(units), ProofType: FactBacklogGenerationGuard},
		}); err != nil {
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
