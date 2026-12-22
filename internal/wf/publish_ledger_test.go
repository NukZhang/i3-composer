package wf

import (
	"context"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

type capturePublisher struct {
	topics   []string
	payloads []map[string]any
}

func (c *capturePublisher) Publish(_ context.Context, topic string, data any) error {
	c.topics = append(c.topics, topic)
	if m, ok := data.(map[string]any); ok {
		c.payloads = append(c.payloads, m)
	}
	return nil
}

func TestActivitiesPublishStampsLedgerPrefix(t *testing.T) {
	pub := &capturePublisher{}
	dc := dapr.New("http://127.0.0.1:1")
	acts := &Activities{D: Deps{
		Log: store.New(dc, "mem", "default/"),
		LogFor: func(prefix string) *store.Store {
			return store.New(dc, "mem", prefix)
		},
		Pub: pub,
	}}

	acts.publish(t.Context(), Input{PBC: "fee", Ledger: "inst-b/"}, TopicItemChanged, map[string]any{
		"pbc": "fee", "kind": "step",
	})
	acts.publish(t.Context(), Input{PBC: "fee", Ledger: ""}, TopicTagCreated, map[string]any{
		"pbc": "fee", "tag": "v1.0.0",
	})

	if len(pub.payloads) != 2 {
		t.Fatalf("应发布 2 条事件，实际 %d", len(pub.payloads))
	}
	if pub.payloads[0]["ledger"] != "inst-b/" {
		t.Fatalf("隔离工作项发出的事件应带 ledger=inst-b/，实际 %v", pub.payloads[0]["ledger"])
	}
	if v, ok := pub.payloads[1]["ledger"]; !ok || v != "" {
		t.Fatalf("根账本工作项发出的事件应显式带 ledger=\"\"，实际 ok=%v val=%v", ok, v)
	}
}
