package store

import (
	"encoding/json"
	"reflect"
	"testing"
)

// item.source 只改出处，不能动交付历史（FR-009）。
//
// 这是这套投影里最容易写错的一处：用整条 Item 覆盖看起来更「简单」，
// 但那样关一条 issue 就等于把已经跑过的交付、打过的 tag 一起抹掉。
func TestItemSourceDoesNotEraseDeliveryHistory(t *testing.T) {
	created, _ := json.Marshal(map[string]any{
		"id": "US-05", "t": "重复提交不重复入账", "kind": "Story", "pbc": "fee",
		"type": "feature", "env": "test", "owner": "DA", "run": "published",
		"version": "1.0.7", "tag": "v3.4.1", "url": "https://example.com/pbc/fee",
		"source": map[string]any{
			"kind": "issue", "provider": "gitlab", "repo": "group/proj", "number": "12",
			"title": "重复提交不重复入账", "url": "https://gitlab.example.com/group/proj/-/issues/12",
			"revision": "2026-12-06T10:00:00Z", "state": "open",
			"type": "feature", "typeFrom": "label", "readAt": "2026-12-07 10:00",
		},
	})
	closed, _ := json.Marshal(map[string]any{
		"id": "US-05",
		"source": map[string]any{
			"kind": "issue", "state": "closed", "revision": "2026-12-07T09:00:00Z", "readAt": "2026-12-07 11:00",
		},
	})

	v, err := Project("fee", []Fact{
		{Seq: 1, Type: FactItemCreated, Payload: created},
		{Seq: 2, Type: FactItemSource, Payload: closed},
	})
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items["US-05"]
	if it == nil {
		t.Fatal("item missing")
	}
	if it.Run != "published" || it.Tag != "v3.4.1" || it.Version != "1.0.7" || it.URL == "" {
		t.Fatalf("delivery history erased by item.source: %+v", it)
	}
	if it.Source == nil || it.Source.State != "closed" {
		t.Fatalf("source state not updated: %+v", it.Source)
	}
	// 这次同步只带了状态与 revision，编号、链接、类型不能因为没带就丢掉。
	if it.Source.Number != "12" || it.Source.URL == "" || it.Source.Provider != "gitlab" ||
		it.Source.Type != "feature" || it.Source.Repo != "group/proj" {
		t.Fatalf("partial update dropped earlier fields: %+v", it.Source)
	}
	if it.Source.ReadAt != "2026-12-07 11:00" {
		t.Fatalf("read time should follow the latest sync: %+v", it.Source)
	}
}

// 老账本没有 source 字段：保持 nil，页面显示「i3 内创建」，不是数据损坏。
func TestItemWithoutSourceStaysNil(t *testing.T) {
	created, _ := json.Marshal(map[string]any{
		"id": "US-06", "t": "手工提的需求", "kind": "Story", "pbc": "fee", "type": "feature", "env": "test",
	})
	v, err := Project("fee", []Fact{{Seq: 1, Type: FactItemCreated, Payload: created}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Items["US-06"].Source != nil {
		t.Fatalf("missing source must stay nil: %+v", v.Items["US-06"].Source)
	}
}

// 工作项还不存在时落 item.source：不凭空造一条。
func TestItemSourceDoesNotCreateItem(t *testing.T) {
	fact, _ := json.Marshal(map[string]any{
		"id": "US-99", "source": map[string]any{"kind": "issue", "number": "9", "state": "open"},
	})
	v, err := Project("fee", []Fact{{Seq: 1, Type: FactItemSource, Payload: fact}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Items["US-99"]; ok {
		t.Fatal("item.source must not create an item")
	}
}

func TestItemSourceReplaysBodyReason(t *testing.T) {
	missing, present := "正文缺失", ""
	tests := []struct {
		factType string
		payload  string
		want     *string
	}{
		{FactItemCreated, `{"id":"US-01","source":{"kind":"issue","number":"12","revision":"r1"}}`, nil},
		{FactItemSource, `{"id":"US-01","source":{"reason":"正文缺失"}}`, &missing},
		{FactItemSource, `{"id":"US-01","source":{"state":"closed"}}`, &missing},
		{FactItemSource, `{"id":"US-01","source":{"reason":""}}`, &present},
	}
	var facts []Fact
	for _, step := range tests {
		facts = append(facts, Fact{Seq: len(facts) + 1, Type: step.factType, Payload: json.RawMessage(step.payload)})
		v, err := Project("fee", facts)
		if err != nil {
			t.Fatal(err)
		}
		source := v.Items["US-01"].Source
		if !reflect.DeepEqual(source.Reason, step.want) || source.Number != "12" || source.Revision != "r1" {
			t.Fatalf("正文状态重放失败，fact=%s source=%+v", step.payload, source)
		}
	}
}
