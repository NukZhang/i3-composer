package bff

import (
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 工作台「我的待办」的归口（Gitee #IL2RJ4）。
//
// 缺陷与 Issue 不进第二套列表：它们就落在既有待办里，由服务端统一算出
// 「这条为什么在人这里」。页面只按这一份判，不自己按 owner/st 再拼一套——
// 两处各判一套，迟早给出互相矛盾的说法。

// inboxTodo 是一条待办的归口结论。
//
// For 说明这条归谁：
//   - defect：验收不通过产生的修复项，等提缺陷的人重验；
//   - assignee：来源 issue 上指派了人，这条进被指派人的待办；
//   - issue：来自仓库 issue 的工作项，归它的负责方处理；
//   - owner：工作项自己的负责方；
//   - unowned：没有负责方，等人认领。
//
// 归口只影响「显示在谁的待办里」，不改变工作项负责人与交付状态。
type inboxTodo struct {
	Key   string `json:"key"`
	For   string `json:"for"`
	Owner string `json:"owner,omitempty"`
	State string `json:"state,omitempty"` // 来源 issue 的 open / closed
	Issue string `json:"issue,omitempty"`
	// Assignee 是来源 issue 上点名的人。For=assignee 时它决定这条进谁的待办。
	Assignee string `json:"assignee,omitempty"`
	Note     string `json:"note,omitempty"`
}

// inboxTodoOf 给出一个工作项的归口结论。
//
// 顺序是「先看它是不是验收失败产生的修复项，再看它是不是仓库来的」：
// 修复项一定归到提缺陷的那个验收动作上，来源 issue 只是它之后的出处。
func inboxTodoOf(it *store.Item) inboxTodo {
	todo := inboxTodo{Key: "item/" + it.ID, For: "owner", Owner: it.Owner}
	if it.Source != nil {
		todo.Issue = it.Source.Number
		todo.State = it.Source.State
		if it.Source.State == "closed" {
			// 来源关了但交付还可能在走：如实说「来源已关闭」，归口仍按工作项负责方。
			todo.Note = "来源已关闭"
		} else if it.Source.Kind == "issue" {
			todo.For = "issue"
		}
		// 指派优先于「来源 issue」这个泛称：这条不是给负责方的，是给被点名那个人的。
		// 放在状态判断之后，免得关闭状态又被指派覆盖成「有人要处理」。
		if it.Source.State != "closed" && len(it.Source.Assignees) > 0 {
			todo.For = "assignee"
			todo.Assignee = it.Source.Assignees[0]
		}
	}
	if it.Repair != nil {
		todo.For = "defect"
		todo.Note = "修复 " + it.Repair.Defect + " 后重验 " + it.Repair.Check
		// 修复项同样归到人：提缺陷的人要回来重验，但负责人仍是工作项的负责方。
		if len(todo.Assignee) == 0 && it.Source != nil && len(it.Source.Assignees) > 0 {
			todo.Assignee = it.Source.Assignees[0]
		}
		return todo
	}
	if strings.TrimSpace(it.Owner) == "" || it.Owner == "—" {
		todo.For = "unowned"
	}
	return todo
}

// todoSummary 是 /api/inbox 顶层的归口摘要：页面不遍历全表就能说清
// 「有几条在等我、其中几条是缺陷修复、几条来自仓库 issue」。
type todoSummary struct {
	Mine         int `json:"mine"`
	Defects      int `json:"defects"`
	Issues       int `json:"issues"`
	Unowned      int `json:"unowned"`
	SourceClosed int `json:"sourceClosed"`
}

// countTodo 把一条工作项的归口并进摘要。mine 的判据与前端一致：
// 负责方是当前角色、且不在已收口的状态里（run 为 waiting/verified/tagged/published 不算待办）。
func countTodo(sum *todoSummary, todo inboxTodo, it *store.Item, role string) {
	switch todo.For {
	case "defect":
		sum.Defects++
	case "issue":
		sum.Issues++
	case "unowned":
		sum.Unowned++
	}
	if todo.Note == "来源已关闭" {
		sum.SourceClosed++
	}
	if it.St == "done" || settledRun(it.Run) {
		return
	}
	if todo.For == "assignee" {
		if strings.EqualFold(todo.Assignee, role) {
			sum.Mine++
		}
		return
	}
	if todo.Owner == role {
		sum.Mine++
		return
	}
	// 没有负责方的工作项谁看到都算「在你眼前等人认领」，但只按角色口径计一次；
	// 这里不计入 Mine：它没有指派给任何人，算了就成了「凭空分给你的待办」。
}

// settledRun 是「已经交出去、不再等人处理」的几档。
func settledRun(run string) bool {
	switch strings.TrimSpace(run) {
	case "waiting", "verified", "tagged", "published":
		return true
	}
	return false
}

func todoSummaryText(role string, sum todoSummary) string {
	return fmt.Sprintf("分给 %s 的待办 %d 条（Issue %d · 缺陷修复 %d · 无人认领 %d · 来源已关闭 %d）",
		role, sum.Mine, sum.Issues, sum.Defects, sum.Unowned, sum.SourceClosed)
}
