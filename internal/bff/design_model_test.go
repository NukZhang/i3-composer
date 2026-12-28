package bff

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 分阶段设计适配层的 JSON 解析与有界格式重问测试。
//
// 用临时 shell 脚本伪造 claude CLI，不调用真实模型。覆盖：
//   - designJSON 抽取第一个完整 JSON 对象、允许尾部说明、语法错误诊断与尾部片段；
//   - 首次非 JSON、第二次合法 → 成功且记录尝试次数与累计 tokens；
//   - 连续非法到上限 → 报错带尝试次数、诊断与累计 tokens，调用次数正好等于上限；
//   - CLI ErrOutputTruncated → 同样有界重问且提示精简，三次仍截断 → 可操作错误。

const retryFakeCLIScript = `#!/bin/sh
if [ -n "$FAKE_CLI_STATE" ]; then
  mkdir -p "$FAKE_CLI_STATE"
  n=1
  if [ -f "$FAKE_CLI_STATE/count" ]; then n=$(cat "$FAKE_CLI_STATE/count"); n=$((n+1)); fi
  cat > "$FAKE_CLI_STATE/stdin-$n"
  printf '%s\n' "$n" > "$FAKE_CLI_STATE/count"
fi
mode="${FAKE_CLI_MODE:-sequence_json}"
case "$mode" in
sequence_json)
  if [ "$n" -eq 1 ]; then
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"抱歉，这次不是 JSON。","stop_reason":"end_turn","session_id":"s1","usage":{"input_tokens":4,"output_tokens":6},"modelUsage":{"model-x":{}}}'
  else
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"subdomains\":[{\"id\":\"SUB-001\"}],\"boundedContexts\":[{\"id\":\"CTX-001\"}],\"pbcs\":[{\"id\":\"PBC-001\"}]}","stop_reason":"end_turn","session_id":"s2","usage":{"input_tokens":5,"output_tokens":15},"modelUsage":{"model-x":{}}}'
  fi
  ;;
always_bad)
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"domains\": [1, 2,}","stop_reason":"end_turn","session_id":"sb","usage":{"input_tokens":2,"output_tokens":3},"modelUsage":{"model-x":{}}}'
  ;;
truncated_then_ok)
  if [ "$n" -eq 1 ]; then
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"domains\":[","stop_reason":"max_tokens","session_id":"st","usage":{"input_tokens":3,"output_tokens":4},"modelUsage":{"model-x":{}}}'
  else
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"apis\":[{\"id\":\"API-01\",\"method\":\"GET\",\"path\":\"/x\",\"request\":\"q\",\"response\":\"r\"}],\"tables\":[{\"id\":\"TBL-001\"}]}","stop_reason":"end_turn","session_id":"s2","usage":{"input_tokens":5,"output_tokens":15},"modelUsage":{"model-x":{}}}'
  fi
  ;;
always_truncated)
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"domains\":[","stop_reason":"max_tokens","session_id":"st","usage":{"input_tokens":3,"output_tokens":4},"modelUsage":{"model-x":{}}}'
  ;;
esac
`

func retryFakeModel(t *testing.T, mode string) (*agentexec.ChatModel, string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "claude")
	if err := os.WriteFile(script, []byte(retryFakeCLIScript), 0755); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	t.Setenv("FAKE_CLI_STATE", state)
	t.Setenv("FAKE_CLI_MODE", mode)
	model, err := agentexec.NewCLIChatModel(script, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return model, state
}

func retryModelCalls(t *testing.T, state string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(state, "count"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		t.Fatal(err)
	}
	return int(raw[0] - '0')
}

