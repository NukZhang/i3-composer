package domain

import (
	"sort"
	"strings"
)

// 版本视图（Gitee #IL2RJH）：1.0 / 2.0 / 3.0 三个版本的进度与阻塞项。
//
// 本文件只做判断，不读账本、不读时钟、不访问网络：给同一份里程碑与 issue
// 快照，必然得到同一组计数与同一批「判不了」（宪法 II）。
//
// 口径写在 docs/roadmap.md：
//   - 已完成 = 平台上的 issue 已关闭（closed）；
//   - 已取消 = 平台标记为已取消（rejected），单独计数，不冒充完成；
//   - 进行中 = 还没关，且平台标了进行中、或已经有人被指派；
//   - 未开始 = 还没关，也没有任何开工证据（没指派、平台没标进行中）；
//   - 阻塞 = 还没关，且带着阻断类标签。
//
// 「有指派人就算开工」是一条保守推定：团队只会在真动手时才指派。
// 平台给了状态原文（Gitee 的 issue_state）时优先信它，缺失时才退回推定。

// VersionBaselines 是三个版本的目标范围，与 docs/roadmap.md 一一对应。
//
// 这里只是给页面一个「还没同步也能列出三个版本、数字写判不了」的骨架；
// 版本的完整范围与判定完成的标志以文档为准，代码不另立一套口径。
var VersionBaselines = []VersionMilestone{
	{
		Title:       "1.0",
		Description: "快速开发与部署企业应用：专业团队快速开发应用与 Agent，含开发、部署、模型网关。",
	},
	{
		Title:       "2.0",
		Description: "扩展企业集成（ERP、监控）与员工应用的发布 / 沙箱管理。",
	},
	{
		Title:       "3.0",
		Description: "完善 ITSM 与 PLANNER。",
	},
}

// VersionMilestone 是仓库上的一个里程碑（进账本的形状）。
type VersionMilestone struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	State       string `json:"state,omitempty"` // open | closed
	DueOn       string `json:"dueOn,omitempty"` // 平台原值
	URL         string `json:"url,omitempty"`
}

// VersionIssue 是一条 issue 进账本的最小快照。
//
// 只留版本视图用得上的字段：状态、状态原文、里程碑、标签、指派人。
// 正文不进账本——它是需求同步的事，版本视图不看正文。
type VersionIssue struct {
	Number    string   `json:"number"`
	Title     string   `json:"title"`
	State     string   `json:"state"`              // open | closed | rejected
	StateRaw  string   `json:"stateRaw,omitempty"` // 平台状态原文（Gitee: 待办的/进行中/已完成/已取消）
	Milestone string   `json:"milestone,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
	URL       string   `json:"url,omitempty"`
}

// VersionSnapshot 是一次显式同步读到的仓库状态。
//
// More 表示平台还有下一页没读：这时计数是下限，页面据此说明「还有未读页」，
// 而不是把只读到的一页说成全部。
type VersionSnapshot struct {
	Provider      string             `json:"provider"`
	Repo          string             `json:"repo"`
	ReadAt        string             `json:"readAt"`
	By            string             `json:"by,omitempty"`
	Milestones    []VersionMilestone `json:"milestones"`
	Issues        []VersionIssue     `json:"issues"`
	MilestoneMore bool               `json:"milestoneMore,omitempty"`
	IssueMore     bool               `json:"issueMore,omitempty"`
}

// VersionRepoKey 是快照的归属键：同一个仓库在不同提供方上是两回事。
func VersionRepoKey(provider, repo string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "\x00" + strings.Trim(strings.TrimSpace(repo), "/")
}

// VersionLabel 把里程碑标题归一成版本编号（1.0 / v2.0 → 2.0）。
//
// ok=false 表示标题不是「x.y」形状：label 原样返回（去空白），调用方单列
// 「标题不规范」，不把它硬塞进某个版本。
func VersionLabel(title string) (label string, ok bool) {
	trimmed := strings.TrimSpace(title)
	digits := strings.SplitN(trimmed, ".", 2)
	if len(digits) != 2 {
		return trimmed, false
	}
	major, minor := digits[0], digits[1]
	// v1.0 与 1.0 是同一个版本；其它形式（1.0-beta、Q1）不归一。
	if len(major) > 1 && (major[0] == 'v' || major[0] == 'V') {
		major = major[1:]
	}
	if !allDigits(major) || !allDigits(minor) {
		return trimmed, false
	}
	return major + "." + minor, true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// versionBlockingLabels 是「这条现在过不去」的证据：团队在平台上显式标过。
//
// 只看标签，不猜正文。未知标签不算阻塞——把普通标签当阻塞会让每个版本
// 都显得卡住，阻塞项也就失去意义。
var versionBlockingLabels = map[string]bool{
	"p0-阻断":                true,
	"blocked":              true,
	"阻塞":                   true,
	"needs-human":          true,
	"waiting-for-decision": true,
}

// VersionIssueView 是页面上一行 issue。
type VersionIssueView struct {
	Number    string `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	StateRaw  string `json:"stateRaw,omitempty"`
	URL       string `json:"url,omitempty"`
	Milestone string `json:"milestone,omitempty"`
	// Status 是 done | cancelled | inProgress | notStarted | unknown。
	Status string `json:"status"`
	// Blocked 与 BlockReason 只对未关闭的 issue 有意义：关掉的 issue 不再是阻塞。
	Blocked     bool   `json:"blocked,omitempty"`
	BlockReason string `json:"blockReason,omitempty"`
}

