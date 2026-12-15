package domain

import (
	"fmt"
	"strings"
)

// 工作项统一五步（Gitee #IL2RJC）。
//
// 周会定稿：每个 User Story 用内置 Agent 走 Prepare/Specify → Clarify → Plan →
// Build → Verify 五步，Specify 与 Clarify 不合并（澄清要可追溯）。此前系统里同时
// 存在三套口径：引导管线 6 段（admit / specify / clarify / plan / implement / tag）、
// 前端 fallbackPipeline 6 段、机器执行链路 7 步（artifacts … tag）。三套名字各说各话，
// 页面、接口、审计快照对「这一步叫什么、算不算做完」的答案不一致。
//
// 这里给出五步的唯一来源：键、英文名、中文名、顺序、说明。前端步骤条与面板、
// 后端引导（pipeline / 待办决策的 stage 文案）、审计快照都读这份定义，不再各自拼。
//
// 兼容边界：
//   - 键只进展示与归类，不改写任何历史事实。旧账本里的 stage="implement" /
//     stage="review" 记录、旧前端键（admit / specify / implement / tag）按下表
//     映射到新键显示，原值原样留在账本与事实流里。
//   - 机器执行链路（store.StepPlan 的 artifacts / converge / commit / test /
//     review / build / tag）是另一条轴：它回答「流水线跑到哪一格」。五步是
//     「这个人要推进到哪一步」，两者不互相替换；Build 步内部展示机器链路。
type ItemStageKey = string

const (
	ItemStagePrepare ItemStageKey = "prepare" // Prepare/Specify：准入、文档完备性与 spec.md
	ItemStageClarify ItemStageKey = "clarify" // Clarify：待澄清问题与业务拍板
	ItemStagePlan    ItemStageKey = "plan"    // Plan：plan.md / tasks.md 与输入快照
	ItemStageBuild   ItemStageKey = "build"   // Build：实现、单测、AI 代码评审与构建产物
	ItemStageVerify  ItemStageKey = "verify"  // Verify：验收用例与人工验收，通过才可打 tag
)

// ItemStageDef 是单个阶段的定义。LegacyKeys 只用于把历史记录归到本阶段显示，
// 不参与写入——账本追加语义与哈希链不受影响（宪法 I）。
type ItemStageDef struct {
	Key        string   `json:"key"`
	Index      int      `json:"index"`
	Name       string   `json:"name"`  // 稳定英文名：接口、前端与审计共用
	Label      string   `json:"label"` // 中文名：页面步骤条与决策卡
	Desc       string   `json:"desc"`  // 这一步做什么
	LegacyKeys []string `json:"legacyKeys,omitempty"`
}

// itemStageDefs 是顺序本身：Index 是阶段的对外序号，别再另存一份序号表。
//
// 序号从 1 起：页面上一直写「STEP 4 执行 / STEP 5 验收打 tag」，而这几句正好对应
// 五步里的 Build 与 Verify。保留 1..5 的编号，只有 Prepare 从旧的 STEP 0 挪到
// STEP 1，其余阶段的编号与文案不必跟着改，历史截图与文档仍对得上。
var itemStageDefs = []ItemStageDef{
	{
		Key: ItemStagePrepare, Index: 1, Name: "Prepare/Specify", Label: "准备与规格",
		Desc:       "核对 BRD 确认版与 PRD / AD / AT 是否齐全并生成 spec.md；缺项点名缺什么、找谁、补哪",
		LegacyKeys: []string{"admit", "specify", "admit_and_run"},
	},
	{
		Key: ItemStageClarify, Index: 2, Name: "Clarify", Label: "业务澄清",
		Desc:       "从 spec 提取待澄清问题并向人提问；回答落账后旧 Plan 标过期",
		LegacyKeys: []string{"clarify"},
	},
	{
		Key: ItemStagePlan, Index: 3, Name: "Plan", Label: "方案与任务",
		Desc:       "结合澄清结论与 AD 生成 plan.md / tasks.md，锁定输入快照",
		LegacyKeys: []string{"plan"},
	},
	{
		Key: ItemStageBuild, Index: 4, Name: "Build", Label: "实现与评审",
		Desc:       "按 Plan 实现、跑单测、AI 代码评审并构建产物；失败只重跑失败的部分",
		LegacyKeys: []string{"implement", "review", "run", "rework"},
	},
	{
		Key: ItemStageVerify, Index: 5, Name: "Verify", Label: "验收与打 tag",
		Desc:       "跑验收用例与人工验收，通过后才允许打 tag 进发布编排",
		LegacyKeys: []string{"tag", "verify"},
	},
}

