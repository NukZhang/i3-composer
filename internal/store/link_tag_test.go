package store

import (
	"encoding/json"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func mustFact(t *testing.T, seq int, typ, actor, at string, payload any) Fact {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload for %s: %v", typ, err)
	}
	return Fact{
		Seq:     seq,
		At:      at,
		Type:    typ,
		Actor:   actor,
		Payload: raw,
	}
}

func TestLinkItemTagSetsDoneStatus(t *testing.T) {
	stepsTodo := StepPlan("test")
	stepsDoing := StepPlan("test")
	facts := []Fact{
		mustFact(t, 1, FactItemCreated, "BA", "2026-04-10T10:00:00Z", ItemCreated{
			Item: Item{
				ID: "US-10", Title: "已关联提交但 st 仍为 todo", Kind: "Story",
				PBC: "fee", St: "todo", Run: "idea", Version: "1.0.3", Steps: stepsTodo,
			},
		}),
		mustFact(t, 2, FactItemCreated, "BA", "2026-04-10T10:01:00Z", ItemCreated{
			Item: Item{
				ID: "US-11", Title: "已关联提交且 st 为 doing", Kind: "Story",
				PBC: "fee", St: "doing", Run: "running", Version: "1.0.3", Steps: stepsDoing,
			},
		}),
		mustFact(t, 3, FactItemCreated, "BA", "2026-04-10T10:02:00Z", ItemCreated{
			Item: Item{
				ID: "US-12", Title: "未关联该提交的工作项", Kind: "Story",
				PBC: "fee", St: "todo", Run: "idea", Version: "1.0.2",
			},
		}),
		mustFact(t, 4, FactCommitCreated, "DA", "2026-04-10T10:05:00Z", domain.Commit{
			No: "1.0.3",
		}),
		mustFact(t, 5, FactTagCreated, "SA", "2026-04-10T10:10:00Z", map[string]any{
			"commit": "1.0.3", "tag": "v1.0.3",
		}),
	}

	v, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}

	for _, id := range []string{"US-10", "US-11"} {
		it := v.Items[id]
		if it == nil {
			t.Fatalf("missing item %s", id)
		}
		if it.Run != "tagged" || it.St != "done" || it.Tag != "v1.0.3" {
			t.Fatalf("%s 期望 run=tagged st=done tag=v1.0.3，实际 run=%q st=%q tag=%q", id, it.Run, it.St, it.Tag)
		}
		last := it.Steps[len(it.Steps)-1]
		if last.K != "tag" || last.St != "done" || last.At != "2026-04-10T10:10:00Z" {
			t.Fatalf("%s 最后一步 tag 状态未同步更新：%+v", id, last)
		}
	}

	other := v.Items["US-12"]
	if other == nil || other.Run != "idea" || other.St != "todo" || other.Tag != "" {
		t.Fatalf("无关工作项 US-12 不应被改写：%+v", other)
	}
}

func TestLinkItemTagSetsDoneWhenTagPrecedesItemVerified(t *testing.T) {
	facts := []Fact{
		mustFact(t, 1, FactItemCreated, "BA", "2026-04-10T11:00:00Z", ItemCreated{
			Item: Item{
				ID: "US-20", Title: "先打 tag 后收口 verified", Kind: "Story",
				PBC: "fee", St: "doing", Run: "running", Steps: StepPlan("test"),
			},
		}),
		mustFact(t, 2, FactCommitCreated, "DA", "2026-04-10T11:05:00Z", domain.Commit{
			No: "1.0.4",
		}),
		mustFact(t, 3, FactTagCreated, "SA", "2026-04-10T11:06:00Z", map[string]any{
			"commit": "1.0.4", "tag": "v1.0.4",
		}),
		mustFact(t, 4, FactItemVerified, "DA", "2026-04-10T11:08:00Z", map[string]any{
			"id": "US-20", "version": "1.0.4",
		}),
	}

	v, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}

	it := v.Items["US-20"]
	if it == nil {
		t.Fatal("missing US-20")
	}
	if it.Run != "tagged" || it.St != "done" || it.Tag != "v1.0.4" {
		t.Fatalf("US-20 期望 run=tagged st=done tag=v1.0.4，实际 run=%q st=%q tag=%q", it.Run, it.St, it.Tag)
	}
}
