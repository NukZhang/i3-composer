package domain

import (
	"fmt"
	"strings"
)

// PRD / AT 标准模板与确定性体检（Gitee #IL5UHK）。
//
// 单一来源：
//   - WorkBuddy MCP 的 get_artifact_template / check_artifact_template 与提交草稿随附体检摘要
//     均复用本文件纯函数，不读时钟、不碰 IO、不调模型；
//   - AT 体检严格以 DeliveryChecksFromAT / ChecksFromAT 为唯一权威解析结果，并在其返回空切片时
//     拆解定位三大常见格式陷阱（重复编号、缺 Given/When/Then、孤立 AT- 行阻断表格回落），
//     避免调用方只看到「0 条」却无从下手；
//   - PRD 体检对齐 aiDraftInstruction(PRD) 的 5 节推荐结构与 AIDraftProblems 的最小门槛，
//     对章节标题采用宽松关键词匹配，防止误杀正常产品文档。

const (
	PRDStandardTemplateVersion  = "prd-template-v1"
	PRDStandardTemplateFilename = "i3-prd-template.md"

	ATStandardTemplateVersion  = "at-template-v1"
	ATStandardTemplateFilename = "i3-at-template.md"
)

// PRD / AT 体检稳定诊断码（均在 prd_at_template_test.go 中有正负向用例覆盖）。
const (
	CodePRDScaffoldPlaceholder    = "PRD_SCAFFOLD_PLACEHOLDER"
	CodePRDPlaceholderFound       = "PRD_PLACEHOLDER_FOUND"
	CodePRDTooShort               = "PRD_TOO_SHORT"
	CodePRDFewSections            = "PRD_FEW_SECTIONS"
	CodePRDMissingRequiredSection = "PRD_MISSING_REQUIRED_SECTION"
	CodePRDNoAssertableAcceptance = "PRD_NO_ASSERTABLE_ACCEPTANCE"

	CodeATScaffoldPlaceholder = "AT_SCAFFOLD_PLACEHOLDER"
	CodeATPlaceholderFound    = "AT_PLACEHOLDER_FOUND"
	CodeATDuplicateID         = "AT_DUPLICATE_ID"
	CodeATIncompleteGWT       = "AT_INCOMPLETE_GWT"
	CodeATHeaderTableConflict = "AT_HEADER_TABLE_CONFLICT"
	CodeATTableInvalid        = "AT_TABLE_INVALID"
	CodeATNoChecks            = "AT_NO_CHECKS"
	CodeATStructureThin       = "AT_STRUCTURE_THIN"
)

// AT 解析格式枚举。
const (
	ATFormatGWTParagraphs = "gwt_paragraphs"
	ATFormatMarkdownTable = "markdown_table"
	ATFormatNone          = "none"
)

// ArtifactTemplateSectionSpec 描述标准 PRD / AT 模板中的章节规范。
type ArtifactTemplateSectionSpec struct {
	Key      string `json:"key"`
	Heading  string `json:"heading"`
	Title    string `json:"title"`
	Required bool   `json:"required"`
	Level    string `json:"level"` // required | recommended | optional
	Purpose  string `json:"purpose"`
	Example  string `json:"example"`
}

// ArtifactTemplateCounts 是 PRD / AT 体检后的结构统计。
type ArtifactTemplateCounts struct {
	H2Sections     int `json:"h2Sections"`
	BodyRunes      int `json:"bodyRunes"`
	Checks         int `json:"checks,omitempty"`
	MatchedSection int `json:"matchedSections,omitempty"`
}

// ArtifactTemplateSectionCheck 是单个推荐章节的匹配结果。
type ArtifactTemplateSectionCheck struct {
	Key             string   `json:"key"`
	Title           string   `json:"title"`
	Heading         string   `json:"heading"`
	Level           string   `json:"level"`
	Status          string   `json:"status"` // ok | missing | optional_missing
	MatchedSections []string `json:"matchedSections,omitempty"`
	Message         string   `json:"message"`
	Guidance        string   `json:"guidance,omitempty"`
}

