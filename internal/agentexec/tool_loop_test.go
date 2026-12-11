package agentexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func TestRunToolLoopMultiStepOpenAI(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model      string           `json:"model"`
			ToolChoice string           `json:"tool_choice"`
			Tools      []map[string]any `json:"tools"`
			Messages   []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Tools) != 1 || req.ToolChoice != "auto" {
			http.Error(w, "missing tools", http.StatusBadRequest)
			return
		}
		switch step.Add(1) {
		case 1:
			// 第一步返回标准 finish_reason=tool_calls。
			fmt.Fprint(w, `{"id":"r1","model":"m1","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup_unit","arguments":"{\"unitId\":\"fee\"}"}}]}}]}`)
		case 2:
			// 核对上一轮 role=tool 已回传。
			last := req.Messages[len(req.Messages)-1]
			if last["role"] != "tool" || last["tool_call_id"] != "call_1" || !strings.Contains(fmt.Sprint(last["content"]), "HEAD=c3") {
				http.Error(w, "missing tool result", http.StatusBadRequest)
				return
			}
			// 第二步兼容部分厂商返回 tool_calls 但 finish_reason=stop 的情况。
			fmt.Fprint(w, `{"id":"r2","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"","tool_calls":[{"id":"call_2","type":"function","function":{"name":"lookup_unit","arguments":"{\"unitId\":\"order\"}"}}]}}]}`)
		default:
			fmt.Fprint(w, `{"id":"r3","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"查询完成：fee 当前 HEAD=c3，order 当前 HEAD=c9。"}}]}`)
		}
	}))
	defer srv.Close()

	model, err := NewChatModel(srv.URL, "k", "m1")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := model.RunToolLoop(t.Context(), ToolLoopConfig{
		SystemPrompt: "你是测试助手",
		Input:        "查一下两个单元",
		Tools:        []ToolDef{{Name: "lookup_unit", Description: "查单元"}},
		Handler: func(_ context.Context, call ToolCall) (string, error) {
			if strings.Contains(call.Arguments, "fee") {
				return `{"unitId":"fee","head":"HEAD=c3"}`, nil
			}
			return `{"unitId":"order","head":"HEAD=c9"}`, nil
		},
	})
	if err != nil {
		t.Fatalf("多轮工具循环失败：%v", err)
	}
	if !strings.Contains(reply, "HEAD=c3") || !strings.Contains(reply, "HEAD=c9") || step.Load() != 3 {
		t.Fatalf("最终回复或步数不符：step=%d reply=%s", step.Load(), reply)
	}
}

func TestRunToolLoopToolErrorGracefulRecovery(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if step.Add(1) == 1 {
			fmt.Fprint(w, `{"id":"r1","model":"m1","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c_err","type":"function","function":{"name":"get_unit","arguments":"{\"unitId\":\"missing\"}"}}]}}]}`)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if !strings.Contains(fmt.Sprint(last["content"]), "单元不存在") {
			http.Error(w, "expected error payload in tool message", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"id":"r2","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"未找到名为 missing 的交付单元，请核对单元 ID。"}}]}`)
	}))
	defer srv.Close()

	model, err := NewChatModel(srv.URL, "k", "m1")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := model.RunToolLoop(t.Context(), ToolLoopConfig{
		Input: "查 missing 单元",
		Tools: []ToolDef{{Name: "get_unit"}},
		Handler: func(_ context.Context, _ ToolCall) (string, error) {
			return "", errors.New("单元不存在")
		},
	})
	if err != nil || !strings.Contains(reply, "missing") {
		t.Fatalf("工具报错应优雅回传给模型并完成回复：err=%v reply=%q", err, reply)
	}
}

