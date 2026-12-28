package wf

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dapr/durabletask-go/workflow"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 分阶段架构设计的编排（Gitee #IL48ZS T3 / 本单阶段 P4）。
//
// 分工写死在这里：
//   - Design 是 Workflow，只做确定性编排：按 A→F 依次调度，拿到结果决定停还是继续。
//     它不读时钟、不读账本、不调模型——重放时这些都会与原始执行分叉。
//   - 每个阶段一个 Activity（ActDesignA…ActDesignF）。账本读写、模型调用、时钟、
//     BRD 换版核对全在 Activity 里。
//
// 与既有单次 AI 草稿（internal/bff/ai_draft.go）的关系：那条路径是一次调用出一份
// Markdown 草稿，保留不动；这里是分阶段生成结构化设计、逐阶段过校验闸。两条路径
// 不合并，也不互相调用——合并会让历史草稿与分阶段设计的审计字段混在一起。

// 设计工作流与阶段 Activity 的 Dapr 名字。名字是历史契约，改一个字母就断掉已发起实例。
const (
	NameDesign      = "i3-design"
	ActDesignStageA = "i3-design-stage-a"
	ActDesignStageB = "i3-design-stage-b"
	ActDesignStageC = "i3-design-stage-c"
	ActDesignStageD = "i3-design-stage-d"
	ActDesignStageE = "i3-design-stage-e"
	ActDesignStageF = "i3-design-stage-f"
)

// 阶段 Activity 的返回状态（与运行状态不是同一套取值）：
//   - done     这一阶段完成，可以进入下一阶段；
//   - blocked  这一阶段失败：草案与诊断已落账，不进入下一阶段，但允许按阶段重试；
//   - canceled 运行已被取消，后续阶段一律不再落账；
//   - voided   输入已换版，这次运行作废，不覆盖新稿。
const (
	DesignStageDone     = "done"
	DesignStageBlocked  = "blocked"
	DesignStageCanceled = "canceled"
	DesignStageVoided   = "voided"
)

// DesignRunInput 是一次分阶段设计运行的输入。
//
// Ledger 与交付流水线同一口径：工作项落到哪本账由发起方指定，Activity 不能拿
// 进程自己那本账去冒充。ResumeFrom 为空表示从 A 开始；从 blocked 恢复时给失败的阶段。
type DesignRunInput struct {
	RunID     string `json:"runId"`
	ProjectID string `json:"projectId"`
	Scope     string `json:"scope"`
	// Mode 取 macro / full / pbc_detail；空表示历史全量 A–F。
	Mode string `json:"mode,omitempty"`
	// UnitID / PBCID / MacroRunID / AllowSkipPRD / ProtoSummary 用于阶段二 pbc_detail（#IL5UIB）。
	UnitID       string `json:"unitId,omitempty"`
	PBCID        string `json:"pbcId,omitempty"`
	MacroRunID   string `json:"macroRunId,omitempty"`
	AllowSkipPRD bool   `json:"allowSkipPrd,omitempty"`
	ProtoSummary string `json:"protoSummary,omitempty"`
	// BRDVersion 是发起时人选的 BRD 版本；摘要由 Activity 从该版正文计算并随运行固定。
	BRDVersion string `json:"brdVersion,omitempty"`
	ResumeFrom string `json:"resumeFrom,omitempty"`
	Ledger     string `json:"ledger,omitempty"`
	// AgentID 是运行归口的平台员工；空表示 x-architect（AD 唯一的执行岗位）。
	AgentID string `json:"agentId,omitempty"`
}

// DesignStageInput 是单个阶段 Activity 的入参。OpID 是幂等键：
// 同一阶段重放时不让账本多出一条、也不重复调模型。
type DesignStageInput struct {
	DesignRunInput
	Stage string `json:"stage"`
	OpID  string `json:"opId"`
}

// DesignStageResult 是单个阶段 Activity 的返回。只回状态与一句原因；
// 真正的产物与诊断在账本里，不靠 workflow history 传递。
type DesignStageResult struct {
	OK          bool   `json:"ok"`
	State       string `json:"state"`
	Stage       string `json:"stage"`
	Detail      string `json:"detail,omitempty"`
	Corrections int    `json:"corrections,omitempty"`
}

// Design 是分阶段设计的工作流：A 归一 → B 战略模型 → C 战术模型 → D 技术投影 →
// E AT 推导 → F 整体收敛。任何阶段没通过确定性校验就停在那里，不往前推。
func Design(ctx *workflow.WorkflowContext) (any, error) {
	var in DesignRunInput
	if err := ctx.GetInput(&in); err != nil {
		return nil, fmt.Errorf("解码设计运行输入失败：%w", err)
	}
	stages := domain.ADDesignStagesForMode(in.Mode, in.ResumeFrom)
	if len(stages) == 0 {
		return nil, fmt.Errorf("恢复阶段 %q 不在模式 %q 允许的阶段之内", in.ResumeFrom, in.Mode)
	}
	for _, stage := range stages {
		name, ok := designActivityOf(stage)
		if !ok {
			return nil, fmt.Errorf("阶段 %q 没有对应的 Activity", stage)
		}
		step := DesignStageInput{
			DesignRunInput: in, Stage: stage,
			// 幂等键按实例与阶段拼：同一实例重放同一阶段是同一个键；
			// 从 blocked 重试会起新实例，键随之变化，于是能继续写新事实。
			OpID: ctx.ID() + "/stage/" + stage,
		}
		var res DesignStageResult
		if err := ctx.CallActivity(name, workflow.WithActivityInput(step),
			workflow.WithActivityRetryPolicy(retry)).Await(&res); err != nil {
			return nil, fmt.Errorf("设计阶段 %s 执行失败：%w", stage, err)
		}
		if res.State != DesignStageDone {
			// blocked / canceled / voided 都是「到此为止」：不进入下一阶段。
			return map[string]any{
				"runId": in.RunID, "state": res.State, "stage": stage, "detail": res.Detail,
			}, nil
		}
	}
	finalStage := stages[len(stages)-1]
	return map[string]any{"runId": in.RunID, "state": domain.ADDesignStateDone, "stage": finalStage}, nil
}

// DesignWorkflowName 给出设计工作流在 Dapr 侧的名字（按实例前缀隔离）。
func DesignWorkflowName(base string) string {
	if base == "" {
		base = NameDesign
	}
	return base + "-design-v1"
}

// designActivityOf 是阶段 → Activity 名的唯一映射。
func designActivityOf(stage string) (string, bool) {
	switch stage {
	case domain.ADDesignStageA:
		return ActDesignStageA, true
	case domain.ADDesignStageB:
		return ActDesignStageB, true
	case domain.ADDesignStageC:
		return ActDesignStageC, true
	case domain.ADDesignStageD:
		return ActDesignStageD, true
	case domain.ADDesignStageE:
		return ActDesignStageE, true
	case domain.ADDesignStageF:
		return ActDesignStageF, true
	}
	return "", false
}

