package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// 本文件定义工作项「引导式预检、Spec Kit 阶段进度、AD 技术栈核对与待处理决策」的纯领域计算（#IL1P9Q / #IL1PGB）。
//
// 严格遵循确定性原则：只吃值输入、不碰 IO 与时钟，所有结论与建议均来自账本中的真实文档、
// 工作项与执行事实，绝不捏造测试数、digest、AI 输出或不存在的数据表。

// ItemDocStatus 表示一项前置上下文文档的就绪情况。
type ItemDocStatus struct {
	Key     string `json:"key"`     // brd | ad | prd | at | backlog
	Label   string `json:"label"`   // 展示名
	Ready   bool   `json:"ready"`   // 是否已存在版本
	Version string `json:"version"` // 最新版本号（空表示暂无）
	Source  string `json:"source,omitempty"`
}

// ItemGuidanceStage 表示工作项五步轨道上的单个阶段。
//
// 键、序号、名称与说明只有 item_stage.go 一处定义：这里不再各自拼字符串，
// 前端步骤条、引导与审计快照读到的都是同一份（Gitee #IL2RJC）。
type ItemGuidanceStage struct {
	Key     string   `json:"key"`               // prepare | clarify | plan | build | verify
	Index   int      `json:"index"`             // 1..5
	Name    string   `json:"name"`              // Prepare/Specify | Clarify | Plan | Build | Verify
	Label   string   `json:"label"`             // 中文阶段名
	Status  string   `json:"status"`            // pending | waiting | running | done | blocked | skipped
	Summary string   `json:"summary"`           // 一句话真实状态
	Unknown []string `json:"unknown,omitempty"` // 判不了/不该虚标绿的地方，页面如实展示
	// Halves 是合成阶段拆开的两半（目前只有 Prepare：准入 + 规格）。
	// 页面据此在同一个面板里分开说「准入判过什么」与「spec.md 是哪一版」。
	Halves []ItemStageHalf `json:"halves,omitempty"`
}

// prepareHalves 从已算好的管线里取 Prepare 的两半（准入 + 规格）。
//
// 不再重算：管线里那两份就是页面看到的同一份，避免「合成状态」与「拆开说」两处漂移。
func prepareHalves(pipeline []ItemGuidanceStage) struct{ admit, spec ItemStageHalf } {
	out := struct{ admit, spec ItemStageHalf }{}
	for _, st := range pipeline {
		if st.Key != ItemStagePrepare {
			continue
		}
		if len(st.Halves) > 0 {
			out.admit = st.Halves[0]
		}
		if len(st.Halves) > 1 {
			out.spec = st.Halves[1]
		}
	}
	return out
}

// ItemStageHalf 是合成阶段里的一半结论（目前只有 Prepare 由准入与规格两半合成）。
type ItemStageHalf struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

// ItemStageSnapshot 表示历史已完成工作项在缺少独立 AI Spec 产出时的只读阶段证据快照（#IL2326）。
// 全部内容由关联提交锁定的历史文档与账本事实确定性拼装，显式标注来源，绝不伪造 AI 产出。
type ItemStageSnapshot struct {
	Title    string   `json:"title"`
	Source   string   `json:"source"`
	Commit   string   `json:"commit,omitempty"`
	Versions []string `json:"versions,omitempty"`
	Markdown string   `json:"markdown"`
}

// ItemStageEvidence 汇聚 STEP 1 / STEP 2 / STEP 3 的历史只读阶段证据快照。
type ItemStageEvidence struct {
	Specify *ItemStageSnapshot `json:"specify,omitempty"`
	Clarify *ItemStageSnapshot `json:"clarify,omitempty"`
	Plan    *ItemStageSnapshot `json:"plan,omitempty"`
}

// ItemDecisionAction 描述待办决策卡上的建议动作，前端据此决定渲染哪些操作入口。
type ItemDecisionAction struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Primary bool   `json:"primary,omitempty"`
}

// ItemPendingDecision 是当前真正阻塞推进、需要人拍板或确认的一项待办。
type ItemPendingDecision struct {
	Kind      string               `json:"kind"` // admit | ai_clarify | ai_plan_ready | ai_plan_stale | clarification | plan_review | plan_revise | review_rework | rework_pending | review_recheck | intervene | tag
	Level     string               `json:"level"`
	Stage     string               `json:"stage"`
	Title     string               `json:"title"`
	Summary   string               `json:"summary"`
	Reasons   []string             `json:"reasons,omitempty"`
	Questions []SpecQuestion       `json:"questions,omitempty"`
	Actions   []ItemDecisionAction `json:"actions,omitempty"`
}

// ItemAdmitSuggestions 是基于真实文档与同单元记录推导出的准入预填建议。
// 建议仅供人核对点选，必须由人显式提交才会落账。
type ItemAdmitSuggestions struct {
	Data        []string `json:"data,omitempty"`
	AcceptBy    string   `json:"acceptBy,omitempty"`
	ComplyBy    string   `json:"complyBy,omitempty"`
	MissingKeys []string `json:"missingKeys,omitempty"`
}

// ItemCurrentInputs 返回工作项当前已落账的准入输入，避免前端再从事实摘要拼凑。
type ItemCurrentInputs struct {
	Accept   []string `json:"accept,omitempty"`
	Data     []string `json:"data,omitempty"`
	AcceptBy string   `json:"acceptBy,omitempty"`
	ComplyBy string   `json:"complyBy,omitempty"`
}

// ItemStackNotice 如实揭示 AD 文档声明的技术栈与当前内置编译沙箱执行器的边界差异。
type ItemStackNotice struct {
	Declared  []string `json:"declared,omitempty"`
	Supported []string `json:"supported"`
	Mismatch  bool     `json:"mismatch"`
	Message   string   `json:"message,omitempty"`
}

// ItemGuidance 是 GET /api/items/{id} 附带的完整引导与阶段视图。
type ItemGuidance struct {
	Docs             []ItemDocStatus      `json:"docs"`
	Pipeline         []ItemGuidanceStage  `json:"pipeline"`
	PendingDecision  *ItemPendingDecision `json:"pendingDecision,omitempty"`
	Suggestions      ItemAdmitSuggestions `json:"suggestions"`
	CurrentInputs    ItemCurrentInputs    `json:"currentInputs"`
	AdmitChecks      []AdmitCheck         `json:"admitChecks,omitempty"`
	StackNotice      *ItemStackNotice     `json:"stackNotice,omitempty"`
	ModelConfigured  bool                 `json:"modelConfigured"`
	ModelName        string               `json:"modelName,omitempty"`
	SpecLocked       bool                 `json:"specLocked"`
	SpecLockedReason string               `json:"specLockedReason,omitempty"`
	AIPlanStale      bool                 `json:"aiPlanStale,omitempty"`
	ReviewLocked     bool                 `json:"reviewLocked"`
	ReviewVerdict    string               `json:"reviewVerdict,omitempty"` // "" | pass | changes_requested | unknown
	ReviewSummary    string               `json:"reviewSummary,omitempty"`
	ReviewStale      bool                 `json:"reviewStale,omitempty"`
	ReviewRunning    bool                 `json:"reviewRunning,omitempty"`
	ReviewStage      string               `json:"reviewStage,omitempty"`
	ReworkCount      int                  `json:"reworkCount,omitempty"`
	ReworkReason     string               `json:"reworkReason,omitempty"`
	ReworkRunning    bool                 `json:"reworkRunning,omitempty"`
	ReworkStage      string               `json:"reworkStage,omitempty"`
	StageEvidence    *ItemStageEvidence   `json:"stageEvidence,omitempty"`
	// PrepareAdmit / PrepareSpec 是 Prepare 合成前的两半结论（Gitee #IL2RJC）。
	// 页面在 Prepare 面板里要分别展示「准入核查」与「spec.md」，不能只给一个合成状态：
	// 合成状态是 done 时也可能只是「准入过了、spec 沿用基线」，那是两件不同的事。
	PrepareAdmit ItemStageHalf `json:"prepareAdmit"`
	PrepareSpec  ItemStageHalf `json:"prepareSpec"`
	// StageRecords 是五步「谁做的、什么模型、输入哪一版」的成文结论（Gitee #IL2RJC）。
	// 字段全部来自账本已有记录；缺的就写进 Unknown，不拿配置默认值补。
	StageRecords []ItemStageRecord `json:"stageRecords"`
}

