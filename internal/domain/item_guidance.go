package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// 本文件定义工作项「引导式预检、Spec Kit 阶段进度与待处理决策」的纯领域计算（#IL1P9Q）。
//
// 严格遵循确定性原则：只吃值输入、不碰 IO 与时钟，所有结论与建议均来自账本中的真实文档、
// 工作项与执行事实，绝不捏造测试数、digest 或不存在的数据表。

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
	Status  string `json:"status"`  // pending | waiting | running | done | blocked
	Summary string `json:"summary"` // 一句话真实状态
}

// ItemDecisionAction 描述待办决策卡上的建议动作，前端据此决定渲染哪些操作入口。
type ItemDecisionAction struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Primary bool   `json:"primary,omitempty"`
}

// ItemPendingDecision 是当前真正阻塞推进、需要人拍板或确认的一项待办。
type ItemPendingDecision struct {
	Kind      string               `json:"kind"` // admit | clarification | plan_review | plan_revise | intervene | tag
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

// ItemGuidance 是 GET /api/items/{id} 附带的完整引导与阶段视图。
type ItemGuidance struct {
	Docs            []ItemDocStatus      `json:"docs"`
	Pipeline        []ItemGuidanceStage  `json:"pipeline"`
	PendingDecision *ItemPendingDecision `json:"pendingDecision,omitempty"`
	Suggestions     ItemAdmitSuggestions `json:"suggestions"`
	CurrentInputs   ItemCurrentInputs    `json:"currentInputs"`
}

// ItemGuidanceInput 是计算工作项引导视图所需的全部事实输入。
type ItemGuidanceInput struct {
	ID              string
	Title           string
	Kind            string
	Run             string
	Tag             string
	Blocked         string
	Failed          string
	HasWorkflow     bool
	WaitingForTag   bool
	Step            int
	StepsTotal      int
	Accept          []string
	Data            []string
	AcceptBy        string
	ComplyBy        string
	Admit           AdmitResult
	Spec            *SpecDelivery
	Docs            []ItemDocStatus
	ADText          string
	BacklogText     string
	SiblingData     []string
	TestPass        int
	TestTotal       int
	TestScope       string
	BuildDigest     string
	DeployURL       string
	CanConfirmAdmit bool
}

var (
	// 匹配形如 fee.bill.amount、dm8.fg_01_invest 的表/字段限定名。
	qualifiedDataPattern = regexp.MustCompile(`\b([a-zA-Z][a-zA-Z0-9_]{1,24}\.[a-zA-Z][a-zA-Z0-9_]{1,32}(?:\.[a-zA-Z][a-zA-Z0-9_]{1,32})?)\b`)
	// 匹配形如 FG-01/02/03/04/06/07 或 FG-01 的业务表编号组。
	tableCodeGroupPattern = regexp.MustCompile(`\b([A-Z]{2,5})-(\d{2,3}(?:/\d{2,3})*)\b`)
	// 匹配反引号里常见的库表/字段蛇形标识。
	backtickIdentPattern = regexp.MustCompile("`([a-z][a-z0-9_]{2,36})`")
	// 排除代码文件、版本号与 HTTP 路径后缀，避免把 fields.ts、spec.md 误当成数据表。
	nonDataSuffixes = map[string]bool{
		"md": true, "ts": true, "js": true, "cjs": true, "mjs": true, "go": true,
		"vue": true, "css": true, "html": true, "json": true, "yml": true, "yaml": true,
		"txt": true, "sql": true, "sh": true, "png": true, "jpg": true, "jpeg": true,
		"pdf": true, "svg": true, "com": true, "cn": true, "org": true, "net": true,
		"io": true, "local": true, "example": true, "http": true,
	}
	nonDataPrefixes = map[string]bool{
		"http": true, "https": true, "www": true, "e": true, "v": true,
		"api": true, "item": true, "spec": true, "plan": true, "tasks": true,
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

	// 1. 优先从当前工作项标题与验收口径中提取，贴合度最高。
	itemText := title + "\n" + strings.Join(accept, "\n")
	extractIdentifiersInto(itemText, add)

	// 2. 同单元其他工作项已声明的数据范围，往往与本 Story 共享同一业务域库表。
	for _, s := range siblingData {
		add(s)
	}

	// 3. 单元 AD 正文与 Backlog 正文里的表/字段标识。
	extractIdentifiersInto(adText, add)
	extractIdentifiersInto(backlogText, add)

	return out
}

func extractIdentifiersInto(text string, add func(string)) {
	if strings.TrimSpace(text) == "" {
		return
	}
	// 先识别 schema.table(.col)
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
	// 识别业务表编码组（如 FG-01/02/03/04/06/07 → fg_01..fg_07）
	for _, m := range tableCodeGroupPattern.FindAllStringSubmatch(text, 16) {
		prefix := strings.ToLower(m[1])
		// 跳过明显是工作项编号或技术名词的前缀（US / AC / DM / HTTP 等）
		if prefix == "us" || prefix == "ac" || prefix == "dm" || prefix == "h2" || prefix == "v" {
			continue
		}
		nums := strings.Split(m[2], "/")
		for _, num := range nums {
			if num != "" {
				add(prefix + "_" + num)
			}
		}
	}
	// 识别反引号包裹的蛇形表/字段名（必须含下划线，排除普通英文单词）
	for _, m := range backtickIdentPattern.FindAllStringSubmatch(text, 24) {
		if strings.Contains(m[1], "_") {
			add(m[1])
		}
	}
}

// BuildItemGuidance 综合准入结论、规格交付状态、执行进度与真实证据，生成工作项引导视图。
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
	return ItemGuidance{
		Docs:            docs,
		Pipeline:        pipeline,
		PendingDecision: decision,
		Suggestions:     suggestions,
		CurrentInputs:   current,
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

	// 2. 机器步骤完成，等待人验收并打 tag 进发布池
	if in.WaitingForTag {
		evidence := make([]string, 0, 3)
		if in.TestTotal > 0 {
			scope := "通过"
			if in.TestScope == "scaffold" {
				scope = "脚手架检查通过"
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
		return &ItemPendingDecision{
			Kind:    "tag",
			Level:   "L2",
			Stage:   "Verify & Tag",
			Title:   "机器验证已完成，等待确认验收并打 tag 进发布池",
			Summary: summary,
			Actions: []ItemDecisionAction{
				{Key: "verify", Label: "去验证页验收并打 tag", Primary: true},
				{Key: "open_assist", Label: "在协作抽屉记录验收意见"},
			},
		}
	}

	// 3. 尚未开始（或失败/受阻）且入口准入未通过：引导补齐后一次点击即可直接发起
	if (in.Run == "" || in.Run == "idea" || in.Run == "failed" || in.Run == "blocked") && !in.Admit.Pass {
		reasons := make([]string, 0, len(in.Admit.Reasons))
		for _, r := range in.Admit.Reasons {
			reasons = append(reasons, fmt.Sprintf("%s：%s；找 %s；%s", r.Label, r.Missing, r.Ask, r.Fix))
		}
		summary := "补齐缺失的准入信息后，点击「确认并立即发起执行」将一次落账并直接启动交付流水线。"
		if len(suggestions.Data) > 0 && containsString(suggestions.MissingKeys, "data") {
			summary = fmt.Sprintf("已从文档识别出 %d 项候选数据范围并预填默认责任人，核对后点击一次即可落账并立即启动执行。", len(suggestions.Data))
		}
		actions := []ItemDecisionAction{
			{Key: "admit_and_run", Label: "确认并立即发起执行", Primary: true},
			{Key: "open_assist", Label: "在协作抽屉沟通补充"},
		}
		return &ItemPendingDecision{
			Kind:    "admit",
			Level:   "L2",
			Stage:   "准入预检",
			Title:   fmt.Sprintf("启动前还差 %d 项准入确认，补齐后可立即发起执行", len(in.Admit.Reasons)),
			Summary: summary,
			Reasons: reasons,
			Actions: actions,
		}
	}

	// 4. 准入已通过但本轮运行受阻或失败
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
		admitSt, admitSum = "waiting", fmt.Sprintf("缺 %d 项待确认", len(in.Admit.Reasons))
	default:
		admitSt, admitSum = "pending", "待检查"
	}

	// 阶段 1：Specify 规格
	specSt, specSum := "pending", "待生成"
	switch {
	case in.Spec != nil && strings.TrimSpace(in.Spec.Docs.Spec) != "":
		specSt, specSum = "done", "spec.md 已生成"
	case tagged || in.WaitingForTag || (running && in.Step > 0):
		specSt, specSum = "done", "制品草稿已产出"
	case running && in.Step == 0:
		specSt, specSum = "running", "正在生成制品…"
	case in.Spec != nil && in.Spec.Stage == SpecDraft:
		specSt, specSum = "pending", "规格草稿待发起"
	}

	// 阶段 2：Clarify 澄清
	clarifySt, clarifySum := "pending", "按需触发"
	switch {
	case in.Spec != nil && in.Spec.Stage == SpecClarification:
		clarifySt, clarifySum = "waiting", fmt.Sprintf("待澄清 %d 项", len(in.Spec.Questions))
	case in.Spec != nil && (in.Spec.Stage == SpecReview || in.Spec.Stage == SpecReturned || in.Spec.Stage == SpecApproved || in.Spec.Stage == SpecRunning || in.Spec.Stage == SpecVerified):
		clarifySt, clarifySum = "done", "澄清已完成"
	case tagged || in.WaitingForTag || (running && in.Step > 1):
		clarifySt, clarifySum = "done", "口径无阻塞"
	}

	// 阶段 3：Plan & Tasks
	planSt, planSum := "pending", "待方案确认"
	switch {
	case in.Spec != nil && in.Spec.Stage == SpecReview:
		planSt, planSum = "waiting", "待你拍板方案"
	case in.Spec != nil && in.Spec.Stage == SpecReturned:
		planSt, planSum = "waiting", "方案已退回"
	case in.Spec != nil && (in.Spec.Stage == SpecApproved || in.Spec.Stage == SpecRunning || in.Spec.Stage == SpecVerified):
		planSt, planSum = "done", "方案已确认"
	case tagged || in.WaitingForTag || (running && in.Step > 2):
		planSt, planSum = "done", "已进入交付执行"
	}

	// 阶段 4：Implement & Test
	implSt, implSum := "pending", "等待执行"
	switch {
	case tagged || in.WaitingForTag || (in.Spec != nil && in.Spec.Stage == SpecVerified):
		if in.TestTotal > 0 {
			implSt, implSum = "done", fmt.Sprintf("测试 %d/%d 通过", in.TestPass, in.TestTotal)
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
