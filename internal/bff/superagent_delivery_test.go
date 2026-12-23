package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// Super Agent 第二条交付路径（Gitee #IL2RJD）的单测：
//   - generate_backlog：输入不齐时不发起、不落事实；就绪且快照新鲜才发起并回 generationId；
//   - confirm_backlog_generation：reject 缺 note 被拒；pass 真实落账；
//   - answer_backlog_conflict：答复后阻塞项归零、草稿状态由后端投影推进；
//   - 阶段字段：有阶段时给出阶段键，无证据时是 unknown 而不是某个默认阶段；
//   - verify 阻断：评审 changes_requested 时带出阻断项；
//   - 越权：没有 ActPbc 时四个新工具都被拒，且账本没有新事实。

// deliveryFixture 是能跑通 Backlog 三个写工具的夹具：单元与项目登记齐全、StartBacklog 打桩。
func deliveryFixture(t *testing.T) (*Server, http.Handler, *fakeDapr) {
	t.Helper()
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	s.StartBacklog = func(context.Context, string, wf.BacklogGenerationInput) error { return nil }
	return s, handler, fake
}

// lockReadyInputs 备齐五类输入并锁好快照，返回锁定后的快照。
func lockReadyInputs(t *testing.T, s *Server, handler http.Handler) store.BacklogSnapshot {
	t.Helper()
	backlogReadyDrafts(t, s.Log)
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	locked := backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA,
		map[string]string{"token": preflight.Token}, http.StatusCreated)
	var snapshot store.BacklogSnapshot
	if err := json.Unmarshal(locked.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func countFacts(t *testing.T, s *Server, ledger, typ string) int {
	t.Helper()
	var n int
	for _, fact := range mustFacts(t, s, ledger) {
		if fact.Type == typ {
			n++
		}
	}
	return n
}

func TestSuperAgentGenerateBacklogRefusesWhenInputsNotReady(t *testing.T) {
	s, _, _ := deliveryFixture(t)

	before := countFacts(t, s, "fee", store.FactBacklogGenerationRequested)
	_, err := s.toolGenerateBacklog(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"}, `{"unitId":"fee"}`)
	if err == nil {
		t.Fatal("输入不齐时应如实拒绝，而不是发起生成")
	}
	// 缺口由后端给出：缺哪一类输入要原样带回，不是一句「请先补齐输入」。
	for _, want := range []string{"missing", "brd"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("拒绝原因应原样带回后端缺口（含 %q），实际 %q", want, err.Error())
		}
	}
	if after := countFacts(t, s, "fee", store.FactBacklogGenerationRequested); after != before {
		t.Fatalf("输入不齐时不得落生成预约事实：%d -> %d", before, after)
	}
}

func TestSuperAgentGenerateBacklogRefusesWithoutLockedSnapshot(t *testing.T) {
	s, _, _ := deliveryFixture(t)
	backlogReadyDrafts(t, s.Log)

	before := countFacts(t, s, "fee", store.FactBacklogGenerationRequested)
	_, err := s.toolGenerateBacklog(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"}, `{"unitId":"fee"}`)
	if err == nil || !strings.Contains(err.Error(), "尚未锁定") {
		t.Fatalf("输入就绪但没有锁定快照时应如实说明「尚未锁定」，实际 %v", err)
	}
	if after := countFacts(t, s, "fee", store.FactBacklogGenerationRequested); after != before {
		t.Fatalf("没有锁定快照时不得发起生成：%d -> %d", before, after)
	}
	// 工具不替人锁快照：账本里不应多出 backlog.inputs.locked。
	if locked := countFacts(t, s, "fee", store.FactBacklogInputsLocked); locked != 0 {
		t.Fatalf("锁定快照是人的确认动作，工具不得代锁：%d 条锁定事实", locked)
	}
}

func TestSuperAgentGenerateBacklogStartsWithCurrentSnapshot(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	snapshot := lockReadyInputs(t, s, handler)

	out, err := s.toolGenerateBacklog(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"}, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatalf("输入就绪且快照新鲜时应发起生成：%v", err)
	}
	payload := out.Payload.(map[string]any)
	generationID, _ := payload["generationId"].(string)
	if generationID == "" || payload["snapshotSeq"] != snapshot.Seq {
		t.Fatalf("回执缺少 generationId 或快照序号：%+v", payload)
	}
	if out.NavTarget == nil || out.NavTarget.View != "build" || out.NavTarget.UnitID != "fee" {
		t.Fatalf("Backlog 工具应把用户领到 Backlog 页：%+v", out.NavTarget)
	}
	if !strings.Contains(out.Summary, generationID) {
		t.Fatalf("摘要应写明这次生成记录：%q", out.Summary)
	}
	if payload["async"] != true || payload["inProgress"] != true || payload["nextAction"] != "get_backlog_generation" {
		t.Fatalf("generate_backlog 回执应明确异步状态与后续查询工具：%+v", payload)
	}
	if payload["retryAfterMs"] != backlogGenerationRetryAfterMs {
		t.Fatalf("generate_backlog 回执应带建议轮询间隔 %d：%+v", backlogGenerationRetryAfterMs, payload)
	}
	hint, _ := payload["hint"].(string)
	if !strings.Contains(hint, "异步") || !strings.Contains(hint, "get_backlog_generation") || !strings.Contains(hint, "confirm_backlog_generation") {
		t.Fatalf("generate_backlog 回执提示应说明异步与后续调用顺序：%q", hint)
	}
	if !strings.Contains(out.Summary, "get_backlog_generation") {
		t.Fatalf("摘要应提示使用 get_backlog_generation 查询进度：%q", out.Summary)
	}
	if n := countFacts(t, s, "fee", store.FactBacklogGenerationRequested); n != 1 {
		t.Fatalf("一次发起应只落一条预约事实，实际 %d", n)
	}
}

func TestSuperAgentConfirmBacklogRejectRequiresNote(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	job := conflictedBacklog(t, s, handler)

	before := countFacts(t, s, "fee", store.FactBacklogGenerationRejected)
	_, err := s.toolConfirmBacklogGeneration(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
		`{"unitId":"fee","generationId":"`+job.ID+`","confirm":"reject"}`)
	if err == nil || !strings.Contains(err.Error(), "note") {
		t.Fatalf("reject 缺 note 应被拒，实际 %v", err)
	}
	if after := countFacts(t, s, "fee", store.FactBacklogGenerationRejected); after != before {
		t.Fatalf("被拒的请求不得落拒绝事实：%d -> %d", before, after)
	}
}

func TestSuperAgentConfirmBacklogPassLandsFact(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	job := editableBacklog(t, s, handler)

	before := countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed)
	out, err := s.toolConfirmBacklogGeneration(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
		`{"unitId":"fee","generationId":"`+job.ID+`","confirm":"pass"}`)
	if err != nil {
		t.Fatalf("核对清单全绿的草稿应能确认：%v", err)
	}
	if after := countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed); after != before+1 {
		t.Fatalf("确认应真实落一条确认事实：%d -> %d", before, after)
	}
	payload := out.Payload.(map[string]any)
	if payload["generationId"] != job.ID || payload["canExecute"] != true {
		t.Fatalf("回执应带 generationId 与可执行结论：%+v", payload)
	}
	if out.NavTarget == nil || out.NavTarget.View != "build" || out.NavTarget.UnitID != "fee" {
		t.Fatalf("确认后应把用户领到 Backlog 页：%+v", out.NavTarget)
	}
	view := readDraft(t, s, job.ID)
	if !view.Confirmed || !view.ConfirmedCurrent {
		t.Fatalf("确认之后草稿投影应标已确认且是当前版本：%+v", view)
	}
}