// ItemGuidanceInput 是计算工作项引导视图所需的全部事实输入。
type ItemGuidanceInput struct {
	ID                    string
	Title                 string
	Kind                  string
	Run                   string
	Tag                   string
	ReadOnly              bool
	Blocked               string
	Failed                string
	HasWorkflow           bool
	WaitingForTag         bool
	Step                  int
	StepsTotal            int
	Accept                []string
	Data                  []string
	AcceptBy              string
	ComplyBy              string
	Admit                 AdmitResult
	Spec                  *SpecDelivery
	Docs                  []ItemDocStatus
	ADText                string
	BacklogText           string
	SiblingData           []string
	TestPass              int
	TestTotal             int
	TestScope             string
	BuildDigest           string
	DeployURL             string
	CanConfirmAdmit       bool
	ModelConfigured       bool
	ModelName             string
	JavaVueToolchainReady bool
	ExistingCodeFiles     map[string]string
	ExecutionPlan         *ExecutionPlan
	UnitProfile           string
	AISpecReady           bool
	AISpecModel           string
	AIClarifyQuestions    []string
	AIClarifyAnswered     bool
	AIClarifyChecked      bool
	AIClarifyAutoResolved bool
	AIPlanReady           bool
	AIPlanModel           string
	AIPlanStale           bool
	LatestClarifySeq      int
	LatestPlanSeq         int
	LatestClarifyAt       string
	LatestPlanAt          string
	ReviewVerdict         string
	ReviewSummary         string
	ReviewStale           bool
	ReviewRunning         bool
	ReviewStage           string
	ReworkCount           int
	ReworkReason          string
	ReworkRunning         bool
	ReworkStage           string
	StageEvidence         *ItemStageEvidence
	// 五步口径下每步的真实模型与输入版本（Gitee #IL2RJC）：没记就留空，
	// 由 BuildItemGuidance 落成「判不了」，不拿配置默认值冒充实际调用。
	StageModels        ItemStageModels
	StageInputVersions ItemStageInputVersions
}

// ItemStageModels 是五步各自的真实模型名。空串 = 账本没记（人做的或历史记录缺字段）。
type ItemStageModels struct {
	Prepare string
	Clarify string
	Plan    string
	Build   string
}

// ItemStageInputVersions 是五步各自「读的哪一版输入」的成文说明。
//
// 用文字而不是结构：输入可能是 Backlog 版本、AD 版本、提交号或验收清单绑定的提交，
// 页面要能原样说清「这一版是什么」，而不是让读的人再猜一遍字段含义。
type ItemStageInputVersions struct {
	Prepare string
	Clarify string
	Plan    string
	Build   string
	Verify  string
}

// AIReviewBlocker 描述 AI 代码评审确认的一条可机读阻塞缺陷，供下游 AI 研发自动整改定点修复（#IL281E）。
type AIReviewBlocker struct {
	ID          string `json:"id,omitempty"`
	File        string `json:"file,omitempty"`
	Symbol      string `json:"symbol,omitempty"`
	Lines       string `json:"lines,omitempty"`
	Evidence    string `json:"evidence,omitempty"`
	Requirement string `json:"requirement,omitempty"`
	Fix         string `json:"fix,omitempty"`
	Verify      string `json:"verify,omitempty"`
}

// AIReviewStructured 是 AI 代码评审的结构化结论契约，兼容 review.md 末尾 JSON 块与纯文本回落（#IL281E）。
type AIReviewStructured struct {
	Verdict           string            `json:"verdict"` // "pass" | "changes_requested" | "needs_verification" | "unknown"
	Summary           string            `json:"summary,omitempty"`
	Blockers          []AIReviewBlocker `json:"blockers,omitempty"`
	NeedsVerification []string          `json:"needsVerification,omitempty"`
	Suggestions       []string          `json:"suggestions,omitempty"`
	HasStructured     bool              `json:"-"`
}

var (
	reviewJSONCommentRe = regexp.MustCompile(`(?is)<!--\s*i3-review-json\s*(.*?)\s*-->`)
	reviewJSONFenceRe   = regexp.MustCompile("(?is)```json\\s*(\\{.*?\\})\\s*```")
	explicitVerdictRe   = regexp.MustCompile(`(?i)结论\s*[:：]\s*([^\n。；;]+)`)
	// 屏蔽否定词组合，避免「无需修改」「无阻断」「不存在阻塞」触发阻塞子串误判（#IL281E）。
	reviewNegationReplacer = strings.NewReplacer(
		"不需要修改", "",
		"无需修改", "",
		"无须修改", "",
		"没有需修改", "",
		"不存在阻塞", "",
		"未发现阻塞", "",
		"无阻塞", "",
		"没有阻塞", "",
		"不构成阻塞", "",
		"非阻塞", "",
		"不存在阻断", "",
		"未发现阻断", "",
		"无阻断", "",
		"没有阻断", "",
		"不构成阻断", "",
		"非阻断", "",
		"无严重不符", "",
		"不存在严重不符", "",
		"未打回", "",
		"不打回", "",
	)
)

func normalizeAIReviewVerdict(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "pass", "approved", "ok", "通过", "评审通过", "准予通过":
		return "pass"
	case "changes_requested", "fail", "failed", "reject", "rejected", "需修改", "需要修改", "不通过", "未通过", "打回":
		return "changes_requested"
	case "needs_verification", "need_verification", "判不了", "证据不足", "待核查":
		return "needs_verification"
	case "unknown":
		return "unknown"
	default:
		return ""
	}
}

func truncateReviewSummary(s string) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) > 140 {
		return string(rs[:140]) + "…"
	}
	return s
}

func extractAIReviewStructuredJSON(raw string) (AIReviewStructured, bool) {
	tryDecode := func(payload string) (AIReviewStructured, bool) {
		payload = strings.TrimSpace(payload)
		if !strings.HasPrefix(payload, "{") {
			if idx := strings.IndexByte(payload, '{'); idx >= 0 {
				if end := strings.LastIndexByte(payload, '}'); end > idx {
					payload = payload[idx : end+1]
				}
			}
		}
		var st AIReviewStructured
		if err := json.Unmarshal([]byte(payload), &st); err != nil {
			return AIReviewStructured{}, false
		}
		verdict := normalizeAIReviewVerdict(st.Verdict)
		if verdict == "" {
			if len(st.Blockers) > 0 {
				verdict = "changes_requested"
			} else {
				return AIReviewStructured{}, false
			}
		}
		st.Verdict = verdict
		st.Summary = truncateReviewSummary(st.Summary)
		st.HasStructured = true
		return st, true
	}

	// 1) 优先提取最后一个 <!-- i3-review-json ... --> 注释块。
	if matches := reviewJSONCommentRe.FindAllStringSubmatch(raw, -1); len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			if st, ok := tryDecode(matches[i][1]); ok {
				return st, true
			}
		}
	}
	// 2) 其次回退到末尾 fenced ```json { ... } ``` 块（仅接受包含有效 verdict/blockers 的评审结构对象）。
	if matches := reviewJSONFenceRe.FindAllStringSubmatch(raw, -1); len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			if st, ok := tryDecode(matches[i][1]); ok {
				return st, true
			}
		}
	}
	return AIReviewStructured{}, false
}

// ParseAIReviewStructured 从 review.md 提取结构化评审结果；缺失或损坏 JSON 块时优雅回退到纯文本结论解析（#IL281E）。
func ParseAIReviewStructured(text string) AIReviewStructured {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return AIReviewStructured{}
	}
	if st, ok := extractAIReviewStructuredJSON(raw); ok {
		if st.Summary == "" {
			_, proseSummary := parseAIReviewProseVerdict(raw)
			st.Summary = proseSummary
		}
		return st
	}
	verdict, summary := parseAIReviewProseVerdict(raw)
	return AIReviewStructured{
		Verdict:       verdict,
		Summary:       summary,
		HasStructured: false,
	}
}

