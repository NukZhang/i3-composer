package wf_test

import (
	"net/http/httptest"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestSpecAdvanceReadsDurableDecision(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(newFakeState())
	defer server.Close()
	log := store.New(dapr.New(server.URL), "fake")
	acts := &wf.Activities{D: wf.Deps{Log: log}}
	const unit, id = "visitor", "US-1"
	item := store.Item{ID: id, PBC: unit, Title: "访客申请", Kind: "Story"}
	if _, err := log.Append(ctx, unit, store.FactItemCreated, "BA", item); err != nil {
		t.Fatal(err)
	}
	draft := store.SpecDeliveryFact{ID: id, State: domain.SpecDelivery{
		Round: 1, Revision: 1, Stage: domain.SpecDraft, Spec: domain.ServiceSpec{Entity: "访客申请"},
	}}
	if _, err := log.Append(ctx, unit, store.FactSpecDelivery, "BA", draft); err != nil {
		t.Fatal(err)
	}
	in := wf.Input{PBC: unit, ItemID: id, Title: item.Title, SpecStart: &wf.SpecStart{
		Round: 1, Revision: 1, By: "DA", Instance: "test-visitor-US-1",
	}}
	step := wf.StepInput{Input: in, OpID: "test-visitor-US-1"}
	result, err := acts.AdvanceSpec(ctx, step)
	if err != nil || result.Detail != domain.SpecClarification {
		t.Fatalf("应进入待澄清：%+v %v", result, err)
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	if view.Items[id].Run != "running" || len(view.Commits) != 0 {
		t.Fatalf("开始澄清未生成提交：%+v %+v", view.Items[id], view.Commits)
	}
	approved := *view.Items[id].SpecDelivery
	approved.Stage, approved.Revision, approved.ApprovedBy = domain.SpecApproved, approved.Revision+1, "DA"
	if _, err := log.Append(ctx, unit, store.FactSpecDelivery, "DA", store.SpecDeliveryFact{ID: id, State: approved}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err = acts.AdvanceSpec(ctx, step)
		if err != nil || result.Detail != domain.SpecRunning {
			t.Fatalf("工作流应从账本恢复批准：%+v %v", result, err)
		}
	}
	facts, err = log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	history, err := store.SpecDeliveryHistory(facts, id)
	if err != nil || len(history) != 4 || history[0].Stage != domain.SpecRunning {
		t.Fatalf("活动重试只能写入一条开始执行事实：%+v %v", history, err)
	}
}
