package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestExtractDataScopeSuggestions(t *testing.T) {
	title := "投资六表元数据建模与达梦 DM8 数据库迁移"
	accept := []string{
		"当系统初始化达梦 DM8 或 H2 时，则应幂等创建 FG-01/02/03/04/06/07 共 6 张业务表与 `invest_version_snapshot`，跳过 `fields.ts` 和 staging.env。",
	}
	adText := "核心表包括 dm8.fg_01_invest 和 invest.fund_code，文档在 spec.md，哈希用 SHA-256。"
	got := ExtractDataScopeSuggestions(title, accept, adText, "", []string{"dm8.fg_02_partner"})

	for _, want := range []string{"fg_01", "fg_02", "fg_07", "invest_version_snapshot", "dm8.fg_01_invest", "dm8.fg_02_partner"} {
		if !slices.Contains(got, want) {
			t.Fatalf("ExtractDataScopeSuggestions 缺少 %q，实际返回 %v", want, got)
		}
	}
	for _, bad := range []string{"fields.ts", "spec.md", "dm_8", "staging.env", "sha_256"} {
		if slices.Contains(got, bad) {
			t.Fatalf("ExtractDataScopeSuggestions 不应误提 %q，实际返回 %v", bad, got)
		}
	}
}

func TestDetectADStackNotice(t *testing.T) {
	notice := DetectADStackNotice("前端采用 Vue 3 + TypeScript，后端采用 Java Spring Boot 3.2 与达梦 DM8。")
	if notice == nil || !notice.Mismatch {
		t.Fatalf("Vue 3 + Java Spring Boot 应标记执行器栈不匹配，实际 %+v", notice)
	}
	if !strings.Contains(notice.Message, "Java Spring Boot") || !strings.Contains(notice.Message, "Vue 3") {
		t.Fatalf("提示文案应明确指出 AD 声明技术栈：%s", notice.Message)
	}
}

func TestBuildItemGuidanceAIClarifyAndWaitingForTag(t *testing.T) {
	gClarify := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-02", Title: "填报端表单", Kind: "Story", Run: "idea",
		HasWorkflow: true, StepsTotal: 6, Admit: AdmitResult{Pass: true},
		ModelConfigured: true, ModelName: "deepseek-v4.1-flash",
		AISpecReady:        true,
		AIClarifyQuestions: []string{"动态合伙人比例之和是否允许小于 100%？", "FG-07 高亮阈值是否可配置？"},
	})
	if gClarify.PendingDecision == nil || gClarify.PendingDecision.Kind != "ai_clarify" {
		t.Fatalf("AI 提出澄清问题后应产出 ai_clarify 待办，实际 %+v", gClarify.PendingDecision)
	}
	if gClarify.Pipeline[1].Status != "done" || gClarify.Pipeline[2].Status != "waiting" {
		t.Fatalf("AI Specify/Clarify 轨道状态异常：%+v", gClarify.Pipeline)
	}

	gTag := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-01", Title: "投资六表建模", Kind: "Story", Run: "waiting",
		HasWorkflow: true, WaitingForTag: true, Step: 5, StepsTotal: 6,
		Admit: AdmitResult{Pass: true}, TestPass: 4, TestTotal: 4, TestScope: "scaffold",
		BuildDigest: "sha256:1234567890abcdef1234567890",
	})
	if gTag.PendingDecision == nil || gTag.PendingDecision.Kind != "tag" {
		t.Fatalf("run=waiting 且待打 tag 时应产出 tag 决策待办，实际为 %+v", gTag.PendingDecision)
	}
	if gTag.Pipeline[1].Status != "done" || gTag.Pipeline[4].Status != "done" || gTag.Pipeline[5].Status != "waiting" {
		t.Fatalf("待打 tag 阶段轨道应同步点亮前 5 步并停在第 6 步：%+v", gTag.Pipeline)
	}
}
