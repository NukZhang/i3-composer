package domain

import (
	"strings"
	"testing"
)

// 本组用例核对 ISS-16 的规则判据：出处必填、人审后生效、回滚目标与 prompt 印记。

func ruleVersion(version int, state, digest string) RuleVersionRecord {
	return RuleVersionRecord{Version: version, Category: RuleCategoryCaliber, Text: "口径 " + digest,
		DispatchID: "dispatch-" + digest, Digest: digest, State: state}
}

func ruleRecord(versions ...RuleVersionRecord) RuleRecord {
	record := RuleRecord{ID: "R-1", ProjectID: "p1", Versions: versions}
	for _, v := range versions {
		if v.State == RuleStateActive {
			record.EffectiveVersion = v.Version
			record.State = RuleStateActive
		}
	}
	return record
}

// TestRuleRequestValidate 核对写入前判据：分类、正文、出处与项目缺一不可。
func TestRuleRequestValidate(t *testing.T) {
	base := RuleRequest{ProjectID: "p1", ID: "R-1", Category: RuleCategoryCaliber,
		Text: "计费口径以账单日为准", DispatchID: "dispatch-1"}
	if err := base.Validate(); err != nil {
		t.Fatalf("合法提案被拒：%v", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func(*RuleRequest)
	}{
		{"缺出处", func(r *RuleRequest) { r.DispatchID = "  " }},
		{"出处形状不对", func(r *RuleRequest) { r.DispatchID = "有 空格" }},
		{"分类不在四类", func(r *RuleRequest) { r.Category = "guess" }},
		{"正文为空", func(r *RuleRequest) { r.Text = "  " }},
		{"正文超长", func(r *RuleRequest) { r.Text = strings.Repeat("规", maxRuleText+1) }},
		{"缺项目", func(r *RuleRequest) { r.ProjectID = "" }},
		{"标识不合法", func(r *RuleRequest) { r.ID = "R 1" }},
	} {
		req := base
		tt.mutate(&req)
		if err := req.Validate(); err == nil {
			t.Fatalf("%s：应被拒", tt.name)
		}
	}
	// 四类分类名与顺序是经验卡的分组契约：改名等于改交付语义。
	if got := RuleCategories(); len(got) != 4 || got[0] != RuleCategoryCaliber || got[3] != RuleCategoryCounterexample {
		t.Fatalf("四类分组不符：%v", got)
	}
	for _, category := range RuleCategories() {
		if RuleCategoryName(category) == "" {
			t.Fatalf("分类 %q 没有中文名", category)
		}
	}
}

// TestRuleActivateRequiresHumanAndDispatch 核对「人审后生效」的两条闸：
// 非真人 actor 一律拒绝；缺出处的版本不可激活。
func TestRuleActivateRequiresHumanAndDispatch(t *testing.T) {
	record := ruleRecord(ruleVersion(1, RuleStateDraft, "d1"))
	for _, actor := range []string{"superagent", "i3-pipeline", "agent-caller", ""} {
		if err := record.AcceptActivate(1, actor); err == nil {
			t.Fatalf("Actor %q 应被拒", actor)
		}
	}
	for _, actor := range []string{"BA", "PA", "DA", "SA"} {
		if err := record.AcceptActivate(1, actor); err != nil {
			t.Fatalf("工作台角色 %q 应能激活：%v", actor, err)
		}
	}
	missing := ruleRecord(RuleVersionRecord{Version: 1, Category: RuleCategoryCaliber, Text: "x", State: RuleStateDraft})
	if err := missing.AcceptActivate(1, "PA"); err == nil {
		t.Fatal("缺出处的版本不可激活")
	}
	if err := record.AcceptActivate(2, "PA"); err == nil {
		t.Fatal("不存在的版本不可激活")
	}
}

// TestRuleApprovesRule 核对「拍板证据必须指向这一版」。
func TestRuleApprovesRule(t *testing.T) {
	record := ruleRecord(ruleVersion(1, RuleStateDraft, "d1"))
	version := record.FindVersion(1)
	evidenceID := record.ID + ":v" + "1"
	approved := DecisionRecord{
		Level: DecisionLevelApprove, State: DecisionResolved, Resolution: DecisionApproved, By: "PA",
		Evidence: []DecisionEvidence{{Kind: "artifact", ID: evidenceID, Digest: version.Digest}},
	}
	if err := approved.ApprovesRule(record, 1); err != nil {
		t.Fatalf("指向这一版的 L2 应能批准：%v", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func(*DecisionRecord)
	}{
		{"不是 L2", func(d *DecisionRecord) { d.Level = DecisionLevelInform }},
		{"还没结论", func(d *DecisionRecord) { d.State = DecisionWaiting }},
		{"被拒", func(d *DecisionRecord) { d.Resolution = DecisionRejected }},
		{"拍板人不是真人", func(d *DecisionRecord) { d.By = "superagent" }},
		{"证据指向别的版本", func(d *DecisionRecord) { d.Evidence[0].ID = record.ID + ":v2" }},
		{"证据摘要不匹配", func(d *DecisionRecord) { d.Evidence[0].Digest = "sha256:" + strings.Repeat("0", 64) }},
		{"没有证据", func(d *DecisionRecord) { d.Evidence = nil }},
	} {
		decision := approved
		decision.Evidence = append([]DecisionEvidence(nil), approved.Evidence...)
		tt.mutate(&decision)
		if err := decision.ApprovesRule(record, 1); err == nil {
			t.Fatalf("%s：不应算作人审", tt.name)
		}
	}
}

// TestRuleRollbackTarget 核对回滚目标：回到这一版之前最近一个生效过的版本。
func TestRuleRollbackTarget(t *testing.T) {
	// v1 生效后被 v2 替换，v2 生效，v3 只是草稿。
	record := ruleRecord(
		ruleVersion(1, RuleVersionReplaced, "d1"),
		ruleVersion(2, RuleStateActive, "d2"),
		ruleVersion(3, RuleStateDraft, "d3"),
	)
	if got := record.RollbackTarget(2); got != 1 {
		t.Fatalf("回滚 v2 应回到 v1：%d", got)
	}
	// 没有更早的生效版本可回：回到草稿态（0），而不是停在已回滚的版本上。
	only := ruleRecord(ruleVersion(1, RuleStateActive, "d1"))
	if got := only.RollbackTarget(1); got != 0 {
		t.Fatalf("只有一版生效时回滚应回到草稿态：%d", got)
	}
	// 已经被回滚过的版本不再作为回滚目标：把它当成目标等于把撤销当成重做。
	rolled := ruleRecord(
		ruleVersion(1, RuleStateRolledBack, "d1"),
		ruleVersion(2, RuleStateActive, "d2"),
	)
	if got := rolled.RollbackTarget(2); got != 0 {
		t.Fatalf("回滚目标不能是被回滚过的版本：%d", got)
	}
}

// TestRuleRollbackRequiresReason 核对回滚必须有理由，且只能撤销当前生效版本。
func TestRuleRollbackRequiresReason(t *testing.T) {
	record := ruleRecord(ruleVersion(1, RuleStateActive, "d1"), ruleVersion(2, RuleStateDraft, "d2"))
	if err := record.AcceptRollback(1, "superagent", "理由"); err == nil {
		t.Fatal("Agent 不能回滚")
	}
	if err := record.AcceptRollback(1, "PA", "  "); err == nil {
		t.Fatal("没有理由的回滚应被拒")
	}
	if err := record.AcceptRollback(2, "PA", "理由"); err == nil {
		t.Fatal("只能回滚当前生效版本")
	}
	empty := ruleRecord()
	if err := empty.AcceptRollback(1, "PA", "理由"); err == nil {
		t.Fatal("没有生效版本时无可回滚")
	}
}

// TestRulePromptBlockRecordsVersions 核对 prompt 里带了规则版本与出处，
// 且没有生效规则时不注入空区。
func TestRulePromptBlockRecordsVersions(t *testing.T) {
	caliber := RuleVersionRecord{Version: 2, Category: RuleCategoryCaliber, Text: "计费口径以账单日为准",
		DispatchID: "dispatch-1", Digest: "d1", State: RuleStateActive}
	counter := RuleVersionRecord{Version: 1, Category: RuleCategoryCounterexample, Text: "上次直接改库导致回滚",
		DispatchID: "dispatch-2", Digest: "d2", State: RuleStateActive}
	block := RulePromptBlock("p1", []RuleRecord{
		{ID: "R-1", ProjectID: "p1", EffectiveVersion: 2, State: RuleStateActive, Versions: []RuleVersionRecord{caliber}},
		{ID: "R-2", ProjectID: "p1", EffectiveVersion: 1, State: RuleStateActive, Versions: []RuleVersionRecord{counter}},
		// 只有提案、没有生效版本的规则不进 prompt。
		{ID: "R-3", ProjectID: "p1", State: RuleStateDraft, Versions: []RuleVersionRecord{
			{Version: 1, Category: RuleCategoryOperation, Text: "草稿", DispatchID: "d3", Digest: "d3", State: RuleStateDraft},
		}},
	})
	for _, want := range []string{"口径", "反例", "v2", "v1", "dispatch-1", "dispatch-2", "R-1=v2", "R-2=v1", "不得自行写入"} {
		if !strings.Contains(block, want) {
			t.Fatalf("规则区缺少 %q：\n%s", want, block)
		}
	}
	if strings.Contains(block, "草稿") || strings.Contains(block, "R-3") {
		t.Fatalf("草稿不该进 prompt：\n%s", block)
	}
	// 四类的展示顺序固定：口径在反例之前。
	if strings.Index(block, "口径") > strings.Index(block, "反例") {
		t.Fatal("分类顺序应与经验卡一致")
	}
	if got := RulePromptBlock("p1", nil); got != "" {
		t.Fatalf("没有生效规则时不应注入规则区：%q", got)
	}
}

// TestRuleStampValid 核对印记自洽：摘要对得上、按标识有序。
func TestRuleStampValid(t *testing.T) {
	bindings := []RuleBinding{
		{ID: "R-2", Category: RuleCategoryOperation, Version: 1, DispatchID: "d2"},
		{ID: "R-1", Category: RuleCategoryCaliber, Version: 3, DispatchID: "d1"},
	}
	stamp := NewRuleStamp(bindings)
	if !stamp.Valid() {
		t.Fatal("合法印记应自洽")
	}
	if stamp.Rules[0].ID != "R-1" {
		t.Fatalf("印记应按标识排序：%+v", stamp.Rules)
	}
	if version, ok := stamp.VersionOf("R-1"); !ok || version != 3 {
		t.Fatalf("按标识取版本不符：%d %v", version, ok)
	}
	tampered := RuleStamp{Rules: stamp.Rules, Digest: "sha256:" + strings.Repeat("0", 64)}
	if tampered.Valid() {
		t.Fatal("摘要对不上的印记应无效")
	}
	if !(RuleStamp{}).Valid() {
		t.Fatal("空印记合法：没有规则就是没有印记")
	}
	if (RuleStamp{Rules: stamp.Rules}).Valid() {
		t.Fatal("非空印记缺摘要应无效")
	}
}

// TestRuleDigestStable 核对摘要只由内容决定：首尾空白不改变哪一版。
func TestRuleDigestStable(t *testing.T) {
	base := RuleRequest{ProjectID: "p1", ID: "R-1", Category: RuleCategoryCaliber,
		Text: "计费口径", DispatchID: "d1"}
	padded := base
	padded.Text = "  计费口径  "
	if base.Digest() != padded.Digest() {
		t.Fatal("首尾空白不应改变提案摘要")
	}
	changed := base
	changed.Text = "计费口径（新）"
	if base.Digest() == changed.Digest() {
		t.Fatal("正文不同应得到不同摘要")
	}
}
