package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// 分阶段架构设计运行（Gitee #IL48ZS T3 / 本单阶段 P4）。
//
// 这里定义的是「一次设计运行」的领域语言：运行记录、六个阶段（A–F）、每阶段的
// 规范版本与提示模板版本、输入输出 Schema 标识、以及判定阶段推进的纯函数。
// 它不写账本、不调模型、不取时钟——事实由 internal/store 的重放函数读，
// 模型调用在 internal/wf 的 Activity 里，编排在 Workflow 里。
//
// 三条口径写死在这里，别处不要各写一份：
//   - 阶段按 A→F 固定顺序推进，一次运行的阶段集合不因模型输出而变化；
//   - 每阶段都有自己的提示模板版本常量：模板改了必须换版本号，运行记录才回答得了
//     「这次设计是用哪版规范跑出来的」；
//   - 阶段产出的 schema 版本就是 ADContract 的 schemaVersion（本阶段为 2），
//     不再另造一个「设计 schema 版本」——两套版本号迟早对不上。

// 设计阶段的取值。顺序就是推进顺序，不要按字母另排序。
const (
	ADDesignStageA = "A" // BRD 归一
	ADDesignStageB = "B" // 业务本体与 DDD 战略模型
	ADDesignStageC = "C" // 战术模型
	ADDesignStageD = "D" // 技术投影
	ADDesignStageE = "E" // AT 推导
	ADDesignStageF = "F" // 整体收敛

	// Stage D 内部确定性子步骤（不改变对外 A–F 阶段契约）：
	// D1 产出基础设施与物理数据（组件/存储/中间件/部署/表/索引/约束/迁移），
	// D2 在 D1 快照之上产出接口/apiSpecs/事件/eventSpecs/时序，最后统一合并校验。
	ADDesignStageD1 = "D1"
	ADDesignStageD2 = "D2"
)

// 设计运行的状态。
//
// running 之外的四态都是终态；blocked 不是终态（可以按阶段重试），因此它和
// failed 必须分开：blocked 表示「草案保留、等人工处理」，failed 表示运行本身没跑通
// （模型不可用、输入缺失这类）。canceled 由人取消，作废由换版触发（见 voided）。
const (
	ADDesignStateRunning  = "running"
	ADDesignStateBlocked  = "blocked"
	ADDesignStateDone     = "done"
	ADDesignStateFailed   = "failed"
	ADDesignStateCanceled = "canceled"
)

// 设计范围：系统级、单个 PBC 续写、按变更修订。scope 只决定输入取舍，
// 不改变阶段顺序——三种任务都要走同一套校验闸，否则「续写」就成了绕过校验的后门。
const (
	ADDesignScopeSystem = "system"
	ADDesignScopePBC    = "pbc:"
	ADDesignScopeRevise = "revise"
)

// 两段式设计运行模式（Gitee #IL5UIB）：
//   - macro      项目级默认：仅执行战略层 A + B（拆解 PBC、四色概念模型、限界上下文），不提前编造物理表与南北向接口；
//   - full       兼容快速全量模式：一次跑完 A–F；
//   - pbc_detail PBC 级详细 AD：消费项目宏观 AD + 本 PBC 的 PRD / AT / 可选原型，在单 PBC 边界内执行 C–F。
const (
	ADDesignModeMacro     = "macro"
	ADDesignModeFull      = "full"
	ADDesignModePBCDetail = "pbc_detail"
)

// ADSourceVersions 记录生成 AD 所依据的上游源版本与摘要，用于防脑裂漂移检测（Gitee #IL5UIB）。
type ADSourceVersions struct {
	BRD         string `json:"brd,omitempty"`
	BRDDigest   string `json:"brdDigest,omitempty"`
	MacroRunID  string `json:"macroRunId,omitempty"`
	MacroAD     string `json:"macroAd,omitempty"`
	PRD         string `json:"prd,omitempty"`
	PRDDigest   string `json:"prdDigest,omitempty"`
	AT          string `json:"at,omitempty"`
	ATDigest    string `json:"atDigest,omitempty"`
	Proto       string `json:"proto,omitempty"`
	ProtoDigest string `json:"protoDigest,omitempty"`
	SkipPRD     bool   `json:"skipPrd,omitempty"`
}

