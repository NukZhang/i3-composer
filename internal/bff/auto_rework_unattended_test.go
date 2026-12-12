package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func setupUnattendedStoryFixture(t *testing.T, unitID, itemID string) *harness {
	t.Helper()
	h := newHarness(t)
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-" + unitID, "name": "无人干预自动修复测试项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: "测试单元 " + unitID, Kind: "pbc", Proj: "p-" + unitID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactItemCreated, "BA", store.Item{
		ID: itemID, Kind: "Story", Title: "无人干预自动修复 Story", PBC: unitID,
		Accept:   []string{"当评审需修改时，则应自动修复并复审通过"},
		Data:     []string{"order_record"},
		AcceptBy: "BA", ComplyBy: "SA",
		Steps: []store.Step{
			{K: "artifacts", N: "生成制品"},
			{K: "converge", N: "收敛过期"},
			{K: "commit", N: "原子提交"},
			{K: "test", N: "测试"},
			{K: "review", N: "AI 代码评审"},
			{K: "build", N: "构建产物"},
			{K: "tag", N: "打 tag 进池", Human: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-12 10:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc round() int { return 0 }\n"},
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

// TestUnattendedAutoReworkAPIAndConfig 覆盖单元/批次/工作项级 autoRework 开关 API 与默认值语义（#IL2AG0）。
func TestUnattendedAutoReworkAPIAndConfig(t *testing.T) {
	h := setupUnattendedStoryFixture(t, "pbc-ar-cfg", "US-01")

	// 1. 默认开启 autoRework = true，GET /story-dag 与 batch.autoRework 均返回 true。
	r, dagOut := h.do(t, http.MethodGet, "/api/units/pbc-ar-cfg/story-dag", nil, RoleBA)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET story-dag failed: %d %v", r.StatusCode, dagOut)
	}
	if dagOut["autoRework"] != true {
		t.Fatalf("期望默认 autoRework=true，实际 %v", dagOut["autoRework"])
	}
	if batch := dagOut["batch"].(map[string]any); batch["autoRework"] != true {
		t.Fatalf("期望默认 batch.autoRework=true，实际 %v", batch["autoRework"])
	}

	// 2. PATCH /api/units/{id}/auto-rework 校验必填字段并切换为 false / true。
	rBad, _ := h.do(t, http.MethodPatch, "/api/units/pbc-ar-cfg/auto-rework", map[string]any{}, RoleDA)
	if rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺少 autoRework 字段应返回 400，实际 %d", rBad.StatusCode)
	}
	rOff, offOut := h.do(t, http.MethodPatch, "/api/units/pbc-ar-cfg/auto-rework", map[string]any{"autoRework": false}, RoleDA)
	if rOff.StatusCode != http.StatusOK || offOut["autoRework"] != false {
		t.Fatalf("关闭 autoRework 失败：%d %v", rOff.StatusCode, offOut)
	}
	_, dagOff := h.do(t, http.MethodGet, "/api/units/pbc-ar-cfg/story-dag", nil, RoleBA)
	if dagOff["autoRework"] != false || dagOff["batch"].(map[string]any)["autoRework"] != false {
		t.Fatalf("关闭后 story-dag 应返回 autoRework=false，实际 %v", dagOff)
	}

	// 3. POST /api/units/{id}/story-dag/batch 支持可选 autoRework 覆盖，缺省沿用单元设置。
	h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, _ StoryStartRequest) error { return nil })
	rBatch, batchOut := h.do(t, http.MethodPost, "/api/units/pbc-ar-cfg/story-dag/batch", map[string]any{
		"storyIds":   []string{"US-01"},
		"autoRework": true,
	}, RoleDA)
	if rBatch.StatusCode != http.StatusOK || batchOut["autoRework"] != true {
		t.Fatalf("batch 显式传 autoRework=true 失败：%d %v", rBatch.StatusCode, batchOut)
	}
	_, dagOn := h.do(t, http.MethodGet, "/api/units/pbc-ar-cfg/story-dag", nil, RoleBA)
	if dagOn["autoRework"] != true || dagOn["batch"].(map[string]any)["autoRework"] != true {
		t.Fatalf("batch 开启后 story-dag 应同步返回 autoRework=true，实际 %v", dagOn)
	}

	// 4. POST /api/items/{id}/run 支持可选 autoRework（覆盖单元默认 true 为 false）。
	rRun, runOut := h.do(t, http.MethodPost, "/api/items/US-01/run?pbc=pbc-ar-cfg", map[string]any{
		"autoRework": false,
	}, RoleDA)
	if rRun.StatusCode != http.StatusAccepted || runOut["autoRework"] != false {
		t.Fatalf("runItem 显式传 autoRework=false 失败：%d %v", rRun.StatusCode, runOut)
	}
	if h.bff.isAutoReworkEnabled("pbc-ar-cfg", "US-01") {
		t.Fatal("工作项级 autoRework=false 应优先于单元默认 true")
	}
}