// ---------- Activity ----------

func (a *Activities) DesignStageA(ctx context.Context, in DesignStageInput) (DesignStageResult, error) {
	return a.designStage(ctx, in, domain.ADDesignStageA)
}

func (a *Activities) DesignStageB(ctx context.Context, in DesignStageInput) (DesignStageResult, error) {
	return a.designStage(ctx, in, domain.ADDesignStageB)
}

func (a *Activities) DesignStageC(ctx context.Context, in DesignStageInput) (DesignStageResult, error) {
	return a.designStage(ctx, in, domain.ADDesignStageC)
}

func (a *Activities) DesignStageD(ctx context.Context, in DesignStageInput) (DesignStageResult, error) {
	return a.designStage(ctx, in, domain.ADDesignStageD)
}

func (a *Activities) DesignStageE(ctx context.Context, in DesignStageInput) (DesignStageResult, error) {
	return a.designStage(ctx, in, domain.ADDesignStageE)
}

func (a *Activities) DesignStageF(ctx context.Context, in DesignStageInput) (DesignStageResult, error) {
	return a.designStage(ctx, in, domain.ADDesignStageF)
}

// designStage 是所有阶段 Activity 的实现。stage 由注册时固定，入参里的 Stage
// 必须与它一致——否则说明有人拿错了 Activity 名。
func (a *Activities) designStage(ctx context.Context, in DesignStageInput, stage string) (DesignStageResult, error) {
	if in.Stage != "" && in.Stage != stage {
		return DesignStageResult{State: DesignStageBlocked, Stage: stage,
			Detail: fmt.Sprintf("Activity 对应阶段 %s，入参却是 %s", stage, in.Stage)}, nil
	}
	if in.RunID == "" || in.ProjectID == "" {
		return DesignStageResult{State: DesignStageBlocked, Stage: stage,
			Detail: "设计运行缺少 runId 或 projectId"}, nil
	}
	// 设计运行与项目 BRD 同一本账（projects）：走 LogFor 按输入前缀选账本，
	// 再切到主账本——项目资产是跨实例共享的，隔离实例里不能写进自己的前缀账。
	log := a.logOf(Input{Ledger: in.Ledger}).Shared()
	if log == nil {
		return DesignStageResult{}, errors.New("没有可用的账本")
	}
	facts, err := log.Load(ctx, store.ADDesignLedger)
	if err != nil {
		return DesignStageResult{}, err
	}
	runs, err := store.ProjectADDesignRuns(facts, in.ProjectID)
	if err != nil {
		return DesignStageResult{}, err
	}
	run := runs.ADDesignRunOf(in.RunID)
	var brd *store.BRDVersion
	brdText := ""

	if run == nil {
		// 新运行：从 BRD 版本线锁定输入快照。BRD 不存在也要落一条 started，
		// 否则这次运行在账本里完全不存在，连「为什么失败」都读不出来。
		brd, brdText, _, err = a.designBRD(ctx, log, in.ProjectID, in.BRDVersion)
		if err != nil {
			return DesignStageResult{}, err
		}
		initStage := domain.ADDesignStageA
		if in.Mode == domain.ADDesignModePBCDetail {
			initStage = domain.ADDesignStageC
		}
		r := domain.ADDesignRun{
			RunID: in.RunID, ProjectID: in.ProjectID, Scope: in.Scope,
			Mode: in.Mode, UnitID: in.UnitID, PBCID: in.PBCID,
			MacroRunID: in.MacroRunID, AllowSkipPRD: in.AllowSkipPRD,
			SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
			AgentID: designAgentID(in.AgentID), Model: a.designModelName(),
			SkillVersion: domain.ArchitectSkillVersion, SkillDigest: domain.ArchitectSkillDigest,
			Stage: initStage, State: domain.ADDesignStateRunning, At: now(),
		}
		if brd != nil {
			r.BRDVersion, r.BRDDigest = brd.V, domain.ADBRDDigest(brd.Text)
			r.InputFingerprint = domain.ADDesignInputFingerprintWithMode(
				r.BRDDigest, r.Scope, r.Mode, r.SpecVersion, r.SkillDigest, r.Model, r.SourceVersions)
		}
		if _, err := log.AppendOp(ctx, store.ADDesignLedger, in.RunID+"/started",
			store.FactADDesignRunStarted, designAgentID(in.AgentID), r); err != nil {
			return DesignStageResult{}, err
		}
		facts, err = log.Load(ctx, store.ADDesignLedger)
		if err != nil {
			return DesignStageResult{}, err
		}
		if runs, err = store.ProjectADDesignRuns(facts, in.ProjectID); err != nil {
			return DesignStageResult{}, err
		}
		run = runs.ADDesignRunOf(in.RunID)
		if run == nil {
			return DesignStageResult{}, errors.New("设计运行写入后仍读不到")
		}
	}

	// 取消优先于一切：取消之后不再推进任何阶段，也不改写已有事实。
	if run.State == domain.ADDesignStateCanceled {
		return DesignStageResult{State: DesignStageCanceled, Stage: stage, Detail: "运行已取消"}, nil
	}
	// 已收口的运行（done / failed）不再推进；blocked 只允许从它停下的那个阶段继续。
	if run.State == domain.ADDesignStateDone || run.State == domain.ADDesignStateFailed {
		return DesignStageResult{State: DesignStageBlocked, Stage: stage,
			Detail: "运行已结束（" + run.State + "），请重新发起"}, nil
	}
	if run.State == domain.ADDesignStateBlocked && run.Stage != stage {
		return DesignStageResult{State: DesignStageBlocked, Stage: stage,
			Detail: fmt.Sprintf("运行停在阶段 %s，不能直接跑阶段 %s", run.Stage, stage)}, nil
	}

	// 换版保护：落账前重读 BRD 版本与摘要。不符就作废这次运行，绝不覆盖新稿。
	brd, brdText, latest, err := a.designBRD(ctx, log, in.ProjectID, run.Run.BRDVersion)
	if err != nil {
		return DesignStageResult{}, err
	}
	if why := designInputDrift(run, brd, brdText, latest); why != "" {
		return a.voidDesignRun(ctx, log, in, stage, why)
	}

	effectiveMode := strings.TrimSpace(run.Run.Mode)
	if effectiveMode == "" {
		effectiveMode = strings.TrimSpace(in.Mode)
	}
	finalStage := domain.ADDesignFinalStage(effectiveMode)

	// 幂等：这一阶段已经完成过就直接回报结果，不重复调模型、不重复落账。
	if run.StageDone(stage) {
		if stage == finalStage {
			if effectiveMode == domain.ADDesignModePBCDetail && run.Design != nil {
				unitID := pbcDetailUnitID(run, in)
				if err := a.writePBCDetailDraft(ctx, in, unitID, *run.Design, run.Run.SourceVersions); err != nil {
					return DesignStageResult{}, err
				}
			}
			if err := a.finishDesignRun(ctx, log, in, stage, domain.ADDesignStateDone, nil, ""); err != nil {
				return DesignStageResult{}, err
			}
		}
		return DesignStageResult{OK: true, State: DesignStageDone, Stage: stage}, nil
	}

	base := domain.ADContract{}
	if run.Design != nil {
		base = *run.Design
	}
	var pbcCtx *domain.ADPBCDesignContext
	var pbcSrcVers *domain.ADSourceVersions
	pbcUnitID := ""
	if effectiveMode == domain.ADDesignModePBCDetail {
		initBase, pc, sv, uid, blockIss, berr := a.loadPBCDesignContext(ctx, log, in, run, runs, facts, brd, brdText)
		if berr != nil {
			return DesignStageResult{}, berr
		}
		if len(blockIss) > 0 {
			spec0, _ := domain.ADDesignStageSpecOf(stage)
			return a.blockDesignStage(ctx, log, in, stage, spec0, base, blockIss, blockIss[0].Text)
		}
		pbcCtx = pc
		pbcSrcVers = sv
		pbcUnitID = uid
		if run.Design == nil {
			base = initBase
		}
		base.StageScope = domain.ADStageScopePBCDetail
		if pbcSrcVers != nil {
			base.SourceVersions = pbcSrcVers
		}
	}

	spec, _ := domain.ADDesignStageSpecOf(stage)
	var issues []domain.DesignIssue
	corrections := 0
	modelName, tokens := "", 0
	modelAttempts := 0
	var stageMeta stageModelMeta

	if stage == domain.ADDesignStageA {
		// A 阶段不调模型：由确定性解析产出业务事实。模型在这里只会引入编造。
		if brd == nil || brdText == "" {
			return a.blockDesignStage(ctx, log, in, stage, spec, base, []domain.DesignIssue{{
				Code: "BRD_INPUT_MISSING", Path: "brd", Severity: domain.ADSeverityBlock,
				Text: "没有可读取的 BRD 正文，无法做归一",
				Hint: "先保存并确认一版 BRD；设计运行固定的是项目 BRD 的某一版",
			}}, "BRD 正文为空或版本不存在")
		}
		parsed, parseIssues := domain.ParseBRDFacts(brdText, domain.BRDParseOptions{File: brd.V})
		// A 的产出只来自解析器：业务事实五块整体写入，其余块保留 base（恢复重跑时
		// 不应把后面的阶段产物冲掉），最后按写库规则盖上 schemaVersion。
		// 五块的合并统一走 BRDFactsADContract：外部系统单列在 facts.ExternalSystems，
		// 进契约时以 Kind=system 并入 Actors，避免每个调用方各写一遍而漏掉它。
		factContract := domain.BRDFactsADContract(parsed)
		merged := base
		merged.Requirements, merged.Actors = factContract.Requirements, factContract.Actors
		merged.Scenarios, merged.BusinessRules, merged.OpenQuestions = factContract.Scenarios, factContract.BusinessRules, factContract.OpenQuestions
		if len(factContract.PBCs) > 0 {
			merged.PBCs = factContract.PBCs
		}
		merged = domain.StampADSchemaVersion(merged)
		issues = append(parseIssues, domain.ValidateADDesignStage(stage, merged)...)
		if len(domain.BlockingDesignIssues(issues)) > 0 {
			return a.blockDesignStage(ctx, log, in, stage, spec, merged, issues, "BRD 归一有阻断项")
		}
		if err := a.finishDesignStage(ctx, log, in, stage, spec, merged, issues, 0, "", 0, 0); err != nil {
			return DesignStageResult{}, err
		}
		return DesignStageResult{OK: true, State: DesignStageDone, Stage: stage}, nil
	}

	if a.D.DesignModel == nil {
		return a.blockDesignStage(ctx, log, in, stage, spec, base, []domain.DesignIssue{{
			Code: "DESIGN_MODEL_UNAVAILABLE", Path: "model", Severity: domain.ADSeverityBlock,
			Text: "未配置设计模型，阶段 " + stage + " 无法生成",
			Hint: "配置模型网关后再从本阶段重试；已完成的阶段产物保留在账本里",
		}}, "未配置设计模型")
	}

	if stage == domain.ADDesignStageD {
		if split, ok := a.D.DesignModel.(domain.ADStageSplitCapable); ok && split.SupportsStageDSplit() {
			return a.designStageDSplit(ctx, log, in, run, spec, base, pbcCtx)
		}
	}

	allowed := domain.ADDesignStageAllowedBlocks(stage)
	out, err := a.D.DesignModel.Complete(ctx, domain.ADStageInput{
		Run: run.Run, Stage: stage, BRDText: brdText, Base: base, PBCContext: pbcCtx,
	})
	if err != nil {
		attempts, tok := stageModelFailureStats(err)
		modelAttempts += attempts
		tokens += tok
		return a.blockDesignStageWithStats(ctx, log, in, stage, spec, base, []domain.DesignIssue{{
			Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
			Text: "阶段 " + stage + " 调用模型失败：" + err.Error(),
			Hint: "模型网关可用后从本阶段重试；已完成的阶段产物不受影响",
		}}, "调用模型失败", modelName, modelAttempts, tokens)
	}
	modelName, tokens, modelAttempts = accumulateStageModel(modelName, tokens, modelAttempts, out)
	stageMeta.merge(out)
	patch, err := domain.ParseADStageDesign(out.Design)
	if err != nil {
		return a.blockDesignStageWithStats(ctx, log, in, stage, spec, base, []domain.DesignIssue{{
			Code: "DESIGN_OUTPUT_UNPARSABLE", Path: "model.output", Severity: domain.ADSeverityBlock,
			Text: "阶段 " + stage + " 的输出不可解析：" + err.Error(),
			Hint: "按本阶段的输出 Schema 返回 JSON 对象；解析失败不进入下一阶段",
		}}, "模型输出不可解析", modelName, modelAttempts, tokens)
	}
	merged := domain.MergeADDesignStage(base, patch, allowed)
	if stage == domain.ADDesignStageB {
		merged = domain.NormalizeStageBContract(base, merged)
	}
	issues = domain.ValidateADDesignStage(stage, merged)

	// 有界定点修正：只带诊断与目标对象，最多 MaxFixRounds 轮。超限停在 blocked。
	for len(domain.BlockingDesignIssues(issues)) > 0 && corrections < spec.MaxFixRounds {
		corrections++
		req := domain.BuildADStageCorrectionRequest(in.RunID, stage, corrections, merged,
			domain.BlockingDesignIssues(issues))
		if err := a.recordDesignCorrection(ctx, log, in, stage, spec, req, modelName); err != nil {
			return DesignStageResult{}, err
		}
		out, err = a.D.DesignModel.Complete(ctx, domain.ADStageInput{
			Run: run.Run, Stage: stage, BRDText: brdText, Base: merged, PBCContext: pbcCtx,
			Issues: req.Issues, Targets: req.Targets, Attempt: corrections,
		})
		if err != nil {
			attempts, tok := stageModelFailureStats(err)
			modelAttempts += attempts
			tokens += tok
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, merged, []domain.DesignIssue{{
				Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
				Text: fmt.Sprintf("阶段 %s 第 %d 轮修正调用模型失败：%v", stage, corrections, err),
				Hint: "模型网关可用后从本阶段重试；草案已保留",
			}}, fmt.Sprintf("第 %d 轮修正调用模型失败", corrections), modelName, modelAttempts, tokens)
		}
		modelName, tokens, modelAttempts = accumulateStageModel(modelName, tokens, modelAttempts, out)
		stageMeta.merge(out)
		patch, perr := domain.ParseADStageDesign(out.Design)
		if perr != nil {
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, merged, []domain.DesignIssue{{
				Code: "DESIGN_OUTPUT_UNPARSABLE", Path: "model.output", Severity: domain.ADSeverityBlock,
				Text: fmt.Sprintf("阶段 %s 第 %d 轮修正输出不可解析：%v", stage, corrections, perr),
				Hint: "修正轮同样按本阶段输出 Schema 返回 JSON 对象",
			}}, fmt.Sprintf("第 %d 轮修正输出不可解析", corrections), modelName, modelAttempts, tokens)
		}
		merged = domain.MergeADDesignStage(merged, patch, allowed)
		if stage == domain.ADDesignStageB {
			merged = domain.NormalizeStageBContract(base, merged)
		}
		issues = domain.ValidateADDesignStage(stage, merged)
	}

	if len(domain.BlockingDesignIssues(issues)) > 0 {
		return a.blockDesignStageWithStats(ctx, log, in, stage, spec, merged, issues,
			fmt.Sprintf("阶段 %s 经 %d 轮定点修正仍有阻断项", stage, corrections),
			modelName, modelAttempts, tokens)
	}
	if err := a.finishDesignStageWithMeta(ctx, log, in, stage, spec, merged, issues, corrections, modelName, tokens, modelAttempts, stageMeta); err != nil {
		return DesignStageResult{}, err
	}
	if stage == finalStage {
		if effectiveMode == domain.ADDesignModePBCDetail {
			if err := a.writePBCDetailDraft(ctx, in, pbcUnitID, merged, pbcSrcVers); err != nil {
				return DesignStageResult{}, err
			}
		}
		if err := a.finishDesignRun(ctx, log, in, stage, domain.ADDesignStateDone, nil, ""); err != nil {
			return DesignStageResult{}, err
		}
	}
	return DesignStageResult{OK: true, State: DesignStageDone, Stage: stage, Corrections: corrections}, nil
}

