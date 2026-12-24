package domain

import (
	"fmt"
	"strings"
)

// BRD 标准模板与模板驱动解析检查（Gitee #IL5685）。
//
// 单一来源：
//   - 页面下载的标准 BRD 模板（GET /api/brd/template）由此处生成；
//   - BRD 上传/保存/编辑时的「模板解析与缺失检查」（GET /api/brd 与 POST /api/brd/check）
//     由此处纯函数 AnalyzeBRDTemplate 计算，与路径 A 阶段 A 共用同一套 ParseBRDFacts 解析器；
//   - 对模板章节缺失、章节为空、角色写法歧义或未锁定 PBC 边界等情形，直接给出稳定诊断码、
//     中文原因与具体修复指引，避免直到路径 A 运行到半路才发现输入不齐或输出不稳定。

const (
	// BRDStandardTemplateVersion 是标准 BRD 模板的内容版本。
	BRDStandardTemplateVersion = "brd-template-v1"
	// BRDStandardTemplateFilename 是页面下载时的默认文件名。
	BRDStandardTemplateFilename = "i3-brd-template.md"
)

// 模板完整性检查新增的稳定 issue code（均须在 *_test.go 中有负向用例覆盖）。
const (
	CodeBRDNoActors          = "BRD_NO_ACTORS"
	CodeBRDNoExternalSystems = "BRD_NO_EXTERNAL_SYSTEMS"
	CodeBRDNoBusinessRules   = "BRD_NO_BUSINESS_RULES"
	CodeBRDNoPBCBoundaries   = "BRD_NO_PBC_BOUNDARIES"
	// CodeBRDTemplateNoiseHigh 表示非标准模板文档被抽出了大量标题冲突需求或复合角色格，
	// 容易把背景/里程碑/风险表误当需求并放大下游架构推导波动，提醒先按标准模板整理。
	CodeBRDTemplateNoiseHigh = "BRD_TEMPLATE_NOISE_HIGH"
)

// BRDTemplateSectionSpec 描述标准 BRD 模板中的一个章节规范。
type BRDTemplateSectionSpec struct {
	Key      string `json:"key"`
	Heading  string `json:"heading"`
	Title    string `json:"title"`
	Required bool   `json:"required"`
	// Level 取 required / recommended / optional。
	Level   string `json:"level"`
	Purpose string `json:"purpose"`
	Example string `json:"example"`
}

// BRDTemplateCounts 是模板解析后各类业务事实的统计计数。
type BRDTemplateCounts struct {
	Requirements    int `json:"requirements"`
	Actors          int `json:"actors"`
	ExternalSystems int `json:"externalSystems"`
	PBCBoundaries   int `json:"pbcBoundaries"`
	Scenarios       int `json:"scenarios"`
	BusinessRules   int `json:"businessRules"`
	OpenQuestions   int `json:"openQuestions"`
}

// BRDTemplateSectionCheck 是单个模板章节的解析核对结果。
type BRDTemplateSectionCheck struct {
	Key             string   `json:"key"`
	Title           string   `json:"title"`
	Heading         string   `json:"heading"`
	Level           string   `json:"level"`
	Status          string   `json:"status"` // ok | missing | empty | optional_missing
	Count           int      `json:"count"`
	MatchedSections []string `json:"matchedSections,omitempty"`
	Message         string   `json:"message"`
	Guidance        string   `json:"guidance,omitempty"`
}

// BRDTemplateReport 是按标准模板解析一份 BRD 后的完整检查报告。
type BRDTemplateReport struct {
	TemplateVersion    string                    `json:"templateVersion"`
	Ready              bool                      `json:"ready"`
	Complete           bool                      `json:"complete"`
	Summary            string                    `json:"summary"`
	Stats              BRDParseStats             `json:"stats"`
	Counts             BRDTemplateCounts         `json:"counts"`
	Sections           []BRDTemplateSectionCheck `json:"sections"`
	MissingRequired    []string                  `json:"missingRequired,omitempty"`
	MissingRecommended []string                  `json:"missingRecommended,omitempty"`
	PBCLocked          bool                      `json:"pbcLocked"`
	Issues             []DesignIssue             `json:"issues,omitempty"`
}

