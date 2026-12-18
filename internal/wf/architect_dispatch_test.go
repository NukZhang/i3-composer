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

// Workflow 侧的派单表（IL48ZS）：一次「新建」交付会生成整棵制品树，
// 每条 artifact.drafted 的 By 都必须是自己那个岗位——AD 归 x-architect，
// Code 仍归 x-fe，AT 归 x-qa，PRD / Backlog 归 x-ba，Proto 归 x-ui。
//
// 不传 Exec：本用例只核「谁生成的这一笔账」，不核正文。正文为空也不影响
// By 的落账路径，正是这里要锁的形状。
func TestGenArtifactsDispatchesADToArchitect(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := context.Background()
	log := store.New(dapr.New(ds.URL), "fake")
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费缴费", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log}}
	in := wf.Input{ItemID: "US-01", PBC: "fee", Title: "批量生成缴费单", Type: "new"}
	res, err := acts.GenArtifacts(ctx, wf.StepInput{Input: in, Step: 0, OpID: "op/architect"})
	if err != nil || !res.OK {
		t.Fatalf("GenArtifacts 失败：%+v %v", res, err)
	}
	facts, err := log.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	want := map[domain.Artifact]string{
		domain.PRD:     "x-ba",
		domain.Proto:   "x-ui",
		domain.AD:      "x-architect",
		domain.AT:      "x-qa",
		domain.Backlog: "x-ba",
		domain.Code:    "x-fe",
	}
	got := map[domain.Artifact]string{}
	for _, f := range facts {
		if f.Type != store.FactArtifactDrafted {
			continue
		}
		var v domain.Version
		if err := json.Unmarshal(f.Payload, &v); err != nil {
			t.Fatal(err)
		}
		got[v.T] = v.By
	}
	for tpe, by := range want {
		if got[tpe] != by {
			t.Fatalf("%s 应由 %s 生成，实际 By=%q（全部：%v）", tpe, by, got[tpe], got)
		}
	}
}