// ArtifactTemplateReport 是 PRD 或 AT 确定性体检的完整报告。
type ArtifactTemplateReport struct {
	Artifact           Artifact                       `json:"artifact"`
	TemplateVersion    string                         `json:"templateVersion"`
	File               string                         `json:"file,omitempty"`
	Ready              bool                           `json:"ready"`
	Complete           bool                           `json:"complete"`
	Format             string                         `json:"format,omitempty"`
	Summary            string                         `json:"summary"`
	Counts             ArtifactTemplateCounts         `json:"counts"`
	Sections           []ArtifactTemplateSectionCheck `json:"sections,omitempty"`
	MissingRequired    []string                       `json:"missingRequired,omitempty"`
	MissingRecommended []string                       `json:"missingRecommended,omitempty"`
	CheckIDs           []string                       `json:"checkIds,omitempty"`
	HasAssertableGWT   bool                           `json:"hasAssertableGwt,omitempty"`
	Issues             []DesignIssue                  `json:"issues,omitempty"`
}

// PRDStandardTemplateSections 返回标准 PRD 模板的 5 个结构化章节定义。
func PRDStandardTemplateSections() []ArtifactTemplateSectionSpec {
	return []ArtifactTemplateSectionSpec{
		{
			Key:      "goalScope",
			Heading:  "## 1. 业务目标与范围",
			Title:    "业务目标与范围",
			Required: true,
			Level:    "required",
			Purpose:  "明确本交付单元承接的业务问题、核心目标、纳入范围与明确排除项（范围外）。",
			Example:  "- 范围：覆盖账单生成、核销与欠费提醒；范围外：不承接第三方支付清结算。",
		},
		{
			Key:      "actorsFlows",
			Heading:  "## 2. 角色与主要流程",
			Title:    "角色与主要流程",
			Required: true,
			Level:    "required",
			Purpose:  "写明涉及的业务角色、核心页面/交互入口及端到端主流程与异常分支。",
			Example:  "1. 财务管理员发起月度出账 → 系统按签约规则生成应收账单 → 租户在线确认并缴费。",
		},
		{
			Key:      "rulesBoundary",
			Heading:  "## 3. 业务规则与边界",
			Title:    "业务规则与边界",
			Required: true,
			Level:    "required",
			Purpose:  "明确状态流转、计算口径、幂等防重、审批流与异常边界条件。",
			Example:  "- 同一账期同一房源只允许存在一条有效应收账单，重复出账须幂等拦截。",
		},
		{
			Key:      "dataPermission",
			Heading:  "## 4. 数据口径与权限",
			Title:    "数据口径与权限",
			Required: false,
			Level:    "recommended",
			Purpose:  "说明核心业务对象字段口径、跨单元数据归属、角色操作权限与多租户隔离要求。",
			Example:  "- 租户仅可查看本租户账单；账单金额以分为单位精确存储，禁止越权修改历史已结账单。",
		},
		{
			Key:      "acceptance",
			Heading:  "## 5. 验收要点",
			Title:    "验收要点",
			Required: false,
			Level:    "recommended",
			Purpose:  "用可断言语句（Given/When/Then 或「当……则……」）写出核心验收要点，既对齐 AT 也可支撑入口准入回落。",
			Example:  "- 当财务管理员对已结清账单发起重复核销时，则系统拒绝并返回已结清提示且余额保持不变。",
		},
	}
}

// PRDStandardTemplateMarkdown 生成标准 PRD Markdown 模板。
func PRDStandardTemplateMarkdown(unitName string) string {
	name := strings.TrimSpace(unitName)
	if name == "" {
		name = "示例交付单元"
	}
	return fmt.Sprintf(`# %s · 产品需求说明书（PRD）

## 1. 业务目标与范围

### 1.1 业务目标
- 解决的核心业务问题与量化目标（例如：将人工核对耗时从 30 分钟降至 1 分钟以内）。

### 1.2 范围边界
- **本期范围**：列出本交付单元负责的核心功能模块。
- **范围外**：明确不纳入本期或归属其他交付单元的能力。

## 2. 角色与主要流程

- **业务角色**：说明操作人角色及职责分工。
- **核心流程**：
  1. 主流程步骤一：角色执行动作，系统校验并保存状态。
  2. 主流程步骤二：流转至下一节点并触发通知或下游事件。
  3. 异常分支：说明输入不合法、审批驳回或超时时的处理方式。

## 3. 业务规则与边界

- 状态流转：明确草稿、待审核、已完成、已关闭等状态及允许的迁移路径（终态不可逆转）。
- 幂等防重：说明重复提交或并发操作时的去重键与预期行为。
- 边界与约束：说明金额/数量精度、时间窗口、批量上限与失败补偿口径。

## 4. 数据口径与权限

- 核心业务对象：列出关键业务字段、必填约束与唯一性口径。
- 权限与隔离：说明各角色读/写/审批权限及租户/项目级数据隔离边界。

## 5. 验收要点

- 当操作人提交符合规则的业务单据时，则系统生成唯一单号并记录操作人与时间。
- 当未授权角色尝试跨租户查看或审批单据时，则系统拒绝访问且不产生数据变更。
- 当同一业务请求被重复提交时，则系统保持幂等且不产生重复记录。
`, name)
}

