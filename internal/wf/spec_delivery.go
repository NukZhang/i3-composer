package wf

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/dapr/durabletask-go/workflow"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	actSpecAdvance = "i3-spec-advance"
	actSpecStop    = "i3-spec-blocked"
	SpecWakeEvent  = "i3-spec-input"
)

func SpecWorkflowName(base string) string { return base + "-spec-v1" }

// SpecDelivery 单独注册，保证旧调度历史不会突然插入等人步骤。
func SpecDelivery(ctx *workflow.WorkflowContext) (any, error) {
	var in Input
	if err := ctx.GetInput(&in); err != nil {
		return nil, err
	}
	if in.SpecStart == nil || in.SpecStart.Instance != ctx.ID() {
		return nil, fmt.Errorf("规格交付输入缺少本轮实例")
	}
	block := func(step int, reason string) (any, error) {
		in2 := BlockInput{StepInput: StepInput{Input: in, Step: step, OpID: ctx.ID() + "/blocked"}, Reason: reason}
		if err := ctx.CallActivity(actSpecStop, workflow.WithActivityInput(in2), workflow.WithActivityRetryPolicy(retry)).Await(nil); err != nil {
			return nil, err
		}
		return StepResult{OK: false, Step: step, Detail: reason}, nil
	}
	for range 60 {
		var res StepResult
		step := StepInput{Input: in, OpID: ctx.ID()}
		if err := ctx.CallActivity(actSpecAdvance, workflow.WithActivityInput(step), workflow.WithActivityRetryPolicy(retry)).Await(&res); err != nil {
			return block(0, "无法读取本轮规格："+err.Error())
		}
		if !res.OK {
			return res, nil
		}
		if res.Detail == domain.SpecRunning {
			steps := []string{ActGenArtifacts, ActConverge, ActCommit, ActTest, ActBuild, ActVerified}
			for i, name := range steps {
				step := StepInput{Input: in, Step: i, OpID: fmt.Sprintf("%s/%d", ctx.ID(), i)}
				var result StepResult
				task := ctx.CallActivity(name, workflow.WithActivityInput(step), workflow.WithActivityRetryPolicy(retry))
				if err := task.Await(&result); err != nil {
					return block(i, fmt.Sprintf("交付步骤 %d 失败：%v", i+1, err))
				}
				if !result.OK {
					return block(i, result.Detail)
				}
				res = result
			}
			return res, nil
		}
		// 事件只用于提前醒来，审批凭据始终从账本回读。超时也能找回丢失的唤醒。
		_ = ctx.WaitForExternalEvent(SpecWakeEvent, 10*time.Second).Await(nil)
	}
	ctx.ContinueAsNew(in)
	return nil, nil
}

func (a *Activities) AdvanceSpec(ctx context.Context, in StepInput) (StepResult, error) {
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	item := v.Items[in.ItemID]
	start := in.SpecStart
	if item == nil || start == nil || item.SpecDelivery == nil || item.SpecDelivery.Round != start.Round {
		return StepResult{Detail: "找不到本轮规格"}, nil
	}
	if item.Run == "failed" {
		return StepResult{Detail: "该规格交付轮次已失败，请重开"}, nil
	}
	state := *item.SpecDelivery
	if state.Instance != "" && state.Instance != start.Instance {
		return StepResult{Detail: "该规格轮次已由其他实例启动"}, nil
	}
	switch state.Stage {
	case domain.SpecDraft:
		if state.Revision != start.Revision || state.Instance != "" {
			return StepResult{Detail: "规格输入已更新，请重新发起"}, nil
		}
		if state.CodeChange != nil && state.CodeChange.Mode == domain.CodeRepair {
			if !v.CodeBaseMatches(state) || !v.RepairFailureCurrent(item) {
				return StepResult{Detail: "HEAD、补丁草稿或失败判定变化，请重新确认补丁"}, nil
			}
			state.Stage, state.ApprovedRevision = domain.SpecRunning, state.Revision
		} else {
			state, err = domain.PrepareSpecDelivery(state, item.Title, item.Accept)
			if err != nil {
				return StepResult{}, err
			}
		}
		state.Instance, state.Revision = start.Instance, state.Revision+1
		before := []store.PendingFact{
			{Type: store.FactItemAdmitted, Payload: map[string]any{"id": in.ItemID, "waivers": start.Waivers, "by": start.By}},
			{Type: store.FactItemRunStarted, Payload: map[string]any{"id": in.ItemID}},
		}
		if err := a.appendSpec(ctx, in, v.Seq, "start", state, before...); err != nil {
			return StepResult{}, err
		}
	case domain.SpecApproved:
		state.ApprovedRevision = state.Revision
		state.Stage, state.Revision = domain.SpecRunning, state.Revision+1
		state.Trace, state.Docs.Tasks = buildSpecTasks(state.Spec, state.Architecture)
		if err := a.appendSpec(ctx, in, v.Seq, "implement", state); err != nil {
			return StepResult{}, err
		}
	case domain.SpecVerified, domain.SpecBlocked:
		return StepResult{Detail: "该规格轮次已结束"}, nil
	}
	return StepResult{OK: true, Detail: state.Stage}, nil
}