// designAgentID 给出运行归口的员工：AD 只归 x-architect。
func designAgentID(in string) string {
	if id := domain.WorkerForArtifact(domain.AD); id != "" && in == "" {
		return id
	}
	if in == "" {
		return "x-architect"
	}
	return in
}

// designModelName 取模型名（模型适配器可选实现 ModelName）。没有就留空：
// 留空表示「判不了」，不拿一个猜的名字冒充运行记录。
func (a *Activities) designModelName() string {
	if a.D.DesignModel == nil {
		return ""
	}
	if n, ok := a.D.DesignModel.(interface{ ModelName() string }); ok {
		return n.ModelName()
	}
	return ""
}

// designBRD 读项目 BRD 的指定版本；version 为空时取当前最新版。
//
// 第二个返回是「当前最新版本号」：换版保护要拿它和运行固定的版本比。
func (a *Activities) designBRD(ctx context.Context, log *store.Store, projectID, version string) (*store.BRDVersion, string, string, error) {
	facts, _, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return nil, "", "", err
	}
	view, err := store.ProjectBRD(facts, projectID)
	if err != nil {
		return nil, "", "", err
	}
	if view == nil || len(view.Vers) == 0 {
		return nil, "", "", nil
	}
	latest := view.V
	var v *store.BRDVersion
	if version == "" {
		v = view.Latest()
	} else {
		v = view.Version(version)
	}
	if v == nil {
		return nil, "", latest, nil
	}
	return v, v.Text, latest, nil
}