// BRDStandardTemplateSections 返回标准 BRD 模板的 7 个结构化章节定义。
func BRDStandardTemplateSections() []BRDTemplateSectionSpec {
	return []BRDTemplateSectionSpec{
		{
			Key:      "actors",
			Heading:  "## 2. 业务角色",
			Title:    "业务角色",
			Required: true,
			Level:    "required",
			Purpose:  "登记系统内外部操作角色（每行一个单一角色名），用于阶段 A 角色校验、阶段 D 时序与阶段 E 权限验收。",
			Example:  "- 园区管理员：负责空间台账、告警处理与工单派发",
		},
		{
			Key:      "externalSystems",
			Heading:  "## 3. 外部系统与接入端",
			Title:    "外部系统与接入端",
			Required: false,
			Level:    "recommended",
			Purpose:  "登记调用本系统或与本系统对接的终端与第三方平台，直接决定整体 AD 顶部的「端」与南北向入口契约。",
			Example:  "- 管理工作台：Web 管理端，供管理员处理告警、工单与报表",
		},
		{
			Key:      "pbcBoundaries",
			Heading:  "## 4. PBC 边界",
			Title:    "PBC 边界（可选）",
			Required: false,
			Level:    "optional",
			Purpose:  "如已明确业务域划分，在此按业务域名称固定 PBC 边界与职责；遵循 GinCode 1.1.1 规模红线（推荐 1–4 个 PBC、第 5 个触发人工复核、≥6 个在架构设计阶段阻断）。填写后路径 A 阶段 B 将严格锁定这些 PBC。",
			Example:  "| PBC-001 | 设备与物联域 | 负责设备主数据、物模型与运行告警 | 拥有设备与时序数据，不直接写工单库 |",
		},
		{
			Key:      "requirements",
			Heading:  "## 5. 业务需求",
			Title:    "业务需求",
			Required: true,
			Level:    "required",
			Purpose:  "逐条写出可验证的功能与非功能需求，是阶段 A 的必产块；缺失将阻断分阶段设计运行。",
			Example:  "- REQ-001 支持按空间节点维护设备台账与二维码标签，查询耗时不超过 2 秒。",
		},
		{
			Key:      "scenarios",
			Heading:  "## 6. 业务场景",
			Title:    "业务场景",
			Required: true,
			Level:    "required",
			Purpose:  "按「角色 + 动作 + 结果」写出端到端核心流程，驱动阶段 D 跨域时序与阶段 E 用例及验收场景。",
			Example:  "1. 告警转工单：边缘采集网关上报设备异常告警，园区管理员确认告警并派发维修工单，维修员到场闭环验收。",
		},
		{
			Key:      "businessRules",
			Heading:  "## 7. 业务规则",
			Title:    "业务规则",
			Required: false,
			Level:    "recommended",
			Purpose:  "写出状态流转、权限/岗位分离、阈值校验、幂等与不可越权约束，以及跨模块异步事件可靠性（幂等/重试/死信）或单 PBC 纯同步声明，是阶段 C 聚合不变量与状态机回指规则的依据。",
			Example:  "- 同一设备故障告警未关闭前不得重复生成维修工单（幂等防重）。",
		},
		{
			Key:      "openQuestions",
			Heading:  "## 8. 待确认问题",
			Title:    "待确认问题（可选）",
			Required: false,
			Level:    "optional",
			Purpose:  "登记尚未拍板的业务阈值、外部系统能力或口径分歧，防止设计阶段凭空编造。",
			Example:  "- 历史设备台账是否需要与 ERP 双向同步，还是仅单向拉取？",
		},
	}
}