// ATStandardTemplateSections 返回标准 AT 模板的 3 个结构化章节定义。
func ATStandardTemplateSections() []ArtifactTemplateSectionSpec {
	return []ArtifactTemplateSectionSpec{
		{
			Key:      "scope",
			Heading:  "## 1. 验收范围",
			Title:    "验收范围",
			Required: false,
			Level:    "recommended",
			Purpose:  "说明本次验收覆盖的业务范围、测试账号/数据基线与不适用项说明。",
			Example:  "- 覆盖范围：账单出账、缴费核销、越权拦截与重复提交幂等。",
		},
		{
			Key:      "cases",
			Heading:  "## 2. 验收用例",
			Title:    "验收用例",
			Required: true,
			Level:    "required",
			Purpose:  "逐条写出可被 Ginloop 验收台解析的验收用例（推荐 `### AT-01 场景名` + `- Given：/- When：/- Then：` 段落格式；亦兼容标准 Markdown 验收表格，但不可在同一正文混用孤立 AT- 行与表格）。",
			Example:  "### AT-01 正常提交单据\n- Given：操作人已登录且具备提交权限\n- When：填写必填项并提交单据\n- Then：返回成功并生成唯一单号，列表可见最新记录",
		},
		{
			Key:      "nonFunctional",
			Heading:  "## 3. 非功能与边界",
			Title:    "非功能与边界",
			Required: false,
			Level:    "recommended",
			Purpose:  "补充权限/租户隔离、非法状态迁移、幂等防重、异步重试补偿与性能/容量等高风险边界断言。",
			Example:  "### AT-02 越权访问拦截\n- Given：租户 A 账号已登录\n- When：尝试查询租户 B 的单据详情\n- Then：接口拒绝并返回无权限提示，不泄露任何数据",
		},
	}
}

// ATStandardTemplateMarkdown 生成标准 AT Markdown 模板（与 ChecksFromAT / DeliveryChecksFromAT 100% 对齐）。
func ATStandardTemplateMarkdown(unitName string) string {
	name := strings.TrimSpace(unitName)
	if name == "" {
		name = "示例交付单元"
	}
	return fmt.Sprintf(`# %s · 验收标准（AT）

## 1. 验收范围

- **覆盖范围**：覆盖本交付单元的核心主流程、权限与租户隔离、非法状态迁移及幂等防重场景。
- **环境与数据基线**：已完成账号权限配置及初始主数据准备。

## 2. 验收用例

### AT-01 正常创建并查询业务单据
- Given：操作人已完成登录并具备本单元写入权限
- When：填写完整合法的业务字段并提交创建请求
- Then：系统保存成功并返回唯一单号，查询列表可立即检索到该记录且状态为草稿

### AT-02 重复提交幂等校验
- Given：同一业务请求已成功提交一次并生成单号
- When：使用相同的业务幂等标识再次提交相同请求
- Then：系统返回已有单号且不重复入账，记录总数保持不变

## 3. 非功能与边界

### AT-03 跨租户越权访问拦截
- Given：操作人仅属于租户 A，且存在属于租户 B 的业务单据
- When：尝试读取或修改租户 B 的业务单据
- Then：系统拒绝操作并返回无权访问提示，目标单据内容保持不变

### AT-04 终态单据非法状态迁移拦截
- Given：目标业务单据已进入已关闭或已作废终态
- When：操作人尝试重新审批或修改该终态单据
- Then：系统拒绝状态变更并返回明确原因，单据状态保持终态不变
`, name)
}

type prdSectionMatcher struct {
	spec     ArtifactTemplateSectionSpec
	keywords []string
}