// designInputDrift 判这次运行的固定输入是否还成立。返回非空说明要作废。
//
// 判两件事：
//   - 当前最新 BRD 版本是否仍是运行锁定的那一版（换版就作废）；
//   - 锁定那一版的正文摘要是否仍与运行记录一致（悄悄改稿同样作废）。
//
// 只比摘要不比版本号是不够的：同一版本号下改正文是常见的「就地修订」写法。
func designInputDrift(run *store.ADDesignRunView, brd *store.BRDVersion, brdText, latest string) string {
	if latest != "" && run.Run.BRDVersion != "" && latest != run.Run.BRDVersion {
		return fmt.Sprintf("BRD 已从 %s 换到 %s，旧运行作废，不覆盖新稿", run.Run.BRDVersion, latest)
	}
	if brd == nil {
		return "BRD 版本 " + run.Run.BRDVersion + " 已不存在（被删除或替换为其他版本）"
	}
	if d := domain.ADBRDDigest(brdText); run.Run.BRDDigest != "" && d != run.Run.BRDDigest {
		return "BRD 正文摘要与本次运行锁定的不一致（正文被改过），旧运行作废"
	}
	return ""
}

// voidDesignRun 落一条作废收口事实，并回 voided。
func (a *Activities) voidDesignRun(ctx context.Context, log *store.Store, in DesignStageInput,
	stage, why string) (DesignStageResult, error) {
	issues := []domain.DesignIssue{{
		Code: "DESIGN_INPUT_CHANGED", Path: "brd", Severity: domain.ADSeverityBlock,
		Text: why,
		Hint: "按新的 BRD 版本重新发起一次设计运行；旧运行的已完成阶段只作为历史保留",
	}}
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, in.OpID+"/void",
		store.FactADDesignRunFinished, designAgentID(in.AgentID), domain.ADDesignRunResult{
			RunID: in.RunID, ProjectID: in.ProjectID, State: domain.ADDesignStateFailed,
			Stage: stage, At: now(), Voided: true, Issues: issues, Detail: why,
		}); err != nil {
		return DesignStageResult{}, err
	}
	return DesignStageResult{State: DesignStageVoided, Stage: stage, Detail: why}, nil
}