// BRDStandardTemplateMarkdown 生成可直接下载的标准 BRD Markdown 模板。
//
// 模板自身遵循全部解析规则（HTML 注释会被解析器忽略），直接上传即可零告警通过模板检查，
// 方便用户对照替换业务内容，快速获得稳定、可复现的路径 A 架构设计。
func BRDStandardTemplateMarkdown(projectName string) string {
	name := strings.TrimSpace(projectName)
	if name == "" {
		name = "示例业务平台"
	}
	return fmt.Sprintf(`# %s · 业务需求说明书（BRD 标准模板）

<!--
使用说明（注释行不会被系统解析）：
1. 请保留各一级/二级标准章节标题（业务角色、外部系统与接入端、PBC 边界、业务需求、业务场景、业务规则、待确认问题）。
2. 「业务角色」每行只写一个角色名称（不要把多个角色写在同一格，不要用「类别」列放第一列）。
3. 「外部系统与接入端」列出所有面向用户的终端（Web/移动端/门户）和对接的第三方系统，决定 AD 视图顶部的「端」。
4. 如需锁定 PBC 数量与名称，请填写「## 4. PBC 边界」表格；如希望由架构师自动划分，可删除该节或留空。
5. 上传或保存后，页面会自动执行模板解析与缺失检查，明确提示缺失章节或格式问题。
-->

## 1. 业务背景与目标

<!--
背景章节仅作说明，不参与需求条目抽取；可执行的需求请写在「## 5. 业务需求」。
【对齐 pbc-ddd-architect 1.1.1 · 单一产品级 EBC 范围】
- 一份 BRD 默认只对应一个独立的产品级 EBC（可独立售卖、验收与演进的业务产品）；
- 请在此说明本期范围与明确不做的「范围外（非范围）」边界，避免将多个独立产品硬拼在一个项目中。
-->

本系统面向 %s 建设统一数字化能力，打通核心业务闭环并保证数据口径一致、过程可审计。

## 2. 业务角色

<!-- 必填：表格第一列放「角色名称」，或使用「- 角色名：职责」列表，每条只登记一个明确角色。 -->

| 角色名称 | 所属类型 | 主要职责与权限范围 |
|---|---|---|
| 业务管理员 | 内部操作 | 负责基础档案维护、业务配置与异常处理 |
| 审核主管 | 内部审批 | 负责关键单据复核、验收确认与驳回 |
| 一线操作员 | 内部执行 | 负责日常业务提报、现场处理与结果录入 |
| 外部客户 | 外部使用方 | 负责自助发起服务申请、查询进度与账单 |

## 3. 外部系统与接入端

<!-- 推荐填写：列出调用本系统或被本系统集成的终端/外部平台；每条一个名称（避免用顿号或斜杠混写多个）。 -->

| 编号 | 外部系统或接入端 | 交互方向 | 接入说明 |
|---|---|---|---|
| EXT-01 | 管理工作台 | 调用本系统 | Web 管理端，供管理员与审核主管日常管理与审批 |
| EXT-02 | 移动作业端 | 调用本系统 | 移动端，供一线操作员现场录入与状态更新 |
| EXT-03 | 客户自助门户 | 调用本系统 | 面向外部客户提交申请、查进度与查账 |
| EXT-04 | 企业主数据系统 | 双向同步 | 同步组织、基础档案或财务主数据 |

## 4. PBC 边界

<!--
可选（强烈推荐）：按业务域名称填写即可；填写后路径 A 阶段 B 将严格锁定以下 PBC 的编号、名称与数量，不再自由拆分或增删。
【对齐 GinCode 1.1.1 规模红线】
- 推荐 1–4 个 PBC（每个 PBC 聚焦清晰业务域，不用技术组件名）；
- 第 5 个 PBC 将触发人工边界复核；
- ≥6 个 PBC 将在架构设计阶段直接阻断，若业务确需 6 个以上域请拆分为多个独立产品项目（EBC）。
-->

| PBC 编号 | PBC 名称 | 核心职责 | 边界与协作约束 |
|---|---|---|---|
| PBC-001 | 基础主数据域 | 负责核心档案与基础目录管理 | 拥有主数据表，对外提供只读查询接口并发布变更事件 |
| PBC-002 | 核心业务域 | 负责业务单据全生命周期流转与审核闭环 | 通过接口查询主数据，消费外部触发事件，禁止直连其他 PBC 数据库 |

## 5. 业务需求

<!-- 必填：逐条列出可验证的需求（列表项或表格行），建议标明对象、角色与验收口径。 -->

- 支持业务管理员维护基础档案，并支持与企业主数据系统按定时任务同步。
- 支持外部客户通过客户自助门户提交服务申请，系统自动校验必填字段并生成单号。
- 支持一线操作员通过移动作业端接单、录入处理过程并提交完工确认。
- 支持审核主管通过管理工作台验收处理结果；审核通过后单据闭环，驳回时必须填写驳回原因。
- 系统应记录所有关键状态变更的审计日志，支持按单号、角色与时间范围查询。

## 6. 业务场景

<!-- 必填：按「场景名：角色 + 动作 + 结果」写出端到端核心流程，确保出现的执行者已在「## 2. 业务角色」登记。 -->

1. 客户提交申请：外部客户在客户自助门户提交服务申请，系统校验通过后分配给业务管理员受理。
2. 派单与现场处理：业务管理员派发任务给一线操作员，一线操作员通过移动作业端录入处理记录并提交完工。
3. 主管验收闭环：审核主管在管理工作台核验处理记录，验收通过后单据关闭，不通过则驳回一线操作员重做。

## 7. 业务规则

<!--
推荐填写：状态迁移条件、权限/岗位分离、幂等防重、额度阈值与租户隔离规则。
【对齐 pbc-ddd-architect 1.1.1 · 跨模块事件可靠性】
- 若存在跨 PBC 异步事件协作，请写明幂等防重、失败重试（如指数退避）与死信/人工补偿规则；
- 单 PBC 纯同步项目可显式声明「本期为单 PBC 纯同步调用，无跨模块异步事件」；多 PBC 场景仍应写清跨模块异步事件或保留领域内关键事件，以满足七维事件视角。
-->

- 状态流转规则：单据仅允许按「待受理 → 处理中 → 待验收 → 已完成」流转；验收驳回可退回「处理中」，同一单据最多驳回 3 次，超过 3 次自动转关闭。
- 权限与岗位分离：一线操作员不得自行验收本人处理的单据，验收动作必须由审核主管执行；越权操作一律拒绝返回 403。
- 幂等防重规则：同一外部客户在 5 分钟内对同一业务对象的重复提交请求，按幂等键返回原单号，不重复建单。
- 异步通知与重试：单据状态变更通过异步事件通知下游，消费失败支持指数退避重试，超限进入死信队列等待人工补偿。

## 8. 待确认问题

<!-- 可选：尚未拍板的阈值、外部接口协议或历史迁移口径写在这里，避免设计阶段凭空猜测。 -->

- 企业主数据系统同步接口采用实时回调还是每日定时增量拉取，需与 IT 部门确认。
`, name, name)
}

