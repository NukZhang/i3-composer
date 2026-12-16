package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func seedAllPlatformWorkersForDispatch(t *testing.T, st *store.Store) {
	t.Helper()
	for _, id := range domain.PlatformWorkerIDs {
		a := goodAgent()
		a.ID = id
		a.Name = platformWorkerDisplayName(id)
		a.Spe = "平台员工-" + id
		seedAgent(t, st, a, 0, 0)
	}
}

func fetchWorkerActivityItem(t *testing.T, h *harness, agentID string) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/workers/activity", nil, RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workers/activity HTTP %d: %v", resp.StatusCode, out)
	}
	items, _ := out["items"].([]any)
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		if it["agentId"] == agentID {
			return it
		}
	}
	t.Fatalf("GET /api/workers/activity 响应中缺少 %s：%v", agentID, out)
	return nil
}

// TestWorkerPipelineReviewerConfigActivityAndDisabledBlock 验证 x-reviewer 独立配置生效、
// 实时活跃任务上报、累计统计递增以及停用拦截（#IL2BZ4）。
func TestWorkerPipelineReviewerConfigActivityAndDisabledBlock(t *testing.T) {
	const pbc, itemID = "pbc-rev-cfg", "US-01"
	h := setupUnattendedStoryFixture(t, pbc, itemID)
	seedAllPlatformWorkersForDispatch(t, h.st)

	var (
		mu             sync.Mutex
		seenModels     []string
		seenSystems    []string
		liveSnap       map[string]any
		upstreamCalled atomic.Int32
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled.Add(1)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sys := ""
		if len(req.Messages) > 0 {
			sys = req.Messages[0].Content
		}
		snap := fetchWorkerActivityItem(t, h, "x-reviewer")
		mu.Lock()
		seenModels = append(seenModels, req.Model)
		seenSystems = append(seenSystems, sys)
		liveSnap = snap
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-x-reviewer",
			"model": req.Model,
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "## 1. 评审结论\n结论：通过。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"评审通过\"} -->",
				},
			}},
			"usage": map[string]any{"total_tokens": 150},
		})
	}))
	t.Cleanup(mockLLM.Close)
	prepareWorkerHarness(t, h, mockLLM.URL)

	// 1. 修改 x-reviewer 的模型覆盖、补充提示词与严格模式。
	rPatch, patchOut := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
		"modelOverride":     "reviewer-deep-r1",
		"systemPromptExtra": "必须逐行核查越权鉴权与 SQL 迁移幂等性",
		"reviewStrictness":  "strict",
	}, RoleSA)
	if rPatch.StatusCode != http.StatusOK {
		t.Fatalf("PATCH x-reviewer config HTTP %d: %v", rPatch.StatusCode, patchOut)
	}

	// 2. 通过 HTTP 触发 AI 代码评审，校验模型覆盖、严格模式指令、补充提示词与实时活跃任务。
	rRev, revOut := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "ai_review",
	}, RoleDA)
	if rRev.StatusCode != http.StatusOK {
		t.Fatalf("ai_review HTTP %d: %v", rRev.StatusCode, revOut)
	}

	mu.Lock()
	if len(seenModels) != 1 || seenModels[0] != "reviewer-deep-r1" {
		t.Fatalf("期望上游收到覆盖模型 reviewer-deep-r1，实际 %v", seenModels)
	}
	if !strings.Contains(seenSystems[0], "严格模式（strict）") || !strings.Contains(seenSystems[0], "必须逐行核查越权鉴权与 SQL 迁移幂等性") {
		t.Fatalf("系统提示词缺少严格度指令或补充提示词：%q", seenSystems[0])
	}
	if liveSnap == nil || liveSnap["running"] != true || liveSnap["activeCount"] != float64(1) {
		t.Fatalf("执行期间 GET /api/workers/activity 中 x-reviewer 应为 running=true 且 activeCount=1：%v", liveSnap)
	}
	activeTasks, _ := liveSnap["activeTasks"].([]any)
	if len(activeTasks) != 1 {
		t.Fatalf("期望 1 条活跃任务，实际 %v", activeTasks)
	}
	task0, _ := activeTasks[0].(map[string]any)
	if task0["unit"] != pbc || task0["storyId"] != itemID || task0["stage"] != "AI 代码评审" || task0["model"] != "reviewer-deep-r1" {
		t.Fatalf("活跃任务元信息不符：%v", task0)
	}
	mu.Unlock()

	if h.bff.WorkerModel.Name() != "test-model" {
		t.Fatalf("全局 WorkerModel 不得被单次覆盖污染，实际 %q", h.bff.WorkerModel.Name())
	}

	// 3. 结束后活跃态清零，统计准确递增。
	after := fetchWorkerActivityItem(t, h, "x-reviewer")
	if after["running"] != false || after["activeCount"] != float64(0) {
		t.Fatalf("结束后 x-reviewer 应为空闲：%v", after)
	}
	stats, _ := after["stats"].(map[string]any)
	if stats["totalRuns"] != float64(1) || stats["successRuns"] != float64(1) || stats["totalTokens"] != float64(150) {
		t.Fatalf("x-reviewer 统计不符：%v", stats)
	}

	// 4. 切换为 relaxed 并通过 SpecKitRunner.GenerateReview 校验同样生效。
	if r2, _ := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
		"reviewStrictness": "relaxed",
	}, RoleSA); r2.StatusCode != http.StatusOK {
		t.Fatalf("切换 relaxed 失败 HTTP %d", r2.StatusCode)
	}
	if _, err := h.bff.SpecKitRunner().GenerateReview(t.Context(), pbc, itemID, nil); err != nil {
		t.Fatalf("SpecKitRunner.GenerateReview 失败：%v", err)
	}
	mu.Lock()
	lastSys := seenSystems[len(seenSystems)-1]
	mu.Unlock()
	if !strings.Contains(lastSys, "宽松模式（relaxed）") {
		t.Fatalf("SpecKitRunner.GenerateReview 未注入宽松模式指令：%q", lastSys)
	}
	after2 := fetchWorkerActivityItem(t, h, "x-reviewer")
	stats2, _ := after2["stats"].(map[string]any)
	if stats2["totalRuns"] != float64(2) || stats2["totalTokens"] != float64(300) {
		t.Fatalf("第二次评审后统计应累计：totalRuns=2 totalTokens=300，实际 %v", stats2)
	}

	// 5. 停用 x-reviewer 后，HTTP ai_review 与 SpecKitRunner.GenerateReview 均被清晰拦截且不再调模型。
	callsBeforeDisable := upstreamCalled.Load()
	if rOff, _ := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
		"enabled": false,
	}, RoleSA); rOff.StatusCode != http.StatusOK {
		t.Fatalf("停用 x-reviewer 失败 HTTP %d", rOff.StatusCode)
	}
	rBlocked, blockedOut := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "ai_review",
	}, RoleDA)
	if rBlocked.StatusCode != http.StatusBadRequest {
		t.Fatalf("停用 x-reviewer 后 ai_review 应返回 400，实际 %d: %v", rBlocked.StatusCode, blockedOut)
	}
	errMsg := fmt.Sprint(blockedOut["error"])
	if !strings.Contains(errMsg, "x-reviewer") || !strings.Contains(errMsg, "Agent 工厂") {
		t.Fatalf("停用提示信息不够清晰：%q", errMsg)
	}
	if _, err := h.bff.SpecKitRunner().GenerateReview(t.Context(), pbc, itemID, nil); !errors.Is(err, ErrWorkerDisabled) {
		t.Fatalf("停用 x-reviewer 后 GenerateReview 应返回 ErrWorkerDisabled，实际 %v", err)
	}
	if upstreamCalled.Load() != callsBeforeDisable {
		t.Fatalf("停用后不应再调用上游模型：before=%d after=%d", callsBeforeDisable, upstreamCalled.Load())
	}
}

