package domain

import (
	"strings"
	"testing"
)

// 冲突检测的判据是「同一条规则、两套会改变业务结果的口径」：
// 报多了人会一条条点掉，报少了 Agent 会自己挑一个写进代码（#159）。

const (
	conflictPRD = "## US-001 登记领料逾期\n作为仓管员，我希望超期领料被冻结，以便控制损耗。\n" +
		"冻结期限：7 天\n- Task: 校验领料单\n"
	conflictAT = "## AC-001 超期领料被冻结\nStory: US-001\nGiven 领料单已超期\nWhen 仓管员提交领料\nThen 领料被冻结\n冻结期限：10 天\n"
)

func conflictDraft(t *testing.T, prd, at string) ([]BacklogSource, BacklogDraft) {
	t.Helper()
	sources := []BacklogSource{backlogFixture("prd", 7, prd), backlogFixture("at", 9, at)}
	plan, err := GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := AssembleBacklogDraft(plan, checks)
	conflicts, err := DetectBacklogConflicts(sources, plan, checks)
	if err != nil {
		t.Fatal(err)
	}
	draft.Conflicts = conflicts
	return sources, draft
}

func TestDetectBacklogConflictsReportsBothSides(t *testing.T) {
	_, draft := conflictDraft(t, conflictPRD, conflictAT)
	if len(draft.Conflicts) != 1 {
		t.Fatalf("conflicts = %+v", draft.Conflicts)
	}
	conflict := draft.Conflicts[0]
	if !conflict.Blocking || conflict.Status != BacklogConflictOpen || conflict.Type != BacklogConflictTypeConflict {
		t.Fatalf("conflict = %+v", conflict)
	}
	if conflict.Rule != "冻结期限" || conflict.PRD.Value != "7 天" || conflict.AT.Value != "10 天" {
		t.Fatalf("conflict = %+v", conflict)
	}
	// 双方原文与行号都要在：答复的人不该回头翻当时的输入。
	if conflict.PRD.Text != "冻结期限：7 天" || conflict.PRD.Line != 3 || conflict.PRD.Digest == "" {
		t.Fatalf("prd party = %+v", conflict.PRD)
	}
	if conflict.AT.Text != "冻结期限：10 天" || conflict.AT.Line != 6 || conflict.AT.Kind != "at" {
		t.Fatalf("at party = %+v", conflict.AT)
	}
	if len(conflict.StoryIDs) != 1 || conflict.StoryIDs[0] != "US-001" {
		t.Fatalf("story ids = %+v", conflict.StoryIDs)
	}
	if !strings.Contains(conflict.Reason, "7 天") || !strings.Contains(conflict.Reason, "10 天") {
		t.Fatalf("reason = %q", conflict.Reason)
	}
}

func TestDetectBacklogConflictsIgnoresSameRule(t *testing.T) {
	at := strings.Replace(conflictAT, "冻结期限：10 天", "冻结期限：７ 天", 1)
	// 全角与半角是同一种写法，不报冲突。
	if _, draft := conflictDraft(t, conflictPRD, at); len(draft.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v", draft.Conflicts)
	}
	prd := strings.Replace(conflictPRD, "冻结期限：7 天", "未使用的说明", 1)
	if _, draft := conflictDraft(t, prd, conflictAT); len(draft.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v", draft.Conflicts)
	}
}

func TestDetectBacklogConflictsIsStableAcrossRegeneration(t *testing.T) {
	_, first := conflictDraft(t, conflictPRD, conflictAT)
	_, second := conflictDraft(t, conflictPRD, conflictAT)
	if first.Conflicts[0].ID != second.Conflicts[0].ID {
		t.Fatalf("id changed: %s != %s", first.Conflicts[0].ID, second.Conflicts[0].ID)
	}
	changed := strings.Replace(conflictPRD, "冻结期限：7 天", "冻结期限：14 天", 1)
	_, third := conflictDraft(t, changed, conflictAT)
	if third.Conflicts[0].ID == first.Conflicts[0].ID {
		t.Fatal("口径改过之后还是同一条待确认项")
	}
}