// ParseAIReviewVerdict 从 review.md 的「评审结论」小节或结构化 JSON 块确定性解析评审结果（#IL1Y69 / #IL281E）。
// 仅依据明确出现的结论判别：无法确认时返回 unknown，绝不臆造「通过」。
func ParseAIReviewVerdict(reviewText string) (verdict string, summary string) {
	if strings.TrimSpace(reviewText) == "" {
		return "", ""
	}
	st := ParseAIReviewStructured(reviewText)
	return st.Verdict, st.Summary
}

func parseAIReviewProseVerdict(raw string) (verdict string, summary string) {
	// 剔除末尾结构化注释块和 JSON 代码块，避免污染正文结论提取。
	prose := reviewJSONCommentRe.ReplaceAllString(raw, "")
	prose = strings.TrimSpace(prose)
	if prose == "" {
		return "unknown", ""
	}
	lines := strings.Split(prose, "\n")
	// 优先截取「1. 评审结论」到下一个二级标题之间的正文；若模型未按标准标题分段，则取前 12 行非空文本。
	var section []string
	inConclusion := false
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### ") {
			if inConclusion {
				break
			}
			if strings.Contains(t, "评审结论") || strings.Contains(t, "结论") {
				inConclusion = true
				continue
			}
		}
		if inConclusion {
			section = append(section, t)
		}
	}
	if len(section) == 0 {
		for _, ln := range lines {
			t := strings.TrimSpace(ln)
			if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "```") {
				continue
			}
			section = append(section, t)
			if len(section) >= 12 {
				break
			}
		}
	}

	cleanLine := func(s string) string {
		s = strings.TrimLeft(strings.TrimSpace(s), "-*•> ")
		s = strings.ReplaceAll(s, "**", "")
		s = strings.ReplaceAll(s, "`", "")
		return strings.TrimSpace(s)
	}
	cleaned := make([]string, 0, len(section))
	for _, ln := range section {
		if c := cleanLine(ln); c != "" {
			cleaned = append(cleaned, c)
		}
	}
	joined := strings.Join(cleaned, " ")
	if len(cleaned) > 0 {
		summary = cleaned[0]
		if len([]rune(summary)) < 24 && len(cleaned) > 1 {
			summary = summary + " " + cleaned[1]
		}
		summary = truncateReviewSummary(summary)
	}

	// 1) 优先匹配显式「结论：...」声明首词，避免正文中回溯历史（「此前曾未通过但现已修复」）覆盖当前明确结论。
	for _, ln := range cleaned {
		if m := explicitVerdictRe.FindStringSubmatch(ln); len(m) >= 2 {
			clause := strings.TrimLeft(strings.TrimSpace(m[1]), "【[「(（ ")
			clauseLower := strings.ToLower(clause)
			switch {
			case strings.HasPrefix(clause, "不通过"),
				strings.HasPrefix(clause, "未通过"),
				strings.HasPrefix(clause, "需修改"),
				strings.HasPrefix(clause, "需要修改"),
				strings.HasPrefix(clause, "打回"),
				strings.HasPrefix(clause, "拒绝"),
				strings.HasPrefix(clause, "阻断"),
				strings.HasPrefix(clauseLower, "changes_requested"),
				strings.HasPrefix(clauseLower, "fail"):
				return "changes_requested", summary
			case strings.HasPrefix(clause, "判不了"),
				strings.HasPrefix(clause, "证据不足"),
				strings.HasPrefix(clause, "待核查"),
				strings.HasPrefix(clauseLower, "needs_verification"):
				return "needs_verification", summary
			case strings.HasPrefix(clause, "通过"),
				strings.HasPrefix(clause, "准予通过"),
				strings.HasPrefix(clause, "评审通过"),
				strings.HasPrefix(clauseLower, "pass"):
				return "pass", summary
			}
		}
	}

	// 2) 未命中显式「结论：」前缀时，先剥离否定词组合再依次匹配阻塞、判不了与通过信号。
	sanitized := reviewNegationReplacer.Replace(joined)
	changesSignals := []string{"需修改", "不通过", "未通过", "打回", "拒绝", "阻断", "严重不符", "存在阻塞"}
	for _, sig := range changesSignals {
		if strings.Contains(sanitized, sig) {
			return "changes_requested", summary
		}
	}
	needsVerifySignals := []string{"判不了", "needs_verification", "证据不足"}
	sanitizedLower := strings.ToLower(sanitized)
	for _, sig := range needsVerifySignals {
		if strings.Contains(sanitizedLower, sig) {
			return "needs_verification", summary
		}
	}
	passSignals := []string{"结论：通过", "结论: 通过", "结论:通过", "评审通过", "可进入 AT 验收", "准予通过"}
	for _, sig := range passSignals {
		if strings.Contains(sanitized, sig) {
			return "pass", summary
		}
	}
	return "unknown", summary
}

// ComputeSpecLock 判断工作项的 Spec Kit 规格/澄清/方案与代码评审是否已进入只读锁定态。
// 业务不变量：
//   - 执行中、已完成机器交付待打 tag（waiting/verified）、已打 tag/已发布或历史只读的工作项，
//     spec.md / 澄清 / plan.md 一律锁定只读，避免覆盖或污染已交付基线；
//   - 代码评审（review.md）允许在待打 tag 阶段运行，一旦打 tag/发布或处于执行中则锁定只读。
func ComputeSpecLock(run, tag string, waitingForTag, readOnly bool) (specLocked bool, reason string, reviewLocked bool) {
	if readOnly {
		return true, "该工作项处于历史只读状态，Spec 规格与方案已锁定，仅支持查看", true
	}
	if tag != "" || run == "tagged" || run == "published" {
		return true, "该工作项已打 tag/已发布，Spec 规格与方案已锁定只读；如需变更请新建工作项", true
	}
	if waitingForTag || run == "waiting" || run == "verified" {
		return true, "该工作项已完成机器交付并进入待验收/打 tag 阶段，Spec 规格与方案已锁定只读，仅支持查看", false
	}
	if run == "running" {
		return true, "该工作项正在执行交付流水线，执行期间 Spec 规格与方案已锁定，仅支持查看", true
	}
	return false, "", false
}

var (
	// 匹配形如 fee.bill.amount、dm8.fg_01_invest 的表/字段限定名。
	qualifiedDataPattern = regexp.MustCompile(`\b([a-zA-Z][a-zA-Z0-9_]{1,24}\.[a-zA-Z][a-zA-Z0-9_]{1,32}(?:\.[a-zA-Z][a-zA-Z0-9_]{1,32})?)\b`)
	// 匹配形如 FG-01/02/03/04/06/07 或 FG-01 的业务表编号组。
	tableCodeGroupPattern = regexp.MustCompile(`\b([A-Z]{2,5})-(\d{2,3}(?:/\d{2,3})*)\b`)
	// 匹配反引号里常见的库表/字段蛇形标识。
	backtickIdentPattern = regexp.MustCompile("`([a-z][a-z0-9_]{2,36})`")
	// 排除代码文件、环境文件、版本号与 HTTP 路径后缀，避免把 fields.ts、staging.env 误当成数据表。
	nonDataSuffixes = map[string]bool{
		"md": true, "ts": true, "js": true, "cjs": true, "mjs": true, "go": true,
		"vue": true, "css": true, "html": true, "json": true, "yml": true, "yaml": true,
		"txt": true, "sql": true, "sh": true, "env": true, "java": true, "xml": true,
		"png": true, "jpg": true, "jpeg": true, "pdf": true, "svg": true,
		"com": true, "cn": true, "org": true, "net": true, "io": true, "local": true,
		"example": true, "http": true,
	}
	nonDataPrefixes = map[string]bool{
		"http": true, "https": true, "www": true, "e": true, "v": true,
		"api": true, "item": true, "spec": true, "plan": true, "tasks": true,
		"sha": true, "good": true, "staging": true,
	}
)

// ExtractDataScopeSuggestions 从工作项自身文案、单元 AD/Backlog 正文及同单元已有工作项里提取候选数据范围。
// 只返回文本中真实出现过的标识，提取不到时返回空切片，绝不编造虚构库表。
func ExtractDataScopeSuggestions(title string, accept []string, adText, backlogText string, siblingData []string) []string {
	out := make([]string, 0, 10)
	seen := map[string]bool{}
	add := func(raw string) {
		val := strings.TrimSpace(raw)
		if val == "" || len(out) >= 10 {
			return
		}
		key := strings.ToLower(val)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, val)
	}

	itemText := title + "\n" + strings.Join(accept, "\n")
	extractIdentifiersInto(itemText, add)
	for _, s := range siblingData {
		add(s)
	}
	extractIdentifiersInto(adText, add)
	extractIdentifiersInto(backlogText, add)
	return out
}

