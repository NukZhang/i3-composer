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

	// 前端 Vue 3 + 后端 Go：不得误判为 Java。
	vueGoNotice := DetectADStackNotice("前端 Vue 3，后端 Go。", true)
	if vueGoNotice == nil || vueGoNotice.Mismatch || !strings.Contains(vueGoNotice.Message, "Go") || strings.Contains(vueGoNotice.Message, "Spring Boot") {
		t.Fatalf("前端 Vue 3 + 后端 Go 应识别为 Go 就绪，实际 %+v", vueGoNotice)
	}

	// 未指定语言：默认提示企业标准 Java V5（绝不出现过时的“默认产出 Go 脚手架”文案）。
	defNotice := DetectADStackNotice("# AD\n普通业务台账服务。", true)
	if defNotice == nil || defNotice.Mismatch || !strings.Contains(defNotice.Message, "默认采用企业标准 Java 21") || strings.Contains(defNotice.Message, "默认产出 Go") {
		t.Fatalf("未指定语言时应默认提示企业标准 Java V5，实际 %+v", defNotice)
	}

	// Python 显式声明：诚实标 Mismatch 且说明尚未内置 Python 编译链。
	pyNotice := DetectADStackNotice("后端采用 Python FastAPI 实现。", true)
	if pyNotice == nil || !pyNotice.Mismatch || !strings.Contains(pyNotice.Message, "Python") {
		t.Fatalf("Python AD 应标记不匹配，实际 %+v", pyNotice)
	}

	// 存量 Go 工程（含 go.mod）即使 AD 未写语言也应保持 Go 提示。
	existingGoNotice := DetectUnitStackNotice(StackResolveInput{
		ADText:        "# AD\n通用业务单据。",
		ExistingFiles: map[string]string{"go.mod": "module demo\n", "main.go": "package main\nfunc main(){ http.HandleFunc(\"/x\", nil) }\n"},
	}, true)
	if existingGoNotice == nil || existingGoNotice.Mismatch || !strings.Contains(existingGoNotice.Message, "go.mod") {
		t.Fatalf("存量 go.mod 工程应保持 Go 提示，实际 %+v", existingGoNotice)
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
	if gClarify.Pipeline[0].Status != "done" || gClarify.Pipeline[1].Status != "waiting" {
		t.Fatalf("AI Prepare/Clarify 轨道状态异常：%+v", gClarify.Pipeline)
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
	// 五步口径下 Prepare 由准入与规格合成：准入已满足、spec.md 沿用单元基线，
	// 所以 Prepare 是 done 但必须把「未独立生成」写进 Unknown，不能只给一个绿勾。
	if gTag.Pipeline[0].Status != "done" || len(gTag.Pipeline[0].Unknown) == 0 {
		t.Fatalf("沿用单元基线时 Prepare 应如实标 unknown：%+v", gTag.Pipeline[0])
	}
	if gTag.Pipeline[1].Status != "skipped" || gTag.Pipeline[2].Status != "skipped" {
		t.Fatalf("无独立 Spec 产出时 Clarify / Plan 应标为 skipped 而非 done：%+v", gTag.Pipeline)
	}
	if gTag.Pipeline[3].Status != "done" || gTag.Pipeline[4].Status != "waiting" {
		t.Fatalf("待打 tag 阶段 Build 应为 done、Verify 应为 waiting：%+v", gTag.Pipeline)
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
	if gFast.Pipeline[0].Status != "done" || !strings.Contains(gFast.Pipeline[0].Summary, "spec.md 已生成（基线）") {
		t.Fatalf("基线 spec.md 落账后 Prepare 状态异常：%+v", gFast.Pipeline[0])
	}
	if gFast.Pipeline[1].Status != "done" || gFast.Pipeline[1].Summary != "直通采纳推荐方案" {
		t.Fatalf("直通自动采纳澄清后 Clarify 状态异常：%+v", gFast.Pipeline[1])
	}
	if gFast.Pipeline[2].Status != "done" || gFast.Pipeline[2].Summary != "AI 方案已生成" {
		t.Fatalf("AI plan.md 落账后 Plan 状态异常：%+v", gFast.Pipeline[2])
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
	if gChecked.Pipeline[1].Status != "done" || gChecked.Pipeline[1].Summary != "口径核查无阻塞" {
		t.Fatalf("clarify_check 后 Clarify 状态异常：%+v", gChecked.Pipeline[1])
	}

	// 3) 已打 tag 但历史未生成独立 Spec 的旧工作项 → STEP 1~3 为 skipped，STEP 4~5 为 done
	gLegacyTagged := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-02", Title: "历史已打 tag 项", Kind: "Story", Run: "tagged", Tag: "v1.0.0",
		HasWorkflow: true, Step: 5, StepsTotal: 6,
		Admit: AdmitResult{Pass: true}, TestPass: 14, TestTotal: 14,
	})
	for _, idx := range []int{1, 2} {
		if gLegacyTagged.Pipeline[idx].Status != "skipped" {
			t.Fatalf("历史未生成 Spec 的已打 tag 项第 %d 步不得标为 done，实际 %+v", idx+1, gLegacyTagged.Pipeline[idx])
		}
	}
	// Prepare 合成后仍是 done（准入与规格两半都「有结论」），但必须带 unknown
	// 说明 spec.md 是沿用的，不是独立生成的。
	if gLegacyTagged.Pipeline[0].Status != "done" || len(gLegacyTagged.Pipeline[0].Unknown) == 0 {
		t.Fatalf("历史项 Prepare 应 done 且标 unknown：%+v", gLegacyTagged.Pipeline[0])
	}
	if gLegacyTagged.Pipeline[3].Status != "done" || gLegacyTagged.Pipeline[4].Status != "done" {
		t.Fatalf("已打 tag 项 Build / Verify 应为 done：%+v", gLegacyTagged.Pipeline)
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

func TestBuildItemGuidanceReclarifyStalePlanAndAdmitChecks(t *testing.T) {
	admitRes := Admit(AdmitInput{
		ID:       "US-30",
		Title:    "账单核销",
		Kind:     "Story",
		Accept:   []string{"当用户提交核销请求，则应生成唯一幂等流水"},
		Data:     []string{"fee.bill.amount"},
		AcceptBy: "BA 业务",
		ComplyBy: "SA 系统",
	})

	// 1) 最新 clarify_answer seq 晚于最新 ai_plan seq -> 触发 ai_plan_stale 且 STEP 3 标为 waiting
	gStaleSeq := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-30", Title: "账单核销", Kind: "Story", Run: "idea",
		HasWorkflow: true, StepsTotal: 7, Admit: admitRes,
		ModelConfigured: true, ModelName: "deepseek-v4.1-flash",
		AISpecReady: true, AIClarifyAnswered: true, AIPlanReady: true, AIPlanModel: "deepseek-v4.1-flash",
		LatestClarifySeq: 28, LatestPlanSeq: 24,
	})
	if !gStaleSeq.AIPlanStale {
		t.Fatalf("重澄清 seq 晚于 plan seq 时 AIPlanStale 应为 true")
	}
	if gStaleSeq.PendingDecision == nil || gStaleSeq.PendingDecision.Kind != "ai_plan_stale" {
		t.Fatalf("重澄清后旧 Plan 应触发 ai_plan_stale 待办，实际 %+v", gStaleSeq.PendingDecision)
	}
	if !strings.Contains(gStaleSeq.PendingDecision.Title, "最新澄清已更新，建议重新生成 plan.md") {
		t.Fatalf("ai_plan_stale 标题不符：%q", gStaleSeq.PendingDecision.Title)
	}
	if len(gStaleSeq.PendingDecision.Actions) == 0 || gStaleSeq.PendingDecision.Actions[0].Key != "ai_plan" || !gStaleSeq.PendingDecision.Actions[0].Primary {
		t.Fatalf("ai_plan_stale 主按钮应为 ai_plan，实际 %+v", gStaleSeq.PendingDecision.Actions)
	}
	if gStaleSeq.Pipeline[2].Status != "waiting" {
		t.Fatalf("重澄清后旧 Plan 过期时 Plan（第 3 步）状态应为 waiting，实际 %+v", gStaleSeq.Pipeline[2])
	}
	// AdmitChecks 如实透传后端真实 verdict（data 为 unknown，不伪造 pass）
	var dataCheck *AdmitCheck
	for i := range gStaleSeq.AdmitChecks {
		if gStaleSeq.AdmitChecks[i].Key == "data" {
			dataCheck = &gStaleSeq.AdmitChecks[i]
			break
		}
	}
	if dataCheck == nil || dataCheck.Verdict != AdmitUnknown {
		t.Fatalf("guidance.AdmitChecks 应透传 data=unknown，实际 %+v", gStaleSeq.AdmitChecks)
	}

	// 2) 时间戳比较兜底（seq 为 0 时按 LatestClarifyAt > LatestPlanAt 判断）
	gStaleAt := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-31", Title: "时间戳过期", Kind: "Story", Run: "idea",
		HasWorkflow: true, StepsTotal: 7, Admit: admitRes,
		AISpecReady: true, AIClarifyAnswered: true, AIPlanReady: true,
		LatestClarifyAt: "2026-12-12T10:05:00Z", LatestPlanAt: "2026-12-12T10:01:00Z",
	})
	if !gStaleAt.AIPlanStale || gStaleAt.PendingDecision == nil || gStaleAt.PendingDecision.Kind != "ai_plan_stale" {
		t.Fatalf("时间戳晚于旧 Plan 时应触发 ai_plan_stale，实际 stale=%v pd=%+v", gStaleAt.AIPlanStale, gStaleAt.PendingDecision)
	}

	// 3) 重新生成 plan 后（LatestPlanSeq >= LatestClarifySeq）不再过期
	gFresh := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-32", Title: "已刷新方案", Kind: "Story", Run: "idea",
		HasWorkflow: true, StepsTotal: 7, Admit: admitRes,
		AISpecReady: true, AIClarifyAnswered: true, AIPlanReady: true, AIPlanModel: "deepseek-v4.1-flash",
		LatestClarifySeq: 28, LatestPlanSeq: 30,
	})
	if gFresh.AIPlanStale || (gFresh.PendingDecision != nil && gFresh.PendingDecision.Kind == "ai_plan_stale") {
		t.Fatalf("重新生成方案后不应再标记 ai_plan_stale，实际 stale=%v pd=%+v", gFresh.AIPlanStale, gFresh.PendingDecision)
	}
	if gFresh.Pipeline[2].Status != "done" {
		t.Fatalf("方案刷新后 Plan（第 3 步）应为 done，实际 %+v", gFresh.Pipeline[2])
	}

	// 4) 锁定态（waitingForTag）不触发 ai_plan_stale；评审整改阻塞优先于 ai_plan_stale
	gLocked := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-33", Title: "已锁定待打 tag", Kind: "Story", Run: "waiting", WaitingForTag: true,
		HasWorkflow: true, StepsTotal: 7, Admit: admitRes,
		AISpecReady: true, AIClarifyAnswered: true, AIPlanReady: true,
		LatestClarifySeq: 28, LatestPlanSeq: 24,
	})
	if gLocked.AIPlanStale || gLocked.PendingDecision == nil || gLocked.PendingDecision.Kind != "tag" {
		t.Fatalf("waitingForTag 锁定态不应触发 ai_plan_stale，实际 stale=%v pd=%+v", gLocked.AIPlanStale, gLocked.PendingDecision)
	}

	gReworkBlocked := BuildItemGuidance(ItemGuidanceInput{
		ID: "US-34", Title: "评审阻塞优先", Kind: "Story", Run: "blocked",
		HasWorkflow: true, StepsTotal: 7, Admit: admitRes,
		AISpecReady: true, AIClarifyAnswered: true, AIPlanReady: true,
		LatestClarifySeq: 28, LatestPlanSeq: 24,
		ReviewVerdict: "changes_requested",
	})
	if gReworkBlocked.PendingDecision == nil || gReworkBlocked.PendingDecision.Kind != "rework_pending" {
		t.Fatalf("评审拦截阻塞态应优先于 ai_plan_stale 展示 rework_pending，实际 %+v", gReworkBlocked.PendingDecision)
	}
}
