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
	ad := "前端采用 Vue 3 + TypeScript，后端采用 Java Spring Boot 3.2 与达梦 DM8。"
	notice := DetectADStackNotice(ad, false)
	if notice == nil || !notice.Mismatch {
		t.Fatalf("未安装工具链时 Vue 3 + Java Spring Boot 应标记不匹配，实际 %+v", notice)
	}
	if !strings.Contains(notice.Message, "Java Spring Boot") || !strings.Contains(notice.Message, "Vue 3") {
		t.Fatalf("提示文案应明确指出 AD 声明技术栈：%s", notice.Message)
	}

	ready := DetectADStackNotice(ad, true)
	if ready == nil || ready.Mismatch {
		t.Fatalf("容器已安装 JDK 21 + Vue 3 工具链时应标记就绪（mismatch=false），实际 %+v", ready)
	}
	if !strings.Contains(ready.Message, "JDK 21") {
		t.Fatalf("就绪提示应说明已就绪 JDK 21 + Vue 3：%s", ready.Message)
	}

	// Go 单模块 AD：即便容器已就绪 Java+Vue 工具链，也不得误报为 Vue 3 + Java Spring Boot 3（#IL254H）。
	goNotice := DetectADStackNotice("后端采用 Go 1.24 单模块服务与 Dapr State Store。", true)
	if goNotice == nil || goNotice.Mismatch {
		t.Fatalf("Go AD 应标记就绪（mismatch=false），实际 %+v", goNotice)
	}
	if strings.Contains(goNotice.Message, "Spring Boot") || strings.Contains(goNotice.Message, "JDK 21") || strings.Contains(goNotice.Message, "Vue 3") {
		t.Fatalf("Go AD 就绪提示不得误报 Java+Vue3 工具链：%s", goNotice.Message)
	}
	if !strings.Contains(goNotice.Message, "Go") {
		t.Fatalf("Go AD 就绪提示应说明 Go 工具链就绪：%s", goNotice.Message)
	}

	// TypeScript AD：不得误报为 Java+Vue3。
	tsNotice := DetectADStackNotice("服务基于 Node.js 24 与 TypeScript 实现。", true)
	if tsNotice == nil || tsNotice.Mismatch {
		t.Fatalf("TypeScript AD 应标记就绪（mismatch=false），实际 %+v", tsNotice)
	}
	if strings.Contains(tsNotice.Message, "Spring Boot") || strings.Contains(tsNotice.Message, "JDK 21") {
		t.Fatalf("TypeScript AD 就绪提示不得误报 Java 工具链：%s", tsNotice.Message)
	}
	if !strings.Contains(tsNotice.Message, "TypeScript") {
		t.Fatalf("TypeScript AD 就绪提示应说明 TypeScript 工具链就绪：%s", tsNotice.Message)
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
	// 无独立 spec/clarify/plan 产出时严禁虚标 done，应如实标 skipped（#IL2326）。
	if gTag.Pipeline[1].Status != "skipped" || gTag.Pipeline[2].Status != "skipped" || gTag.Pipeline[3].Status != "skipped" {
		t.Fatalf("无独立 Spec 产出时 STEP 1~3 应标为 skipped 而非 done：%+v", gTag.Pipeline)
	}
	if gTag.Pipeline[4].Status != "done" || gTag.Pipeline[5].Status != "waiting" {
		t.Fatalf("待打 tag 阶段 STEP 4 应为 done、STEP 5 应为 waiting：%+v", gTag.Pipeline)
	}
}

