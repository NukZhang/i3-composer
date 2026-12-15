package domain

import (
	"strings"
	"testing"
)

// 蓝图排序与环检测（Gitee #IL2RJ5）。
//
// 这一组是纯函数单测：同一组节点与依赖边必然给同一份顺序与同一组环，
// 不读时钟、不读环境。

func TestBuildBlueprintPlanOrdersDependenciesFirst(t *testing.T) {
	nodes := []BlueprintNode{
		{ID: "web", Name: "门户"},
		{ID: "fee", Name: "收费缴费"},
		{ID: "bill", Name: "账单"},
	}
	edges := []BlueprintEdge{
		{From: "web", To: "fee", Via: "GET /api/fees"},
		{From: "fee", To: "bill", Via: "fee.bill.created"},
	}
	plan := BuildBlueprintPlan(nodes, edges)
	if plan.HasCycle {
		t.Fatalf("无环的图被判成有环：%v", plan.Cycles)
	}
	want := []string{"bill", "fee", "web"}
	if strings.Join(plan.Order, ">") != strings.Join(want, ">") {
		t.Fatalf("顺序应为被调用方在前 %v，实际 %v", want, plan.Order)
	}
}

func TestBuildBlueprintPlanDetectsThreeUnitCycle(t *testing.T) {
	nodes := []BlueprintNode{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	edges := []BlueprintEdge{
		{From: "a", To: "b", Via: "x"},
		{From: "b", To: "c", Via: "y"},
		{From: "c", To: "a", Via: "z"},
	}
	plan := BuildBlueprintPlan(nodes, edges)
	if !plan.HasCycle || len(plan.Cycles) != 1 {
		t.Fatalf("三元环应被检测到且只报一条，实际 %v", plan.Cycles)
	}
	// 环链首尾是同一个节点，且从最小 ID 起读。
	if got := strings.Join(plan.Cycles[0], "→"); got != "a→b→c→a" {
		t.Fatalf("环链应为 a→b→c→a，实际 %s", got)
	}
	// 环上的单元不进顺序：先后关系本来就不存在。
	if len(plan.Order) != 0 {
		t.Fatalf("有环时环上单元不应出现在顺序里：%v", plan.Order)
	}
}

func TestBuildBlueprintPlanKeepsAcyclicPrefixWhenCycleExists(t *testing.T) {
	// 环只占 a/b/c；d 不依赖任何环上的单元，它的位置仍然确定。
	nodes := []BlueprintNode{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	edges := []BlueprintEdge{
		{From: "a", To: "b"}, {From: "b", To: "a"},
	}
	plan := BuildBlueprintPlan(nodes, edges)
	if !plan.HasCycle {
		t.Fatal("应检测到环")
	}
	if strings.Join(plan.Order, ",") != "c,d" {
		t.Fatalf("环外单元仍应给出确定顺序 c,d，实际 %v", plan.Order)
	}
}

func TestBuildBlueprintPlanIgnoresArchivedAndMissingTargets(t *testing.T) {
	nodes := []BlueprintNode{
		{ID: "web"}, {ID: "old", Archived: true},
	}
	edges := []BlueprintEdge{
		{From: "web", To: "old"},
		{From: "web", To: "ghost"}, // 登记里没有
	}
	plan := BuildBlueprintPlan(nodes, edges)
	if len(plan.Missing) != 1 || plan.Missing[0] != "web->ghost" {
		t.Fatalf("指向未登记单元的边要如实记为缺失，实际 %v", plan.Missing)
	}
	if strings.Join(plan.Order, ",") != "web" {
		t.Fatalf("归档单元不参与排序，实际 %v", plan.Order)
	}
	if plan.HasCycle {
		t.Fatal("归档或有缺失目标的边不应被判成环")
	}
}

func TestPlanBlueprintReleaseBlocksDependencyNotOnline(t *testing.T) {
	nodes := []BlueprintNode{
		{ID: "web", Name: "门户"},
		{ID: "fee", Name: "收费缴费"}, // 没上线
	}
	edges := []BlueprintEdge{{From: "web", To: "fee", Via: "GET /api/fees"}}
	out := PlanBlueprintRelease(nodes, edges, []string{"web"})
	if !out.Known {
		t.Fatal("登记过依赖时应判得了")
	}
	if len(out.Blockers) != 1 {
		t.Fatalf("依赖未上线应阻止，实际 %v", out.Blockers)
	}
	text := out.Blockers[0].Text
	for _, want := range []string{"门户", "收费缴费", "GET /api/fees", "还没上线"} {
		if !strings.Contains(text, want) {
			t.Fatalf("阻断说明应包含 %q：%s", want, text)
		}
	}
}

func TestPlanBlueprintReleaseAllowsOnlineDependencyAndSameBatch(t *testing.T) {
	// 依赖已上线：不拦。
	online := PlanBlueprintRelease(
		[]BlueprintNode{{ID: "web"}, {ID: "fee", Online: true}},
		[]BlueprintEdge{{From: "web", To: "fee"}}, []string{"web"})
	if len(online.Blockers) != 0 {
		t.Fatalf("依赖已上线不应阻断：%v", online.Blockers)
	}
	// 同一批里一起发：被依赖方按顺序排在前面，不拦。
	same := PlanBlueprintRelease(
		[]BlueprintNode{{ID: "web"}, {ID: "fee"}},
		[]BlueprintEdge{{From: "web", To: "fee"}}, []string{"web", "fee"})
	if len(same.Blockers) != 0 {
		t.Fatalf("同批一起发不应阻断：%v", same.Blockers)
	}
	if strings.Join(same.Order, ">") != "fee>web" {
		t.Fatalf("同批顺序应为 fee>web，实际 %v", same.Order)
	}
}

func TestPlanBlueprintReleaseDebugCycleBlocks(t *testing.T) {
	nodes := []BlueprintNode{{ID: "a"}, {ID: "b"}}
	edges := []BlueprintEdge{{From: "a", To: "b"}, {From: "b", To: "a"}}
	out := PlanBlueprintRelease(nodes, edges, []string{"a"})
	if len(out.Blockers) == 0 {
		t.Fatal("依赖闭包里有环必须阻断")
	}
	if !strings.Contains(out.Blockers[0].Text, "a → b → a") {
		t.Fatalf("阻断说明应点名环上的单元链：%s", out.Blockers[0].Text)
	}
	// 环与这一批无关时不替这一批作证。
	far := PlanBlueprintRelease(
		[]BlueprintNode{{ID: "a"}, {ID: "b"}, {ID: "c"}},
		[]BlueprintEdge{{From: "a", To: "b"}, {From: "b", To: "a"}},
		[]string{"c"})
	if len(far.Blockers) != 0 {
		t.Fatalf("无关的环不应阻断这一批：%v", far.Blockers)
	}
}

func TestPlanBlueprintReleaseUnknownWhenNothingRegistered(t *testing.T) {
	out := PlanBlueprintRelease([]BlueprintNode{{ID: "a"}, {ID: "b"}}, nil, []string{"a", "b"})
	if out.Known {
		t.Fatal("一条依赖都没登记时应判不了")
	}
	if len(out.Blockers) != 0 {
		t.Fatalf("缺证据不是违规，不应阻断：%v", out.Blockers)
	}
	if len(out.Notes) == 0 || !strings.Contains(out.Notes[0], "判不了") {
		t.Fatalf("应如实说顺序判不了，实际 %v", out.Notes)
	}
}

func TestPlanBlueprintReleaseBlocksArchivedDependency(t *testing.T) {
	out := PlanBlueprintRelease(
		[]BlueprintNode{{ID: "web"}, {ID: "old", Archived: true}},
		[]BlueprintEdge{{From: "web", To: "old", Via: "x.y"}}, []string{"web"})
	if len(out.Blockers) != 1 || !strings.Contains(out.Blockers[0].Text, "已归档") {
		t.Fatalf("依赖归档单元应阻断并说明归档，实际 %v", out.Blockers)
	}
}
