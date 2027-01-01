package domain

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// 草稿修订与确认（US-018，issue #160）。
//
// 修订只改「人能改的那几列」：Story 的标题、描述、优先级，Task 的标题、负责类型与负责人，
// 以及测试关联的 Story。编号与来源引用不动——编号被引用、引用要回到原文段落，
// 这两样改了就不是「同一份草稿的修订」，而是另一份草稿。
//
// 判据按事实流分两层：
//   - 修订落成一条事实，草稿的最终样子 = 生成结果 + 全部修订（按顺序apply），
//     所以「有没有未保存的改动」只是在问「编辑框与账本里最后一份草稿是否一致」。
//   - 确认另落一条事实，锁住确认时的草稿与输入快照。只有被确认的那一版可以发起执行：
//     确认之后又保存了修订，等于产生了一份新的未确认草稿，执行要等它再确认。

// BacklogStoryEdit 是 Story 上允许修订的字段。nil 表示这次不修改该字段，
// 空指针与字段缺席都能区分为「改成空值」——提交空标题会被拒，不会悄悄清空。
type BacklogStoryEdit struct {
	ClauseIDs  *[]string `json:"clauseIds,omitempty"`
	ProtoPages *[]string `json:"protoPages,omitempty"`
	Title      *string   `json:"title,omitempty"`
	Role       *string   `json:"role,omitempty"`
	Capability *string   `json:"capability,omitempty"`
	Value      *string   `json:"value,omitempty"`
	Priority   *string   `json:"priority,omitempty"`
}

// BacklogTestEdit 只允许改关联 Story：测试步骤来自 AT，改了就不是那份 AT 的用例了。
type BacklogTestEdit struct {
	StoryIDs *[]string `json:"storyIds,omitempty"`
}

type BacklogTaskEdit struct {
	Title           *string `json:"title,omitempty"`
	ResponsibleType *string `json:"responsibleType,omitempty"`
	Owner           *string `json:"owner,omitempty"`
}

// BacklogDraftEdit 是一张修订表。每一项的 Key 必须能在当前草稿里找到，
// 找不到就整张拒收——留一条挂在不存在对象上的修订，账本就说不清改的是什么。
type BacklogDraftEdit struct {
	Stories map[string]BacklogStoryEdit `json:"stories,omitempty"`
	Tasks   map[string]BacklogTaskEdit  `json:"tasks,omitempty"`
	Tests   map[string]BacklogTestEdit  `json:"tests,omitempty"`
}

const (
	backlogEditFieldLimit  = 2000
	backlogEditFieldsLimit = 1000
)