func TestDetectBacklogConflictsKeepsPRDSelfInconsistent(t *testing.T) {
	prd := conflictPRD + "冻结期限：14 天\n"
	_, draft := conflictDraft(t, prd, conflictAT)
	if len(draft.Conflicts) != 2 {
		t.Fatalf("conflicts = %+v", draft.Conflicts)
	}
	selfCheck := 0
	for _, conflict := range draft.Conflicts {
		if conflict.PRD.Kind == conflict.AT.Kind {
			selfCheck++
			if !strings.Contains(conflict.Reason, "写了两个口径") {
				t.Fatalf("reason = %q", conflict.Reason)
			}
		}
	}
	if selfCheck != 1 {
		t.Fatalf("self check conflicts = %+v", draft.Conflicts)
	}
}

func TestDetectBacklogConflictsSkipsStoryLabelsAndProse(t *testing.T) {
	// Task、Owner 这类 Story 段落自己的标签不是规则口径；纯说明文字没有可比的口径。
	prd := "## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\nTask: 校验领料单\nOwner: 仓管员\n" +
		"超期处理：见附录\n"
	at := "## AC-001 登记成功\nStory: US-001\nGiven 有效的领料单\nWhen 仓管员登记领料\nThen 库存记录更新\n" +
		"Task: 收银复核\n超期处理：另行约定\n"
	_, draft := conflictDraft(t, prd, at)
	if len(draft.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v", draft.Conflicts)
	}
}

func TestDetectBacklogConflictsOnlyComparesLinkedAcceptance(t *testing.T) {
	// AC-002 没关联 US-001：它的口径与这条 Story 无关，不该报在这条 Story 上。
	at := conflictAT + "\n## AC-002 别的口径\nStory: US-999\nGiven 无关\nWhen 无关\nThen 无关\n冻结期限：30 天\n"
	_, draft := conflictDraft(t, conflictPRD, at)
	if len(draft.Conflicts) != 1 || draft.Conflicts[0].AT.Line != 6 {
		t.Fatalf("conflicts = %+v", draft.Conflicts)
	}
}

func TestApplyBacklogAnswersClosesConflict(t *testing.T) {
	_, draft := conflictDraft(t, conflictPRD, conflictAT)
	id := draft.Conflicts[0].ID
	closed := ApplyBacklogAnswers(draft.Conflicts, map[string]BacklogAnswer{
		id: {By: "PA", At: "12-01 10:00", Text: "以 PRD 为准：超期 7 天冻结"},
	})
	if closed[0].Status != BacklogConflictClosed {
		t.Fatalf("status = %q", closed[0].Status)
	}
	if !strings.Contains(closed[0].Reason, "以 PRD 为准") || !strings.Contains(closed[0].Reason, "PA") {
		t.Fatalf("reason = %q", closed[0].Reason)
	}
	if blocking := BlockingBacklogConflicts(closed); len(blocking) != 0 {
		t.Fatalf("blocking = %+v", blocking)
	}
	same := ApplyBacklogAnswers(draft.Conflicts, map[string]BacklogAnswer{id: {By: "PA", At: "12-01 10:00", Text: "  "}})
	if blocking := BlockingBacklogConflicts(same); len(blocking) != 1 || blocking[0] != id {
		t.Fatalf("blocking = %+v", blocking)
	}
}

func TestNormalizeBacklogAnswer(t *testing.T) {
	if _, err := NormalizeBacklogAnswer("   "); err == nil {
		t.Fatal("空答复应当被拒")
	}
	if got, err := NormalizeBacklogAnswer(" 以 PRD 为准 "); err != nil || got != "以 PRD 为准" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := NormalizeBacklogAnswer(strings.Repeat("答", backlogConflictAnswerLimit+1)); err == nil {
		t.Fatal("超长答复应当被拒")
	}
}

func TestBlockingBacklogConflictsIgnoresHints(t *testing.T) {
	hint := BacklogConflict{ID: "CF-1", Type: BacklogConflictTypeHint, Blocking: false, Status: BacklogConflictOpen}
	if blocking := BlockingBacklogConflicts([]BacklogConflict{hint}); len(blocking) != 0 {
		t.Fatalf("blocking = %+v", blocking)
	}
}
