package wf_test

import (
	"net/http/httptest"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestBacklogWorkflowFailureRecordsOneTerminalFactWithoutDetailRead(t *testing.T) {
	sidecar := httptest.NewServer(newFakeState())
	t.Cleanup(sidecar.Close)
	ctx := t.Context()
	log := store.New(dapr.New(sidecar.URL), "fake", "isolated/")
	registry := log.Shared()
	const unit = "fee"
	const project = "project-a"
	registered, err := registry.Append(ctx, "units", store.FactUnitCreated, "PA", store.Unit{
		ID: unit, Proj: project, Kind: domain.KindPBC.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var notifications int
	log.Notify = func(unit string) {
		if unit == "fee" {
			notifications++
		}
	}
	for _, id := range []string{"workflow-failure", "finished-before-retry"} {
		fact, err := log.Append(ctx, unit, store.FactBacklogRunRequested, "PA", store.BacklogRunReservation{
			BacklogRunRequest: store.BacklogRunRequest{ID: id, UnitID: unit, ProjectID: project, RegistrySeq: registered.Seq},
			Contract:          &domain.BacklogRunContract{},
		})
		if err != nil {
			t.Fatal(err)
		}
		// 用已确认的账本事实作为夹具。内存状态存储无需实现 Dapr 事务端点。
		_, err = registry.Append(ctx, "units", store.FactBacklogRunGuard, "PA",
			store.AppendProof{Ledger: log.Ledger(unit), Seq: fact.Seq, Hash: fact.Hash})
		if err != nil {
			t.Fatal(err)
		}
	}
	in := wf.BacklogRunInput{ID: "workflow-failure", UnitID: unit, ProjectID: project, Ledger: "isolated/"}
	activities := &wf.Activities{D: wf.Deps{Log: log}}
	before := notifications
	for range 2 {
		result, err := activities.RecordBacklogRunFailure(ctx, in)
		if err != nil || result.Stage != "workflow" || result.Error == "" || result.PreviewReady {
			t.Fatalf("工作流失败应独立写入静态终态：%+v %v", result, err)
		}
	}
	if notifications-before != 1 {
		t.Fatalf("首次落链触发一次通知，重复活动不再触发：%d", notifications-before)
	}
	in.ID = "finished-before-retry"
	_, err = log.Append(ctx, unit, store.FactBacklogRunStarted, "DA", map[string]string{"id": in.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = log.AppendOp(ctx, unit, in.ID+"/finish", store.FactBacklogRunFinished, "DA", store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{ID: in.ID, Stage: "check", Error: "源码检查失败"},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := activities.RecordBacklogRunFailure(ctx, in)
	if err != nil || result.Stage != "check" {
		t.Fatalf("已有终态必须保留实际失败节点：%+v %v", result, err)
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	registryFacts, err := registry.Load(ctx, "units")
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.ProjectBacklogRuns(project, unit, "units", registryFacts, facts)
	if err != nil || len(runs) != 2 || runs[1].Status != "failed" || runs[1].FinishedSeq == 0 {
		t.Fatalf("终态回执应直接从账本可见：%+v %v", runs, err)
	}
}
