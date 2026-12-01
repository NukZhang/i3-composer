package domain

import (
	"strings"
	"testing"
)

// 草稿修订与确认（#160）的判据：
//   - 只改允许的列，编号与来源引用不动；改不存在的对象整张拒收；
//   - 「没有未保存的改动」= 修订表里所有值都与当前草稿相同；
//   - 确认前的清单逐项点名：结构错误、失效引用、阻塞待确认项、无验收 Story。

func editDraft(t *testing.T) BacklogDraft {
	t.Helper()
	prd := "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n- Task: 校验领料单\n" +
		"\n## US-002 打印凭条\n作为仓管员，我希望打印凭条，以便交接留痕。\n"
	at := "## AC-001 登记成功\nStory: US-001\nGiven 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n" +
		"\n## AC-002 打印成功\nStory: US-002\nGiven 已领料\nWhen 打印凭条\nThen 留痕\n"
	sources := []BacklogSource{backlogFixture("prd", 3, prd), backlogFixture("at", 4, at)}
	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	return AssembleBacklogDraft(plan, checks)
}

func isRole(role string) bool {
	switch role {
	case "BA", "PA", "DA", "SA":
		return true
	}
	return false
}

func TestApplyBacklogDraftEditRevisesAllowedFields(t *testing.T) {
	draft := editDraft(t)
	title, priority := "打印小票", "P1"
	next, err := ApplyBacklogDraftEdit(draft, BacklogDraftEdit{Stories: map[string]BacklogStoryEdit{
		"US-002": {Title: &title, Priority: &priority},
	}}, isRole)
	if err != nil {
		t.Fatal(err)
	}
	story := next.Stories[1]
	if story.Title != "打印小票" || story.Priority != "P1" || story.ID != "US-002" {
		t.Fatalf("story = %+v", story)
	}
	// 编号与来源引用不许被动过：改了就不是同一份草稿的修订。
	if len(story.Sources) == 0 || story.Sources[0] != draft.Stories[1].Sources[0] {
		t.Fatalf("来源引用被改了：%+v", story.Sources)
	}
	if draft.Stories[1].Title == "打印小票" {
		t.Fatal("修订不该改写入参草稿")
	}
}

func TestApplyBacklogDraftEditRejectsUnknownObjects(t *testing.T) {
	draft := editDraft(t)
	title := "不存在"
	if _, err := ApplyBacklogDraftEdit(draft, BacklogDraftEdit{Stories: map[string]BacklogStoryEdit{
		"US-404": {Title: &title},
	}}, isRole); err == nil || !strings.Contains(err.Error(), "US-404") {
		t.Fatalf("修订到不存在的 Story 应当被拒并点名：%v", err)
	}
	if _, err := ApplyBacklogDraftEdit(draft, BacklogDraftEdit{Tasks: map[string]BacklogTaskEdit{
		"T-404": {Title: &title},
	}}, isRole); err == nil {
		t.Fatal("修订到不存在的 Task 应当被拒")
	}
}

func TestNormalizeBacklogDraftEditDropsUnchanged(t *testing.T) {
	same := "  "
	if edit, err := NormalizeBacklogDraftEdit(BacklogDraftEdit{Stories: map[string]BacklogStoryEdit{}}); err != nil || !edit.Empty() {
		t.Fatalf("空表：%+v %v", edit, err)
	}
	if _, err := NormalizeBacklogDraftEdit(BacklogDraftEdit{Tasks: map[string]BacklogTaskEdit{
		"T1": {ResponsibleType: &same},
	}}); err == nil {
		t.Fatal("负责类型只能是 manual 或 agent")
	}
	blank := "  "
	edit, err := NormalizeBacklogDraftEdit(BacklogDraftEdit{Stories: map[string]BacklogStoryEdit{
		"US-001": {Title: &blank},
	}})
	if err != nil || edit.Stories["US-001"].Title == nil || *edit.Stories["US-001"].Title != "" {
		t.Fatalf("去掉首尾空白后交给调用方判断：%+v %v", edit, err)
	}
	if _, err := NormalizeBacklogDraftEdit(BacklogDraftEdit{Stories: map[string]BacklogStoryEdit{
		"US-001": {Title: ptr(strings.Repeat("标", backlogEditFieldLimit+1))},
	}}); err == nil {
		t.Fatal("超长标题应当被拒")
	}
}

func ptr(value string) *string { return &value }

func TestCheckBacklogConfirmationPassesCleanDraft(t *testing.T) {
	draft := editDraft(t)
	check := CheckBacklogConfirmation(draft, isRole, nil, nil)
	if !check.Eligible || len(check.Issues) != 0 {
		t.Fatalf("干净草稿应当可确认：%+v", check)
	}
}

func TestCheckBacklogConfirmationListsEveryCategory(t *testing.T) {
	draft := editDraft(t)
	// 结构错误：人工任务没有可签发的负责人，用例缺 Given。
	draft.Tasks = append(draft.Tasks, BacklogTask{ID: "T-9", StoryID: "US-001", Title: "人工复核", ResponsibleType: BacklogTaskManual, Owner: "仓管员"})
	draft.Tests[0].Given = ""
	// 无验收 Story：US-002 的用例改挂到 US-001 上，US-002 就没有验收依据了。
	// 缺口列表由生成时算出，这里同步补上——
	// 页面投影按「当前关联」重算，两边口径一致。
	// 阻塞待确认项：一条没答复的冲突。
	draft.Conflicts = []BacklogConflict{{ID: "CF-1", Rule: "冻结期限", Blocking: true, Status: BacklogConflictOpen,
		PRD: BacklogConflictParty{Text: "冻结期限：7 天"}, AT: BacklogConflictParty{Text: "冻结期限：10 天"}}}
	draft.Tests[1].StoryIDs = []string{"US-001"}
	draft.Gaps = append(draft.Gaps, BacklogGap{StoryID: "US-002", Reason: unmappedStoryReason})
	check := CheckBacklogConfirmation(draft, isRole, []string{"US-002"}, nil)
	if check.Eligible {
		t.Fatal("有问题就不该可确认")
	}
	seen := map[string]bool{}
	for _, issue := range check.Issues {
		seen[issue.Category] = true
		if issue.Reason == "" {
			t.Fatalf("每条问题都要写清原因：%+v", issue)
		}
	}
	for _, category := range []string{"structure", "stale", "unmapped", "blocking"} {
		if !seen[category] {
			t.Fatalf("缺少 %s 类问题：%+v", category, check.Issues)
		}
	}
	if !strings.Contains(strings.Join(check.Blocking, ","), "CF-1") || len(check.StaleStories) != 1 {
		t.Fatalf("阻塞项与失效 Story 都要点名：%+v", check)
	}
	// 答复之后阻塞项不再拦，其余问题照旧。
	answered := map[string]BacklogAnswer{"CF-1": {By: "PA", At: "12-01 10:00", Text: "以 PRD 为准"}}
	again := CheckBacklogConfirmation(draft, isRole, []string{"US-002"}, answered)
	if len(again.Blocking) != 0 {
		t.Fatalf("答复过的待确认项不该再拦：%+v", again.Blocking)
	}
}

func TestConfirmedEdition(t *testing.T) {
	if ConfirmedEdition(0, 0) || ConfirmedEdition(12, 0) {
		t.Fatal("没确认过就不是已确认版本")
	}
	if !ConfirmedEdition(10, 12) {
		t.Fatal("确认发生在最后一次修订之后：当前版本就是已确认版本")
	}
	if ConfirmedEdition(14, 12) {
		t.Fatal("确认之后又保存了修订：已确认的已不是当前版本")
	}
}