// TestUnattendedDirectDeliveryAutoReworkRounds1To3AndPass 覆盖直通交付场景（#IL2AG0）：
// ai-reviewer 返回 changes_requested 并标为 blocked → autoRework=true 时无需任何人工点击自动拉起 AI 修复，
// 依次经历第 1 轮（需修改）→ 第 2 轮（需修改）→ 第 3 轮（通过）完成闭环直达待人工验证。
func TestUnattendedDirectDeliveryAutoReworkRounds1To3AndPass(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
	})

	var (
		mu          sync.Mutex
		codingRound int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		codingRound++
		round := codingRound
		mu.Unlock()
		reply := fmt.Sprintf("===FILE: main.go===\npackage main\nfunc round() int { return %d }\n===END_FILE===", round)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    fmt.Sprintf("chatcmpl-unattended-%d", round),
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
			}},
			"usage": map[string]any{"total_tokens": 120},
		})
	}))
	defer mockLLM.Close()

	const pbc, itemID = "pbc-unatt-pass", "US-10"
	h := setupUnattendedStoryFixture(t, pbc, itemID)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	// 模拟交付流水线：第 1、2 轮修复后的重跑内置 SpecReview 仍返回 changes_requested，第 3 轮返回 pass 并落 verified。
	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		simRound := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(12 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), pbc)
				if err != nil {
					continue
				}
				v, err := store.Project(pbc, facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items[itemID]; it != nil && it.Run == "running" {
					simRound++
					for i, k := range []string{"artifacts", "converge", "commit", "test"} {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": i, "k": k, "at": "12-12 10:10",
						})
					}
					if simRound < 3 {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
							ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "deepseek-v4.1-flash",
							Text: fmt.Sprintf("## 1. 评审结论\n结论：需修改。第 %d 轮仍有缺口。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"第%d轮仍有缺口\"} -->", simRound, simRound),
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": 4, "k": "review", "st": "blocked", "at": "12-12 10:11",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
							"id": itemID, "reason": fmt.Sprintf("AI 评审第 %d 轮需修改", simRound), "by": "ai-reviewer",
						})
					} else {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
							ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "deepseek-v4.1-flash",
							Text: "## 1. 评审结论\n结论：通过。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"第3轮复审通过\"} -->",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": 4, "k": "review", "st": "done", "at": "12-12 10:12",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": 5, "k": "build", "at": "12-12 10:13",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemVerified, "i3-pipeline", map[string]any{
							"id": itemID, "version": "1.0.4",
						})
					}
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(_, _, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	// 模拟首轮直通交付进入 AI 代码评审并返回 changes_requested（零人工点击）。
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemRunStarted, "DA", map[string]any{"id": itemID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
		ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "deepseek-v4.1-flash",
		Text: "## 1. 评审结论\n结论：需修改。缺少边界校验。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"缺少边界校验\"} -->",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "AI 代码评审未通过（需修改）：缺少边界校验", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}
	h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID, "reason": "AI 代码评审未通过"})

	select {
	case res := <-doneCh:
		if res.err != nil || res.verdict != "pass" || res.rounds != 3 {
			t.Fatalf("期望无人干预 3 轮闭环最终通过，实际 verdict=%q rounds=%d err=%v", res.verdict, res.rounds, res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待无人干预自动修复闭环超时")
	}

	mu.Lock()
	gotCoding := codingRound
	mu.Unlock()
	if gotCoding != 3 {
		t.Fatalf("期望自动执行 3 轮 AI 改码，实际 %d 轮", gotCoding)
	}

	facts, err := h.st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[itemID]
	if it.Run != "verified" {
		t.Fatalf("期望通过后直达 verified 等待人工验证，实际 run=%q", it.Run)
	}
	hasAutoNote := false
	for _, n := range it.Notes {
		if n.Action == "auto_rework_triggered" && strings.Contains(n.Text, "【无人干预】") && strings.Contains(n.Text, "1/3") {
			hasAutoNote = true
		}
	}
	if !hasAutoNote {
		t.Fatalf("期望账本包含【无人干预】第 1/3 轮注记，实际 notes=%+v", it.Notes)
	}
}

// TestUnattendedAutoReworkDedupAndMaxRoundsBreaker 验证：
//  1. 同 (unit, item, headCodeVersion) 并发/重复收到多次 item.blocked 仅触发一次（防同代码死循环）；
//  2. 代码版本逐轮递增并在连续 3 轮后仍被 ai-reviewer 拦截时，第 4 次触发被熔断并追加「已达 3 轮上限」注记。
func TestUnattendedAutoReworkDedupAndMaxRoundsBreaker(t *testing.T) {
	const pbc, itemID = "pbc-ar-dedup", "US-20"
	h := setupUnattendedStoryFixture(t, pbc, itemID)

	var (
		launchCount atomic.Int32
		roundCh     = make(chan int, 8)
		releaseCh   = make(chan struct{})
	)
	h.bff.SetAutoReworkLauncher(func(unitID, id, _ string, startRound int) {
		launchCount.Add(1)
		roundCh <- startRound
		<-releaseCh
		h.bff.clearReworkState(unitID, id)
	})

	if _, err := h.st.Append(t.Context(), pbc, store.FactItemRunStarted, "DA", map[string]any{"id": itemID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "AI 评审需修改", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}

	// 并发发送 5 次 item.blocked（同代码版本 1.0.1），只应触发 1 次。
	for range 5 {
		h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID, "reason": "AI 评审需修改"})
	}
	select {
	case r := <-roundCh:
		if r != 1 {
			t.Fatalf("首轮应为 round=1，实际 %d", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待第 1 轮自动修复触发超时")
	}

	// 释放第 1 轮（未产出新代码版本，仍为 1.0.1），再次发布 item.blocked 必须被同代码版本去重拦截！
	releaseCh <- struct{}{}
	time.Sleep(50 * time.Millisecond)
	h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID, "reason": "重复通知"})
	time.Sleep(80 * time.Millisecond)
	if got := launchCount.Load(); got != 1 {
		t.Fatalf("同代码版本 1.0.1 不得重复触发自动修复，实际触发 %d 次", got)
	}

	// 模拟第 1 轮产出新代码 1.0.2 后仍被拦截 → 自动触发第 2 轮；产出 1.0.3 → 自动触发第 3 轮；
	// 产出 1.0.4 后仍被拦截 → 达 3 轮上限熔断，绝不再触发第 4 轮，并落上限注记。
	for round := 2; round <= 3; round++ {
		nextVer := fmt.Sprintf("1.0.%d", round)
		if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "ai:test", domain.Version{
			T: domain.Code, V: nextVer, At: "12-12 10:20", By: "x-fe", Source: domain.SourceAIRework, St: domain.StDraft,
			Files: map[string]string{"main.go": fmt.Sprintf("package main\nfunc v() int { return %d }\n", round)},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
			"id": itemID, "reason": fmt.Sprintf("第 %d 轮仍需修改", round), "by": "ai-reviewer",
		}); err != nil {
			t.Fatal(err)
		}
		h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID})
		select {
		case gotRound := <-roundCh:
			if gotRound != round {
				t.Fatalf("期望自动启动第 %d 轮，实际第 %d 轮", round, gotRound)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("等待第 %d 轮自动修复触发超时", round)
		}
		releaseCh <- struct{}{}
		time.Sleep(50 * time.Millisecond)
	}

	// 产出第 3 轮后的新代码 1.0.4 并再次受阻 → 应触发 3 轮上限熔断！
	if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "ai:test", domain.Version{
		T: domain.Code, V: "1.0.4", At: "12-12 10:30", By: "x-fe", Source: domain.SourceAIRework, St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc v() int { return 4 }\n"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "第 3 轮复审仍未通过", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}
	h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID})
	time.Sleep(120 * time.Millisecond)

	if got := launchCount.Load(); got != 3 {
		t.Fatalf("达到 3 轮上限后严禁继续触发，期望总计 3 次，实际 %d 次", got)
	}

	facts, err := h.st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	foundLimit := false
	for _, n := range v.Items[itemID].Notes {
		if n.Action == "ai_rework_limit" && strings.Contains(n.Text, "已达 3 轮上限") && strings.Contains(n.Text, "review.md") {
			foundLimit = true
		}
	}
	if !foundLimit {
		t.Fatalf("达到 3 轮上限后应追加人工介入注记，实际 notes=%+v", v.Items[itemID].Notes)
	}
}