// VersionSummary 是一个版本的一行结论。
//
// Known=false 表示这一版判不了：原因在 UnknownReason 里（还没同步 / 里程碑列表
// 没读完 / 该里程碑不在仓库里）。计数在判不了时一律不展示，页面写「判不了」。
type VersionSummary struct {
	Label       string   `json:"label"`
	Titles      []string `json:"titles,omitempty"` // 归一后相同的多个里程碑标题
	Description string   `json:"description,omitempty"`
	State       string   `json:"state,omitempty"`
	DueOn       string   `json:"dueOn,omitempty"`
	URL         string   `json:"url,omitempty"`

	Total      int `json:"total"`
	Done       int `json:"done"`
	Cancelled  int `json:"cancelled"`
	InProgress int `json:"inProgress"`
	NotStarted int `json:"notStarted"`
	Blocked    int `json:"blocked"`

	Known         bool   `json:"known"`
	UnknownReason string `json:"unknownReason,omitempty"`
	// More 表示这次同步还有未读页：计数是下限。
	More bool `json:"more,omitempty"`

	Issues []VersionIssueView `json:"issues,omitempty"`
}

// VersionView 是一次版本视图读取的全部结论。
type VersionView struct {
	Provider      string           `json:"provider,omitempty"`
	Repo          string           `json:"repo,omitempty"`
	ReadAt        string           `json:"readAt,omitempty"`
	Known         bool             `json:"known"`
	UnknownReason string           `json:"unknownReason,omitempty"`
	MilestoneMore bool             `json:"milestoneMore,omitempty"`
	IssueMore     bool             `json:"issueMore,omitempty"`
	Versions      []VersionSummary `json:"versions"`
	// Unclassified 是挂在标题不规范里程碑上的 issue：不硬归版本，单列。
	Unclassified []VersionSummary `json:"unclassified,omitempty"`
	// Unassigned 是还没打里程碑的 issue 数（只算还没关的：关掉的没打就没打）。
	Unassigned int `json:"unassigned"`
}

