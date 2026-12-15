package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 工作项执行状态（US-019，issue #161）。
//
// 需求池与工作项详情对「这一项推进到哪儿了」要给出同一套说法：
// 阶段（待领取 / 执行中 / 受阻 / 已完成）、当前执行节点、负责方、最近更新时间，
// 以及「接下来能做什么」。状态本身就是账本投影的属性，这里只做一次口径判断，
// 页面拿到的是一份成文结论，不再各自拼。

// ItemPhase 是执行阶段的四档。
//
// 只分四档而不是把 run 的原值直接摆出来：run 里 draft / waiting / paused / tagged
// 这类值是历史实现的中间态，用户要判断的是「要不要我动手、动什么手」，
// 四档正好对应「待领取（没人动）/ 执行中（等它跑）/ 受阻（要我处理）/ 已完成（可以往下走）」。
type ItemPhase string

const (
	ItemPhaseTodo  ItemPhase = "todo"  // 待领取：还没发起，或还没人接
	ItemPhaseDoing ItemPhase = "doing" // 执行中：workflow 在跑
	ItemPhaseStuck ItemPhase = "stuck" // 受阻：卡住等人处理（受阻或失败）
	ItemPhaseDone  ItemPhase = "done"  // 已完成：可以交付或已交付
)

// ItemStepPlan 是交付链路的固定七步（与 store.StepPlan 同名同序，这里只取标题）。
// 领域层要知道「一步叫什么」，是为了在受阻时点名卡在哪一步；
// 步骤数量与顺序的变化仍以 store 的 StepPlan 为准，两边不一致时以投影给的步骤为准。
//
// 注意：这是机器链路的七格，不是用户要推进的五步（见 item_stage.go）。
// 它由 store.StepPlan 派生，键与顺序都出自那里；这里只是投影缺失时的兜底，
// 单独存一份标题会与 StepPlan 漂移，所以只保留键，标题在运行时从键翻出来。
var stepTitles = []string{"生成源码", "收敛", "提交", "测试", "AI 代码评审", "构建", "打 tag"}

// ItemStepStatus.Stage 标出这一格在五步里归到哪一步，定义与归类见 item_stage.go。

// ItemStatusInput 是投影里与执行状态相关的字段。
//
// 单独抽一个入参而不是直接吃 store.Item：domain 不导入 store，
// 这里也不该为了一个状态口径把整条投影依赖反转过来。
type ItemStatusInput struct {
	ID         string
	Kind       string // Story | Task
	Run        string // idea | draft | running | waiting | verified | paused | blocked | failed | published | tagged
	St         string // todo | doing | done
	Step       int
	Steps      []string // 每步的短标题；空则用固定七步
	StepKeys   []string // 每步的内部键（artifacts / review / tag …），用于归到五步；可选
	StepStates []string // 每步真实状态（done | doing | blocked | skipped | todo）；可选，用于透传 review 步真实态
	StepAts    []string // 每步完成时间；可选
	Owner      string   // 负责方（Agent 或人）
	At         string   // 投影里最后一条相关事实的时间
	UpdatedAt  string   // 最近一次状态相关事实的时间（调用方从事实流里取）
	Blocked    string   // 受阻原因
	BlockedBy  string   // 谁标的
	Failed     string   // 上一轮失败原因
	Tag        string
	Version    string
	URL        string

	// 已确认的 Backlog 版本（#160）。没有 Backlog 生成记录时为空串。
	BacklogRevision  int
	BacklogConfirmed bool
	// Historical 表示这一项挂在一份已经被更新的历史 Backlog 上：只读，执行状态不回填。
	Historical bool
}

// ItemAction 是详情页能点的「可执行的处理动作」。
//
// Key 与页面上按钮的 data-testid 一致，免得两边各起一套名字；
// 能不能点由服务端判，页面不再自己猜（越权与前置条件都在这里说清楚）。
type ItemAction struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Reason string `json:"reason,omitempty"`
}

// ItemStatus 是给页面的执行状态成文结论。
type ItemStatus struct {
	Phase       ItemPhase        `json:"phase"`
	PhaseText   string           `json:"phaseText"`
	Node        string           `json:"node"`        // 当前执行节点，如「第 4/6 步 测试」
	Responsible string           `json:"responsible"` // 负责方
	UpdatedAt   string           `json:"updatedAt"`   // 最近更新时间
	Reason      string           `json:"reason,omitempty"`
	Actions     []ItemAction     `json:"actions"`
	ReadOnly    bool             `json:"readOnly"`
	Backlog     BacklogStatus    `json:"backlog"`
	Steps       []ItemStepStatus `json:"steps"`
	// Unknown 列出「比不了/判不了」的地方，页面要如实标注，不拿空值冒充正常。
	Unknown []string `json:"unknown,omitempty"`
}