func TestBuildItemGuidanceSpecStagesHonestStatus(t *testing.T) {
	// 1) 直通产出确定性基线 spec + 直通自动采纳澄清 + AI 方案 → STEP 1~3 全部诚实标为 done
	gFast := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-05", Title: "按立项部门筛选项目", Kind: "Story", Run: "waiting",
		HasWorkflow: true, WaitingForTag: true, Step: 5, StepsTotal: 6,
		Admit: AdmitResult{Pass: true},
		AISpecReady: true, AISpecModel: "",
		AIClarifyQuestions: []string{"筛选默认是否包含全部部门？"},
		AIClarifyAutoResolved: true,
		AIPlanReady: true, AIPlanModel: "deepseek-v4.1-flash",
		TestPass: 8, TestTotal: 8,
	})
	if gFast.Pipeline[1].Status != "done" || gFast.Pipeline[1].Summary != "spec.md 已生成（基线）" {
		t.Fatalf("基线 spec.md 落账后 STEP 1 状态异常：%+v", gFast.Pipeline[1])
	}
	if gFast.Pipeline[2].Status != "done" || gFast.Pipeline[2].Summary != "直通采纳推荐方案" {
		t.Fatalf("直通自动采纳澄清后 STEP 2 状态异常：%+v", gFast.Pipeline[2])
	}
	if gFast.Pipeline[3].Status != "done" || gFast.Pipeline[3].Summary != "AI 方案已生成" {
		t.Fatalf("AI plan.md 落账后 STEP 3 状态异常：%+v", gFast.Pipeline[3])
	}

	// 2) clarify_check（无阻塞核查）→ STEP 2 诚实标 done/口径核查无阻塞
	gChecked := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-06", Title: "空态展示", Kind: "Story", Run: "running",
		HasWorkflow: true, Step: 2, StepsTotal: 6,
		Admit: AdmitResult{Pass: true},
		AISpecReady: true, AISpecModel: "deepseek-v4.1-flash",
		AIClarifyChecked: true,
		AIPlanReady: true, AIPlanModel: "deepseek-v4.1-flash",
	})
	if gChecked.Pipeline[2].Status != "done" || gChecked.Pipeline[2].Summary != "口径核查无阻塞" {
		t.Fatalf("clarify_check 后 STEP 2 状态异常：%+v", gChecked.Pipeline[2])
	}

	// 3) 已打 tag 但历史未生成独立 Spec 的旧工作项 → STEP 1~3 为 skipped，STEP 4~5 为 done
	gLegacyTagged := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-02", Title: "历史已打 tag 项", Kind: "Story", Run: "tagged", Tag: "v1.0.0",
		HasWorkflow: true, Step: 5, StepsTotal: 6,
		Admit: AdmitResult{Pass: true}, TestPass: 14, TestTotal: 14,
	})
	for _, idx := range []int{1, 2, 3} {
		if gLegacyTagged.Pipeline[idx].Status != "skipped" {
			t.Fatalf("历史未生成 Spec 的已打 tag 项 STEP %d 不得标为 done，实际 %+v", idx, gLegacyTagged.Pipeline[idx])
		}
	}
	if gLegacyTagged.Pipeline[4].Status != "done" || gLegacyTagged.Pipeline[5].Status != "done" {
		t.Fatalf("已打 tag 项 STEP 4/5 应为 done：%+v", gLegacyTagged.Pipeline)
	}
}

func TestParseAIReviewVerdictNegationsAndExplicitConclusion(t *testing.T) {
	cases := []struct {
		name        string
		text        string
		wantVerdict string
	}{
		{
			name:        "empty text",
			text:        "   ",
			wantVerdict: "",
		},
		{
			name:        "pass with negation phrases",
			text:        "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）。当前无需修改，无阻断项，不存在阻塞与无严重不符。\n## 2. 核查\n全部实现。",
			wantVerdict: "pass",
		},
		{
			name:        "pass mentioning previous failure fixed",
			text:        "## 1. 评审结论\n结论：通过，此前曾未通过但现已修复所有问题，可进入 AT 验收。\n## 2. 详情\n测试全绿。",
			wantVerdict: "pass",
		},
		{
			name:        "pass without explicit prefix but negated blocker phrases",
			text:        "## 1. 评审结论\n核心功能已实现，不需要修改，未发现阻塞，不构成阻塞，没有需修改项，评审通过。\n",
			wantVerdict: "pass",
		},
		{
			name:        "explicit changes_requested",
			text:        "## 1. 评审结论\n结论：需修改。催办接口缺少 24 小时幂等校验。\n## 2. 详情\n请补充。",
			wantVerdict: "changes_requested",
		},
		{
			name:        "explicit fail",
			text:        "## 1. 评审结论\n结论：不通过，存在阻塞缺陷。\n",
			wantVerdict: "changes_requested",
		},
		{
			name:        "explicit needs_verification",
			text:        "## 1. 评审结论\n结论：判不了（摘录未覆盖 renderEmpty，需查证源码）。\n",
			wantVerdict: "needs_verification",
		},
		{
			name:        "prose without prefix needs_verification",
			text:        "## 1. 评审结论\n当前仅凭摘录证据不足，判不了是否完整实现，无阻断发现。\n",
			wantVerdict: "needs_verification",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := ParseAIReviewVerdict(tc.text)
			if got != tc.wantVerdict {
				t.Fatalf("ParseAIReviewVerdict(%q) = %q, want %q", tc.name, got, tc.wantVerdict)
			}
		})
	}
}