// blockDesignStage 保留「已完成的阶段产物 + 失败阶段诊断」，状态 blocked。
func (a *Activities) blockDesignStage(ctx context.Context, log *store.Store, in DesignStageInput,
	stage string, spec domain.ADDesignStageSpec, design domain.ADContract,
	issues []domain.DesignIssue, detail string) (DesignStageResult, error) {
	return a.blockDesignStageWithStats(ctx, log, in, stage, spec, design, issues, detail, "", 0, 0)
}

// blockDesignStageWithStats 与 blockDesignStage 相同，同时把本轮已消耗的模型调用次数、
// 模型名与累计 tokens 写进失败阶段事实：失败路径也要说明「重问了几次、花了多少」。
func (a *Activities) blockDesignStageWithStats(ctx context.Context, log *store.Store, in DesignStageInput,
	stage string, spec domain.ADDesignStageSpec, design domain.ADContract,
	issues []domain.DesignIssue, detail, model string, modelAttempts, tokens int, subStages ...domain.ADDesignSubStageStat) (DesignStageResult, error) {
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, in.OpID+"/failed",
		store.FactADDesignStageFailed, designAgentID(in.AgentID), domain.ADDesignStageFact{
			RunID: in.RunID, ProjectID: in.ProjectID, Stage: stage, State: "failed",
			At: now(), PromptVersion: spec.PromptVersion, SchemaID: spec.OutputSchema,
			ModelAttempts: modelAttempts, Model: model, Tokens: tokens,
			Issues: issues, Detail: detail, Design: designPtr(design),
			SubStages: subStages,
		}); err != nil {
		return DesignStageResult{}, err
	}
	if err := a.finishDesignRun(ctx, log, in, stage, domain.ADDesignStateBlocked, issues, detail); err != nil {
		return DesignStageResult{}, err
	}
	return DesignStageResult{State: DesignStageBlocked, Stage: stage, Detail: detail}, nil
}

type stageModelMeta struct {
	ConfiguredModel string
	ActualModel     string
	FallbackUsed    bool
	FallbackReason  string
}

func (m *stageModelMeta) merge(out domain.ADStageOutput) {
	if s := strings.TrimSpace(out.ConfiguredModel); s != "" {
		m.ConfiguredModel = s
	}
	if s := strings.TrimSpace(out.ActualModel); s != "" {
		m.ActualModel = s
	} else if s := strings.TrimSpace(out.Model); s != "" {
		m.ActualModel = s
	}
	if out.FallbackUsed {
		m.FallbackUsed = true
		if r := strings.TrimSpace(out.FallbackReason); r != "" {
			m.FallbackReason = r
		}
	}
}

// finishDesignStage 落这一阶段的完成事实（含结束时的累积快照）。
func (a *Activities) finishDesignStage(ctx context.Context, log *store.Store, in DesignStageInput,
	stage string, spec domain.ADDesignStageSpec, design domain.ADContract,
	issues []domain.DesignIssue, corrections int, model string, tokens, modelAttempts int, subStages ...domain.ADDesignSubStageStat) error {
	return a.finishDesignStageWithMeta(ctx, log, in, stage, spec, design, issues, corrections, model, tokens, modelAttempts, stageModelMeta{}, subStages...)
}

func (a *Activities) finishDesignStageWithMeta(ctx context.Context, log *store.Store, in DesignStageInput,
	stage string, spec domain.ADDesignStageSpec, design domain.ADContract,
	issues []domain.DesignIssue, corrections int, model string, tokens, modelAttempts int, meta stageModelMeta, subStages ...domain.ADDesignSubStageStat) error {
	_, err := log.AppendOp(ctx, store.ADDesignLedger, in.OpID,
		store.FactADDesignStageFinished, designAgentID(in.AgentID), domain.ADDesignStageFact{
			RunID: in.RunID, ProjectID: in.ProjectID, Stage: stage, State: "finished",
			At: now(), PromptVersion: spec.PromptVersion, SchemaID: spec.OutputSchema,
			SkillVersion: domain.ArchitectSkillVersion, SkillDigest: domain.ArchitectSkillDigest,
			Corrections: corrections, ModelAttempts: modelAttempts, Model: model,
			ConfiguredModel: meta.ConfiguredModel, ActualModel: meta.ActualModel,
			FallbackUsed: meta.FallbackUsed, FallbackReason: meta.FallbackReason,
			Tokens: tokens,
			Issues: issues, Design: designPtr(design),
			SubStages: subStages,
		})
	return err
}

// stripStageD2Blocks 清空快照中的 D2 块，确保 D1 产物与检查点绝不携带上一轮失败残留的 D2 脏数据。
func stripStageD2Blocks(c domain.ADContract) domain.ADContract {
	c.APIs = nil
	c.APISpecs = nil
	c.Events = nil
	c.EventSpecs = nil
	c.SystemSequences = nil
	c.PBCSequences = nil
	return c
}

// upsertSubStageStat 按实际路由的子步骤（D1 / D2 / D）累加耗时、Token、调用次数与修正轮次，
// 避免统一修正轮把路由到 D1 或整段 D 的开销误记到 D2。
func upsertSubStageStat(stats *[]domain.ADDesignSubStageStat, add domain.ADDesignSubStageStat) {
	if add.SubStage == "" {
		add.SubStage = domain.ADDesignStageD
	}
	for i := range *stats {
		if (*stats)[i].SubStage == add.SubStage {
			(*stats)[i].DurationMs += add.DurationMs
			(*stats)[i].Tokens += add.Tokens
			(*stats)[i].ModelAttempts += add.ModelAttempts
			(*stats)[i].Corrections += add.Corrections
			if add.Model != "" {
				(*stats)[i].Model = add.Model
			}
			if add.State != "" {
				(*stats)[i].State = add.State
			}
			if add.Detail != "" {
				(*stats)[i].Detail = add.Detail
			}
			return
		}
	}
	*stats = append(*stats, add)
}

