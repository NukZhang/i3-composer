package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGetItemExposesLiveReviewStageAndDoingStep(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	const pbc = "pbc-live-rev"
	const itemID = "US-88"

	// 准备单元测试与代码快照，构造一个处于 waiting 态、尚未生成 review.md（review=skipped）的工作项。
	if _, err := h.st.Append(ctx, pbc, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StAccepted, Source: "生成",
		Files: map[string]string{
			"main.go": "package main\nfunc CheckQuota() bool { return true }\n",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactCommitCreated, "i3-pipeline", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1", Tree: map[domain.Artifact]string{domain.Code: "1.0.1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: itemID, Kind: "Story", Title: "配额校验与审计", PBC: pbc,
		Accept: []string{"调用 CheckQuota 时应返回布尔结果"}, Data: []string{"quota_log"},
		AcceptBy: "BA", ComplyBy: "SA",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemRunStarted, "DA", map[string]any{"id": itemID}); err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{"artifacts", "converge", "commit", "test"} {
		if _, err := h.st.Append(ctx, pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
			"id": itemID, "step": i, "k": key, "at": "12-11 21:00",
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 验证运行中刚完成 test 尚未进入 build 时，GET /api/items/{id} 状态节点显示「第 5/7 步 AI 代码评审」。
	respRun, rawRun := h.do(t, http.MethodGet, "/api/items/"+itemID+"?pbc="+pbc, nil, RoleBA)
	if respRun.StatusCode != http.StatusOK {
		t.Fatalf("GET running item = %d %+v", respRun.StatusCode, rawRun)
	}
	var runStatus domain.ItemStatus
	sb, _ := json.Marshal(rawRun["status"])
	_ = json.Unmarshal(sb, &runStatus)
	if !strings.Contains(runStatus.Node, "第 5/7 步 AI 代码评审") {
		t.Fatalf("test 后运行中节点应显示第 5/7 步 AI 代码评审，实际 %q", runStatus.Node)
	}

	// 完成 build 后进入 waiting（历史未生成 review 报告态）。
	if _, err := h.st.Append(ctx, pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
		"id": itemID, "step": 5, "k": "build", "at": "12-11 21:01",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemWaiting, "i3-pipeline", map[string]any{"id": itemID}); err != nil {
		t.Fatal(err)
	}

	// 订阅 SSE 通道，验证 setReviewStage / clearReviewStage 均触发实时推送。
	sseCh := make(chan string, 32)
	h.bff.mu.Lock()
	h.bff.subs[sseCh] = struct{}{}
	h.bff.mu.Unlock()
	defer func() {
		h.bff.mu.Lock()
		delete(h.bff.subs, sseCh)
		h.bff.mu.Unlock()
	}()

	// 构造 2 步查证式 Tool Calling 假模型，在收到第 2 次请求（工具结果回传后）前暂停以便断言中间态。
	step2Entered := make(chan struct{})
	releaseStep2 := make(chan struct{})
	var callMu sync.Mutex
	callNum := 0
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callMu.Lock()
		callNum++
		cur := callNum
		callMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if cur == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "rev-1", "model": "mock-review-model",
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_1", "type": "function",
							"function": map[string]any{
								"name":      "search_code",
								"arguments": `{"query":"CheckQuota"}`,
							},
						}},
					},
				}},
				"usage": map[string]any{"total_tokens": 50},
			})
			return
		}
		close(step2Entered)
		<-releaseStep2
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "rev-2", "model": "mock-review-model",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag）。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"源码核查通过\"} -->",
				},
			}},
			"usage": map[string]any{"total_tokens": 80},
		})
	}))
	defer mockLLM.Close()

	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "mock-review-model")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	// 异步触发手动 AI 代码评审。
	doneCh := make(chan error, 1)
	go func() {
		resp, _ := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
			"action": "ai_review",
		}, RoleBA)
		if resp.StatusCode != http.StatusOK {
			doneCh <- context.DeadlineExceeded
			return
		}
		doneCh <- nil
	}()

	select {
	case <-step2Entered:
	case <-time.After(5 * time.Second):
		t.Fatal("等待 AI 评审工具调用进入第 2 步超时")
	}

	// 运行中断言：GET /api/items/{id} 透出 reviewRunning=true、实时 reviewStage，且 review 步被强制标为 doing。
	respMid, rawMid := h.do(t, http.MethodGet, "/api/items/"+itemID+"?pbc="+pbc, nil, RoleBA)
	if respMid.StatusCode != http.StatusOK {
		t.Fatalf("GET mid review = %d %+v", respMid.StatusCode, rawMid)
	}
	if running, _ := rawMid["reviewRunning"].(bool); !running {
		t.Fatalf("评审运行中应返回 reviewRunning=true，实际 %+v", rawMid["reviewRunning"])
	}
	stageMid, _ := rawMid["reviewStage"].(string)
	if !strings.Contains(stageMid, "AI 代码评审第 1 步") || !strings.Contains(stageMid, "search_code") {
		t.Fatalf("reviewStage 应包含当前工具调用进度，实际 %q", stageMid)
	}
	var midGuidance domain.ItemGuidance
	gb, _ := json.Marshal(rawMid["guidance"])
	_ = json.Unmarshal(gb, &midGuidance)
	if !midGuidance.ReviewRunning || midGuidance.ReviewStage != stageMid {
		t.Fatalf("guidance 应同步透出 reviewRunning/reviewStage，实际 running=%v stage=%q", midGuidance.ReviewRunning, midGuidance.ReviewStage)
	}
	var midTask taskWithSource
	tb, _ := json.Marshal(rawMid["item"])
	_ = json.Unmarshal(tb, &midTask)
	if len(midTask.Steps) != 7 || midTask.Steps[4].K != "review" || midTask.Steps[4].St != "doing" {
		t.Fatalf("评审运行中 item.steps[4](review) 应强制标为 doing，实际 %+v", midTask.Steps)
	}
	var midStatus domain.ItemStatus
	msb, _ := json.Marshal(rawMid["status"])
	_ = json.Unmarshal(msb, &midStatus)
	if len(midStatus.Steps) != 7 || midStatus.Steps[4].State != "doing" {
		t.Fatalf("评审运行中 status.steps[4] 应为 doing，实际 %+v", midStatus.Steps)
	}

	// 放行评审完成并等待请求退出。
	close(releaseStep2)
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("手动 AI 评审请求失败：%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待 AI 评审完成超时")
	}

	// 完成后断言：reviewRunning 清理为 false、reviewStage 为空、review 步变为 done。
	respAfter, rawAfter := h.do(t, http.MethodGet, "/api/items/"+itemID+"?pbc="+pbc, nil, RoleBA)
	if respAfter.StatusCode != http.StatusOK {
		t.Fatalf("GET after review = %d %+v", respAfter.StatusCode, rawAfter)
	}
	if running, _ := rawAfter["reviewRunning"].(bool); running {
		t.Fatalf("评审结束后 reviewRunning 应清理为 false，实际 %+v", rawAfter["reviewRunning"])
	}
	if stage, _ := rawAfter["reviewStage"].(string); stage != "" {
		t.Fatalf("评审结束后 reviewStage 应清空，实际 %q", stage)
	}
	var afterTask taskWithSource
	atb, _ := json.Marshal(rawAfter["item"])
	_ = json.Unmarshal(atb, &afterTask)
	if len(afterTask.Steps) != 7 || afterTask.Steps[4].St != "done" {
		t.Fatalf("评审通过后 review 步应变为 done，实际 %+v", afterTask.Steps)
	}
	var afterGuidance domain.ItemGuidance
	agb, _ := json.Marshal(rawAfter["guidance"])
	_ = json.Unmarshal(agb, &afterGuidance)
	if afterGuidance.ReviewRunning || afterGuidance.ReviewStage != "" || afterGuidance.ReviewVerdict != "pass" {
		t.Fatalf("评审完成后 guidance 状态异常：%+v", afterGuidance)
	}
	if len(sseCh) == 0 {
		t.Fatal("评审进度变更应通过 SSE 广播至少一次通知")
	}
}