// ItemStages 返回五步定义（副本：调用方改自己的切片不会改到这份唯一来源）。
func ItemStages() []ItemStageDef {
	out := make([]ItemStageDef, len(itemStageDefs))
	copy(out, itemStageDefs)
	return out
}

// ItemStageKeys 按顺序给出五步键。
func ItemStageKeys() []string {
	out := make([]string, 0, len(itemStageDefs))
	for _, d := range itemStageDefs {
		out = append(out, d.Key)
	}
	return out
}

// LookupItemStage 按键取阶段定义。只认新键：历史键先经 NormalizeItemStageKey 归一。
func LookupItemStage(key string) (ItemStageDef, bool) {
	key = strings.TrimSpace(key)
	for _, d := range itemStageDefs {
		if d.Key == key {
			return d, true
		}
	}
	return ItemStageDef{}, false
}

// NormalizeItemStageKey 把历史键（admit / specify / implement / review / tag 等）
// 归到五步键。返回 false 表示这个键不在任何一步里，调用方要如实标「判不了」，
// 不能拿一个默认阶段冒充。
func NormalizeItemStageKey(raw string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if key == "" {
		return "", false
	}
	for _, d := range itemStageDefs {
		if d.Key == key {
			return d.Key, true
		}
		for _, legacy := range d.LegacyKeys {
			if legacy == key {
				return d.Key, true
			}
		}
	}
	return "", false
}

// ItemStageLabel 给出中文名；判不出来返回空串，页面据此显示「判不了」。
func ItemStageLabel(key string) string {
	norm, ok := NormalizeItemStageKey(key)
	if !ok {
		return ""
	}
	d, _ := LookupItemStage(norm)
	return d.Label
}

// ItemStageName 给出稳定英文名（Prepare/Specify … Verify）。
func ItemStageName(key string) string {
	norm, ok := NormalizeItemStageKey(key)
	if !ok {
		return ""
	}
	d, _ := LookupItemStage(norm)
	return d.Name
}

// ItemStageIndexOf 给出阶段下标；判不出来返回 -1（不返回 0 冒充第一步）。
func ItemStageIndexOf(key string) int {
	norm, ok := NormalizeItemStageKey(key)
	if !ok {
		return -1
	}
	d, _ := LookupItemStage(norm)
	return d.Index
}

// ItemStageOfNoteAction 把一条工作项协作记录的动作归到五步里。
//
// 只做归类，不改记录本身：ai_review / review_rework 这类历史动作归到 Build，
// 页面与审计快照按 Build 展示，账本里的 action 与 stage 原值不动。
func ItemStageOfNoteAction(action string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "ai_specify", "admit_and_run", "item.admitted", "item.admit.rejected", "item.admit.inputs":
		return ItemStagePrepare, true
	case "clarify_answer", "clarify_check", "clarify_auto_resolved", "clarification":
		return ItemStageClarify, true
	case "ai_plan":
		return ItemStagePlan, true
	case "ai_review", "ai_review_skipped", "review_rework", "run_started",
		"ai_rework", "ai_rework_progress", "ai_rework_patched", "ai_rework_passed",
		"ai_rework_error", "ai_rework_limit", "ai_error":
		return ItemStageBuild, true
	}
	return "", false
}

// ItemStageOfDeliveryStep 把机器执行链路的一格归到五步。
//
// 机器链路是「流水线跑到哪一格」，不是另一套五步；这里只用于审计快照与受阻
// 节点落到哪一步显示。artifacts / converge / commit / test / review / build 都在
// Build 内完成，打 tag 那一格把交付交给 Verify 之后的人工闸。
func ItemStageOfDeliveryStep(stepKey string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(stepKey)) {
	case "artifacts", "converge", "commit", "test", "review", "build":
		return ItemStageBuild, true
	case "tag":
		return ItemStageVerify, true
	}
	return "", false
}

