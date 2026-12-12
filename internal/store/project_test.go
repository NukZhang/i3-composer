package store

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestProjectItemDependsOnCreateUpdateAndNormalize(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactPBCCreated, map[string]any{"name": "费用中心"}),
		factOf(t, 2, FactItemCreated, ItemCreated{
			Item: Item{
				ID:        "US-02",
				Title:     "账单核销",
				Kind:      "Story",
				St:        "todo",
				Run:       "idea",
				DependsOn: []string{" US-01 ", "us-01", "US-02", "us-02", "", "  ", "US-03", "US-01"},
			},
		}),
		// 未带 dependsOn 的增量更新不应清空既有依赖。
		factOf(t, 3, FactItemUpdated, ItemUpdated{
			ID:    "US-02",
			Title: "账单核销与对账",
		}),
	}

	v, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project 失败：%v", err)
	}
	it := v.Items["US-02"]
	if it == nil {
		t.Fatalf("未找到 US-02")
	}
	want := []string{"US-01", "US-03"}
	if !reflect.DeepEqual(it.DependsOn, want) {
		t.Fatalf("创建与保活后 DependsOn=%v，期望 %v", it.DependsOn, want)
	}
	if it.Title != "账单核销与对账" {
		t.Fatalf("标题更新未生效：%q", it.Title)
	}

	// 未开始项允许通过 FactItemUpdated 更新依赖并同样执行规范化。
	facts = append(facts, factOf(t, 4, FactItemUpdated, ItemUpdated{
		ID:        "US-02",
		DependsOn: []string{" US-04 ", "US-02", "US-01", "us-04"},
	}))
	v, err = Project("fee", facts)
	if err != nil {
		t.Fatalf("更新后 Project 失败：%v", err)
	}
	if got := v.Items["US-02"].DependsOn; !reflect.DeepEqual(got, []string{"US-04", "US-01"}) {
		t.Fatalf("更新后 DependsOn=%v，期望 [US-04 US-01]", got)
	}

	// ClearDependsOn 显式清空依赖。
	facts = append(facts, factOf(t, 5, FactItemUpdated, ItemUpdated{
		ID:             "US-02",
		ClearDependsOn: true,
	}))
	v, err = Project("fee", facts)
	if err != nil {
		t.Fatalf("清空后 Project 失败：%v", err)
	}
	if v.Items["US-02"].DependsOn != nil {
		t.Fatalf("ClearDependsOn 后期望 nil，实际：%v", v.Items["US-02"].DependsOn)
	}
}

func TestProjectItemDependsOnImmutableAfterStart(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactItemCreated, Item{
			ID:        "US-05",
			Title:     "发起审批",
			Kind:      "Story",
			St:        "todo",
			Run:       "idea",
			DependsOn: []string{"US-01"},
		}),
		factOf(t, 2, FactItemRunStarted, map[string]any{"id": "US-05"}),
		factOf(t, 3, FactItemUpdated, ItemUpdated{
			ID:        "US-05",
			DependsOn: []string{"US-09"},
		}),
		factOf(t, 4, FactItemUpdated, ItemUpdated{
			ID:             "US-05",
			ClearDependsOn: true,
		}),
	}

	v, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project 失败：%v", err)
	}
	if got := v.Items["US-05"].DependsOn; !reflect.DeepEqual(got, []string{"US-01"}) {
		t.Fatalf("已开始工作项的 DependsOn 不应被覆盖，实际：%v", got)
	}
}

func TestProjectItemDependsOnLegacyLedgerCompatibility(t *testing.T) {
	// 模拟老账本原始 JSON（无 dependsOn / clearDependsOn 字段）。
	rawCreate := json.RawMessage(`{"id":"US-01","t":"历史需求","pt":3,"st":"todo","owner":"x-fe","kind":"Story","pbc":"fee","type":"feature","mode":"fast","env":"test","run":"idea"}`)
	rawUpdate := json.RawMessage(`{"id":"US-01","t":"历史需求修订"}`)

	v, err := Project("fee", []Fact{
		{Seq: 1, Type: FactItemCreated, Payload: rawCreate},
		{Seq: 2, Type: FactItemUpdated, Payload: rawUpdate},
	})
	if err != nil {
		t.Fatalf("老账本回放失败：%v", err)
	}
	it := v.Items["US-01"]
	if it == nil || it.Title != "历史需求修订" {
		t.Fatalf("老账本工作项投影异常：%+v", it)
	}
	if it.DependsOn != nil {
		t.Fatalf("老账本无 dependsOn 时应为 nil，实际：%v", it.DependsOn)
	}
	data, err := json.Marshal(it)
	if err != nil {
		t.Fatalf("序列化 Item 失败：%v", err)
	}
	if strings.Contains(string(data), "dependsOn") {
		t.Fatalf("空 dependsOn 应被 omitempty 省略，实际 JSON：%s", data)
	}
}