// TestWorkerPipelineFEAutoReworkMaxRoundsAndConfig 验证 x-fe 的 maxReworkRounds=2 真实熔断收口，
// 且模型覆盖与补充系统提示词均来自 x-fe 配置（#IL2BZ4）。
func TestWorkerPipelineFEAutoReworkMaxRoundsAndConfig(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
	})

	const pbc, itemID = "pbc-fe-maxr", "US-22"
	h := setupUnattendedStoryFixture(t, pbc, itemID)
	seedAllPlatformWorkersForDispatch(t, h.st)

	var (
		mu          sync.Mutex
		feModels    []string
		feSystems   []string
		codingRound int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		if len(req.Messages) > 0 {
			sys = req.Messages[0].Content
		}
		mu.Lock()
		codingRound++
		round := codingRound
		feModels = append(feModels, req.Model)
		feSystems = append(feSystems, sys)
		mu.Unlock()

		reply := fmt.Sprintf("===FILE: main.go===\npackage main\nfunc round() int { return %d }\n===END_FILE===", round)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    fmt.Sprintf("req-fe-rework-%d", round),
			"model": req.Model,
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
			}},
			"usage": map[string]any{"total_tokens": 90},
		})
	}))
	t.Cleanup(mockLLM.Close)
	prepareWorkerHarness(t, h, mockLLM.URL)

	// 配置 x-fe：maxReworkRounds=2、独立模型覆盖与补充系统提示词。
	rPatch, patchOut := h.do(t, http.MethodPatch, "/api/workers/x-fe/config", map[string]any{
		"modelOverride":     "fe-coder-v2",
		"systemPromptExtra": "整改补丁严禁破坏既有接口签名",
		"maxReworkRounds":   2,
	}, RoleSA)
	if rPatch.StatusCode != http.StatusOK {
		t.Fatalf("PATCH x-fe config HTTP %d: %v", rPatch.StatusCode, patchOut)
	}

	// 模拟每次交付流水线运行后，内置评审始终返回 changes_requested，验证第 2 轮后熔断收口而非跑第 3 轮。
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
					_, _ = h.st.Append(context.Background(), pbc, store.FactItemNote, "ai:rev-model", store.ItemNote{
						ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "rev-model",
						Text: fmt.Sprintf("## 1. 评审结论\n结论：需修改。第 %d 轮仍有阻塞缺陷。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"第%d轮仍有阻塞缺陷\"} -->", simRound, simRound),
					})
					_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
						"id": itemID, "step": 4, "k": "review", "st": "blocked", "at": "12-12 10:11",
					})
					_, _ = h.st.Append(context.Background(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
						"id": itemID, "reason": fmt.Sprintf("AI 评审第 %d 轮需修改", simRound), "by": "ai-reviewer",
					})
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

	if _, err := h.st.Append(t.Context(), pbc, store.FactItemRunStarted, "DA", map[string]any{"id": itemID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemNote, "ai:rev-model", store.ItemNote{
		ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "rev-model",
		Text: "## 1. 评审结论\n结论：需修改。首轮发现缺陷。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"首轮发现缺陷\"} -->",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "首轮发现缺陷", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}
	h.bff.publish(pbc, "item.blocked", map[string]any{"id": itemID, "reason": "首轮发现缺陷"})

	select {
	case res := <-doneCh:
		if res.err != nil || res.rounds != 2 || res.verdict != "changes_requested" {
			t.Fatalf("期望在配置上限 2 轮后熔断收口，实际 rounds=%d verdict=%q err=%v", res.rounds, res.verdict, res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待 x-fe 自动修复第 2 轮熔断超时")
	}

	mu.Lock()
	if codingRound != 2 {
		t.Fatalf("期望最多执行 2 轮修复，实际 %d 轮", codingRound)
	}
	for i := 0; i < len(feModels); i++ {
		if feModels[i] != "fe-coder-v2" {
			t.Fatalf("第 %d 轮 x-fe 应使用覆盖模型 fe-coder-v2，实际 %q", i+1, feModels[i])
		}
		if !strings.Contains(feSystems[i], "整改补丁严禁破坏既有接口签名") {
			t.Fatalf("第 %d 轮 x-fe 系统提示词缺少补充指令：%q", i+1, feSystems[i])
		}
	}
	mu.Unlock()

	facts, err := h.st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	hasLimitNote := false
	for _, n := range v.Items[itemID].Notes {
		if n.Action == "ai_rework_limit" && strings.Contains(n.Text, "2 轮上限") {
			hasLimitNote = true
		}
	}
	if !hasLimitNote {
		t.Fatalf("账本应记录 2 轮上限熔断说明，实际 notes=%+v", v.Items[itemID].Notes)
	}

	feAct := fetchWorkerActivityItem(t, h, "x-fe")
	if feAct["running"] != false || feAct["activeCount"] != float64(0) {
		t.Fatalf("结束后 x-fe 应为空闲：%v", feAct)
	}
	feStats, _ := feAct["stats"].(map[string]any)
	if feStats["totalRuns"] != float64(2) || feStats["successRuns"] != float64(2) || feStats["totalTokens"] != float64(180) {
		t.Fatalf("x-fe 累计统计不符：%v", feStats)
	}

	// 停用 x-fe 后，ai_plan 与 ai_rework 均被明确拦截。
	if rOff, _ := h.do(t, http.MethodPatch, "/api/workers/x-fe/config", map[string]any{"enabled": false}, RoleSA); rOff.StatusCode != http.StatusOK {
		t.Fatalf("停用 x-fe 失败 HTTP %d", rOff.StatusCode)
	}
	if rPlan, outPlan := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{"action": "ai_plan"}, RoleDA); rPlan.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outPlan["error"]), "x-fe") {
		t.Fatalf("停用 x-fe 后 ai_plan 应返回 400 且指明 x-fe：HTTP %d %v", rPlan.StatusCode, outPlan)
	}
	if rRework, outRework := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{"action": "ai_rework"}, RoleDA); rRework.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outRework["error"]), "x-fe") {
		t.Fatalf("停用 x-fe 后 ai_rework 应返回 400 且指明 x-fe：HTTP %d %v", rRework.StatusCode, outRework)
	}
}

