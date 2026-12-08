package bff

import (
	"fmt"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type specCodeBase struct {
	Commit string `json:"commit,omitempty"`
	Code   string `json:"code,omitempty"`
	Draft  string `json:"draft,omitempty"`
	Manual bool   `json:"manual,omitempty"`
	Rules  bool   `json:"rules,omitempty"`
}

type repairCodeView struct {
	FailureCommit  string `json:"failureCommit,omitempty"`
	DecisionSeq    int    `json:"decisionSeq"`
	Steps          string `json:"steps,omitempty"`
	Implementation string `json:"implementation,omitempty"`
	Test           string `json:"test,omitempty"`
	Current        bool   `json:"current"`
}

func codeBaseView(v *store.View) specCodeBase {
	commit, code, draft := v.CodeBaseline()
	ver, ok := domain.Find(v.Versions, domain.Code, draft)
	previous, hasSpec := v.SpecBase(commit)
	return specCodeBase{Commit: commit, Code: code, Draft: draft, Manual: ok && ver.Source == domain.SourceManual,
		Rules: hasSpec && (previous.Architecture == domain.GoLayeredV1 || previous.Architecture == domain.NodeLayeredV1)}
}

func repairCodeContext(v *store.View, it *store.Item) *repairCodeView {
	ref := it.Repair
	if ref == nil || !ref.PatchRequired {
		return nil
	}
	out := &repairCodeView{FailureCommit: ref.Commit, DecisionSeq: ref.DecisionSeq, Current: v.RepairFailureCurrent(it)}
	for _, defect := range v.Defects {
		if defect.ID == ref.Defect && defect.RepairItem == it.ID {
			out.Steps = defect.Steps
			break
		}
	}
	if state, ok := v.SpecBase(ref.Commit); ok {
		for _, link := range state.Trace {
			if link.ID == ref.Check {
				out.Implementation, out.Test = link.Implementation, link.Test
				break
			}
		}
	}
	return out
}

func checkSelectedCode(v *store.View, selected *specCodeBase) (specCodeBase, error) {
	base := codeBaseView(v)
	if selected == nil || selected.Commit != base.Commit || selected.Code != base.Code || selected.Draft != base.Draft {
		return base, fmt.Errorf("%w：HEAD 或代码草稿已变化，请刷新并重新确认版本", errSpecConflict)
	}
	if base.Draft != "" && !base.Manual {
		return base, fmt.Errorf("%w：请选择在代码页保存的人工草稿", errSpecConflict)
	}
	return base, nil
}

func checkSpecStack(v *store.View, stack string) error {
	if len(v.Commits) != 0 && (v.Commits[0].Execution != nil) != (stack == domain.SpecTypeScriptExecutor) {
		return fmt.Errorf("%w：已有提交的单元沿用原技术栈，请在新单元选择另一技术栈", errSpecConflict)
	}
	return nil
}

func approveSpecCode(v *store.View, next domain.SpecDelivery, in specDeliveryRequest) (domain.SpecDelivery, error) {
	if err := checkSpecStack(v, next.Stack); err != nil {
		return next, err
	}
	base := codeBaseView(v)
	next.BaseCommit = base.Commit
	if base.Commit == "" && base.Draft == "" && in.CodeMode == "" && in.Base == nil {
		return next, nil
	}
	base, err := checkSelectedCode(v, in.Base)
	if err != nil {
		return next, err
	}
	switch in.CodeMode {
	case domain.CodeIncrement:
		if !base.Rules {
			return next, fmt.Errorf("%w：当前提交缺少可增量生成的规格基线，请保存并确认人工实现", errSpecConflict)
		}
	case domain.CodeManual:
		if base.Draft == "" {
			return next, fmt.Errorf("%w：请先在代码页保存人工实现草稿", errSpecConflict)
		}
	default:
		return next, fmt.Errorf("%w：请选择增量生成或人工实现", errSpecConflict)
	}
	next.CodeChange = &domain.CodeChange{Mode: in.CodeMode, Code: base.Code, Draft: base.Draft}
	return next, nil
}

func prepareRepairPatch(unit store.Unit, v *store.View, it *store.Item, in specDeliveryRequest, actor string) (domain.SpecDelivery, error) {
	var next domain.SpecDelivery
	if domain.ParseKind(unit.Kind) != domain.KindPBC || it.Repair == nil || !it.Repair.PatchRequired ||
		!v.RepairFailureCurrent(it) || it.Tag != "" || it.Run == "tagged" || it.Run == "published" || it.Run == "verified" ||
		it.Run == "running" || it.Run == "waiting" || specUnitBusy(v, it.ID) {
		return next, fmt.Errorf("%w：该修复项当前不能确认补丁", errSpecConflict)
	}
	round, revision := 1, 0
	if it.SpecDelivery != nil {
		round, revision = it.SpecDelivery.Round+1, it.SpecDelivery.Revision
	}
	if revision != *in.Revision {
		return next, fmt.Errorf("%w：修复项版本已更新，请刷新", errSpecConflict)
	}
	base, err := checkSelectedCode(v, in.Base)
	if err != nil {
		return next, err
	}
	if base.Commit == "" || base.Code == "" || base.Draft == "" {
		return next, fmt.Errorf("%w：请先在代码页保存补丁草稿", errSpecConflict)
	}
	before, _ := domain.Find(v.Versions, domain.Code, base.Code)
	after, _ := domain.Find(v.Versions, domain.Code, base.Draft)
	if len(domain.FileChanges(before.Files, after.Files)) == 0 {
		return next, fmt.Errorf("%w：草稿相对 HEAD 没有代码变更", errSpecConflict)
	}
	if v.CheckCommit != base.Commit || len(v.Checks) == 0 {
		return next, fmt.Errorf("%w：当前提交没有可重验的验收清单", errSpecConflict)
	}
	if previous, ok := v.SpecBase(base.Commit); ok {
		next.Spec, next.Docs, next.Trace = previous.Spec, previous.Docs, previous.Trace
		next.SpecSHA, next.PlanSHA = previous.SpecSHA, previous.PlanSHA
		next.Architecture, next.Storage, next.Executor = previous.Architecture, previous.Storage, previous.Executor
		next.Stack, next.Execution = previous.Stack, previous.Execution
	}
	next.Round, next.Revision, next.Stage = round, revision+1, domain.SpecDraft
	next.BaseCommit, next.ApprovedBy = base.Commit, actor
	next.CodeChange = &domain.CodeChange{Mode: domain.CodeRepair, Code: base.Code, Draft: base.Draft}
	return next, nil
}
