package domain

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// AD 设计独立评测（Gitee #IL48ZS T11 / 本单阶段 P10）。
//
// 这一层回答「这份设计够不够格拿去构建」，与「设计本身对不对」分开：
//   - 八个维度、权重固定（20/15/15/10/15/10/10/5，合计 100），写成常量表；
//   - 每个维度预先固定核对项，每项有稳定 ID 与判定方式：program 由程序判，
//     review 由独立评审人判。核对项只登记一次（adEvaluationChecks），
//     docs/ad-evaluation.md 逐项抄一份，测试解析文档表格比对，防止文档漂移；
//   - program 项**只读既有判据**：结构/引用读 ValidateADDesignForGate（授权闸与
//     生成闸）与 CodegenBlockingADIssues，阶段判据读 ValidateADDesignStage，
//     AT 覆盖读 ATRiskStatuses / ATTraceRows / ValidateATCoverage，决策记录读
//     ValidateADDecisions / ADDecisionCoverageOf。本文件不新增任何一条结构规则——
//     多写一份规则就是让同一个事实有两个答案。
//   - review 项只能由人给结论；判不了就保持 unknown 并计 0，不按通过比例放过。
//
// 三态与不适用：
//
//	pass    通过（判据无命中，或有明确证据）
//	fail    不通过（带诊断 code/path/text 或缺失对象 ID）
//	unknown 未核实（计 0 分，不进入通过比例的分子，仍占分母）
//	na      不适用（只有 review 项可判，且必须由评审人写理由）
//
// 计分：维度得分 = 权重 ×（该维 pass 项数 / 该维有效项数），有效项 = 非 na。
// 整维全部 na 时该维记 0 分并标 excluded——总分因此达不到 90，这是有意的：
// 判不了的维度不能靠别人补分。展示保留两位小数，通过判定用未取整的原始值。
//
// 阻断与计分是两件事：阻断按「这道设计能不能拿去构建」判（沿用
// GateBlockingIssues / CodegenBlockingADIssues 的口径），与核对项一一对应不是前提。
// 某个阻断码没有对应的计分项时它照样拦构建——否则「把阻断项挪到没有核对项覆盖的
// 代码上」就是一条绕过路径。零阻断是硬条件，不能用总分抵消。
//
// 旧契约不新增要求：schemaVersion<2 的五块契约没有 v2 评测对象，评测只在
// v2 设计上成为构建前置（迁移口径见 docs/ad-evaluation.md「构建前置与迁移」）。

// 判定方式。取值写死：页面、文档与测试都按它匹配。
const (
	ADEvaluationModeProgram = "program"
	ADEvaluationModeReview  = "review"
)

// 单项判定结果。三态 + 不适用。
const (
	ADEvaluationPass    = "pass"
	ADEvaluationFail    = "fail"
	ADEvaluationUnknown = "unknown"
	ADEvaluationNA      = "na"
)

// 评测结论与构建前置的稳定 code。同一判据永远同一个码。
const (
	// CodeADEvaluationRequired 表示 v2 设计还没有任何评测记录。
	CodeADEvaluationRequired = "AD_EVALUATION_REQUIRED"
	// CodeADEvaluationBlocked 表示最新一条评测存在但不通过（分数、阻断、未核实或评审人不完整）。
	CodeADEvaluationBlocked = "AD_EVALUATION_BLOCKED"
	// CodeADEvaluationStale 表示最新一条评测绑定的某份摘要与当前不一致。
	CodeADEvaluationStale = "AD_EVALUATION_STALE"

	// 失效原因（逐份摘要）。页面与测试按它们点名「哪一份变了」。
	CodeEvaluationStaleAD            = "EVAL_STALE_AD"
	CodeEvaluationStaleAT            = "EVAL_STALE_AT"
	CodeEvaluationStaleBRD           = "EVAL_STALE_BRD"
	CodeEvaluationStaleAuthorization = "EVAL_STALE_AUTHORIZATION"

	// 评审人相关。
	CodeEvaluationReviewerMissing         = "EVAL_REVIEWER_MISSING"
	CodeEvaluationReviewerNotSigned       = "EVAL_REVIEWER_NOT_SIGNED"
	CodeEvaluationReviewerNotIndependent  = "EVAL_REVIEWER_NOT_INDEPENDENT"
	CodeEvaluationReviewerSeatInvalid     = "EVAL_REVIEWER_SEAT_INVALID"
	CodeEvaluationVerdictInvalid          = "EVAL_VERDICT_INVALID"
	CodeEvaluationNAReasonMissing         = "EVAL_NA_REASON_MISSING"
	CodeEvaluationCheckUnknown            = "EVAL_CHECK_UNKNOWN"
	CodeEvaluationEvidenceMissing         = "EVAL_EVIDENCE_MISSING"
	CodeEvaluationProgramVerdictSubmitted = "EVAL_PROGRAM_VERDICT_SUBMITTED"

	// 结论原因（不是设计问题，是「为什么这次不通过」）。
	CodeEvaluationScoreBelow    = "EVAL_SCORE_BELOW"
	CodeEvaluationUnknownItems  = "EVAL_UNKNOWN_ITEMS"
	CodeEvaluationBlockingItems = "EVAL_BLOCKING_ITEMS"

	// xArchitectAgentID 是 AD 设计运行的归口 Agent，不能作为评审人落记录。
	xArchitectAgentID = "x-architect"
)

// ADEvaluationDimension 是一个维度的权重与显示名。
type ADEvaluationDimensionSpec struct {
	Key    string
	Label  string
	Weight float64
}

// ADEvaluationDimensions 返回八个维度的固定顺序与权重（合计 100）。
//
// 返回副本：调用方改不到登记表。顺序即页面展示顺序，也是计分顺序。
func ADEvaluationDimensions() []ADEvaluationDimensionSpec {
	out := make([]ADEvaluationDimensionSpec, len(adEvaluationDimensions))
	copy(out, adEvaluationDimensions)
	return out
}

// adEvaluationDimensions 是维度的唯一登记处。权重合计 100（有测试断言）。
var adEvaluationDimensions = []ADEvaluationDimensionSpec{
	{Key: "coverage", Label: "需求覆盖", Weight: 20},
	{Key: "strategic", Label: "战略设计", Weight: 15},
	{Key: "tactical", Label: "战术设计", Weight: 15},
	{Key: "pbc_independence", Label: "PBC 独立性", Weight: 10},
	{Key: "interface_event", Label: "接口与事件", Weight: 15},
	{Key: "physical", Label: "物理模型", Weight: 10},
	{Key: "process", Label: "流程一致性", Weight: 10},
	{Key: "test_trace", Label: "测试追溯", Weight: 5},
}

// adEvaluationSource 是核对项读哪一份既有判据。
type adEvaluationSource string

const (
	// adEvalSourceAuthorize 是授权闸的全部诊断（ValidateADDesignForGate(ADGateAuthorize)）。
	adEvalSourceAuthorize adEvaluationSource = "authorize-gate"
	// adEvalSourceCodegen 是生成闸的全部诊断（带跨单元登记，含落点判据）。
	adEvalSourceCodegen adEvaluationSource = "codegen-gate"
	// 以下四个是阶段判据（ValidateADDesignStage(B/C/D/E)）。
	adEvalSourceStageB adEvaluationSource = "stage-B"
	adEvalSourceStageC adEvaluationSource = "stage-C"
	adEvalSourceStageD adEvaluationSource = "stage-D"
	adEvalSourceStageE adEvaluationSource = "stage-E"
	// adEvalSourceATRisks 是四类高风险与 waiver 的判据（ValidateATRisks）。
	adEvalSourceATRisks adEvaluationSource = "at-risks"
	// adEvalSourceTraceRows 是追溯表（ATTraceRows）。它不是诊断源，判定看 Gaps。
	adEvalSourceTraceRows adEvaluationSource = "at-trace-rows"
	// adEvalSourceDecisions 是决策记录的结构与覆盖判据。
	adEvalSourceDecisions adEvaluationSource = "ad-decisions"
)

// adEvaluationCheck 是一条预先固定的核对项。
//
// Statement 是「一句话判据」，Evidence 是「证据从哪来」；两者都会被文档逐字抄一份，
// 改任何一处都要同步改文档（有测试解析文档比对）。
type adEvaluationCheck struct {
	ID        string
	Dimension string
	Statement string
	Mode      string
	Evidence  string
	// Source 是程序项读哪份判据；review 项为空。
	Source adEvaluationSource
	// Codes 是这条核对项认哪些诊断 code（空表示整份来源的所有诊断）。
	Codes []string
	// Prefixes 是对象路径前缀过滤（空表示不过滤）：一条核对项只认自己那一块。
	Prefixes []string
	// ForceBlocking 把命中项一律记为阻断，即使诊断本身只是 warn 级。
	//
	// 只给「口径上已经升级成阻断」的核对项用（当前只有 ADR-02：四类关键决策缺口）。
	// P9 的确认闸维持 warn 不拦；T11 的评测口径把「关键决策未知」当成不能构建的理由，
	// 所以升级写在这里，而不是回头改诊断的 severity——那会让确认闸跟着一起拦。
	ForceBlocking bool
	// Unjudged 是「这一项为什么判不了」的钩子；返回非空就记 unknown。
	// 只有确实读不到证据时才用——它不能拿来给「写得不符合预期」开脱。
	Unjudged func(c ADContract, ctx *ADEvaluationContext) string
}

// ADEvaluationCheckSpec 是核对项的只读公开发布（页面与文档用它渲染）。
type ADEvaluationCheckSpec struct {
	ID        string `json:"id"`
	Dimension string `json:"dimension"`
	Statement string `json:"statement"`
	Mode      string `json:"mode"`
	Evidence  string `json:"evidence"`
}

// ADEvaluationChecks 返回全部核对项（固定顺序）。
func ADEvaluationChecks() []ADEvaluationCheckSpec {
	out := make([]ADEvaluationCheckSpec, 0, len(adEvaluationChecks))
	for _, c := range adEvaluationChecks {
		out = append(out, ADEvaluationCheckSpec{
			ID: c.ID, Dimension: c.Dimension, Statement: c.Statement, Mode: c.Mode, Evidence: c.Evidence,
		})
	}
	return out
}