func extractIdentifiersInto(text string, add func(string)) {
	if strings.TrimSpace(text) == "" {
		return
	}
	for _, m := range qualifiedDataPattern.FindAllStringSubmatch(text, 32) {
		cand := m[1]
		parts := strings.Split(cand, ".")
		first := strings.ToLower(parts[0])
		last := strings.ToLower(parts[len(parts)-1])
		if nonDataPrefixes[first] || nonDataSuffixes[last] {
			continue
		}
		add(cand)
	}
	for _, m := range tableCodeGroupPattern.FindAllStringSubmatch(text, 16) {
		prefix := strings.ToLower(m[1])
		if prefix == "us" || prefix == "ac" || prefix == "dm" || prefix == "h2" || prefix == "v" || prefix == "sha" {
			continue
		}
		nums := strings.Split(m[2], "/")
		for _, num := range nums {
			if num != "" {
				add(prefix + "_" + num)
			}
		}
	}
	for _, m := range backtickIdentPattern.FindAllStringSubmatch(text, 24) {
		if strings.Contains(m[1], "_") {
			add(m[1])
		}
	}
}

// DetectADStackNotice 从单元 AD 正文识别架构声明的技术栈，并与当前容器实际安装的工具链做诚实比对。
func DetectADStackNotice(adText string, javaVueReady bool) *ItemStackNotice {
	return DetectUnitStackNotice(StackResolveInput{ADText: adText}, javaVueReady)
}

// DetectUnitStackNotice 综合 AD 声明与存量源码特征，按统一五级优先级输出面向工作项的技术栈提示。
func DetectUnitStackNotice(in StackResolveInput, javaVueReady bool) *ItemStackNotice {
	decision := ResolveUnitStack(in)
	supported := []string{"Java Spring Boot (JDK 21 / V5)", "Vue 3 (Vite)", "Go", "TypeScript (Node.js 24)"}
	if !javaVueReady {
		supported = []string{"Go", "TypeScript (Node.js 24)"}
	}

	declared := append([]string(nil), decision.Declared...)
	switch decision.Stack {
	case UnitStackPython:
		if len(declared) == 0 {
			declared = []string{"Python"}
		}
		return &ItemStackNotice{
			Declared:  declared,
			Supported: supported,
			Mismatch:  true,
			Message: fmt.Sprintf(
				"AD 架构声明了 %s；AI 规格与方案会严格遵循 AD 技术栈产出，但当前内置自动构建沙箱支持 %s（尚未内置 Python 编译链，不会静默伪装生成其他语言）。",
				strings.Join(declared, " + "),
				strings.Join(supported, " / "),
			),
		}
	case UnitStackGo:
		if len(declared) == 0 {
			declared = []string{"Go"}
		}
		if decision.Source == StackSourceExistingRepo {
			return &ItemStackNotice{
				Declared:  declared,
				Supported: supported,
				Mismatch:  false,
				Message:   "检测到仓内已有 Go 工程（go.mod）；将保持 Go 技术栈编译、测试与打包，不会自动切换为 Java。",
			}
		}
		return &ItemStackNotice{
			Declared:  declared,
			Supported: supported,
			Mismatch:  false,
			Message: fmt.Sprintf(
				"AD 架构声明了 %s；当前容器已就绪 Go 离线构建与测试工具链，发起执行将按 Go 单模块工程编译、测试并打包。",
				strings.Join(declared, " + "),
			),
		}
	case UnitStackTypeScript:
		if len(declared) == 0 {
			declared = []string{"TypeScript / Node.js"}
		}
		return &ItemStackNotice{
			Declared:  declared,
			Supported: supported,
			Mismatch:  false,
			Message: fmt.Sprintf(
				"AD 架构声明了 %s；当前容器已就绪 Node.js 24 + TypeScript 离线工具链，发起执行将按 TypeScript 工程编译、测试并打包。",
				strings.Join(declared, " + "),
			),
		}
	default:
		// 企业标准 Java V5（显式声明、存量 Java 或默认 P4）
		isDefault := decision.Source == StackSourceDefaultJava
		if len(declared) == 0 {
			declared = []string{"Java 21 + Spring Boot 3 (V5)", "Vue 3"}
		}
		if !javaVueReady {
			prefix := fmt.Sprintf("AD 架构声明了 %s", strings.Join(declared, " + "))
			if isDefault {
				prefix = "当前未显式指定开发语言，默认采用企业标准 Java 21 + Spring Boot 3 (V5) + Vue 3 代码模板"
			}
			return &ItemStackNotice{
				Declared:  declared,
				Supported: supported,
				Mismatch:  true,
				Message: fmt.Sprintf(
					"%s；但当前运行环境缺少离线 JDK 21 / Maven / Vue 3 工具链（内置可用：%s），执行生成将被拦截且不会静默降级为 Go 脚手架。",
					prefix,
					strings.Join(supported, " / "),
				),
			}
		}
		if isDefault {
			return &ItemStackNotice{
				Declared:  declared,
				Supported: supported,
				Mismatch:  false,
				Message:   "当前未显式指定语言，默认采用企业标准 Java 21 + Spring Boot 3 (V5 · MyBatis-Plus + Flyway + PostgreSQL) + Vue 3 代码模板；当前容器离线 JDK 21 + Maven + Vue 3 工具链已就绪。",
			}
		}
		return &ItemStackNotice{
			Declared:  declared,
			Supported: supported,
			Mismatch:  false,
			Message: fmt.Sprintf(
				"AD 架构声明了 %s；当前容器已就绪 JDK 21 + Maven + Vue 3 离线工具链，发起执行将自动生成、编译测试并打包企业标准 Vue 3 + Java Spring Boot 3 (V5) 项目。",
				strings.Join(declared, " + "),
			),
		}
	}
}

// isAIPlanStale 检测重澄清后旧 plan.md 是否已过期（#IL29HO）。
// 仅在已有 AI 方案的前提下，以显式标记、账本 seq 或时间戳顺序确定性判定。
func isAIPlanStale(in ItemGuidanceInput) bool {
	if !in.AIPlanReady {
		return false
	}
	if in.AIPlanStale {
		return true
	}
	if in.LatestClarifySeq > 0 && in.LatestPlanSeq > 0 {
		return in.LatestClarifySeq > in.LatestPlanSeq
	}
	clarifyAt := strings.TrimSpace(in.LatestClarifyAt)
	planAt := strings.TrimSpace(in.LatestPlanAt)
	if clarifyAt != "" && planAt != "" {
		return clarifyAt > planAt
	}
	return false
}

// BuildItemGuidance 综合准入结论、AI Spec Kit 互动进度、规格交付状态、执行进度与真实证据，生成工作项引导视图。
func BuildItemGuidance(in ItemGuidanceInput) ItemGuidance {
	docs := in.Docs
	if docs == nil {
		docs = []ItemDocStatus{}
	}
	suggestions := buildAdmitSuggestions(in)
	current := ItemCurrentInputs{
		Accept:   in.Accept,
		Data:     in.Data,
		AcceptBy: in.AcceptBy,
		ComplyBy: in.ComplyBy,
	}
	decision := buildPendingDecision(in, suggestions)
	pipeline := buildGuidancePipeline(in, decision)
	halves := prepareHalves(pipeline)
	specLocked, specLockedReason, reviewLocked := ComputeSpecLock(in.Run, in.Tag, in.WaitingForTag, in.ReadOnly)
	var admitChecks []AdmitCheck
	if len(in.Admit.Checks) > 0 {
		admitChecks = append([]AdmitCheck(nil), in.Admit.Checks...)
	}
	return ItemGuidance{
		Docs:             docs,
		Pipeline:         pipeline,
		PendingDecision:  decision,
		Suggestions:      suggestions,
		CurrentInputs:    current,
		AdmitChecks:      admitChecks,
		StackNotice: DetectUnitStackNotice(StackResolveInput{
			Profile:       in.UnitProfile,
			ExecutionPlan: in.ExecutionPlan,
			ADText:        in.ADText,
			ExistingFiles: in.ExistingCodeFiles,
		}, in.JavaVueToolchainReady),
		ModelConfigured:  in.ModelConfigured,
		ModelName:        in.ModelName,
		SpecLocked:       specLocked,
		SpecLockedReason: specLockedReason,
		AIPlanStale:      !specLocked && isAIPlanStale(in),
		ReviewLocked:     reviewLocked,
		ReviewVerdict:    in.ReviewVerdict,
		ReviewSummary:    in.ReviewSummary,
		ReviewStale:      in.ReviewStale,
		ReviewRunning:    in.ReviewRunning,
		ReviewStage:      in.ReviewStage,
		ReworkCount:      in.ReworkCount,
		ReworkReason:     in.ReworkReason,
		ReworkRunning:    in.ReworkRunning,
		ReworkStage:      in.ReworkStage,
		StageEvidence:    in.StageEvidence,
		PrepareAdmit:     halves.admit,
		PrepareSpec:      halves.spec,
		StageRecords:     buildStageRecords(in, pipeline),
	}
}