// TestWorkerPipelineBASpecifyClarifyAndDisabledBlock 验证 x-ba 在 Specify/Clarify 路径上的
// 配置生效、活跃任务追踪与停用拦截（#IL2BZ4）。
func TestWorkerPipelineBASpecifyClarifyAndDisabledBlock(t *testing.T) {
	const pbc, itemID = "pbc-ba-spec", "US-05"
	h := setupUnattendedStoryFixture(t, pbc, itemID)
	seedAllPlatformWorkersForDispatch(t, h.st)

	var (
		mu         sync.Mutex
		seenModel  string
		seenSystem string
		liveSnap   map[string]any
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		snap := fetchWorkerActivityItem(t, h, "x-ba")
		mu.Lock()
		seenModel = req.Model
		if len(req.Messages) > 0 {
			seenSystem = req.Messages[0].Content
		}
		liveSnap = snap
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-x-ba",
			"model": req.Model,
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "## 1. 业务目标\n明确目标。\n## 4. 待澄清问题\n1. 是否需要审批流？"},
			}},
			"usage": map[string]any{"total_tokens": 75},
		})
	}))
	t.Cleanup(mockLLM.Close)
	prepareWorkerHarness(t, h, mockLLM.URL)

	if rPatch, _ := h.do(t, http.MethodPatch, "/api/workers/x-ba/config", map[string]any{
		"modelOverride":     "ba-analyst-v1",
		"systemPromptExtra": "必须附带异常分支与边界条件矩阵",
	}, RoleSA); rPatch.StatusCode != http.StatusOK {
		t.Fatalf("PATCH x-ba config 失败 HTTP %d", rPatch.StatusCode)
	}

	// 1. Specify（HTTP ai_specify）
	rSpec, specOut := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "ai_specify",
	}, RoleBA)
	if rSpec.StatusCode != http.StatusOK {
		t.Fatalf("ai_specify 失败 HTTP %d: %v", rSpec.StatusCode, specOut)
	}
	mu.Lock()
	if seenModel != "ba-analyst-v1" || !strings.Contains(seenSystem, "必须附带异常分支与边界条件矩阵") {
		t.Fatalf("x-ba 模型覆盖或补充提示词未生效：model=%q sys=%q", seenModel, seenSystem)
	}
	if liveSnap == nil || liveSnap["running"] != true {
		t.Fatalf("Specify 期间 x-ba 应为 running=true：%v", liveSnap)
	}
	mu.Unlock()

	// 2. Clarify（HTTP clarify_answer）
	rClarify, clarifyOut := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "clarify_answer",
		"text":   "需要两级审批流。",
	}, RoleBA)
	if rClarify.StatusCode != http.StatusOK {
		t.Fatalf("clarify_answer 失败 HTTP %d: %v", rClarify.StatusCode, clarifyOut)
	}
	baAfter := fetchWorkerActivityItem(t, h, "x-ba")
	baStats, _ := baAfter["stats"].(map[string]any)
	if baStats["totalRuns"] != float64(2) || baStats["totalTokens"] != float64(75) {
		t.Fatalf("x-ba 统计应记录 Specify(75 tokens) + Clarify(0 tokens)：%v", baStats)
	}

	// 3. 停用 x-ba 后拦截 Specify、Clarify 与 wf.SpecClarify。
	if rOff, _ := h.do(t, http.MethodPatch, "/api/workers/x-ba/config", map[string]any{"enabled": false}, RoleSA); rOff.StatusCode != http.StatusOK {
		t.Fatalf("停用 x-ba 失败 HTTP %d", rOff.StatusCode)
	}
	if rBlk, outBlk := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{"action": "ai_specify"}, RoleBA); rBlk.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outBlk["error"]), "x-ba") {
		t.Fatalf("停用 x-ba 后 ai_specify 应返回 400：HTTP %d %v", rBlk.StatusCode, outBlk)
	}
	if rBlk2, outBlk2 := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{"action": "clarify_answer", "text": "补充"}, RoleBA); rBlk2.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outBlk2["error"]), "x-ba") {
		t.Fatalf("停用 x-ba 后 clarify_answer 应返回 400：HTTP %d %v", rBlk2.StatusCode, outBlk2)
	}
	if _, err := h.bff.SpecKitRunner().GenerateSpec(t.Context(), pbc, itemID, nil); !errors.Is(err, ErrWorkerDisabled) {
		t.Fatalf("停用 x-ba 后 GenerateSpec 应返回 ErrWorkerDisabled，实际 %v", err)
	}
}

