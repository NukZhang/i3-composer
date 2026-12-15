package store

import (
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 蓝图事实的重放（Gitee #IL2RJ5）。
//
// 两条硬约束在这里验：
//   - 依赖边是「全量快照」，后一条盖住前一条：删掉的边不会在重放里复活；
//   - 投影是纯函数：同一组事实重放两次结果一致，坏事实不参与判定。

func TestProjectBlueprintEdgeSnapshotIsFullReplacement(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactUnitCreated, map[string]any{"id": "a", "name": "A", "kind": "pbc", "proj": "p1"}),
		factOf(t, 2, FactUnitCreated, map[string]any{"id": "b", "name": "B", "kind": "pbc", "proj": "p1"}),
		factOf(t, 3, FactBlueprintEdge, BlueprintEdgeSet{Proj: "p1", Edges: []BlueprintEdgeFact{
			{From: "a", To: "b", Via: "GET /api/b"},
		}, By: "PA", At: "12-15 10:00"}),
	}
	view, err := ProjectBlueprint(facts, "p1")
	if err != nil {
		t.Fatalf("重放失败：%v", err)
	}
	want := []BlueprintEdgeFact{{From: "a", To: "b", Via: "GET /api/b", Proj: "p1", By: "PA", At: "12-15 10:00", Seq: 3}}
	if !reflect.DeepEqual(view.Edges, want) {
		t.Fatalf("第一次登记的边不符：%+v", view.Edges)
	}
	if view.EdgeSet == nil || view.EdgeSet.Seq != 3 {
		t.Fatalf("应记下最后一次登记本身：%+v", view.EdgeSet)
	}

	// 第二次登记把 b→a 换成 b→c：a→b 被整份替换掉，不能残留。
	facts = append(facts, factOf(t, 4, FactUnitCreated, map[string]any{"id": "c", "name": "C", "kind": "pbc", "proj": "p1"}))
	facts = append(facts, factOf(t, 5, FactBlueprintEdge, BlueprintEdgeSet{Proj: "p1", Edges: []BlueprintEdgeFact{
		{From: "b", To: "c", Via: "b.c"},
	}, By: "SA", At: "12-15 11:00"}))
	view, err = ProjectBlueprint(facts, "p1")
	if err != nil {
		t.Fatalf("重放失败：%v", err)
	}
	if len(view.Edges) != 1 || view.Edges[0].From != "b" || view.Edges[0].To != "c" {
		t.Fatalf("后一次登记应整份替换前一份，实际 %+v", view.Edges)
	}

	// 同一组事实重放两次必须一致：投影是纯函数。
	again, err := ProjectBlueprint(facts, "p1")
	if err != nil {
		t.Fatalf("二次重放失败：%v", err)
	}
	if !reflect.DeepEqual(view.Edges, again.Edges) || !reflect.DeepEqual(view.EdgeSet, again.EdgeSet) {
		t.Fatalf("重放两次结果不一致：%+v vs %+v", view, again)
	}
}

func TestProjectBlueprintIsolatesProjectsAndEmptySnapshots(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactBlueprintEdge, BlueprintEdgeSet{Proj: "p1", Edges: []BlueprintEdgeFact{{From: "a", To: "b"}}}),
		factOf(t, 2, FactBlueprintEdge, BlueprintEdgeSet{Proj: "p2", Edges: []BlueprintEdgeFact{{From: "c", To: "d"}}}),
	}
	for _, proj := range []string{"p1", "p2"} {
		view, err := ProjectBlueprint(facts, proj)
		if err != nil {
			t.Fatalf("%s 重放失败：%v", proj, err)
		}
		if len(view.Edges) != 1 {
			t.Fatalf("%s 应只看到自己项目的一条边，实际 %+v", proj, view.Edges)
		}
	}
	// 空端点的条目在归一化时被丢掉：登记内容写错了，不是账本损坏。
	facts = append(facts, factOf(t, 3, FactBlueprintEdge, BlueprintEdgeSet{Proj: "p1", Edges: []BlueprintEdgeFact{{From: "a", To: ""}}}))
	view, err := ProjectBlueprint(facts, "p1")
	if err != nil {
		t.Fatalf("重放失败：%v", err)
	}
	if view.EdgeSet == nil || view.EdgeSet.Seq != 3 || len(view.EdgeSet.Edges) != 0 {
		t.Fatalf("最后一条登记是空图，应如实读成空：%+v", view.EdgeSet)
	}
	// p2 不受 p1 那次空登记影响。
	other, err := ProjectBlueprint(facts, "p2")
	if err != nil {
		t.Fatalf("重放失败：%v", err)
	}
	if len(other.Edges) != 1 || other.Edges[0].From != "c" {
		t.Fatalf("别的项目空登记不该影响本项目：%+v", other.Edges)
	}
}

// 载荷解不开是账本损坏：投影必须报错，不能悄悄当成空图——
// 那会让「蓝图里有环、有依赖」悄悄消失，发布照样放行。
func TestProjectBlueprintRejectsCorruptPayload(t *testing.T) {
	facts := []Fact{{Seq: 1, Type: FactBlueprintEdge, Payload: []byte("not-json")}}
	if _, err := ProjectBlueprint(facts, "p1"); err == nil {
		t.Fatal("载荷损坏应报错")
	}
}

func TestProjectBlueprintUnitMetaKeepsLastRegistration(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactBlueprintUnitMeta, BlueprintMetaFact{
			Unit: "fee", Proj: "p1",
			APIs: []domain.BlueprintAPI{{Name: "列表", Method: "GET", Path: "/api/fees", Source: domain.SourceManualRegister, Confirmed: true}},
		}),
		factOf(t, 2, FactBlueprintUnitMeta, BlueprintMetaFact{Unit: "fee", Proj: "p1"}),
		factOf(t, 3, FactBlueprintUnitMeta, BlueprintMetaFact{Unit: "qa", Proj: "p2"}),
	}
	view, err := ProjectBlueprint(facts, "p1")
	if err != nil {
		t.Fatalf("重放失败：%v", err)
	}
	meta, ok := view.BlueprintUnitMeta("fee")
	if !ok {
		t.Fatal("应读到 fee 的登记")
	}
	// 后一条是空表登记：它是人的明确结论，覆盖前面那条，不被当成「没登记过」。
	if len(meta.APIs) != 0 || len(meta.Events) != 0 {
		t.Fatalf("最后一次登记是空表，应读成空：%+v", meta)
	}
	if _, ok := view.BlueprintUnitMeta("qa"); ok {
		t.Fatal("别的项目的登记不该混进来")
	}
	// 别名账本常量与单元登记同一条线：蓝图事实必须落在 units 账本上。
	if blueprintLedger != UnitsLog {
		t.Fatalf("蓝图事实应与单元登记同一条账本，实际 %q", blueprintLedger)
	}
}