// BacklogStatus 把「这一项依据的是哪一版 Backlog」摆出来。
type BacklogStatus struct {
	Revision  int    `json:"revision"`
	Confirmed bool   `json:"confirmed"`
	Text      string `json:"text"`
}

// ItemStepStatus 是逐步骤的状态，页面据此画时间线。
type ItemStepStatus struct {
	Index  int    `json:"index"`
	Title  string `json:"title"`
	State  string `json:"state"` // done | doing | todo | blocked | stopped
	At     string `json:"at,omitempty"`
	IsNode bool   `json:"isNode"`
	// Stage 是这一格在五步里归到哪一步（prepare | clarify | plan | build | verify）。
	// 机器链路七格不是第二套口径：artifacts..build 都在 build 里，tag 那一格是 verify 的人工闸。
	Stage string `json:"stage,omitempty"`
}

// ItemStatusOptions 是「当前这个人能做什么」的入参：页面上的按钮集合由会话和前置条件共同决定。
type ItemStatusOptions struct {
	CanBuild   bool // 可以发起构建
	CanTag     bool // 有验证/打 tag 权限
	CanBacklog bool
}

// PhaseText 给出四档的中文说法。
func (p ItemPhase) Text() string {
	switch p {
	case ItemPhaseTodo:
		return "待领取"
	case ItemPhaseDoing:
		return "执行中"
	case ItemPhaseStuck:
		return "受阻"
	case ItemPhaseDone:
		return "已完成"
	}
	return "判不了"
}

// ItemStatusOf 把投影字段判成一份状态结论。
//
// 判断顺序是「先看有没有结论，再看卡在哪」：
//   - published / verified / tagged：已完成（能不能往下走看具体档，但都不在「等人处理」里）；
//   - blocked / failed：受阻，卡住的节点和原因必须点名，判不出来就说判不了；
//   - running：执行中；
//   - 其余（idea / draft / waiting / paused / 空）：待领取。
//
// 历史 Backlog 上的工作项一律只读：当前执行状态不回填到历史版本（US-019 第三条）。
func ItemStatusOf(in ItemStatusInput, opts ItemStatusOptions) ItemStatus {
	steps := buildItemSteps(in)
	out := ItemStatus{
		Responsible: in.Owner,
		UpdatedAt:   in.UpdatedAt,
		Actions:     []ItemAction{},
		Steps:       steps,
		Backlog:     backlogStatusOf(in),
	}
	if out.Responsible == "" {
		out.Responsible = "未指派"
	}
	out.Phase = itemPhaseOf(in)
	out.PhaseText = out.Phase.Text()
	if out.UpdatedAt == "" {
		out.Unknown = append(out.Unknown, "最近更新时间")
		out.UpdatedAt = "判不了"
	}

	// 当前执行节点：完成时是最后一步，受阻/失败时是卡住的那一步，执行中是正在做的那一步。
	out.Node = itemNodeOf(in, steps)
	// 节点标签是「第 1/6 步 标题」，而步骤上只有标题：拿标题跟整句比永远对不上，
	// 时间线上就没有哪一格被标成当前节点。按节点标签的尾段比。
	for i := range out.Steps {
		out.Steps[i].IsNode = strings.HasSuffix(out.Node, out.Steps[i].Title) && out.Node != "判不了"
	}

	switch out.Phase {
	case ItemPhaseStuck:
		out.Reason = itemStuckReason(in)
	case ItemPhaseDone:
		out.Reason = itemDoneReason(in)
	}

	if in.Historical {
		// 历史版本只读：动作一律不给，理由说清楚是「历史」，不是「你没权限」。
		out.ReadOnly = true
		out.Actions = append(out.Actions, ItemAction{Key: "readonly", Label: "历史 Backlog 只读", Reason: "这一项挂在已被更新取代的 Backlog 上，执行状态以当前版本为准，不回填到历史"})
		return out
	}
	out.Actions = itemActionsOf(in, out.Phase, opts)
	if len(out.Unknown) == 0 {
		out.Unknown = nil
	}
	return out
}