// TestUnattendedAutoReworkDisabledStaysManual 验证 autoRework=false 时不自动触发修复，停在人工介入态（#IL2AG0）。
func TestUnattendedAutoReworkDisabledStaysManual(t *testing.T) {
	const pbc, itemID = "pbc-ar-off", "US-30"
	h := setupUnattendedStoryFixture(t, pbc, itemID)

	var triggered atomic.Int32
	h.bff.SetAutoReworkLauncher(func(unitID, id, _ string, _ int) {
		triggered.Add(1)
		h.bff.clearReworkState(unitID, id)
	})

	r, _ := h.do(t, http.MethodPatch, "/api/units/"+pbc+"/auto-rework", map[string]any{"autoRework": false}, RoleDA)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("关闭 autoRework 失败：%d", r.StatusCode)
	}

	if _, err := h.st.Append(t.Context(), pbc, store.FactItemRunStarted, "DA", map[string]any{"id": itemID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "AI 代码评审需修改", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}
	h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID})
	time.Sleep(120 * time.Millisecond)

	if triggered.Load() != 0 {
		t.Fatalf("autoRework=false 时不得自动触发 AI 修复，实际触发 %d 次", triggered.Load())
	}
	if running, _ := h.bff.getReworkState(pbc, itemID); running {
		t.Fatal("autoRework=false 时 reworkRunning 应为 false")
	}
}