// ItemStagePrereqInput 是「这一步能不能单独重跑」的判据。
//
// 判据只吃已经落账的结论（引导与准入里同一批字段），不另造一套门槛：
// 页面上的按钮禁用理由、接口 4xx 的原因、审计快照里的缺口都从这里出。
type ItemStagePrereqInput struct {
	Stage        string
	HasWorkflow  bool // 非代码执行的工作项不跑这条链路
	SpecLocked   bool // 已打 tag / 已发布 / 历史只读：不再允许重跑前四步
	ReviewLocked bool

	HasSpec             bool // spec.md 已生成（AI 产出或结构化规格草稿）
	HasClarifyQuestions bool
	ClarifyAnswered     bool
	HasPlan             bool
	PlanStale           bool

	TestTotal   int
	TestPass    int
	BuildDigest string

	ChecksTotal   int
	ChecksPass    int
	CheckCommit   string
	HeadCommit    string
	ReviewVerdict string
	ReviewStale   bool
	Tag           string
}

// ItemStageBlock 判这一步现在能不能单独重跑。
//
// 返回空原因切片 = 可以重跑；非空 = 缺什么就点名什么，「判不了」也算一条缺口，
// 不拿空字符串冒充「都齐了」。阶段键先归一再判：旧键（admit / implement …）
// 归到五步后按同一套判据走，历史记录因此不会因为没有新键而被无故放行。
func ItemStageBlock(in ItemStagePrereqInput) (string, []string) {
	key, ok := NormalizeItemStageKey(in.Stage)
	if !ok {
		return "", []string{"阶段键认不出来（判不了）"}
	}
	if !in.HasWorkflow {
		return key, []string{"这类项不跑代码链路，五步不适用"}
	}
	if in.SpecLocked || in.ReviewLocked || strings.TrimSpace(in.Tag) != "" {
		return key, []string{"该工作项已打 tag / 已发布或处于只读状态，前四步不可重跑；如需变更请新建工作项"}
	}

	var missing []string
	switch key {
	case ItemStagePrepare:
		// Prepare 是链路起点，没有上游前置；重复生成 spec.md 会在账本里留下
		// 新一轮 ai_specify，旧 Plan 随之过期，由后续阶段自己判，不在这里拦。
		return key, nil
	case ItemStageClarify:
		if !in.HasSpec {
			missing = append(missing, "先完成 Prepare/Specify：还没有 spec.md，没有可澄清的问题来源")
		}
	case ItemStagePlan:
		if !in.HasSpec {
			missing = append(missing, "先完成 Prepare/Specify：还没有 spec.md")
		}
		if in.HasClarifyQuestions && !in.ClarifyAnswered {
			missing = append(missing, "先完成 Clarify：spec.md 里的待澄清问题还没有落账回答")
		}
	case ItemStageBuild:
		if !in.HasSpec {
			missing = append(missing, "先完成 Prepare/Specify：还没有 spec.md")
		}
		if in.HasClarifyQuestions && !in.ClarifyAnswered {
			missing = append(missing, "先完成 Clarify：待澄清问题还没有落账回答")
		}
		if !in.HasPlan {
			missing = append(missing, "先完成 Plan：还没有 plan.md")
		}
		if in.PlanStale {
			missing = append(missing, "Plan 已过期：澄清更新晚于当前 plan.md，请先重新生成方案")
		}
		// 复审看的是「上一轮有没有真实测试证据」：没有证据时评审只能判不了，
		// 让人对着一段空代码按「通过」不是重跑，是把门禁绕过去。
		if in.TestTotal <= 0 {
			missing = append(missing, "还没有测试证据：先跑一次交付并产出测试结果再复审")
		} else if in.TestPass != in.TestTotal {
			missing = append(missing, fmt.Sprintf("测试未全过（%d/%d）：先修到全绿再复审", in.TestPass, in.TestTotal))
		}
	case ItemStageVerify:
		missing = append(missing, ItemVerifyMissing(in)...)
	}
	return key, missing
}

