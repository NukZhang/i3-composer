package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestBuildStoryDAGEmptyAndBlank(t *testing.T) {
	empty := BuildStoryDAG(nil)
	if len(empty.Nodes) != 0 || len(empty.Edges) != 0 || len(empty.Waves) != 0 || empty.HasCycle {
		t.Fatalf("空输入期望空计划，实际：%+v", empty)
	}
	blank := BuildStoryDAG([]StoryNode{{ID: "   "}})
	if len(blank.Nodes) != 0 || blank.HasCycle {
		t.Fatalf("纯空白节点应被忽略，实际：%+v", blank)
	}
}

func TestBuildStoryDAGWavesNaturalOrderAndDeterminism(t *testing.T) {
	// 故意打乱输入顺序，且包含自然编号跨位（US-2 与 US-10、US-P2-01-2 与 US-P2-01-10）。
	inputA := []StoryNode{
		{ID: "US-10", Title: "第十条", DependsOn: []string{"US-2", "us-2"}},
		{ID: "US-2", Title: "第二条", DependsOn: []string{"US-1"}},
		{ID: "US-1", Title: "第一条"},
		{ID: "US-P2-01-10", Title: "二期第十条", DependsOn: []string{"US-1"}},
		{ID: "US-P2-01-2", Title: "二期第二条", DependsOn: []string{"US-1"}},
		{ID: "US-9", Title: "第九条"},
	}
	inputB := []StoryNode{
		inputA[2], inputA[5], inputA[1], inputA[4], inputA[3], inputA[0],
	}

	planA := BuildStoryDAG(inputA)
	planB := BuildStoryDAG(inputB)

	if planA.HasCycle {
		t.Fatalf("无环图不应判为成环：%v", planA.CyclePath)
	}
	wantWaves := [][]string{
		{"US-1", "US-9"},
		{"US-2", "US-P2-01-2", "US-P2-01-10"},
		{"US-10"},
	}
	if !reflect.DeepEqual(planA.Waves, wantWaves) {
		t.Fatalf("Waves 不符：\nactual=%v\nwant  =%v", planA.Waves, wantWaves)
	}

	ja, err := json.Marshal(planA)
	if err != nil {
		t.Fatalf("序列化 planA 失败：%v", err)
	}
	jb, err := json.Marshal(planB)
	if err != nil {
		t.Fatalf("序列化 planB 失败：%v", err)
	}
	if string(ja) != string(jb) {
		t.Fatalf("不同输入顺序应产出完全一致的确定性 DAG：\nA=%s\nB=%s", ja, jb)
	}
}

func TestBuildStoryDAGDiamondUnevenPaths(t *testing.T) {
	plan := BuildStoryDAG([]StoryNode{
		{ID: "US-01"},
		{ID: "US-02", DependsOn: []string{"US-01"}},
		{ID: "US-03", DependsOn: []string{"US-01", "US-02"}},
	})
	if plan.HasCycle {
		t.Fatalf("菱形依赖不应成环：%v", plan.CyclePath)
	}
	want := [][]string{{"US-01"}, {"US-02"}, {"US-03"}}
	if !reflect.DeepEqual(plan.Waves, want) {
		t.Fatalf("菱形不等长路径 Waves=%v，期望 %v", plan.Waves, want)
	}
}

