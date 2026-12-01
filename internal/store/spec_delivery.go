package store

import (
	"encoding/json"
	"fmt"
	"maps"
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
	BaseCommit   string                 `json:"baseCommit,omitempty"`
	CodeChange   *domain.CodeChange     `json:"codeChange,omitempty"`
	Coding       *domain.CodingRun      `json:"coding,omitempty"`
}

func (v *View) SpecBase(commit string) (domain.SpecDelivery, bool) {
	if state, ok := v.specBases[commit]; ok {
		return state, state.Spec.Entity != ""
	}
	// 普通文档交付有时重接版本引用。内容保持一致时，当前 HEAD 仍可接续原规格。
	var current *domain.Commit
	for i := range v.Commits {
		candidate := &v.Commits[i]
		if current == nil {
			if candidate.No == commit {
				current = candidate
			}
			continue
		}
		if state, ok := v.specBases[candidate.No]; ok && state.Spec.Entity != "" {
			code, _ := domain.Find(v.Versions, domain.Code, current.Tree[domain.Code])
			olderCode, _ := domain.Find(v.Versions, domain.Code, candidate.Tree[domain.Code])
			at, _ := domain.Find(v.Versions, domain.AT, current.Tree[domain.AT])
			olderAT, _ := domain.Find(v.Versions, domain.AT, candidate.Tree[domain.AT])
			if len(code.Files) > 0 && maps.Equal(code.Files, olderCode.Files) && at.V != "" && olderAT.V != "" && at.MD == olderAT.MD {
				return state, true
			}
			return domain.SpecDelivery{}, false
		}
	}
	return domain.SpecDelivery{}, false
}

// SpecDescendsFrom 沿批准过的规格基线向后查。内容相同的普通文档提交可接续同一条链。
func (v *View) SpecDescendsFrom(commit, earlier string) bool {
	if earlier == "" || commit == earlier {
		return false
	}
	seen := make(map[string]bool)
	for commit != "" && !seen[commit] {
		seen[commit] = true
		link, direct := v.SpecCommits[commit]
		if direct {
			commit = link.BaseCommit
		} else if state, ok := v.SpecBase(commit); ok {
			commit = state.Commit
		} else {
			return false
		}
		if commit == earlier {
			return true
		}
	}
	return false
}

// CodeBaseline 从 HEAD 与最新草稿分别读取版本。提交有明确选择后才允许推进它们。
func (v *View) CodeBaseline() (commit, code, draft string) {
	if len(v.Commits) != 0 {
		commit = v.Commits[0].No
		code = v.Commits[0].Tree[domain.Code]
	}
	if current, ok := domain.LatestVersion(v.Versions, domain.Code); ok && current.St == domain.StDraft {
		draft = current.V
	}
	return
}

func (v *View) CodeBaseMatches(state domain.SpecDelivery) bool {
	commit, code, draft := v.CodeBaseline()
	return state.BaseCommit == commit && state.CodeChange != nil &&
		state.CodeChange.Code == code && state.CodeChange.Draft == draft
}

func (v *View) RepairFailureCurrent(item *Item) bool {
	if item.Repair == nil || item.Repair.DecisionSeq == 0 {
		return false
	}
	decision := v.checkDecisions[item.Repair.Check]
	if decision.seq != item.Repair.DecisionSeq || decision.lastFailure != item.Repair.DecisionSeq {
		return false
	}
	for _, check := range v.Checks {
		if check.ID == item.Repair.Check {
			return check.ST != domain.CheckPass
		}
	}
	return false
}

func (v *View) HasUnconfirmedRepairDraft() bool {
	_, code, draft := v.CodeBaseline()
	working, ok := domain.Find(v.Versions, domain.Code, draft)
	if !ok || working.Source != domain.SourceManual {
		return false
	}
	head, _ := domain.Find(v.Versions, domain.Code, code)
	if maps.Equal(head.Files, working.Files) {
		return false
	}
	for _, item := range v.Items {
		if item.Repair != nil && item.Repair.PatchRequired && v.RepairFailureCurrent(item) &&
			(item.SpecDelivery == nil || item.SpecDelivery.Stage != domain.SpecVerified) {
			return true
		}
	}
	return false
}

func (v *View) HasOtherDrafts() bool {
	for _, draft := range domain.Drafts(v.Versions) {
		if draft.T != domain.Code {
			return true
		}
	}
	return false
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

// RequiresIsolatedGo 固定已由 DSH 接管的源码执行边界。后续手工补丁和文档提交仍可能包含模型写出的代码。
func (v *View) RequiresIsolatedGo() bool {
	for _, commit := range v.Commits {
		if commit.Isolated {
			return true
		}
	}
	for _, code := range v.Versions[domain.Code] {
		if code.Source == domain.SourceDSHGenerated {
			return true
		}
	}
	return false
}
