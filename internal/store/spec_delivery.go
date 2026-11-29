package store

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// SpecDeliveryFact 保留每次有效决定和当时可回读的规格版本。
type SpecDeliveryFact struct {
	ID     string              `json:"id"`
	Action string              `json:"action"`
	State  domain.SpecDelivery `json:"state"`
}

// SpecCommit 把提交永久关联到审批轮次，新一轮不能改变历史提交的归属。
type SpecCommit struct {
	ItemID       string                 `json:"itemId"`
	Round        int                    `json:"round"`
	Revision     int                    `json:"revision"`
	Architecture string                 `json:"architecture,omitempty"`
	Structure    *domain.StructureCheck `json:"structure,omitempty"`
}

func (v *View) StructureGate(commit string) domain.Gate {
	gate := domain.Gate{Key: "structure", Label: "结构约定"}
	link := v.SpecCommits[commit]
	switch {
	case commit == "":
		gate.OK, gate.Unknown, gate.Detail = true, true, "尚无提交，结构约定判不了"
	case link.Architecture == "":
		gate.OK, gate.Unknown, gate.Detail = true, true, "此提交没有新版 Go 结构检查证据，判不了"
	case link.Architecture != domain.GoLayeredV1 || link.Structure == nil:
		gate.Unknown, gate.Detail = true, "缺少 "+link.Architecture+" 结构检查证据，判不了"
	case len(link.Structure.Failures) > 0:
		gate.Detail = strings.Join(link.Structure.Failures, "；")
	default:
		gate.OK, gate.Detail = true, link.Architecture+" 通过，入口、领域、HTTP 与文件存储分层"
	}
	return gate
}

func (v *View) SpecTagBlock(commit string) string {
	link, ok := v.SpecCommits[commit]
	if !ok {
		return ""
	}
	it := v.Items[link.ItemID]
	if it == nil || it.SpecDelivery == nil || it.SpecDelivery.Round != link.Round ||
		it.SpecDelivery.Stage != domain.SpecVerified || it.SpecDelivery.Commit != commit {
		return "该规格交付轮次尚未完成或已经重开"
	}
	return ""
}

func SpecDeliveryHistory(facts []Fact, itemID string) ([]domain.SpecDelivery, error) {
	var out []domain.SpecDelivery
	for i := len(facts) - 1; i >= 0; i-- {
		f := facts[i]
		if f.Type != FactSpecDelivery {
			continue
		}
		var p SpecDeliveryFact
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return nil, fmt.Errorf("解码规格事实 #%d：%w", f.Seq, err)
		}
		if p.ID == itemID {
			out = append(out, p.State)
		}
	}
	return out, nil
}
