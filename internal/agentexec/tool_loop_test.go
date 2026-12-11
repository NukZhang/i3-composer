package agentexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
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
