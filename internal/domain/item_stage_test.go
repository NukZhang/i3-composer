package domain

// 工作项统一五步（Gitee #IL2RJC）的领域单测。
//
// 这里盯的是三件容易回退的事：
//   1. 五步只有一处定义，顺序与中文名稳定；
//   2. 历史键（admit / specify / implement / review / tag）只归类不改写；
//   3. 缺前置或缺证据时如实点名，不把「判不了」放行成「通过」。
import (
	"strings"
	"testing"
)

func TestItemStagesSingleSourceOfFiveSteps(t *testing.T) {
	if got := len(ItemStages()); got != 5 {
		t.Fatalf("五步应只有 5 个阶段，实际 %d", got)
	}
	wantKeys := []string{"prepare", "clarify", "plan", "build", "verify"}
	if keys := ItemStageKeys(); strings.Join(keys, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("阶段顺序应为 %v，实际 %v", wantKeys, keys)
	}
	wantLabels := []string{"准备与规格", "业务澄清", "方案与任务", "实现与评审", "验收与打 tag"}
	for i, def := range ItemStages() {
		if def.Index != i+1 {
			t.Fatalf("%s 的序号应为 %d，实际 %d", def.Key, i+1, def.Index)
		}
		if def.Label != wantLabels[i] {
			t.Fatalf("%s 的中文名应为 %q，实际 %q", def.Key, wantLabels[i], def.Label)
		}
		if strings.TrimSpace(def.Name) == "" || strings.TrimSpace(def.Desc) == "" {
			t.Fatalf("%s 缺英文名或说明：%+v", def.Key, def)
		}
	}
	// 返回值是副本：调用方改它不应改到唯一来源。
	stages := ItemStages()
	stages[0].Label = "被改坏了"
	if ItemStages()[0].Label != "准备与规格" {
		t.Fatal("ItemStages 返回的应是副本，不能改到全局定义")
	}
}

func TestNormalizeItemStageKeyMapsLegacyAndRejectsUnknown(t *testing.T) {
	cases := map[string]string{
		"admit":         ItemStagePrepare,
		"specify":       ItemStagePrepare,
		"admit_and_run": ItemStagePrepare,
		"clarify":       ItemStageClarify,
		"plan":          ItemStagePlan,
		"implement":     ItemStageBuild,
		"review":        ItemStageBuild,
		"rework":        ItemStageBuild,
		"tag":           ItemStageVerify,
		"verify":        ItemStageVerify,
		" Implement ":   ItemStageBuild,
	}
	for raw, want := range cases {
		got, ok := NormalizeItemStageKey(raw)
		if !ok || got != want {
			t.Fatalf("历史键 %q 应归到 %q，实际 %q（ok=%v）", raw, want, got, ok)
		}
	}
	// 认不出来的键必须返回 false：拿默认阶段冒充会让「不知道」变成「已归位」。
	for _, raw := range []string{"", "   ", "nonsense", "step-9"} {
		if got, ok := NormalizeItemStageKey(raw); ok {
			t.Fatalf("未知键 %q 不应归到 %q", raw, got)
		}
	}
	if idx := ItemStageIndexOf("nonsense"); idx != -1 {
		t.Fatalf("未知键的序号应为 -1，实际 %d", idx)
	}
	if idx := ItemStageIndexOf("tag"); idx != 5 {
		t.Fatalf("历史键 tag 的序号应为 5（Verify），实际 %d", idx)
	}
}

func TestItemStageOfNoteActionKeepsHistoryReadable(t *testing.T) {
	cases := map[string]string{
		"ai_specify":            ItemStagePrepare,
		"admit_and_run":         ItemStagePrepare,
		"clarify_answer":        ItemStageClarify,
		"clarify_auto_resolved": ItemStageClarify,
		"ai_plan":               ItemStagePlan,
		"ai_review":             ItemStageBuild,
		"review_rework":         ItemStageBuild,
		"run_started":           ItemStageBuild,
		"note":                  "", // 普通协作记录不属于任何一步
	}
	for action, want := range cases {
		got, ok := ItemStageOfNoteAction(action)
		if want == "" {
			if ok {
				t.Fatalf("动作 %q 不应归到任何一步，实际归到 %q", action, got)
			}
			continue
		}
		if !ok || got != want {
			t.Fatalf("动作 %q 应归到 %q，实际 %q（ok=%v）", action, want, got, ok)
		}
	}
}