func TestSuperAgentConfirmBacklogRejectsWhenCheckFails(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	// 没有答复过待确认项的草稿核对不过：确认接口回 200 + confirmed=false，工具必须如实报错。
	job := conflictedBacklog(t, s, handler)

	_, err := s.toolConfirmBacklogGeneration(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
		`{"unitId":"fee","generationId":"`+job.ID+`","confirm":"pass"}`)
	if err == nil || !strings.Contains(err.Error(), "不能确认") {
		t.Fatalf("核对不过时不能假装确认成功，实际 %v", err)
	}
	if n := countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed); n != 0 {
		t.Fatalf("核对不过不得落确认事实，实际 %d", n)
	}
}

func TestSuperAgentAnswerBacklogConflictAdvancesGeneration(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	job := conflictedBacklog(t, s, handler)
	conflict := job.Draft.Conflicts[0]

	out, err := s.toolAnswerBacklogConflict(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
		`{"unitId":"fee","generationId":"`+job.ID+`","conflictId":"`+conflict.ID+`","answer":"以 PRD 为准：超期 7 天冻结"}`)
	if err != nil {
		t.Fatalf("答复应成功：%v", err)
	}
	payload := out.Payload.(map[string]any)
	remaining, _ := payload["remainingBlocking"].([]string)
	if len(remaining) != 0 {
		t.Fatalf("答完之后不应再有阻塞待确认项：%+v", payload)
	}
	if payload["confirmable"] != true {
		t.Fatalf("答完这条冲突后草稿应可确认：%+v", payload)
	}
	if out.NavTarget == nil || out.NavTarget.View != "build" {
		t.Fatalf("答复后应把用户领到 Backlog 页：%+v", out.NavTarget)
	}
	// 生成记录的状态由后端投影推进：同一条冲突在详情里已闭合。
	view := readDraft(t, s, job.ID)
	if view.Conflicts[0].Status != domain.BacklogConflictClosed {
		t.Fatalf("答复之后冲突应闭合：%+v", view.Conflicts[0])
	}
}

func TestSuperAgentAnswerBacklogConflictKeepsBlockingUntilAllAnswered(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	job := conflictedBacklog(t, s, handler)

	// 答复一个不存在的待确认项：后端 404，工具如实报错，不落答复事实。
	before := countFacts(t, s, "fee", store.FactBacklogConflictAnswered)
	_, err := s.toolAnswerBacklogConflict(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
		`{"unitId":"fee","generationId":"`+job.ID+`","conflictId":"CF-NOTEXIST","answer":"随便答"}`)
	if err == nil {
		t.Fatal("不存在的待确认项应被拒")
	}
	if after := countFacts(t, s, "fee", store.FactBacklogConflictAnswered); after != before {
		t.Fatalf("被拒的答复不得落账：%d -> %d", before, after)
	}
}

