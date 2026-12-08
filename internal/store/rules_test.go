package store

import (
	"errors"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本组用例逐条核对 ISS-16 的规则库验收。判据只看账本事实与投影：
//  1. Agent 的 actor 写不进生效事实（store 层最后一道闸）；
//  2. 规则变更进哈希链、可回滚，回滚后读出来的版本号正确；
//  3. 规则版本可以被 prompt 印记记下来（RecordRuleApplied + 投影读回）。

const ruleLedger = "projects"

func ruleFixture(id string) domain.RuleRequest {
	return domain.RuleRequest{
		ProjectID: "p1", ID: id, Category: domain.RuleCategoryCaliber,
		Text: "计费口径以账单日为准", DispatchID: "dispatch-1",
	}
}

func ruleFacts(t *testing.T, s *Store) []Fact {
	t.Helper()
	facts, err := s.Load(t.Context(), ruleLedger)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func ruleView(t *testing.T, s *Store) *RulesView {
	t.Helper()
	view, err := s.LoadRules(t.Context(), ruleLedger, "p1")
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// TestRuleProposeRequiresDispatch 核对「缺出处 dispatch 的规则发不出」：
// 拒绝发生在追加之前，账本长度与拒绝前一致。
func TestRuleProposeRequiresDispatch(t *testing.T) {
	s := newStore(t)
	before := len(ruleFacts(t, s))
	_, err := s.ProposeRule(t.Context(), ruleLedger, "PA", domain.RuleRequest{
		ProjectID: "p1", ID: "R-1", Category: domain.RuleCategoryCaliber, Text: "计费口径",
	})
	if !errors.Is(err, ErrRuleInvalid) {
		t.Fatalf("缺出处的提案应被拒：%v", err)
	}
	_, err = s.ProposeRule(t.Context(), ruleLedger, "PA", domain.RuleRequest{
		ProjectID: "p1", ID: "R-1", Category: "guess", Text: "计费口径", DispatchID: "d-1",
	})
	if !errors.Is(err, ErrRuleInvalid) {
		t.Fatalf("分类不在四类内的提案应被拒：%v", err)
	}
	if got := len(ruleFacts(t, s)); got != before {
		t.Fatalf("被拒的提案落进了账本：%d → %d", before, got)
	}
	// 反证：同一内容带上出处就能发出。
	if _, err := s.ProposeRule(t.Context(), ruleLedger, "PA", ruleFixture("R-1")); err != nil {
		t.Fatalf("带出处的提案应能发出：%v", err)
	}
}

// TestRuleActivationRefusesAgentActor 核对「Agent 无法写入生效规则」：
// superagent / i3-pipeline 这类 actor 在 store 层被拒，账本没有新增事实。
func TestRuleActivationRefusesAgentActor(t *testing.T) {
	s := newStore(t)
	if _, err := s.ProposeRule(t.Context(), ruleLedger, "PA", ruleFixture("R-1")); err != nil {
		t.Fatal(err)
	}
	before := len(ruleFacts(t, s))
	for _, actor := range []string{"superagent", "i3-pipeline", "agent-caller", "", "x-qa"} {
		_, err := s.ActivateRule(t.Context(), ruleLedger, actor, "p1", "R-1", 1, "D-1")
		if !errors.Is(err, ErrRuleActivateForbidden) {
			t.Fatalf("Actor %q 的生效应被拒：%v", actor, err)
		}
	}
	if got := len(ruleFacts(t, s)); got != before {
		t.Fatalf("Agent 的生效落进了账本：%d → %d", before, got)
	}
	// 没有拍板号同样发不出：人审是生效的前置事实，不是可选项。
	if _, err := s.ActivateRule(t.Context(), ruleLedger, "PA", "p1", "R-1", 1, ""); !errors.Is(err, ErrRuleActivateForbidden) {
		t.Fatalf("缺拍板的生效应被拒：%v", err)
	}
	if got := len(ruleFacts(t, s)); got != before {
		t.Fatalf("缺拍板的生效落进了账本：%d → %d", before, got)
	}
}

// TestRuleRollbackRestoresPreviousVersion 核对「可回滚且回滚后版本号正确」：
// v1 生效 → v2 提案并生效 → 回滚 v2 → 投影回到 v1，回滚事实指回 v2 与 v1。
func TestRuleRollbackRestoresPreviousVersion(t *testing.T) {
	s := newStore(t)
	if _, err := s.ProposeRule(t.Context(), ruleLedger, "PA", ruleFixture("R-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateRule(t.Context(), ruleLedger, "PA", "p1", "R-1", 1, "D-1"); err != nil {
		t.Fatal(err)
	}
	second := ruleFixture("R-1")
	second.Text = "计费口径改为自然月"
	if _, err := s.ProposeRule(t.Context(), ruleLedger, "PA", second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateRule(t.Context(), ruleLedger, "DA", "p1", "R-1", 2, "D-2"); err != nil {
		t.Fatal(err)
	}
	record := ruleView(t, s).FindRule("R-1")
	if record.EffectiveVersion != 2 || record.Text != "计费口径改为自然月" {
		t.Fatalf("换版后应生效 v2：%+v", record)
	}
	if v1 := record.FindVersion(1); v1.State != domain.RuleVersionReplaced {
		t.Fatalf("被替换的 v1 应记成 replaced：%+v", v1)
	}

	rolled, f, err := s.RollbackRule(t.Context(), ruleLedger, "SA", "p1", "R-1", "新口径未评审")
	if err != nil {
		t.Fatal(err)
	}
	if rolled.Version != 2 || rolled.RollbackTo != 1 {
		t.Fatalf("回滚应撤销 v2 并回到 v1：%+v", rolled)
	}
	if f.Type != FactRuleRolledBack || f.Actor != "SA" {
		t.Fatalf("回滚事实不符：%+v", f)
	}
	// 回放一遍：读出来的生效版本必须是 v1，且 v1 的内容是原来那句口径。
	record = ruleView(t, s).FindRule("R-1")
	if record.EffectiveVersion != 1 || record.Text != "计费口径以账单日为准" {
		t.Fatalf("回滚后应回到 v1：%+v", record)
	}
	if v2 := record.FindVersion(2); v2.State != domain.RuleStateRolledBack || v2.RollbackReason != "新口径未评审" ||
		v2.RollbackTo != 1 || v2.RolledBackBy != "SA" {
		t.Fatalf("被回滚的 v2 应留下撤销记录：%+v", v2)
	}
	// 哈希链完整：回滚事实挂在上一条的哈希上，序号连续。
	facts := ruleFacts(t, s)
	if last := facts[len(facts)-1]; last.Hash == "" || last.Prev != facts[len(facts)-2].Hash {
		t.Fatalf("规则事实没有进哈希链：%+v", last)
	}
}

// TestRuleRollbackRefusesAgentActor 核对回滚同样是人的动作。
func TestRuleRollbackRefusesAgentActor(t *testing.T) {
	s := newStore(t)
	if _, err := s.ProposeRule(t.Context(), ruleLedger, "PA", ruleFixture("R-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateRule(t.Context(), ruleLedger, "PA", "p1", "R-1", 1, "D-1"); err != nil {
		t.Fatal(err)
	}
	before := len(ruleFacts(t, s))
	if _, _, err := s.RollbackRule(t.Context(), ruleLedger, "superagent", "p1", "R-1", "我说了算"); !errors.Is(err, ErrRuleRollbackForbidden) {
		t.Fatalf("Agent 的回滚应被拒：%v", err)
	}
	if _, _, err := s.RollbackRule(t.Context(), ruleLedger, "PA", "p1", "R-1", "  "); !errors.Is(err, ErrRuleRollbackForbidden) {
		t.Fatalf("没有理由的回滚应被拒：%v", err)
	}
	if got := len(ruleFacts(t, s)); got != before {
		t.Fatalf("被拒的回滚落进了账本：%d → %d", before, got)
	}
}

// TestRuleAppliedRecordsPromptVersions 核对「prompt 记录规则版本」：
// 印记进账本、能按项目读回，且版本号与当时生效的一致。
func TestRuleAppliedRecordsPromptVersions(t *testing.T) {
	s := newStore(t)
	if _, err := s.ProposeRule(t.Context(), ruleLedger, "PA", ruleFixture("R-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateRule(t.Context(), ruleLedger, "PA", "p1", "R-1", 1, "D-1"); err != nil {
		t.Fatal(err)
	}
	record := *ruleView(t, s).FindRule("R-1")
	stamp := domain.NewRuleStamp(domain.RuleBindings([]domain.RuleRecord{record}))
	block := domain.RulePromptBlock("p1", []domain.RuleRecord{record})
	if block == "" || !contains(block, "v1") || !contains(block, "dispatch-1") {
		t.Fatalf("prompt 规则区应带版本与出处：%q", block)
	}
	applied := RuleApplied{ProjectID: "p1", By: "x-ba", Path: "worker/x-ba", Stamp: stamp}
	if _, err := s.RecordRuleApplied(t.Context(), ruleLedger, "x-ba", "worker/x-ba/turn-1", applied); err != nil {
		t.Fatal(err)
	}
	// 同一轮重试只落一条。
	if _, err := s.RecordRuleApplied(t.Context(), ruleLedger, "x-ba", "worker/x-ba/turn-1", applied); err != nil {
		t.Fatal(err)
	}
	view := ruleView(t, s)
	if len(view.Applied) != 1 {
		t.Fatalf("同一轮印记应只落一条：%d", len(view.Applied))
	}
	if version, ok := view.Applied[0].Stamp.VersionOf("R-1"); !ok || version != 1 {
		t.Fatalf("印记里的规则版本不符：%+v", view.Applied[0])
	}
	// 另一个项目的读取看不到 p1 的印记：规则按项目隔离。
	other, err := s.LoadRules(t.Context(), ruleLedger, "p2")
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Rules) != 0 || len(other.Applied) != 0 {
		t.Fatalf("别的项目读到了 p1 的规则：%+v", other)
	}
}

// TestRuleTamperedActivationRejectsReplay 核对「手写进账本的生效事实判不了」：
// 一条没有对应提案的 rule.activated 让整本账重放失败，而不是被读成生效。
func TestRuleTamperedActivationRejectsReplay(t *testing.T) {
	s := newStore(t)
	if _, err := s.Append(t.Context(), ruleLedger, FactRuleActivated, "PA", map[string]any{
		"id": "R-404", "version": 1, "decisionId": "D-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadRules(t.Context(), ruleLedger, "p1"); err == nil {
		t.Fatal("没有提案的生效事实应让重放判不了")
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