// buildStageRecords 把五步的「谁做的、什么模型、输入哪一版」落成一份结论。
//
// 判断依据只有账本里已有的事实：模型名来自协作记录的 model 字段，输入版本来自
// 投影里的 Backlog / AD / 提交号 / 验收清单绑定提交。某一步没记模型时如实写
// 「判不了」而不是空着——空着会被读成「没有」，写出来才是「没记」。
func buildStageRecords(in ItemGuidanceInput, pipeline []ItemGuidanceStage) []ItemStageRecord {
	models := map[string]string{
		ItemStagePrepare: in.StageModels.Prepare,
		ItemStageClarify: in.StageModels.Clarify,
		ItemStagePlan:    in.StageModels.Plan,
		ItemStageBuild:   in.StageModels.Build,
	}
	versions := map[string]string{
		ItemStagePrepare: in.StageInputVersions.Prepare,
		ItemStageClarify: in.StageInputVersions.Clarify,
		ItemStagePlan:    in.StageInputVersions.Plan,
		ItemStageBuild:   in.StageInputVersions.Build,
		ItemStageVerify:  in.StageInputVersions.Verify,
	}
	// 谁是「做的人」：模型有记录就是 Agent 做的；澄清回答是人落的账，标 human；
	// 其余（没有 AI 记录、也没人落账）留空，Unknown 里说明判不了。
	humanStages := map[string]string{
		ItemStageClarify: "human", // 澄清的最终拍板由人落账（clarify_answer）
		ItemStageVerify:  "human", // 验收与打 tag 是人工闸
	}
	stageByKey := map[string]ItemGuidanceStage{}
	for _, st := range pipeline {
		stageByKey[st.Key] = st
	}

	out := make([]ItemStageRecord, 0, len(itemStageDefs))
	for _, def := range itemStageDefs {
		st := stageByKey[def.Key]
		rec := ItemStageRecord{
			Key: def.Key, Name: def.Name, Label: def.Label,
			Model: models[def.Key], InputVersion: versions[def.Key],
			Text: stageRecordText(st),
		}
		switch {
		case st.Status == "skipped":
			// 跳过的步骤既没调模型，也没读那一版输入：它是「沿用基线/不适用」，
			// 记成 agent 或 human 都会读成「有人在这一步做过事」。
			rec.Actor = "system"
			rec.Model, rec.InputVersion = "", ""
		case strings.TrimSpace(rec.Model) != "":
			rec.Actor = "agent"
		case humanStages[def.Key] != "" && st.Status != "pending":
			rec.Actor = humanStages[def.Key]
		}
		if st.Status == "pending" {
			// 还没开始的步骤同样不该带输入版本：那一版它还没读过。
			rec.InputVersion = ""
		}
		if st.Status == "done" && rec.Model == "" && rec.Actor != "human" {
			// 这一步做完了，但账本里没有模型记录：可能是确定性基线产出，也可能是人工写入。
			// 两种都可能时只能说判不了，不能替它挑一个说法。
			rec.Unknown = "账本没有记这一步用的是哪个模型（可能是系统基线产出，也可能是人写的）"
		}
		if st.Status == "done" && rec.InputVersion == "" {
			rec.Unknown = strings.TrimSpace(rec.Unknown + "；" + "账本没有记这一步读的是哪一版输入")
			rec.Unknown = strings.TrimPrefix(rec.Unknown, "；")
		}
		out = append(out, rec)
	}
	return out
}

// stageRecordText 是每一步的一句话摘要：状态 + 现有说明，外加判不了的地方。
func stageRecordText(st ItemGuidanceStage) string {
	parts := []string{st.Status}
	if strings.TrimSpace(st.Summary) != "" {
		parts = append(parts, st.Summary)
	}
	parts = append(parts, st.Unknown...)
	return strings.Join(parts, " · ")
}

func buildAdmitSuggestions(in ItemGuidanceInput) ItemAdmitSuggestions {
	missing := make([]string, 0, len(in.Admit.Reasons))
	for _, r := range in.Admit.Reasons {
		missing = append(missing, r.Key)
	}
	s := ItemAdmitSuggestions{
		Data:        ExtractDataScopeSuggestions(in.Title, in.Accept, in.ADText, in.BacklogText, in.SiblingData),
		MissingKeys: missing,
	}
	if strings.TrimSpace(in.AcceptBy) == "" {
		s.AcceptBy = "BA 业务"
	} else {
		s.AcceptBy = in.AcceptBy
	}
	if strings.TrimSpace(in.ComplyBy) == "" {
		s.ComplyBy = "SA 系统"
	} else {
		s.ComplyBy = in.ComplyBy
	}
	return s
}

