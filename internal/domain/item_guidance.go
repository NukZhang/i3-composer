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

// ItemGuidanceStage 表示工作项交付 / Spec Kit 轨道上的单个阶段。
type ItemGuidanceStage struct {
	Key     string `json:"key"`     // admit | specify | clarify | plan | implement | tag
	Index   int    `json:"index"`   // 0..5
	Label   string `json:"label"`   // 阶段名
	Status  string `json:"status"`  // pending | waiting | running | done | blocked | skipped
	Summary string `json:"summary"` // 一句话真实状态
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
	lower := strings.ToLower(strings.TrimSpace(adText))
	if lower == "" {
		return nil
	}
	var declared []string
	var unsupported []string
	add := func(label string, isUnsupported bool) {
		for _, x := range declared {
			if x == label {
				return
			}
		}
		declared = append(declared, label)
		if isUnsupported {
			unsupported = append(unsupported, label)
		}
	}

	hasJavaVue := false
	if strings.Contains(lower, "vue 3") || strings.Contains(lower, "vue3") {
		add("Vue 3", !javaVueReady)
		hasJavaVue = true
	}
	if strings.Contains(lower, "spring boot") || strings.Contains(lower, "springboot") {
		add("Java Spring Boot", !javaVueReady)
		hasJavaVue = true
	} else if regexp.MustCompile(`\bjava\b`).MatchString(lower) {
		add("Java", !javaVueReady)
		hasJavaVue = true
	}
	if strings.Contains(lower, "python") || strings.Contains(lower, "fastapi") || strings.Contains(lower, "django") {
		add("Python", true)
	}
	if strings.Contains(lower, "typescript") || strings.Contains(lower, "node.js") || strings.Contains(lower, "nodejs") {
		add("TypeScript / Node.js", false)
	}
	if regexp.MustCompile(`\bgolang\b|\bgo\s+1\.\d`).MatchString(lower) {
		add("Go", false)
	}
	if len(declared) == 0 {
		return nil
	}
	supported := []string{"Go", "TypeScript (Node.js 24)"}
	if javaVueReady {
		supported = append(supported, "Java Spring Boot (JDK 21)", "Vue 3 (Vite)")
	}
	notice := &ItemStackNotice{
		Declared:  declared,
		Supported: supported,
		Mismatch:  len(unsupported) > 0,
	}
	if notice.Mismatch {
		notice.Message = fmt.Sprintf(
			"AD 架构声明了 %s；AI 规格与方案会严格遵循 AD 技术栈产出，但当前内置自动构建沙箱仅支持 %s，普通直通默认产出 Go 脚手架代码（尚未内置 %s 编译链）。",
			strings.Join(declared, " + "),
			strings.Join(supported, " / "),
			strings.Join(unsupported, " / "),
		)
	} else if hasJavaVue && javaVueReady {
		notice.Message = fmt.Sprintf(
			"AD 架构声明了 %s；当前容器已就绪 JDK 21 + Maven + Vue 3 离线工具链，发起执行将自动生成、编译测试并打包 Vue 3 + Java Spring Boot 3 项目。",
			strings.Join(declared, " + "),
		)
	} else if containsString(declared, "Go") {
		notice.Message = fmt.Sprintf(
			"AD 架构声明了 %s；当前容器已就绪 Go 离线构建与测试工具链，发起执行将按 Go 单模块工程编译、测试并打包。",
			strings.Join(declared, " + "),
		)
	} else if containsString(declared, "TypeScript / Node.js") {
		notice.Message = fmt.Sprintf(
			"AD 架构声明了 %s；当前容器已就绪 Node.js 24 + TypeScript 离线工具链，发起执行将按 TypeScript 工程编译、测试并打包。",
			strings.Join(declared, " + "),
		)
	}
	return notice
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
		StackNotice:      DetectADStackNotice(in.ADText, in.JavaVueToolchainReady),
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
	}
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
			Stage:   "Implement 测试",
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
			Stage:   "Implement 测试",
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
				Stage:     "Clarify 澄清",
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
				Stage:   "Plan & Tasks",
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
				Stage:   "Plan & Tasks",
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
				Stage:   "Implement 测试",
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
				Stage:   "Implement 测试",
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
			Stage:   "Verify & Tag",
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
			Stage:     "Clarify 澄清",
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
			Stage:   "Plan & Tasks",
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
			Stage:   "Plan & Tasks",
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
			Stage:   "Implement 测试",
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
			Stage:   "准入预检",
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
			Stage:   "Implement 测试",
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

	// 阶段 0：准入预检
	admitSt, admitSum := "pending", "待预检"
	switch {
	case tagged || in.WaitingForTag || running || in.Admit.Pass:
		admitSt, admitSum = "done", "准入已满足"
	case decision != nil && decision.Kind == "admit":
		admitSt, admitSum = "waiting", fmt.Sprintf("缺 %d 项待补", len(in.Admit.Reasons))
	default:
		admitSt, admitSum = "pending", "待检查"
	}

	// 阶段 1：Specify 规格
	// 严禁在无独立 spec.md 产出时借机器步数虚标 done（绿勾）；历史未独立生成项如实标 skipped（#IL2326）。
	specSt, specSum := "pending", "待生成"
	switch {
	case in.AISpecReady:
		specSt = "done"
		if strings.TrimSpace(in.AISpecModel) != "" {
			specSum = "AI spec.md 已生成"
		} else {
			specSum = "spec.md 已生成（基线）"
		}
	case in.Spec != nil && strings.TrimSpace(in.Spec.Docs.Spec) != "":
		specSt, specSum = "done", "spec.md 已生成"
	case running && in.Step == 0:
		specSt, specSum = "running", "正在生成 spec.md…"
	case tagged || in.WaitingForTag || (running && in.Step > 0):
		specSt, specSum = "skipped", "沿用单元基线"
	case in.Spec != nil && in.Spec.Stage == SpecDraft:
		specSt, specSum = "pending", "规格草稿待发起"
	}

	// 阶段 2：Clarify 澄清
	clarifyDone := in.AIClarifyAnswered || in.AIClarifyAutoResolved || in.AIClarifyChecked
	clarifySt, clarifySum := "pending", "按需触发"
	switch {
	case decision != nil && decision.Kind == "ai_clarify":
		clarifySt, clarifySum = "waiting", fmt.Sprintf("AI 问了 %d 题", len(in.AIClarifyQuestions))
	case in.AIClarifyAnswered:
		clarifySt, clarifySum = "done", "业务澄清已落账"
	case in.AIClarifyAutoResolved:
		clarifySt, clarifySum = "done", "直通采纳推荐方案"
	case in.AIClarifyChecked:
		clarifySt, clarifySum = "done", "口径核查无阻塞"
	case in.Spec != nil && in.Spec.Stage == SpecClarification:
		clarifySt, clarifySum = "waiting", fmt.Sprintf("待澄清 %d 项", len(in.Spec.Questions))
	case in.Spec != nil && (in.Spec.Stage == SpecReview || in.Spec.Stage == SpecReturned || in.Spec.Stage == SpecApproved || in.Spec.Stage == SpecRunning || in.Spec.Stage == SpecVerified):
		clarifySt, clarifySum = "done", "澄清已完成"
	case in.AISpecReady && len(in.AIClarifyQuestions) == 0:
		clarifySt, clarifySum = "done", "无待澄清项"
	case running && in.AISpecReady && !clarifyDone && in.Step == 0:
		clarifySt, clarifySum = "running", "正在核查澄清项…"
	case tagged || in.WaitingForTag || (running && in.Step > 1):
		clarifySt, clarifySum = "skipped", "未留独立澄清"
	}

	// 阶段 3：Plan & Tasks
	specLocked, _, _ := ComputeSpecLock(in.Run, in.Tag, in.WaitingForTag, in.ReadOnly)
	planSt, planSum := "pending", "待方案确认"
	switch {
	case !specLocked && (isAIPlanStale(in) || (decision != nil && decision.Kind == "ai_plan_stale")):
		planSt, planSum = "waiting", "澄清已更新 · 建议重出方案"
	case in.AIPlanReady:
		planSt = "done"
		if strings.TrimSpace(in.AIPlanModel) != "" {
			planSum = "AI 方案已生成"
		} else {
			planSum = "plan.md 已生成（基线）"
		}
	case decision != nil && decision.Kind == "ai_plan_ready":
		planSt, planSum = "waiting", "可生成 AI 方案"
	case in.Spec != nil && in.Spec.Stage == SpecReview:
		planSt, planSum = "waiting", "待你拍板方案"
	case in.Spec != nil && in.Spec.Stage == SpecReturned:
		planSt, planSum = "waiting", "方案已退回"
	case in.Spec != nil && (in.Spec.Stage == SpecApproved || in.Spec.Stage == SpecRunning || in.Spec.Stage == SpecVerified):
		planSt, planSum = "done", "方案已确认"
	case running && in.AISpecReady && (clarifyDone || len(in.AIClarifyQuestions) == 0) && in.Step == 0:
		planSt, planSum = "running", "正在生成 plan.md…"
	case tagged || in.WaitingForTag || (running && in.Step > 2):
		planSt, planSum = "skipped", "沿用单元方案"
	}

	// 阶段 4：Implement & Test
	implSt, implSum := "pending", "等待执行"
	switch {
	case in.ReworkRunning:
		sum := strings.TrimSpace(in.ReworkStage)
		if sum == "" {
			sum = "AI 研发自动整改复审中…"
		}
		if rs := []rune(sum); len(rs) > 22 {
			sum = string(rs[:22]) + "…"
		}
		implSt, implSum = "running", sum
	case in.ReviewRunning:
		sum := strings.TrimSpace(in.ReviewStage)
		if sum == "" {
			sum = "AI 代码评审中…"
		}
		if rs := []rune(sum); len(rs) > 22 {
			sum = string(rs[:22]) + "…"
		}
		implSt, implSum = "running", sum
	case in.WaitingForTag && in.ReviewVerdict == "changes_requested" && !in.ReviewStale:
		implSt, implSum = "blocked", "AI 评审需修改 · 需交回研发"
	case in.Run == "blocked" && in.ReviewVerdict == "changes_requested" && !in.ReviewStale:
		implSt, implSum = "blocked", "AI 评审未通过 · 已拦截构建"
	case in.Run == "blocked" && in.ReworkCount > 0:
		implSt, implSum = "blocked", fmt.Sprintf("第 %d 轮整改中 · 待 AI/研发修复", in.ReworkCount)
	case in.WaitingForTag && in.ReviewStale && in.ReworkCount > 0:
		implSt, implSum = "waiting", fmt.Sprintf("第 %d 轮重跑完成 · 待 AI 复审", in.ReworkCount)
	case tagged || in.WaitingForTag || (in.Spec != nil && in.Spec.Stage == SpecVerified):
		if in.WaitingForTag && in.ReviewVerdict == "pass" && !in.ReviewStale {
			implSt, implSum = "done", "测试与 AI 评审通过"
		} else if in.TestTotal > 0 {
			if in.TestScope == "scaffold" {
				implSt, implSum = "done", fmt.Sprintf("脚手架 %d/%d 通过", in.TestPass, in.TestTotal)
			} else {
				implSt, implSum = "done", fmt.Sprintf("测试 %d/%d 通过", in.TestPass, in.TestTotal)
			}
		} else {
			implSt, implSum = "done", "机器步骤已完成"
		}
	case failedOrBlocked:
		implSt, implSum = "blocked", "受阻或失败"
	case running || (in.Spec != nil && in.Spec.Stage == SpecRunning):
		implSt, implSum = "running", fmt.Sprintf("执行中（第 %d/%d 步）", minInt(in.Step+1, maxInt(in.StepsTotal, 1)), maxInt(in.StepsTotal, 1))
	}

	// 阶段 5：Verify & Tag
	tagSt, tagSum := "pending", "交付闸"
	switch {
	case tagged:
		label := "已打 tag"
		if in.Tag != "" {
			label = "已打 " + in.Tag
		}
		tagSt, tagSum = "done", label
	case in.ReworkRunning || in.ReviewRunning || (decision != nil && (decision.Kind == "review_rework" || decision.Kind == "rework_pending" || decision.Kind == "review_recheck" || decision.Kind == "rework_running" || decision.Kind == "review_running")):
		tagSt, tagSum = "pending", "待评审通过后放行"
	case in.WaitingForTag:
		tagSt, tagSum = "waiting", "等你验收打 tag"
	}

	return []ItemGuidanceStage{
		{Key: "admit", Index: 0, Label: "准入预检", Status: admitSt, Summary: admitSum},
		{Key: "specify", Index: 1, Label: "Specify 规格", Status: specSt, Summary: specSum},
		{Key: "clarify", Index: 2, Label: "Clarify 澄清", Status: clarifySt, Summary: clarifySum},
		{Key: "plan", Index: 3, Label: "Plan & Tasks", Status: planSt, Summary: planSum},
		{Key: "implement", Index: 4, Label: "Implement 测试", Status: implSt, Summary: implSum},
		{Key: "tag", Index: 5, Label: "Verify & Tag", Status: tagSt, Summary: tagSum},
	}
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