// adEvaluationChecks 是核对项的唯一登记处。
//
// 规则只有一条：program 项只读既有判据，不在这里写新规则。新增一条判据要先在
// internal/domain 里落成规则（带稳定 code），再在这里挂一个「读哪条诊断」的核对项。
var adEvaluationChecks = []adEvaluationCheck{
	// ---------- 需求覆盖（20） ----------
	{ID: "COV-01", Dimension: "coverage", Mode: ADEvaluationModeProgram,
		Statement: "需求侧的业务事实对象（需求/参与者/场景/规则/待确认）都有格式合法的稳定 ID",
		Evidence:  "授权闸（ValidateADDesignModel）的 ID_MISSING / ID_MALFORMED / ID_DUPLICATE，路径限 requirements / actors / scenarios / businessRules / openQuestions",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeIDMissing, CodeIDMalformed, CodeIDDuplicate},
		Prefixes:  []string{"requirements", "actors", "scenarios", "businessRules", "openQuestions"}},
	{ID: "COV-02", Dimension: "coverage", Mode: ADEvaluationModeProgram,
		Statement: "每条需求至少被一个用例或验收场景覆盖",
		Evidence:  "ValidateADDesignStage(E) 的 AT_REQUIREMENT_UNCOVERED",
		Source:    adEvalSourceStageE,
		Codes:     []string{CodeRequirementUncovered}},
	{ID: "COV-03", Dimension: "coverage", Mode: ADEvaluationModeProgram,
		Statement: "被业务规则引用的关键需求有验收场景覆盖",
		Evidence:  "ValidateADDesignStage(E)（ValidateATRequirements）的 AT_CRITICAL_REQUIREMENT_UNCOVERED",
		Source:    adEvalSourceStageE,
		Codes:     []string{CodeATCriticalRequirementUncovered}},
	{ID: "COV-04", Dimension: "coverage", Mode: ADEvaluationModeProgram,
		Statement: "没有标记为阻止授权的未决问题",
		Evidence:  "授权闸的 OPEN_QUESTION_BLOCKS_AUTHORIZATION",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeOpenQuestionBlocks}},
	{ID: "COV-05", Dimension: "coverage", Mode: ADEvaluationModeReview,
		Statement: "需求覆盖是否真的对上了 BRD 的业务目标与范围",
		Evidence:  "评审人读 BRD 与 design.requirements / scenarios / acceptanceScenarios"},

	// ---------- 战略设计（15） ----------
	{ID: "STR-01", Dimension: "strategic", Mode: ADEvaluationModeProgram,
		Statement: "领域、子域、限界上下文与上下文映射的引用全部闭合",
		Evidence:  "授权闸的 REF_TARGET_MISSING / RELATION_ENDPOINT_MISSING，路径限 domains / subdomains / boundedContexts / contextMappings",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeRefTargetMissing, CodeRelationEndpointMissing},
		Prefixes:  []string{"domains", "subdomains", "boundedContexts", "contextMappings"}},
	{ID: "STR-02", Dimension: "strategic", Mode: ADEvaluationModeProgram,
		Statement: "每个子域有归属领域、每个 PBC 有归属限界上下文",
		Evidence:  "ValidateADDesignStage(B) 的 SUBDOMAIN_DOMAIN_MISSING / PBC_CONTEXT_MISSING",
		Source:    adEvalSourceStageB,
		Codes:     []string{CodeSubdomainDomainMissing, CodePBCContextMissing}},
	{ID: "STR-03", Dimension: "strategic", Mode: ADEvaluationModeReview,
		Statement: "子域分类与上下文划分在业务上站得住（核心域没被拆错、没把技术组件当领域）",
		Evidence:  "评审人读 design.subdomains / boundedContexts / contextMappings 与 BRD"},

	// ---------- 战术设计（15） ----------
	{ID: "TAC-01", Dimension: "tactical", Mode: ADEvaluationModeProgram,
		Statement: "每个聚合有归属 PBC 与聚合根",
		Evidence:  "ValidateADDesignStage(C) 的 AGGREGATE_PBC_MISSING，以及结构层的 AGGREGATE_ROOT_MISSING",
		Source:    adEvalSourceStageC,
		Codes:     []string{CodeAggregatePBCMissing, CodeAggregateRootMissing}},
	{ID: "TAC-02", Dimension: "tactical", Mode: ADEvaluationModeProgram,
		Statement: "命令、不变量与状态迁移都回指业务规则",
		Evidence:  "ValidateADDesignStage(C) 的 INVARIANT_RULE_MISSING / STATE_TRANSITION_RULE_MISSING",
		Source:    adEvalSourceStageC,
		Codes:     []string{CodeInvariantRuleEmpty, CodeStateTransitionRuleEmpty}},
	{ID: "TAC-03", Dimension: "tactical", Mode: ADEvaluationModeProgram,
		Statement: "实体写了名字就有字段，生成得出领域结构",
		Evidence:  "生成闸（CodegenBlockingADIssues 口径）的 ENTITY_FIELDS_MISSING",
		Source:    adEvalSourceCodegen,
		Codes:     []string{CodeEntityFieldsMissing}},
	{ID: "TAC-04", Dimension: "tactical", Mode: ADEvaluationModeReview,
		Statement: "聚合边界就是一致性边界（哪些不变量必须同事务成立、哪些走最终一致）",
		Evidence:  "评审人读 design.aggregates 与 decisions（aggregate_consistency）"},
	// ADR 维度（Gitee #IL48ZS T11 复核）：ADR 完整性在 T10 里只产出 warn 级诊断，而 T11
	// 的原文要求评审人核对 ADR、docs/adr/0002-adr-in-ad-contract.md 也要求给「ADR 完整性」
	// 一个确定性下限。Issue 原文把八维权重写死，所以 ADR 不单独成维，挂到它语义所属的
	// 已有维度；逐条理由写在 docs/ad-evaluation.md「ADR 核对项为什么挂这两个维度」。
	{ID: "ADR-01", Dimension: "tactical", Mode: ADEvaluationModeProgram,
		Statement: "决策记录本身没有结构问题（ID、类别、状态、取代关系与已接受决策的取舍记录都成立）",
		Evidence:  "ValidateADDecisions 的 ID_MISSING / ID_MALFORMED / ID_DUPLICATE / DECISION_AFFECTS_UNKNOWN / DECISION_SUPERSEDED_UNKNOWN / DECISION_INCOMPLETE / DECISION_STATUS_UNKNOWN / DECISION_KIND_UNKNOWN",
		Source:    adEvalSourceDecisions,
		Codes: []string{CodeIDMissing, CodeIDMalformed, CodeIDDuplicate, CodeDecisionAffectsUnknown,
			CodeDecisionSupersededUnknown, CodeDecisionIncomplete, CodeDecisionStatusUnknown, CodeDecisionKindUnknown}},
	{ID: "ADR-03", Dimension: "tactical", Mode: ADEvaluationModeReview,
		Statement: "关键决策的取舍理由与后果站得住（回指需求或约束，后果说得清）",
		Evidence:  "评审人读 design.decisions（options / choice / rationale / consequences）与 BRD 的需求与约束"},

	// ---------- PBC 独立性（10） ----------
	{ID: "PBC-01", Dimension: "pbc_independence", Mode: ADEvaluationModeProgram,
		Statement: "跨单元依赖只指向已登记单元",
		Evidence:  "生成闸的 DEPENDENCY_UNREGISTERED；读不到单元登记时记 unknown（DEPENDENCY_REGISTRY_UNKNOWN 只提示）",
		Source:    adEvalSourceCodegen,
		Codes:     []string{CodeDependencyUnregistered},
		Unjudged: func(c ADContract, ctx *ADEvaluationContext) string {
			if len(c.Dependencies) == 0 {
				return ""
			}
			if !ctx.RegistryKnown {
				return "读不到单元登记，跨单元依赖是否已登记判不了"
			}
			return ""
		}},
	{ID: "PBC-02", Dimension: "pbc_independence", Mode: ADEvaluationModeProgram,
		Statement: "组件、数据存储与中间件都有归属 PBC 或组件",
		Evidence:  "授权闸的 PBC_RESOURCE_NO_OWNER",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodePBCResourceNoOwner}},
	{ID: "PBC-03", Dimension: "pbc_independence", Mode: ADEvaluationModeReview,
		Statement: "PBC 按业务能力划分，没有跨 PBC 直写库或共享表",
		Evidence:  "评审人读 design.pbcs / tables / datastores 与 decisions（pbc_boundary / data_ownership）"},
	// ADR-02 是四类关键决策的覆盖判据：读 ADDecisionCoverageOf 的 Kinds[*].Missing 与
	// 两条冲突诊断，任一缺口即 fail，并按 T11 的口径升级成阻断（ForceBlocking）。
	// 为什么挂 PBC 独立性：四类里边界与数据所有权就是独立性的内容，另两类（聚合一致性、
	// 同步/异步）在这里一并兜住；拆成四条会让同一个缺口在页面重复出现。
	{ID: "ADR-02", Dimension: "pbc_independence", Mode: ADEvaluationModeProgram,
		Statement: "四类关键决策（PBC 边界 / 聚合一致性 / 同步异步 / 数据所有权）覆盖无缺口，且没有跨 PBC 数据所有权冲突",
		Evidence:  "ADDecisionCoverageOf 的 DECISION_PBC_BOUNDARY_MISSING / DECISION_AGGREGATE_CONSISTENCY_MISSING / DECISION_SYNC_ASYNC_MISSING / DECISION_DATA_OWNERSHIP_MISSING / DECISION_DATA_OWNERSHIP_CONFLICT",
		Source:    adEvalSourceDecisions,
		Codes: []string{CodeDecisionPBCBoundaryMissing, CodeDecisionAggregateConsistencyMissing,
			CodeDecisionSyncAsyncMissing, CodeDecisionDataOwnershipMissing, CodeDecisionOwnershipConflict},
		// 没有可判对象（整份契约连 PBC / 聚合 / 接口 / 表都没有）时不记 unknown：
		// 那时四类决策本来就无从谈起，而这份设计的问题会由阶段闸与其它核对项点名。
		// 覆盖判定不可用时 Kinds[*].Missing 全空、Issues 全空，apply 得到的就是 pass。
		ForceBlocking: true},

	// ---------- 接口与事件（15） ----------
	{ID: "API-01", Dimension: "interface_event", Mode: ADEvaluationModeProgram,
		Statement: "每条接口都标了南北向或东西向",
		Evidence:  "ValidateADDesignStage(D) 的 API_DIRECTION_MISSING",
		Source:    adEvalSourceStageD,
		Codes:     []string{CodeAPIDirectionMissing}},
	{ID: "API-02", Dimension: "interface_event", Mode: ADEvaluationModeProgram,
		Statement: "同一接口键方向不冲突，每条订阅都有发布方",
		Evidence:  "授权闸的 API_DIRECTION_CONFLICT / EVENT_NO_PRODUCER",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeAPIDirectionConflict, CodeEventNoProducer}},
	{ID: "API-03", Dimension: "interface_event", Mode: ADEvaluationModeProgram,
		Statement: "接口与事件写得出来（DTO、错误码含义唯一、事件有方向）",
		Evidence:  "生成闸的 API_DTO_MISSING / API_ERROR_CODE_DUPLICATE / API_ERROR_MEANING_CONFLICT / EVENT_DIRECTION_MISSING",
		Source:    adEvalSourceCodegen,
		Codes:     []string{CodeAPIDTOMissing, CodeAPIErrorDuplicate, CodeAPIErrorMeaningConflict, CodeEventDirectionMissing}},
	{ID: "API-04", Dimension: "interface_event", Mode: ADEvaluationModeReview,
		Statement: "接口与事件的语义覆盖了跨 PBC 协作与外部集成",
		Evidence:  "评审人读 design.apis / apiSpecs / events / eventSpecs 与 decisions（sync_async）"},

	// ---------- 物理模型（10） ----------
	{ID: "PHY-01", Dimension: "physical", Mode: ADEvaluationModeProgram,
		Statement: "每张表关联聚合，且表的 PBC 与聚合的 PBC 一致",
		Evidence:  "授权闸的 TABLE_AGGREGATE_MISSING 与 ValidateADDesignStage(D) 的 TABLE_PBC_MISMATCH",
		Source:    adEvalSourceStageD,
		Codes:     []string{CodeTableAggregateMissing, CodeTablePBCMismatch}},
	{ID: "PHY-02", Dimension: "physical", Mode: ADEvaluationModeProgram,
		Statement: "表的列、索引与约束引用都能解析",
		Evidence:  "授权闸的 REF_TARGET_MISSING / INDEX_COLUMN_UNKNOWN，路径限 tables",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeRefTargetMissing, CodeIndexColumnUnknown},
		Prefixes:  []string{"tables"}},
	{ID: "PHY-03", Dimension: "physical", Mode: ADEvaluationModeReview,
		Statement: "物理模型与数据所有权、迁移与容量约束相符",
		Evidence:  "评审人读 design.tables / columns / indexes / migrations 与 decisions（data_ownership）"},

	// ---------- 流程一致性（10） ----------
	{ID: "PRO-01", Dimension: "process", Mode: ADEvaluationModeProgram,
		Statement: "系统时序与域内时序的消息端点与引用都解析得到",
		Evidence:  "授权闸的 RELATION_ENDPOINT_MISSING / SEQUENCE_REF_UNKNOWN，路径限 systemSequences / pbcSequences",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeRelationEndpointMissing, CodeSequenceRefUnknown},
		Prefixes:  []string{"systemSequences", "pbcSequences"}},
	{ID: "PRO-02", Dimension: "process", Mode: ADEvaluationModeProgram,
		Statement: "追溯边的两端都指向已登记对象",
		Evidence:  "授权闸的 REF_TARGET_MISSING / RELATION_ENDPOINT_MISSING，路径限 traceLinks",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeRefTargetMissing, CodeRelationEndpointMissing},
		Prefixes:  []string{"traceLinks"}},
	{ID: "PRO-03", Dimension: "process", Mode: ADEvaluationModeReview,
		Statement: "时序与活动流跟业务流程一致（步序、参与者、同步异步）",
		Evidence:  "评审人读 design.systemSequences / pbcSequences / activityFlows / useCases"},

	// ---------- 测试追溯（5） ----------
	{ID: "TST-01", Dimension: "test_trace", Mode: ADEvaluationModeProgram,
		Statement: "每条验收场景都回指需求与用例",
		Evidence:  "授权闸（ValidateATCoverage）的 AT_SCENARIO_NO_REFERENCE",
		Source:    adEvalSourceAuthorize,
		Codes:     []string{CodeATScenarioNoReference}},
	{ID: "TST-02", Dimension: "test_trace", Mode: ADEvaluationModeProgram,
		Statement: "四类高风险适用时都有场景覆盖或写法完整的 waiver",
		Evidence:  "ValidateATRisks 的 AT_HIGH_RISK_UNCOVERED / AT_WAIVER_KIND_UNKNOWN / AT_WAIVER_REASON_EMPTY",
		Source:    adEvalSourceATRisks,
		Codes:     []string{CodeATHighRiskUncovered, CodeATWaiverKindUnknown, CodeATWaiverReasonEmpty},
		Unjudged: func(c ADContract, _ *ADEvaluationContext) string {
			if len(c.AcceptanceScenarios) == 0 {
				return "没有任何验收场景，四类高风险是否覆盖判不了"
			}
			return ""
		}},
	{ID: "TST-03", Dimension: "test_trace", Mode: ADEvaluationModeProgram,
		Statement: "追溯表每一行的用例、场景与资源列都没有缺口",
		Evidence:  "ATTraceRows：任一行的 gaps 非空即不通过",
		Source:    adEvalSourceTraceRows,
		Unjudged: func(c ADContract, _ *ADEvaluationContext) string {
			if len(c.Requirements) == 0 {
				return "没有登记需求，追溯表判不了"
			}
			return ""
		}},
	{ID: "TST-04", Dimension: "test_trace", Mode: ADEvaluationModeReview,
		Statement: "验收场景真的验到了业务结果（断言可核对，不是复述步骤）",
		Evidence:  "评审人读 design.acceptanceScenarios 与 BRD 的验收口径"},
}