// TestWorkerPipelineUIPrototypeConfigActivityAndDisabledBlock 验证 x-ui 在原型生成任务与
// 流水线原型阶段上的配置生效、活跃任务上报与停用拦截（#IL2BZ4）。
func TestWorkerPipelineUIPrototypeConfigActivityAndDisabledBlock(t *testing.T) {
	const pbc, itemID = "pbc-ui-proto", "US-06"
	h := setupUnattendedStoryFixture(t, pbc, itemID)
	seedAllPlatformWorkersForDispatch(t, h.st)

	var (
		mu         sync.Mutex
		seenModel  string
		seenSystem string
		liveSnap   map[string]any
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		snap := fetchWorkerActivityItem(t, h, "x-ui")
		mu.Lock()
		seenModel = req.Model
		if len(req.Messages) > 0 {
			seenSystem = req.Messages[0].Content
		}
		liveSnap = snap
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-x-ui",
			"model": req.Model,
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "## 页面与状态\n已生成原型草稿。"},
			}},
			"usage": map[string]any{"total_tokens": 64},
		})
	}))
	t.Cleanup(mockLLM.Close)
	prepareWorkerHarness(t, h, mockLLM.URL)

	if rPatch, _ := h.do(t, http.MethodPatch, "/api/workers/x-ui/config", map[string]any{
		"modelOverride":     "ui-designer-v1",
		"systemPromptExtra": "严格保留既有设计 Token 与暗色主题对比度",
	}, RoleSA); rPatch.StatusCode != http.StatusOK {
		t.Fatalf("PATCH x-ui config 失败 HTTP %d", rPatch.StatusCode)
	}

	// 1. x-ui AI 原型草稿生成
	rWork, workOut := h.do(t, http.MethodPost, "/api/agents/x-ui/work", map[string]any{
		"task": "根据 PRD 生成交互原型页面与状态表",
		"unit": pbc,
	}, RolePA)
	if rWork.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agents/x-ui/work 失败 HTTP %d: %v", rWork.StatusCode, workOut)
	}
	mu.Lock()
	if seenModel != "ui-designer-v1" || !strings.Contains(seenSystem, "严格保留既有设计 Token 与暗色主题对比度") {
		t.Fatalf("x-ui 配置未生效：model=%q sys=%q", seenModel, seenSystem)
	}
	if liveSnap == nil || liveSnap["running"] != true {
		t.Fatalf("x-ui 执行期间应为 running=true：%v", liveSnap)
	}
	mu.Unlock()

	// 2. 流水线 GenArtifacts 生成 domain.Proto 归口 x-ui（通过 WorkerStageHook）
	acts := &wf.Activities{D: wf.Deps{Log: h.st, SpecKit: h.bff.SpecKitRunner()}}
	genRes, err := acts.GenArtifacts(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: itemID, PBC: pbc, Title: "新增原型界面", Type: "功能"},
		Step:  0,
		OpID:  "op-gen-proto-1",
	})
	if err != nil || !genRes.OK {
		t.Fatalf("GenArtifacts 失败：res=%+v err=%v", genRes, err)
	}
	uiAfter := fetchWorkerActivityItem(t, h, "x-ui")
	uiStats, _ := uiAfter["stats"].(map[string]any)
	if uiStats["totalRuns"].(float64) < 2 || uiStats["totalTokens"] != float64(64) {
		t.Fatalf("x-ui 统计应包含手动原型生成 + 流水线原型阶段：%v", uiStats)
	}

	// 3. 停用 x-ui 后，手动入口与流水线原型生成均被拦截。
	if rOff, _ := h.do(t, http.MethodPatch, "/api/workers/x-ui/config", map[string]any{"enabled": false}, RoleSA); rOff.StatusCode != http.StatusOK {
		t.Fatalf("停用 x-ui 失败 HTTP %d", rOff.StatusCode)
	}
	if rBlk, _ := h.do(t, http.MethodPost, "/api/agents/x-ui/work", map[string]any{"task": "停用后拦截"}, RolePA); rBlk.StatusCode != http.StatusConflict {
		t.Fatalf("停用 x-ui 后手动派发应返回 409，实际 %d", rBlk.StatusCode)
	}
	blockedGen, err := acts.GenArtifacts(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: itemID, PBC: pbc, Title: "再次生成原型", Type: "功能"},
		Step:  0,
		OpID:  "op-gen-proto-2",
	})
	if err != nil || blockedGen.OK || !strings.Contains(blockedGen.Detail, "x-ui") {
		t.Fatalf("停用 x-ui 后 GenArtifacts 生成原型应受控阻断并指明 x-ui：res=%+v err=%v", blockedGen, err)
	}
}