// 设计规范版本。改提示模板、校验口径或输出 Schema 含义时同步换版本号。
// 运行记录固定它，历史上跑出来的设计才能复现「当时用的是哪版规范」。
const ADDesignSpecVersion = "ad-spec-2026-12-1"

// 每阶段提示模板版本。与规范版本分开：规范可以不变，模板单独微调；
// 两者都落账，审计时才能分清是「规则换了」还是「说法换了」。
const (
	ADStagePromptVersionA = "a-2026-12-1"
	ADStagePromptVersionB = "b-2026-12-28-4"
	ADStagePromptVersionC = "c-2026-12-22-1"
	ADStagePromptVersionD = "d-2026-12-23-6"
	ADStagePromptVersionE = "e-2026-12-23-1"
	ADStagePromptVersionF = "f-2026-12-20-5"
)

// 每阶段输入/输出 Schema 的稳定标识。这个标识是「模型该按什么形状答」的契约键，
// 不是文件路径：模型网关与回归夹具都按它匹配，换实现不换键。
const (
	ADStageSchemaAIn  = "ad-stage-a-input/v1"
	ADStageSchemaAOut = "ad-stage-a-output/v1"
	ADStageSchemaBIn  = "ad-stage-b-input/v1"
	ADStageSchemaBOut = "ad-stage-b-output/v1"
	ADStageSchemaCIn  = "ad-stage-c-input/v1"
	ADStageSchemaCOut = "ad-stage-c-output/v1"
	ADStageSchemaDIn  = "ad-stage-d-input/v1"
	ADStageSchemaDOut = "ad-stage-d-output/v1"
	ADStageSchemaEIn  = "ad-stage-e-input/v1"
	ADStageSchemaEOut = "ad-stage-e-output/v1"
	ADStageSchemaFIn  = "ad-stage-f-input/v1"
	ADStageSchemaFOut = "ad-stage-f-output/v1"
)

// ADDesignMaxFixRounds 是每阶段允许的定点修正轮数上限。
//
// 两轮的理由：一轮常修不完「一处引用 + 一处归属」，三轮以上基本等于让模型重画，
// 而重画会覆盖已经通过校验的部分。超限停在 blocked，把草案和失败原因交给人。
const ADDesignMaxFixRounds = 2