// seedStageStory 在单元 fee 上挂一条带机器步骤的 Story：阶段与 verify 阻断都从它取。
// 机器链路全部 done、Step 停在最后一格（打 tag），才构成「正等着打 tag」的 Verify 闸。
func seedStageStory(t *testing.T, s *Server, id, run, version string, reviewText string) {
	t.Helper()
	steps := make([]store.Step, 0, len(stageTestSteps))
	for _, step := range stageTestSteps {
		switch step.K {
		case "tag":
			step.St = "todo" // 人工闸停在这里，与「等着打 tag」一致
		default:
			step.St = "done"
		}
		steps = append(steps, step)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.Item{
		ID: id, Title: "业主账单查询", Kind: "Story", PBC: "fee", Env: "test", Mode: "fast",
		Run: run, St: "done", Step: len(steps) - 1, Version: version, Steps: steps,
		Accept: []string{"当业主进入账单页，则应看到本期应缴金额"},
		Data:   []string{"fee.bill.amount"}, AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	}); err != nil {
		t.Fatal(err)
	}
	if reviewText == "" {
		return
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
		ID: id, Kind: "ai", Action: "ai_review", Stage: "review",
		Model: "deepseek-v4.1-flash", Text: reviewText,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSuperAgentUnitStateExposesStagePerItem(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")
	// US-02 是一条等着打 tag 的 Story：阶段应落在 verify。
	seedStageStory(t, s, "US-02", "waiting", "1.0.1", "")
	// T-01 是一条不跑代码链路的 Task：阶段必须如实写 unknown 并给原因，不能挑一个默认阶段。
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.Item{
		ID: "T-01", Title: "配置项", Kind: "Task", PBC: "fee", Env: "test", Mode: "fast",
		Run: "idea", St: "todo", Type: "doc",
	}); err != nil {
		t.Fatal(err)
	}

	out, err := s.toolGetUnitState(t.Context(), RoleBA, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatalf("toolGetUnitState failed: %v", err)
	}
	raw, _ := json.Marshal(out.Payload)
	var payload struct {
		StageSummary superAgentStageCounts   `json:"stageSummary"`
		StageKeys    []string                `json:"stageKeys"`
		Items        []superAgentItemSummary `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if strings.Join(payload.StageKeys, ",") != strings.Join(domain.ItemStageKeys(), ",") {
		t.Fatalf("stageKeys 应与 domain.ItemStages 同序：%v", payload.StageKeys)
	}
	byID := map[string]superAgentItemSummary{}
	for _, it := range payload.Items {
		byID[it.ID] = it
	}
	noWorkflow := byID["T-01"]
	if noWorkflow.Stage != stageKeyUnknown || noWorkflow.StageUnknown == "" {
		t.Fatalf("不跑代码链路的项应写 unknown 并给原因：%+v", noWorkflow)
	}
	waiting := byID["US-02"]
	if waiting.Stage != domain.ItemStageVerify || waiting.StageLabel == "" {
		t.Fatalf("等着打 tag 的 Story 应落在 verify 一步：%+v", waiting)
	}
	if payload.StageSummary.Total != 3 || payload.StageSummary.Verify != 1 || payload.StageSummary.Unknown != 1 {
		t.Fatalf("阶段分布应逐项计入且判不出来的单列 unknown：%+v", payload.StageSummary)
	}
}

func TestSuperAgentItemDetailStagesAndVerifyBlock(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "测试项目-p1", false)
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "seed", store.Unit{
		ID: "fee", Name: "收费计费", Proj: "p1", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	seedStageStory(t, s, "US-01", "waiting", "1.0.1",
		"## 1. 评审结论\n结论：需修改。缺少幂等校验。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"缺少幂等校验\"} -->")

	out, err := s.toolGetItemDetail(t.Context(), RoleBA, `{"unitId":"fee","itemId":"US-01"}`)
	if err != nil {
		t.Fatalf("toolGetItemDetail failed: %v", err)
	}
	raw, _ := json.Marshal(out.Payload)
	var payload struct {
		Stage       string               `json:"stage"`
		StageLabel  string               `json:"stageLabel"`
		Stages      []superAgentStageRow `json:"stages"`
		VerifyBlock string               `json:"verifyBlock"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Stage != domain.ItemStageBuild || len(payload.Stages) != len(domain.ItemStages()) {
		// 评审「需修改」把 Build 卡住了：当前这一步就是 Build，不是 Verify——
		// 阶段如实取自 guidance.pipeline，不因为「等着打 tag」就提前报到 Verify。
		t.Fatalf("评审需修改时应停在 build 一步并给出五步状态：stage=%q stages=%+v", payload.Stage, payload.Stages)
	}
	if !strings.Contains(payload.VerifyBlock, "US-01") || !strings.Contains(payload.VerifyBlock, "需修改") {
		t.Fatalf("评审 changes_requested 时应带出阻断项：%q", payload.VerifyBlock)
	}
	// 评审通过的同一项：Build 走完，当前一步落在 Verify。
	seedStageStory(t, s, "US-02", "waiting", "1.0.1",
		"## 1. 评审结论\n结论：通过。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"实现与单测均可\"} -->")
	passed, err := s.toolGetItemDetail(t.Context(), RoleBA, `{"unitId":"fee","itemId":"US-02"}`)
	if err != nil {
		t.Fatalf("toolGetItemDetail(US-02) failed: %v", err)
	}
	var passedPayload struct {
		Stage       string `json:"stage"`
		VerifyBlock string `json:"verifyBlock"`
	}
	passedRaw, _ := json.Marshal(passed.Payload)
	if err := json.Unmarshal(passedRaw, &passedPayload); err != nil {
		t.Fatal(err)
	}
	if passedPayload.Stage != domain.ItemStageVerify {
		t.Fatalf("评审通过的待打 tag 项应落在 verify 一步，实际 %q", passedPayload.Stage)
	}
	if passedPayload.VerifyBlock != "" {
		t.Fatalf("评审通过时不应报阻断：%q", passedPayload.VerifyBlock)
	}
	// 既有截断规则不变：notes 最多 6 条、facts 最多 10 条。
	var counts struct {
		Notes []any `json:"notes"`
		Facts []any `json:"facts"`
	}
	_ = json.Unmarshal(raw, &counts)
	if len(counts.Notes) > 6 || len(counts.Facts) > 10 {
		t.Fatalf("详情输出仍应克制：notes=%d facts=%d", len(counts.Notes), len(counts.Facts))
	}
}

func TestSuperAgentItemDetailStageUnknownWithoutEvidence(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")
	// 不跑代码链路的 Task：五步不适用，阶段必须写 unknown 并给原因。
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.Item{
		ID: "T-01", Title: "配置项", Kind: "Task", PBC: "fee", Env: "test", Mode: "fast",
		Run: "idea", St: "todo", Type: "doc",
	}); err != nil {
		t.Fatal(err)
	}

	out, err := s.toolGetItemDetail(t.Context(), RoleBA, `{"unitId":"fee","itemId":"T-01"}`)
	if err != nil {
		t.Fatalf("toolGetItemDetail failed: %v", err)
	}
	payload := out.Payload.(map[string]any)
	if payload["stage"] != stageKeyUnknown || stringField(payload, "stageUnknown") == "" {
		t.Fatalf("不跑代码链路时阶段必须是 unknown 且带原因，不能是某个默认阶段：%+v", payload)
	}
}

// TestSuperAgentReviewItemReturnsConclusionAndBlockers 用脚本化模型跑一次 review_item：
// 评审结论来自既有 ai_review 落账，工具把「结论 + 阻断项」摊开，并给出打 tag 是否被拦。
func TestSuperAgentReviewItemReturnsConclusionAndBlockers(t *testing.T) {
	reviewText := "## 1. 评审结论\n结论：需修改。缺少幂等校验。\n" +
		`<!-- i3-review-json {"verdict":"changes_requested","summary":"缺少幂等校验",` +
		`"blockers":[{"id":"B1","file":"web/app.js","symbol":"submit","fix":"补幂等键"}]} -->`
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "rev-1", "model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reviewText},
			}},
			"usage": map[string]any{"total_tokens": 42},
		})
	}))
	t.Cleanup(srv.Close)
	model, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")
	seedStageStory(t, s, "US-02", "waiting", "1.0.1", "")

	out, err := s.toolReviewItem(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"}, `{"unitId":"fee","itemId":"US-02"}`)
	if err != nil {
		t.Fatalf("review_item 失败：%v", err)
	}
	payload := out.Payload.(map[string]any)
	if payload["conclusion"] != "changes_requested" {
		t.Fatalf("结论应取自评审记录：%+v", payload)
	}
	blockers, _ := payload["blockers"].([]superAgentReviewBlocker)
	if len(blockers) != 1 || blockers[0].File != "web/app.js" {
		t.Fatalf("阻断项应来自评审结构化结论：%+v", payload)
	}
	block, _ := payload["verifyBlock"].(string)
	if !strings.Contains(block, "US-02") || !strings.Contains(block, "需修改") {
		t.Fatalf("评审需修改时应给出打 tag 被拦的原因：%+v", payload)
	}
	if out.NavTarget == nil || out.NavTarget.ItemID != "US-02" {
		t.Fatalf("评审后应把用户领到该工作项：%+v", out.NavTarget)
	}
	if calls.Load() == 0 {
		t.Fatal("评审没有真实调用模型")
	}
	if countFacts(t, s, "fee", store.FactItemNote) == 0 {
		t.Fatal("评审记录应真实落账")
	}
}

