package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