func TestRunToolLoopRespectsCancelAndMaxSteps(t *testing.T) {
	// 1. 测试中途取消。
	srvCancel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"r1","model":"m1","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"slow_tool","arguments":"{}"}}]}}]}`)
	}))
	defer srvCancel.Close()
	mCancel, _ := NewChatModel(srvCancel.URL, "k", "m1")
	ctx, cancel := context.WithCancel(t.Context())
	_, err := mCancel.RunToolLoop(ctx, ToolLoopConfig{
		Input: "慢任务",
		Tools: []ToolDef{{Name: "slow_tool"}},
		Handler: func(ctx context.Context, _ ToolCall) (string, error) {
			cancel()
			<-ctx.Done()
			return "", ctx.Err()
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("取消时应返回 context.Canceled，实际：%v", err)
	}

	// 2. 测试达到 MaxSteps 上限后收尾总结。
	var calls atomic.Int32
	srvMax := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls.Add(1)
		if len(req.Tools) == 0 {
			fmt.Fprint(w, `{"id":"rf","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已达上限，汇总结果如下。"}}]}`)
			return
		}
		fmt.Fprint(w, `{"id":"rt","model":"m1","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"ping","arguments":"{}"}}]}}]}`)
	}))
	defer srvMax.Close()
	mMax, _ := NewChatModel(srvMax.URL, "k", "m1")
	reply, err := mMax.RunToolLoop(t.Context(), ToolLoopConfig{
		Input:    "循环",
		Tools:    []ToolDef{{Name: "ping"}},
		MaxSteps: 2,
		Handler:  func(_ context.Context, _ ToolCall) (string, error) { return `{"ok":true}`, nil },
	})
	if err != nil || !strings.Contains(reply, "汇总结果") || calls.Load() != 3 {
		t.Fatalf("MaxSteps 收尾异常：calls=%d err=%v reply=%q", calls.Load(), err, reply)
	}
}

func TestCompleteWithToolsDegradesOnHTTP400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Tools) > 0 {
			http.Error(w, "tools not supported", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"id":"rfb","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"降级回复成功"}}]}`)
	}))
	defer srv.Close()
	model, _ := NewChatModel(srv.URL, "k", "m1")
	res, err := model.CompleteWithTools(t.Context(), []ToolMessage{{Role: "user", Content: "hi"}}, []ToolDef{{Name: "t"}}, 256)
	if err != nil || res.Text != "降级回复成功" {
		t.Fatalf("不支持 tools 的上游应平滑降级：err=%v res=%+v", err, res)
	}
}

func TestRunToolLoopDetailedEmojiTruncationNoPanic(t *testing.T) {
	var step atomic.Int32
	var receivedToolContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if step.Add(1) == 1 {
			fmt.Fprint(w, `{"id":"r1","model":"m1","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c_emoji","type":"function","function":{"name":"dump_emoji","arguments":"{}"}}]}}],"usage":{"total_tokens":50}}`)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		receivedToolContent = fmt.Sprint(last["content"])
		fmt.Fprint(w, `{"id":"r2","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已安全读取截断结果"}}],"usage":{"total_tokens":80}}`)
	}))
	defer srv.Close()

	model, err := NewChatModel(srv.URL, "k", "m1")
	if err != nil {
		t.Fatal(err)
	}
	// 8000 个 4 字节 emoji = 32000 字节 > 默认 24 KiB，旧实现 [:maxToolResultBytes/3] 会在此触发 slice 越界 panic。
	bigEmoji := strings.Repeat("🚀", 8000)
	res, err := model.RunToolLoopDetailed(t.Context(), ToolLoopConfig{
		Input: "读取超长 emoji 工具结果",
		Tools: []ToolDef{{Name: "dump_emoji"}},
		Handler: func(_ context.Context, _ ToolCall) (string, error) {
			return bigEmoji, nil
		},
	})
	if err != nil {
		t.Fatalf("4 字节 UTF-8 超长输出不应失败或 panic：%v", err)
	}
	if !utf8.ValidString(receivedToolContent) || !strings.Contains(receivedToolContent, "工具返回内容过长已截断") {
		t.Fatalf("截断后的工具内容应保持合法 UTF-8 且含截断提示，len=%d", len(receivedToolContent))
	}
	if len(receivedToolContent) > maxToolResultBytes+128 {
		t.Fatalf("工具结果未按 maxToolResultBytes 截断：len=%d", len(receivedToolContent))
	}
	if res.Text != "已安全读取截断结果" || res.Tokens != 130 {
		t.Fatalf("RunToolLoopDetailed 返回异常：%+v", res)
	}
}