// BuildVersionView 由一次同步快照算出三个版本的进度。
//
// 没有快照（还没同步过）时仍列出基线里的三个版本，但每一版都标判不了：
// 「不知道」不是「0 条」。里程碑列表没读完时，仓库里查不到的版本同样判不了——
// 这时「没找到」可能只是还没翻到下一页。
func BuildVersionView(snap *VersionSnapshot) VersionView {
	// 未同步：骨架照样给出，原因如实写。
	if snap == nil {
		view := VersionView{Versions: make([]VersionSummary, 0, len(VersionBaselines))}
		for _, base := range VersionBaselines {
			label, _ := VersionLabel(base.Title)
			view.Versions = append(view.Versions, VersionSummary{
				Label: label, Titles: []string{base.Title}, Description: base.Description,
				Known: false, UnknownReason: "还没有同步里程碑：先点「同步版本数据」，或确认仓库是否有里程碑",
			})
		}
		return view
	}
	view := VersionView{Provider: snap.Provider, Repo: snap.Repo, ReadAt: snap.ReadAt,
		Known: true, MilestoneMore: snap.MilestoneMore, IssueMore: snap.IssueMore,
		Versions: []VersionSummary{}}

	// 里程碑按归一后的版本号归并；标题不规范的单列。同名版本合并标题，
	// 描述取第一个非空的——重复登记时不做取舍，只保证页面能看到原文。
	milestones := map[string][]VersionMilestone{}
	order := []string{}
	unclassifiedMilestones := map[string]VersionMilestone{}
	for _, m := range snap.Milestones {
		label, ok := VersionLabel(m.Title)
		if !ok {
			if _, seen := unclassifiedMilestones[label]; !seen {
				unclassifiedMilestones[label] = m
			}
			continue
		}
		if _, seen := milestones[label]; !seen {
			order = append(order, label)
		}
		milestones[label] = append(milestones[label], m)
	}

	issuesByVersion := map[string][]VersionIssueView{}
	unclassifiedIssues := map[string][]VersionIssueView{}
	unassigned := 0
	for _, issue := range snap.Issues {
		item := versionIssueView(issue)
		title := strings.TrimSpace(issue.Milestone)
		if title == "" {
			// 关掉又没打里程碑的 issue 不参与任何统计：它既不属于某版，也不在等人。
			if issue.State == "open" {
				unassigned++
			}
			continue
		}
		label, ok := VersionLabel(title)
		if !ok {
			unclassifiedIssues[label] = append(unclassifiedIssues[label], item)
			continue
		}
		issuesByVersion[label] = append(issuesByVersion[label], item)
	}

	// 版本顺序按编号自然排序（基线里的三个版本一定在），
	// 仓库里多登记的 1.9 / 1.10 也各占一行：它们有 issue，不能藏起来。
	labels := []string{}
	seen := map[string]bool{}
	for _, base := range VersionBaselines {
		label, _ := VersionLabel(base.Title)
		if seen[label] {
			continue
		}
		seen[label] = true
		labels = append(labels, label)
	}
	for _, label := range order {
		if !seen[label] {
			seen[label] = true
			labels = append(labels, label)
		}
	}
	for label := range issuesByVersion {
		if !seen[label] {
			seen[label] = true
			labels = append(labels, label)
		}
	}
	sort.Slice(labels, func(i, j int) bool { return compareVersionLabel(labels[i], labels[j]) < 0 })

	for _, label := range labels {
		summary := VersionSummary{Label: label, Issues: issuesByVersion[label]}
		entries := milestones[label]
		if len(entries) == 0 {
			// 仓库里没有这个里程碑：可能是真的没建，也可能是列表没读完。
			summary.Known = false
			if snap.MilestoneMore {
				summary.UnknownReason = "里程碑列表还没读完，这一版在剩余页里才算得出来"
			} else {
				summary.UnknownReason = "仓库里没有标题为 " + label + " 的里程碑（或 issue 没挂里程碑）"
			}
			// 没有里程碑登记但有 issue 挂着同名标签时，仍然给出计数，
			// 因为「issue 上写着 1.0」本身就是证据；只是不冒充有里程碑描述。
			if len(summary.Issues) > 0 {
				summary.Known = true
				summary.UnknownReason = ""
				summary.Titles = []string{label}
			}
		} else {
			summary.Known = true
			for _, m := range entries {
				summary.Titles = append(summary.Titles, m.Title)
				if summary.Description == "" {
					summary.Description = m.Description
				}
				if summary.DueOn == "" {
					summary.DueOn = m.DueOn
				}
				if summary.State == "" {
					summary.State = m.State
				}
				if summary.URL == "" {
					summary.URL = m.URL
				}
			}
			summary.More = snap.IssueMore
		}
		if summary.Known {
			countVersionIssues(&summary)
		}
		view.Versions = append(view.Versions, summary)
	}

	// 标题不规范的里程碑按出现顺序列出：它们有 issue 挂着，只是归不进版本。
	titles := make([]string, 0, len(unclassifiedMilestones))
	for title := range unclassifiedMilestones {
		titles = append(titles, title)
	}
	sort.Strings(titles)
	for _, title := range titles {
		m := unclassifiedMilestones[title]
		summary := VersionSummary{Label: title, Titles: []string{title},
			Description: m.Description, State: m.State, DueOn: m.DueOn, URL: m.URL,
			Known: true, Issues: unclassifiedIssues[title],
			UnknownReason: "里程碑标题不是「主版本.次版本」，不归入任何版本"}
		countVersionIssues(&summary)
		view.Unclassified = append(view.Unclassified, summary)
	}
	for title, items := range unclassifiedIssues {
		if _, ok := unclassifiedMilestones[title]; ok {
			continue
		}
		summary := VersionSummary{Label: title, Known: true, Issues: items,
			UnknownReason: "里程碑标题不是「主版本.次版本」，不归入任何版本"}
		countVersionIssues(&summary)
		view.Unclassified = append(view.Unclassified, summary)
	}
	sort.Slice(view.Unclassified, func(i, j int) bool { return view.Unclassified[i].Label < view.Unclassified[j].Label })
	view.Unassigned = unassigned
	return view
}