func TestSuperAgentDeliveryToolsRefusedWithoutActPbc(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	job := conflictedBacklog(t, s, handler)
	conflictID := job.Draft.Conflicts[0].ID

	beforeUnit := len(mustFacts(t, s, "fee"))
	beforeRegistry := len(mustFacts(t, s, unitsLog))
	cases := []struct {
		name string
		run  func() error
	}{
		{"generate_backlog", func() error {
			_, err := s.toolGenerateBacklog(t.Context(), domain.ProjectSessionRun{SessionID: "anon"}, `{"unitId":"fee"}`)
			return err
		}},
		{"confirm_backlog_generation", func() error {
			_, err := s.toolConfirmBacklogGeneration(t.Context(), domain.ProjectSessionRun{SessionID: "anon"},
				`{"unitId":"fee","generationId":"`+job.ID+`","confirm":"pass"}`)
			return err
		}},
		{"answer_backlog_conflict", func() error {
			_, err := s.toolAnswerBacklogConflict(t.Context(), domain.ProjectSessionRun{SessionID: "anon"},
				`{"unitId":"fee","generationId":"`+job.ID+`","conflictId":"`+conflictID+`","answer":"越权答复"}`)
			return err
		}},
		{"review_item", func() error {
			_, err := s.toolReviewItem(t.Context(), domain.ProjectSessionRun{SessionID: "anon"},
				`{"unitId":"fee","itemId":"US-01"}`)
			return err
		}},
	}
	for _, tc := range cases {
		err := tc.run()
		if err == nil || !strings.Contains(err.Error(), "ActPbc") {
			t.Fatalf("%s 应如实拒绝 ActPbc 越权，实际 err=%v", tc.name, err)
		}
	}
	if after := len(mustFacts(t, s, "fee")); after != beforeUnit {
		t.Fatalf("越权调用不得改写单元账本：%d -> %d", beforeUnit, after)
	}
	if after := len(mustFacts(t, s, unitsLog)); after != beforeRegistry {
		t.Fatalf("越权调用不得改写登记账本：%d -> %d", beforeRegistry, after)
	}
	if strings.Contains(string(ledgerJSON(t, mustFacts(t, s, "fee"))), "越权答复") {
		t.Fatal("越权请求的正文不应出现在账本里")
	}
}

// startTrackedBacklogGeneration 发起一次带进度跟踪的异步 Backlog 生成并返回预约请求，
// 不自动完成，方便测试 queued / running / failed / generated 各个中间态（Gitee #IL4913）。
func startTrackedBacklogGeneration(t *testing.T, s *Server, handler http.Handler) store.BacklogGenerationRequest {
	t.Helper()
	var req store.BacklogGenerationRequest
	s.StartBacklog = func(_ context.Context, _ string, in wf.BacklogGenerationInput) error {
		req = in.Request
		return nil
	}
	backlogReadyDrafts(t, s.Log)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft",
		"## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n- Task: 校验领料单\n- Task: 记录领料流水")
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.2", "draft",
		"## AC-001 登记成功\nStory: US-001\nGiven 已录入领料单\nWhen 仓管员确认\nThen 保存登记")
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	backlogRequest(t, handler, http.MethodPost, backlogInputsPath, RolePA,
		map[string]string{"token": preflight.Token}, http.StatusCreated)
	out, err := s.toolGenerateBacklog(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"}, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatalf("发起异步 Backlog 生成失败：%v", err)
	}
	if req.ID == "" {
		t.Fatalf("StartBacklog 未捕获到生成请求：%+v", out.Payload)
	}
	return req
}