func TestModelReturnsErrOutputTruncatedOnFinishReasonLength(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Tools) > 0 {
			// 带 tool_calls 但 finish_reason=="length"：参数 JSON 被半途截断，必须拦截。
			fmt.Fprint(w, `{"id":"r_tool_trunc","model":"m1","choices":[{"finish_reason":"length","message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"edit_file","arguments":"{\"path\":\"a.go\",\"old_string\":\"half"}}]}}],"usage":{"total_tokens":4096}}`)
			return
		}
		fmt.Fprint(w, `{"id":"r_plain_trunc","model":"m1","choices":[{"finish_reason":"length","message":{"role":"assistant","content":"===FILE: main.go===\npackage main"}}],"usage":{"total_tokens":12288}}`)
	}))
	defer srv.Close()

	model, err := NewChatModel(srv.URL, "k", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := model.CompleteWithMaxTokens(t.Context(), "sys", "task", 12288); !errors.Is(err, ErrOutputTruncated) || !strings.Contains(err.Error(), "finish_reason=length") || !strings.Contains(err.Error(), "12288") {
		t.Fatalf("CompleteWithMaxTokens 遇到 length 应返回 ErrOutputTruncated 与诊断信息，实际：%v", err)
	}
	if _, err := model.CompleteWithTools(t.Context(), []ToolMessage{{Role: "user", Content: "edit"}}, []ToolDef{{Name: "edit_file"}}, 4096); !errors.Is(err, ErrOutputTruncated) || !strings.Contains(err.Error(), "finish_reason=length") {
		t.Fatalf("CompleteWithTools 遇到 length 应拦截半截 tool_calls 并返回 ErrOutputTruncated，实际：%v", err)
	}
}

func TestRunToolLoopDetailedAggregatesMetricsAndCallsOnStep(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch step.Add(1) {
		case 1:
			fmt.Fprint(w, `{"id":"req-1","model":"deepseek-v4","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"search_code","arguments":"{}"}},{"id":"c2","type":"function","function":{"name":"read_file_lines","arguments":"{}"}}]}}],"usage":{"total_tokens":120}}`)
		case 2:
			fmt.Fprint(w, `{"id":"req-2","model":"deepseek-v4","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"c3","type":"function","function":{"name":"run_tests","arguments":"{}"}}]}}],"usage":{"total_tokens":180}}`)
		default:
			fmt.Fprint(w, `{"id":"req-3","model":"deepseek-v4","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"整改与单测全部通过"}}],"usage":{"total_tokens":200}}`)
		}
	}))
	defer srv.Close()

	model, err := NewChatModel(srv.URL, "test-secret-key", "m1")
	if err != nil {
		t.Fatal(err)
	}
	type stepEvent struct {
		step  int
		tools []string
	}
	var events []stepEvent
	res, err := model.RunToolLoopDetailed(t.Context(), ToolLoopConfig{
		Input:          "修复并自测",
		Tools:          []ToolDef{{Name: "search_code"}, {Name: "read_file_lines"}, {Name: "run_tests"}},
		MaxResultBytes: 1024,
		OnStep: func(s int, toolNames []string) {
			events = append(events, stepEvent{step: s, tools: slices.Clone(toolNames)})
		},
		Handler: func(_ context.Context, call ToolCall) (string, error) {
			return `{"ok":true,"tool":"` + call.Name + `"}`, nil
		},
	})
	if err != nil {
		t.Fatalf("RunToolLoopDetailed 失败：%v", err)
	}
	if res.Text != "整改与单测全部通过" || res.Model != "deepseek-v4" || res.RequestID != "req-3" ||
		res.Tokens != 500 || res.Steps != 3 || res.ToolCallsCount != 3 {
		t.Fatalf("RunToolLoopDetailed 汇总指标不符：%+v", res)
	}
	if len(events) != 2 || events[0].step != 1 || !slices.Equal(events[0].tools, []string{"search_code", "read_file_lines"}) ||
		events[1].step != 2 || !slices.Equal(events[1].tools, []string{"run_tests"}) {
		t.Fatalf("OnStep 回调轨迹异常：%+v", events)
	}
}