func prdSectionMatchers() []prdSectionMatcher {
	specs := PRDStandardTemplateSections()
	return []prdSectionMatcher{
		{spec: specs[0], keywords: []string{"目标", "范围", "背景", "概述", "定位", "scope", "goal", "overview"}},
		{spec: specs[1], keywords: []string{"角色", "流程", "场景", "功能", "交互", "用例", "页面", "flow", "feature", "actor", "user"}},
		{spec: specs[2], keywords: []string{"规则", "边界", "约束", "逻辑", "状态", "异常", "校验", "rule", "constraint", "state"}},
		{spec: specs[3], keywords: []string{"数据", "权限", "字段", "模型", "实体", "隔离", "安全", "data", "permission", "auth", "schema"}},
		{spec: specs[4], keywords: []string{"验收", "测试", "标准", "口径", "指标", "acceptance", "criteria", "gwt"}},
	}
}

// AnalyzePRDTemplate 对 PRD 正文执行纯只读确定性体检。
func AnalyzePRDTemplate(md, file string) ArtifactTemplateReport {
	text := strings.ReplaceAll(strings.TrimPrefix(md, "\ufeff"), "\r\n", "\n")
	h2Headings := extractMarkdownH2Headings(text)
	h2Count := len(h2Headings)
	bodyRunes := countBodyRunes(text)
	hasScaffold := scaffoldAT.MatchString(text)
	hasGWTChecks := !hasScaffold && (len(DeliveryChecksFromAT(text)) > 0 || hasGWT(text))

	var issues []DesignIssue
	addIssue := func(sev, code, path, msg, advice string) {
		issues = append(issues, DesignIssue{
			Severity: sev,
			Code:     code,
			Path:     path,
			Text:     msg,
			Hint:     advice,
		})
	}

	if hasScaffold {
		addIssue(ADSeverityBlock, CodePRDScaffoldPlaceholder, "text",
			"PRD 包含脚手架占位标识「"+ScaffoldNotice+"」，不能作为正式产品需求",
			"删除占位标识并替换为本单元真实业务需求")
	}
	if marker, ok := findPlaceholderMarker(text); ok && marker != ScaffoldNotice {
		addIssue(ADSeverityWarn, CodePRDPlaceholderFound, "text",
			"PRD 含有占位词「"+marker+"」，可能存在未补全内容",
			"将占位词补齐为明确业务口径，或将未拍板项集中写入待确认说明")
	}
	if h2Count < AIDraftMinHeadings {
		addIssue(ADSeverityWarn, CodePRDFewSections, "sections",
			fmt.Sprintf("PRD 仅有 %d 个二级标题（## ），建议至少 %d 个清晰业务章节", h2Count, AIDraftMinHeadings),
			"参考标准模板拆分目标范围、角色流程、业务规则、数据权限与验收要点")
	}
	if bodyRunes < AIDraftMinBodyRunes {
		addIssue(ADSeverityWarn, CodePRDTooShort, "text",
			fmt.Sprintf("PRD 有效正文仅 %d 字（建议至少 %d 字）", bodyRunes, AIDraftMinBodyRunes),
			"补充具体流程、规则口径与异常边界，避免停留在提纲级别")
	}

	matchers := prdSectionMatchers()
	sections := make([]ArtifactTemplateSectionCheck, 0, len(matchers))
	var missingRequired, missingRecommended []string
	matchedCount := 0
	for _, m := range matchers {
		var matched []string
		for _, h := range h2Headings {
			lh := strings.ToLower(h)
			for _, kw := range m.keywords {
				if strings.Contains(lh, kw) {
					matched = append(matched, h)
					break
				}
			}
		}
		sc := ArtifactTemplateSectionCheck{
			Key:             m.spec.Key,
			Title:           m.spec.Title,
			Heading:         m.spec.Heading,
			Level:           m.spec.Level,
			MatchedSections: matched,
		}
		if len(matched) > 0 {
			sc.Status = "ok"
			sc.Message = fmt.Sprintf("已识别章节：%s", strings.Join(matched, "、"))
			matchedCount++
		} else if m.spec.Required {
			sc.Status = "missing"
			sc.Message = fmt.Sprintf("未识别到推荐核心章节「%s」", m.spec.Title)
			sc.Guidance = m.spec.Purpose
			missingRequired = append(missingRequired, m.spec.Title)
			addIssue(ADSeverityWarn, CodePRDMissingRequiredSection, "sections."+m.spec.Key,
				sc.Message, "建议补充「"+m.spec.Heading+"」："+m.spec.Purpose)
		} else {
			sc.Status = "optional_missing"
			sc.Message = fmt.Sprintf("未识别到推荐章节「%s」", m.spec.Title)
			sc.Guidance = m.spec.Purpose
			missingRecommended = append(missingRecommended, m.spec.Title)
		}
		sections = append(sections, sc)
	}

	if !hasGWTChecks && !hasScaffold {
		addIssue(ADSeverityWarn, CodePRDNoAssertableAcceptance, "sections.acceptance",
			"PRD 中未检测到可断言的验收要点（Given/When/Then 或「当……则……」），若单元暂无独立 AT，工作项准入回落核验将无法通过",
			"在验收要点章节补充可验证的「当……则……」或 Given/When/Then 条目")
	}

	ready := !hasScaffold && bodyRunes > 0
	complete := ready && h2Count >= AIDraftMinHeadings && bodyRunes >= AIDraftMinBodyRunes &&
		len(missingRequired) == 0 && len(issues) == 0

	summary := buildPRDSummary(ready, complete, h2Count, bodyRunes, matchedCount, len(matchers), len(issues))
	return ArtifactTemplateReport{
		Artifact:           PRD,
		TemplateVersion:    PRDStandardTemplateVersion,
		File:               strings.TrimSpace(file),
		Ready:              ready,
		Complete:           complete,
		Summary:            summary,
		Counts:             ArtifactTemplateCounts{H2Sections: h2Count, BodyRunes: bodyRunes, MatchedSection: matchedCount},
		Sections:           sections,
		MissingRequired:    missingRequired,
		MissingRecommended: missingRecommended,
		HasAssertableGWT:   hasGWTChecks,
		Issues:             issues,
	}
}