// TestWorkerPipelineQAVerifyAIAndTestStageAttribution 验证 x-qa 在验证页 AI 预审与
// 交付流水线测试阶段的配置生效、活跃任务追踪与停用拦截（#IL2BZ4）。
func TestWorkerPipelineQAVerifyAIAndTestStageAttribution(t *testing.T) {
	prevHook := onCheckAIReviewDone
	doneCh := make(chan error, 1)
	onCheckAIReviewDone = func(_, _ string, _, _ int, err error) {
		doneCh <- err
	}
	t.Cleanup(func() { onCheckAIReviewDone = prevHook })

	const pbc, itemID = "pbc-qa-verify", "US-07"
	h := setupUnattendedStoryFixture(t, pbc, itemID)
	seedAllPlatformWorkersForDispatch(t, h.st)

	// 补齐提交与验收清单，便于触发验证页 AI 预审与 wf.Test。
	if _, err := h.st.Append(t.Context(), pbc, store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No:   "1.0.1",
		Tree: domain.Tree{domain.Code: "1.0.1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactCheckDefined, "x-qa", map[string]any{
		"commit": "1.0.1",
		"items": []domain.Check{
			{ID: "AT-ORD-01", N: "下单落库", G: "存在商品", W: "提交订单", T: "订单落库可查"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		seenModel  string
		seenSystem string
		liveSnap   map[string]any
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		snap := fetchWorkerActivityItem(t, h, "x-qa")
		mu.Lock()
		seenModel = req.Model
		if len(req.Messages) > 0 {
			seenSystem = req.Messages[0].Content
		}
		liveSnap = snap
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-x-qa",
			"model": req.Model,
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": `[{"id":"AT-ORD-01","verdict":"pass","reason":"核心逻辑完备","evidence":"main.go round()"}]`,
				},
			}},
			"usage": map[string]any{"total_tokens": 110},
		})
	}))
	t.Cleanup(mockLLM.Close)
	prepareWorkerHarness(t, h, mockLLM.URL)

	if rPatch, _ := h.do(t, http.MethodPatch, "/api/workers/x-qa/config", map[string]any{
		"modelOverride":     "qa-verifier-v1",
		"systemPromptExtra": "严禁忽略空证据的通过断言",
	}, RoleSA); rPatch.StatusCode != http.StatusOK {
		t.Fatalf("PATCH x-qa config 失败 HTTP %d", rPatch.StatusCode)
	}

	// 1. 验证页 AI 预审
	rStart, startOut := h.do(t, http.MethodPost, "/api/checks/ai-review?pbc="+pbc, map[string]any{
		"commit": "1.0.1",
	}, RolePA)
	if rStart.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/checks/ai-review 失败 HTTP %d: %v", rStart.StatusCode, startOut)
	}
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("验证页 AI 预审失败：%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待验证页 AI 预审超时")
	}

	mu.Lock()
	if seenModel != "qa-verifier-v1" || !strings.Contains(seenSystem, "严禁忽略空证据的通过断言") {
		t.Fatalf("x-qa 模型或补充提示词未生效：model=%q sys=%q", seenModel, seenSystem)
	}
	if liveSnap == nil || liveSnap["running"] != true {
		t.Fatalf("预审期间 x-qa 应为 running=true：%v", liveSnap)
	}
	mu.Unlock()

	// 2. 交付流水线 Test 阶段（非 LLM，tokens=0）归口 x-qa
	acts := &wf.Activities{D: wf.Deps{Log: h.st, SpecKit: h.bff.SpecKitRunner()}}
	testRes, err := acts.Test(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: itemID, PBC: pbc, Title: "测试归口"},
		Step:  3,
		OpID:  "op-test-qa-1",
	})
	if err != nil || !testRes.OK {
		t.Fatalf("wf.Test 失败：res=%+v err=%v", testRes, err)
	}
	qaAfter := fetchWorkerActivityItem(t, h, "x-qa")
	qaStats, _ := qaAfter["stats"].(map[string]any)
	if qaStats["totalRuns"] != float64(2) || qaStats["successRuns"] != float64(2) || qaStats["totalTokens"] != float64(110) {
		t.Fatalf("x-qa 统计应包含验证页预审(110 tokens) + 流水线测试(0 tokens)：%v", qaStats)
	}

	// 3. 停用 x-qa 后，验证页 AI 预审与流水线测试均被拦截。
	if rOff, _ := h.do(t, http.MethodPatch, "/api/workers/x-qa/config", map[string]any{"enabled": false}, RoleSA); rOff.StatusCode != http.StatusOK {
		t.Fatalf("停用 x-qa 失败 HTTP %d", rOff.StatusCode)
	}
	if rBlk, outBlk := h.do(t, http.MethodPost, "/api/checks/ai-review?pbc="+pbc, map[string]any{"commit": "1.0.1"}, RolePA); rBlk.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outBlk["error"]), "x-qa") {
		t.Fatalf("停用 x-qa 后 /api/checks/ai-review 应返回 400 并指明 x-qa：HTTP %d %v", rBlk.StatusCode, outBlk)
	}
	testBlocked, err := acts.Test(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: itemID, PBC: pbc, Title: "停用后测试"},
		Step:  3,
		OpID:  "op-test-qa-2",
	})
	if err != nil || testBlocked.OK || !strings.Contains(testBlocked.Detail, "x-qa") {
		t.Fatalf("停用 x-qa 后 wf.Test 应受控阻断并指明 x-qa：res=%+v err=%v", testBlocked, err)
	}
}