// AnalyzeBRDTemplate 按标准模板解析 BRD 正文，返回各章节完整度、识别统计与明确缺失提醒。
//
// 纯函数：不读时钟、不碰外部状态；与阶段 A 复用同一套 parseBRDDocument / ParseBRDFacts，
// 确保页面看到的问题与阶段 A 实际抽取结果 100% 一致。
func AnalyzeBRDTemplate(md string, opts BRDParseOptions) BRDTemplateReport {
	doc := parseBRDDocument(md)
	facts, parseIssues := ParseBRDFacts(md, opts)

	matchedTitles := map[string][]string{}
	sectionHasBlocks := map[string]bool{}
	for _, sec := range doc.Sections {
		if sec.Top || sec.Kind == brdSectionIgnore || sec.Kind == brdSectionOther {
			continue
		}
		matchedTitles[sec.Kind] = append(matchedTitles[sec.Kind], sec.Title)
		if brdSectionHasText(&sec) {
			sectionHasBlocks[sec.Kind] = true
		}
	}

	counts := BRDTemplateCounts{
		Requirements:    len(facts.Requirements),
		Actors:          len(facts.Actors),
		ExternalSystems: len(facts.ExternalSystems),
		PBCBoundaries:   len(facts.PBCBoundaries),
		Scenarios:       len(facts.Scenarios),
		BusinessRules:   len(facts.BusinessRules),
		OpenQuestions:   len(facts.OpenQuestions),
	}

	extraIssues := newDesignCollector()
	specs := BRDStandardTemplateSections()
	checks := make([]BRDTemplateSectionCheck, 0, len(specs))
	var missingRequired, missingRecommended []string

	for _, sp := range specs {
		var kind string
		var count int
		switch sp.Key {
		case "actors":
			kind, count = brdSectionActor, counts.Actors
		case "externalSystems":
			kind, count = brdSectionExternal, counts.ExternalSystems
		case "pbcBoundaries":
			kind, count = brdSectionPBCBoundary, counts.PBCBoundaries
		case "requirements":
			kind, count = brdSectionRequirement, counts.Requirements
		case "scenarios":
			kind, count = brdSectionScenario, counts.Scenarios
		case "businessRules":
			kind, count = brdSectionRule, counts.BusinessRules
		case "openQuestions":
			kind, count = brdSectionOpenQuestion, counts.OpenQuestions
		}

		titles := matchedTitles[kind]
		hasHeading := len(titles) > 0
		chk := BRDTemplateSectionCheck{
			Key:             sp.Key,
			Title:           sp.Title,
			Heading:         sp.Heading,
			Level:           sp.Level,
			Count:           count,
			MatchedSections: titles,
		}

		switch {
		case count > 0:
			chk.Status = "ok"
			if sp.Key == "pbcBoundaries" {
				chk.Message = fmt.Sprintf("已识别 %d 个锁定 PBC 边界（路径 A 阶段 B 将严格按此清单生成）", count)
			} else {
				chk.Message = fmt.Sprintf("已识别 %d 条%s", count, sp.Title)
			}
		case sp.Key == "openQuestions":
			chk.Status = "ok"
			if hasHeading {
				chk.Message = "已包含待确认章节，当前无未决条目"
			} else {
				chk.Message = "无未决条目（如有未拍板边界，可补充「## 8. 待确认问题」）"
			}
		case sp.Key == "pbcBoundaries":
			chk.Status = "optional_missing"
			if hasHeading {
				chk.Message = "包含「PBC 边界」章节但未抽出有效 PBC 条目"
			} else {
				chk.Message = "未填写「PBC 边界（可选）」，路径 A 将由架构师模型自动划分 PBC"
			}
			chk.Guidance = "若期望多次生成严格固定 PBC 数量与名称，请按标准模板补充「## 4. PBC 边界」表格（例如：" + sp.Example + "）"
			extraIssues.add(ADSeverityWarn, CodeBRDNoPBCBoundaries, "pbcBoundaries",
				"未填写可选章节「PBC 边界」：路径 A 将由架构师模型自由划分 PBC",
				chk.Guidance)
		default:
			if hasHeading {
				chk.Status = "empty"
				if sectionHasBlocks[kind] {
					chk.Message = fmt.Sprintf("已识别章节《%s》，但格式不符合模板未能抽出有效条目", titles[0])
				} else {
					chk.Message = fmt.Sprintf("章节《%s》存在但正文为空", titles[0])
				}
			} else {
				chk.Status = "missing"
				chk.Message = fmt.Sprintf("缺少标准章节「%s」", sp.Heading)
			}
			chk.Guidance = fmt.Sprintf("请补充「%s」（%s 示例：%s）", sp.Heading, sp.Purpose, sp.Example)
			if sp.Level == "required" {
				missingRequired = append(missingRequired, sp.Title)
			} else if sp.Level == "recommended" {
				missingRecommended = append(missingRecommended, sp.Title)
			}
			switch sp.Key {
			case "actors":
				extraIssues.add(ADSeverityWarn, CodeBRDNoActors, "actors",
					"没有从材料里识别出业务角色（章节缺失、为空或角色表首列不是角色名）",
					chk.Guidance)
			case "externalSystems":
				extraIssues.add(ADSeverityWarn, CodeBRDNoExternalSystems, "externalSystems",
					"没有识别出外部系统或接入端（整体 AD 视图顶部将缺少「端」与南北向入口依据）",
					chk.Guidance)
			case "businessRules":
				extraIssues.add(ADSeverityWarn, CodeBRDNoBusinessRules, "businessRules",
					"没有识别出业务规则（阶段 C 的聚合不变量与状态迁移将缺少可回指的规则依据）",
					chk.Guidance)
			}
		}
		checks = append(checks, chk)
	}

	// 检测非模板文档的高噪声抽提（如大量同名冲突需求或复合角色格被丢弃），提前给出显式模板整备提醒。
	conflictCount, ambiguousRoleCount := 0, 0
	for _, is := range parseIssues {
		switch is.Code {
		case CodeBRDRequirementConflict:
			conflictCount++
		case CodeBRDRoleAmbiguous:
			ambiguousRoleCount++
		}
	}
	reqTotal := counts.Requirements
	if reqTotal < 1 {
		reqTotal = 1
	}
	conflictRatio := float64(conflictCount) / float64(reqTotal)
	highNoise := (conflictCount > 5 && conflictRatio >= 0.15) || (conflictCount > 3 && ambiguousRoleCount >= 2)
	if highNoise {
		extraIssues.add(ADSeverityWarn, CodeBRDTemplateNoiseHigh, "document",
			fmt.Sprintf("检测到高噪声抽提（%d 条需求标题冲突、%d 条复合/歧义角色格），当前文档可能未按标准 BRD 模板组织（例如背景/风险/里程碑表被误抽为需求）",
				conflictCount, ambiguousRoleCount),
			"建议下载并对照标准模板 i3-brd-template.md 整理章节（背景归入「## 1. 业务背景与目标」、每行单一角色名、补齐「## 3. 外部系统与接入端」）后再发起路径 A 设计，避免下游 Stage D 膨胀或漂移")
	}

	allIssues := make([]DesignIssue, 0, len(parseIssues)+len(extraIssues.out))
	allIssues = append(allIssues, parseIssues...)
	allIssues = append(allIssues, extraIssues.out...)
	allIssues = sortDesignIssues(allIssues)

	blocking := len(BlockingDesignIssues(allIssues))
	ready := len(missingRequired) == 0 && blocking == 0
	nonOptionalIssues := 0
	for _, is := range allIssues {
		if is.Code == CodeBRDNoPBCBoundaries {
			continue
		}
		nonOptionalIssues++
	}
	complete := ready && len(missingRecommended) == 0 && nonOptionalIssues == 0

	summary := ""
	switch {
	case strings.TrimSpace(strings.TrimPrefix(md, "\ufeff")) == "":
		summary = "BRD 正文为空，请先下载标准模板并填写业务内容"
	case blocking > 0:
		summary = fmt.Sprintf("模板解析存在 %d 项阻断问题，请先修复后再发起系统设计", blocking)
	case len(missingRequired) > 0:
		summary = fmt.Sprintf("缺少必需模板内容：%s；请按下方提示补齐后再发起系统设计", strings.Join(missingRequired, "、"))
	case len(missingRecommended) > 0 && highNoise:
		summary = fmt.Sprintf("必需章节已齐，但缺少推荐内容（%s）且存在高噪声抽提（%d 处需求冲突/%d 处歧义角色）；强烈建议先按标准模板整理后再发起设计",
			strings.Join(missingRecommended, "、"), conflictCount, ambiguousRoleCount)
	case len(missingRecommended) > 0:
		summary = fmt.Sprintf("必需章节已齐，但缺少推荐模板内容：%s；建议补齐以保证端、规则与接口稳定", strings.Join(missingRecommended, "、"))
	case highNoise:
		summary = fmt.Sprintf("检测到高噪声抽提（%d 处需求冲突、%d 处歧义角色），建议先按标准 BRD 模板整理后再发起系统设计",
			conflictCount, ambiguousRoleCount)
	case counts.PBCBoundaries > 0 && nonOptionalIssues == 0:
		summary = fmt.Sprintf("模板解析完整：已锁定 %d 个 PBC 边界、识别 %d 个外部系统/端、%d 个角色与 %d 条需求，可直接发起确定性路径 A 设计",
			counts.PBCBoundaries, counts.ExternalSystems, counts.Actors, counts.Requirements)
	case counts.PBCBoundaries > 0:
		summary = fmt.Sprintf("必需与推荐章节已齐（已锁定 %d 个 PBC 边界），仍有 %d 条解析提示建议核对", counts.PBCBoundaries, nonOptionalIssues)
	case nonOptionalIssues == 0:
		summary = fmt.Sprintf("必需与推荐章节齐全（识别 %d 个外部系统/端、%d 个角色、%d 条需求）；未锁定 PBC 边界，路径 A 将自动划分 PBC",
			counts.ExternalSystems, counts.Actors, counts.Requirements)
	default:
		summary = fmt.Sprintf("必需与推荐章节已齐，但存在 %d 条格式或引用提醒，建议核对后再发起设计", nonOptionalIssues)
	}

	return BRDTemplateReport{
		TemplateVersion:    BRDStandardTemplateVersion,
		Ready:              ready,
		Complete:           complete,
		Summary:            summary,
		Stats:              facts.Stats,
		Counts:             counts,
		Sections:           checks,
		MissingRequired:    missingRequired,
		MissingRecommended: missingRecommended,
		PBCLocked:          counts.PBCBoundaries > 0,
		Issues:             allIssues,
	}
}