func buildPendingDecision(in ItemGuidanceInput, suggestions ItemAdmitSuggestions) *ItemPendingDecision {
	if in.Kind != "Story" || !in.HasWorkflow {
		return nil
	}
	if in.Tag != "" || in.Run == "tagged" || in.Run == "published" {
		return nil
	}

	// 0. AI 研发自动整改闭环正在后台运行（改代码 → 离线编译测试 → 重跑交付 → 自动 AI 复审）
	if in.ReworkRunning {
		stage := strings.TrimSpace(in.ReworkStage)
		if stage == "" {
			stage = "AI 研发正在按评审意见自动修改代码、编译测试并准备复审，直到评审通过再放行下一阶段。"
		}
		return &ItemPendingDecision{
			Kind:    "rework_running",
			Level:   "L1",
			Stage:   ItemStageLabel(ItemStageBuild),
			Title:   "AI 研发正在自动整改并复审（评审通过前不放行验收）",
			Summary: stage,
		}
	}

	// 0b. AI 代码评审正在后台运行（工作流第 5/7 步自动评审或手动重新评审）
	if in.ReviewRunning {
		stage := strings.TrimSpace(in.ReviewStage)
		if stage == "" {
			stage = "正在自动查证源码、架构与单测证据并生成 review.md，完成后将自动刷新展示报告。"
		}
		return &ItemPendingDecision{
			Kind:    "review_running",
			Level:   "L1",
			Stage:   ItemStageLabel(ItemStageBuild),
			Title:   "正在执行 AI 代码评审（review.md 生成中…）",
			Summary: stage,
		}
	}

	// 1. 规格交付中的待澄清 / 待方案确认 / 已退回
	if in.Spec != nil {
		switch in.Spec.Stage {
		case SpecClarification:
			return &ItemPendingDecision{
				Kind:      "clarification",
				Level:     "L2",
				Stage:     ItemStageLabel(ItemStageClarify),
				Title:     fmt.Sprintf("业务规格有 %d 项待澄清问题，补充后自动进入方案确认", len(in.Spec.Questions)),
				Summary:   "规格交付已暂停在澄清节点，在下方业务规格表单补齐缺失决定并保存后，将自动恢复生成方案。",
				Questions: in.Spec.Questions,
				Actions: []ItemDecisionAction{
					{Key: "open_spec", Label: "去补齐澄清项", Primary: true},
					{Key: "open_assist", Label: "在协作抽屉记录说明"},
				},
			}
		case SpecReview:
			return &ItemPendingDecision{
				Kind:    "plan_review",
				Level:   "L2",
				Stage:   ItemStageLabel(ItemStagePlan),
				Title:   "Spec Kit 方案与任务文档已就绪，请审阅并拍板",
				Summary: "已生成 spec.md、plan.md、data-model.md、contracts/http.md 与 tasks.md；确认方案后将自动进入编码与真实测试。",
				Actions: []ItemDecisionAction{
					{Key: "open_spec", Label: "审阅并确认方案", Primary: true},
					{Key: "open_assist", Label: "在协作抽屉提意见"},
				},
			}
		case SpecReturned:
			summary := "方案已被退回，请重新选择存储或调整规格后再次生成方案。"
			if strings.TrimSpace(in.Spec.Reason) != "" {
				summary = "退回理由：" + in.Spec.Reason
			}
			return &ItemPendingDecision{
				Kind:    "plan_revise",
				Level:   "L2",
				Stage:   ItemStageLabel(ItemStagePlan),
				Title:   "技术方案已退回，等待调整后重出方案",
				Summary: summary,
				Actions: []ItemDecisionAction{
					{Key: "open_spec", Label: "去调整并重出方案", Primary: true},
					{Key: "open_assist", Label: "在协作抽屉讨论"},
				},
			}
		}
	}

	// 2. 机器步骤完成后的评审门禁与验收打 tag 闭环（#IL1Y69）
	if in.WaitingForTag {
		// 2a. 本轮 AI 代码评审明确指出「需修改」：拦截前进，要求交回研发整改后再推进验收。
		if in.ReviewVerdict == "changes_requested" && !in.ReviewStale {
			summary := strings.TrimSpace(in.ReviewSummary)
			if summary == "" {
				summary = "AI 代码评审报告指出存在需修改的阻塞项，请先交回研发整改并重新执行测试评审。"
			}
			return &ItemPendingDecision{
				Kind:    "review_rework",
				Level:   "L2",
				Stage:   ItemStageLabel(ItemStageBuild),
				Title:   "AI 代码评审未通过（需修改），请交回 AI 研发自动整改直至评审通过",
				Summary: summary,
				Actions: []ItemDecisionAction{
					{Key: "ai_rework", Label: "交回 AI 研发自动整改并复审", Primary: true},
					{Key: "review_rework", Label: "仅打回待人工修改"},
					{Key: "open_code", Label: "查看源码"},
				},
			}
		}
		// 2b. 整改重跑已完成，但上一轮 review.md 已过期：提示执行新一轮 AI 代码复审形成闭环。
		if in.ReviewStale && in.ReworkCount > 0 {
			return &ItemPendingDecision{
				Kind:    "review_recheck",
				Level:   "L2",
				Stage:   ItemStageLabel(ItemStageBuild),
				Title:   fmt.Sprintf("第 %d 轮整改交付已完成，请运行 AI 代码复审验证问题是否关闭", in.ReworkCount),
				Summary: "新一轮代码提交与机器测试证据已产出；点击复审确认评审问题关闭后再放行至 STEP 5 验收打 tag。",
				Actions: []ItemDecisionAction{
					{Key: "ai_review", Label: "立即 AI 代码复审", Primary: true},
					{Key: "verify", Label: "跳过复审，前往验收打 tag"},
				},
			}
		}

		evidence := make([]string, 0, 3)
		if in.TestTotal > 0 {
			scope := "通过"
			if in.TestScope == "scaffold" {
				scope = "脚手架检查通过（业务代码待实现/验证）"
			}
			evidence = append(evidence, fmt.Sprintf("测试 %d/%d %s", in.TestPass, in.TestTotal, scope))
		}
		if in.BuildDigest != "" {
			d := in.BuildDigest
			if len(d) > 20 {
				d = d[:20] + "…"
			}
			evidence = append(evidence, "镜像 "+d)
		}
		if in.DeployURL != "" {
			evidence = append(evidence, "预览 "+in.DeployURL)
		}
		summary := "自动执行步骤已完成，可前往验证页验收或直接打 tag 进入项目发布池。"
		if len(evidence) > 0 {
			summary = "真实执行证据：" + strings.Join(evidence, " · ")
		}
		title := "机器验证已完成，等待确认验收并打 tag 进发布池"
		if in.ReviewVerdict == "pass" && !in.ReviewStale {
			title = "机器验证与 AI 代码评审均已通过，等待确认验收并打 tag 进发布池"
		}
		return &ItemPendingDecision{
			Kind:    "tag",
			Level:   "L2",
			Stage:   ItemStageLabel(ItemStageVerify),
			Title:   title,
			Summary: summary,
			Actions: []ItemDecisionAction{
				{Key: "verify", Label: "去验证页验收并打 tag", Primary: true},
				{Key: "open_assist", Label: "在协作抽屉记录验收意见"},
			},
		}
	}

	specLocked, _, _ := ComputeSpecLock(in.Run, in.Tag, in.WaitingForTag, in.ReadOnly)

	// 3. AI Spec Kit 已生成规格并提出业务澄清问题，等待用户回答后生成方案（仅未锁定时挂待办）
	clarifyDone := in.AIClarifyAnswered || in.AIClarifyAutoResolved || in.AIClarifyChecked
	if !specLocked && len(in.AIClarifyQuestions) > 0 && !clarifyDone {
		qs := make([]SpecQuestion, 0, len(in.AIClarifyQuestions))
		for i, q := range in.AIClarifyQuestions {
			qs = append(qs, SpecQuestion{Key: fmt.Sprintf("Q%d", i+1), Prompt: q})
		}
		return &ItemPendingDecision{
			Kind:      "ai_clarify",
			Level:     "L2",
			Stage:     ItemStageLabel(ItemStageClarify),
			Title:     fmt.Sprintf("AI 已生成 spec.md 并提出 %d 个业务澄清问题，等你拍板", len(qs)),
			Summary:   "在下方直接回复你的业务决定后，系统将记录决策事实并自动调用 AI 结合 AD 架构生成 plan.md 与实施任务。",
			Questions: qs,
			Actions: []ItemDecisionAction{
				{Key: "open_assist", Label: "在协作抽屉追问细节"},
			},
		}
	}

	// 4. 用户已完成 AI Clarify 回答（或 spec.md 未提出阻塞澄清问题），尚未生成 AI Plan
	if !specLocked && !in.AIPlanReady && (clarifyDone || (in.AISpecReady && len(in.AIClarifyQuestions) == 0)) {
		title := "业务澄清已落账，可让 AI 生成技术方案与任务拆解"
		summary := "点击下方按钮将调用模型结合你的澄清决议与 AD 架构文档产出 plan.md / tasks.md。"
		if !in.AIClarifyAnswered {
			title = "spec.md 已就绪且无待澄清阻塞，可让 AI 生成技术方案与任务拆解"
			summary = "点击下方按钮将调用模型结合 spec.md 与 AD 架构文档产出 plan.md / tasks.md。"
		}
		return &ItemPendingDecision{
			Kind:    "ai_plan_ready",
			Level:   "L2",
			Stage:   ItemStageLabel(ItemStagePlan),
			Title:   title,
			Summary: summary,
			Actions: []ItemDecisionAction{
				{Key: "ai_plan", Label: "AI 生成方案与任务", Primary: true},
				{Key: "open_assist", Label: "在协作抽屉补充要求"},
			},
		}
	}

	// 4b. 重澄清后旧 Plan 过期检测（#IL29HO）：最新 clarify_answer 晚于最新 ai_plan 时提示重新生成 plan.md。
	// 若当前已被代码评审拦截等待研发整改，优先保留整改主动作，避免掩盖阻塞修复入口。
	reviewReworkBlocked := in.Run == "blocked" && (in.ReworkCount > 0 || (in.ReviewVerdict == "changes_requested" && !in.ReviewStale))
	if !specLocked && !reviewReworkBlocked && isAIPlanStale(in) {
		return &ItemPendingDecision{
			Kind:    "ai_plan_stale",
			Level:   "L2",
			Stage:   ItemStageLabel(ItemStagePlan),
			Title:   "最新澄清已更新，建议重新生成 plan.md",
			Summary: "最新业务澄清晚于当前技术方案（plan.md），建议重新生成方案与任务清单，确保接口契约与实现口径与最新澄清保持一致。",
			Actions: []ItemDecisionAction{
				{Key: "ai_plan", Label: "重新生成 plan.md", Primary: true},
				{Key: "open_assist", Label: "在协作抽屉补充要求"},
			},
		}
	}

	// 5. 已由代码评审拦截构建或交回研发整改（#IL1Y69 / #IL28MS）：优先于准入检查展示整改主动作，避免已跑过测试/评审的阻塞项被误判为待准入
	if in.Run == "blocked" && (in.ReworkCount > 0 || (in.ReviewVerdict == "changes_requested" && !in.ReviewStale)) {
		reason := strings.TrimSpace(in.ReviewSummary)
		if reason == "" {
			reason = strings.TrimSpace(in.ReworkReason)
		}
		if reason == "" {
			reason = strings.TrimSpace(in.Blocked)
		}
		if reason == "" {
			reason = "AI 代码评审发现阻塞缺陷，已拦截构建产物等待整改修复，点击下方按钮可由 AI 研发自动改代码并重新复审。"
		}
		title := "AI 代码评审未通过，已拦截构建，待整改修复"
		if in.ReworkCount > 0 {
			title = fmt.Sprintf("已交回研发整改（第 %d 轮），可由 AI 研发自动改代码并重新复审", in.ReworkCount)
		}
		return &ItemPendingDecision{
			Kind:    "rework_pending",
			Level:   "L2",
			Stage:   ItemStageLabel(ItemStageBuild),
			Title:   title,
			Summary: reason,
			Actions: []ItemDecisionAction{
				{Key: "ai_rework", Label: "立即让 AI 研发自动整改并复审", Primary: true},
				{Key: "open_code", Label: "去源码页人工修改"},
				{Key: "run", Label: "手动重跑交付"},
			},
		}
	}

	// 6. 尚未开始（或失败/受阻）且入口准入未通过：引导补齐后一次点击即可直接发起
	if (in.Run == "" || in.Run == "idea" || in.Run == "failed" || in.Run == "blocked") && !in.Admit.Pass {
		reasons := make([]string, 0, len(in.Admit.Reasons))
		for _, r := range in.Admit.Reasons {
			reasons = append(reasons, fmt.Sprintf("%s：%s；找 %s；%s", r.Label, r.Missing, r.Ask, r.Fix))
		}
		summary := "补齐缺失的准入信息后，点击「确认并立即发起执行」将一次落账并直接启动交付流水线。"
		if len(suggestions.Data) > 0 && containsString(suggestions.MissingKeys, "data") {
			summary = fmt.Sprintf("已从文档识别出 %d 项候选数据范围并预填默认责任人，核对后点击一次即可落账并立即启动执行。", len(suggestions.Data))
		}
		return &ItemPendingDecision{
			Kind:    "admit",
			Level:   "L2",
			Stage:   ItemStageLabel(ItemStagePrepare),
			Title:   fmt.Sprintf("启动前还差 %d 项准入确认，补齐后即可开干", len(in.Admit.Reasons)),
			Summary: summary,
			Reasons: reasons,
			Actions: []ItemDecisionAction{
				{Key: "admit_and_run", Label: "确认并立即发起执行", Primary: true},
				{Key: "open_assist", Label: "在协作抽屉沟通补充"},
			},
		}
	}

	// 7. 本轮运行受阻或失败
	if in.Run == "blocked" || in.Run == "failed" {
		reason := strings.TrimSpace(in.Failed)
		if in.Run == "blocked" && strings.TrimSpace(in.Blocked) != "" {
			reason = strings.TrimSpace(in.Blocked)
		}
		if reason == "" {
			reason = "上一轮执行未完成，请核对事实流并决定是否重新发起。"
		}
		return &ItemPendingDecision{
			Kind:    "intervene",
			Level:   "L2",
			Stage:   ItemStageLabel(ItemStageBuild),
			Title:   "本轮执行受阻或失败，处理后可重新发起",
			Summary: reason,
			Actions: []ItemDecisionAction{
				{Key: "run", Label: "重新发起执行", Primary: true},
				{Key: "open_assist", Label: "在协作抽屉记录原因"},
			},
		}
	}
	return nil
}

