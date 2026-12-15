package bff

// 工作项统一五步（Gitee #IL2RJC）的接口层单测。
//
// 三个验收点都在这里落地：
//   1. 五步定义只有后端一处来源，GET /api/item-stages 原样吐给前端；
//   2. 单步重跑在前置不齐时回 4xx 并逐条点名缺什么，不是静默失败；
//   3. Verify 未过（AI 评审需修改 / 报告过期）时打 tag 必须被拒，且不落任何事实。
import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestListItemStagesExposesSingleDefinition(t *testing.T) {
	h := newHarness(t)
	resp, out := h.do(t, http.MethodGet, "/api/item-stages", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/item-stages = %d %v", resp.StatusCode, out)
	}
	raw, _ := out["stages"].([]any)
	if len(raw) != 5 {
		t.Fatalf("应返回五步定义，实际 %d：%v", len(raw), out)
	}
	wantKeys := []string{"prepare", "clarify", "plan", "build", "verify"}
	for i, item := range raw {
		st := item.(map[string]any)
		if st["key"] != wantKeys[i] {
			t.Fatalf("第 %d 步键应为 %q，实际 %v", i+1, wantKeys[i], st["key"])
		}
		if st["index"] != float64(i+1) {
			t.Fatalf("%v 的序号应为 %d，实际 %v", st["key"], i+1, st["index"])
		}
		if strings.TrimSpace(fmt.Sprint(st["label"])) == "" {
			t.Fatalf("%v 缺中文名：%v", st["key"], st)
		}
	}
}

var stageTestSteps = []store.Step{
	{K: "artifacts", N: "生成源码"}, {K: "converge", N: "收敛过期"}, {K: "commit", N: "原子提交"},
	{K: "test", N: "测试"}, {K: "review", N: "AI 代码评审"}, {K: "build", N: "构建产物"},
	{K: "tag", N: "打 tag 进池", Human: true},
}

// seedStoryOnHead 在 HEAD 提交上挂一条等着打 tag 的 Story，可选带一条 AI 评审结论。
func seedStoryOnHead(t *testing.T, h *harness, pbc, id string, reviewText string) {
	t.Helper()
	ctx := t.Context()
	if _, err := h.st.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: id, Title: "业主账单查询", Kind: "Story", PBC: pbc, Env: "test", Mode: "fast",
		Run: "waiting", St: "done", Version: "1.0.1", Steps: stageTestSteps,
		Accept: []string{"当业主进入账单页，则应看到本期应缴金额"},
	}); err != nil {
		t.Fatal(err)
	}
	if reviewText == "" {
		return
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
		ID: id, Kind: "ai", Action: "ai_review", Stage: "review",
		Model: "deepseek-v4.1-flash", Text: reviewText,
	}); err != nil {
		t.Fatal(err)
	}
}

// seedFreshStory 造一条还没启动的 Story：前四步都不处于锁定态，可以验「前置不齐就拒绝」。
func seedFreshStory(t *testing.T, h *harness, pbc, id string) {
	t.Helper()
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemCreated, "BA", store.Item{
		ID: id, Title: "业主账单查询", Kind: "Story", PBC: pbc, Env: "test", Mode: "fast",
		Run: "idea", St: "todo", Steps: stageTestSteps,
		Accept: []string{"当业主进入账单页，则应看到本期应缴金额"},
		Data:   []string{"fee.bill.amount"}, AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTagRejectedBeforeVerifyPasses(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	seedStoryOnHead(t, h, "fee", "US-01",
		"## 1. 评审结论\n结论：需修改。缺少幂等校验。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"缺少幂等校验\"} -->")

	before, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("Verify 未过时打 tag 应被拒（400），实际 %d %v", resp.StatusCode, out)
	}
	msg := fmt.Sprint(out["error"])
	if !strings.Contains(msg, "US-01") || !strings.Contains(msg, "需修改") {
		t.Fatalf("拒绝原因应点名工作项与结论，实际 %q", msg)
	}
	after, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("被拒的打 tag 不应落下任何事实：%d → %d", len(before), len(after))
	}
}