// ---------- 评测绑定：四份摘要 ----------

// ADEvaluationBinding 是一次评测绑定的四份摘要与两个引用。
//
// 为什么绑摘要而不是版本号：版本号会复用、内容会改（同一版本号在不同时间可以是
// 两份内容），只比版本号会把改动过的内容当成评测过的那一份。
type ADEvaluationBinding struct {
	ADVersion string `json:"adVersion"`
	ADDigest  string `json:"adDigest"`
	// ATDigest 是 AT 正文的摘要（由这份设计确定性渲染，见 RenderATFromDesign）。
	// ATVersion 只作审计：AT 制品版本号不参与判定，摘要才参与。
	ATVersion string `json:"atVersion,omitempty"`
	ATDigest  string `json:"atDigest"`
	// BRD 版本与正文摘要：BRD 换了就要重新评测（需求覆盖的判据跟着换）。
	BRDVersion string `json:"brdVersion,omitempty"`
	BRDDigest  string `json:"brdDigest"`
	// GrantID / AuthorizationDigest 是评测时那一份有效授权；没有授权时为空
	// （允许先评审再授权，两道闸在构建入口各自生效）。
	GrantID             string `json:"grantId,omitempty"`
	AuthorizationDigest string `json:"authorizationDigest,omitempty"`
}

// NewADEvaluationBinding 按当前输入算出绑定摘要（纯函数）。
//
// AD 摘要用 ADStructureDigest——与授权记的是同一个函数，两处口径不可能漂移；
// AT 摘要用 ADBRDDigest 对确定性渲染的 AT 正文求 sha256；BRD 摘要由调用方给
// （它要读另一本账，不在领域层读）。
func NewADEvaluationBinding(c ADContract, adVersion, atVersion, brdVersion, brdDigest string, auth *ADAuthorizationState) ADEvaluationBinding {
	at, _ := RenderATFromDesign(c)
	b := ADEvaluationBinding{
		ADVersion:  strings.TrimSpace(adVersion),
		ADDigest:   ADStructureDigest(NormalizeADContract(c)),
		ATVersion:  strings.TrimSpace(atVersion),
		ATDigest:   ADBRDDigest(at),
		BRDVersion: strings.TrimSpace(brdVersion),
		BRDDigest:  strings.TrimSpace(brdDigest),
	}
	if auth != nil && auth.Authorized {
		b.AuthorizationDigest = strings.TrimSpace(auth.Digest)
		if auth.Auth != nil {
			b.GrantID = strings.TrimSpace(auth.Auth.GrantID)
		}
	}
	return b
}

// ADEvaluationStale 是一处「绑定的摘要和现在对不上」。
type ADEvaluationStale struct {
	// Code 取 EVAL_STALE_AD / AT / BRD / AUTHORIZATION 之一：页面据此点名哪一份变了。
	Code     string `json:"code"`
	Recorded string `json:"recorded,omitempty"`
	Current  string `json:"current,omitempty"`
	// Detail 是给人看的一句话；读不到当前值时写「判不了」而不是编一个值。
	Detail string `json:"detail"`
}