// TestStoryDAGUnattendedReworkingPreservesSlotThenMergesAndWakesDownstream 验证 DAG 并发批次 + Merge Queue 协同（#IL2AG0）：
//   - US-15（上游）与 US-16（依赖 US-15）组成批次，maxParallel=1，另设独立排队项 US-17；
//   - US-15 因 ai-reviewer 进入 blocked 时，无人干预自动修复立即拉起：
//     * US-15 保持在 StartedIDs（绝不提前移入 blockedIds），也不越限唤醒 US-17；
//     * mergeQueue 中 US-15 状态为 reworking 且附轮次提示；
//   - 修复通过并写入新代码 + verified 后，reconcileUnitStoryBatch 自动将 US-15 从 reworking 推进到 Merge Queue
//     （同步代码 → 推分支 → 建 PR → Rebase → 合入 main），随后自动唤醒下游 US-16！
func TestStoryDAGUnattendedReworkingPreservesSlotThenMergesAndWakesDownstream(t *testing.T) {
	const unitID = "dagrework"
	h := setupDAGUnit(t, unitID)
	appendDAGStory(t, h, unitID, "US-15", "核心领域接口", nil, nil)
	appendDAGStory(t, h, unitID, "US-16", "下游聚合消费", []string{"US-15"}, nil)
	appendDAGStory(t, h, unitID, "US-17", "独立排队任务", nil, nil)

	remoteBare, seedDir := setupLocalBareOriginRepo(t)
	wtMgr := gitwt.NewManager(t.TempDir())
	mockSCM := newFakeStorySCM()
	mockSCM.mergeFn = func(_ context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
		runGitTestCmd(t, seedDir, "fetch", "origin")
		var headBranch string
		mockSCM.mu.Lock()
		for _, rv := range mockSCM.reviewsByKey {
			if rv.Number == req.Ref.Number {
				headBranch = rv.Head
				break
			}
		}
		mockSCM.mu.Unlock()
		runGitTestCmd(t, seedDir, "checkout", "main")
		runGitTestCmd(t, seedDir, "reset", "--hard", "origin/main")
		runGitTestCmd(t, seedDir, "merge", "--squash", "origin/"+headBranch)
		runGitTestCmd(t, seedDir, "commit", "-m", req.CommitTitle)
		sha := runGitTestCmd(t, seedDir, "rev-parse", "HEAD")
		runGitTestCmd(t, seedDir, "push", "origin", "main")
		return scm.MergeResult{Merged: true, MergeCommitSHA: sha}, nil
	}
	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wtMgr,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, _ string) (unitGitTarget, bool, error) {
			return unitGitTarget{
				RepoConfig: gitwt.RepoConfig{
					UnitID:      unitID,
					RemoteURL:   remoteBare,
					BaseBranch:  "main",
					AuthorName:  "i3 Composer",
					AuthorEmail: "i3-composer@localhost",
				},
				SCMRef:     scm.Ref{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repo: "i3/" + unitID},
				BaseBranch: "main",
			}, true, nil
		},
		SyncMainToLedger: h.bff.syncMergedMainToLedger,
	})

	var (
		mu      sync.Mutex
		started []string
	)
	h.bff.ConfigureStoryDAGHooks(mq, func(_ context.Context, req StoryStartRequest) error {
		mu.Lock()
		started = append(started, req.StoryID)
		mu.Unlock()
		return nil
	})

	reworkStarted := make(chan int, 2)
	finishRework := make(chan struct{})
	h.bff.SetAutoReworkLauncher(func(pbc, id, _ string, startRound int) {
		reworkStarted <- startRound
		<-finishRework
		// 模拟自动修复产出修复后代码并完成复审通过进入 verified。
		if _, err := h.st.Append(context.Background(), pbc, store.FactArtifactDrafted, "ai:deepseek", domain.Version{
			T: domain.Code, V: "1.0.2", At: "12-12 11:05", By: "x-fe", Source: domain.SourceAIRework, St: domain.StDraft,
			Files: map[string]string{
				"internal/core/reworked.go": "package core\nfunc FixedByAutoRework() bool { return true }\n",
			},
		}); err != nil {
			t.Errorf("append FactArtifactDrafted failed: %v", err)
		}
		if _, err := h.st.Append(context.Background(), pbc, store.FactItemVerified, "i3-pipeline", map[string]any{
			"id": id, "version": "1.0.2",
		}); err != nil {
			t.Errorf("append FactItemVerified failed: %v", err)
		}
		h.bff.clearReworkState(pbc, id)
	})

	// 1. 启动批次（maxParallel=1，默认 autoRework=true）：首波仅启动 US-15，US-16（依赖 US-15）排队等待。
	//    另测试 maxParallel=1 时自动修复期间不越限唤醒独立排队项 US-17，修复通过合入后槽位释放依次唤醒排队项。
	r, batchResp := h.do(t, http.MethodPost, "/api/units/"+unitID+"/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-15", "US-16"},
		"maxParallel": 1,
		"mergeMode":   MergeModeAuto,
	}, RoleDA)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("启动 DAG 批次失败：%d %v", r.StatusCode, batchResp)
	}
	if batchResp["autoRework"] != true {
		t.Fatalf("期望批次默认 autoRework=true，实际 %v", batchResp["autoRework"])
	}

	// 2. US-15 首轮评审返回 changes_requested 并被 ai-reviewer 标为 blocked。
	if _, err := h.st.Append(t.Context(), unitID, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-12 11:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"internal/core/reworked.go": "package core\nfunc FixedByAutoRework() bool { return false }\n"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": "US-15", "reason": "AI 代码评审未通过（需修改）：返回值不正确", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case round := <-reworkStarted:
		if round != 1 {
			t.Fatalf("期望自动修复从第 1 轮启动，实际 %d", round)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 DAG 中 US-15 自动拉起 AI 修复超时")
	}

	// 3. 对账期间：US-15 必须保持在 StartedIDs（不在 blockedIds），mergeQueue 状态为 reworking，
	//    且并发槽位被保留，排队项 US-17 和下游 US-16 均不得提前启动！
	_, midOut := h.do(t, http.MethodGet, "/api/units/"+unitID+"/story-dag", nil, RoleBA)
	midBatch := midOut["batch"].(map[string]any)
	startedRaw, _ := midBatch["startedIds"].([]any)
	blockedRaw, _ := midBatch["blockedIds"].([]any)
	if len(startedRaw) != 1 || startedRaw[0] != "US-15" {
		t.Fatalf("自动修复期间 US-15 必须保留在 startedIds，实际 %v", midBatch)
	}
	if len(blockedRaw) != 0 {
		t.Fatalf("自动修复期间绝不可将 US-15 提前移入 blockedIds，实际 %v", midBatch)
	}
	if midBatch["status"] != BatchStatusRunning {
		t.Fatalf("自动修复期间批次应保持 running，实际 %v", midBatch["status"])
	}
	e15Mid, ok := mq.GetEntry(unitID, "US-15")
	if !ok || e15Mid.Status != MergeStatusReworking || !strings.Contains(e15Mid.Error, "1/3") {
		t.Fatalf("自动修复期间 mergeQueue 中 US-15 应为 reworking 且带轮次提示，实际 %+v", e15Mid)
	}
	mu.Lock()
	midStarted := append([]string(nil), started...)
	mu.Unlock()
	if len(midStarted) != 1 || midStarted[0] != "US-15" {
		t.Fatalf("自动修复期间槽位应保持占用，不得提前启动 US-16/US-17，实际 %v", midStarted)
	}

	// 4. 放行自动修复完成（落 CODE 1.0.2 + verified）→ 自动推进 reworking -> queued -> merged 并唤醒下游 US-16！
	close(finishRework)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e15, ok := mq.GetEntry(unitID, "US-15")
		mu.Lock()
		has16 := slices.Contains(started, "US-16")
		mu.Unlock()
		if ok && e15.Status == MergeStatusMerged && has16 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	e15Final, ok := mq.GetEntry(unitID, "US-15")
	if !ok || e15Final.Status != MergeStatusMerged || e15Final.PRNumber == 0 || e15Final.MergeCommitSHA == "" {
		t.Fatalf("修复通过后 US-15 应自动进入 Merge Queue 并合入 main，实际 %+v", e15Final)
	}
	// 核对修复后的新代码文件已同步进远端 main 并被依赖它的下游 US-16 工作树读取到。
	mu.Lock()
	gotStarted := append([]string(nil), started...)
	mu.Unlock()
	if !slices.Contains(gotStarted, "US-16") {
		t.Fatalf("US-15 合入 main 后应唤醒依赖它的下游 US-16，实际 started=%v", gotStarted)
	}
	// 验证下游 US-16 的 worktree 基于最新 main 创建，包含自动修复并合入 main 的最新代码（非首轮坏代码）。
	wt16, ok := mq.GetEntry(unitID, "US-16")
	if !ok || wt16.WorktreePath == "" {
		t.Fatalf("被唤醒的 US-16 应拥有基于最新 main 的隔离 worktree，实际 %+v", wt16)
	}
	rawFile, err := os.ReadFile(filepath.Join(wt16.WorktreePath, "internal/core/reworked.go"))
	if err != nil || !strings.Contains(string(rawFile), "return true") {
		t.Fatalf("下游 worktree 应包含自动修复并合入 main 的最新代码，err=%v content=%q", err, string(rawFile))
	}
}