// NormalizeBacklogDraftEdit 校验字段边界并去掉没有改动的项。
// 归一化之后的编辑表可以直接落账：同一份文字重复保存不会再产生一条新修订。
func NormalizeBacklogDraftEdit(edit BacklogDraftEdit) (BacklogDraftEdit, error) {
	out := BacklogDraftEdit{}
	clean := func(field string, value *string) (*string, error) {
		if value == nil {
			return nil, nil
		}
		trimmed := strings.TrimSpace(*value)
		if utf8.RuneCountInString(trimmed) > backlogEditFieldLimit {
			return nil, fmt.Errorf("%s 超过 %d 字", field, backlogEditFieldLimit)
		}
		return &trimmed, nil
	}
	for key, story := range edit.Stories {
		if strings.TrimSpace(key) == "" {
			return out, fmt.Errorf("Story 编号不能为空")
		}
		var err error
		next := BacklogStoryEdit{}
		if next.ClauseIDs, err = NormalizeBacklogTrace(story.ClauseIDs, false); err != nil {
			return out, err
		}
		if next.ProtoPages, err = NormalizeBacklogTrace(story.ProtoPages, true); err != nil {
			return out, err
		}
		for field, value := range map[string]**string{
			"title": &next.Title, "role": &next.Role, "capability": &next.Capability, "value": &next.Value, "priority": &next.Priority,
		} {
			src := map[string]*string{"title": story.Title, "role": story.Role, "capability": story.Capability, "value": story.Value, "priority": story.Priority}[field]
			if *value, err = clean(field, src); err != nil {
				return out, fmt.Errorf("Story %s：%w", key, err)
			}
		}
		if next.Title == nil && next.Role == nil && next.Capability == nil && next.Value == nil && next.Priority == nil && next.ClauseIDs == nil && next.ProtoPages == nil {
			continue
		}
		if out.Stories == nil {
			out.Stories = map[string]BacklogStoryEdit{}
		}
		out.Stories[key] = next
	}
	for key, task := range edit.Tasks {
		if strings.TrimSpace(key) == "" {
			return out, fmt.Errorf("Task 编号不能为空")
		}
		var err error
		next := BacklogTaskEdit{}
		if next.Title, err = clean("title", task.Title); err != nil {
			return out, fmt.Errorf("Task %s：%w", key, err)
		}
		if next.Owner, err = clean("owner", task.Owner); err != nil {
			return out, fmt.Errorf("Task %s：%w", key, err)
		}
		if task.ResponsibleType != nil {
			switch value := strings.ToLower(strings.TrimSpace(*task.ResponsibleType)); value {
			case BacklogTaskManual, BacklogTaskAgent:
				next.ResponsibleType = &value
			default:
				return out, fmt.Errorf("Task %s：负责类型只能是 manual 或 agent", key)
			}
		}
		if next.Title == nil && next.Owner == nil && next.ResponsibleType == nil {
			continue
		}
		if out.Tasks == nil {
			out.Tasks = map[string]BacklogTaskEdit{}
		}
		out.Tasks[key] = next
	}
	for key, test := range edit.Tests {
		if strings.TrimSpace(key) == "" {
			return out, fmt.Errorf("用例编号不能为空")
		}
		if test.StoryIDs == nil {
			continue
		}
		ids := []string{}
		for _, id := range *test.StoryIDs {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if out.Tests == nil {
			out.Tests = map[string]BacklogTestEdit{}
		}
		out.Tests[key] = BacklogTestEdit{StoryIDs: &ids}
	}
	if len(out.Stories)+len(out.Tasks)+len(out.Tests) > backlogEditFieldsLimit {
		return out, fmt.Errorf("一次最多修订 %d 项", backlogEditFieldsLimit)
	}
	return out, nil
}

func (e BacklogDraftEdit) Empty() bool {
	return len(e.Stories) == 0 && len(e.Tasks) == 0 && len(e.Tests) == 0
}

// ApplyBacklogDraftEdit 把一张修订表叠到草稿上，返回新草稿。
//
// 与当前值相同的项跳过：修订表说「没变」就真的不记。找不到的对象整张拒收并点名，
// 免得修订被悄悄丢掉、页面显示「已保存」而账本里什么都没改。
func ApplyBacklogDraftEdit(draft BacklogDraft, edit BacklogDraftEdit, isRole func(string) bool) (BacklogDraft, error) {
	next := draft
	next.Stories = slices.Clone(draft.Stories)
	next.Tasks = slices.Clone(draft.Tasks)
	next.Tests = slices.Clone(draft.Tests)
	if edit.Empty() {
		return next, nil
	}
	stories := make(map[string]int, len(next.Stories))
	for i, story := range next.Stories {
		stories[story.ID] = i
	}
	tasks := make(map[string]int, len(next.Tasks))
	for i, task := range next.Tasks {
		if _, seen := tasks[task.ID]; !seen {
			tasks[task.ID] = i
		}
	}
	tests := make(map[string]int, len(next.Tests))
	for i, test := range next.Tests {
		tests[test.ID] = i
	}
	unknown := func(kind string, keys []string) error {
		slices.Sort(keys)
		return fmt.Errorf("当前草稿里没有要修订的 %s：%s", kind, strings.Join(keys, "、"))
	}
	var missing []string
	for id := range edit.Stories {
		if _, ok := stories[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return draft, unknown("Story", missing)
	}
	missing = missing[:0]
	for id := range edit.Tasks {
		if _, ok := tasks[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return draft, unknown("Task", missing)
	}
	missing = missing[:0]
	for id := range edit.Tests {
		if _, ok := tests[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return draft, unknown("用例", missing)
	}

	changed := false
	for id, field := range edit.Stories {
		story := &next.Stories[stories[id]]
		set := func(target *string, value *string) {
			if value != nil && *value != *target {
				*target, changed = *value, true
			}
		}
		set(&story.Title, field.Title)
		set(&story.Role, field.Role)
		set(&story.Capability, field.Capability)
		set(&story.Value, field.Value)
		set(&story.Priority, field.Priority)
		if field.ClauseIDs != nil && !slices.Equal(*field.ClauseIDs, story.ClauseIDs) {
			story.ClauseIDs, changed = slices.Clone(*field.ClauseIDs), true
		}
		if field.ProtoPages != nil && !slices.Equal(*field.ProtoPages, story.ProtoPages) {
			story.ProtoPages, changed = slices.Clone(*field.ProtoPages), true
		}
	}
	for id, field := range edit.Tasks {
		task := &next.Tasks[tasks[id]]
		set := func(target *string, value *string) {
			if value != nil && *value != *target {
				*target, changed = *value, true
			}
		}
		set(&task.Title, field.Title)
		set(&task.Owner, field.Owner)
		if field.ResponsibleType != nil && *field.ResponsibleType != task.ResponsibleType {
			task.ResponsibleType, changed = *field.ResponsibleType, true
		}
	}
	for id, field := range edit.Tests {
		if field.StoryIDs == nil {
			continue
		}
		test := &next.Tests[tests[id]]
		if !slices.Equal(test.StoryIDs, *field.StoryIDs) {
			test.StoryIDs, changed = slices.Clone(*field.StoryIDs), true
		}
	}
	if !changed {
		return draft, nil
	}
	// 关联列由测试关联推导：改过测试关联之后要重算，否则 Story 上挂着已经删掉的用例。
	byStory := map[string][]string{}
	for _, test := range next.Tests {
		for _, id := range test.StoryIDs {
			if _, ok := stories[id]; ok && !slices.Contains(byStory[id], test.ID) {
				byStory[id] = append(byStory[id], test.ID)
			}
		}
	}
	for i := range next.Stories {
		next.Stories[i].AcceptanceIDs = append([]string{}, byStory[next.Stories[i].ID]...)
	}
	return next, nil
}

// BacklogEditIssue 是确认前要逐项列出的问题：类别、对象与给人看的原因。
// Category 只用固定取值，页面按类别分组；原因写清「哪里不对、要改成什么」。
type BacklogEditIssue struct {
	Category string `json:"category"`
	ID       string `json:"id,omitempty"`
	TextID   string `json:"textId,omitempty"`
	Reason   string `json:"reason"`
}

// BacklogConfirmCheck 是确认前的全部判据，也是一个固定版本的指纹来源。
type BacklogConfirmCheck struct {
	UncoveredClauses []string           `json:"uncoveredClauses,omitempty"`
	UncoveredPages   []string           `json:"uncoveredPages,omitempty"`
	Eligible         bool               `json:"eligible"`
	Issues           []BacklogEditIssue `json:"issues"`
	// StaleStories 是锁定输入上重算不出来、由页面投影标失效的 Story。
	StaleStories []string `json:"staleStories"`
	// Blocking 是仍未答复的阻塞待确认项编号。
	Blocking []string `json:"blocking"`
}

// CheckBacklogConfirmation 逐项核对：
//
//   - 结构错误：Story/Task/用例编号不能为空、Task 只能挂在草稿里的 Story 上、
//     Task 编号唯一、手动任务必须有可签发的负责人；用例的 Given/When/Then 不能缺；
//   - 失效引用：页面投影算出来「当前锁定输入上重算不出来」的 Story；
//   - 阻塞待确认项：还没答复的 #159 冲突；
//   - 无验收 Story：没有任何已关联的完整用例。
//
// 全部通过才允许确认。判不了的情况（例如没有锁定输入快照）由调用方提前拦下，
// 不在这里默认放行。
func CheckBacklogConfirmation(draft BacklogDraft, isRole func(string) bool, staleStories []string, answers map[string]BacklogAnswer) BacklogConfirmCheck {
	check := BacklogConfirmCheck{Issues: []BacklogEditIssue{}, StaleStories: []string{}, Blocking: []string{}}
	stories := map[string]bool{}
	reported := map[string]bool{}
	for _, story := range draft.Stories {
		if story.ID == "" {
			reported["invalid_story_id"] = true
			check.Issues = append(check.Issues, BacklogEditIssue{Category: "structure", Reason: "存在没有编号的 Story"})
			continue
		}
		stories[story.ID] = true
	}
	for _, id := range staleStories {
		check.StaleStories = append(check.StaleStories, id)
		check.Issues = append(check.Issues, BacklogEditIssue{Category: "stale", ID: id,
			Reason: fmt.Sprintf("%s 的来源引用失效，当前锁定输入上重算不出来；请修复引用或重新生成草稿", id)})
	}
	plan := NewBacklogTaskPlan(draft.Tasks, isRole)
	if confirmation := plan.ValidateConfirmation(); !confirmation.Eligible {
		for _, issue := range confirmation.Issues {
			check.Issues = append(check.Issues, backlogPlanIssue(issue))
		}
	}
	for _, task := range draft.Tasks {
		// 任务是编排的依据，草稿里已经不在的 Story 不能继续挂着任务。
		if task.StoryID != "" && !stories[task.StoryID] {
			check.Issues = append(check.Issues, BacklogEditIssue{Category: "structure", ID: task.ID,
				Reason: fmt.Sprintf("Task %s 挂在草稿里不存在的 Story %s 上", task.ID, task.StoryID)})
		}
	}
	for _, test := range draft.Tests {
		if test.Given == "" || test.When == "" || test.Then == "" {
			check.Issues = append(check.Issues, BacklogEditIssue{Category: "structure", ID: test.ID,
				Reason: fmt.Sprintf("用例 %s 缺少 Given/When/Then", test.ID)})
			continue
		}
		for _, id := range test.StoryIDs {
			if id != "" && !stories[id] {
				check.Issues = append(check.Issues, BacklogEditIssue{Category: "structure", ID: test.ID,
					Reason: fmt.Sprintf("用例 %s 关联了草稿里不存在的 Story %s", test.ID, id)})
			}
		}
	}
	unmapped := draft.UnmappedStories()
	for _, story := range draft.Stories {
		if !slices.Contains(unmapped, story.ID) {
			continue
		}
		check.Issues = append(check.Issues, BacklogEditIssue{Category: "unmapped", ID: story.ID,
			Reason: fmt.Sprintf("%s 没有完整且已关联的验收用例，执行时无法判定做没做到", story.ID)})
	}
	for _, conflict := range ApplyBacklogAnswers(draft.Conflicts, answers) {
		if !conflict.Blocking || conflict.Status == BacklogConflictClosed {
			continue
		}
		check.Blocking = append(check.Blocking, conflict.ID)
		check.Issues = append(check.Issues, BacklogEditIssue{Category: "blocking", ID: conflict.ID,
			Reason: fmt.Sprintf("阻塞待确认项 %s（%s）还没有答复：%s", conflict.ID, conflict.Rule, conflict.Reason)})
	}
	check.Eligible = len(check.Issues) == 0
	return check
}

func backlogPlanIssue(issue BacklogTaskPlanIssue) BacklogEditIssue {
	id := ""
	if len(issue.Path) > 0 {
		id = issue.Path[0]
	}
	return BacklogEditIssue{Category: "structure", ID: id, TextID: strings.Join(issue.Path, " → "),
		Reason: backlogPlanIssueReason(issue)}
}

func backlogPlanIssueReason(issue BacklogTaskPlanIssue) string {
	path, dep := "", ""
	if len(issue.Path) > 0 {
		path = issue.Path[0]
	}
	if len(issue.Path) > 1 {
		dep = strings.Join(issue.Path[1:], " → ")
	}
	switch issue.Kind {
	case "invalid_task_id":
		return fmt.Sprintf("%s 下的 Task 没有编号", path)
	case "duplicate_task":
		return fmt.Sprintf("Task 编号 %s 重复，任务无法唯一归属", path)
	case "unassigned_manual_role":
		return fmt.Sprintf("Task %s 是人工任务，负责人要写成可签发的角色（BA/PA/DA/SA）", path)
	case "missing_dependency":
		return fmt.Sprintf("Task %s 依赖的 %s 在草稿里不存在", path, dep)
	case "ambiguous_dependency":
		return fmt.Sprintf("Task %s 依赖的 %s 编号重复，依赖指向不唯一", path, dep)
	case "implicit_dependency":
		return fmt.Sprintf("Task %s 依赖的 %s 没有在原文里明确编号", path, dep)
	case "cycle":
		return fmt.Sprintf("Task 依赖成环：%s", strings.Join(issue.Path, " → "))
	default:
		return fmt.Sprintf("Task 计划有问题（%s）：%s", issue.Kind, strings.Join(issue.Path, " → "))
	}
}

// BacklogConfirmedSnapshot 是确认时锁住的输入快照。
type BacklogConfirmedSnapshot struct {
	Seq  int    `json:"seq"`
	Hash string `json:"hash"`
}

// ConfirmedEdition 判断账本里的「已确认版本」是否仍适用于这条生成记录：
// 确认之后又保存了修订（revision > confirmed），已确认的那一版就不再是当前版本，
// 执行要等新版本再确认。
func ConfirmedEdition(current, confirmed int) bool {
	return confirmed != 0 && current <= confirmed
}