func TestTagRejectedWhenReviewStale(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	seedStoryOnHead(t, h, "fee", "US-02", "")
	ctx := t.Context()
	// 先落一轮通过评审，再落一次新的 run.started：评审报告因此过期。
	if _, err := h.st.Append(ctx, "fee", store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
		ID: "US-02", Kind: "ai", Action: "ai_review", Stage: "review",
		Model: "deepseek-v4.1-flash", Text: "## 1. 评审结论\n结论：通过。",
	}); err != nil {
		t.Fatal(err)
	}
	// 新一轮交付跑完回到 waiting：Version 重新绑定当前 HEAD，而评审报告早于这一轮，因此过期。
	if _, err := h.st.Append(ctx, "fee", store.FactItemRunStarted, "DA", map[string]any{"id": "US-02"}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		idx int
		key string
	}{{0, "artifacts"}, {1, "converge"}, {2, "commit"}, {3, "test"}} {
		if _, err := h.st.Append(ctx, "fee", store.FactItemStepDone, "i3-pipeline", map[string]any{
			"id": "US-02", "step": step.idx, "k": step.key, "at": "12-15 10:00",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(ctx, "fee", store.FactTestRun, "x-qa", map[string]any{
		"id": "US-02", "commit": "1.0.1", "pass": 1, "total": 1, "by": "x-qa",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "fee", store.FactItemWaiting, "i3-pipeline", map[string]any{"id": "US-02"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "fee", store.FactItemVerified, "i3-pipeline", map[string]any{"id": "US-02", "version": "1.0.1"}); err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("评审报告过期时打 tag 应被拒（400），实际 %d %v", resp.StatusCode, out)
	}
	if msg := fmt.Sprint(out["error"]); !strings.Contains(msg, "过期") {
		t.Fatalf("拒绝原因应说明评审报告过期，实际 %q", msg)
	}
}

func TestTagStillAllowedForHistoricalItemWithoutReview(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	// 历史项没有评审记录：那时链路不跑评审，不能因此永远打不了 tag。
	seedStoryOnHead(t, h, "fee", "US-03", "")
	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("无评审记录的历史项应可打 tag，实际 %d %v", resp.StatusCode, out)
	}
}

func TestRerunItemStageRejectsMissingPrerequisites(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	seedFreshStory(t, h, "fee", "US-01")

	// 键认不出来：400，并且不猜一个阶段去跑。
	resp, out := h.do(t, http.MethodPost, "/api/items/US-01/stages/generate/run?pbc=fee", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out["error"]), "认不出") {
		t.Fatalf("未知阶段键应回 400，实际 %d %v", resp.StatusCode, out)
	}
	// Plan 缺 spec.md：400，且原因点名 spec.md 与 Prepare。
	resp, out = h.do(t, http.MethodPost, "/api/items/US-01/stages/plan/run?pbc=fee", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺前置的 Plan 重跑应回 400，实际 %d %v", resp.StatusCode, out)
	}
	msg := fmt.Sprint(out["error"])
	if !strings.Contains(msg, "spec.md") || !strings.Contains(msg, "Plan") {
		t.Fatalf("拒绝原因应点名缺 spec.md 与阶段名，实际 %q", msg)
	}
	// Build 同样缺 spec，且历史键 implement 归一后走同一套判据。
	resp, out = h.do(t, http.MethodPost, "/api/items/US-01/stages/implement/run?pbc=fee", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out["error"]), "spec.md") {
		t.Fatalf("历史键 implement 应归到 Build 并按同一判据拒绝，实际 %d %v", resp.StatusCode, out)
	}
	// Verify 缺验收清单 / digest / 评审结论：逐条点名，不只说「不行」。
	resp, out = h.do(t, http.MethodPost, "/api/items/US-01/stages/verify/run?pbc=fee", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("Verify 前置不齐应回 400，实际 %d %v", resp.StatusCode, out)
	}
	msg = fmt.Sprint(out["error"])
	for _, want := range []string{"验收", "测试", "评审"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("Verify 拒绝原因应包含 %q，实际 %q", want, msg)
		}
	}
	if refs := statusRefusalFacts(t, h); refs {
		t.Fatal("被拒的重跑不应落下事实")
	}
}

// statusRefusalFacts 确认被拒的请求没有改写账本：拒绝只应留下错误响应。
func statusRefusalFacts(t *testing.T, h *harness) bool {
	t.Helper()
	facts, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Type != store.FactItemCreated {
			return true
		}
	}
	return false
}

func TestRerunItemStageRejectsTaggedItem(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	// 用绑定在 HEAD 上的 Story：打 tag 之后它会真正带上 tag，前四步因此锁定。
	seedStoryOnHead(t, h, "fee", "US-01", "")
	// 打 tag 之后前四步不可重跑：账本已经固化这一版交付。
	if _, err := h.st.Append(t.Context(), "fee", store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.1", "commit": "1.0.1", "by": "SA",
	}); err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/items/US-01/stages/plan/run?pbc=fee", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("已打 tag 的项重跑前四步应回 400，实际 %d %v", resp.StatusCode, out)
	}
	if msg := fmt.Sprint(out["error"]); !strings.Contains(msg, "不可重跑") {
		t.Fatalf("拒绝原因应说明前四步不可重跑，实际 %q", msg)
	}
}

func TestRerunItemStageClarifyRequiresAnswers(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	seedFreshStory(t, h, "fee", "US-01")
	// spec.md 提出了待澄清问题，但还没有落账回答：Clarify 重跑不能把「没人回答」当「已澄清」。
	if _, err := h.st.Append(t.Context(), "fee", store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
		ID: "US-01", Kind: "ai", Action: "ai_specify", Stage: "specify",
		Model: "deepseek-v4.1-flash", Text: "# spec\n## 待澄清\n- 阈值是否首版固定？",
		Questions: []string{"阈值是否首版固定？"},
	}); err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/items/US-01/stages/clarify/run?pbc=fee", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("待澄清未回答时 Clarify 重跑应回 400，实际 %d %v", resp.StatusCode, out)
	}
	if msg := fmt.Sprint(out["error"]); !strings.Contains(msg, "待澄清") {
		t.Fatalf("拒绝原因应点名待澄清问题，实际 %q", msg)
	}
}

func TestStateExposesItemStageKeysAndReviews(t *testing.T) {
	h := newHarness(t)
	seedTagCandidate(t, h, "fee")
	seedStoryOnHead(t, h, "fee", "US-01",
		"## 1. 评审结论\n结论：需修改。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"缺少幂等校验\"} -->")
	resp, out := h.do(t, http.MethodGet, "/api/state?pbc=fee", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state = %d %v", resp.StatusCode, out)
	}
	keys, _ := out["itemStageKeys"].([]any)
	if len(keys) != len(domain.ItemStages()) {
		t.Fatalf("state 应带五步键顺序，实际 %v", out["itemStageKeys"])
	}
	reviews, _ := out["itemReviews"].(map[string]any)
	got, _ := reviews["US-01"].(map[string]any)
	if got == nil || got["reviewVerdict"] != "changes_requested" || got["readyForTag"] != true {
		t.Fatalf("state 应带 HEAD 上工作项的评审结论（判不了不伪造），实际 %v", out["itemReviews"])
	}
}