func buildGuidancePipeline(in ItemGuidanceInput, decision *ItemPendingDecision) []ItemGuidanceStage {
	tagged := in.Tag != "" || in.Run == "tagged" || in.Run == "published"
	running := in.Run == "running"
	failedOrBlocked := in.Run == "blocked" || in.Run == "failed"

	admitSt, admitSum := prepareAdmitStatus(in, decision)
	specSt, specSum := prepareSpecStatus(in)
	clarifySt, clarifySum := clarifyStageStatus(in, decision)
	planSt, planSum := planStageStatus(in, decision)
	buildSt, buildSum := buildStageStatus(in, tagged, running, failedOrBlocked)
	verifySt, verifySum := verifyStageStatus(in, decision, tagged)

	// Prepare 由准入与规格两半合成一步：两半的结论不能互相覆盖，也不能把
	// 「沿用单元基线」说成「已独立生成 spec.md」（#IL2326 的诚实口径）。
	prepareSt, prepareSum, prepareUnknown := mergePrepareStage(admitSt, admitSum, specSt, specSum)

	statuses := map[string]struct {
		st, sum string
		unknown []string
	}{
		ItemStagePrepare: {prepareSt, prepareSum, prepareUnknown},
		ItemStageClarify: {clarifySt, clarifySum, nil},
		ItemStagePlan:    {planSt, planSum, nil},
		ItemStageBuild:   {buildSt, buildSum, nil},
		ItemStageVerify:  {verifySt, verifySum, nil},
	}
	out := make([]ItemGuidanceStage, 0, len(itemStageDefs))
	for _, def := range itemStageDefs {
		s := statuses[def.Key]
		stage := ItemGuidanceStage{
			Key: def.Key, Index: def.Index, Name: def.Name, Label: def.Label,
			Status: s.st, Summary: s.sum, Unknown: s.unknown,
		}
		if def.Key == ItemStagePrepare {
			stage.Halves = []ItemStageHalf{
				{Status: admitSt, Summary: admitSum},
				{Status: specSt, Summary: specSum},
			}
		}
		out = append(out, stage)
	}
	return out
}

// prepareAdmitStatus 是 Prepare 里准入那一半：入口准入的结论就是它的判据。
func prepareAdmitStatus(in ItemGuidanceInput, decision *ItemPendingDecision) (string, string) {
	tagged := in.Tag != "" || in.Run == "tagged" || in.Run == "published"
	switch {
	case tagged || in.WaitingForTag || in.Run == "running" || in.Admit.Pass:
		return "done", "准入已满足"
	case decision != nil && decision.Kind == "admit":
		return "waiting", fmt.Sprintf("缺 %d 项待补", len(in.Admit.Reasons))
	}
	return "pending", "待检查"
}

// prepareSpecStatus 是 Prepare 里规格那一半。
//
// 严禁在无独立 spec.md 产出时借机器步数虚标 done（绿勾）；历史未独立生成项
// 如实标 skipped（#IL2326）。
func prepareSpecStatus(in ItemGuidanceInput) (string, string) {
	tagged := in.Tag != "" || in.Run == "tagged" || in.Run == "published"
	running := in.Run == "running"
	switch {
	case in.AISpecReady:
		if strings.TrimSpace(in.AISpecModel) != "" {
			return "done", "AI spec.md 已生成"
		}
		return "done", "spec.md 已生成（基线）"
	case in.Spec != nil && strings.TrimSpace(in.Spec.Docs.Spec) != "":
		return "done", "spec.md 已生成"
	case running && in.Step == 0:
		return "running", "正在生成 spec.md…"
	case tagged || in.WaitingForTag || (running && in.Step > 0):
		return "skipped", "沿用单元基线"
	case in.Spec != nil && in.Spec.Stage == SpecDraft:
		return "pending", "规格草稿待发起"
	}
	return "pending", "待生成"
}