func buildPRDSummary(ready, complete bool, h2Count, bodyRunes, matched, total, issueCount int) string {
	if !ready {
		return "PRD 存在阻断项（脚手架占位或正文为空），请修正后再提交。"
	}
	if complete {
		return fmt.Sprintf("PRD 规范体检通过：识别 %d 个二级标题（覆盖 %d/%d 推荐章节），正文 %d 字，0 告警。", h2Count, matched, total, bodyRunes)
	}
	return fmt.Sprintf("PRD 可保存为草稿（识别 %d 个二级标题、覆盖 %d/%d 推荐章节、正文 %d 字），但有 %d 条完善建议。", h2Count, matched, total, bodyRunes, issueCount)
}

// AnalyzeATTemplate 对 AT 正文执行纯只读确定性体检。
//
// 权威判据严格复用 DeliveryChecksFromAT / ChecksFromAT，绝不与流水线和验收台出现两套口径；
// 当解析器返回 0 条时，运行诊断扫描器精准定位导致失败的行号与具体原因。
func AnalyzeATTemplate(md, file string) ArtifactTemplateReport {
	text := strings.ReplaceAll(strings.TrimPrefix(md, "\ufeff"), "\r\n", "\n")
	h2Count := len(extractMarkdownH2Headings(text))
	bodyRunes := countBodyRunes(text)
	hasScaffold := scaffoldAT.MatchString(text)
	checks := DeliveryChecksFromAT(text)

	var issues []DesignIssue
	addIssue := func(sev, code, path, msg, advice string) {
		issues = append(issues, DesignIssue{
			Severity: sev,
			Code:     code,
			Path:     path,
			Text:     msg,
			Hint:     advice,
		})
	}

	if hasScaffold {
		addIssue(ADSeverityBlock, CodeATScaffoldPlaceholder, "text",
			"AT 包含脚手架占位标识「"+ScaffoldNotice+"」，会被流水线与验收台整份拒收",
			"删除占位标识行并替换为真实可验证验收用例")
	}
	if marker, ok := findPlaceholderMarker(text); ok && marker != ScaffoldNotice {
		addIssue(ADSeverityWarn, CodeATPlaceholderFound, "text",
			"AT 含有占位词「"+marker+"」，请确认所有用例前置、步骤与预期已补齐",
			"将占位词替换为可观察的具体断言结果")
	}

	format := ATFormatNone
	if len(checks) > 0 {
		format = detectATFormat(text)
	} else if !hasScaffold {
		diag := diagnoseATParseFailure(text)
		if len(diag) > 0 {
			issues = append(issues, diag...)
		} else {
			addIssue(ADSeverityBlock, CodeATNoChecks, "cases",
				"未识别出任何 AT-/AC-/TC- 验收用例（既无完整 Given/When/Then 段落，也无有效 Markdown 验收表格）",
				"请按 `### AT-01 场景名` + `- Given：/- When：/- Then：` 编写，或使用含「用例编号 | 操作步骤 | 预期结果」列的标准 Markdown 表格")
		}
	}

	if h2Count < AIDraftMinHeadings || bodyRunes < AIDraftMinBodyRunes {
		addIssue(ADSeverityWarn, CodeATStructureThin, "structure",
			fmt.Sprintf("AT 结构偏薄（二级标题 %d 个、正文 %d 字；建议至少 %d 个二级标题与 %d 字）",
				h2Count, bodyRunes, AIDraftMinHeadings, AIDraftMinBodyRunes),
			"建议补充验收范围、主流程与异常/权限/幂等边界用例")
	}

	checkIDs := make([]string, 0, min(len(checks), 50))
	for i, ck := range checks {
		if i >= 50 {
			break
		}
		checkIDs = append(checkIDs, ck.ID)
	}

	hasBlock := false
	for _, iss := range issues {
		if iss.Severity == ADSeverityBlock {
			hasBlock = true
			break
		}
	}
	ready := len(checks) >= AIDraftMinAChecks && !hasScaffold && !hasBlock
	complete := ready && h2Count >= AIDraftMinHeadings && bodyRunes >= AIDraftMinBodyRunes && len(issues) == 0

	var missingRequired []string
	if len(checks) == 0 {
		missingRequired = append(missingRequired, "可验证验收用例（AT-/AC-/TC-）")
	}

	summary := buildATSummary(ready, complete, len(checks), format, len(issues))
	return ArtifactTemplateReport{
		Artifact:         AT,
		TemplateVersion:  ATStandardTemplateVersion,
		File:             strings.TrimSpace(file),
		Ready:            ready,
		Complete:         complete,
		Format:           format,
		Summary:          summary,
		Counts:           ArtifactTemplateCounts{H2Sections: h2Count, BodyRunes: bodyRunes, Checks: len(checks)},
		MissingRequired:  missingRequired,
		CheckIDs:         checkIDs,
		HasAssertableGWT: len(checks) > 0,
		Issues:           issues,
	}
}

