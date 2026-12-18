package wf

import (
	"context"
	"fmt"

	"github.com/dapr/durabletask-go/workflow"
)

// RetryPolicy 是 activity 重试策略的别名，避免每个调用点都 import durabletask。
type RetryPolicy = workflow.RetryPolicy

// Delivery 是一条 backlog 的交付编排：生成源码 → 收敛 → 提交 → 测试 → AI 代码评审 → 构建产物 →
// 【机器到这里收手】。打 tag 与发布都不在 workflow 里（#IL28MS）：
//
//   - AI 代码评审执行在测试通过后、构建产物前；评审打回（changes_requested）时提前 Fail-Fast 拦截，
//     直接跳过无效 Build 构建产物，标记受阻等待整改复审；
//   - 打 tag 是人在验证页的显式动作，BFF 会重新校验闸门后落账；
//   - 上哪个环境、和谁一起上，在项目级「发布编排」里定。
//
// 这个函数必须纯粹：所有 IO 都在 activity 里。v3.2 起它没有需要等人工的地方，
// 所以也不会挂起——跑完就结束，进程随时可以死。
func Delivery(ctx *workflow.WorkflowContext) (any, error) {
	var in Input
	if err := ctx.GetInput(&in); err != nil {
		return nil, fmt.Errorf("解码输入失败：%w", err)
	}

	// 每一步的幂等键 = instanceID/step。Dapr 重放同一 activity 时 OpID 不变。
	opBase := ctx.ID()
	if in.RepairStart != nil {
		opBase = in.RepairStart.OpID
	}
	op := func(step int) string { return fmt.Sprintf("%s/%d", opBase, step) }
	recordBlockedBy := func(step int, reason, by string) error {
		if by == "" {
			by = "i3-pipeline"
		}
		b := BlockInput{StepInput: StepInput{Input: in, Step: step, OpID: op(step) + "/blocked"},
			Reason: reason, By: by}
		if in.RepairStart != nil {
			return ctx.CallActivity(ActBlocked, workflow.WithActivityInput(b), workflow.WithActivityRetryPolicy(retry)).Await(nil)
		}
		// 普通交付沿用历史调度；早期启动的实例没有修复凭据。
		return ctx.CallActivity(ActBlocked, workflow.WithActivityInput(b)).Await(nil)
	}
	recordBlocked := func(step int, reason string) error {
		return recordBlockedBy(step, reason, "i3-pipeline")
	}

	// 直通交付开启 RunSpecStages 时，先按序落盘 Specify / Clarify / Plan 真实阶段产出，
	// 再进入测试前四步与第 5/7 步 AI 代码评审；历史旧实例 RunSpecStages=false，严格保持原有确定性重放序列（#IL2326 / #IL28MS）。
	if in.RunSpecStages {
		specSteps := []struct {
			name string
			op   string
		}{
			{ActSpecSpecify, opBase + "/spec/specify"},
			{ActSpecClarify, opBase + "/spec/clarify"},
			{ActSpecPlan, opBase + "/spec/plan"},
		}
		for _, ss := range specSteps {
			in2 := StepInput{Input: in, Step: 0, OpID: ss.op}
			var res StepResult
			if err := ctx.CallActivity(ss.name, workflow.WithActivityInput(in2), workflow.WithActivityRetryPolicy(retry)).Await(&res); err != nil {
				return nil, fmt.Errorf("Spec 阶段（%s）执行失败：%w", ss.name, err)
			}
			if !res.OK {
				if err := recordBlocked(0, res.Detail); err != nil && in.RepairStart != nil {
					return nil, fmt.Errorf("Spec 阶段受阻，记录账本失败：%w", err)
				}
				return map[string]any{"ok": false, "step": 0, "reason": res.Detail}, nil
			}
		}
	}

	// 第 1~4/7 步：生成源码 → 收敛过期 → 原子提交 → 测试。
	preReviewSteps := []string{ActGenArtifacts, ActConverge, ActCommit, ActTest}
	for i, name := range preReviewSteps {
		in2 := StepInput{Input: in, Step: i, OpID: op(i)}
		var res StepResult
		t := ctx.CallActivity(name, workflow.WithActivityInput(in2), workflow.WithActivityRetryPolicy(retry))
		if err := t.Await(&res); err != nil {
			if in.RepairStart != nil {
				if recordErr := recordBlocked(i, fmt.Sprintf("修复步骤 %d 执行失败，可重新发起", i+1)); recordErr != nil {
					return nil, fmt.Errorf("步骤 %d（%s）失败，且未能记录受阻：%v：%w", i+1, name, recordErr, err)
				}
			}
			return nil, fmt.Errorf("步骤 %d（%s）执行失败：%w", i+1, name, err)
		}
		if !res.OK {
			// 业务拒绝：不是异常，是流程受阻。落一条 blocked 事实，然后正常结束——
			// 人修好后重新发起一个新的实例，而不是让旧实例无限重试。
			if err := recordBlocked(i, res.Detail); err != nil && in.RepairStart != nil {
				return nil, fmt.Errorf("步骤 %d 受阻，记录账本失败：%w", i+1, err)
			}
			return map[string]any{"ok": false, "step": i, "reason": res.Detail}, nil
		}
	}

	// 第 5/7 步：测试完成后、构建产物前执行「AI 代码评审」（#IL28MS）：
	//   - 若评审返回 changes_requested（rres.OK == false），Fail-Fast 提前拦截：
	//     标记工作项受阻待整改，直接跳过第 6/7 步 Build（避免无效产物/镜像构建开销）并干净结束本轮流水线；
	//   - 若评审返回 pass / needs_verification / skipped（如无模型配置或异常降级），继续推进至第 6/7 步构建产物。
	if in.RunSpecStages {
		const stepReview = 4
		rv := StepInput{Input: in, Step: stepReview, OpID: opBase + "/spec/review"}
		var rres StepResult
		if err := ctx.CallActivity(ActSpecReview, workflow.WithActivityInput(rv)).Await(&rres); err == nil && !rres.OK {
			reason := rres.Detail
			if reason == "" {
				reason = "AI 代码评审未通过（需修改），已拦截构建产物，待整改修复"
			}
			if err := recordBlockedBy(stepReview, reason, "ai-reviewer"); err != nil && in.RepairStart != nil {
				return nil, fmt.Errorf("AI 代码评审受阻，记录账本失败：%w", err)
			}
			return map[string]any{"ok": false, "step": stepReview, "reason": reason, "reviewBlocked": true}, nil
		}
	}

	// 第 6/7 步：构建产物（产出 digest 写回提交）。
	// OpID 沿用 op(4) 以保持旧实例（RunSpecStages=false）的确定性重放幂等键兼容；
	// 新实例（RunSpecStages=true）传入 Step=5 对齐 7 步链路下标，且 Build 落账带语义键 k="build"。
	buildStep := 4
	if in.RunSpecStages {
		buildStep = 5
	}
	buildIn := StepInput{Input: in, Step: buildStep, OpID: op(4)}
	var bres StepResult
	if err := ctx.CallActivity(ActBuild, workflow.WithActivityInput(buildIn), workflow.WithActivityRetryPolicy(retry)).Await(&bres); err != nil {
		if in.RepairStart != nil {
			if recordErr := recordBlocked(buildStep, fmt.Sprintf("修复步骤 %d 执行失败，可重新发起", buildStep+1)); recordErr != nil {
				return nil, fmt.Errorf("步骤 %d（%s）失败，且未能记录受阻：%v：%w", buildStep+1, ActBuild, recordErr, err)
			}
		}
		return nil, fmt.Errorf("步骤 %d（%s）执行失败：%w", buildStep+1, ActBuild, err)
	}
	if !bres.OK {
		if err := recordBlocked(buildStep, bres.Detail); err != nil && in.RepairStart != nil {
			return nil, fmt.Errorf("步骤 %d 受阻，记录账本失败：%w", buildStep+1, err)
		}
		return map[string]any{"ok": false, "step": buildStep, "reason": bres.Detail}, nil
	}

	// 第 7/7 步收口：写「可以交付了」这条事实，工作项停在「打 tag 进池」。
	// OpID 沿用 op(5) 以兼容已发起历史实例的幂等重放。
	// 与 ActBuild 一致挂接 retry 策略：避免远端 Git 瞬时断流或并发 CAS 冲突直接把已通过测试/评审/构建的工作项误标为 blocked；
	// 底层 autoCommitRepo（OpID+"/repo/commit"）与 Verified（OpID+"/verified"）均具备幂等保护，重试不会重复提交。
	const stepVerify = 6
	v := StepInput{Input: in, Step: stepVerify, OpID: op(5)}
	var vr StepResult
	if err := ctx.CallActivity(ActVerified, workflow.WithActivityInput(v), workflow.WithActivityRetryPolicy(retry)).Await(&vr); err != nil {
		if in.RepairStart != nil {
			if recordErr := recordBlocked(stepVerify, "修复交付未完成，可重新发起"); recordErr != nil {
				return nil, fmt.Errorf("交付失败，且未能记录受阻：%v：%w", recordErr, err)
			}
		}
		return nil, fmt.Errorf("记录交付完成失败：%w", err)
	}
	if !vr.OK {
		if err := recordBlocked(stepVerify, vr.Detail); err != nil && in.RepairStart != nil {
			return nil, fmt.Errorf("交付受阻，记录账本失败：%w", err)
		}
		return map[string]any{"ok": false, "step": stepVerify, "reason": vr.Detail}, nil
	}
	return map[string]any{"ok": true, "verified": true, "commit": vr.CommitNo}, nil
}