func TestSuperAgentGetBacklogGenerationLifecycle(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	req := startTrackedBacklogGeneration(t, s, handler)

	// 1. queued：刚预约尚未开始执行，不得写账本或推送写通知。
	beforeFacts := len(mustFacts(t, s, "fee"))
	queuedOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
		`{"unitId":"fee","generationId":"`+req.ID+`"}`)
	if err != nil {
		t.Fatalf("queued 阶段查询进度失败：%v", err)
	}
	if queuedOut.NotifyUnit != "" {
		t.Fatalf("只读查询工具不得设置 NotifyUnit：%q", queuedOut.NotifyUnit)
	}
	if afterFacts := len(mustFacts(t, s, "fee")); afterFacts != beforeFacts {
		t.Fatalf("只读查询工具不得写入账本事实：%d -> %d", beforeFacts, afterFacts)
	}
	q := queuedOut.Payload.(map[string]any)
	if q["generationId"] != req.ID || q["unitId"] != "fee" || q["status"] != "queued" ||
		q["inProgress"] != true || q["canConfirm"] != false || q["canRetry"] != false ||
		q["retryAfterMs"] != backlogGenerationRetryAfterMs || q["nextAction"] != "get_backlog_generation" {
		t.Fatalf("queued 状态字段不符合预期：%+v", q)
	}

	// 2. running：推进到 plan 与 checks 阶段，应如实返回 running、progress 与制品计数。
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStagePlan); err != nil {
		t.Fatal(err)
	}
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStagePlan,
		store.BacklogGenerationArtifact{Kind: "stories", Count: 2},
		store.BacklogGenerationArtifact{Kind: "tasks", Count: 3}); err != nil {
		t.Fatal(err)
	}
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStageChecks); err != nil {
		t.Fatal(err)
	}
	runningOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
		`{"unitId":"fee","generationId":"`+req.ID+`"}`)
	if err != nil {
		t.Fatalf("running 阶段查询进度失败：%v", err)
	}
	r := runningOut.Payload.(map[string]any)
	if r["status"] != "running" || r["inProgress"] != true || r["canConfirm"] != false ||
		r["retryAfterMs"] != backlogGenerationRetryAfterMs || r["nextAction"] != "get_backlog_generation" {
		t.Fatalf("running 状态字段不符合预期：%+v", r)
	}
	prog, ok := r["progress"].(*store.BacklogGenerationProgress)
	if !ok || prog == nil || prog.Stage != store.BacklogStageChecks || prog.Agent != "DA" || len(prog.Artifacts) != 2 {
		t.Fatalf("running 阶段应带出真实 progress：%+v", r["progress"])
	}

	// 3. generated（草稿就绪且可确认）：返回 storyCount / taskCount / testCount 与 canConfirm=true。
	sources, err := s.BacklogGenerationSources(t.Context(), s.Log, req)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := domain.GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan, checks)
	if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, req, store.BacklogGenerationResult{
		Draft: &draft, Workers: []string{"PA", "DA"},
	}); err != nil {
		t.Fatal(err)
	}
	readyOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
		`{"unitId":"fee","generationId":"`+req.ID+`"}`)
	if err != nil {
		t.Fatalf("草稿就绪后查询进度失败：%v", err)
	}
	g := readyOut.Payload.(map[string]any)
	if g["status"] != "generated" || g["inProgress"] != false || g["canConfirm"] != true ||
		g["canRetry"] != false || g["nextAction"] != "confirm_backlog_generation" ||
		g["storyCount"] != len(draft.Stories) || g["taskCount"] != len(draft.Tasks) || g["testCount"] != len(draft.Tests) {
		t.Fatalf("草稿就绪字段不符合预期：%+v", g)
	}
	if len(draft.Stories) == 0 || len(draft.Tasks) == 0 || len(draft.Tests) == 0 {
		t.Fatalf("测试草稿应包含非零计数：%+v", draft)
	}

	// 4. confirmed：确认后再次查询，status=confirmed、canConfirm=false、canExecute=true。
	if _, err := s.toolConfirmBacklogGeneration(t.Context(),
		domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
		`{"unitId":"fee","generationId":"`+req.ID+`","confirm":"pass"}`); err != nil {
		t.Fatalf("确认草稿失败：%v", err)
	}
	confirmedOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
		`{"unitId":"fee","generationId":"`+req.ID+`"}`)
	if err != nil {
		t.Fatalf("已确认后查询进度失败：%v", err)
	}
	c := confirmedOut.Payload.(map[string]any)
	if c["status"] != "confirmed" || c["inProgress"] != false || c["confirmed"] != true ||
		c["confirmedCurrent"] != true || c["canConfirm"] != false || c["canExecute"] != true ||
		c["nextAction"] != "materialize_backlog_items" {
		t.Fatalf("confirmed 状态字段不符合预期：%+v", c)
	}
}