func buildATSummary(ready, complete bool, checkCount int, format string, issueCount int) string {
	formatLabel := "未识别格式"
	switch format {
	case ATFormatGWTParagraphs:
		formatLabel = "Given/When/Then 段落格式"
	case ATFormatMarkdownTable:
		formatLabel = "标准 Markdown 验收表格格式"
	}
	if !ready {
		return fmt.Sprintf("AT 存在解析阻断（当前被验收台识别为 %d 条用例，共 %d 个诊断问题），请按诊断位置修正后再提交。", checkCount, issueCount)
	}
	if complete {
		return fmt.Sprintf("AT 规范体检通过：共识别 %d 条可验证验收用例（%s），0 告警。", checkCount, formatLabel)
	}
	return fmt.Sprintf("AT 已识别 %d 条可验证验收用例（%s），但有 %d 条结构完善建议。", checkCount, formatLabel, issueCount)
}

func detectATFormat(md string) string {
	// 与 ChecksFromAT 同序：先看代码块外是否存在有效 checkHeader 段落，否则就是表格。
	fence := ""
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if checkHeader.MatchString(line) {
			return ATFormatGWTParagraphs
		}
	}
	return ATFormatMarkdownTable
}

// diagnoseATParseFailure 在 DeliveryChecksFromAT 返回空时，逐行镜像 ChecksFromAT 与
// checksFromATTable 的规则，给出精确的错误码与行号定位。
func diagnoseATParseFailure(md string) []DesignIssue {
	var issues []DesignIssue
	add := func(code, path, text, advice string) {
		issues = append(issues, DesignIssue{
			Severity: ADSeverityBlock,
			Code:     code,
			Path:     path,
			Text:     text,
			Hint:     advice,
		})
	}

	rawLines := strings.Split(md, "\n")
	tableChecks := checksFromATTable(md)
	hasValidTable := len(tableChecks) > 0

	// 1. 检查段落模式：定位重复编号、缺失 Given/When/Then，以及孤立 AT- 行阻断表格回落的陷阱。
	var curID string
	var curStartLine int
	var curLines []string
	seen := map[string]int{}
	sawHeader := false
	fence := ""

	validateParagraph := func() {
		if curID == "" {
			return
		}
		joined := strings.Join(curLines, " ")
		parts := checkParts.FindStringSubmatch(joined)
		if prevLine, dup := seen[curID]; dup {
			add(CodeATDuplicateID, fmt.Sprintf("line:%d", curStartLine),
				fmt.Sprintf("第 %d 行的验收编号 %s 与第 %d 行重复；重复编号会导致整份 AT 被验收台拒收", curStartLine, curID, prevLine),
				"为每条验收用例分配唯一编号（如 AT-01、AT-02）")
		} else if parts == nil || strings.Trim(parts[2], " \t，,；;。") == "" ||
			strings.Trim(parts[3], " \t，,；;。") == "" || strings.Trim(parts[4], " \t，,；;。") == "" {
			if hasValidTable {
				add(CodeATHeaderTableConflict, fmt.Sprintf("line:%d", curStartLine),
					fmt.Sprintf("第 %d 行出现以 %s 开头的孤立标题/列表项，阻断了解析器回落读取后续 Markdown 验收表格（表格中原本有 %d 条有效用例）",
						curStartLine, curID, len(tableChecks)),
					"删除正文或目录中该孤立编号行（或改写为普通描述文字），让整篇文档统一使用表格格式，或统一改写为完整 Given/When/Then 段落")
			} else {
				missing := missingGWTParts(joined, parts)
				add(CodeATIncompleteGWT, fmt.Sprintf("line:%d", curStartLine),
					fmt.Sprintf("第 %d 行的用例 %s 缺少 %s；任意一条缺项会导致整份 AT 解析返回 0 条", curStartLine, curID, strings.Join(missing, " / ")),
					"在该用例下补全非空的 `- Given：...`、`- When：...`、`- Then：...` 三要素")
			}
		} else {
			seen[curID] = curStartLine
		}
		curID, curStartLine, curLines = "", 0, nil
	}

	for idx, raw := range rawLines {
		lineNo := idx + 1
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			validateParagraph()
			fence = line[:3]
			continue
		}
		if header := checkHeader.FindStringSubmatch(line); header != nil {
			validateParagraph()
			sawHeader = true
			curID = header[1]
			curStartLine = lineNo
			curLines = append(curLines, header[2])
		} else if curID != "" {
			if strings.HasPrefix(line, "#") || (line == "" && checkParts.MatchString(strings.Join(curLines, " "))) {
				validateParagraph()
			} else if line != "" {
				curLines = append(curLines, strings.TrimLeft(line, "-+* \t"))
			}
		}
	}
	validateParagraph()
	if sawHeader {
		return issues
	}

	// 2. 若未进入段落模式，检查表格模式中的具体缺陷（重复编号、操作步骤/预期结果为空）。
	return diagnoseATTableFailure(rawLines)
}

