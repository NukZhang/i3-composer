package domain

import (
	"slices"
	"strings"
)

const (
	BacklogTaskManual = "manual"
	BacklogTaskAgent  = "agent"

	BacklogTaskReady     = "ready"
	BacklogTaskBlocked   = "blocked"
	BacklogTaskCompleted = "completed"
	BacklogTaskUnknown   = "unknown"
)

type BacklogTaskPlanIssue struct {
	Kind string   `json:"kind"`
	Path []string `json:"path"`
}

type BacklogTaskConfirmation struct {
	Eligible bool                   `json:"eligible"`
	Issues   []BacklogTaskPlanIssue `json:"issues"`
}

type BacklogTaskPlan struct {
	tasks  []BacklogTask
	index  map[string]int
	isRole func(string) bool
}

func NewBacklogTaskPlan(tasks []BacklogTask, isRole func(string) bool) BacklogTaskPlan {
	plan := BacklogTaskPlan{tasks: tasks, index: make(map[string]int, len(tasks)), isRole: isRole}
	for i, task := range tasks {
		if _, exists := plan.index[task.ID]; exists {
			plan.index[task.ID] = -1
		} else {
			plan.index[task.ID] = i
		}
	}
	return plan
}

func (p BacklogTaskPlan) Find(id string) (BacklogTask, bool) {
	i, found := p.index[id]
	if id == "" || !found || i < 0 {
		return BacklogTask{}, false
	}
	return p.tasks[i], true
}

// 计划上的负责人用于检查分工是否明确。
func (p BacklogTaskPlan) AssignedRole(task BacklogTask) string {
	role := strings.ToUpper(strings.TrimSpace(task.Owner))
	if task.ResponsibleType == BacklogTaskManual && p.isRole(role) {
		return role
	}
	return ""
}

func (p BacklogTaskPlan) CanRecordCompletion(task BacklogTask, actor string) bool {
	return p.AssignedRole(task) != "" && p.isRole(actor)
}

func (p BacklogTaskPlan) Readiness(task BacklogTask, completed func(string) bool) (status string, waiting []string) {
	waiting = []string{}
	if _, unique := p.Find(task.ID); !unique {
		return BacklogTaskBlocked, waiting
	}
	if completed(task.ID) {
		return BacklogTaskCompleted, waiting
	}
	for _, id := range task.DependsOn {
		if p.dependencyIssue(id) != "" || !completed(id) {
			waiting = append(waiting, id)
		}
	}
	switch {
	case len(waiting) > 0:
		return BacklogTaskBlocked, waiting
	case task.ResponsibleType == BacklogTaskAgent || p.AssignedRole(task) != "":
		return BacklogTaskReady, waiting
	default:
		return BacklogTaskUnknown, waiting
	}
}

func (p BacklogTaskPlan) dependencyIssue(id string) string {
	i, found := p.index[id]
	switch {
	case !found || id == "":
		return "missing_dependency"
	case i < 0:
		return "ambiguous_dependency"
	case !p.tasks[i].IDDeclared:
		return "implicit_dependency"
	default:
		return ""
	}
}

// ValidateConfirmation 只校验 Task 计划。未来的确认写入可在同一份账本快照上调用，
// 任务是否做完与计划是否可确认是两个独立的判断。
func (p BacklogTaskPlan) ValidateConfirmation() BacklogTaskConfirmation {
	issues := []BacklogTaskPlanIssue{}
	reportedDuplicates := map[string]bool{}
	for _, task := range p.tasks {
		switch {
		case task.ID == "":
			issues = append(issues, BacklogTaskPlanIssue{"invalid_task_id", []string{task.StoryID}})
		case p.index[task.ID] < 0:
			if !reportedDuplicates[task.ID] {
				issues = append(issues, BacklogTaskPlanIssue{"duplicate_task", []string{task.ID}})
				reportedDuplicates[task.ID] = true
			}
		default:
			if task.ResponsibleType == BacklogTaskManual && p.AssignedRole(task) == "" {
				issues = append(issues, BacklogTaskPlanIssue{"unassigned_manual_role", []string{task.ID}})
			}
			for _, id := range task.DependsOn {
				if kind := p.dependencyIssue(id); kind != "" {
					issues = append(issues, BacklogTaskPlanIssue{kind, []string{task.ID, id}})
				}
			}
		}
	}
	if path := p.cyclePath(); len(path) > 0 {
		issues = append(issues, BacklogTaskPlanIssue{"cycle", path})
	}
	return BacklogTaskConfirmation{Eligible: len(issues) == 0, Issues: issues}
}

func (p BacklogTaskPlan) cyclePath() []string {
	path := []string{}
	seen := map[string]bool{}
	active := map[string]int{}
	var visit func(string) []string
	visit = func(id string) []string {
		if start, ok := active[id]; ok {
			return append(slices.Clone(path[start:]), id)
		}
		task, unique := p.Find(id)
		if !unique || seen[id] {
			return nil
		}
		seen[id], active[id] = true, len(path)
		path = append(path, id)
		for _, dependency := range task.DependsOn {
			if p.dependencyIssue(dependency) != "" {
				continue
			}
			if cycle := visit(dependency); cycle != nil {
				return cycle
			}
		}
		delete(active, id)
		path = path[:len(path)-1]
		return nil
	}
	// 按草稿顺序遍历各个分支，使包括独立分支在内的首个闭环可稳定复查。
	for _, task := range p.tasks {
		if cycle := visit(task.ID); cycle != nil {
			return cycle
		}
	}
	return nil
}