func TestItemStageOfDeliveryStepGroupsMachineChain(t *testing.T) {
	for _, key := range []string{"artifacts", "converge", "commit", "test", "review", "build"} {
		if got, ok := ItemStageOfDeliveryStep(key); !ok || got != ItemStageBuild {
			t.Fatalf("机器链路 %q 应归到 Build，实际 %q（ok=%v）", key, got, ok)
		}
	}
	if got, ok := ItemStageOfDeliveryStep("tag"); !ok || got != ItemStageVerify {
		t.Fatalf("机器链路 tag 应归到 Verify，实际 %q（ok=%v）", got, ok)
	}
	if _, ok := ItemStageOfDeliveryStep("unknown-step"); ok {
		t.Fatal("未知机器链路步骤不应被归到任何一步")
	}
}

func TestItemStageBlockNamesMissingPrerequisites(t *testing.T) {
	ready := ItemStagePrereqInput{
		Stage: ItemStagePrepare, HasWorkflow: true,
		HasSpec: true, ClarifyAnswered: true, HasPlan: true,
		TestTotal: 3, TestPass: 3, BuildDigest: "sha256:ok",
		ChecksTotal: 2, ChecksPass: 2, CheckCommit: "1.0.1", HeadCommit: "1.0.1",
		ReviewVerdict: "pass",
	}
	if _, missing := ItemStageBlock(ready); len(missing) != 0 {
		t.Fatalf("前置齐全时不应报缺口，实际 %v", missing)
	}

	// Prepare 是链路起点：没有上游前置，只要求这是代码执行类工作项且未被锁定。
	if _, missing := ItemStageBlock(ItemStagePrereqInput{Stage: ItemStagePrepare, HasWorkflow: true}); len(missing) != 0 {
		t.Fatalf("Prepare 不应有上游前置，实际 %v", missing)
	}
	if _, missing := ItemStageBlock(ItemStagePrereqInput{Stage: ItemStagePrepare, HasWorkflow: false}); len(missing) == 0 {
		t.Fatal("非代码执行工作项跑五步应被拒绝并说明原因")
	}

	// 缺 spec 时 Clarify 与 Plan 都要点名「先完成 Prepare/Specify」。
	for _, stage := range []string{ItemStageClarify, ItemStagePlan, ItemStageBuild} {
		_, missing := ItemStageBlock(ItemStagePrereqInput{Stage: stage, HasWorkflow: true})
		joined := strings.Join(missing, "；")
		if !strings.Contains(joined, "spec.md") {
			t.Fatalf("%s 缺 spec 时应点名 spec.md，实际 %v", stage, missing)
		}
	}
	// 澄清问题没有落账回答时，Plan 与 Build 都要拦住并点名。
	for _, stage := range []string{ItemStagePlan, ItemStageBuild} {
		_, missing := ItemStageBlock(ItemStagePrereqInput{
			Stage: stage, HasWorkflow: true, HasSpec: true, HasClarifyQuestions: true,
		})
		if !strings.Contains(strings.Join(missing, "；"), "Clarify") {
			t.Fatalf("%s 有待澄清未回答时应点名 Clarify，实际 %v", stage, missing)
		}
	}
	// Build 复审要求真实测试证据全绿：没有证据或不全过都不能重跑。
	_, missing := ItemStageBlock(ItemStagePrereqInput{
		Stage: ItemStageBuild, HasWorkflow: true, HasSpec: true, HasPlan: true, TestTotal: 0,
	})
	if !strings.Contains(strings.Join(missing, "；"), "测试证据") {
		t.Fatalf("Build 没有测试证据时应拦住，实际 %v", missing)
	}
	_, missing = ItemStageBlock(ItemStagePrereqInput{
		Stage: ItemStageBuild, HasWorkflow: true, HasSpec: true, HasPlan: true, TestTotal: 4, TestPass: 3,
	})
	if !strings.Contains(strings.Join(missing, "；"), "3/4") {
		t.Fatalf("Build 测试未全过时应点名实际条数，实际 %v", missing)
	}
	// Plan 过期要单独点名，让人知道该先重出方案。
	_, missing = ItemStageBlock(ItemStagePrereqInput{
		Stage: ItemStageBuild, HasWorkflow: true, HasSpec: true, HasPlan: true, PlanStale: true,
		TestTotal: 1, TestPass: 1,
	})
	if !strings.Contains(strings.Join(missing, "；"), "过期") {
		t.Fatalf("Plan 过期时应点名，实际 %v", missing)
	}
	// 已打 tag / 只读：前四步不可重跑。
	_, missing = ItemStageBlock(ItemStagePrereqInput{
		Stage: ItemStagePrepare, HasWorkflow: true, Tag: "v1.0.1",
	})
	if !strings.Contains(strings.Join(missing, "；"), "不可重跑") {
		t.Fatalf("已打 tag 的项重跑前四步应被拒绝，实际 %v", missing)
	}
}