func countVersionIssues(summary *VersionSummary) {
	summary.Total = len(summary.Issues)
	summary.Done, summary.Cancelled, summary.InProgress, summary.NotStarted, summary.Blocked = 0, 0, 0, 0, 0
	for _, item := range summary.Issues {
		switch item.Status {
		case "done":
			summary.Done++
		case "cancelled":
			summary.Cancelled++
		case "inProgress":
			summary.InProgress++
		case "notStarted":
			summary.NotStarted++
		}
		if item.Blocked {
			summary.Blocked++
		}
	}
}

func versionIssueView(issue VersionIssue) VersionIssueView {
	item := VersionIssueView{Number: issue.Number, Title: issue.Title, State: issue.State,
		StateRaw: issue.StateRaw, URL: issue.URL, Milestone: issue.Milestone}
	switch issue.State {
	case "closed":
		item.Status = "done"
	case "rejected", "cancelled":
		item.Status = "cancelled"
	case "open":
		if label, ok := blockingLabel(issue.Labels); ok {
			item.Blocked, item.BlockReason, item.Status = true, "带阻断标签 "+label, "inProgress"
			return item
		}
		if versionIssueStarted(issue) {
			item.Status = "inProgress"
		} else {
			item.Status = "notStarted"
		}
	default:
		// 平台给了个没见过的状态：不猜它是完成还是没开始。
		item.Status = "unknown"
	}
	return item
}

func versionIssueStarted(issue VersionIssue) bool {
	raw := strings.TrimSpace(issue.StateRaw)
	if raw != "" {
		switch raw {
		case "进行中", "progressing", "in progress", "doing":
			return true
		case "待办的", "open", "opened", "todo", "to do":
			return false
		}
	}
	return len(issue.Assignees) > 0
}

func blockingLabel(labels []string) (string, bool) {
	for _, label := range labels {
		if versionBlockingLabels[strings.ToLower(strings.TrimSpace(label))] {
			return label, true
		}
	}
	return "", false
}

// compareVersionLabel 按主、次版本数字排序，让 1.10 排在 1.9 之后。
func compareVersionLabel(a, b string) int {
	amaj, amin, aok := splitLabel(a)
	bmaj, bmin, bok := splitLabel(b)
	if !aok || !bok {
		return strings.Compare(a, b)
	}
	if amaj != bmaj {
		return cmpInt(amaj, bmaj)
	}
	return cmpInt(amin, bmin)
}

func splitLabel(label string) (int, int, bool) {
	parts := strings.SplitN(label, ".", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	major, minor := 0, 0
	for _, r := range parts[0] {
		if r < '0' || r > '9' {
			return 0, 0, false
		}
		major = major*10 + int(r-'0')
	}
	for _, r := range parts[1] {
		if r < '0' || r > '9' {
			return 0, 0, false
		}
		minor = minor*10 + int(r-'0')
	}
	return major, minor, true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// VersionOfIssue 给交付指标用：一条来源 issue 属于哪个版本。
//
// 三种结论都要分得开：
//   - "1.0"：issue 挂着可识别的里程碑；
//   - ""（known=true）：issue 在快照里但没有里程碑，确实是「未定版本」；
//   - known=false：快照里没有这条 issue（还没同步 / 同步时它不在保留范围），判不了。
func VersionOfIssue(snap *VersionSnapshot, number string) (label string, known bool) {
	if snap == nil {
		return "", false
	}
	number = strings.TrimSpace(number)
	for _, issue := range snap.Issues {
		if strings.TrimSpace(issue.Number) != number {
			continue
		}
		title := strings.TrimSpace(issue.Milestone)
		if title == "" {
			return "", true
		}
		if normalized, ok := VersionLabel(title); ok {
			return normalized, true
		}
		return title, true
	}
	return "", false
}
