package wf_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 代码版本的追溯链（Gitee #IL2RJB）：代码版本 ← 契约版本 ← AD 版本。
//
// 生成输入带出契约所在那一版 AD 的版本号的纯函数用例在包内
// （internal/wf/contract_input_test.go）；这里验的是「账本上真的记了」。

// 普通交付这条路径：生成代码的版本上要记交易契约引用。
func TestGenArtifactsRecordsContractRefForCode(t *testing.T) {
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()
	log := store.New(dapr.New(ds.URL), "fake")
	if err := log.Ensure(context.Background(), "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(context.Background(), "units", store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费缴费", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(context.Background(), "fee"); err != nil {
		t.Fatal(err)
	}
	md := "# 技术设计\n\n## 接口\n\n| 方法 | 路径 | 说明 | 入参 | 出参 |\n|---|---|---|---|---|\n" +
		"| GET | `/api/fees` | 列表 | account | id |\n\n## 数据模型\n\n| 实体 | 字段 |\n|---|---|\n| 账单 | id:bigint* |\n"
	c, _ := domain.ExtractADStructure(md, "1.0.1")
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PO", "12-16 10:00"
	if _, err := log.Append(context.Background(), "fee", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.AD, V: "1.0.1", At: "12-16 10:00", By: "x-fe", Source: "生成", St: domain.StDraft, MD: md, Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	exec := &contractRefExecutor{files: contractRefFiles()}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	unit := wf.UnitInfo{ID: "fee", Name: "收费缴费", Kind: "pbc"}
	in := wf.Input{ItemID: "US-01", PBC: "fee", Title: "批量生成缴费单", Type: "new", Unit: &unit}
	if _, err := acts.GenArtifacts(context.Background(), wf.StepInput{Input: in, Step: 0, OpID: "op/g"}); err != nil {
		t.Fatal(err)
	}
	facts, err := log.Load(context.Background(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	var code domain.Version
	for _, f := range facts {
		if f.Type != store.FactArtifactDrafted {
			continue
		}
		var v domain.Version
		if err := json.Unmarshal(f.Payload, &v); err != nil {
			t.Fatal(err)
		}
		if v.T == domain.Code {
			code = v
		}
	}
	if code.Contract == nil {
		t.Fatalf("代码版本要记追溯引用：%+v", code)
	}
	if code.Contract.V != "1.0.1" || code.Contract.By != "PO" {
		t.Fatalf("追溯引用应指到契约版本与确认人：%+v", code.Contract)
	}
	for _, r := range code.DF {
		if r.T == domain.AD {
			t.Fatalf("契约引用不能塞进 DF（会让引用闭合闸误判）：%+v", code.DF)
		}
	}
	if chain := code.Contract.Chain(); chain == "" || !strings.Contains(chain, "1.0.1") {
		t.Fatalf("追溯链要能读出来：%q", chain)
	}
}

type contractRefExecutor struct{ files map[string]string }

func (e *contractRefExecutor) Doc(context.Context, wf.GenerationInput, domain.Artifact) (string, error) {
	return "# 文档\n", nil
}
func (e *contractRefExecutor) Code(context.Context, wf.GenerationInput) (map[string]string, error) {
	return e.files, nil
}
func (e *contractRefExecutor) Acceptances(context.Context, wf.UnitInfo, string, string) []domain.Check {
	return nil
}
func (e *contractRefExecutor) Test(context.Context, string, string, domain.UnitKind, map[string]string, ...*domain.ExecutionPlan) (wf.TestOut, error) {
	return wf.TestOut{}, nil
}
func (e *contractRefExecutor) Build(context.Context, string, string, domain.UnitKind, map[string]string, ...*domain.ExecutionPlan) (wf.BuildOut, error) {
	return wf.BuildOut{}, nil
}
func (e *contractRefExecutor) Deploy(context.Context, string, string, string, string, bool, ...*domain.ExecutionPlan) (wf.DeployResult, error) {
	return wf.DeployResult{}, nil
}

func contractRefFiles() map[string]string {
	return map[string]string{
		"go.mod":  "module i3/fee\n\ngo 1.22\n",
		"main.go": "package main\n\nfunc main() {}\n",
	}
}

// 收敛重算时必须保住「这一版 AD 被确认过」这件事（Gitee #IL2RJB / #IL2RJA）。
//
// 手工维护的 AD 版本在收敛时被原样复制到新版本号上：如果只抄正文、不抄
// Structured，契约就在第一次收敛时丢了——之后代码生成会静默退回 AD 正文，
// 而账本上看起来像是「人从来没确认过」。
func TestConvergeKeepsConfirmedStructureOnManualPlan(t *testing.T) {
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()
	log := store.New(dapr.New(ds.URL), "fake")
	ctx := context.Background()
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费缴费", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(ctx, "fee"); err != nil {
		t.Fatal(err)
	}
	md := "# 技术设计\n\n## 接口\n\n| 方法 | 路径 | 说明 | 入参 | 出参 |\n|---|---|---|---|---|\n" +
		"| GET | `/api/fees` | 列表 | account | id |\n\n## 数据模型\n\n| 实体 | 字段 |\n|---|---|\n| 账单 | id:bigint* |\n"
	c, _ := domain.ExtractADStructure(md, "1.0.1")
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PO", "12-16 10:00"
	// AD 1.0.1 的 DF 指向 PRD / 原型当时那一版：之后上游一变，它就待收敛。
	if _, err := log.Append(ctx, "fee", store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.AD, V: "1.0.1", At: "12-16 10:00", By: "PA", Source: domain.SourceManual,
		St: domain.StDraft, MD: md, Structured: &c,
		DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.Proto, V: "1.0.1"}},
	}); err != nil {
		t.Fatal(err)
	}
	// 落 PRD 与原型，再各落一版新版：AD 因上游变化进入待收敛。
	for _, ver := range []domain.Version{
		{T: domain.PRD, V: "1.0.1", At: "12-16 10:00", By: "x-ba", Source: "生成", St: domain.StDraft, MD: "# 需求\n"},
		{T: domain.Proto, V: "1.0.1", At: "12-16 10:00", By: "x-ui", Source: "生成", St: domain.StDraft, MD: "# 原型\n"},
		{T: domain.Proto, V: "1.0.2", At: "12-16 10:01", By: "PA", Source: domain.SourceManual, St: domain.StDraft, MD: "# 原型（改）\n"},
	} {
		if _, err := log.Append(ctx, "fee", store.FactArtifactDrafted, "PA", ver); err != nil {
			t.Fatal(err)
		}
	}

	// 先确认确实有东西要收敛：否则这条用例在「什么都没发生」时也会绿。
	before, err := log.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	bv, err := store.Project("fee", before)
	if err != nil {
		t.Fatal(err)
	}
	if len(domain.Stale(bv.Versions)) == 0 {
		t.Fatalf("夹具应造出待收敛的制品：%+v", bv.Versions)
	}

	exec := &contractRefExecutor{files: contractRefFiles()}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	unit := wf.UnitInfo{ID: "fee", Name: "收费缴费", Kind: "pbc"}
	in := wf.Input{ItemID: "US-01", PBC: "fee", Title: "改需求", Type: "new", Unit: &unit}
	res, err := acts.Converge(ctx, wf.StepInput{Input: in, Step: 1, OpID: "op/c"})
	if err != nil || !res.OK {
		t.Fatalf("收敛应成功：%+v %v", res, err)
	}
	facts, err := log.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	var latest domain.Version
	for _, f := range facts {
		if f.Type != store.FactArtifactDrafted {
			continue
		}
		var v domain.Version
		if err := json.Unmarshal(f.Payload, &v); err != nil {
			t.Fatal(err)
		}
		if v.T == domain.AD {
			latest = v
		}
	}
	if latest.Structured == nil || !latest.Structured.Confirmed {
		t.Fatalf("收敛后的 AD 版本必须带上确认过的结构：%+v", latest)
	}
	if latest.Structured.ConfirmedBy != "PO" {
		t.Fatalf("确认人要原样保留：%+v", latest.Structured)
	}
}