func TestDesignJSONExtractsFirstCompleteObjectAndAllowsTail(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"纯对象", `{"pbcs":[]}`, `{"pbcs":[]}`},
		{"Markdown 围栏", "```json\n{\"pbcs\":[{\"id\":\"PBC-001\"}]}\n```", `{"pbcs":[{"id":"PBC-001"}]}`},
		{"前置说明与尾随文字", "以下是结果：\n{\"pbcs\":[]}\n说明：这里没有别的对象。", `{"pbcs":[]}`},
		{"尾部说明含大括号", `{"pbcs":[]} 结束符号 } 不应被吞进来`, `{"pbcs":[]}`},
		{"多个对象取第一个", `{"a":1} {"b":2}`, `{"a":1}`},
		{"围栏外带说明", "结果如下：\n```json\n{\"a\":1}\n```\n以上。", `{"a":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := designJSON(tc.in)
			if err != nil {
				t.Fatalf("应解析成功：%v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestDesignJSONDiagnostics(t *testing.T) {
	if _, err := designJSON("   "); err == nil || !strings.Contains(err.Error(), "为空") {
		t.Fatalf("空回答应报空：%v", err)
	}
	if _, err := designJSON("没有任何对象"); err == nil || !strings.Contains(err.Error(), "没有 JSON 对象") || !strings.Contains(err.Error(), "开头片段") {
		t.Fatalf("无对象应给开头片段诊断：%v", err)
	}
	_, err := designJSON(`{"domains": [1, 2,}`)
	if err == nil {
		t.Fatal("非法 JSON 应报错")
	}
	msg := err.Error()
	if !strings.Contains(msg, "不是合法 JSON") || !strings.Contains(msg, "JSON 语法错误") || !strings.Contains(msg, "尾部片段") {
		t.Fatalf("错误应含语法位置与尾部片段：%s", msg)
	}
	if len([]rune(msg)) > 600 {
		t.Fatalf("错误不应塞入整段输出，实际 %d 字符", len([]rune(msg)))
	}
	// 截断片段：从字段中间开始且缺前导括号，应给出具体诊断而不是一句泛泛错误。
	truncated := `"uuid","nullable":false,"primaryKey":true},{"id":"COL-072","name":"x"}`
	_, err = designJSON(truncated)
	if err == nil || !strings.Contains(err.Error(), "不是合法 JSON") || !strings.Contains(err.Error(), "尾部片段") {
		t.Fatalf("串坏片段应给具体诊断：%v", err)
	}
}

func TestDesignModelFormatRetrySucceedsAndRecordsAttemptsTokens(t *testing.T) {
	h := newHarness(t)
	model, state := retryFakeModel(t, "sequence_json")
	h.bff.WorkerModel = model
	adapter := bffDesignModel{s: h.bff}
	out, err := adapter.Complete(t.Context(), domain.ADStageInput{
		Run:   domain.ADDesignRun{RunID: "run-retry", ProjectID: "proj-retry", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage: "B", BRDText: "# 园区运维需求",
	})
	if err != nil {
		t.Fatalf("第二次合法应成功：%v", err)
	}
	if !strings.Contains(string(out.Design), `"pbcs"`) {
		t.Fatalf("Design=%s", out.Design)
	}
	if out.Attempts != 2 {
		t.Fatalf("Attempts 应为 2，实际 %d", out.Attempts)
	}
	if out.Tokens != 30 { // 4+6 + 5+15
		t.Fatalf("Tokens 应累计两次尝试，实际 %d", out.Tokens)
	}
	if out.Model != "model-x" {
		t.Fatalf("Model=%q", out.Model)
	}
	if n := retryModelCalls(t, state); n != 2 {
		t.Fatalf("应调用模型 2 次，实际 %d", n)
	}
	second, err := os.ReadFile(filepath.Join(state, "stdin-2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"上一次回答不是合法 JSON", "只输出一个合法 JSON 对象", "不要 Markdown 代码围栏", "不要输出多个 JSON 对象", "JSON 保持紧凑"} {
		if !strings.Contains(string(second), want) {
			t.Fatalf("重问提示应包含 %q：\n%s", want, second)
		}
	}
}

func TestDesignModelFormatRetryExhausted(t *testing.T) {
	h := newHarness(t)
	model, state := retryFakeModel(t, "always_bad")
	h.bff.WorkerModel = model
	adapter := bffDesignModel{s: h.bff}
	_, err := adapter.Complete(t.Context(), domain.ADStageInput{
		Run:   domain.ADDesignRun{RunID: "run-bad", ProjectID: "proj-bad", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage: "B", BRDText: "# 园区运维需求",
	})
	if err == nil {
		t.Fatal("连续非法应在上限后报错")
	}
	var failure *domain.ADStageModelFailure
	if !errors.As(err, &failure) {
		t.Fatalf("错误应携带模型失败统计：%T %v", err, err)
	}
	if failure.Attempts != designStageMaxAttempts || failure.Tokens != 15 {
		t.Fatalf("失败统计不对：attempts=%d tokens=%d", failure.Attempts, failure.Tokens)
	}
	if n := retryModelCalls(t, state); n != designStageMaxAttempts {
		t.Fatalf("重试必须有界：应调用 %d 次，实际 %d", designStageMaxAttempts, n)
	}
	for _, want := range []string{"连续 3 次不是合法 JSON", "累计 tokens=15", "不是合法 JSON", "尾部片段"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误应包含 %q：%v", want, err)
		}
	}
}

func TestDesignModelRetriesTruncatedOutputWithConciseInstruction(t *testing.T) {
	h := newHarness(t)
	model, state := retryFakeModel(t, "truncated_then_ok")
	h.bff.WorkerModel = model
	adapter := bffDesignModel{s: h.bff}
	out, err := adapter.Complete(t.Context(), domain.ADStageInput{
		Run:   domain.ADDesignRun{RunID: "run-trunc", ProjectID: "proj-trunc", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage: "D", BRDText: "# 园区运维需求",
	})
	if err != nil {
		t.Fatalf("截断后重问成功应返回成功：%v", err)
	}
	if out.Attempts != 2 || out.Tokens != 27 { // 3+4 + 5+15
		t.Fatalf("截断重问统计不对：%+v", out)
	}
	if n := retryModelCalls(t, state); n != 2 {
		t.Fatalf("应调用 2 次，实际 %d", n)
	}
	second, err := os.ReadFile(filepath.Join(state, "stdin-2"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(second), "上一次回答不是合法 JSON") || !strings.Contains(string(second), "截断") ||
		!strings.Contains(string(second), "JSON 保持紧凑") {
		t.Fatalf("截断重问应提示精简：\n%s", second)
	}

	// 连续截断到上限：返回可操作提示，不把半截输出当成功。
	h2 := newHarness(t)
	model2, state2 := retryFakeModel(t, "always_truncated")
	h2.bff.WorkerModel = model2
	_, err = bffDesignModel{s: h2.bff}.Complete(t.Context(), domain.ADStageInput{
		Run:   domain.ADDesignRun{RunID: "run-trunc2", ProjectID: "proj-trunc2", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage: "D", BRDText: "# 园区运维需求",
	})
	if err == nil {
		t.Fatal("连续截断应失败")
	}
	if !errors.Is(err, agentexec.ErrOutputTruncated) {
		t.Fatalf("错误应保留 ErrOutputTruncated 语义：%v", err)
	}
	for _, want := range []string{"共尝试 3 次", "输出过长被截断", "紧凑 JSON", "缩小范围"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("截断失败提示应包含 %q：%v", want, err)
		}
	}
	if n := retryModelCalls(t, state2); n != designStageMaxAttempts {
		t.Fatalf("截断重试应有界：实际 %d 次", n)
	}
}

// TestDesignModelRetriesSchemaTypeMismatchAndHTTPTruncationBudget 验证 #IL53N2：
// 1. JSON 语法合法但 Go 结构体字段类型错配（如 decisions.options.pros 给了字符串而非 []string）
//    必须在适配层进入有界格式重问并成功恢复，不直接炸 DESIGN_OUTPUT_UNPARSABLE；
// 2. HTTP 后端 finish_reason=length 截断时必须累计真实 tokens，并在重问时将 max_tokens 从 16384 放宽至 24576。
func TestDesignModelRetriesSchemaTypeMismatchAndHTTPTruncationBudget(t *testing.T) {
	// 1) Schema 字段类型错配：首次 pros 给 string，第二次改正为 []string。
	var seenPrompts []string
	var seenMaxTokens []int
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			MaxTokens int `json:"max_tokens"`
			Messages  []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		seenMaxTokens = append(seenMaxTokens, req.MaxTokens)
		if len(req.Messages) > 1 {
			seenPrompts = append(seenPrompts, req.Messages[1].Content)
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "req-1", "model": "deepseek-v4-pro",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": `{"decisions":[{"id":"ADR-001","kind":"pbc_boundary","title":"t","status":"accepted","options":[{"id":"ADO-001","name":"A","pros":"单个字符串而非数组","cons":["c"]}]}]}`},
				}},
				"usage": map[string]any{"total_tokens": 111},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-2", "model": "deepseek-v4-pro",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": `{"decisions":[{"id":"ADR-001","kind":"pbc_boundary","title":"t","status":"accepted","options":[{"id":"ADO-001","name":"A","pros":["数组项"],"cons":["c"]}]}]}`},
			}},
			"usage": map[string]any{"total_tokens": 222},
		})
	}))
	defer srv.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	out, err := bffDesignModel{s: h.bff}.Complete(t.Context(), domain.ADStageInput{
		Run:   domain.ADDesignRun{RunID: "run-schema", ProjectID: "p1", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage: "F", BRDText: "# BRD",
	})
	if err != nil {
		t.Fatalf("类型错配重问后应成功：%v", err)
	}
	if out.Attempts != 2 || out.Tokens != 333 {
		t.Fatalf("期望 Attempts=2 Tokens=333，实际 %+v", out)
	}
	if len(seenMaxTokens) != 2 || seenMaxTokens[0] != designStageMaxTokens {
		t.Fatalf("默认 max_tokens 应为 %d，实际 %v", designStageMaxTokens, seenMaxTokens)
	}
	if len(seenPrompts) < 2 || !strings.Contains(seenPrompts[1], "pros") {
		t.Fatalf("重问提示应带具体字段类型错误：%v", seenPrompts)
	}

	// 2) HTTP 截断：首次 finish_reason=length，第二次放宽 max_tokens=24576 后成功且累计两次 tokens。
	var truncBudgets []int
	truncCalls := 0
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		truncCalls++
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		truncBudgets = append(truncBudgets, req.MaxTokens)
		w.Header().Set("Content-Type", "application/json")
		if truncCalls == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "req-t1", "model": "deepseek-v4-pro",
				"choices": []map[string]any{{
					"finish_reason": "length",
					"message":       map[string]any{"role": "assistant", "content": `{"useCases":[`},
				}},
				"usage": map[string]any{"total_tokens": 12000},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-t2", "model": "deepseek-v4-pro",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": `{"useCases":[{"id":"UC-001"}],"acceptanceScenarios":[{"id":"AS-001"}],"traceLinks":[{"fromType":"requirement","fromId":"REQ-001","toType":"useCase","toId":"UC-001"}]}`},
			}},
			"usage": map[string]any{"total_tokens": 9000},
		})
	}))
	defer srv2.Close()

	h2 := newHarness(t)
	model2, err := agentexec.NewChatModel(srv2.URL, "test-key", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	h2.bff.WorkerModel = model2
	out2, err := bffDesignModel{s: h2.bff}.Complete(t.Context(), domain.ADStageInput{
		Run:   domain.ADDesignRun{RunID: "run-trunc-http", ProjectID: "p1", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage: "E", BRDText: "# BRD",
	})
	if err != nil {
		t.Fatalf("HTTP 截断放宽预算后应成功：%v", err)
	}
	if out2.Attempts != 2 || out2.Tokens != 21000 {
		t.Fatalf("期望累计两次 tokens=21000，实际 %+v", out2)
	}
	if len(truncBudgets) != 2 || truncBudgets[0] != designStageMaxTokens || truncBudgets[1] != designStageRetryMaxTokens {
		t.Fatalf("截断重试预算应为 [%d %d]，实际 %v", designStageMaxTokens, designStageRetryMaxTokens, truncBudgets)
	}
}

func TestDesignModelSameModelRetryTransparentFallbackAndJSONRepair(t *testing.T) {
	origWait := designTransientRetryWait
	designTransientRetryWait = 0
	t.Cleanup(func() { designTransientRetryWait = origWait })

	validStageB := `{"domains":[{"id":"DOM-001","name":"园区"}],"subdomains":[{"id":"SUB-001","name":"设备","domainId":"DOM-001"}],"boundedContexts":[{"id":"CTX-001","name":"设备上下文","subdomainId":"SUB-001"}],"pbcs":[{"id":"PBC-001","name":"设备域","responsibility":"设备台账","contextId":"CTX-001"}]}`

	t.Run("瞬时503先同模型重试1次成功不降级", func(t *testing.T) {
		calls := 0
		var seenModels []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			seenModels = append(seenModels, req.Model)
			if calls == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "req-ok", "model": "deepseek-v4.1-flash",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": "说明文字：\n```json\n" + strings.Replace(validStageB, `"}]}`, `",}]}`, 1) + "\n```"},
				}},
				"usage": map[string]any{"total_tokens": 88},
			})
		}))
		defer srv.Close()

		t.Setenv("I3_AGENT_FALLBACK_MODEL", "deepseek-flash")
		h := newHarness(t)
		m, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v4.1-flash")
		if err != nil {
			t.Fatal(err)
		}
		h.bff.WorkerModel = m
		out, err := bffDesignModel{s: h.bff}.Complete(t.Context(), domain.ADStageInput{
			Run:   domain.ADDesignRun{RunID: "run-retry", ProjectID: "p1", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
			Stage: "B", BRDText: "# BRD",
		})
		if err != nil {
			t.Fatalf("同模型重试 + JSON 围栏/尾逗号修复后应成功：%v", err)
		}
		if out.FallbackUsed || out.ConfiguredModel != "deepseek-v4.1-flash" || out.ActualModel != "deepseek-v4.1-flash" {
			t.Fatalf("同模型重试成功不应触发回退：%+v", out)
		}
		if len(seenModels) != 2 || seenModels[0] != "deepseek-v4.1-flash" || seenModels[1] != "deepseek-v4.1-flash" {
			t.Fatalf("应先同模型重试 1 次，实际调用序列：%v", seenModels)
		}
	})

	t.Run("同模型重试仍失败后透明回退并记录configured/actual/fallbackReason", func(t *testing.T) {
		var seenModels []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			seenModels = append(seenModels, req.Model)
			if req.Model == "deepseek-v4.1-flash" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "req-fb", "model": "deepseek-flash",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": validStageB},
				}},
				"usage": map[string]any{"total_tokens": 66},
			})
		}))
		defer srv.Close()

		t.Setenv("I3_AGENT_FALLBACK_MODEL", "deepseek-flash")
		h := newHarness(t)
		m, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v4.1-flash")
		if err != nil {
			t.Fatal(err)
		}
		h.bff.WorkerModel = m
		out, err := bffDesignModel{s: h.bff}.Complete(t.Context(), domain.ADStageInput{
			Run:   domain.ADDesignRun{RunID: "run-fb", ProjectID: "p1", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
			Stage: "B", BRDText: "# BRD",
		})
		if err != nil {
			t.Fatalf("回退模型应成功：%v", err)
		}
		if !out.FallbackUsed || out.ConfiguredModel != "deepseek-v4.1-flash" || out.ActualModel != "deepseek-flash" || !strings.Contains(out.FallbackReason, "deepseek-flash") {
			t.Fatalf("应透明记录回退信息：%+v", out)
		}
		if len(seenModels) != 3 || seenModels[0] != "deepseek-v4.1-flash" || seenModels[1] != "deepseek-v4.1-flash" || seenModels[2] != "deepseek-flash" {
			t.Fatalf("应先主模型重试 1 次再回退，实际序列：%v", seenModels)
		}
	})

	t.Run("网关静默返回降级模型时自动识别FallbackUsed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "req-silent", "model": "deepseek-flash",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": validStageB},
				}},
				"usage": map[string]any{"total_tokens": 55},
			})
		}))
		defer srv.Close()

		h := newHarness(t)
		m, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v4.1-flash")
		if err != nil {
			t.Fatal(err)
		}
		h.bff.WorkerModel = m
		out, err := bffDesignModel{s: h.bff}.Complete(t.Context(), domain.ADStageInput{
			Run:   domain.ADDesignRun{RunID: "run-silent", ProjectID: "p1", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
			Stage: "B", BRDText: "# BRD",
		})
		if err != nil {
			t.Fatalf("调用失败：%v", err)
		}
		if !out.FallbackUsed || out.ConfiguredModel != "deepseek-v4.1-flash" || out.ActualModel != "deepseek-flash" {
			t.Fatalf("应识别网关返回的模型与配置不一致：%+v", out)
		}
	})
}