func TestBuildStoryDAGCycleDetection(t *testing.T) {
	t.Run("两节点互依赖", func(t *testing.T) {
		plan := BuildStoryDAG([]StoryNode{
			{ID: "US-15", DependsOn: []string{"US-14"}},
			{ID: "US-14", DependsOn: []string{"US-15"}},
		})
		if !plan.HasCycle {
			t.Fatalf("期望检出环")
		}
		want := []string{"US-14", "US-15", "US-14"}
		if !reflect.DeepEqual(plan.CyclePath, want) {
			t.Fatalf("CyclePath=%v，期望 %v", plan.CyclePath, want)
		}
		if len(plan.Waves) != 0 {
			t.Fatalf("成环时不应输出 Waves，实际：%v", plan.Waves)
		}
	})

	t.Run("带前导路径的三节点环排除前导节点", func(t *testing.T) {
		// US-01 -> US-14 -> US-15 -> US-16 -> US-14
		plan := BuildStoryDAG([]StoryNode{
			{ID: "US-01"},
			{ID: "US-14", DependsOn: []string{"US-01", "US-16"}},
			{ID: "US-15", DependsOn: []string{"US-14"}},
			{ID: "US-16", DependsOn: []string{"US-15"}},
		})
		if !plan.HasCycle {
			t.Fatalf("期望检出三节点环")
		}
		want := []string{"US-14", "US-15", "US-16", "US-14"}
		if !reflect.DeepEqual(plan.CyclePath, want) {
			t.Fatalf("CyclePath=%v，期望精确闭环 %v", plan.CyclePath, want)
		}
	})

	t.Run("单节点自环", func(t *testing.T) {
		plan := BuildStoryDAG([]StoryNode{
			{ID: "US-07", DependsOn: []string{"US-07"}},
		})
		if !plan.HasCycle {
			t.Fatalf("期望检出自环")
		}
		want := []string{"US-07", "US-07"}
		if !reflect.DeepEqual(plan.CyclePath, want) {
			t.Fatalf("自环 CyclePath=%v，期望 %v", plan.CyclePath, want)
		}
	})
}

func TestBuildStoryDAGMissingDeps(t *testing.T) {
	plan := BuildStoryDAG([]StoryNode{
		{ID: "US-01"},
		{ID: "US-02", DependsOn: []string{"us-01", "US-99", "US-98", "US-99"}},
	})
	if plan.HasCycle {
		t.Fatalf("不应成环")
	}
	wantMissing := map[string][]string{
		"US-02": {"US-99", "US-98"},
	}
	if !reflect.DeepEqual(plan.MissingDeps, wantMissing) {
		t.Fatalf("MissingDeps=%v，期望 %v", plan.MissingDeps, wantMissing)
	}
	// 存在的依赖应生成 hard_dep 边，缺失依赖不生成悬空边。
	if len(plan.Edges) != 1 || plan.Edges[0].From != "US-01" || plan.Edges[0].To != "US-02" || plan.Edges[0].Kind != StoryEdgeHardDep {
		t.Fatalf("Edges 不符：%+v", plan.Edges)
	}
}