func TestParseAIReviewStructuredJSONAndFallback(t *testing.T) {
	// 1) HTML 注释块 <!-- i3-review-json ... --> 完整解析 blockers / needsVerification / suggestions
	withComment := `## 1. 评审结论
结论：需修改。web/app.js 缺少空库与筛选空态区分。

<!-- i3-review-json
{
  "verdict": "changes_requested",
  "summary": "web/app.js 缺少全库空态与筛选无结果区分",
  "blockers": [
    {
      "id": "B1",
      "file": "web/app.js",
      "symbol": "renderEmpty",
      "lines": "L410-L432",
      "evidence": "仅判断 items.length === 0，未区分 libraryTotal === 0",
      "requirement": "US-09 验收口径第2条",
      "fix": "按 libraryTotal === 0 与筛选结果为空分别渲染提示与重置按钮",
      "verify": "新增空态区分单测并验证 go test ./..."
    }
  ],
  "needsVerification": ["SIT 环境外部 OIDC 回调地址"],
  "suggestions": ["可将空态文案抽为常量"]
}
-->`
	st := ParseAIReviewStructured(withComment)
	if !st.HasStructured || st.Verdict != "changes_requested" || len(st.Blockers) != 1 ||
		st.Blockers[0].ID != "B1" || st.Blockers[0].File != "web/app.js" || st.Blockers[0].Symbol != "renderEmpty" ||
		len(st.NeedsVerification) != 1 || len(st.Suggestions) != 1 {
		t.Fatalf("HTML 注释结构化评审解析异常：%+v", st)
	}
	if v, sum := ParseAIReviewVerdict(withComment); v != "changes_requested" || !strings.Contains(sum, "全库空态") {
		t.Fatalf("ParseAIReviewVerdict 应优先返回结构化结论：v=%q sum=%q", v, sum)
	}

	// 2) 尾部 fenced ```json 块解析 + 缺 summary 时回填正文首行；结构化 pass 优先于正文中的历史描述。
	withFence := "## 1. 评审结论\n结论：通过，此前曾未通过但已修复。\n\n```json\n{\"verdict\":\"pass\",\"suggestions\":[\"可选优化日志级别\"]}\n```"
	stFence := ParseAIReviewStructured(withFence)
	if !stFence.HasStructured || stFence.Verdict != "pass" || !strings.Contains(stFence.Summary, "通过") || len(stFence.Suggestions) != 1 {
		t.Fatalf("fenced JSON 结构化评审解析异常：%+v", stFence)
	}

	// 3) 结构化 JSON 损坏时优雅回退到纯文本解析，不报错不崩溃。
	brokenJSON := "## 1. 评审结论\n结论：通过，无需修改，无阻断。\n\n<!-- i3-review-json {broken json -->"
	stFallback := ParseAIReviewStructured(brokenJSON)
	if stFallback.HasStructured || stFallback.Verdict != "pass" {
		t.Fatalf("损坏 JSON 块应优雅回退纯文本解析：%+v", stFallback)
	}
}