func itemPhaseOf(in ItemStatusInput) ItemPhase {
	switch in.Run {
	// waiting 是「机器五步已跑完、等打 tag 进池」：还在等人动手，不是完成。
	// 投影那边给它 St=done（机器部分确实做完了），只看 St 就会判成已完成（#161 验收）。
	case "published", "tagged", "verified":
		return ItemPhaseDone
	case "blocked", "failed":
		return ItemPhaseStuck
	case "running":
		return ItemPhaseDoing
	case "waiting":
		return ItemPhaseTodo
	}
	// 没有 run 的非 Story 项（制品、配置）按 st 判：done 就是完成，其余待领取。
	if in.Run == "" {
		if in.St == "done" {
			return ItemPhaseDone
		}
		return ItemPhaseTodo
	}
	if in.St == "done" {
		return ItemPhaseDone
	}
	return ItemPhaseTodo
}

func buildItemSteps(in ItemStatusInput) []ItemStepStatus {
	titles := in.Steps
	if len(titles) == 0 {
		titles = stepTitles
	}
	out := make([]ItemStepStatus, 0, len(titles))
	for i, title := range titles {
		if i == 0 && title == "生成制品" {
			title = "生成源码"
		}
		state := "todo"
		switch {
		case in.Run == "published", in.Run == "tagged", in.Run == "verified":
			state = "done"
		case i < in.Step:
			state = "done"
		case i == in.Step && in.Run == "running":
			state = "doing"
		case i == in.Step && (in.Run == "blocked" || in.Run == "failed"):
			state = "blocked"
		case i == in.Step && in.Run == "paused":
			state = "stopped"
		}
		// 开局那次投影里 Run 还是 idea、「发起」这一步照旧算 doing，所以 Run 收紧之后
		// 停在 doing 的那一格还得认一次：否则刚发起的工作项，第一步显示成没开始，
		// 时间线上一个「正在做」都没有（#161 验收第 2 条）。
		if in.Run == "running" && i < in.Step {
			state = "done"
		}
		// 尊重投影给出的明确步骤状态（如 AI 代码评审的 doing / blocked / skipped），
		// 避免把未生成的历史 review 步误标为 done，或覆盖手动重新评审时的 doing 态（#IL289Z）。
		if i < len(in.StepStates) {
			switch in.StepStates[i] {
			case "doing", "blocked", "skipped":
				state = in.StepStates[i]
			}
		}
		at := ""
		if i < len(in.StepAts) {
			at = in.StepAts[i]
		}
		stage := ""
		if i < len(in.StepKeys) {
			if key, ok := ItemStageOfDeliveryStep(in.StepKeys[i]); ok {
				stage = key
			}
		}
		out = append(out, ItemStepStatus{Index: i, Title: title, State: state, At: at, Stage: stage})
	}
	if in.Run == "running" && in.Step >= 0 && in.Step < len(out) {
		out[in.Step].State = "doing"
	}
	return out
}

// itemNodeOf 给出「当前执行节点」。判不出来就返回「判不了」，不拿空字符串冒充。
func itemNodeOf(in ItemStatusInput, steps []ItemStepStatus) string {
	n := len(steps)
	if n == 0 {
		return "判不了"
	}
	stepNode := func(i int) string {
		if i < 0 || i >= n {
			return "判不了"
		}
		return fmt.Sprintf("第 %d/%d 步 %s", i+1, n, steps[i].Title)
	}
	switch in.Run {
	case "published", "tagged", "verified":
		return stepNode(n - 1)
	case "blocked", "failed", "paused":
		if in.Step < 0 || in.Step >= n {
			// 卡在账本没记的地方（例如准入被拒、workflow 没起来）：不硬指一步。
			return "判不了"
		}
		return stepNode(in.Step)
	case "running":
		if in.Step < 0 || in.Step >= n {
			return "判不了"
		}
		return stepNode(in.Step)
	case "idea", "draft", "waiting", "":
		if in.Run == "waiting" {
			// waiting 的 Step 是下一条待做步骤（打 tag 是最后一步，下标 n-1）：
			// 机器五步跑完时 Step 正好是 n-1，直接指它；真落到了 n 以外才兜回最后一步。
			if in.Step >= 0 && in.Step < n {
				return stepNode(in.Step)
			}
			return stepNode(n - 1)
		}
		return "未发起"
	}
	return "判不了"
}

func itemStuckReason(in ItemStatusInput) string {
	switch in.Run {
	case "failed":
		if strings.TrimSpace(in.Failed) == "" {
			return "上一轮执行失败，账本里没有记下原因（判不了）"
		}
		return in.Failed
	case "blocked":
		parts := []string{}
		if strings.TrimSpace(in.Blocked) != "" {
			parts = append(parts, in.Blocked)
		} else {
			parts = append(parts, "账本里没有记下受阻原因（判不了）")
		}
		if in.BlockedBy != "" {
			parts = append(parts, "由 "+in.BlockedBy+" 标记")
		}
		return strings.Join(parts, " · ")
	}
	return ""
}

