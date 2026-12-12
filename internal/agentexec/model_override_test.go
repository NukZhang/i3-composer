package agentexec

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

func TestChatModelWithModelDoesNotMutateGlobalInstance(t *testing.T) {
	var nilModel *ChatModel
	if nilModel.WithModel("alt") != nil {
		t.Fatal("nil.WithModel 应返回 nil")
	}
	var seenModels []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		seenModels = append(seenModels, req.Model)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-1", "model": req.Model,
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]string{"role": "assistant", "content": "ok:" + req.Model},
			}},
			"usage": map[string]int{"total_tokens": 12},
		})
	}))
	defer srv.Close()

	base, err := NewChatModel(srv.URL, "secret-key", "default-model")
	if err != nil {
		t.Fatal(err)
	}
	if same := base.WithModel(""); same != base {
		t.Fatal("留空 WithModel 应直接返回原指针")
	}
	if same := base.WithModel("  default-model "); same != base {
		t.Fatal("同模型名 WithModel 应直接返回原指针")
	}
	override := base.WithModel("  deepseek-r1  ")
	if override == base {
		t.Fatal("不同模型名 WithModel 应返回浅拷贝而非原指针")
	}
	if override.client != base.client || override.endpoint != base.endpoint || override.key != base.key {
		t.Fatal("WithModel 浅拷贝应共享底层 client / endpoint / key")
	}
	if override.Name() != "deepseek-r1" || base.Name() != "default-model" {
		t.Fatalf("WithModel 不得污染原模型：base=%q override=%q", base.Name(), override.Name())
	}

	// CompleteRequest 与并发调用互不干扰。
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			wantModel := "default-model"
			reqModel := ""
			if idx%2 == 1 {
				wantModel = "reviewer-model"
				reqModel = "reviewer-model"
			}
			c, err := base.CompleteRequest(t.Context(), Request{
				Model:       reqModel,
				Instruction: "sys",
				Task:        fmt.Sprintf("task-%d", idx),
			})
			if err != nil {
				t.Errorf("CompleteRequest(%d) 失败：%v", idx, err)
				return
			}
			if c.Model != wantModel {
				t.Errorf("CompleteRequest(%d) model=%q, want %q", idx, c.Model, wantModel)
			}
		}(i)
	}
	wg.Wait()
	if base.Name() != "default-model" {
		t.Fatalf("并发覆盖调用后原模型被污染：%q", base.Name())
	}
}

func TestRunToolLoopDetailedModelOverride(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Model != "coder-pro" {
			http.Error(w, "unexpected model: "+req.Model, http.StatusBadRequest)
			return
		}
		if step.Add(1) == 1 {
			fmt.Fprint(w, `{"id":"r1","model":"coder-pro","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{}"}}]}}],"usage":{"total_tokens":10}}`)
			return
		}
		fmt.Fprint(w, `{"id":"r2","model":"coder-pro","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"审查完成"}}],"usage":{"total_tokens":20}}`)
	}))
	defer srv.Close()

	base, err := NewChatModel(srv.URL, "k", "default-model")
	if err != nil {
		t.Fatal(err)
	}
	res, err := base.RunToolLoopDetailed(t.Context(), ToolLoopConfig{
		Model:        "coder-pro",
		SystemPrompt: "审码",
		Input:        "检查代码",
		Tools:        []ToolDef{{Name: "read_file", Description: "读文件"}},
		Handler: func(context.Context, ToolCall) (string, error) {
			return `{"ok":true}`, nil
		},
	})
	if err != nil {
		t.Fatalf("RunToolLoopDetailed 覆盖模型失败：%v", err)
	}
	if res.Model != "coder-pro" || res.Tokens != 30 || res.Steps != 2 {
		t.Fatalf("ToolLoopResult 不符：%+v", res)
	}
	if base.Name() != "default-model" {
		t.Fatalf("ToolLoop 覆盖模型后原实例被污染：%q", base.Name())
	}
}