// ADEvaluationStaleness 逐份比对评测绑定的摘要与当前值（纯函数）。
//
// 读不到当前值（Current 为空、Recorded 非空）也算失效：缺证据不放行，与宪法 II
// 「缺比对证据不判绿」同一口径。记录里本来就没有某一项（例如评测时还没有授权）
// 时不判它失效——那不是「变了」，是「当时不需要」。
func ADEvaluationStaleness(rec ADEvaluation, cur ADEvaluationBinding) []ADEvaluationStale {
	b := rec.Binding
	out := []ADEvaluationStale{}
	cmp := func(code, label, recorded, current string) {
		recorded = strings.TrimSpace(recorded)
		current = strings.TrimSpace(current)
		if recorded == "" {
			return
		}
		if current == "" {
			out = append(out, ADEvaluationStale{Code: code, Recorded: recorded,
				Detail: "判不了：当前读不到" + label + "的摘要"})
			return
		}
		if recorded != current {
			out = append(out, ADEvaluationStale{Code: code, Recorded: recorded, Current: current,
				Detail: label + "已变更"})
		}
	}
	cmp(CodeEvaluationStaleAD, "AD 结构", b.ADDigest, cur.ADDigest)
	cmp(CodeEvaluationStaleAT, "AT 正文", b.ATDigest, cur.ATDigest)
	cmp(CodeEvaluationStaleBRD, "BRD 输入", b.BRDDigest, cur.BRDDigest)
	if strings.TrimSpace(b.AuthorizationDigest) != "" {
		// 换了授权（撤销后重新授权）与授权内容变了是同一件事的两种形态：都记同一个
		// code，合并成一条——两条并列会让页面把「授权变了」说两遍。
		before := len(out)
		cmp(CodeEvaluationStaleAuthorization, "授权内容", b.AuthorizationDigest, cur.AuthorizationDigest)
		if strings.TrimSpace(b.GrantID) != "" && strings.TrimSpace(cur.GrantID) != strings.TrimSpace(b.GrantID) {
			detail := "有效授权已更换（" + nonEmpty(cur.GrantID, "当前没有有效授权") + "）"
			if len(out) > before {
				out[len(out)-1].Current = cur.GrantID
				out[len(out)-1].Detail = out[len(out)-1].Detail + "；" + detail
			} else {
				out = append(out, ADEvaluationStale{Code: CodeEvaluationStaleAuthorization,
					Recorded: b.GrantID, Current: cur.GrantID, Detail: detail})
			}
		}
	}
	return out
}

// ---------- 评审人独立性 ----------

// ADEvaluationSeats 是允许落评测记录的人类席位。
func ADEvaluationSeats() []string { return []string{"BA", "PA", "DA", "SA"} }

// ADEvaluationSeatValid 判席位是否是人类席位之一。
func ADEvaluationSeatValid(seat string) bool {
	for _, s := range ADEvaluationSeats() {
		if strings.EqualFold(strings.TrimSpace(seat), s) {
			return true
		}
	}
	return false
}

// ValidateADEvaluationReviewer 判一条评审人记录能不能作为独立评审。
//
// 四条，任何一条不过都拦：
//   - 有姓名或席位（评审人是谁必须能追溯）；
//   - 会话已签名（BFF 的 reqCtx.Signed；未签名会话不是人）；
//   - 席位是 BA / PA / DA / SA（Agent 身份不能落评测记录）；
//   - 评审人不是设计运行的归口 Agent，也不是 x-architect（架构师不可自评放行）。
//
// 为什么把「x-architect」写成兜底：设计运行记录可能读不到（旧账本、另一本账），
// 而 AD 本来就归 x-architect。只看运行记录，读不到时这条独立性判定就等于没有。
func ValidateADEvaluationReviewer(rv ADEvaluationReviewer, designAgentID string) []DesignIssue {
	out := []DesignIssue{}
	add := func(code, path, text, hint string) {
		out = append(out, DesignIssue{Code: code, Path: path, Severity: ADSeverityBlock, Text: text, Hint: hint})
	}
	name := strings.TrimSpace(rv.Name)
	seat := strings.TrimSpace(rv.Seat)
	if name == "" && seat == "" {
		add(CodeEvaluationReviewerMissing, "reviewer", "评测记录没有评审人",
			"评审人是这条记录的署名：姓名/席位与时间由服务端按会话给出，不由请求体自报")
	}
	if !rv.Signed {
		add(CodeEvaluationReviewerNotSigned, "reviewer.signed", "评审人不是已签名的人类席位",
			"未签名会话不能落评测记录；Agent 身份也不能代替评审人")
	}
	if seat != "" && !ADEvaluationSeatValid(seat) {
		add(CodeEvaluationReviewerSeatInvalid, "reviewer.seat",
			fmt.Sprintf("评审席位 %q 不是 BA / PA / DA / SA", seat),
			"席位来自会话；Agent 身份（例如 x-architect）不能作为评审席位")
	}
	lower := strings.ToLower(name)
	designer := strings.ToLower(strings.TrimSpace(designAgentID))
	if lower != "" && (lower == xArchitectAgentID || lower == designer) {
		add(CodeEvaluationReviewerNotIndependent, "reviewer.name",
			fmt.Sprintf("评审人 %q 就是这份设计的产出者，架构师不可自评放行", name),
			"评测要由独立的人做；产出这份设计的运行与它的 Agent 都不能给自己签字")
	}
	if strings.EqualFold(seat, xArchitectAgentID) || (designer != "" && strings.EqualFold(seat, designer)) {
		add(CodeEvaluationReviewerNotIndependent, "reviewer.seat",
			"评审席位是这份设计的产出者，架构师不可自评放行",
			"席位必须是人：BA / PA / DA / SA 之一")
	}
	return out
}

// ---------- 评审人提交的判断 ----------

// ADEvaluationJudgment 是评审人对一个核对项的判断（POST 请求体的一项）。
//
// 只带「判断」：verdict、理由、证据引用、是否阻断、问题对象、修正结果。
// 分数、摘要、独立性、席位都不收——那些从服务端读。
type ADEvaluationJudgment struct {
	CheckID string `json:"checkId"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason,omitempty"`
	// Evidence 是评审人引用的证据（哪条需求、哪份文档、哪个对象）。自由文本，只做留痕。
	Evidence   []string `json:"evidence,omitempty"`
	Objects    []string `json:"objects,omitempty"`
	Blocking   bool     `json:"blocking,omitempty"`
	Correction string   `json:"correction,omitempty"`
}

// ValidateADEvaluationJudgments 校验评审判断（纯函数）。
//
// 返回的诊断分两类：
//   - block：请求本身不成立（不认识的核对项、判定值非法、不适用缺理由、不通过缺证据），
//     调用方不得落事实；
//   - warn：对 program 项提交的判断被忽略（程序项由服务端自己跑），不拦请求但要说清。
func ValidateADEvaluationJudgments(judgments []ADEvaluationJudgment) []DesignIssue {
	byID := map[string]adEvaluationCheck{}
	for _, c := range adEvaluationChecks {
		byID[c.ID] = c
	}
	out := []DesignIssue{}
	for i, j := range judgments {
		path := fmt.Sprintf("judgments[%d]", i)
		id := strings.TrimSpace(j.CheckID)
		spec, ok := byID[id]
		if !ok {
			out = append(out, DesignIssue{Code: CodeEvaluationCheckUnknown, Path: path + ".checkId",
				Severity: ADSeverityBlock, Text: fmt.Sprintf("核对项 %q 不在固定清单里", id),
				Hint: "核对项由服务端清单给出；不认识的 ID 不落记录，避免拼错的结论被当成有效评审"})
			continue
		}
		if spec.Mode == ADEvaluationModeProgram {
			out = append(out, DesignIssue{Code: CodeEvaluationProgramVerdictSubmitted, Path: path,
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("核对项 %s 由程序判定，提交的判断被忽略", id),
				Hint:     "程序项的证据来自既有校验器；评审只对 review 项签字", Refs: idRef(id)})
			continue
		}
		v := strings.TrimSpace(j.Verdict)
		switch v {
		case ADEvaluationPass, ADEvaluationFail, ADEvaluationUnknown, ADEvaluationNA:
		default:
			out = append(out, DesignIssue{Code: CodeEvaluationVerdictInvalid, Path: path + ".verdict",
				Severity: ADSeverityBlock, Text: fmt.Sprintf("核对项 %s 的判定 %q 不认识", id, v),
				Hint: "只认 pass / fail / na / unknown；不给结论就保持 unknown 并计 0", Refs: idRef(id)})
			continue
		}
		reason := strings.TrimSpace(j.Reason)
		if v == ADEvaluationNA && reason == "" {
			out = append(out, DesignIssue{Code: CodeEvaluationNAReasonMissing, Path: path + ".reason",
				Severity: ADSeverityBlock, Text: fmt.Sprintf("核对项 %s 判了不适用，但没有写理由", id),
				Hint: "不适用必须由评审人说明为什么这一类不适用；不写理由等于抹掉一项检查",
				Refs: idRef(id)})
		}
		if v == ADEvaluationFail {
			if reason == "" {
				out = append(out, DesignIssue{Code: CodeEvaluationEvidenceMissing, Path: path + ".reason",
					Severity: ADSeverityBlock, Text: fmt.Sprintf("核对项 %s 判了不通过，但没有写原因", id),
					Hint: "不通过要能复核：写清哪一点不成立", Refs: idRef(id)})
			}
			if len(nonEmptyStrings(j.Evidence)) == 0 && len(nonEmptyStrings(j.Objects)) == 0 {
				out = append(out, DesignIssue{Code: CodeEvaluationEvidenceMissing, Path: path + ".evidence",
					Severity: ADSeverityBlock, Text: fmt.Sprintf("核对项 %s 判了不通过，但没有证据或问题对象", id),
					Hint: "不通过必须带证据引用（文档/对象路径）或缺失的问题对象 ID", Refs: idRef(id)})
			}
		}
	}
	return out
}

// nonEmptyStrings 去空白、去空串，保持顺序。
func nonEmptyStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ---------- 评测记录 ----------

// ADEvaluationContext 是跑评测时读不到的输入（不是契约的一部分）。
type ADEvaluationContext struct {
	// RegistryKnown=false 表示读不到单元登记：跨单元依赖判不了。
	RegistryKnown bool
	Registered    map[string]bool
	// DesignAgentID 是产出这份设计的运行归口 Agent（评审人独立性的比对对象）。
	DesignAgentID string
	// ATVersion 是这次评测对应的 AT 制品版本号（只作审计，不参与判定）。
	ATVersion string
	// BRDVersion / BRDDigest 是评测时的 BRD 输入快照。
	BRDVersion string
	BRDDigest  string
	// 以下四项是设计运行的环境证据（页面与审计要回答「这次设计用什么跑出来的」）。
	SpecVersion  string
	Model        string
	DesignRunID  string
	SkillVersion string
	SkillDigest  string
}

