package wf

import (
	"fmt"
	"maps"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/specgen"
	"github.com/zhangkun/i3-composer/internal/store"
)

func isRepairPatch(state *domain.SpecDelivery) bool {
	return state != nil && state.CodeChange != nil && state.CodeChange.Mode == domain.CodeRepair
}

func specWorkingTree(v *store.View, state *domain.SpecDelivery) domain.Tree {
	if isRepairPatch(state) && len(v.Commits) != 0 {
		// 修复只提交已确认的代码，其他制品草稿继续留在工作区。
		tree := maps.Clone(v.Commits[0].Tree)
		tree[domain.Code] = domain.Latest(v.Versions, domain.Code)
		return tree
	}
	return latestTree(v)
}

func (a *Activities) specCode(v *store.View, state domain.SpecDelivery) (map[string]string, error) {
	change := state.CodeChange
	if change != nil && (change.Mode == domain.CodeManual || change.Mode == domain.CodeRepair) {
		draft, _ := domain.Find(v.Versions, domain.Code, change.Draft)
		return draft.Files, nil
	}
	if a.D.GenSpecCode == nil {
		return nil, fmt.Errorf("未接入规格代码生成器")
	}
	desired, err := a.D.GenSpecCode(state.Spec, state.Architecture)
	if err != nil {
		return nil, fmt.Errorf("规格无法生成实现：%w", err)
	}
	// 升级前已经批准的轮次沿用原输入，旧账本没有增量选择证据。
	if change == nil {
		return desired, nil
	}
	previous, ok := v.SpecBase(state.BaseCommit)
	if !ok {
		return nil, fmt.Errorf("基线提交缺少原规格、方案和任务")
	}
	oldGenerated, err := a.D.GenSpecCode(previous.Spec, previous.Architecture)
	if err != nil {
		return nil, fmt.Errorf("无法复算基线规格：%w", err)
	}
	version := change.Code
	if change.Draft != "" {
		version = change.Draft
	}
	code, ok := domain.Find(v.Versions, domain.Code, version)
	if !ok || len(code.Files) == 0 {
		return nil, fmt.Errorf("缺少所选基线的代码 %s", version)
	}
	return specgen.MergeGenerated(code.Files, oldGenerated, desired)
}

func specChecksMatch(state *domain.SpecDelivery, checks []domain.Check) bool {
	if isRepairPatch(state) {
		return len(checks) > 0
	}
	return len(checks) == len(state.Trace)
}
