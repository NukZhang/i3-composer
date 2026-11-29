package wf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

var ErrOrdinaryStartConflict = errors.New("普通交付发起冲突")

// RecordOrdinaryStart 由 BFF 和首个 activity 共用。两边写同一个幂等键，
// 与试点首次启用竞争同一个单元账本 head。只有成功落账才允许生成制品。
func RecordOrdinaryStart(ctx context.Context, log *store.Store, v *store.View, in Input) (bool, error) {
	start := in.OrdinaryStart
	if start == nil || start.OpID == "" || start.By == "" || v == nil || in.PBC != v.PBC || log.Prefix() != in.Ledger {
		return false, fmt.Errorf("%w：缺少有效的发起凭据或账本作用域已变化", ErrOrdinaryStartConflict)
	}
	it := v.Items[in.ItemID]
	if it == nil || it.PBC != in.PBC || it.Kind != "Story" || it.Run == "published" || v.RepairCheckPassed(it) {
		return false, fmt.Errorf("%w：工作项已不可发起", ErrOrdinaryStartConflict)
	}
	if err := CheckOrdinarySpecRun(v, it); err != nil {
		return false, err
	}

	if v.Seq != start.AfterSeq {
		return verifyOrdinaryStart(ctx, log, in)
	}
	if it.Run == "running" || it.Run == "waiting" {
		return false, fmt.Errorf("%w：工作项已有在途实例", ErrOrdinaryStartConflict)
	}
	_, err := log.AppendOp(ctx, in.PBC, start.OpID, store.FactItemRunStarted, start.By,
		map[string]string{"id": in.ItemID}, store.AppendCondition{
			AfterSeq: start.AfterSeq,
			Before: []store.PendingFact{{
				Type:    store.FactItemAdmitted,
				Payload: map[string]any{"id": in.ItemID, "waivers": start.Waivers, "by": start.By},
			}},
		})
	if errors.Is(err, store.ErrSnapshotChanged) {
		// BFF 可能等 Dapr 接单时已由 Activity 落账，且启动事实已移出 AppendOp 的查重窗口。
		return verifyOrdinaryStart(ctx, log, in)
	}
	return err == nil, err
}

func verifyOrdinaryStart(ctx context.Context, log *store.Store, in Input) (bool, error) {
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return false, err
	}
	// 只认该工作项最新的启动事实，避免迟到的旧实例借历史凭据继续生成。
	for i := len(facts) - 1; i >= 0; i-- {
		f := facts[i]
		if f.Type != store.FactItemRunStarted {
			continue
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return false, err
		}
		if p.ID == in.ItemID {
			if f.OpID == in.OrdinaryStart.OpID {
				return true, nil
			}
			break
		}
	}
	return false, store.ErrSnapshotChanged
}