// ADEvaluationReviewer 是评审人记录。
//
// Signed/Seat 由 BFF 按会话填入，请求体自报的一律不采信（见 ValidateADEvaluationReviewer）。
type ADEvaluationReviewer struct {
	Name string `json:"name,omitempty"`
	Seat string `json:"seat,omitempty"`
	At   string `json:"at,omitempty"`
	// Signed 表示这条记录来自一个已签名的会话。不问「谁签的」而问「签没签」：
	// 评审人姓名在会话里还没有主体名（#15 未落地），能确认的最小事实是「这是一个真人席位」。
	Signed bool `json:"signed"`
}

// ADEvaluationItem 是一个核对项的判定结果。
type ADEvaluationItem struct {
	CheckID   string `json:"checkId"`
	Dimension string `json:"dimension"`
	Statement string `json:"statement"`
	Mode      string `json:"mode"`
	Verdict   string `json:"verdict"`
	// Weight 是这一项在维度里的份量：维度得分按「pass 项数 / 有效项数」算，
	// 所以每项等权；这里给出原始分（维度权重 / 有效项数），页面显示「扣了多少分」。
	Weight float64 `json:"weight"`
	// Score 是这一项实际拿到的分；fail / unknown / na 记 0。
	Score float64 `json:"score"`
	// Evidence 是判定依据：程序项是诊断的 code / path / text，评审项是评审人的引用。
	Evidence []string `json:"evidence,omitempty"`
	// Objects 是问题对象（稳定 ID）。
	Objects []string `json:"objects,omitempty"`
	// Reasons：程序项写「为什么是 pass / unknown」，评审项写评审人理由。
	Reason string `json:"reason,omitempty"`
	// Blocking 表示这一项带阻断级诊断（或评审人标了阻断）。
	Blocking bool `json:"blocking,omitempty"`
	// Correction 是修正结果（评审人填）。
	Correction string `json:"correction,omitempty"`
	// Judged 表示这一项的结论来自评审人签字（review 项）；程序项的结论由服务端算出。
	Judged bool `json:"judged,omitempty"`
}

// ADEvaluationDimensionResult 是一个维度的得分。
type ADEvaluationDimensionResult struct {
	Key       string  `json:"key"`
	Label     string  `json:"label"`
	Weight    float64 `json:"weight"`
	Score     float64 `json:"score"`
	Passed    int     `json:"passed"`
	Effective int     `json:"effective"`
	Total     int     `json:"total"`
	// Excluded 表示整维都判了 na：记 0 分且明确标出来。
	Excluded bool `json:"excluded,omitempty"`
}

// ADEvaluation 是一条评测记录（ad.evaluation.recorded 的载荷）。
//
// 记录只追加：重评是再追加一条，旧记录仍可读、可比较。ID 形如 EV-<unit>-<n>。
type ADEvaluation struct {
	Unit   string `json:"unit"`
	CaseID string `json:"caseId"`
	// ID 是这条评测的稳定 ID（撤销/比较都按它）。
	ID string `json:"id"`
	// Binding 是四份摘要：任何一份与当前不一致即失效。
	Binding ADEvaluationBinding `json:"binding"`
	// ADStructure 是评测时的 AD 结构摘要（块计数），便于人一眼看到「评的是什么」。
	ADStructure ADCounts `json:"adStructure"`
	// Provenance 是设计与运行的环境证据：规范版本、模型、设计运行 ID、技能版本与摘要。
	SpecVersion  string               `json:"specVersion,omitempty"`
	Model        string               `json:"model,omitempty"`
	DesignRunID  string               `json:"designRunId,omitempty"`
	SkillVersion string               `json:"skillVersion,omitempty"`
	SkillDigest  string               `json:"skillDigest,omitempty"`
	Reviewer     ADEvaluationReviewer `json:"reviewer"`
	// Items 是逐项结论（全部核对项，顺序固定）。
	Items []ADEvaluationItem `json:"items"`
	// Dimensions 是八维得分（顺序固定）。
	Dimensions []ADEvaluationDimensionResult `json:"dimensions"`
	// Total / TotalRaw：Total 是展示值（两位小数），TotalRaw 是未取整的判定值。
	Total    float64 `json:"total"`
	TotalRaw float64 `json:"totalRaw"`
	// Blocking 是汇总的阻断项（关键诊断）。
	Blocking []ADEvaluationBlocking `json:"blocking"`
	// Unverified 是未知项（计 0 分且必须为空的通过条件）。
	Unverified []string `json:"unverified,omitempty"`
	// Passed 是结论；Reasons 写清不通过是哪一条不满足。
	Passed  bool     `json:"passed"`
	Reasons []string `json:"reasons,omitempty"`
	At      string   `json:"at,omitempty"`
	// Note 是评审备注（请求体唯一自由文本，落账留痕）。
	Note string `json:"note,omitempty"`

	// 以下五项是三轮评测的跨轮字段（Gitee #IL48ZS T13），全部 omitempty：旧账本
	// 没有它们时评测记录的字节一个都不变（与 P10 / T12 的追加同一做法）。
	//
	// CaseKind / CaseTuned 是落记录时按案例登记盖的章（请求体不采信）。为什么要盖章
	// 而不是事后回查登记：登记可以再追加新版本（比如后来才发现这份案例被用过），
	// 而「这一轮当时算不算盲测」是历史事实，不能因为后来的登记改变口径。
	Round        int    `json:"round,omitempty"`
	RegressionOf string `json:"regressionOf,omitempty"`
	CaseVersion  int    `json:"caseVersion,omitempty"`
	CaseKind     string `json:"caseKind,omitempty"`
	CaseTuned    bool   `json:"caseTuned,omitempty"`
}

// ADEvaluationBlocking 是一条被汇总的阻断。
type ADEvaluationBlocking struct {
	// CheckID 是它归属的核对项（可能为空：诊断没有对应的计分项，照样拦构建）。
	CheckID  string   `json:"checkId,omitempty"`
	Code     string   `json:"code"`
	Path     string   `json:"path,omitempty"`
	Text     string   `json:"text"`
	Objects  []string `json:"objects,omitempty"`
	Reviewer string   `json:"reviewer,omitempty"`
	// Program=false 表示它来自评审人对 review 项标的阻断。
	Program bool `json:"program"`
}

// ADEvaluationPassScore 是通过线（满分 100）。
const ADEvaluationPassScore = 90.0

// ADEvaluationID 给一条评测算稳定 ID：EV-<unit>-<n>（n = 已有记录数 + 1）。
func ADEvaluationID(unit string, existing int) string {
	return fmt.Sprintf("EV-%s-%d", strings.TrimSpace(unit), existing+1)
}

// BuildADEvaluation 按程序判据 + 评审人判断算出一条评测记录（纯函数）。
//
// judgments 只影响 review 项；program 项一律由这里现跑既有判据。返回值总是一条
// 完整记录：即使有评审判断不合法（由调用方先用 ValidateADEvaluationJudgments 拦），
// 这里也不会把不合法的项悄悄算成 pass——不认识的核对项记 unknown 并出现在 Unverified。
//
// ctx 可以为零值：读不到单元登记时跨单元依赖记 unknown（判不了，不得分）。
func BuildADEvaluation(unit string, c ADContract, binding ADEvaluationBinding, reviewer ADEvaluationReviewer,
	judgments []ADEvaluationJudgment, ctx ADEvaluationContext) ADEvaluation {
	norm := NormalizeADContract(c)
	j := map[string]ADEvaluationJudgment{}
	for _, x := range judgments {
		j[strings.TrimSpace(x.CheckID)] = x
	}
	src := newADEvalSourceSet(norm, unit, ctx)

	rec := ADEvaluation{
		Unit: unit, Binding: binding, Reviewer: reviewer,
		ADStructure: norm.Counts(), SpecVersion: strings.TrimSpace(ctx.SpecVersion), Model: strings.TrimSpace(ctx.Model),
		DesignRunID: strings.TrimSpace(ctx.DesignRunID), SkillVersion: strings.TrimSpace(ctx.SkillVersion),
		SkillDigest: strings.TrimSpace(ctx.SkillDigest),
	}
	if at := strings.TrimSpace(ctx.ATVersion); at != "" {
		rec.Binding.ATVersion = at
	}

	items := make([]ADEvaluationItem, 0, len(adEvaluationChecks))
	for _, spec := range adEvaluationChecks {
		items = append(items, adEvaluationItemOf(spec, src, j[spec.ID], ctx))
	}
	rec.Items = items
	rec.Dimensions, rec.TotalRaw = adEvaluationScore(items)
	// 评分精度 6 位小数（Gitee #IL48ZS P10-b）：权重按「维度权重 / 有效项数」除出来
	// （10/3 = 3.3333333333333335），全精度值写进账本会被状态组件重编码成 3.333333，
	// 读回哈希就对不上。这里在构造时量化到账本能原样读回的精度：结果稳定、可核对，
	// 且 1e-6 以下的差别不改变判定（通过线 90，判定用 TotalRaw 同一个量化口径）。
	// 账本侧另有写入口自检兜底，见 internal/store/numbers.go。
	rec.TotalRaw = ledgerPrecision(rec.TotalRaw)
	for i := range rec.Dimensions {
		rec.Dimensions[i].Score = ledgerPrecision(rec.Dimensions[i].Score)
	}
	for i := range rec.Items {
		rec.Items[i].Weight = ledgerPrecision(rec.Items[i].Weight)
		rec.Items[i].Score = ledgerPrecision(rec.Items[i].Score)
	}
	rec.Total = math.Round(rec.TotalRaw*100) / 100
	rec.Blocking, rec.Unverified = adEvaluationBlockingOf(items, j)
	rec.Passed, rec.Reasons = adEvaluationVerdict(rec, j, ctx)
	return rec
}