// designStageDSplit 将 Stage D 内部拆分为确定性子步骤 D1（组件/存储/中间件/部署/物理表/外键/迁移）
// 与 D2（接口/apiSpecs/事件/eventSpecs/时序），最后确定性合并并执行完整 Stage D 校验与有界修正。
//
// 断点续跑：仅在 resumeFrom=D 且检查点中的 D1 块合并到当前最新干净 base 上仍通过 D1 校验时复用，
// 绝不携带旧 D2 脏块或覆盖新版 Stage B/C 产物；修正轮总预算与公开契约 spec.MaxFixRounds 严格一致。
func (a *Activities) designStageDSplit(ctx context.Context, log *store.Store, in DesignStageInput,
	run *store.ADDesignRunView, spec domain.ADDesignStageSpec, base domain.ADContract, pbcCtx *domain.ADPBCDesignContext) (DesignStageResult, error) {
	stage := domain.ADDesignStageD
	d1Allowed := domain.ADDesignStageD1AllowedBlocks()
	d2Allowed := domain.ADDesignStageD2AllowedBlocks()
	allAllowed := domain.ADDesignStageAllowedBlocks(stage)
	fixBudget := spec.MaxFixRounds

	modelName, totalTokens, totalAttempts, totalCorrections := "", 0, 0, 0
	var stageMeta stageModelMeta
	subStats := make([]domain.ADDesignSubStageStat, 0, 3)

	// ---- 子步骤 D1：基础设施与物理数据投影 ----
	cleanBase := stripStageD2Blocks(base)
	d1Merged := cleanBase
	d1AlreadyDone := false
	if in.ResumeFrom == domain.ADDesignStageD && run.StageD1Design != nil {
		// 仅提取检查点中的 D1 允许块合并到当前最新干净 base 上，再用最新 base（含新 PBC/聚合）重验 D1。
		d1Candidate := domain.MergeADDesignStage(cleanBase, *run.StageD1Design, d1Allowed)
		if len(d1Candidate.Components) > 0 && len(d1Candidate.Tables) > 0 &&
			len(domain.BlockingDesignIssues(domain.ValidateADDesignStageD1(d1Candidate))) == 0 {
			d1Merged = d1Candidate
			d1AlreadyDone = true
		}
	}
	if d1AlreadyDone {
		subStats = append(subStats, domain.ADDesignSubStageStat{
			SubStage: domain.ADDesignStageD1, State: "finished", Reused: true,
			Detail: "resumeFrom=D 复用已完成子步骤 D1 产物（组件与物理表）",
		})
	} else {
		d1Start := time.Now()
		d1Model, d1Tok, d1Att, d1Corr := "", 0, 0, 0
		out, err := a.D.DesignModel.Complete(ctx, domain.ADStageInput{
			Run: run.Run, Stage: stage, SubStage: domain.ADDesignStageD1, Base: cleanBase, PBCContext: pbcCtx,
		})
		if err != nil {
			att, tok := stageModelFailureStats(err)
			d1Att += att
			d1Tok += tok
			totalAttempts += d1Att
			totalTokens += d1Tok
			subStats = append(subStats, domain.ADDesignSubStageStat{
				SubStage: domain.ADDesignStageD1, State: "failed", DurationMs: time.Since(d1Start).Milliseconds(),
				Tokens: d1Tok, ModelAttempts: d1Att, Detail: err.Error(),
			})
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, cleanBase, []domain.DesignIssue{{
				Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
				Text: "阶段 D1 调用模型失败：" + err.Error(),
				Hint: "模型网关可用后从阶段 D 重试；已完成的阶段产物不受影响",
			}}, "D1 调用模型失败", modelName, totalAttempts, totalTokens, subStats...)
		}
		d1Model, d1Tok, d1Att = accumulateStageModel(d1Model, d1Tok, d1Att, out)
		stageMeta.merge(out)
		patch, err := domain.ParseADStageDesign(out.Design)
		if err != nil {
			totalAttempts += d1Att
			totalTokens += d1Tok
			modelName = d1Model
			subStats = append(subStats, domain.ADDesignSubStageStat{
				SubStage: domain.ADDesignStageD1, State: "failed", DurationMs: time.Since(d1Start).Milliseconds(),
				Model: d1Model, Tokens: d1Tok, ModelAttempts: d1Att, Detail: err.Error(),
			})
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, cleanBase, []domain.DesignIssue{{
				Code: "DESIGN_OUTPUT_UNPARSABLE", Path: "model.output", Severity: domain.ADSeverityBlock,
				Text: "阶段 D1 的输出不可解析：" + err.Error(),
				Hint: "按 D1 允许块返回 JSON 对象",
			}}, "D1 输出不可解析", modelName, totalAttempts, totalTokens, subStats...)
		}
		d1Merged = domain.MergeADDesignStage(cleanBase, patch, d1Allowed)
		d1Issues := domain.ValidateADDesignStageD1(d1Merged)
		// D1 最多消耗 1 轮（且受共享预算 fixBudget 约束）定点修正，避免带着错误表/组件进入 D2。
		if len(domain.BlockingDesignIssues(d1Issues)) > 0 && totalCorrections < fixBudget {
			d1Corr++
			totalCorrections++
			req := domain.BuildADStageCorrectionRequestForBlocks(in.RunID, stage, totalCorrections, d1Merged,
				domain.BlockingDesignIssues(d1Issues), d1Allowed)
			if err := a.recordDesignCorrection(ctx, log, in, stage, spec, req, d1Model); err != nil {
				return DesignStageResult{}, err
			}
			out, err = a.D.DesignModel.Complete(ctx, domain.ADStageInput{
				Run: run.Run, Stage: stage, SubStage: domain.ADDesignStageD1, Base: d1Merged, PBCContext: pbcCtx,
				Issues: req.Issues, Targets: req.Targets, Attempt: totalCorrections,
			})
			if err != nil {
				att, tok := stageModelFailureStats(err)
				d1Att += att
				d1Tok += tok
				totalAttempts += d1Att
				totalTokens += d1Tok
				modelName = d1Model
				subStats = append(subStats, domain.ADDesignSubStageStat{
					SubStage: domain.ADDesignStageD1, State: "failed", DurationMs: time.Since(d1Start).Milliseconds(),
					Model: d1Model, Tokens: d1Tok, ModelAttempts: d1Att, Corrections: d1Corr, Detail: err.Error(),
				})
				return a.blockDesignStageWithStats(ctx, log, in, stage, spec, d1Merged, []domain.DesignIssue{{
					Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
					Text: fmt.Sprintf("阶段 D1 修正调用模型失败：%v", err),
					Hint: "模型网关可用后从阶段 D 重试；草案已保留",
				}}, "D1 修正调用模型失败", modelName, totalAttempts, totalTokens, subStats...)
			}
			d1Model, d1Tok, d1Att = accumulateStageModel(d1Model, d1Tok, d1Att, out)
			stageMeta.merge(out)
			if p2, perr := domain.ParseADStageDesign(out.Design); perr == nil {
				d1Merged = domain.MergeADDesignStage(d1Merged, p2, d1Allowed)
				d1Issues = domain.ValidateADDesignStageD1(d1Merged)
			} else {
				totalAttempts += d1Att
				totalTokens += d1Tok
				modelName = d1Model
				subStats = append(subStats, domain.ADDesignSubStageStat{
					SubStage: domain.ADDesignStageD1, State: "failed", DurationMs: time.Since(d1Start).Milliseconds(),
					Model: d1Model, Tokens: d1Tok, ModelAttempts: d1Att, Corrections: d1Corr, Detail: perr.Error(),
				})
				return a.blockDesignStageWithStats(ctx, log, in, stage, spec, d1Merged, []domain.DesignIssue{{
					Code: "DESIGN_OUTPUT_UNPARSABLE", Path: "model.output", Severity: domain.ADSeverityBlock,
					Text: fmt.Sprintf("阶段 D1 修正输出不可解析：%v", perr),
					Hint: "按 D1 允许块返回合法 JSON 对象",
				}}, "D1 修正输出不可解析", modelName, totalAttempts, totalTokens, subStats...)
			}
		}
		totalAttempts += d1Att
		totalTokens += d1Tok
		if d1Model != "" {
			modelName = d1Model
		}
		if len(domain.BlockingDesignIssues(d1Issues)) > 0 {
			subStats = append(subStats, domain.ADDesignSubStageStat{
				SubStage: domain.ADDesignStageD1, State: "failed", DurationMs: time.Since(d1Start).Milliseconds(),
				Model: d1Model, Tokens: d1Tok, ModelAttempts: d1Att, Corrections: d1Corr,
				Detail: "D1 仍有阻断项",
			})
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, d1Merged, d1Issues,
				"阶段 D1 校验未通过", modelName, totalAttempts, totalTokens, subStats...)
		}
		subStats = append(subStats, domain.ADDesignSubStageStat{
			SubStage: domain.ADDesignStageD1, State: "finished", DurationMs: time.Since(d1Start).Milliseconds(),
			Model: d1Model, Tokens: d1Tok, ModelAttempts: d1Att, Corrections: d1Corr,
		})
	}

	// ---- 子步骤 D2：接口、事件与业务时序投影 ----
	d2Start := time.Now()
	d2Model, d2Tok, d2Att := "", 0, 0
	out, err := a.D.DesignModel.Complete(ctx, domain.ADStageInput{
		Run: run.Run, Stage: stage, SubStage: domain.ADDesignStageD2, Base: d1Merged, PBCContext: pbcCtx,
	})
	if err != nil {
		att, tok := stageModelFailureStats(err)
		d2Att += att
		d2Tok += tok
		totalAttempts += d2Att
		totalTokens += d2Tok
		subStats = append(subStats, domain.ADDesignSubStageStat{
			SubStage: domain.ADDesignStageD2, State: "failed", DurationMs: time.Since(d2Start).Milliseconds(),
			Tokens: d2Tok, ModelAttempts: d2Att, Detail: err.Error(),
		})
		// 保存干净的 d1Merged（不含 D2 脏块），以便 resumeFrom=D 直接复用 D1、从 D2 续跑。
		return a.blockDesignStageWithStats(ctx, log, in, stage, spec, d1Merged, []domain.DesignIssue{{
			Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
			Text: "阶段 D2 调用模型失败：" + err.Error(),
			Hint: "模型网关可用后通过 resumeFrom=D 续跑，将自动复用 D1 产物并直接重试 D2",
		}}, "D2 调用模型失败", modelName, totalAttempts, totalTokens, subStats...)
	}
	d2Model, d2Tok, d2Att = accumulateStageModel(d2Model, d2Tok, d2Att, out)
	stageMeta.merge(out)
	totalAttempts += d2Att
	totalTokens += d2Tok
	if d2Model != "" {
		modelName = d2Model
	}
	patch2, err := domain.ParseADStageDesign(out.Design)
	if err != nil {
		subStats = append(subStats, domain.ADDesignSubStageStat{
			SubStage: domain.ADDesignStageD2, State: "failed", DurationMs: time.Since(d2Start).Milliseconds(),
			Model: d2Model, Tokens: d2Tok, ModelAttempts: d2Att, Detail: err.Error(),
		})
		return a.blockDesignStageWithStats(ctx, log, in, stage, spec, d1Merged, []domain.DesignIssue{{
			Code: "DESIGN_OUTPUT_UNPARSABLE", Path: "model.output", Severity: domain.ADSeverityBlock,
			Text: "阶段 D2 的输出不可解析：" + err.Error(),
			Hint: "按 D2 允许块返回合法 JSON 对象",
		}}, "D2 输出不可解析", modelName, totalAttempts, totalTokens, subStats...)
	}
	subStats = append(subStats, domain.ADDesignSubStageStat{
		SubStage: domain.ADDesignStageD2, State: "finished", DurationMs: time.Since(d2Start).Milliseconds(),
		Model: d2Model, Tokens: d2Tok, ModelAttempts: d2Att,
	})
	merged := domain.MergeADDesignStage(d1Merged, patch2, d2Allowed)
	issues := domain.ValidateADDesignStage(stage, merged)

	// ---- 统一 Stage D 有界定点修正（与 D1 共享 spec.MaxFixRounds 预算，并按真实 fixSub 记遥测） ----
	cleanD1Checkpoint := func() domain.ADContract {
		cp := domain.MergeADDesignStage(cleanBase, merged, d1Allowed)
		if len(cp.Components) == 0 || len(cp.Tables) == 0 ||
			len(domain.BlockingDesignIssues(domain.ValidateADDesignStageD1(cp))) > 0 {
			upsertSubStageStat(&subStats, domain.ADDesignSubStageStat{
				SubStage: domain.ADDesignStageD1, State: "failed", Detail: "修正轮后 D1 块校验未通过，不复用检查点",
			})
		}
		return cp
	}
	for len(domain.BlockingDesignIssues(issues)) > 0 && totalCorrections < fixBudget {
		totalCorrections++
		fixSub := domain.ADDesignStageDSubStageForIssues(issues)
		fixAllowed := domain.ADDesignStageAllowedBlocksFor(stage, fixSub)
		if len(fixAllowed) == 0 {
			fixAllowed = allAllowed
		}
		statSub := fixSub
		if statSub == "" {
			statSub = domain.ADDesignStageD
		}
		req := domain.BuildADStageCorrectionRequestForBlocks(in.RunID, stage, totalCorrections, merged,
			domain.BlockingDesignIssues(issues), fixAllowed)
		if err := a.recordDesignCorrection(ctx, log, in, stage, spec, req, modelName); err != nil {
			return DesignStageResult{}, err
		}
		fixStart := time.Now()
		out, err = a.D.DesignModel.Complete(ctx, domain.ADStageInput{
			Run: run.Run, Stage: stage, SubStage: fixSub, Base: merged, PBCContext: pbcCtx,
			Issues: req.Issues, Targets: req.Targets, Attempt: totalCorrections,
		})
		if err != nil {
			att, tok := stageModelFailureStats(err)
			totalAttempts += att
			totalTokens += tok
			upsertSubStageStat(&subStats, domain.ADDesignSubStageStat{
				SubStage: statSub, State: "failed", DurationMs: time.Since(fixStart).Milliseconds(),
				Tokens: tok, ModelAttempts: att, Corrections: 1, Detail: err.Error(),
			})
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, cleanD1Checkpoint(), []domain.DesignIssue{{
				Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
				Text: fmt.Sprintf("阶段 D 第 %d 轮修正调用模型失败：%v", totalCorrections, err),
				Hint: "模型网关可用后从阶段 D 重试；已验证的 D1 检查点已保留",
			}}, fmt.Sprintf("第 %d 轮修正调用模型失败", totalCorrections), modelName, totalAttempts, totalTokens, subStats...)
		}
		fixModel, fixTok, fixAtt := accumulateStageModel("", 0, 0, out)
		stageMeta.merge(out)
		totalAttempts += fixAtt
		totalTokens += fixTok
		if fixModel != "" {
			modelName = fixModel
		}
		pFix, perr := domain.ParseADStageDesign(out.Design)
		if perr != nil {
			upsertSubStageStat(&subStats, domain.ADDesignSubStageStat{
				SubStage: statSub, State: "failed", DurationMs: time.Since(fixStart).Milliseconds(),
				Model: fixModel, Tokens: fixTok, ModelAttempts: fixAtt, Corrections: 1, Detail: perr.Error(),
			})
			return a.blockDesignStageWithStats(ctx, log, in, stage, spec, cleanD1Checkpoint(), []domain.DesignIssue{{
				Code: "DESIGN_OUTPUT_UNPARSABLE", Path: "model.output", Severity: domain.ADSeverityBlock,
				Text: fmt.Sprintf("阶段 D 第 %d 轮修正输出不可解析：%v", totalCorrections, perr),
				Hint: "修正轮同样按允许块返回合法 JSON 对象",
			}}, fmt.Sprintf("第 %d 轮修正输出不可解析", totalCorrections), modelName, totalAttempts, totalTokens, subStats...)
		}
		upsertSubStageStat(&subStats, domain.ADDesignSubStageStat{
			SubStage: statSub, State: "finished", DurationMs: time.Since(fixStart).Milliseconds(),
			Model: fixModel, Tokens: fixTok, ModelAttempts: fixAtt, Corrections: 1,
		})
		merged = domain.MergeADDesignStage(merged, pFix, fixAllowed)
		issues = domain.ValidateADDesignStage(stage, merged)
	}

	if len(domain.BlockingDesignIssues(issues)) > 0 {
		failSub := domain.ADDesignStageDSubStageForIssues(issues)
		if failSub == "" {
			failSub = domain.ADDesignStageD2
		}
		upsertSubStageStat(&subStats, domain.ADDesignSubStageStat{
			SubStage: failSub, State: "failed",
			Detail: fmt.Sprintf("经 %d 轮修正仍有阻断项", totalCorrections),
		})
		return a.blockDesignStageWithStats(ctx, log, in, stage, spec, cleanD1Checkpoint(), issues,
			fmt.Sprintf("阶段 D 经 %d 轮定点修正仍有阻断项", totalCorrections),
			modelName, totalAttempts, totalTokens, subStats...)
	}
	if err := a.finishDesignStageWithMeta(ctx, log, in, stage, spec, merged, issues, totalCorrections, modelName, totalTokens, totalAttempts, stageMeta, subStats...); err != nil {
		return DesignStageResult{}, err
	}
	return DesignStageResult{OK: true, State: DesignStageDone, Stage: stage, Corrections: totalCorrections}, nil
}