// TestStoryDAGUnattendedExhaustedMovesToBlockedAndWakesQueued 验证 DAG 批次中自动修复耗尽 3 轮仍未通过后：
// 1) 停止自动触发并落「已达 3 轮上限」注记；
// 2) 将该 Story 从 StartedIDs 移入 blockedIds，mergeQueue 状态从 reworking 转为 failed；
// 3) 释放并发槽位唤醒独立排队项 US-43，同时保持依赖受阻项 US-41 的 US-44 不被唤醒。
func TestStoryDAGUnattendedExhaustedMovesToBlockedAndWakesQueued(t *testing.T) {
	const unitID = "dagexhaust"
	h := setupDAGUnit(t, unitID)
	appendDAGStory(t, h, unitID, "US-41", "上游核心任务", nil, nil)
	appendDAGStory(t, h, unitID, "US-42", "并行独立任务", nil, nil)
	appendDAGStory(t, h, unitID, "US-43", "排队独立任务", nil, nil)
	appendDAGStory(t, h, unitID, "US-44", "依赖 US-41 的下游", []string{"US-41"}, nil)

	var (
		mu      sync.Mutex
		started []string
	)
	h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
		mu.Lock()
		started = append(started, req.StoryID)
		mu.Unlock()
		return nil
	})

	// 模拟已自动执行完 3 轮且均未通过（通过 launcher 快速退出并产出新版本推进至上限）。
	roundDone := make(chan int, 6)
	h.bff.SetAutoReworkLauncher(func(pbc, id, _ string, startRound int) {
		nextVer := fmt.Sprintf("1.0.%d", startRound+1)
		_, _ = h.st.Append(context.Background(), pbc, store.FactArtifactDrafted, "ai:test", domain.Version{
			T: domain.Code, V: nextVer, At: "12-12 12:00", By: "x-fe", Source: domain.SourceAIRework, St: domain.StDraft,
			Files: map[string]string{"main.go": fmt.Sprintf("package main\nfunc r() int { return %d }\n", startRound)},
		})
		_, _ = h.st.Append(context.Background(), pbc, store.FactItemNote, "system", store.ItemNote{
			ID: id, Kind: "system", Action: "ai_rework_patched", Stage: "implement",
			Text: fmt.Sprintf("第 %d 轮补丁", startRound), By: "x-fe",
		})
		_, _ = h.st.Append(context.Background(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
			"id": id, "reason": fmt.Sprintf("第 %d 轮 AI 复审仍未通过", startRound), "by": "ai-reviewer",
		})
		h.bff.clearReworkState(pbc, id)
		roundDone <- startRound
	})

	r, _ := h.do(t, http.MethodPost, "/api/units/"+unitID+"/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-41", "US-42", "US-43", "US-44"},
		"maxParallel": 2,
	}, RoleDA)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("启动批次失败：%d", r.StatusCode)
	}

	if _, err := h.st.Append(t.Context(), unitID, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-12 11:55", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc r() int { return 0 }\n"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": "US-41", "reason": "初始 AI 评审需修改", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}

	// 依次自动跑完第 1、2、3 轮。
	for expected := 1; expected <= 3; expected++ {
		select {
		case got := <-roundDone:
			if got != expected {
				t.Fatalf("期望完成第 %d 轮，实际第 %d 轮", expected, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("等待第 %d 轮自动修复完成超时", expected)
		}
		if expected < 3 {
			h.bff.publish(unitID, "item.blocked", map[string]any{"id": "US-41"})
		}
	}

	// 第 3 轮结束后触发对账：此时已达 3 轮上限，US-41 应移入 blockedIds，释放槽位唤醒 US-43，但不唤醒 US-44。
	deadline := time.Now().Add(5 * time.Second)
	var finalOut map[string]any
	for time.Now().Before(deadline) {
		_, finalOut = h.do(t, http.MethodGet, "/api/units/"+unitID+"/story-dag", nil, RoleBA)
		b := finalOut["batch"].(map[string]any)
		blockedRaw, _ := b["blockedIds"].([]any)
		if len(blockedRaw) == 1 && blockedRaw[0] == "US-41" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	batchMap := finalOut["batch"].(map[string]any)
	blockedRaw, _ := batchMap["blockedIds"].([]any)
	if len(blockedRaw) != 1 || blockedRaw[0] != "US-41" {
		t.Fatalf("3 轮自动修复耗尽后 US-41 应移入 blockedIds，实际 %v", batchMap)
	}
	mu.Lock()
	gotStarted := append([]string(nil), started...)
	mu.Unlock()
	if !slices.Contains(gotStarted, "US-43") {
		t.Fatalf("US-41 耗尽 3 轮释放槽位后应唤醒独立排队项 US-43，实际 %v", gotStarted)
	}
	if slices.Contains(gotStarted, "US-44") {
		t.Fatalf("依赖受阻项 US-41 的 US-44 不得被唤醒，实际 %v", gotStarted)
	}
	mq := h.bff.ensureMergeQueue()
	if e41, ok := mq.GetEntry(unitID, "US-41"); !ok || e41.Status != MergeStatusFailed {
		t.Fatalf("US-41 耗尽 3 轮后 mergeQueue 应转为 failed，实际 %+v", e41)
	}
}