func activeSpec(v *store.View, in StepInput) *domain.SpecDelivery {
	item := v.Items[in.ItemID]
	if item == nil || item.Run != "running" || item.SpecDelivery == nil || in.SpecStart == nil {
		return nil
	}
	state := item.SpecDelivery
	if state.Stage != domain.SpecRunning || state.Round != in.SpecStart.Round || state.Instance != in.SpecStart.Instance {
		return nil
	}
	return state
}

func latestTree(v *store.View) domain.Tree {
	tree := make(domain.Tree, len(domain.Order))
	for _, t := range domain.Order {
		tree[t] = domain.Latest(v.Versions, t)
	}
	return tree
}

func specBaseMatches(v *store.View, state *domain.SpecDelivery) bool {
	if len(v.Commits) == 0 {
		return state.BaseCommit == ""
	}
	return v.Commits[0].No == state.BaseCommit
}

func specHeadMatches(v *store.View, in StepInput, state *domain.SpecDelivery) bool {
	if state == nil || len(v.Commits) == 0 {
		return false
	}
	head := v.Commits[0]
	link := v.SpecCommits[head.No]
	return link.ItemID == in.ItemID && link.Round == state.Round && link.Revision == state.ApprovedRevision &&
		reflect.DeepEqual(head.Execution, state.Execution) &&
		maps.Equal(head.Tree, state.Tree) && maps.Equal(specWorkingTree(v, state), state.Tree)
}

func specMissingTests(state *domain.SpecDelivery, passed []string) []string {
	var missing []string
	for _, t := range state.Trace {
		if !slices.Contains(passed, t.Test) {
			missing = append(missing, t.Test)
		}
	}
	return missing
}

func specChecks(spec domain.ServiceSpec) []domain.Check {
	checks := make([]domain.Check, 0, len(spec.Scenarios))
	for _, sc := range spec.Scenarios {
		checks = append(checks, domain.Check{ID: sc.ID, N: sc.Title, G: sc.Given, W: sc.When, T: sc.Then, ST: domain.CheckTodo})
	}
	return checks
}

func (a *Activities) generateSpecArtifacts(ctx context.Context, in StepInput, v *store.View, facts []store.Fact) (StepResult, error) {
	res := StepResult{Step: in.Step}
	prior := activeSpec(v, in)
	if prior == nil || prior.ApprovedRevision == 0 || !specBaseMatches(v, prior) {
		res.Detail = "已确认的规格或代码基线发生变化"
		return res, nil
	}
	if store.HasOp(facts, in.OpID+"/spec/artifacts") {
		res.OK, res.Detail = true, "规格制品已生成"
		return res, nil
	}
	item := v.Items[in.ItemID]
	if isRepairPatch(prior) && !v.RepairFailureCurrent(item) {
		res.Detail = "验收失败判定已变化，请重新确认补丁"
		return res, nil
	}
	if prior.CodeChange != nil && !v.CodeBaseMatches(*prior) {
		res.Detail = "HEAD 或代码草稿已变化，请重新确认代码基线"
		return res, nil
	}
	files, err := a.specCode(v, *prior)
	if err != nil {
		res.Detail = err.Error()
		return res, nil
	}
	tree := specWorkingTree(v, prior)
	artifacts := domain.Order
	repair := isRepairPatch(prior)
	if repair {
		artifacts = []domain.Artifact{domain.Code}
	} else {
		for _, t := range domain.Order {
			cur, _ := domain.LatestVersion(v.Versions, t)
			if keepManualContent(cur) && (t != domain.Code || prior.CodeChange == nil) {
				res.Detail = fmt.Sprintf("已有人工维护的 %s %s，规格生成已暂停", t, cur.V)
				return res, nil
			}
		}
	}
	if len(files) == 0 {
		res.Detail = "生成器没有输出代码文件"
		return res, nil
	}
	docs := map[domain.Artifact]string{
		domain.PRD: prior.Docs.Spec, domain.AD: prior.Docs.Plan, domain.AT: prior.Spec.AcceptanceMarkdown(),
		domain.Proto:   "# HTTP 接口原型\n\n- 登记：POST /records\n- 按编号查询：GET /records/{id}\n",
		domain.Backlog: prior.Docs.Tasks,
	}
	batch := make([]store.PendingFact, 0, len(domain.Order)+1)
	for _, t := range artifacts {
		nv, err := domain.NextVersion(tree[t])
		if err != nil {
			return res, err
		}
		ver := domain.Version{T: t, V: nv, At: stamp(), By: workerFor(t), Source: domain.SourceSpecGenerated,
			DF: domain.DeriveRefs(t, func(t domain.Artifact) string { return tree[t] }),
			St: domain.StDraft, Note: trimTitle(in.Title), MD: docs[t]}
		if t == domain.Code {
			ver.Files = files
			if prior.CodeChange != nil && prior.CodeChange.Mode != domain.CodeIncrement {
				ver.Source = domain.SourceManual
			}
		}
		tree[t] = nv
		batch = append(batch, store.PendingFact{Type: store.FactArtifactDrafted, Payload: ver})
	}
	batch = append(batch, store.PendingFact{Type: store.FactItemStepDone,
		Payload: map[string]any{"id": in.ItemID, "step": in.Step, "at": stamp()}})
	state := *prior
	state.Tree, state.Revision = tree, state.Revision+1
	if prior.CodeChange != nil {
		change := *prior.CodeChange
		before, _ := domain.Find(v.Versions, domain.Code, change.Code)
		change.Paths = domain.FileChanges(before.Files, files)
		if repair && len(change.Paths) == 0 {
			res.Detail = "补丁没有改变当前提交的代码文件"
			return res, nil
		}
		state.CodeChange = &change
	}
	if err := a.appendSpec(ctx, in, v.Seq, "artifacts", state, batch...); err != nil {
		return res, err
	}
	res.OK, res.Detail = true, "规格制品已生成"
	a.publish(ctx, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "step", "step": in.Step, "ok": true, "detail": res.Detail,
	})
	return res, nil
}