func TestSuperAgentGetBacklogGenerationBlockedRejectedAndFailed(t *testing.T) {
	t.Run("blocking_conflicts_and_rejected", func(t *testing.T) {
		s, handler, _ := deliveryFixture(t)
		job := conflictedBacklog(t, s, handler)

		blockedOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
			`{"unitId":"fee","generationId":"`+job.ID+`"}`)
		if err != nil {
			t.Fatalf("查询含冲突草稿失败：%v", err)
		}
		b := blockedOut.Payload.(map[string]any)
		if b["status"] != "generated" || b["canConfirm"] != false || b["nextAction"] != "answer_backlog_conflict" {
			t.Fatalf("存在阻塞待确认项时 canConfirm 应为 false 并引导答复：%+v", b)
		}
		blocking, _ := b["blockingConflicts"].([]string)
		if len(blocking) == 0 {
			t.Fatalf("应返回阻塞待确认项 ID 列表：%+v", b)
		}

		// 拒绝草稿后再查：status=rejected、canConfirm=false。
		if _, err := s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"`+job.ID+`","confirm":"reject","note":"范围需重拆"}`); err != nil {
			t.Fatalf("拒绝草稿失败：%v", err)
		}
		rejOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
			`{"unitId":"fee","generationId":"`+job.ID+`"}`)
		if err != nil {
			t.Fatalf("查询已拒绝草稿失败：%v", err)
		}
		rj := rejOut.Payload.(map[string]any)
		if rj["status"] != "rejected" || rj["canConfirm"] != false {
			t.Fatalf("已拒绝草稿状态不符合预期：%+v", rj)
		}
	})

	t.Run("failed_with_error_and_canRetry", func(t *testing.T) {
		s, handler, _ := deliveryFixture(t)
		req := startTrackedBacklogGeneration(t, s, handler)
		if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, req, store.BacklogGenerationResult{
			Error: "模型网关 504 超时", Stage: store.BacklogStagePlan,
		}); err != nil {
			t.Fatal(err)
		}
		failOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
			`{"unitId":"fee","generationId":"`+req.ID+`"}`)
		if err != nil {
			t.Fatalf("查询失败记录应成功返回状态而非报错：%v", err)
		}
		f := failOut.Payload.(map[string]any)
		if f["status"] != "failed" || f["inProgress"] != false || f["canConfirm"] != false ||
			f["canRetry"] != true || f["error"] != "模型网关 504 超时" {
			t.Fatalf("failed 状态字段不符合预期：%+v", f)
		}
		// 发起重试后，原失败记录 canRetry 应变为 false，新尝试为 queued。
		retried := backlogRequest(t, handler, http.MethodPost,
			backlogGenerationPath+"/"+req.ID+"/retry", RolePA, nil, http.StatusAccepted)
		var child backlogGenerationSummary
		if err := json.Unmarshal(retried.Body.Bytes(), &child); err != nil {
			t.Fatal(err)
		}
		parentAfter, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
			`{"unitId":"fee","generationId":"`+req.ID+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		if parentAfter.Payload.(map[string]any)["canRetry"] != false {
			t.Fatalf("已有重试子任务后父记录 canRetry 应为 false：%+v", parentAfter.Payload)
		}
		childOut, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
			`{"unitId":"fee","generationId":"`+child.ID+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		if childOut.Payload.(map[string]any)["status"] != "queued" {
			t.Fatalf("新重试尝试应为 queued：%+v", childOut.Payload)
		}
	})
}

func TestSuperAgentGetBacklogGenerationValidationAndAuthorization(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	req := startTrackedBacklogGeneration(t, s, handler)

	// 注册同项目另一个 PBC 单元和一个 Agent 单元，验证错误单元与非 PBC 单元均被拒绝。
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "other", Name: "其他单元", Proj: "p1", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "bot-a", Name: "审批助手", Proj: "p1", Kind: "agent",
	}); err != nil {
		t.Fatal(err)
	}

	errCases := []struct {
		name string
		args string
		want string
	}{
		{"empty_unitId", `{"unitId":"","generationId":"` + req.ID + `"}`, "必填"},
		{"empty_generationId", `{"unitId":"fee","generationId":""}`, "必填"},
		{"invalid_json", `{bad`, "JSON"},
		{"missing_unit", `{"unitId":"no-such-unit","generationId":"` + req.ID + `"}`, "不存在"},
		{"missing_generation", `{"unitId":"fee","generationId":"backlog_missing"}`, "没有该 Backlog 生成任务"},
		{"wrong_unit", `{"unitId":"other","generationId":"` + req.ID + `"}`, "没有该 Backlog 生成任务"},
		{"agent_unit", `{"unitId":"bot-a","generationId":"` + req.ID + `"}`, "没有 PBC"},
	}
	for _, tc := range errCases {
		if _, err := s.toolGetBacklogGeneration(t.Context(), RoleBA, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s 应返回包含 %q 的错误，实际 err=%v", tc.name, tc.want, err)
		}
	}

	// 越权场景 1：私有项目（仅 PA 可见），BA 查询该私有项目下单元的生成记录应被 403 拒绝。
	if _, err := s.Log.AppendShared(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-priv", "name": "私有项目", "owner": "PA", "private": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "priv-unit", Name: "私有单元", Proj: "p-priv", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
		`{"unitId":"priv-unit","generationId":"any-gen"}`); err == nil || !strings.Contains(err.Error(), ErrForbidden.Error()) {
		t.Fatalf("非所属角色查询私有项目生成进度应被 403 拒绝，实际 err=%v", err)
	}

	// 越权场景 2：移除 BA 的 ActView 权限后，BA 查询公开项目生成进度也应被 403 拒绝，且不写账本。
	revoke := backlogRequest(t, handler, http.MethodPut, "/api/ops/permissions/roles/BA", RoleSA,
		map[string]any{"acts": []string{string(ActBrd)}, "reason": "单测移除查看权"}, http.StatusOK)
	_ = revoke
	before := len(mustFacts(t, s, "fee"))
	if _, err := s.toolGetBacklogGeneration(t.Context(), RoleBA,
		`{"unitId":"fee","generationId":"`+req.ID+`"}`); err == nil || !strings.Contains(err.Error(), ErrForbidden.Error()) {
		t.Fatalf("无 ActView 权限查询生成进度应被 403 拒绝，实际 err=%v", err)
	}
	if after := len(mustFacts(t, s, "fee")); after != before {
		t.Fatalf("越权只读查询不得写入账本：%d -> %d", before, after)
	}
}