func TestBuildStoryDAGSoftConflictAnalysis(t *testing.T) {
	plan := BuildStoryDAG([]StoryNode{
		{ID: "US-01", Data: []string{"fee.bill.amount", "orders (读写)"}},
		{ID: "US-02", Data: []string{"FEE.BILL.STATUS", "audit_log"}},           // 与 US-01 共享 fee.bill（三段式归约）
		{ID: "US-03", Data: []string{"orders.status", "fee.order"}},             // 与 US-01 共享 orders（表与表.字段前缀）；fee.order 不与 fee.bill 冲突
		{ID: "US-04", DependsOn: []string{"US-01"}, Data: []string{"orders"}},   // 对 US-01 有直接硬依赖，不报 US-01<->US-04 soft_conflict；但与 US-03 并行且共享 orders
		{ID: "US-05", DependsOn: []string{"US-04"}, Data: []string{"fee.bill"}}, // 对 US-01 有传递硬依赖，不报 US-01<->US-05 soft_conflict；但与 US-02 并行且共享 fee.bill
		{ID: "US-06", Data: []string{"order_items", "无"}},                       // 与 orders 仅为子串非表名冲突，不应误报
	})
	if plan.HasCycle {
		t.Fatalf("不应成环")
	}

	gotPairs := map[string]string{}
	for _, sc := range plan.SoftConflicts {
		if sc.Kind != StoryEdgeSoftConflict {
			t.Fatalf("SoftConflicts 中边类型应为 soft_conflict：%+v", sc)
		}
		gotPairs[sc.From+"<->"+sc.To] = sc.Reason
	}

	// 期望命中的冲突对
	for pair, mustContain := range map[string]string{
		"US-01<->US-02": "fee.bill",
		"US-01<->US-03": "orders",
		"US-02<->US-05": "fee.bill",
		"US-03<->US-04": "orders",
	} {
		reason, ok := gotPairs[pair]
		if !ok {
			t.Fatalf("缺少期望的 soft_conflict %s，实际：%v", pair, gotPairs)
		}
		if !strings.Contains(reason, mustContain) {
			t.Fatalf("%s 原因应包含 %q，实际：%q", pair, mustContain, reason)
		}
	}

	// 期望不命中的对（已有硬依赖串行或非同名实体）
	for _, forbidden := range []string{
		"US-01<->US-04", // 直接硬依赖
		"US-01<->US-05", // 传递硬依赖
		"US-01<->US-06", // orders vs order_items
		"US-02<->US-03", // fee.bill vs fee.order
	} {
		if _, exists := gotPairs[forbidden]; exists {
			t.Fatalf("不应误报 %s 的 soft_conflict，实际：%v", forbidden, gotPairs)
		}
	}

	// Edges 中也应包含全部 hard_dep 与 soft_conflict 边。
	var hardCnt, softCnt int
	for _, e := range plan.Edges {
		switch e.Kind {
		case StoryEdgeHardDep:
			hardCnt++
		case StoryEdgeSoftConflict:
			softCnt++
		}
	}
	if hardCnt != 2 || softCnt != len(plan.SoftConflicts) {
		t.Fatalf("Edges 统计异常：hard=%d soft=%d SoftConflicts=%d", hardCnt, softCnt, len(plan.SoftConflicts))
	}
}

func TestReadyStoriesSchedulingAndSlots(t *testing.T) {
	plan := BuildStoryDAG([]StoryNode{
		{ID: "US-01", Data: []string{"orders"}},
		{ID: "US-02", Data: []string{"orders"}}, // 与 US-01 存在 soft_conflict，但不应阻塞并行
		{ID: "US-03", DependsOn: []string{"US-01"}},
		{ID: "US-04", DependsOn: []string{"US-01", "US-02"}},
		{ID: "US-05", DependsOn: []string{"US-03", "US-04"}},
	})
	if len(plan.SoftConflicts) != 1 {
		t.Fatalf("应识别 US-01 与 US-02 的 soft_conflict，实际：%+v", plan.SoftConflicts)
	}

	// 1. 初始态：maxParallel=2，US-01 与 US-02 虽然有 soft_conflict 仍可同时就绪。
	got := ReadyStories(plan, nil, nil, 2)
	if !reflect.DeepEqual(got, []string{"US-01", "US-02"}) {
		t.Fatalf("初始就绪列表=%v，期望 [US-01 US-02]", got)
	}

	// 2. 并发槽位截断：maxParallel=1 仅返回自然编号最小的 US-01。
	got = ReadyStories(plan, nil, nil, 1)
	if !reflect.DeepEqual(got, []string{"US-01"}) {
		t.Fatalf("槽位=1 时就绪列表=%v，期望 [US-01]", got)
	}

	// 3. 运行中占用槽位：US-01 运行中，maxParallel=2，剩余 1 槽位返回 US-02。
	got = ReadyStories(plan, nil, map[string]bool{"US-01": true}, 2)
	if !reflect.DeepEqual(got, []string{"US-02"}) {
		t.Fatalf("US-01 运行中时就绪列表=%v，期望 [US-02]", got)
	}

	// 4. 槽位已满：US-01、US-02 运行中，maxParallel=2 返回空。
	got = ReadyStories(plan, nil, map[string]bool{"US-01": true, "US-02": true}, 2)
	if len(got) != 0 {
		t.Fatalf("槽位已满期望空列表，实际：%v", got)
	}

	// 5. US-01 完成，US-02 尚未开始，maxParallel=1：优先波次更早的 US-02，而非 Wave 1 的 US-03。
	got = ReadyStories(plan, map[string]bool{"US-01": true}, nil, 1)
	if !reflect.DeepEqual(got, []string{"US-02"}) {
		t.Fatalf("波次优先期望 [US-02]，实际：%v", got)
	}

	// 6. US-01 完成，US-02 运行中，maxParallel=2：剩余 1 槽位放行 US-03（US-04 仍等 US-02）。
	got = ReadyStories(plan, map[string]bool{"US-01": true}, map[string]bool{"US-02": true}, 2)
	if !reflect.DeepEqual(got, []string{"US-03"}) {
		t.Fatalf("US-01 完成后期望放行 [US-03]，实际：%v", got)
	}

	// 7. US-01、US-02、US-03 完成，US-04 就绪；完成后 US-05 就绪。
	got = ReadyStories(plan, map[string]bool{"US-01": true, "US-02": true, "US-03": true}, nil, 3)
	if !reflect.DeepEqual(got, []string{"US-04"}) {
		t.Fatalf("期望 [US-04]，实际：%v", got)
	}
	got = ReadyStories(plan, map[string]bool{"US-01": true, "US-02": true, "US-03": true, "US-04": true}, nil, 3)
	if !reflect.DeepEqual(got, []string{"US-05"}) {
		t.Fatalf("期望 [US-05]，实际：%v", got)
	}

	// 8. maxParallel <= 0 返回空。
	if len(ReadyStories(plan, nil, nil, 0)) != 0 || len(ReadyStories(plan, nil, nil, -1)) != 0 {
		t.Fatalf("maxParallel<=0 应返回空列表")
	}
}