// CheckOrdinarySpecRun 保护试点制品树。只有当前已验证轮次的提交真正打过 tag，
// 且既有流水线可以保留业务代码和验收制品，才允许后续工作项走旧流程。
func CheckOrdinarySpecRun(v *store.View, it *store.Item) error {
	if it.SpecDelivery != nil {
		return fmt.Errorf("%w：工作项 %s 已选择规格交付", ErrOrdinaryStartConflict, it.ID)
	}
	if len(v.Commits) != 0 && v.Commits[0].Execution != nil && !documentChange(it.Type) {
		return fmt.Errorf("%w：请从规格工作项或修复补丁修改 TypeScript 服务", ErrOrdinaryStartConflict)
	}
	if it.Repair != nil && it.Repair.PatchRequired {
		return fmt.Errorf("%w：请先在修复工作项确认代码补丁", ErrOrdinaryStartConflict)
	}
	if v.HasUnconfirmedRepairDraft() {
		return fmt.Errorf("%w：待确认的修复代码草稿须从修复工作项交付", ErrOrdinaryStartConflict)
	}
	hasPilot := false
	for _, owner := range v.Items {
		state := owner.SpecDelivery
		if state == nil || owner.ID == it.ID {
			continue
		}
		link := v.SpecCommits[state.Commit]
		if isRepairPatch(state) && state.Stage == domain.SpecDraft && !v.RepairFailureCurrent(owner) {
			continue
		}
		if isRepairPatch(state) && state.Stage == domain.SpecVerified && repairDocFollowup(v, it, state.Commit) {
			continue
		}
		if state.Stage == domain.SpecVerified && len(v.Commits) > 0 &&
			link.ItemID == owner.ID && v.SpecDescendsFrom(v.Commits[0].No, state.Commit) {
			// 后续规格提交已接续当前交付，旧工作项的未发布版本不再占用当前 HEAD。
			continue
		}
		if state.Stage != domain.SpecVerified || state.ApprovedRevision == 0 || !ordinaryPilotCommitTagged(v, state.Commit) ||
			link.ItemID != owner.ID || link.Round != state.Round || link.Revision != state.ApprovedRevision {
			return fmt.Errorf("%w：工作项 %s 的规格交付尚未打 tag", ErrOrdinaryStartConflict, owner.ID)
		}
		if state.CodeChange == nil || state.CodeChange.Mode != domain.CodeRepair || state.Spec.Entity != "" {
			hasPilot = true
		}
	}
	if !hasPilot {
		return nil
	}

	// GenArtifacts 会补齐缺失制品，Converge 会跟着上游重算。即使只是更新
	// Backlog，也可能重算代码。人工维护的 AT 和代码走既有内容保护分支。
	have := make(map[domain.Artifact]bool, len(domain.Order))
	for _, artifact := range domain.Order {
		have[artifact] = domain.Latest(v.Versions, artifact) != ""
	}
	changed := make(map[domain.Artifact]bool, len(domain.Order))
	for _, artifact := range Complete(Affected(it.Type), have) {
		changed[artifact] = true
	}
	for _, stale := range domain.Stale(v.Versions) {
		changed[stale.T] = true
	}
	for _, artifact := range domain.Order {
		ver, _ := domain.LatestVersion(v.Versions, artifact)
		for _, ref := range ver.DF {
			changed[artifact] = changed[artifact] || changed[ref.T]
		}
		if (artifact == domain.AT || artifact == domain.Code) && changed[artifact] &&
			ver.Source != domain.SourceManual && !keepSpecContent(v, it.Type, ver) {
			return fmt.Errorf("%w：普通交付会覆盖规格制品 %s，请先确认后续维护方式", ErrOrdinaryStartConflict, artifact)
		}
	}
	return nil
}

func documentChange(change string) bool {
	return change == "doc" || change == "backlog"
}

func repairDocFollowup(v *store.View, item *store.Item, commit string) bool {
	if !documentChange(item.Type) || len(v.Commits) == 0 || !v.StructureGate(commit).OK {
		return false
	}
	head := v.Commits[0]
	if head.No == commit {
		return v.HasOtherDrafts()
	}
	for _, older := range v.Commits[1:] {
		if older.No == commit {
			currentCode := codeFiles(v, head)
			return len(currentCode) > 0 && maps.Equal(currentCode, codeFiles(v, older))
		}
	}
	return false
}

func keepSpecContent(v *store.View, change string, version domain.Version) bool {
	if !documentChange(change) || (version.T != domain.AT && version.T != domain.Code) || len(v.Commits) == 0 {
		return false
	}
	head := v.Commits[0]
	_, known := v.SpecBase(head.No)
	return known && version.V == head.Tree[version.T]
}

func sameCommittedSpecAcceptance(v *store.View, at domain.Version) bool {
	if at.Source != domain.SourceSpecGenerated || len(v.Commits) == 0 || v.CheckCommit != v.Commits[0].No {
		return false
	}
	current, ok := domain.Find(v.Versions, domain.AT, v.Commits[0].Tree[domain.AT])
	return ok && current.MD == at.MD
}

func ordinaryPilotCommitTagged(v *store.View, commit string) bool {
	for _, c := range v.Commits {
		if c.No == commit && c.Tag != "" {
			return true
		}
	}
	return false
}