// ItemVerifyMissing 判 Verify 这一步能不能放行（即「打 tag 的前置齐不齐」）。
//
// 与 bff 的打 tag 检查同一批结论：验收清单是否出自 HEAD、是否全验过、测试是否
// 全过、构建有没有 digest、AI 评审是否明确通过。缺证据一律算缺口——「评审结论
// 判不了」不能当通过，这就是宪法 II 的「缺证据不判绿」。
func ItemVerifyMissing(in ItemStagePrereqInput) []string {
	var missing []string
	if in.ChecksTotal <= 0 {
		missing = append(missing, "还没有验收清单：当前提交没有可用的验收项")
	} else if in.ChecksPass != in.ChecksTotal {
		missing = append(missing, fmt.Sprintf("还差 %d 条验收未通过（%d/%d）", in.ChecksTotal-in.ChecksPass, in.ChecksPass, in.ChecksTotal))
	} else if strings.TrimSpace(in.CheckCommit) != "" && in.CheckCommit != in.HeadCommit {
		missing = append(missing, fmt.Sprintf("验收清单出自提交 %s，不是 HEAD %s：改完代码要重出 AT 再验", in.CheckCommit, in.HeadCommit))
	}
	if in.TestTotal <= 0 {
		missing = append(missing, "还没有测试证据")
	} else if in.TestPass != in.TestTotal {
		missing = append(missing, fmt.Sprintf("测试未全过（%d/%d）", in.TestPass, in.TestTotal))
	}
	if strings.TrimSpace(in.BuildDigest) == "" {
		missing = append(missing, "还没有构建 digest：先完成构建产物")
	}
	switch {
	case in.ReviewStale:
		missing = append(missing, "AI 代码评审报告已过期（新一轮提交晚于评审）：先重新评审")
	case in.ReviewVerdict == "changes_requested":
		missing = append(missing, "AI 代码评审结论为「需修改」：整改并复审通过后再验收打 tag")
	case in.ReviewVerdict == "" || in.ReviewVerdict == "needs_verification" || in.ReviewVerdict == "unknown":
		missing = append(missing, "AI 代码评审结论判不了：缺证据不能当作通过，请补评审证据或由人明确记下验收依据")
	}
	return missing
}

// ItemStageRecord 是「这一步是谁做的、用什么模型、输入哪一版」的成文结论。
//
// 全部字段来自账本里已有的事实：协作记录的 kind/model 与 where（版本号），
// 不新增存储，也不拿配置里的默认模型冒充实际调用。
type ItemStageRecord struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Label        string `json:"label"`
	Actor        string `json:"actor,omitempty"`        // agent | human | system
	By           string `json:"by,omitempty"`           // 记录上的执行者（模型名或角色）
	Model        string `json:"model,omitempty"`        // 真实调用的模型；没配模型时为空
	InputVersion string `json:"inputVersion,omitempty"` // 输入依据的版本（spec/plan/提交号/Backlog 版本）
	At           string `json:"at,omitempty"`
	Action       string `json:"action,omitempty"`
	Text         string `json:"text,omitempty"`    // 一句话摘要，供详情页直接展示
	Unknown      string `json:"unknown,omitempty"` // 判不了的地方（例如历史记录没记模型）
}

// VerifyReviewItem 是「HEAD 上某一项工作项的评审结论」，供打 tag 前的 Verify 闸使用。
type VerifyReviewItem struct {
	ID            string
	ReviewVerdict string
	ReviewStale   bool
	ReadyForTag   bool // 这一项正等着打 tag（未打 tag、机器链路已跑完）
}

// VerifyReviewBlock 判 HEAD 上还有没有「Verify 未过」的评审结论。
//
// 判据只用明确说「不通过」的结论：changes_requested 与「报告已过期」。
// 没有评审记录的历史项不拦——那时的链路本来就不跑评审，拦下等于让历史工作项
// 永远打不了 tag；但「结论判不了」也不能当作通过，那种情况走人工验收清单，
// 由 CheckBlock 与闸门另外把关。返回空串表示这一步没有拦阻理由。
func VerifyReviewBlock(items []VerifyReviewItem) string {
	for _, it := range items {
		if !it.ReadyForTag {
			continue
		}
		switch {
		case it.ReviewStale:
			return fmt.Sprintf("工作项 %s 的 AI 代码评审报告已过期（新一轮提交晚于评审），请先重新评审再打 tag", it.ID)
		case it.ReviewVerdict == "changes_requested":
			return fmt.Sprintf("工作项 %s 的 AI 代码评审结论为「需修改」，整改并复审通过后再打 tag", it.ID)
		}
	}
	return ""
}