func missingGWTParts(joined string, parts []string) []string {
	if parts != nil {
		var miss []string
		if strings.Trim(parts[2], " \t，,；;。") == "" {
			miss = append(miss, "Given")
		}
		if strings.Trim(parts[3], " \t，,；;。") == "" {
			miss = append(miss, "When")
		}
		if strings.Trim(parts[4], " \t，,；;。") == "" {
			miss = append(miss, "Then")
		}
		if len(miss) > 0 {
			return miss
		}
	}
	low := strings.ToLower(joined)
	var miss []string
	if !strings.Contains(low, "given") {
		miss = append(miss, "Given")
	}
	if !strings.Contains(low, "when") {
		miss = append(miss, "When")
	}
	if !strings.Contains(low, "then") {
		miss = append(miss, "Then")
	}
	if len(miss) == 0 {
		return []string{"按 Given → When → Then 顺序排列的完整内容"}
	}
	return miss
}

func diagnoseATTableFailure(rawLines []string) []DesignIssue {
	type cols struct {
		id, name, given, when, then int
	}
	parseRow := func(line string) []string {
		s := strings.TrimSpace(line)
		if !strings.HasPrefix(s, "|") || !strings.HasSuffix(s, "|") {
			return nil
		}
		s = strings.TrimSuffix(strings.TrimPrefix(s, "|"), "|")
		parts := strings.Split(s, "|")
		for i := range parts {
			p := htmlBR.ReplaceAllString(parts[i], "；")
			p = strings.TrimSpace(strings.Trim(strings.TrimSpace(p), "*`"))
			parts[i] = p
		}
		return parts
	}
	detectCols := func(headers []string) (cols, bool) {
		c := cols{id: -1, name: -1, given: -1, when: -1, then: -1}
		for i, h := range headers {
			lh := strings.ToLower(h)
			switch {
			case c.id < 0 && (strings.Contains(h, "编号") || lh == "id" || strings.Contains(lh, "case id") || strings.Contains(lh, "tc id") || strings.Contains(lh, "tc-id") || (strings.Contains(h, "用例") && strings.Contains(lh, "id"))):
				c.id = i
			case c.name < 0 && (strings.Contains(h, "场景") || strings.Contains(h, "名称") || strings.Contains(h, "标题") || strings.Contains(lh, "name") || strings.Contains(lh, "title")):
				c.name = i
			case c.given < 0 && (strings.Contains(h, "前置") || strings.Contains(h, "前提") || strings.Contains(lh, "given")):
				c.given = i
			case c.when < 0 && (strings.Contains(h, "步骤") || strings.Contains(h, "操作") || strings.Contains(h, "方法") || strings.Contains(lh, "when") || strings.Contains(lh, "step")):
				c.when = i
			case c.then < 0 && (strings.Contains(h, "预期") || strings.Contains(h, "断言") || strings.Contains(h, "结果") || strings.Contains(lh, "then") || strings.Contains(lh, "expect")):
				c.then = i
			}
		}
		return c, c.id >= 0 && c.when >= 0 && c.then >= 0
	}

	var issues []DesignIssue
	seen := map[string]int{}
	fence := ""
	var cur *cols
	for i := 0; i < len(rawLines); i++ {
		lineNo := i + 1
		line := strings.TrimSpace(rawLines[i])
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			cur = nil
			continue
		}
		if !strings.HasPrefix(line, "|") {
			cur = nil
			continue
		}
		if cur == nil {
			if i+1 < len(rawLines) && tableSep.MatchString(strings.TrimSpace(rawLines[i+1])) {
				if headers := parseRow(line); headers != nil {
					if c, ok := detectCols(headers); ok {
						cur = &c
						i++
					}
				}
			}
			continue
		}
		cells := parseRow(line)
		if len(cells) == 0 {
			cur = nil
			continue
		}
		get := func(idx int) string {
			if idx < 0 || idx >= len(cells) {
				return ""
			}
			return cells[idx]
		}
		idCell := get(cur.id)
		idMatch := checkIDOnly.FindStringSubmatch(idCell)
		if idMatch == nil {
			continue
		}
		id := idMatch[1]
		if prevLine, dup := seen[id]; dup {
			issues = append(issues, DesignIssue{
				Severity: ADSeverityBlock,
				Code:     CodeATDuplicateID,
				Path:     fmt.Sprintf("line:%d", lineNo),
				Text:     fmt.Sprintf("第 %d 行表格用例编号 %s 与第 %d 行重复；重复编号会导致整份 AT 表格解析失败", lineNo, id, prevLine),
				Hint:     "修正重复的用例编号确保全篇唯一",
			})
			continue
		}
		seen[id] = lineNo
		w := get(cur.when)
		t := get(cur.then)
		if w == "" || t == "" {
			var miss []string
			if w == "" {
				miss = append(miss, "操作步骤/When")
			}
			if t == "" {
				miss = append(miss, "预期结果/Then")
			}
			issues = append(issues, DesignIssue{
				Severity: ADSeverityBlock,
				Code:     CodeATTableInvalid,
				Path:     fmt.Sprintf("line:%d", lineNo),
				Text:     fmt.Sprintf("第 %d 行表格用例 %s 缺少 %s；任意一行缺项会导致整份 AT 表格解析失败", lineNo, id, strings.Join(miss, " / ")),
				Hint:     "补齐该行的操作步骤与预期结果单元格",
			})
		}
	}
	return issues
}

func extractMarkdownH2Headings(md string) []string {
	var out []string
	fence := ""
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if strings.HasPrefix(line, "## ") {
			title := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if title != "" {
				out = append(out, title)
			}
		}
	}
	return out
}

func findPlaceholderMarker(md string) (string, bool) {
	// 跳过围栏代码块里的示例文案，只检查正文。
	var b strings.Builder
	fence := ""
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	body := b.String()
	low := strings.ToLower(body)
	for _, marker := range AIDraftPlaceholderMarkers {
		if strings.Contains(low, strings.ToLower(marker)) {
			return marker, true
		}
	}
	for _, word := range []string{"todo", "tbd"} {
		if containsWord(low, word) {
			return strings.ToUpper(word), true
		}
	}
	return "", false
}