// EvaluationPrecision 是评测评分的显示与落账精度：6 位小数。
//
// 为什么是 6 位：账本背后的状态组件按 6 位小数重编码浮点数（实测 dapr 1.19.2
// + state.redis），写入值只有量化到这个精度，读回才与写入值逐位相同，
// 哈希链才不会被一次合法的写入读坏。文档口径见 docs/ad-evaluation.md。
const EvaluationPrecision = 1_000_000

// ledgerPrecision 把一个评分数值量化到账本能原样读回的精度。
//
// 与 store.QuantizeLedgerNumber 同一算法、同一比例（6 位小数）。领域层不依赖 store，
// 所以各留一份；store 侧有用例钉住两边比例与负零口径一致（TestDomainAndStoreQuantizeAgree）。
func ledgerPrecision(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	q := math.Round(v*EvaluationPrecision) / EvaluationPrecision
	// 负零统一收敛成 0：状态组件把 -0 写成 0（符号丢失），不收敛就与自检口径不一致。
	if q == 0 {
		return 0
	}
	return q
}

// adEvaluationItemOf 判一个核对项。program 项读既有判据，review 项读评审判断。
func adEvaluationItemOf(spec adEvaluationCheck, src *adEvalSourceSet,
	j ADEvaluationJudgment, ctx ADEvaluationContext) ADEvaluationItem {
	item := ADEvaluationItem{CheckID: spec.ID, Dimension: spec.Dimension, Statement: spec.Statement, Mode: spec.Mode}
	if spec.Mode == ADEvaluationModeProgram {
		if spec.Unjudged != nil {
			if why := spec.Unjudged(*src.contract, &ctx); why != "" {
				item.Verdict, item.Reason = ADEvaluationUnknown, why
				return item
			}
		}
		return src.apply(spec, item)
	}
	// review 项：没有判断就是 unknown（未核实不得分）。
	v := strings.TrimSpace(j.Verdict)
	switch v {
	case ADEvaluationPass, ADEvaluationFail, ADEvaluationNA, ADEvaluationUnknown:
	default:
		item.Verdict = ADEvaluationUnknown
		item.Reason = "评审人还没有给结论"
		return item
	}
	item.Verdict = v
	item.Reason = strings.TrimSpace(j.Reason)
	item.Correction = strings.TrimSpace(j.Correction)
	item.Objects = nonEmptyStrings(j.Objects)
	item.Evidence = nonEmptyStrings(j.Evidence)
	item.Blocking = j.Blocking && v == ADEvaluationFail
	item.Judged = true
	return item
}

// adEvaluationSources 一次性跑完四份既有判据再按核对项筛。
//
// 为什么要先跑再筛：同一条诊断会被多条核对项读（例如 REF_TARGET_MISSING 在战略、
// 物理、流程三处各被一条核对项认领，靠路径前缀分开）。每条核对项各自重跑一遍
// 闸会把同一份判定算四次，且两次结果不一致时没人说得清哪个对。
type adEvalSourceSet struct {
	contract *ADContract
	// authorize / codegen 是两道闸的全部诊断（与生成闸同一口径）。
	authorize []DesignIssue
	codegen   []DesignIssue
	// blocking 是「拦生成闸」的那批（GateBlockingIssues 口径）：阻断汇总读它。
	blocking  []DesignIssue
	risk      []DesignIssue
	stageB    []DesignIssue
	stageC    []DesignIssue
	stageD    []DesignIssue
	stageE    []DesignIssue
	trace     []ATTraceRow
	traceOK   bool
	decisions []DesignIssue
	// ids 是这份契约里的稳定 ID 集合：问题对象只认契约里真实存在的 ID。
	// 一次算好，不按诊断重算（一份契约可能命中几十条诊断）。
	ids map[string]bool
}

func newADEvalSourceSet(c ADContract, unit string, ctx ADEvaluationContext) *adEvalSourceSet {
	registered := ctx.Registered
	if registered == nil {
		registered = map[string]bool{}
	}
	codegen := ValidateADDesignForGate(ADGateCodegen, unit, c, registered, ctx.RegistryKnown)
	return &adEvalSourceSet{
		contract:  &c,
		authorize: ValidateADDesignForGate(ADGateAuthorize, unit, c, registered, ctx.RegistryKnown),
		codegen:   codegen,
		blocking:  GateBlockingIssues(ADGateCodegen, codegen),
		risk:      ValidateATRisks(c),
		stageB:    ValidateADDesignStage(ADDesignStageB, c),
		stageC:    ValidateADDesignStage(ADDesignStageC, c),
		stageD:    ValidateADDesignStage(ADDesignStageD, c),
		stageE:    ValidateADDesignStage(ADDesignStageE, c),
		trace:     ATTraceRows(c),
		traceOK:   len(c.Requirements) > 0,
		// 决策来源 = 结构判据 + 覆盖判据：ADR-01 只认前者（Codes 过滤），ADR-02 只认
		// 后者。两份合在一起由每条核对项的 Codes 筛，避免同一个来源跑两遍。
		decisions: sortDesignIssues(append(ValidateADDecisions(c), ADDecisionCoverageOf(c).Issues...)),
		ids:       ADIDSet(c),
	}
}

// issuesOf 取一条核对项要读的那批诊断。
func (s *adEvalSourceSet) issuesOf(spec adEvaluationCheck) []DesignIssue {
	switch spec.Source {
	case adEvalSourceAuthorize:
		return s.authorize
	case adEvalSourceCodegen:
		return s.codegen
	case adEvalSourceStageB:
		return s.stageB
	case adEvalSourceStageC:
		return s.stageC
	case adEvalSourceStageD:
		return s.stageD
	case adEvalSourceStageE:
		return s.stageE
	case adEvalSourceATRisks:
		return s.risk
	case adEvalSourceDecisions:
		return s.decisions
	}
	return nil
}

// adCheckMatches 判一条诊断是不是这条核对项的（code 命中 + 路径前缀命中）。
func adCheckMatches(spec adEvaluationCheck, i DesignIssue) bool {
	codeOK := len(spec.Codes) == 0
	for _, c := range spec.Codes {
		if i.Code == c {
			codeOK = true
			break
		}
	}
	if !codeOK {
		return false
	}
	if len(spec.Prefixes) == 0 {
		return true
	}
	for _, p := range spec.Prefixes {
		if strings.HasPrefix(i.Path, p) {
			return true
		}
	}
	return false
}

// apply 把既有判据的结论落到核对项上。
//
// 判定口径：
//   - 诊断命中且是 block 级（或带 codegen 闸）→ fail，证据原样转述 code / path / text；
//   - 只命中 warn 级 → fail，但不阻断（warning 不拦构建，分数扣掉）；
//   - 没有命中 → pass；
//   - 来源是追溯表 → 逐行看 gaps；没有需求行时 unknown。
//
// 「原样转述」是硬约定：证据里出现的 code 与 text 必须与诊断一字不差——复核的人
// 应当能在同一份诊断清单里找到它，而不是看到评测另写的一句概述。
func (s *adEvalSourceSet) apply(spec adEvaluationCheck, item ADEvaluationItem) ADEvaluationItem {
	if spec.Source == adEvalSourceTraceRows {
		if !s.traceOK {
			item.Verdict, item.Reason = ADEvaluationUnknown, "没有登记需求，追溯表判不了"
			return item
		}
		for _, row := range s.trace {
			if len(row.Gaps) == 0 {
				continue
			}
			item.Evidence = append(item.Evidence, fmt.Sprintf("%s 缺 %s", row.Requirement, strings.Join(row.Gaps, "、")))
			item.Objects = append(item.Objects, firstToken(row.Requirement))
		}
		if len(item.Evidence) > 0 {
			item.Verdict = ADEvaluationFail
			item.Reason = "追溯表有缺口列"
			item.Objects = uniqueStrings(item.Objects)
			return item
		}
		item.Verdict = ADEvaluationPass
		item.Reason = fmt.Sprintf("%d 条需求的用例/场景/资源三列都非空", len(s.trace))
		return item
	}
	hit := false
	blocking := false
	for _, i := range s.issuesOf(spec) {
		if !adCheckMatches(spec, i) {
			continue
		}
		hit = true
		item.Evidence = append(item.Evidence, fmt.Sprintf("%s @ %s：%s", i.Code, i.Path, i.Text))
		// 问题对象优先取诊断自带的 Refs，但只认「契约里真实存在的稳定 ID」：
		// 有的诊断把类别名（permission）、接口键（POST /api/accept）、或找不到的目标
		// （UC-999）塞进 Refs，前两者不是对象、后者不在契约里，都不算可复核的问题对象。
		// 这类诊断与没带 Refs 的诊断一样，回落到路径解析。
		ids := []string{}
		for _, r := range i.Refs {
			r = strings.TrimSpace(r)
			if ADIDWellFormed(r) && s.ids[r] {
				ids = append(ids, r)
			}
		}
		if len(ids) > 0 {
			item.Objects = append(item.Objects, ids...)
		} else if obj := pathObjectLocator(s.contract, i.Path); obj != "" {
			item.Objects = append(item.Objects, obj)
		}
		if i.Severity == ADSeverityBlock || len(i.Blocks) > 0 || spec.ForceBlocking {
			blocking = true
		}
	}
	if !hit {
		item.Verdict = ADEvaluationPass
		item.Reason = "既有判据没有命中"
		return item
	}
	item.Verdict = ADEvaluationFail
	item.Blocking = blocking
	item.Objects = uniqueStrings(item.Objects)
	if spec.ForceBlocking && blocking {
		item.Reason = "命中关键决策缺口（评测口径下按阻断处理）"
	} else if blocking {
		item.Reason = "命中阻断级诊断"
	} else {
		item.Reason = "命中提示级诊断（扣分但不阻断构建）"
	}
	return item
}