// ADDesignRun 是一次设计运行的固定输入与当前状态（ad.design.run.started 的载荷）。
//
// 它回答 issue 要求的那几个问题：这次跑的是哪版 BRD、摘要是什么、用的哪版规范、
// 哪版 schema、哪个模型、哪个 Agent。阶段推进后的当前状态在重放视图里，不回头改这条事实。
type ADDesignRun struct {
	RunID     string `json:"runId"`
	ProjectID string `json:"projectId"`
	// Scope 取 ADDesignScope* 之一（pbc:<id> 形如 "pbc:fee"）。
	Scope string `json:"scope"`
	// Mode 取 ADDesignMode*（macro / full / pbc_detail）；空表示历史全量 A–F 运行。
	Mode string `json:"mode,omitempty"`
	// UnitID / PBCID / MacroRunID / AllowSkipPRD / SourceVersions 用于两段式 AD（#IL5UIB）；omitempty 保持旧账本字节不变。
	UnitID         string            `json:"unitId,omitempty"`
	PBCID          string            `json:"pbcId,omitempty"`
	MacroRunID     string            `json:"macroRunId,omitempty"`
	AllowSkipPRD   bool              `json:"allowSkipPrd,omitempty"`
	SourceVersions *ADSourceVersions `json:"sourceVersions,omitempty"`
	// BRDVersion / BRDDigest 是输入快照：跑完核对，换版就作废这次运行。
	BRDVersion string `json:"brdVersion"`
	BRDDigest  string `json:"brdDigest"`
	// SpecVersion 是设计规范版本；SchemaVersion 是目标 ADContract schema 版本。
	SpecVersion   string `json:"specVersion"`
	SchemaVersion int    `json:"schemaVersion"`
	// AgentID 是运行归口的平台员工（AD 归 x-architect），Model 是本次用的模型名。
	AgentID string `json:"agentId"`
	Model   string `json:"model"`
	// SkillVersion / SkillDigest 是这次运行所用架构师技能的内容版本与摘要
	// （Gitee #IL48ZS T9）。omitempty：旧账本没有它们，字节不变。
	//
	// 为什么要单独记：规范版本回答「规则改过没有」，技能版本回答「工作法改过没有」，
	// 两者可能一个变一个不变；只记规范，升级技能后就回答不了「当时用的是哪版说明」。
	SkillVersion string `json:"skillVersion,omitempty"`
	SkillDigest  string `json:"skillDigest,omitempty"`
	// InputFingerprint 固定本次运行的完整输入指纹（BRD 摘要 + 范围 + 规范版本 + 技能摘要 + 模型），
	// 用于跨项目确定性复用已验证的设计快照（#IL5685）。omitempty 保持旧账本重放字节不变。
	InputFingerprint string `json:"inputFingerprint,omitempty"`
	// ReusedFromRunID 非空表示本次运行命中输入指纹并确定性复用了该已完成运行的快照。
	ReusedFromRunID string `json:"reusedFromRunId,omitempty"`
	// Stage 是当前阶段；State 是当前状态。started 里固定为 A / running。
	Stage string `json:"stage"`
	State string `json:"state"`
	At    string `json:"at,omitempty"`
}

// ADDesignStageFact 是阶段事实的载荷（finished / failed / corrected 共用一个形状）。
//
// 为什么共用：三种事实描述的是同一件事的不同结局，页面与审计按 stage + state 读，
// 拆三个几乎相同的结构只会让投影写三遍。Design 只在 finished 上有值。
type ADDesignStageFact struct {
	RunID     string `json:"runId"`
	ProjectID string `json:"projectId"`
	Stage     string `json:"stage"`
	// State 取 finished / failed / corrected；与运行状态不是同一套取值。
	State string `json:"state"`
	At    string `json:"at,omitempty"`
	// PromptVersion / SchemaID 固定这次阶段调用的模板与输出形状。
	PromptVersion string `json:"promptVersion,omitempty"`
	SchemaID      string `json:"schemaId,omitempty"`
	// SkillVersion / SkillDigest 固定这次阶段调用所用的架构师技能版本与摘要
	// （Gitee #IL48ZS T9）。运行记录已经有了，这里再记一次的理由：阶段事实是
	// 「这一阶段实际做了什么」的证据，运行记录被作废、被续跑时它仍要自证。
	SkillVersion string `json:"skillVersion,omitempty"`
	SkillDigest  string `json:"skillDigest,omitempty"`
	// Corrections 是这一阶段实际做过的定点修正轮数。
	Corrections int `json:"corrections,omitempty"`
	// ModelAttempts 是这一阶段模型调用总次数（首次生成、JSON 格式重问与定点修正调用之和）。
	// 与 Corrections 分开：格式重问不是设计修正，但会消耗模型调用，必须可审计。
	ModelAttempts   int    `json:"modelAttempts,omitempty"`
	Model           string `json:"model,omitempty"`
	ConfiguredModel string `json:"configuredModel,omitempty"`
	ActualModel     string `json:"actualModel,omitempty"`
	FallbackUsed    bool   `json:"fallbackUsed,omitempty"`
	FallbackReason  string `json:"fallbackReason,omitempty"`
	Tokens          int    `json:"tokens,omitempty"`
	// Issues 是这一阶段留下的确定性诊断；只有阻断项会导致 failed。
	Issues []DesignIssue `json:"issues,omitempty"`
	// Design 是这一阶段结束时的累积快照（已完成的全部阶段产物）。
	// 只追加不改写：下一阶段在它之上继续加块，不从空白重画。
	Design *ADContract `json:"design,omitempty"`
	// Attempt / TargetIDs 只在 corrected 上有值：第几轮修正、只允许改哪些对象。
	Attempt   int      `json:"attempt,omitempty"`
	TargetIDs []string `json:"targetIds,omitempty"`
	// Detail 是失败/修正的一句话原因，给人看；诊断以 Issues 为准。
	Detail string `json:"detail,omitempty"`
	// SubStages 记录阶段内确定性子步骤（如 Stage D 的 D1 / D2）耗时、token 与尝试次数，
	// 供观测与 resumeFrom=D 断点续跑审计；omitempty 保持旧账本重放字节不变。
	SubStages []ADDesignSubStageStat `json:"subStages,omitempty"`
}