func TestItemVerifyMissingRequiresEvidence(t *testing.T) {
	ok := ItemStagePrereqInput{
		ChecksTotal: 2, ChecksPass: 2, CheckCommit: "1.0.1", HeadCommit: "1.0.1",
		TestTotal: 3, TestPass: 3, BuildDigest: "sha256:ok", ReviewVerdict: "pass",
	}
	if missing := ItemVerifyMissing(ok); len(missing) != 0 {
		t.Fatalf("证据齐全时 Verify 不应报缺口，实际 %v", missing)
	}

	cases := []struct {
		name  string
		in    ItemStagePrereqInput
		wants string
	}{
		{"没有验收清单", ItemStagePrereqInput{TestTotal: 1, TestPass: 1, BuildDigest: "d", ReviewVerdict: "pass"}, "验收清单"},
		{"验收未全过", ItemStagePrereqInput{ChecksTotal: 3, ChecksPass: 2, TestTotal: 1, TestPass: 1, BuildDigest: "d", ReviewVerdict: "pass"}, "还差 1 条"},
		{"清单出自旧提交", ItemStagePrereqInput{ChecksTotal: 1, ChecksPass: 1, CheckCommit: "1.0.0", HeadCommit: "1.0.1", TestTotal: 1, TestPass: 1, BuildDigest: "d", ReviewVerdict: "pass"}, "不是 HEAD"},
		{"没有测试证据", ItemStagePrereqInput{ChecksTotal: 1, ChecksPass: 1, CheckCommit: "1.0.1", HeadCommit: "1.0.1", BuildDigest: "d", ReviewVerdict: "pass"}, "测试证据"},
		{"没有 digest", ItemStagePrereqInput{ChecksTotal: 1, ChecksPass: 1, CheckCommit: "1.0.1", HeadCommit: "1.0.1", TestTotal: 1, TestPass: 1, ReviewVerdict: "pass"}, "digest"},
		{"评审过期", ItemStagePrereqInput{ChecksTotal: 1, ChecksPass: 1, CheckCommit: "1.0.1", HeadCommit: "1.0.1", TestTotal: 1, TestPass: 1, BuildDigest: "d", ReviewStale: true}, "过期"},
		{"评审需修改", ItemStagePrereqInput{ChecksTotal: 1, ChecksPass: 1, CheckCommit: "1.0.1", HeadCommit: "1.0.1", TestTotal: 1, TestPass: 1, BuildDigest: "d", ReviewVerdict: "changes_requested"}, "需修改"},
		{"评审判不了", ItemStagePrereqInput{ChecksTotal: 1, ChecksPass: 1, CheckCommit: "1.0.1", HeadCommit: "1.0.1", TestTotal: 1, TestPass: 1, BuildDigest: "d", ReviewVerdict: "unknown"}, "判不了"},
	}
	for _, c := range cases {
		missing := ItemVerifyMissing(c.in)
		if !strings.Contains(strings.Join(missing, "；"), c.wants) {
			t.Fatalf("%s：缺口应包含 %q，实际 %v", c.name, c.wants, missing)
		}
	}
}

func TestVerifyReviewBlockOnlyBlocksExplicitFailures(t *testing.T) {
	if block := VerifyReviewBlock(nil); block != "" {
		t.Fatalf("没有工作项时不应拦阻，实际 %q", block)
	}
	// 没有评审记录的历史项不拦：那时链路根本不跑评审。
	if block := VerifyReviewBlock([]VerifyReviewItem{{ID: "US-01", ReadyForTag: true}}); block != "" {
		t.Fatalf("无评审记录的历史项不应拦阻，实际 %q", block)
	}
	// 不等着打 tag 的项不拦。
	if block := VerifyReviewBlock([]VerifyReviewItem{{ID: "US-02", ReviewVerdict: "changes_requested"}}); block != "" {
		t.Fatalf("未进入打 tag 的项不应拦阻，实际 %q", block)
	}
	if block := VerifyReviewBlock([]VerifyReviewItem{{ID: "US-03", ReadyForTag: true, ReviewVerdict: "changes_requested"}}); !strings.Contains(block, "US-03") || !strings.Contains(block, "需修改") {
		t.Fatalf("需修改的结论应拦阻并点名工作项，实际 %q", block)
	}
	if block := VerifyReviewBlock([]VerifyReviewItem{{ID: "US-04", ReadyForTag: true, ReviewStale: true}}); !strings.Contains(block, "US-04") || !strings.Contains(block, "过期") {
		t.Fatalf("过期的评审报告应拦阻并点名工作项，实际 %q", block)
	}
	// 判不了不拦：那种情况由验收清单与人工验收把关，不在这一层假装通过。
	if block := VerifyReviewBlock([]VerifyReviewItem{{ID: "US-05", ReadyForTag: true, ReviewVerdict: "unknown"}}); block != "" {
		t.Fatalf("评审结论判不了不应在这一层拦阻，实际 %q", block)
	}
}