func itemDoneReason(in ItemStatusInput) string {
	switch in.Run {
	case "published":
		reason := "已发布"
		if in.Version != "" {
			reason += " " + in.Version
		}
		if in.Tag != "" {
			reason += " · tag " + in.Tag
		}
		if in.URL != "" {
			reason += " · " + in.URL
		}
		return reason
	case "tagged":
		return "已打 tag，等发布编排"
	case "verified":
		return "自动化链路已完成，等打 tag"
	}
	return ""
}

// itemActionsOf 列出这一档能做的动作。
//
// 每个动作都带「为什么现在能做/不能做」：不可点的按钮也给理由，页面不必再解释一遍。
func itemActionsOf(in ItemStatusInput, phase ItemPhase, opts ItemStatusOptions) []ItemAction {
	out := []ItemAction{}
	canStart := opts.CanBuild
	backlogReason := ""
	// 没有 Backlog（Revision 0）不拦；有 Backlog 但还没确认时，发起按钮说明拦下的理由。
	if in.BacklogRevision > 0 && !(in.BacklogConfirmed && in.BacklogRevision > 0) {
		backlogReason = fmt.Sprintf("Backlog 第 %d 版还没确认，只有已确认的版本可以进入执行", in.BacklogRevision)
	}
	// 回到 Backlog 的条件不只看「受阻」：执行停在打 tag、Backlog 又换了新版本时，
	// 想再往下走就得先回到当前那一版去看；历史版本本身只读，动作在别处已经收成了 readonly。
	canHandleBacklog := in.Historical || in.BacklogRevision > 0
	switch phase {
	case ItemPhaseTodo, ItemPhaseStuck:
		action := ItemAction{Key: "run", Label: "发起执行"}
		switch {
		case !canStart:
			action.Label = "重新发起"
			action.Reason = "发起执行需要工作台会话"
		case backlogReason != "":
			action.Label = "重新发起"
			action.Reason = backlogReason
		}
		out = append(out, action)
		// 受阻时提供返回 Backlog 的入口。
		if phase == ItemPhaseStuck || canHandleBacklog {
			handle := ItemAction{Key: "backlog", Label: "回到 Backlog 处理"}
			if !opts.CanBacklog {
				handle.Reason = "处理 Backlog 需要工作台会话"
			}
			out = append(out, handle)
		}
	case ItemPhaseDoing:
		out = append(out, ItemAction{Key: "intervene", Label: "介入", Reason: "执行中可以随时介入"})
	case ItemPhaseDone:
		if in.Run == "verified" {
			tag := ItemAction{Key: "verify", Label: "前往验证并打 tag"}
			if !opts.CanTag {
				tag.Reason = "打 tag 需要工作台会话"
			}
			out = append(out, tag)
		}
		if in.Run == "published" || in.Run == "tagged" {
			out = append(out, ItemAction{Key: "release", Label: "去项目级发布编排", Reason: "部署按 tag 走发布批次，不在这一项里做"})
		}
	}
	return out
}

func backlogStatusOf(in ItemStatusInput) BacklogStatus {
	// 没有确认时不能标「已确认」：标记只说明「定稿版是它」，没定过就没有定稿。
	confirmed := in.BacklogConfirmed && in.BacklogRevision > 0
	switch {
	case in.BacklogRevision == 0:
		return BacklogStatus{Text: "这一项不挂在 Backlog 生成记录上"}
	case in.Historical:
		return BacklogStatus{Revision: in.BacklogRevision, Confirmed: confirmed,
			Text: fmt.Sprintf("历史 Backlog 第 %d 版 · 只读", in.BacklogRevision)}
	case confirmed:
		return BacklogStatus{Revision: in.BacklogRevision, Confirmed: true,
			Text: fmt.Sprintf("已确认 Backlog 第 %d 版", in.BacklogRevision)}
	}
	return BacklogStatus{Revision: in.BacklogRevision,
		Text: fmt.Sprintf("Backlog 第 %d 版 · 未确认", in.BacklogRevision)}
}

// SortedUnknown 把「判不了」的项排序后拼接，给页面和日志一个稳定顺序。
func SortedUnknown(unknown []string) string {
	if len(unknown) == 0 {
		return ""
	}
	sorted := append([]string(nil), unknown...)
	sort.Strings(sorted)
	return strings.Join(sorted, "、")
}