func TestSuperAgentConfirmBacklogGenerationInProgressAndErrorBranches(t *testing.T) {
	t.Run("queued_running_ready_and_already_confirmed", func(t *testing.T) {
		s, handler, _ := deliveryFixture(t)
		req := startTrackedBacklogGeneration(t, s, handler)

		// 1. queued 阶段确认：返回可机读进行中状态与 retryAfterMs，且不含误导文案。
		beforeConfirm := countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed)
		qOut, err := s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"`+req.ID+`","confirm":"pass"}`)
		if err != nil {
			t.Fatalf("queued 阶段应返回结构化进行中结果而非无结构错误：%v", err)
		}
		if qOut.EvidenceState != "failed" || qOut.EvidenceStatus != "error" || qOut.NotifyUnit != "" {
			t.Fatalf("queued 阶段未确认不应标记成功或推送单元变更：%+v", qOut)
		}
		qp := qOut.Payload.(map[string]any)
		if qp["ok"] != false || qp["confirmed"] != false || qp["status"] != "queued" ||
			qp["inProgress"] != true || qp["retryable"] != true ||
			qp["retryAfterMs"] != backlogGenerationRetryAfterMs || qp["nextAction"] != "get_backlog_generation" {
			t.Fatalf("queued 阶段返回字段不符合预期：%+v", qp)
		}
		qMsg, _ := qp["message"].(string)
		if strings.Contains(qMsg, "后端没有给出失败原因") || strings.Contains(qOut.Summary, "后端没有给出失败原因") ||
			!strings.Contains(qMsg, "get_backlog_generation") {
			t.Fatalf("queued 提示文案不应含误导原因且应指引 get_backlog_generation：msg=%q summary=%q", qMsg, qOut.Summary)
		}
		if countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed) != beforeConfirm {
			t.Fatal("queued 阶段不得写入确认事实")
		}

		// 2. running 阶段确认：返回 status=running + progress + retryAfterMs，且不含误导文案。
		if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStagePlan); err != nil {
			t.Fatal(err)
		}
		rOut, err := s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"`+req.ID+`","confirm":"pass"}`)
		if err != nil {
			t.Fatalf("running 阶段应返回结构化进行中结果：%v", err)
		}
		rp := rOut.Payload.(map[string]any)
		if rp["ok"] != false || rp["status"] != "running" || rp["inProgress"] != true ||
			rp["retryable"] != true || rp["retryAfterMs"] != backlogGenerationRetryAfterMs ||
			rp["progress"] == nil {
			t.Fatalf("running 阶段返回字段不符合预期：%+v", rp)
		}
		rMsg, _ := rp["message"].(string)
		if strings.Contains(rMsg, "后端没有给出失败原因") || !strings.Contains(rMsg, "get_backlog_generation") {
			t.Fatalf("running 提示文案不符合预期：%q", rMsg)
		}

		// 3. 草稿就绪后确认成功。
		sources, err := s.BacklogGenerationSources(t.Context(), s.Log, req)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := domain.GenerateBacklogPlan(sources)
		if err != nil {
			t.Fatal(err)
		}
		checks, err := domain.GenerateBacklogChecks(sources, plan)
		if err != nil {
			t.Fatal(err)
		}
		draft := domain.AssembleBacklogDraft(plan, checks)
		if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, req, store.BacklogGenerationResult{
			Draft: &draft, Workers: []string{"PA", "DA"},
		}); err != nil {
			t.Fatal(err)
		}
		okOut, err := s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"`+req.ID+`","confirm":"pass"}`)
		if err != nil {
			t.Fatalf("草稿就绪后确认应成功：%v", err)
		}
		if okOut.Payload.(map[string]any)["ok"] != true {
			t.Fatalf("确认成功应返回 ok=true：%+v", okOut.Payload)
		}
		if countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed) != beforeConfirm+1 {
			t.Fatal("确认成功应落一条确认事实")
		}

		// 4. 已确认版本重复确认应明确报错且不重复落账。
		_, err = s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"`+req.ID+`","confirm":"pass"}`)
		if err == nil || !strings.Contains(err.Error(), "已确认") {
			t.Fatalf("已确认版本重复确认应返回清晰提示，实际 err=%v", err)
		}
		if countFacts(t, s, "fee", store.FactBacklogGenerationConfirmed) != beforeConfirm+1 {
			t.Fatal("已确认版本重复调用不得追加重复确认事实")
		}
	})

	t.Run("failed_and_missing", func(t *testing.T) {
		s, handler, _ := deliveryFixture(t)
		req := startTrackedBacklogGeneration(t, s, handler)
		if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, req, store.BacklogGenerationResult{
			Error: "规则引擎解析 AD 失败", Stage: store.BacklogStagePlan,
		}); err != nil {
			t.Fatal(err)
		}
		_, err := s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"`+req.ID+`","confirm":"pass"}`)
		if err == nil || !strings.Contains(err.Error(), "规则引擎解析 AD 失败") || strings.Contains(err.Error(), "后端没有给出失败原因") {
			t.Fatalf("failed 分支应返回真实失败原因且不含误导文案，实际 err=%v", err)
		}
		_, err = s.toolConfirmBacklogGeneration(t.Context(),
			domain.ProjectSessionRun{SessionID: "sess-1", Role: "PA"},
			`{"unitId":"fee","generationId":"backlog_not_found","confirm":"pass"}`)
		if err == nil || !strings.Contains(err.Error(), "没有该 Backlog 生成任务") {
			t.Fatalf("不存在的生成记录应返回明确 404 错误，实际 err=%v", err)
		}
	})
}

// TestSuperAgentBacklogProgressAndConfirmToolDispatch 验证经 dispatchSuperAgentTool 调度时：
//   - get_backlog_generation 为 L0 只读工具，不创建 L2 拍板卡，证据为 completed/ok；
//   - confirm_backlog_generation 在 running 态下向模型返回可机读 JSON（status/inProgress/retryAfterMs），
//     同时会话证据落为 failed/error 避免页面误显「成功」。
func TestSuperAgentBacklogProgressAndConfirmToolDispatch(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	s.WorkerModel = newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	base := t.TempDir()
	if err := s.ConfigureNativeAgentSessions(filepath.Join(base, "sessions"), "super-agent-v1", filepath.Join(base, "artifacts")); err != nil {
		t.Fatal(err)
	}
	appendTestProject(t, s, "p1", "测试项目-p1", false)
	req := startTrackedBacklogGeneration(t, s, handler)
	if err := s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStagePlan); err != nil {
		t.Fatal(err)
	}
	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RolePA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	if err := json.Unmarshal(res.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	run := domain.ProjectSessionRun{SessionID: sess.ID, ProjectID: "p1", Role: "PA"}

	// 1. 调度 get_backlog_generation：只读返回 running，不产生 L2 拍板。
	rawGet, err := s.dispatchSuperAgentTool(t.Context(), run, agentexec.ToolCall{
		ID: "call-get", Name: "get_backlog_generation",
		Arguments: `{"unitId":"fee","generationId":"` + req.ID + `"}`,
	})
	if err != nil {
		t.Fatalf("dispatch get_backlog_generation 失败：%v", err)
	}
	var gotGet map[string]any
	if err := json.Unmarshal([]byte(rawGet), &gotGet); err != nil {
		t.Fatal(err)
	}
	if gotGet["status"] != "running" || gotGet["canConfirm"] != false {
		t.Fatalf("dispatch get_backlog_generation 返回不符合预期：%s", rawGet)
	}

	// 2. 调度 confirm_backlog_generation（running 态）：返回结构化 JSON 而非 error，
	//    但账本里的会话证据应为 failed/error。
	rawConfirm, err := s.dispatchSuperAgentTool(t.Context(), run, agentexec.ToolCall{
		ID: "call-confirm", Name: "confirm_backlog_generation",
		Arguments: `{"unitId":"fee","generationId":"` + req.ID + `","confirm":"pass"}`,
	})
	if err != nil {
		t.Fatalf("dispatch confirm_backlog_generation（running 态）应返回结构化 JSON，实际 err=%v", err)
	}
	if strings.Contains(rawConfirm, "后端没有给出失败原因") {
		t.Fatalf("返回体不得含误导文案：%s", rawConfirm)
	}
	var gotConfirm map[string]any
	if err := json.Unmarshal([]byte(rawConfirm), &gotConfirm); err != nil {
		t.Fatal(err)
	}
	if gotConfirm["ok"] != false || gotConfirm["status"] != "running" || gotConfirm["inProgress"] != true ||
		gotConfirm["retryable"] != true || gotConfirm["retryAfterMs"] != float64(backlogGenerationRetryAfterMs) {
		t.Fatalf("dispatch confirm_backlog_generation 返回字段不符合预期：%s", rawConfirm)
	}

	// 校验会话账本：无 L2 决策卡，get_backlog_generation 为 completed/ok，confirm_backlog_generation 为 failed/error。
	sessFacts, err := s.Log.Load(t.Context(), store.SessionLedger(sess.ID))
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.ProjectSession(sess.ID, sessFacts)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Decisions) != 0 {
		t.Fatalf("只读查询与进行中拒单均不得创建 L2 拍板卡：%+v", view.Decisions)
	}
	var sawGetOK, sawConfirmFailed bool
	for _, ev := range view.Events {
		if ev.Kind != "tool" {
			continue
		}
		if ev.Evidence.ToolName == "get_backlog_generation" && ev.Evidence.State == "completed" && ev.Evidence.Status == "ok" {
			sawGetOK = true
		}
		if ev.Evidence.ToolName == "confirm_backlog_generation" && ev.Evidence.State == "failed" && ev.Evidence.Status == "error" {
			sawConfirmFailed = true
		}
	}
	if !sawGetOK || !sawConfirmFailed {
		t.Fatalf("会话证据状态不符合预期：sawGetOK=%v sawConfirmFailed=%v events=%+v", sawGetOK, sawConfirmFailed, view.Events)
	}
}

func TestSuperAgentBacklogGenerationProgressConcurrentRace(t *testing.T) {
	s, handler, _ := deliveryFixture(t)
	req := startTrackedBacklogGeneration(t, s, handler)
	sources, err := s.BacklogGenerationSources(t.Context(), s.Log, req)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.GenerateBacklogPlan(sources)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := domain.GenerateBacklogChecks(sources, plan)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan, checks)

	argsGet := `{"unitId":"fee","generationId":"` + req.ID + `"}`
	argsConfirm := `{"unitId":"fee","generationId":"` + req.ID + `","confirm":"pass"}`
	run := domain.ProjectSessionRun{SessionID: "sess-race", Role: "PA"}

	var wg sync.WaitGroup
	errCh := make(chan error, 32)

	// 推进线程：按真实顺序记录进度并完成草稿。
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStagePlan)
		_ = s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStagePlan,
			store.BacklogGenerationArtifact{Kind: "stories", Count: len(draft.Stories)},
			store.BacklogGenerationArtifact{Kind: "tasks", Count: len(draft.Tasks)})
		_ = s.Log.RecordBacklogGenerationProgress(t.Context(), unitsLog, req, store.BacklogStageChecks)
		if _, err := s.Log.FinishBacklogGeneration(t.Context(), unitsLog, req, store.BacklogGenerationResult{
			Draft: &draft, Workers: []string{"PA", "DA"},
		}); err != nil {
			errCh <- err
		}
	}()

	// 并发查询线程：任意时刻读回都必须合法，不得出现数据竞争或非法状态。
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 6 {
				out, err := s.toolGetBacklogGeneration(t.Context(), RoleBA, argsGet)
				if err != nil {
					errCh <- err
					return
				}
				st, _ := out.Payload.(map[string]any)["status"].(string)
				switch st {
				case "queued", "running", "generated", "confirmed":
				default:
					errCh <- store.ErrEditInvalid
					return
				}
			}
		}()
	}

	// 并发确认线程：进行中时必须返回可机读 status + retryAfterMs，绝不含误导文案；
	// 就绪后最多成功一次，其余命中并发 CAS 或已确认分支。
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				out, err := s.toolConfirmBacklogGeneration(t.Context(), run, argsConfirm)
				if err != nil {
					if strings.Contains(err.Error(), "后端没有给出失败原因") {
						errCh <- err
						return
					}
					continue
				}
				p := out.Payload.(map[string]any)
				if p["ok"] == false {
					if p["inProgress"] != true || p["retryAfterMs"] != backlogGenerationRetryAfterMs {
						errCh <- store.ErrEditInvalid
						return
					}
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发进度查询/确认出现异常：%v", err)
	}
}
