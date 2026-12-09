package domain

import (
	"slices"
	"testing"
)

func TestExtractDataScopeSuggestions(t *testing.T) {
	title := "投资六表元数据建模与达梦 DM8 数据库迁移"
	accept := []string{
		"当系统初始化达梦 DM8 或 H2 时，则应幂等创建 FG-01/02/03/04/06/07 共 6 张业务表与 `invest_version_snapshot`，跳过 `fields.ts`。",
	}
	adText := "核心表包括 dm8.fg_01_invest 和 invest.fund_code，文档在 spec.md。"
	got := ExtractDataScopeSuggestions(title, accept, adText, "", []string{"dm8.fg_02_partner"})

	for _, want := range []string{"fg_01", "fg_02", "fg_07", "invest_version_snapshot", "dm8.fg_01_invest", "dm8.fg_02_partner"} {
		if !slices.Contains(got, want) {
			t.Fatalf("ExtractDataScopeSuggestions 缺少 %q，实际返回 %v", want, got)
		}
	}
	for _, bad := range []string{"fields.ts", "spec.md", "dm_8"} {
		if slices.Contains(got, bad) {
			t.Fatalf("ExtractDataScopeSuggestions 不应误提 %q，实际返回 %v", bad, got)
		}
	}
}

func TestBuildItemGuidancePendingAdmitAndWaitingForTag(t *testing.T) {
	adm := Admit(AdmitInput{
		ID: "US-01", Title: "投资六表建模", Kind: "Story",
		Accept: []string{"当初始化数据库时，则应幂等创建 FG-01/02 表"},
	})
	g := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-01", Title: "投资六表建模", Kind: "Story", Run: "idea",
		HasWorkflow: true, StepsTotal: 6,
		Accept: []string{"当初始化数据库时，则应幂等创建 FG-01/02 表"},
		Admit:  adm,
	})
	if g.PendingDecision == nil || g.PendingDecision.Kind != "admit" {
		t.Fatalf("缺少准入输入时应产出 admit 待办，实际为 %+v", g.PendingDecision)
	}
	if g.Pipeline[0].Status != "waiting" {
		t.Fatalf("准入阶段应为 waiting，实际为 %+v", g.Pipeline[0])
	}
	if g.Suggestions.AcceptBy != "BA 业务" || g.Suggestions.ComplyBy != "SA 系统" {
		t.Fatalf("默认责任人建议异常：%+v", g.Suggestions)
	}
	if !slices.Contains(g.Suggestions.Data, "fg_01") {
		t.Fatalf("应从验收口径识别 fg_01 建议，实际为 %v", g.Suggestions.Data)
	}

	gTag := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-01", Title: "投资六表建模", Kind: "Story", Run: "verified",
		HasWorkflow: true, WaitingForTag: true, StepsTotal: 6,
		Admit: AdmitResult{Pass: true}, TestPass: 12, TestTotal: 12,
		BuildDigest: "sha256:1234567890abcdef1234567890",
	})
	if gTag.PendingDecision == nil || gTag.PendingDecision.Kind != "tag" {
		t.Fatalf("待打 tag 时应产出 tag 决策待办，实际为 %+v", gTag.PendingDecision)
	}
	if gTag.Pipeline[5].Status != "waiting" || gTag.Pipeline[4].Status != "done" {
		t.Fatalf("待打 tag 阶段状态异常：%+v", gTag.Pipeline)
	}
}