// TestWorkerPipelineOpsMergeQueueSITAndBuildStageAttribution 验证 x-ops 在 Merge Queue、
// SIT 发布与交付流水线构建产物阶段上的活跃任务追踪、统计累加与停用拦截（#IL2BZ4）。
func TestWorkerPipelineOpsMergeQueueSITAndBuildStageAttribution(t *testing.T) {
	const (
		projID = "p-ops"
		unitID = "pbc-ops-unit"
		imgDig = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	h := newHarness(t)
	seedAllPlatformWorkersForDispatch(t, h.st)
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": projID, "name": "运维归口测试项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: "运维测试单元", Kind: "pbc", Proj: projID,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Merge Queue 合入归口 x-ops：运行期间活跃态可见，结束后累计成功次数。
	wt := &fakeStoryWorktree{}
	mockSCM := newFakeStorySCM()
	var mqLiveSnap map[string]any
	wt.rebaseFn = func(_ context.Context, _ gitwt.RepoConfig, _ string) (gitwt.RebaseResult, error) {
		mqLiveSnap = fetchWorkerActivityItem(t, h, "x-ops")
		return gitwt.RebaseResult{Rebased: true, BaseSHA: "base-1", HeadSHA: "head-1", AheadCount: 1}, nil
	}
	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wt,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, uid string) (unitGitTarget, bool, error) {
			return testUnitGitTarget(uid), true, nil
		},
	})
	h.bff.ConfigureStoryDAGHooks(mq, nil)

	entry, _, err := mq.EnqueueAndProcess(t.Context(), MergeEnqueueRequest{
		UnitID:       unitID,
		StoryID:      "US-41",
		Title:        "测试合入归口",
		WorktreePath: "/fake/wt/" + unitID + "/US-41",
	})
	if err != nil || entry.Status != MergeStatusMerged {
		t.Fatalf("Merge Queue 应成功合入：entry=%+v err=%v", entry, err)
	}
	if mqLiveSnap == nil || mqLiveSnap["running"] != true {
		t.Fatalf("Merge Queue 合入期间 x-ops 应为 running=true：%v", mqLiveSnap)
	}
	mqTasks, _ := mqLiveSnap["activeTasks"].([]any)
	if len(mqTasks) != 1 || mqTasks[0].(map[string]any)["storyId"] != "US-41" || mqTasks[0].(map[string]any)["stage"] != "Merge Queue 合入" {
		t.Fatalf("Merge Queue 活跃任务信息不符：%v", mqTasks)
	}

	// 2. SSH SIT 发布归口 x-ops：部署期间活跃态可见，结束后累计成功次数。
	healthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitID, "commit": "1.0.1"})
	}))
	t.Cleanup(healthSrv.Close)

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	jarDigest, _, err := pipe.Store.Put([]byte("PK\x03\x04sit-ops-jar"))
	if err != nil {
		t.Fatal(err)
	}
	h.bff.Pipe = pipe

	if _, err := h.st.Append(t.Context(), unitID, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.0", Files: map[string]string{"backend/pom.xml": "<project/>"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.0"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
		"commit": "1.0.1", "digest": jarDigest, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitID, store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1", "digest": jarDigest, "by": "SA",
	}); err != nil {
		t.Fatal(err)
	}

	var sitLiveSnap map[string]any
	h.bff.setSSHTarget(&sshSITTarget{
		env:       "SIT",
		units:     map[string]bool{unitID: true},
		publicURL: healthSrv.URL,
		probeURL:  healthSrv.URL,
		client: &fakeSSHSITClient{
			deployFn: func(_ context.Context, _ deployer.SSHDeployRequest, _ []byte) (deployer.SSHDeployResult, error) {
				sitLiveSnap = fetchWorkerActivityItem(t, h, "x-ops")
				return deployer.SSHDeployResult{ImageDigest: imgDig, URL: healthSrv.URL}, nil
			},
		},
	})

	rRel, relOut := h.do(t, http.MethodPost, "/api/projects/"+projID+"/orch/release", map[string]any{
		"env":   "SIT",
		"mode":  "full",
		"units": []string{unitID},
	}, RoleSA)
	if rRel.StatusCode != http.StatusCreated {
		t.Fatalf("SSH SIT 发布失败 HTTP %d: %v", rRel.StatusCode, relOut)
	}
	if sitLiveSnap == nil || sitLiveSnap["running"] != true {
		t.Fatalf("SIT 发布期间 x-ops 应为 running=true：%v", sitLiveSnap)
	}
	sitTasks, _ := sitLiveSnap["activeTasks"].([]any)
	if len(sitTasks) != 1 || sitTasks[0].(map[string]any)["stage"] != "SIT 发布" {
		t.Fatalf("SIT 发布活跃任务信息不符：%v", sitTasks)
	}

	opsAfter := fetchWorkerActivityItem(t, h, "x-ops")
	opsStats, _ := opsAfter["stats"].(map[string]any)
	if opsStats["totalRuns"] != float64(2) || opsStats["successRuns"] != float64(2) {
		t.Fatalf("x-ops 统计应为 2 次成功（Merge Queue + SIT 发布）：%v", opsStats)
	}

	// 3. 停用 x-ops 后：Merge Queue、SIT 发布与 wf.Build 均被清晰拦截。
	if rOff, _ := h.do(t, http.MethodPatch, "/api/workers/x-ops/config", map[string]any{"enabled": false}, RoleSA); rOff.StatusCode != http.StatusOK {
		t.Fatalf("停用 x-ops 失败 HTTP %d", rOff.StatusCode)
	}
	if _, _, mqErr := mq.EnqueueAndProcess(t.Context(), MergeEnqueueRequest{
		UnitID:       unitID,
		StoryID:      "US-42",
		WorktreePath: "/fake/wt/" + unitID + "/US-42",
	}); !errors.Is(mqErr, ErrWorkerDisabled) {
		t.Fatalf("停用 x-ops 后 Merge Queue 应返回 ErrWorkerDisabled，实际 %v", mqErr)
	}
	if rSitBlk, sitBlkOut := h.do(t, http.MethodPost, "/api/projects/"+projID+"/orch/release", map[string]any{
		"env":   "SIT",
		"mode":  "full",
		"units": []string{unitID},
	}, RoleSA); rSitBlk.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(sitBlkOut["error"]), "x-ops") {
		t.Fatalf("停用 x-ops 后 SIT 发布应返回 400 且指明 x-ops：HTTP %d %v", rSitBlk.StatusCode, sitBlkOut)
	}
	acts := &wf.Activities{D: wf.Deps{Log: h.st, SpecKit: h.bff.SpecKitRunner()}}
	buildBlocked, err := acts.Build(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: "US-42", PBC: unitID, Title: "构建归口"},
		Step:  5,
		OpID:  "op-build-ops-1",
	})
	if err != nil || buildBlocked.OK || !strings.Contains(buildBlocked.Detail, "x-ops") {
		t.Fatalf("停用 x-ops 后 wf.Build 应受控阻断并指明 x-ops：res=%+v err=%v", buildBlocked, err)
	}
}

