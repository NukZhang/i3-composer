package store

import (
	"encoding/json"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestSpecDeliveryReplayProtectsPreviousCommit(t *testing.T) {
	fact := func(seq int, typ string, payload any) Fact {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return Fact{Seq: seq, Type: typ, Payload: raw}
	}
	facts := []Fact{
		fact(1, FactItemCreated, Item{ID: "US-01"}),
		fact(2, FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}, Spec: &SpecCommit{ItemID: "US-01", Round: 1}}),
		fact(3, FactSpecDelivery, SpecDeliveryFact{ID: "US-01", State: domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecVerified, Commit: "1.0.1"}}),
		fact(4, FactSpecDelivery, SpecDeliveryFact{ID: "US-01", Action: "reopen", State: domain.SpecDelivery{Round: 2, Revision: 3, Stage: domain.SpecDraft}}),
	}
	before, err := ProjectAsOf("visitor", facts, 3)
	if err != nil || before.SpecTagBlock("1.0.1") != "" {
		t.Fatalf("首轮应可验收：%v %+v", err, before)
	}
	after, err := Project("visitor", facts)
	if err != nil || after.SpecTagBlock("1.0.1") == "" || after.Items["US-01"].Run != "idea" {
		t.Fatalf("开启新轮应阻断旧提交：%v %+v", err, after)
	}
	history, err := SpecDeliveryHistory(facts, "US-01")
	if err != nil || len(history) != 2 || history[0].Round != 2 || history[1].Commit != "1.0.1" {
		t.Fatalf("历史版本应可回读：%v %+v", err, history)
	}
}