// ADDesignSubStageStat 描述阶段内单个子步骤的可观测统计。
type ADDesignSubStageStat struct {
	SubStage        string `json:"subStage"`
	State           string `json:"state"`
	DurationMs      int64  `json:"durationMs,omitempty"`
	Model           string `json:"model,omitempty"`
	ConfiguredModel string `json:"configuredModel,omitempty"`
	ActualModel     string `json:"actualModel,omitempty"`
	FallbackUsed    bool   `json:"fallbackUsed,omitempty"`
	FallbackReason  string `json:"fallbackReason,omitempty"`
	Tokens          int    `json:"tokens,omitempty"`
	ModelAttempts int    `json:"modelAttempts,omitempty"`
	Corrections   int    `json:"corrections,omitempty"`
	Reused        bool   `json:"reused,omitempty"`
	Detail        string `json:"detail,omitempty"`
}

// ADDesignRunResult 是运行结束事实（ad.design.run.finished）的载荷。
type ADDesignRunResult struct {
	RunID     string `json:"runId"`
	ProjectID string `json:"projectId"`
	// State 取 done / blocked / failed / canceled 之一。
	State string `json:"state"`
	Stage string `json:"stage"`
	At    string `json:"at,omitempty"`
	// Voided 表示这次运行因输入换版被作废：不覆盖新稿，也不声称通过。
	Voided bool          `json:"voided,omitempty"`
	Issues []DesignIssue `json:"issues,omitempty"`
	Detail string        `json:"detail,omitempty"`
}