// TestWorkerPipelineConcurrencySerializationAndCrossWorkerNoDeadlock 验证：
//  1. 员工 maxConcurrency=1 时并发发起 2 个任务严格串行排队且结束后零槽位泄漏；
//  2. x-ops（Merge Queue，maxConcurrency=1）内部触发 x-fe（AI 冲突修复，maxConcurrency=1）
//     互持独立信号量、同时活跃可见、不发生死锁且正确落盘修复文件（#IL2BZ4）。
func TestWorkerPipelineConcurrencySerializationAndCrossWorkerNoDeadlock(t *testing.T) {
	t.Run("serial_queue_and_no_slot_leak", func(t *testing.T) {
		const pbc = "pbc-conc"
		h := setupUnattendedStoryFixture(t, pbc, "US-01")
		seedAllPlatformWorkersForDispatch(t, h.st)

		if rPatch, _ := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
			"maxConcurrency": 1,
		}, RoleSA); rPatch.StatusCode != http.StatusOK {
			t.Fatalf("设置 x-reviewer maxConcurrency=1 失败 HTTP %d", rPatch.StatusCode)
		}

		var (
			inFlight atomic.Int32
			peak     atomic.Int32
		)
		mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cur := inFlight.Add(1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
			inFlight.Add(-1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "req-conc",
				"model": "test-model",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": "## 1. 评审结论\n结论：通过。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"ok\"} -->"},
				}},
				"usage": map[string]any{"total_tokens": 20},
			})
		}))
		t.Cleanup(mockLLM.Close)
		prepareWorkerHarness(t, h, mockLLM.URL)

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, errs[idx] = h.bff.SpecKitRunner().GenerateReview(t.Context(), pbc, "US-01", nil)
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("并发任务 %d 失败：%v", i, err)
			}
		}
		if peak.Load() != 1 {
			t.Fatalf("maxConcurrency=1 时峰值并发必须为 1，实际 %d", peak.Load())
		}

		// 验证槽位已完全归还：第 3 次申请可在极短超时内立即获取，无槽位泄漏。
		ctx3, cancel3 := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel3()
		_, finish3, err := h.bff.prepareWorkerRun(ctx3, "x-reviewer", pbc, "US-01", "AI 代码评审", "探活槽位")
		if err != nil {
			t.Fatalf("并发结束后再次申请槽位失败（疑似槽位泄漏）：%v", err)
		}
		finish3(true, 0)
	})

	t.Run("x_ops_invoking_x_fe_conflict_resolver_no_deadlock", func(t *testing.T) {
		const unitID, storyID = "pbc-cross-lock", "US-55"
		h := newHarness(t)
		seedAllPlatformWorkersForDispatch(t, h.st)

		// 故意将 x-ops 与 x-fe 均设为 maxConcurrency=1，验证跨员工嵌套调度不死锁。
		if r1, _ := h.do(t, http.MethodPatch, "/api/workers/x-ops/config", map[string]any{"maxConcurrency": 1}, RoleSA); r1.StatusCode != http.StatusOK {
			t.Fatalf("PATCH x-ops maxConcurrency=1 失败 HTTP %d", r1.StatusCode)
		}
		if r2, _ := h.do(t, http.MethodPatch, "/api/workers/x-fe/config", map[string]any{
			"maxConcurrency":    1,
			"modelOverride":     "fe-conflict-v1",
			"systemPromptExtra": "冲突合并时保留双边全部路由注册",
		}, RoleSA); r2.StatusCode != http.StatusOK {
			t.Fatalf("PATCH x-fe config 失败 HTTP %d", r2.StatusCode)
		}

		worktreeDir := t.TempDir()
		conflictRel := "internal/routes.go"
		conflictAbs := filepath.Join(worktreeDir, filepath.FromSlash(conflictRel))
		if err := os.MkdirAll(filepath.Dir(conflictAbs), 0o755); err != nil {
			t.Fatal(err)
		}
		conflictRaw := "package internal\n<<<<<<< HEAD\nvar routes = []string{\"/a\"}\n=======\nvar routes = []string{\"/b\"}\n>>>>>>> story/US-55\n"
		if err := os.WriteFile(conflictAbs, []byte(conflictRaw), 0o644); err != nil {
			t.Fatal(err)
		}

		var (
			mu           sync.Mutex
			seenModel    string
			seenSystem   string
			opsLiveInFE  map[string]any
			feLiveInFE   map[string]any
		)
		mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model    string `json:"model"`
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			opsSnap := fetchWorkerActivityItem(t, h, "x-ops")
			feSnap := fetchWorkerActivityItem(t, h, "x-fe")
			mu.Lock()
			seenModel = req.Model
			if len(req.Messages) > 0 {
				seenSystem = req.Messages[0].Content
			}
			opsLiveInFE = opsSnap
			feLiveInFE = feSnap
			mu.Unlock()

			reply := "===FILE: internal/routes.go===\npackage internal\nvar routes = []string{\"/a\", \"/b\"}\n===END_FILE==="
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "req-fe-conflict",
				"model": req.Model,
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": reply},
				}},
				"usage": map[string]any{"total_tokens": 135},
			})
		}))
		t.Cleanup(mockLLM.Close)
		prepareWorkerHarness(t, h, mockLLM.URL)

		wt := &fakeStoryWorktree{}
		wt.rebaseFn = func(_ context.Context, _ gitwt.RepoConfig, _ string) (gitwt.RebaseResult, error) {
			return gitwt.RebaseResult{
				HasConflicts: true,
				Conflicts:    []gitwt.ConflictFile{{Path: conflictRel, Content: conflictRaw}},
			}, nil
		}
		mockSCM := newFakeStorySCM()
		mq := NewStoryMergeQueue(MergeQueueDeps{
			Worktree:         wt,
			SCM:              mockSCM,
			ConflictResolver: h.bff.resolveMergeConflictWithAI,
			ResolveRepo: func(_ context.Context, uid string) (unitGitTarget, bool, error) {
				return testUnitGitTarget(uid), true, nil
			},
		})
		h.bff.ConfigureStoryDAGHooks(mq, nil)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		entry, _, err := mq.EnqueueAndProcess(ctx, MergeEnqueueRequest{
			UnitID:       unitID,
			StoryID:      storyID,
			Title:        "并发冲突自动解决",
			WorktreePath: worktreeDir,
		})
		if err != nil || entry.Status != MergeStatusMerged {
			t.Fatalf("x-ops 内调用 x-fe 解决冲突应成功合入且不死锁：entry=%+v err=%v", entry, err)
		}

		// 验证冲突文件已真正被无冲突内容覆盖。
		resolvedBytes, err := os.ReadFile(conflictAbs)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(resolvedBytes), `"/a", "/b"`) || hasGitConflictMarkers(string(resolvedBytes)) {
			t.Fatalf("冲突文件内容不符合预期：%q", string(resolvedBytes))
		}

		mu.Lock()
		if seenModel != "fe-conflict-v1" || !strings.Contains(seenSystem, "冲突合并时保留双边全部路由注册") {
			t.Fatalf("Merge Queue AI 冲突修复未命中 x-fe 配置：model=%q sys=%q", seenModel, seenSystem)
		}
		if opsLiveInFE == nil || opsLiveInFE["running"] != true || feLiveInFE == nil || feLiveInFE["running"] != true {
			t.Fatalf("冲突解决瞬间 x-ops 与 x-fe 应同时为 running=true：ops=%v fe=%v", opsLiveInFE, feLiveInFE)
		}
		mu.Unlock()

		// 结束后双方均释放槽位并记录统计。
		opsAfter := fetchWorkerActivityItem(t, h, "x-ops")
		feAfter := fetchWorkerActivityItem(t, h, "x-fe")
		if opsAfter["activeCount"] != float64(0) || feAfter["activeCount"] != float64(0) {
			t.Fatalf("结束后 x-ops 与 x-fe 槽位应全部归还：ops=%v fe=%v", opsAfter, feAfter)
		}
		if feAfter["stats"].(map[string]any)["totalTokens"] != float64(135) {
			t.Fatalf("x-fe 冲突修复应累加 135 tokens：%v", feAfter["stats"])
		}
	})
}