func TestReadyStoriesFailClosedOnCycleAndMissingDep(t *testing.T) {
	// 成环计划 fail-closed，即使图里存在无依赖节点也不放行。
	cyclic := BuildStoryDAG([]StoryNode{
		{ID: "US-01"},
		{ID: "US-14", DependsOn: []string{"US-15"}},
		{ID: "US-15", DependsOn: []string{"US-14"}},
	})
	if got := ReadyStories(cyclic, nil, nil, 4); len(got) != 0 {
		t.Fatalf("成环 DAG 应 fail-closed 返回空，实际：%v", got)
	}

	// 缺失前置依赖：未在 completed 显式标记前不放行；显式标记后放行。
	withMissing := BuildStoryDAG([]StoryNode{
		{ID: "US-01"},
		{ID: "US-02", DependsOn: []string{"US-99"}},
	})
	if got := ReadyStories(withMissing, nil, nil, 4); !reflect.DeepEqual(got, []string{"US-01"}) {
		t.Fatalf("缺失依赖未完成时不应放行 US-02，实际：%v", got)
	}
	if got := ReadyStories(withMissing, map[string]bool{"US-99": true}, nil, 4); !reflect.DeepEqual(got, []string{"US-01", "US-02"}) {
		t.Fatalf("外部依赖 US-99 已标记完成时应放行 US-02，实际：%v", got)
	}

	// 尊重 StoryNode 自身的 Done / Running 标记。
	withFlags := BuildStoryDAG([]StoryNode{
		{ID: "US-01", Done: true},
		{ID: "US-02", DependsOn: []string{"US-01"}, Running: true},
		{ID: "US-03", DependsOn: []string{"US-01"}},
	})
	if got := ReadyStories(withFlags, nil, nil, 2); !reflect.DeepEqual(got, []string{"US-03"}) {
		t.Fatalf("结合节点 Done/Running 标记应返回 [US-03]，实际：%v", got)
	}
	if got := ReadyStories(withFlags, nil, nil, 1); len(got) != 0 {
		t.Fatalf("US-02 已占满唯一槽位时应返回空，实际：%v", got)
	}
}