// recordDesignCorrection 记录一轮定点修正：第几轮、目标对象、允许改的块。
//
// 记它的理由：修正请求本身也是「模型看到了什么」的证据，事后要能回答
// 「这一轮是不是整份重写」。
func (a *Activities) recordDesignCorrection(ctx context.Context, log *store.Store, in DesignStageInput,
	stage string, spec domain.ADDesignStageSpec, req domain.ADStageCorrectionRequest, model string) error {
	_, err := log.AppendOp(ctx, store.ADDesignLedger,
		fmt.Sprintf("%s/correct/%d", in.OpID, req.Attempt),
		store.FactADDesignStageCorrected, designAgentID(in.AgentID), domain.ADDesignStageFact{
			RunID: in.RunID, ProjectID: in.ProjectID, Stage: stage, State: "corrected",
			At: now(), PromptVersion: spec.PromptVersion, SchemaID: spec.OutputSchema,
			Attempt: req.Attempt, TargetIDs: req.Targets, Issues: req.Issues,
			Model: model,
			Detail: fmt.Sprintf("第 %d 轮定点修正：目标 %s，允许改 %s",
				req.Attempt, joinOrDash(req.Targets), joinOrDash(req.AllowedBlocks)),
		})
	return err
}

// finishDesignRun 落运行收口事实。OpID 固定，重复调用不会多写。
func (a *Activities) finishDesignRun(ctx context.Context, log *store.Store, in DesignStageInput,
	stage, state string, issues []domain.DesignIssue, detail string) error {
	_, err := log.AppendOp(ctx, store.ADDesignLedger, in.OpID+"/run/finished",
		store.FactADDesignRunFinished, designAgentID(in.AgentID), domain.ADDesignRunResult{
			RunID: in.RunID, ProjectID: in.ProjectID, State: state, Stage: stage,
			At: now(), Issues: issues, Detail: detail,
		})
	return err
}

func designPtr(c domain.ADContract) *domain.ADContract { return &c }

// stageModelFailureStats 取模型失败携带的尝试次数与累计 tokens；非适配层错误按 1 次计。
func stageModelFailureStats(err error) (attempts, tokens int) {
	var f *domain.ADStageModelFailure
	if errors.As(err, &f) {
		attempts = f.Attempts
		if attempts <= 0 {
			attempts = 1
		}
		return attempts, f.Tokens
	}
	return 1, 0
}

// accumulateStageModel 把一次成功的阶段/修正调用累计进阶段的模型调用计数。
// 旧夹具没有填 Attempts 时按 1 次调用计；Tokens 累加而不是覆盖，保证修正轮与格式
// 重问的消耗都记在阶段事实上。
func accumulateStageModel(model string, tokens, attempts int, out domain.ADStageOutput) (string, int, int) {
	if out.Model != "" {
		model = out.Model
	}
	tokens += out.Tokens
	if out.Attempts > 0 {
		attempts += out.Attempts
	} else {
		attempts++
	}
	return model, tokens, attempts
}

func joinOrDash(xs []string) string {
	if len(xs) == 0 {
		return "（无具体对象）"
	}
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += "、"
		}
		out += x
	}
	return out
}