// clarifyStageStatus 是 Clarify 这一格。
func clarifyStageStatus(in ItemGuidanceInput, decision *ItemPendingDecision) (string, string) {
	tagged := in.Tag != "" || in.Run == "tagged" || in.Run == "published"
	running := in.Run == "running"
	clarifyDone := in.AIClarifyAnswered || in.AIClarifyAutoResolved || in.AIClarifyChecked
	switch {
	case decision != nil && decision.Kind == "ai_clarify":
		return "waiting", fmt.Sprintf("AI 问了 %d 题", len(in.AIClarifyQuestions))
	case in.AIClarifyAnswered:
		return "done", "业务澄清已落账"
	case in.AIClarifyAutoResolved:
		return "done", "直通采纳推荐方案"
	case in.AIClarifyChecked:
		return "done", "口径核查无阻塞"
	case in.Spec != nil && in.Spec.Stage == SpecClarification:
		return "waiting", fmt.Sprintf("待澄清 %d 项", len(in.Spec.Questions))
	case in.Spec != nil && (in.Spec.Stage == SpecReview || in.Spec.Stage == SpecReturned || in.Spec.Stage == SpecApproved || in.Spec.Stage == SpecRunning || in.Spec.Stage == SpecVerified):
		return "done", "澄清已完成"
	case in.AISpecReady && len(in.AIClarifyQuestions) == 0:
		return "done", "无待澄清项"
	case running && in.AISpecReady && !clarifyDone && in.Step == 0:
		return "running", "正在核查澄清项…"
	case tagged || in.WaitingForTag || (running && in.Step > 1):
		return "skipped", "未留独立澄清"
	}
	return "pending", "按需触发"
}

// planStageStatus 是 Plan 这一格。判定顺序里「过期」排在「已生成」之前：
// 澄清更新晚于方案时，方案在账本里仍是一条真实记录，但它已经不是当前口径的方案。
func planStageStatus(in ItemGuidanceInput, decision *ItemPendingDecision) (string, string) {
	tagged := in.Tag != "" || in.Run == "tagged" || in.Run == "published"
	running := in.Run == "running"
	clarifyDone := in.AIClarifyAnswered || in.AIClarifyAutoResolved || in.AIClarifyChecked
	specLocked, _, _ := ComputeSpecLock(in.Run, in.Tag, in.WaitingForTag, in.ReadOnly)
	switch {
	case !specLocked && (isAIPlanStale(in) || (decision != nil && decision.Kind == "ai_plan_stale")):
		return "waiting", "澄清已更新 · 建议重出方案"
	case in.AIPlanReady:
		if strings.TrimSpace(in.AIPlanModel) != "" {
			return "done", "AI 方案已生成"
		}
		return "done", "plan.md 已生成（基线）"
	case decision != nil && decision.Kind == "ai_plan_ready":
		return "waiting", "可生成 AI 方案"
	case in.Spec != nil && in.Spec.Stage == SpecReview:
		return "waiting", "待你拍板方案"
	case in.Spec != nil && in.Spec.Stage == SpecReturned:
		return "waiting", "方案已退回"
	case in.Spec != nil && (in.Spec.Stage == SpecApproved || in.Spec.Stage == SpecRunning || in.Spec.Stage == SpecVerified):
		return "done", "方案已确认"
	case running && in.AISpecReady && (clarifyDone || len(in.AIClarifyQuestions) == 0) && in.Step == 0:
		return "running", "正在生成 plan.md…"
	case tagged || in.WaitingForTag || (running && in.Step > 2):
		return "skipped", "沿用单元方案"
	}
	return "pending", "待方案确认"
}

// buildStageStatus 是 Build 这一格：机器链路（生成源码 / 收敛 / 提交 / 测试 /
// 评审 / 构建）是它内部的格子，这里只把「整步跑到哪」折成一个状态。
func buildStageStatus(in ItemGuidanceInput, tagged, running, failedOrBlocked bool) (string, string) {
	truncate := func(s string, fallback string) string {
		s = strings.TrimSpace(s)
		if s == "" {
			s = fallback
		}
		if rs := []rune(s); len(rs) > 22 {
			s = string(rs[:22]) + "…"
		}
		return s
	}
	switch {
	case in.ReworkRunning:
		return "running", truncate(in.ReworkStage, "AI 研发自动整改复审中…")
	case in.ReviewRunning:
		return "running", truncate(in.ReviewStage, "AI 代码评审中…")
	case in.WaitingForTag && in.ReviewVerdict == "changes_requested" && !in.ReviewStale:
		return "blocked", "AI 评审需修改 · 需交回研发"
	case in.Run == "blocked" && in.ReviewVerdict == "changes_requested" && !in.ReviewStale:
		return "blocked", "AI 评审未通过 · 已拦截构建"
	case in.Run == "blocked" && in.ReworkCount > 0:
		return "blocked", fmt.Sprintf("第 %d 轮整改中 · 待 AI/研发修复", in.ReworkCount)
	case in.WaitingForTag && in.ReviewStale && in.ReworkCount > 0:
		return "waiting", fmt.Sprintf("第 %d 轮重跑完成 · 待 AI 复审", in.ReworkCount)
	case tagged || in.WaitingForTag || (in.Spec != nil && in.Spec.Stage == SpecVerified):
		switch {
		case in.WaitingForTag && in.ReviewVerdict == "pass" && !in.ReviewStale:
			return "done", "测试与 AI 评审通过"
		case in.TestTotal > 0 && in.TestScope == "scaffold":
			return "done", fmt.Sprintf("脚手架 %d/%d 通过", in.TestPass, in.TestTotal)
		case in.TestTotal > 0:
			return "done", fmt.Sprintf("测试 %d/%d 通过", in.TestPass, in.TestTotal)
		}
		return "done", "机器步骤已完成"
	case failedOrBlocked:
		return "blocked", "受阻或失败"
	case running || (in.Spec != nil && in.Spec.Stage == SpecRunning):
		return "running", fmt.Sprintf("执行中（第 %d/%d 步）", minInt(in.Step+1, maxInt(in.StepsTotal, 1)), maxInt(in.StepsTotal, 1))
	}
	return "pending", "等待执行"
}

// verifyStageStatus 是 Verify 这一格：验收用例与人工验收，打 tag 之前必须先过它。
func verifyStageStatus(in ItemGuidanceInput, decision *ItemPendingDecision, tagged bool) (string, string) {
	switch {
	case tagged:
		if in.Tag != "" {
			return "done", "已打 " + in.Tag
		}
		return "done", "已打 tag"
	case in.ReworkRunning || in.ReviewRunning || (decision != nil && (decision.Kind == "review_rework" || decision.Kind == "rework_pending" || decision.Kind == "review_recheck" || decision.Kind == "rework_running" || decision.Kind == "review_running")):
		return "pending", "待评审通过后放行"
	case in.WaitingForTag:
		return "waiting", "等你验收打 tag"
	}
	return "pending", "交付闸"
}

// mergePrepareStage 把准入与规格两半合成 Prepare 一步。
//
// 优先级按「现在最该人动手的那件事」排：待补准入 > 正在生成 > 待生成规格 >
// 已完成。历史项（机器链路跑完、未独立生成 spec.md）不虚标 green：状态仍是
// done，但把「沿用单元基线」写进 summary 与 unknown，页面如实展示。
func mergePrepareStage(admitSt, admitSum, specSt, specSum string) (string, string, []string) {
	sum := func(parts ...string) string {
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if strings.TrimSpace(p) != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, " · ")
	}
	switch {
	case admitSt == "waiting":
		return "waiting", sum(admitSum, specSum), nil
	case admitSt == "running" || specSt == "running":
		return "running", sum(admitSum, specSum), nil
	case specSt == "skipped" && admitSt == "done":
		return "done", sum(admitSum, specSum), []string{"spec.md 未独立生成：沿用单元基线"}
	case specSt == "skipped":
		return "skipped", sum(admitSum, specSum), nil
	case admitSt == "done" && specSt == "done":
		return "done", sum(admitSum, specSum), nil
	case specSt == "done":
		// 规格有了，准入还没判：这一步没完，别用规格的 done 冒充整步完成。
		return "pending", sum(admitSum, specSum), nil
	}
	return "pending", sum(admitSum, specSum), nil
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