// Register 把 workflow 与 activity 注册到 Dapr。
//
// 注册名与 CallActivity / StartWorkflow 用的字符串必须一致：
// 用显式名字（Add*N）而不是反射名，否则改个函数名就把历史实例全打断了。
// activity 把一个「context + 类型化入参」的业务函数适配成 durabletask 的
// Activity 签名。适配层只做解码，不放任何判断——判断永远在 domain 或业务函数里。
func activity[In, Out any](fn func(context.Context, In) (Out, error)) workflow.Activity {
	return func(actx workflow.ActivityContext) (any, error) {
		var in In
		if err := actx.GetInput(&in); err != nil {
			return nil, fmt.Errorf("解码 activity 入参失败：%w", err)
		}
		return fn(actx.Context(), in)
	}
}

func Register(r *workflow.Registry, a *Activities) error {
	return RegisterAs(r, a, NameDelivery)
}

// RegisterAs 用指定名字注册同一套 workflow。
//
// 名字不同 = Dapr 里是不同的 actor 类型：两套流程可以并存，互不抢工作项。
// 同一套 Dapr 上跑多个实例时用它隔开。
func RegisterAs(r *workflow.Registry, a *Activities, name string) error {
	if name == "" {
		name = NameDelivery
	}
	if err := r.AddWorkflowN(name, Delivery); err != nil {
		return err
	}
	// 分阶段架构设计（Gitee #IL48ZS T3）：与交付流水线并存，互不抢工作项。
	if err := r.AddWorkflowN(DesignWorkflowName(name), Design); err != nil {
		return err
	}
	if err := r.AddWorkflowN(SpecWorkflowName(name), SpecDelivery); err != nil {
		return err
	}
	// 新活动的返回值包含可展示原因。旧实例重放时仍使用原活动名和原结果格式。
	if err := r.AddWorkflowN(LegacyBacklogGenerationWorkflowName(name), BacklogGeneration); err != nil {
		return err
	}
	if err := r.AddWorkflowN(BacklogGenerationWorkflowName(name), trackedBacklogGeneration); err != nil {
		return err
	}
	if err := r.AddWorkflowN(BacklogRunWorkflowName(name), BacklogRun); err != nil {
		return err
	}
	acts := []struct {
		name string
		fn   workflow.Activity
	}{
		{actSpecAdvance, activity(a.AdvanceSpec)},
		{actSpecStop, activity(a.BlockSpec)},
		{actBacklogPlan, activity(a.planBacklog)},
		{actBacklogChecks, activity(a.checkBacklog)},
		{actBacklogFinish, activity(a.finishBacklog)},
		{actBacklogConflicts, activity(a.detectBacklogConflicts)},
		{actBacklogTrackedPlan, activity(a.trackedBacklogPlan)},
		{actBacklogTrackedChecks, activity(a.trackedBacklogChecks)},
		{actBacklogRun, activity(a.executeBacklogRun)},
		{actBacklogRunFailure, activity(a.RecordBacklogRunFailure)},
		{ActGenArtifacts, activity(a.GenArtifacts)},
		{ActConverge, activity(a.Converge)},
		{ActCommit, activity(a.Commit)},
		{ActTest, activity(a.Test)},
		{ActBuild, activity(a.Build)},
		{ActSpecSpecify, activity(a.SpecSpecify)},
		{ActSpecClarify, activity(a.SpecClarify)},
		{ActSpecPlan, activity(a.SpecPlan)},
		{ActSpecReview, activity(a.SpecReview)},
		// 保留旧实例历史里的 activity 名称。当前 Delivery 只执行五步并记录 verified。
		{ActDeploy, activity(a.Deploy)},
		{ActPublish, activity(a.Publish)},
		{ActVerified, activity(a.Verified)},
		{ActWaiting, activity(a.Waiting)},
		{ActBlocked, activity(a.Blocked)},
		// 分阶段架构设计的六个阶段 Activity（Gitee #IL48ZS T3）。
		{ActDesignStageA, activity(a.DesignStageA)},
		{ActDesignStageB, activity(a.DesignStageB)},
		{ActDesignStageC, activity(a.DesignStageC)},
		{ActDesignStageD, activity(a.DesignStageD)},
		{ActDesignStageE, activity(a.DesignStageE)},
		{ActDesignStageF, activity(a.DesignStageF)},
	}
	for _, x := range acts {
		if err := r.AddActivityN(x.name, x.fn); err != nil {
			return err
		}
	}
	return nil
}