// firstToken 取“REQ-001 标题”里的第一个词。
func firstToken(s string) string {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// pathObjectLocator 把诊断路径翻成「问题对象」：能查到稳定 ID 就给 ID，查不到就给定位。
//
// 为什么不另写一套下标解析：adDesignObjects 已经是「契约里有哪些可确认对象、各自的
// 路径与 ID」的唯一出处（确认保护与差异预览都用它）。这里只做两件事：
//   - 沿路径逐段往下，记下「最长且真实存在的对象前缀」：tables[0].aggregateId →
//     tables[0]；decisions[0].affects[0] → decisions[0]（affects 是字符串数组，
//     adDesignObjects 里没有这一段）；tables[0].columns[1].name → tables[0].columns[1]；
//   - 用这个前缀查一次 ID。
//
// 为什么按「存在」收敛而不是按「块名[下标]」的形状一路收到尾：`affects[0]`、
// `requirementIds[0]` 这类字符串数组下标形状与对象段一模一样，只看形状会把对象链
// 带进不存在的对象里，最后既查不到 ID，给出的定位也不是负责的那个对象（复核实测：
// decisions[0].affects[0] 曾返回 decisions[0].affects[0]）。按存在收敛后，结果
// 与 docs/ad-evaluation.md「问题对象怎么取」写的一致。
//
// 整条链上一段都不存在时（例如 atWaivers 不是 adDesignObjects 里的对象），退回
// 「路径里连续的对象形状段」作为定位——总比留空好。查得到对象但没有 ID 时（追溯边）
// 给对象链定位本身。两种取舍都写在 docs/ad-evaluation.md。
func pathObjectLocator(c *ADContract, path string) string {
	chain := adPathChain(path)
	if chain == "" {
		return ""
	}
	if c == nil {
		return chain
	}
	ids := map[string]string{}
	for _, o := range adDesignObjects(c) {
		ids[o.Path] = strings.TrimSpace(o.ID)
	}
	// 逐段累积前缀，只把「adDesignObjects 里存在」的那一段记为当前答案。
	// 第一段就不存在时（例如 atWaivers：它不是可确认对象），把这一段本身当定位——
	// 它是路径里最靠外、也最接近问题的那一层；后面的段一概不看，免得报出一个
	// 越过了不存在对象的路径。
	longest := ""
	stopAt := ""
	for _, seg := range strings.Split(chain, ".") {
		if !adIndexedSegment(seg) {
			break
		}
		if longest == "" {
			longest = seg
		} else {
			longest += "." + seg
		}
		if _, ok := ids[longest]; !ok {
			stopAt = longest
			longest = strings.TrimSuffix(longest, "."+seg)
			break
		}
	}
	if longest == "" {
		if stopAt != "" {
			return stopAt
		}
		return chain
	}
	if id := ids[longest]; id != "" {
		return id
	}
	return longest
}

// adPathChain 取诊断路径里「块名[下标]」连续段的字面写法（只按形状，不查契约）。
//
// 它只用于「整条链上一个对象都不存在」时的兜底定位；真正的对象收敛在
// pathObjectLocator 里按 adDesignObjects 判存在。
func adPathChain(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	chain := ""
	for rest := path; rest != ""; {
		seg, tail, hasDot := strings.Cut(rest, ".")
		if !adIndexedSegment(seg) {
			break
		}
		if chain == "" {
			chain = seg
		} else {
			chain += "." + seg
		}
		if !hasDot {
			break
		}
		rest = tail
	}
	return chain
}

// adIndexedSegment 判一段是不是「块名[下标]」。
func adIndexedSegment(seg string) bool {
	open := strings.IndexByte(seg, '[')
	if open <= 0 || !strings.HasSuffix(seg, "]") {
		return false
	}
	idx := seg[open+1 : len(seg)-1]
	if idx == "" {
		return false
	}
	for _, r := range idx {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// uniqueStrings 去重、去空、保持出现顺序。
func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// ---------- 计分、阻断与结论 ----------

// adEvaluationScore 算八维得分与总分（未取整）。
//
// 维度得分 = 权重 ×（pass 项数 / 有效项数），有效项 = 非 na。有效项为 0（整维 na）
// 时记 0 分并标 excluded：判不了的维度不能靠别人补分。
// unknown 既不在分子也不在 pass 里，但仍在分母里——它把这一维的分摊下去，
// 这正是「未核实不得分」。
func adEvaluationScore(items []ADEvaluationItem) ([]ADEvaluationDimensionResult, float64) {
	dims := make([]ADEvaluationDimensionResult, 0, len(adEvaluationDimensions))
	total := 0.0
	for _, d := range adEvaluationDimensions {
		res := ADEvaluationDimensionResult{Key: d.Key, Label: d.Label, Weight: d.Weight}
		for _, it := range items {
			if it.Dimension != d.Key {
				continue
			}
			res.Total++
			if it.Verdict == ADEvaluationNA {
				continue
			}
			res.Effective++
			if it.Verdict == ADEvaluationPass {
				res.Passed++
			}
		}
		if res.Effective == 0 {
			res.Excluded = true
			res.Score = 0
		} else {
			res.Score = d.Weight * float64(res.Passed) / float64(res.Effective)
		}
		// 每项等权：单项分 = 维度权重 / 有效项数（用于页面显示「扣了多少分」）。
		unit := 0.0
		if res.Effective > 0 {
			unit = d.Weight / float64(res.Effective)
		}
		for i := range items {
			if items[i].Dimension != d.Key {
				continue
			}
			items[i].Weight = unit
			if items[i].Verdict == ADEvaluationPass {
				items[i].Score = unit
			}
		}
		total += res.Score
		dims = append(dims, res)
	}
	return dims, total
}

// adEvaluationBlockingOf 汇总阻断项与未知项。
//
// 阻断来自两处：
//   - program 项命中了阻断级诊断（沿用 GateBlockingIssues / CodegenBlockingADIssues 的口径）；
//   - review 项被评审人标成阻断且判了 fail。
//
// 未知项是全部 verdict=unknown 的核对项：它们必须有人给结论，否则评测不通过。
func adEvaluationBlockingOf(items []ADEvaluationItem, judgments map[string]ADEvaluationJudgment) ([]ADEvaluationBlocking, []string) {
	blocking := []ADEvaluationBlocking{}
	unverified := []string{}
	for _, it := range items {
		if it.Verdict == ADEvaluationUnknown {
			unverified = append(unverified, it.CheckID)
		}
		if !it.Blocking {
			continue
		}
		if it.Mode == ADEvaluationModeReview {
			j := judgments[it.CheckID]
			blocking = append(blocking, ADEvaluationBlocking{
				CheckID: it.CheckID, Code: CodeEvaluationBlockingItems, Path: "review." + it.CheckID,
				Text: nonEmpty(it.Reason, "评审人标记为阻断"), Objects: it.Objects,
				Reviewer: strings.TrimSpace(j.Reason), Program: false,
			})
			continue
		}
		// 程序项：证据是「code @ path：text」，这里拆回结构化字段供页面逐条点名。
		for _, ev := range it.Evidence {
			code, path, text := splitEvidence(ev)
			blocking = append(blocking, ADEvaluationBlocking{
				CheckID: it.CheckID, Code: code, Path: path, Text: text, Objects: it.Objects, Program: true,
			})
		}
	}
	sort.SliceStable(blocking, func(i, j int) bool {
		if blocking[i].Code != blocking[j].Code {
			return blocking[i].Code < blocking[j].Code
		}
		if blocking[i].Path != blocking[j].Path {
			return blocking[i].Path < blocking[j].Path
		}
		return blocking[i].Text < blocking[j].Text
	})
	return blocking, unverified
}

// splitEvidence 把“CODE @ path：text”拆回三段；拆不出时整串当 text。
func splitEvidence(ev string) (code, path, text string) {
	rest, text, ok := strings.Cut(ev, "：")
	if !ok {
		return "", "", ev
	}
	code, path, _ = strings.Cut(rest, " @ ")
	return strings.TrimSpace(code), strings.TrimSpace(path), strings.TrimSpace(text)
}

// adEvaluationVerdict 判这条评测是不是通过，并写清不通过是哪一条。
//
// 四条全过才算通过：总分 ≥ 90、零阻断、零未知、评审人签名齐全且独立。
// 分数用未取整的 TotalRaw 判：展示的 90.00 可能是 89.995 四舍五入来的，
// 那不算过——判定不靠展示值。
func adEvaluationVerdict(rec ADEvaluation, judgments map[string]ADEvaluationJudgment, ctx ADEvaluationContext) (bool, []string) {
	reasons := []string{}
	passed := true
	if rec.TotalRaw < ADEvaluationPassScore {
		passed = false
		reasons = append(reasons, fmt.Sprintf("%s：总分 %.4f 低于 %.0f", CodeEvaluationScoreBelow, rec.TotalRaw, ADEvaluationPassScore))
	}
	if len(rec.Blocking) > 0 {
		passed = false
		first := rec.Blocking[0]
		reasons = append(reasons, fmt.Sprintf("%s：%d 处阻断（首条 %s @ %s）",
			CodeEvaluationBlockingItems, len(rec.Blocking), first.Code, first.Path))
	}
	if len(rec.Unverified) > 0 {
		passed = false
		reasons = append(reasons, fmt.Sprintf("%s：%d 项未核实（%s）",
			CodeEvaluationUnknownItems, len(rec.Unverified), strings.Join(rec.Unverified, "、")))
	}
	if issues := ValidateADEvaluationReviewer(rec.Reviewer, ctx.DesignAgentID); len(issues) > 0 {
		passed = false
		for _, i := range issues {
			reasons = append(reasons, fmt.Sprintf("%s：%s", i.Code, i.Text))
		}
	}
	if passed {
		return true, nil
	}
	return false, reasons
}

// ---------- 构建前置 ----------

// ADEvaluationGate 是「生成入口能不能放行」的结论。
//
// 三个输入：当前有效授权、评测记录（该单元全部，按账本顺序）、当前外层输入。
// 判定只写在这一个函数里：BFF、Workflow、pipeline 都调它，不各判一遍。
type ADEvaluationGate struct {
	// Applicable=false 表示这道闸不适用（旧单元或没有 v2 设计），按迁移口径放行。
	Applicable bool `json:"applicable"`
	// Passed 表示放行；false 时 Block 写清原因（稳定 code + 一句话）。
	Passed bool         `json:"passed"`
	Block  *DesignIssue `json:"block,omitempty"`
	// Record 是通过时用的那条记录（页面显示「依据哪条评测」）。
	Record *ADEvaluation `json:"record,omitempty"`
	// Stale 是失效原因（逐份摘要）；不通过且原因是失效时它非空。
	Stale []ADEvaluationStale `json:"stale,omitempty"`
	// Detail 是一句话结论（页面横幅直接显示）。
	Detail string `json:"detail,omitempty"`
}

// ADEvaluationRequired 判一版设计要不要评测。
//
// 口径（迁移权衡写在 docs/ad-evaluation.md）：
//   - schemaVersion ≥ 2 的 v2 设计必须评测；旧五块契约（0/1）不新增要求。
//     否则所有存量单元一夜之间无法构建，而它们的构建路径本来就不经过 v2 判据。
//   - 没有结构（nil）时也不适用：没有可评的对象，由授权闸说「没有可授权的对象」。
func ADEvaluationRequired(c *ADContract) bool {
	return c != nil && EffectiveADSchemaVersion(*c) >= ADContractSchemaVersion
}

// ADGenerationGate 是生成入口的唯一判据：授权结论 + 评测结论，一次给出。
//
// 为什么把两者合在这里而不是让三个调用方各拼一次：授权与评测算的是同一件事的
// 两半分（「这一版被授权了吗」与「这一版够格吗」），拼错一处就会出现「BFF 拦、
// Workflow 放」这种同一份账两种结论。BFF、Workflow、pipeline 都调用本函数。
//
// 返回顺序固定：先授权（没有授权就没有可评测的对象），再评测。
func ADGenerationGate(auth *ADAuthorizationState, c *ADContract, records []ADEvaluation, cur ADEvaluationBinding) *DesignIssue {
	if auth != nil {
		if block := ADGenerationBlock(*auth); block != nil {
			return block
		}
	}
	if gate := ADEvaluationBuildGate(c, records, cur); !gate.Passed {
		return gate.Block
	}
	return nil
}

// ADEvaluationBuildGate 是构建前的唯一判据。
//
// records 是该单元全部评测事实（账本顺序）；取最后一条——重评就是再追加一条，
// 后一条取代前一条，与授权的「只有最近一条算数」同一口径。
// 判定顺序（每一步都能点名）：
//  1. 不适用 → 放行；
//  2. 一条记录都没有 → AD_EVALUATION_REQUIRED；
//  3. 最后一条已失效 → AD_EVALUATION_STALE（逐份摘要说明哪一份变了）；
//  4. 最后一条不通过 → AD_EVALUATION_BLOCKED（分数/阻断/未核实/评审人）。
//
// 注意第 2 步：**不回头找「更早一条通过的记录」**。旧记录在失效那一刻就已经不是
// 对当前内容的背书，翻出它等于让「改完之后还能用旧评测」成真。
func ADEvaluationBuildGate(c *ADContract, records []ADEvaluation, cur ADEvaluationBinding) ADEvaluationGate {
	if !ADEvaluationRequired(c) {
		return ADEvaluationGate{Applicable: false, Passed: true, Detail: "不适用：旧五块契约不要求评测"}
	}
	if len(records) == 0 {
		return ADEvaluationGate{Applicable: true, Passed: false, Block: &DesignIssue{
			Code: CodeADEvaluationRequired, Path: "evaluation", Severity: ADSeverityBlock,
			Text:   "这一版 v2 设计还没有评测记录，不能构建",
			Hint:   "先在「评测」分区落一条评审记录：程序项由服务端跑，review 项由独立评审人签字",
			Blocks: adGateAllBlocking(),
		}, Detail: "不可构建：还没有评测记录"}
	}
	last := records[len(records)-1]
	stale := ADEvaluationStaleness(last, cur)
	if len(stale) > 0 {
		parts := make([]string, 0, len(stale))
		for _, s := range stale {
			parts = append(parts, s.Code+"："+s.Detail)
		}
		return ADEvaluationGate{Applicable: true, Passed: false, Stale: stale,
			Block: &DesignIssue{
				Code: CodeADEvaluationStale, Path: "evaluation." + last.ID, Severity: ADSeverityBlock,
				Text: "评测已失效：" + strings.Join(parts, "；"),
				Hint: "评测绑定的是当时的 AD / AT / BRD / 授权摘要；任何一份变了都要重新评测",
				Refs: idRef(last.ID), Blocks: adGateAllBlocking(),
			},
			Detail: "不可构建：评测失效（" + stale[0].Code + "）"}
	}
	if !last.Passed {
		reason := "评测不通过"
		if len(last.Reasons) > 0 {
			reason = last.Reasons[0]
		}
		return ADEvaluationGate{Applicable: true, Passed: false, Record: &last,
			Block: &DesignIssue{
				Code: CodeADEvaluationBlocked, Path: "evaluation." + last.ID, Severity: ADSeverityBlock,
				Text: "评测不通过：" + reason,
				Hint: "总分 ≥ 90、零阻断、零未核实、评审人签名齐全且独立，四条全过才能构建",
				Refs: idRef(last.ID), Blocks: adGateAllBlocking(),
			},
			Detail: "不可构建：" + reason}
	}
	rec := last
	return ADEvaluationGate{Applicable: true, Passed: true, Record: &rec,
		Detail: fmt.Sprintf("可构建：%.2f 分，零阻断（评测 %s）", last.Total, last.ID)}
}

// ---------- 评测记录的只读投影辅助 ----------

// ADEvaluationView 是页面读的评测视图：清单 + 记录 + 结论。
type ADEvaluationView struct {
	Unit string `json:"unit"`
	// Available=false 表示这一版设计没有可评测的对象：页面显示「判不了」，
	// 不显示 0 分（0 分是「评过了，不及格」，与「评不了」是两件事）。
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Checks 是固定核对项（页面渲染清单与证据来源，不用内置一份文案）。
	Checks []ADEvaluationCheckSpec `json:"checks"`
	// Dimensions 是维度权重（页面显示权重与总分构成）。
	Dimensions []ADEvaluationDimensionSpec `json:"dimensions"`
	// Record 是最新一条评测（没有时为 nil）。
	Record *ADEvaluation `json:"record,omitempty"`
	// History 是全部评测记录（账本顺序，最新的在最后）。
	History []ADEvaluation `json:"history"`
	// Gate 是「现在能不能构建」的结论（大字横幅读它）。
	Gate ADEvaluationGate `json:"gate"`
	// Judgments 是下一次提交要填的 review 项现状（未知项逐项填写用）。
	Judgments []ADEvaluationJudgment `json:"judgments"`
	// Unjudged 是尚未有结论的 review 项（页面高亮）。
	Unjudged []string `json:"unjudged,omitempty"`
	// ATVersion / BRDVersion 是这次视图对齐的输入版本（写记录时原样回传）。
	ATVersion  string `json:"atVersion,omitempty"`
	BRDVersion string `json:"brdVersion,omitempty"`
	// ATAvailable=false 表示这一版设计渲染不出 AT（没有验收场景），
	// 追溯与风险的 program 项据此判不了。
	ATAvailable bool `json:"atAvailable"`
}

// BuildADEvaluationView 组装页面视图（纯函数）。
//
// cur 是当前的绑定摘要：Gate 用它判失效。records 按账本顺序给。
func BuildADEvaluationView(unit string, records []ADEvaluation, cur ADEvaluationBinding, c *ADContract) ADEvaluationView {
	v := ADEvaluationView{
		Unit: unit, Checks: ADEvaluationChecks(), Dimensions: ADEvaluationDimensions(),
		History: records, ATVersion: cur.ATVersion, BRDVersion: cur.BRDVersion,
	}
	if v.History == nil {
		v.History = []ADEvaluation{}
	}
	if len(records) > 0 {
		last := records[len(records)-1]
		v.Record = &last
	}
	v.Gate = ADEvaluationBuildGate(c, records, cur)
	v.ATAvailable = c != nil && len(c.AcceptanceScenarios) > 0
	// 下一次提交的初值：全部 review 项都是 unknown（评审人逐项给结论）。
	for _, spec := range adEvaluationChecks {
		if spec.Mode != ADEvaluationModeReview {
			continue
		}
		v.Judgments = append(v.Judgments, ADEvaluationJudgment{CheckID: spec.ID, Verdict: ADEvaluationUnknown})
		if v.Record != nil {
			for _, it := range v.Record.Items {
				if it.CheckID == spec.ID && it.Judged {
					v.Judgments[len(v.Judgments)-1] = ADEvaluationJudgment{
						CheckID: spec.ID, Verdict: it.Verdict, Reason: it.Reason,
						Evidence: it.Evidence, Objects: it.Objects, Blocking: it.Blocking,
						Correction: it.Correction,
					}
				}
			}
		}
		if v.Record == nil || !v.recordJudged(spec.ID) {
			v.Unjudged = append(v.Unjudged, spec.ID)
		}
	}
	return v
}

// recordJudged 判最新一条记录里这个 review 项有没有结论。
func (v ADEvaluationView) recordJudged(checkID string) bool {
	if v.Record == nil {
		return false
	}
	for _, it := range v.Record.Items {
		if it.CheckID == checkID {
			return it.Judged
		}
	}
	return false
}

// ADEvaluationSummaryLine 给一句话结论（页面横幅与报告共用同一句）。
func ADEvaluationSummaryLine(g ADEvaluationGate, rec *ADEvaluation) string {
	if !g.Applicable {
		return "不适用：" + nonEmpty(g.Detail, "旧五块契约不要求评测")
	}
	if g.Passed {
		if rec != nil {
			return fmt.Sprintf("可构建：%.2f 分，零阻断，零未核实", rec.Total)
		}
		return nonEmpty(g.Detail, "可构建")
	}
	if rec != nil {
		return fmt.Sprintf("不可构建：%.2f 分，%d 处阻断，%d 项未核实",
			rec.Total, len(rec.Blocking), len(rec.Unverified))
	}
	return nonEmpty(g.Detail, "不可构建")
}
