package agentexec

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestChatModelCompleteWithOptionsSendsDeterministicParamsAndFallsBackOnSeed400(t *testing.T) {
	t.Run("透传temperature/top_p/seed", func(t *testing.T) {
		var captured map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
				t.Fatalf("解码请求体失败：%v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cmpl-1","model":"deepseek-v4-pro","choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"total_tokens":12}}`))
		}))
		defer srv.Close()

		m, err := NewChatModel(srv.URL, "sk-test", "deepseek-v4-pro")
		if err != nil {
			t.Fatal(err)
		}
		temp, topP, seed := 0.0, 1.0, int64(424242)
		comp, err := m.CompleteWithOptions(context.Background(), "sys", "usr", CompletionOptions{
			MaxTokens: 2048, Temperature: &temp, TopP: &topP, Seed: &seed,
		})
		if err != nil {
			t.Fatalf("调用失败：%v", err)
		}
		if comp.Text != `{"ok":true}` {
			t.Fatalf("输出不符：%q", comp.Text)
		}
		if got, ok := captured["temperature"].(float64); !ok || got != 0 {
			t.Fatalf("应透传 temperature=0，实际：%v", captured["temperature"])
		}
		if got, ok := captured["top_p"].(float64); !ok || got != 1 {
			t.Fatalf("应透传 top_p=1，实际：%v", captured["top_p"])
		}
		if got, ok := captured["seed"].(float64); !ok || int64(got) != 424242 {
			t.Fatalf("应透传 seed=424242，实际：%v", captured["seed"])
		}
	})

	t.Run("网关拒绝seed返回400时自动剥离seed重试一次", func(t *testing.T) {
		var mu sync.Mutex
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("解码失败：%v", err)
			}
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
			if _, hasSeed := body["seed"]; hasSeed {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown field seed"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cmpl-2","model":"compat-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"total_tokens":5}}`))
		}))
		defer srv.Close()

		m, err := NewChatModel(srv.URL, "sk-test", "compat-model")
		if err != nil {
			t.Fatal(err)
		}
		temp, topP, seed := 0.0, 1.0, int64(99)
		comp, err := m.CompleteWithOptions(context.Background(), "sys", "usr", CompletionOptions{
			MaxTokens: 1024, Temperature: &temp, TopP: &topP, Seed: &seed,
		})
		if err != nil {
			t.Fatalf("剥离 seed 回退后应成功：%v", err)
		}
		if comp.Text != "ok" {
			t.Fatalf("输出不符：%q", comp.Text)
		}
		if len(bodies) != 2 {
			t.Fatalf("应恰好请求 2 次（首次带 seed 400 + 回退去 seed 200），实际 %d 次", len(bodies))
		}
		if _, hasSeed := bodies[1]["seed"]; hasSeed {
			t.Fatalf("回退请求不应再带 seed：%v", bodies[1])
		}
		if got, ok := bodies[1]["temperature"].(float64); !ok || got != 0 {
			t.Fatalf("回退请求应保留 temperature=0：%v", bodies[1]["temperature"])
		}
	})

	t.Run("不兼容推理模型安全跳过temperature/top_p/seed/thinking避免400", func(t *testing.T) {
		for _, name := range []string{"o1", "o1-mini", "o3", "o3-mini", "o4-mini", "deepseek-reasoner", "deepseek-r1", "qwq-32b", "openai/o3-mini"} {
			if ModelSupportsSamplingControls(name) {
				t.Fatalf("推理模型 %q 不应下发确定性采样控制", name)
			}
		}
		for _, name := range []string{"deepseek-flash", "deepseek-v4-pro", "deepseek-v4.1-flash", "gpt-4o", "claude-sonnet-4"} {
			if !ModelSupportsSamplingControls(name) {
				t.Fatalf("常规结构化模型 %q 应支持确定性采样控制", name)
			}
		}

		var captured map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
				t.Fatalf("解码失败：%v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cmpl-r1","model":"deepseek-reasoner","choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"total_tokens":18}}`))
		}))
		defer srv.Close()

		m, err := NewChatModel(srv.URL, "sk-test", "deepseek-reasoner")
		if err != nil {
			t.Fatal(err)
		}
		temp, topP, seed := 0.0, 1.0, int64(42)
		if _, err := m.CompleteWithOptions(context.Background(), "sys", "usr", CompletionOptions{
			MaxTokens: 2048, Temperature: &temp, TopP: &topP, Seed: &seed,
		}); err != nil {
			t.Fatalf("推理模型安全跳过采样参数后应成功：%v", err)
		}
		for _, forbidden := range []string{"temperature", "top_p", "seed", "thinking"} {
			if _, exists := captured[forbidden]; exists {
				t.Fatalf("推理模型请求不应包含 %q 字段：%v", forbidden, captured)
			}
		}
	})

	t.Run("自定义网关拒绝temperature返回400时安全剥离采样参数重试", func(t *testing.T) {
		var mu sync.Mutex
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
			if _, hasTemp := body["temperature"]; hasTemp {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"temperature unsupported"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cmpl-3","model":"custom-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"total_tokens":7}}`))
		}))
		defer srv.Close()

		m, err := NewChatModel(srv.URL, "sk-test", "custom-model")
		if err != nil {
			t.Fatal(err)
		}
		temp, topP, seed := 0.0, 1.0, int64(42)
		comp, err := m.CompleteWithOptions(context.Background(), "sys", "usr", CompletionOptions{
			MaxTokens: 1024, Temperature: &temp, TopP: &topP, Seed: &seed,
		})
		if err != nil || comp.Text != "ok" {
			t.Fatalf("剥离采样参数后应成功：comp=%+v err=%v", comp, err)
		}
		if len(bodies) != 3 {
			t.Fatalf("应依次尝试带seed、去seed、去采样共3次，实际 %d 次", len(bodies))
		}
		if _, hasTemp := bodies[2]["temperature"]; hasTemp {
			t.Fatalf("最终回退请求不应再带 temperature：%v", bodies[2])
		}
	})
}