func buildSpecTasks(spec domain.ServiceSpec, architecture string) ([]domain.SpecTrace, string) {
	handler := "internal/httpapi/handler.go"
	if architecture == domain.NodeLayeredV1 {
		handler = "src/httpapi/handler.ts"
	}
	var tasks strings.Builder
	tasks.WriteString("# 实现任务\n")
	var trace []domain.SpecTrace
	for i, scenario := range spec.Scenarios {
		link := domain.SpecTrace{ID: scenario.ID, Task: fmt.Sprintf("T-%02d", i+1),
			Implementation: handler, Test: domain.SpecTestName(scenario.ID)}
		fmt.Fprintf(&tasks, "\n- %s · %s · %s → %s\n", link.Task, link.ID, scenario.Title, link.Test)
		trace = append(trace, link)
	}
	return trace, tasks.String()
}

func (a *Activities) BlockSpec(ctx context.Context, in BlockInput) (StepResult, error) {
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	item := v.Items[in.ItemID]
	if item == nil || item.Run == "failed" || item.SpecDelivery == nil || in.SpecStart == nil ||
		item.SpecDelivery.Round != in.SpecStart.Round || item.SpecDelivery.Instance != in.SpecStart.Instance {
		return StepResult{}, nil
	}
	state := *item.SpecDelivery
	if state.Stage == domain.SpecVerified || state.Stage == domain.SpecBlocked {
		return StepResult{}, nil
	}
	state.Stage, state.Reason, state.Revision = domain.SpecBlocked, in.Reason, state.Revision+1
	blocked := store.PendingFact{Type: store.FactItemBlocked, Payload: map[string]any{
		"id": in.ItemID, "reason": in.Reason, "by": "i3-pipeline",
	}}
	err = a.appendSpec(ctx, in.StepInput, v.Seq, "blocked", state, blocked)
	if err == nil {
		a.publish(ctx, TopicItemChanged, map[string]any{
			"pbc": in.PBC, "item": in.ItemID, "kind": "blocked", "step": in.Step, "ok": false, "reason": in.Reason,
		})
	}
	return StepResult{Detail: in.Reason}, err
}

func (a *Activities) appendSpec(ctx context.Context, in StepInput, seq int, action string, state domain.SpecDelivery, before ...store.PendingFact) error {
	log := a.logOf(in.Input)
	p := store.SpecDeliveryFact{ID: in.ItemID, Action: action, State: state}
	_, err := log.AppendOp(ctx, in.PBC, in.OpID+"/spec/"+action, store.FactSpecDelivery, "i3-pipeline", p,
		store.AppendCondition{AfterSeq: seq, Before: before})
	return err
}