// ADDesignCancel 是取消事实（ad.design.run.canceled）的载荷。
//
// 取消单独一条事实、而不是直接写一条 run.finished：取消是人的动作，
// 与「跑完了」在审计上不是一回事；重放时先看到取消就不再推进后续阶段。
type ADDesignCancel struct {
	RunID     string `json:"runId"`
	ProjectID string `json:"projectId"`
	Stage     string `json:"stage,omitempty"`
	At        string `json:"at,omitempty"`
	By        string `json:"by,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ADDesignStageSpec 是一个阶段的固定契约：提示模板版本、输入输出 Schema、
// 是否调模型、产出必须非空的块、允许的修正轮数。
type ADDesignStageSpec struct {
	Stage         string
	PromptVersion string
	InputSchema   string
	OutputSchema  string
	// NeedsModel=false 的只有 A：它由确定性解析完成，调模型反而会引入编造。
	NeedsModel bool
	// RequiredBlocks 是这一阶段产出里必须非空的块（JSON 字段名）。
	// 为空表示这一阶段不新增必产块（例如旧版 F 只收敛已有内容）。
	RequiredBlocks []string
	// CarriedBlocks 是更早阶段的必产块：到了这一阶段它们必须仍然在快照里。
	// 这条是「后一阶段不能把前面的设计删掉重画」的确定性闸门。
	CarriedBlocks []string
	MaxFixRounds  int
}

// adDesignStageSpecs 是六个阶段的唯一登记处。新增阶段先想清楚它的输入输出与闸门。
var adDesignStageSpecs = []ADDesignStageSpec{
	{
		Stage: ADDesignStageA, PromptVersion: ADStagePromptVersionA,
		InputSchema: ADStageSchemaAIn, OutputSchema: ADStageSchemaAOut,
		NeedsModel: false,
		// A 的产出是业务事实五块。角色/场景缺失由解析器给警告（材料缺口），
		// 但一条需求都没有就说明没有可下游的东西，属于阻断。
		RequiredBlocks: []string{"requirements"},
		MaxFixRounds:   0,
	},
	{
		Stage: ADDesignStageB, PromptVersion: ADStagePromptVersionB,
		InputSchema: ADStageSchemaBIn, OutputSchema: ADStageSchemaBOut,
		NeedsModel:     true,
		RequiredBlocks: []string{"subdomains", "boundedContexts", "pbcs"},
		CarriedBlocks:  []string{"requirements"},
		MaxFixRounds:   ADDesignMaxFixRounds,
	},
	{
		Stage: ADDesignStageC, PromptVersion: ADStagePromptVersionC,
		InputSchema: ADStageSchemaCIn, OutputSchema: ADStageSchemaCOut,
		NeedsModel:     true,
		RequiredBlocks: []string{"aggregates"},
		CarriedBlocks:  []string{"requirements", "pbcs"},
		MaxFixRounds:   ADDesignMaxFixRounds,
	},
	{
		Stage: ADDesignStageD, PromptVersion: ADStagePromptVersionD,
		InputSchema: ADStageSchemaDIn, OutputSchema: ADStageSchemaDOut,
		NeedsModel:     true,
		RequiredBlocks: []string{"tables", "apis"},
		CarriedBlocks:  []string{"requirements", "pbcs", "aggregates"},
		MaxFixRounds:   ADDesignMaxFixRounds,
	},
	{
		Stage: ADDesignStageE, PromptVersion: ADStagePromptVersionE,
		InputSchema: ADStageSchemaEIn, OutputSchema: ADStageSchemaEOut,
		NeedsModel:     true,
		RequiredBlocks: []string{"useCases", "acceptanceScenarios"},
		CarriedBlocks:  []string{"requirements", "pbcs", "aggregates", "tables"},
		MaxFixRounds:   ADDesignMaxFixRounds,
	},
	{
		Stage: ADDesignStageF, PromptVersion: ADStagePromptVersionF,
		InputSchema: ADStageSchemaFIn, OutputSchema: ADStageSchemaFOut,
		NeedsModel: true,
		// F 不重画既有边界，但必须补齐四类关键决策记录（本阶段 convergence 产物）。
		RequiredBlocks: []string{"decisions"},
		CarriedBlocks:  []string{"requirements", "pbcs", "aggregates", "tables", "useCases"},
		MaxFixRounds:   ADDesignMaxFixRounds,
	},
}

// ADDesignStageOrder 返回阶段顺序（A→F）。返回副本，调用方改不到登记表。
func ADDesignStageOrder() []string {
	out := make([]string, 0, len(adDesignStageSpecs))
	for _, s := range adDesignStageSpecs {
		out = append(out, s.Stage)
	}
	return out
}

// ADDesignStageSpecOf 取一个阶段的固定契约。未知阶段返回 false——调用方必须显式处理，
// 不能拿零值当默认阶段跑下去。
func ADDesignStageSpecOf(stage string) (ADDesignStageSpec, bool) {
	stage = strings.TrimSpace(stage)
	for _, s := range adDesignStageSpecs {
		if s.Stage == stage {
			return s, true
		}
	}
	return ADDesignStageSpec{}, false
}

// ADDesignStagesFrom 返回从某阶段起的阶段序列（含起点）。
//
// 恢复与取消都靠它：从 blocked 的 C 重试就传 C，不会回到 A 重跑，
// 也就不会用新输入重画已经完成并在账本里的 A/B 产物。
func ADDesignStagesFrom(stage string) []string {
	stage = strings.TrimSpace(stage)
	all := ADDesignStageOrder()
	if stage == "" {
		return all
	}
	for i, s := range all {
		if s == stage {
			return append([]string(nil), all[i:]...)
		}
	}
	return nil
}

// ADDesignNextStage 返回下一阶段；F 之后没有下一阶段。
func ADDesignNextStage(stage string) (string, bool) {
	all := ADDesignStageOrder()
	for i, s := range all {
		if s == stage && i+1 < len(all) {
			return all[i+1], true
		}
	}
	return "", false
}

// ADDesignStageRank 返回阶段在 A–F 里的序号（A=0 … F=5）；未知阶段返回 -1。
//
// 差异预览与阶段比较要靠它判「谁在前」：按字母比字母顺序恰好对，但按字符串比
// 大小写或后续加阶段就不成立了，口径必须只有一处。
func ADDesignStageRank(stage string) int {
	for i, s := range ADDesignStageOrder() {
		if s == stage {
			return i
		}
	}
	return -1
}

// ADDesignScopeValid 判范围写法：system / revise / pbc:<id>。
//
// 为什么要求 pbc: 前缀而不是裸 ID：范围要能回答「这是系统级还是某个 PBC」，
// 裸 ID 只能靠「像不像单元名」猜，而单元 ID 与阶段字母、保留字之间没有隔离。
func ADDesignScopeValid(scope string) bool {
	scope = strings.TrimSpace(scope)
	switch {
	case scope == ADDesignScopeSystem, scope == ADDesignScopeRevise:
		return true
	case strings.HasPrefix(scope, ADDesignScopePBC):
		return strings.TrimSpace(strings.TrimPrefix(scope, ADDesignScopePBC)) != ""
	}
	return false
}

// ADDesignModeValid 判模式取值是否在枚举内（空表示按 scope 取默认模式）。
func ADDesignModeValid(mode string) bool {
	switch strings.TrimSpace(mode) {
	case "", ADDesignModeMacro, ADDesignModeFull, ADDesignModePBCDetail:
		return true
	}
	return false
}

// ADDesignModeDefaultForScope 按设计范围返回默认模式：
// pbc:<id> 默认走 pbc_detail（C–F），项目级默认走 macro（A–B 战略拆解）。
func ADDesignModeDefaultForScope(scope string) string {
	if strings.HasPrefix(strings.TrimSpace(scope), ADDesignScopePBC) {
		return ADDesignModePBCDetail
	}
	return ADDesignModeMacro
}

// ADDesignIsProjectRun 判一次运行是否属于项目级设计（排除单 PBC 详细设计），
// 防止单 PBC 运行覆盖项目总览的宏观/全量快照与运行摘要。
func ADDesignIsProjectRun(scope, mode string) bool {
	if strings.TrimSpace(mode) == ADDesignModePBCDetail {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(scope), ADDesignScopePBC) {
		return false
	}
	return true
}

// ADDesignStagesForMode 返回指定模式（及可选 resumeFrom）应执行的阶段序列。
//   - macro：A → B；
//   - pbc_detail：C → D → E → F；
//   - full / ""：A → B → C → D → E → F（保持历史运行完全兼容）。
func ADDesignStagesForMode(mode, resumeFrom string) []string {
	var base []string
	switch strings.TrimSpace(mode) {
	case ADDesignModeMacro:
		base = []string{ADDesignStageA, ADDesignStageB}
	case ADDesignModePBCDetail:
		base = []string{ADDesignStageC, ADDesignStageD, ADDesignStageE, ADDesignStageF}
	default:
		base = ADDesignStageOrder()
	}
	resumeFrom = strings.TrimSpace(resumeFrom)
	if resumeFrom == "" {
		return append([]string(nil), base...)
	}
	for i, s := range base {
		if s == resumeFrom {
			return append([]string(nil), base[i:]...)
		}
	}
	return nil
}

// ADDesignFinalStage 返回该模式的终点阶段：macro 为 B，其余为 F。
func ADDesignFinalStage(mode string) string {
	if strings.TrimSpace(mode) == ADDesignModeMacro {
		return ADDesignStageB
	}
	return ADDesignStageF
}

// ADDesignNextStageForMode 返回该模式下某阶段的下一阶段；已是终点阶段返回 false。
func ADDesignNextStageForMode(mode, stage string) (string, bool) {
	seq := ADDesignStagesForMode(mode, "")
	for i, s := range seq {
		if s == stage && i+1 < len(seq) {
			return seq[i+1], true
		}
	}
	return "", false
}

// ADDesignModeLabel 返回运行模式的中文短名。
func ADDesignModeLabel(mode string) string {
	switch strings.TrimSpace(mode) {
	case ADDesignModeMacro:
		return "项目宏观 AD（A–B 拆解 PBC）"
	case ADDesignModePBCDetail:
		return "PBC 详细 AD（C–F）"
	case ADDesignModeFull:
		return "快速全量 AD（A–F）"
	}
	return ""
}

// ADBRDDigest 是 BRD 正文的输入快照摘要（sha256）。
//
// 只摘要正文，不掺版本号、时间：同一份稿子换了版本标签不算输入变化；
// 反过来，正文改了一个字就必须换摘要，否则「换版保护」拦不住悄悄改稿。
func ADBRDDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ADDesignInputFingerprint 计算一次分阶段设计运行的完整输入指纹（#IL5685）。
//
// 指纹绑定 BRD 正文摘要、设计范围、规范版本、技能摘要与模型名：
// 同一份输入无论在哪个项目发起，指纹逐字节一致；任意一项改变（改 BRD、升技能或换模型）
// 指纹立即变化，不会误复用旧快照。
func ADDesignInputFingerprint(brdDigest, scope, specVersion, skillDigest, model string) string {
	key := strings.Join([]string{
		"v1",
		strings.TrimSpace(brdDigest),
		strings.TrimSpace(scope),
		strings.TrimSpace(specVersion),
		strings.TrimSpace(skillDigest),
		strings.TrimSpace(model),
	}, "|")
	sum := sha256.Sum256([]byte(key))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ADDesignInputFingerprintWithMode 在输入指纹中纳入运行模式与 PBC 上游源摘要（#IL5UIB），
// 防止宏观快照（A–B）与全量快照（A–F）或不同 PRD/AT 版本的 PBC 详细运行互相误复用。
func ADDesignInputFingerprintWithMode(brdDigest, scope, mode, specVersion, skillDigest, model string, src *ADSourceVersions) string {
	m := strings.TrimSpace(mode)
	if (m == "" || m == ADDesignModeFull) && src == nil {
		return ADDesignInputFingerprint(brdDigest, scope, specVersion, skillDigest, model)
	}
	parts := []string{
		"v2",
		strings.TrimSpace(brdDigest),
		strings.TrimSpace(scope),
		m,
		strings.TrimSpace(specVersion),
		strings.TrimSpace(skillDigest),
		strings.TrimSpace(model),
	}
	if src != nil {
		parts = append(parts,
			strings.TrimSpace(src.MacroRunID),
			strings.TrimSpace(src.PRDDigest),
			strings.TrimSpace(src.ATDigest),
			strings.TrimSpace(src.ProtoDigest),
		)
		if src.SkipPRD {
			parts = append(parts, "skipPrd=1")
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ADDesignRunTerminal 判一个状态是否终态（blocked 不是终态：可以按阶段重试）。
func ADDesignRunTerminal(state string) bool {
	switch state {
	case ADDesignStateDone, ADDesignStateFailed, ADDesignStateCanceled:
		return true
	}
	return false
}

// ADDesignRunStateValid 判状态取值是否在枚举内。
func ADDesignRunStateValid(state string) bool {
	switch state {
	case ADDesignStateRunning, ADDesignStateBlocked, ADDesignStateDone,
		ADDesignStateFailed, ADDesignStateCanceled:
		return true
	}
	return false
}
