package agentexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrOutputTruncated 表示模型输出达到 max_tokens 上限提前截断（finish_reason=="length"）（#IL281E）。
var ErrOutputTruncated = errors.New("模型输出达到 max_tokens 上限被截断")

// ModelCallError 记录 HTTP 模型调用的状态码与可重试分类，
// 便于上层对瞬时网络/超时/限流/5xx 做同模型有界重试，区分于不可重试的配置错误。
type ModelCallError struct {
	StatusCode int
	Retryable  bool
	Err        error
}

func (e *ModelCallError) Error() string {
	if e == nil || e.Err == nil {
		return "模型调用失败"
	}
	return e.Err.Error()
}

func (e *ModelCallError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsRetryableModelError 判一次模型调用失败是否属于瞬时故障（超时/断连/HTTP 429/5xx）。
func IsRetryableModelError(err error) bool {
	if err == nil {
		return false
	}
	var mce *ModelCallError
	if errors.As(err, &mce) {
		return mce.Retryable
	}
	return false
}

// ModelSupportsSamplingControls 判模型是否支持显式下发 temperature / top_p / seed / thinking:disabled。
// 已知不兼容的推理模型（如 OpenAI o1/o3/o4、DeepSeek R1/reasoner、QwQ、*-thinking）安全跳过，
// 避免触发网关 HTTP 400 报错（#IL6J17）。
func ModelSupportsSamplingControls(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	if m == "" {
		return true
	}
	// 去掉 provider 前缀（如 openai/o3-mini、deepseek/deepseek-reasoner）
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		m = m[idx+1:]
	}
	if m == "o1" || strings.HasPrefix(m, "o1-") ||
		m == "o3" || strings.HasPrefix(m, "o3-") ||
		m == "o4" || strings.HasPrefix(m, "o4-") ||
		strings.HasPrefix(m, "qwq") {
		return false
	}
	for _, token := range []string{"reasoner", "-r1", "_r1", "thinking"} {
		if strings.Contains(m, token) {
			return false
		}
	}
	if m == "r1" || strings.HasPrefix(m, "deepseek-r1") {
		return false
	}
	return true
}
// OutputTruncatedError 是 HTTP 后端因 finish_reason=length 截断时的结构化错误，
// 保留实际消耗的 tokens 与模型名，同时通过 Unwrap 兼容 errors.Is(err, ErrOutputTruncated)（#IL53N2）。
type OutputTruncatedError struct {
	Model     string
	MaxTokens int
	Tokens    int
}

func (e *OutputTruncatedError) Error() string {
	return fmt.Sprintf("%v（finish_reason=length, max_tokens=%d, tokens=%d）：模型未返回完整产出，请缩小任务范围后重试",
		ErrOutputTruncated, e.MaxTokens, e.Tokens)
}

func (e *OutputTruncatedError) Unwrap() error { return ErrOutputTruncated }

// ChatModel 是平台员工的模型客户端：默认走方舟 Agent Plan 的 OpenAI 兼容接口，
// 也可切换为 CLI 后端（见 cli_model.go）调用本机 claude CLI。密钥只在服务端或子进程环境使用。
type ChatModel struct {
	endpoint string
	key      string
	name     string
	client   *http.Client
	// 以下字段仅在 CLI 后端（cliBinary 非空）时使用；HTTP 路径保持原样。
	cliBinary  string
	cliModel   string
	cliTimeout time.Duration
}

func NewChatModel(baseURL, key, name string) (*ChatModel, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) {
		return nil, errors.New("模型接口必须使用 HTTPS（本地回环测试除外）")
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(name) == "" {
		return nil, errors.New("模型密钥和模型名称不能为空")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/chat/completions"
	return &ChatModel{endpoint: u.String(), key: strings.TrimSpace(key), name: strings.TrimSpace(name),
		client: &http.Client{
			Timeout: 300 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}}, nil
}

func (m *ChatModel) Name() string {
	if m == nil {
		return ""
	}
	return m.name
}

// WithModel 返回共享底层 HTTP 客户端、接口地址与密钥但仅替换模型名的轻量浅拷贝，
// 用于单次请求按平台员工配置覆盖模型，绝不污染全局默认模型实例（#IL2BY7）。
// 当 m 为 nil、model 留空或与当前模型相同时直接返回原指针 m。
func (m *ChatModel) WithModel(model string) *ChatModel {
	if m == nil {
		return nil
	}
	override := strings.TrimSpace(model)
	if m.isCLI() {
		// CLI 模式只覆盖模型名；是否真的传 --model 由 cliModel 决定（显式覆盖才传）。
		if override == "" || (override == m.name && override == m.cliModel) {
			return m
		}
		cp := *m
		cp.name = override
		cp.cliModel = override
		return &cp
	}
	if override == "" || override == m.name {
		return m
	}
	cp := *m
	cp.name = override
	return &cp
}

// Request 描述单次文本补全调用参数，允许通过 Model 字段仅在本次请求覆盖模型名。
type Request struct {
	Model       string
	Instruction string
	Task        string
	MaxTokens   int
}

// CompleteRequest 执行一次单轮补全；当 req.Model 非空时仅对本次请求生效，不改变原实例模型名。
func (m *ChatModel) CompleteRequest(ctx context.Context, req Request) (Completion, error) {
	if m == nil {
		return Completion{}, errors.New("未配置模型客户端")
	}
	return m.WithModel(req.Model).CompleteWithMaxTokens(ctx, req.Instruction, req.Task, req.MaxTokens)
}

type Completion struct {
	Text      string `json:"text"`
	Model     string `json:"model"`
	RequestID string `json:"requestId"`
	Tokens    int    `json:"tokens,omitempty"`
	Ms        int64  `json:"ms"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ToolDef 描述一个可供大模型调用的 OpenAI 兼容 function tool。
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall 表示大模型返回的一次工具调用指令。
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolMessage 是多轮 Tool Calling 对话中的单条消息（system / user / assistant / tool）。
type ToolMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolTurnResult 是单次带工具模型请求的解析结果。
type ToolTurnResult struct {
	Text         string
	ToolCalls    []ToolCall
	FinishReason string
	Model        string
	RequestID    string
	Tokens       int
	Ms           int64
}

// CompletionOptions 控制单次文本补全的采样与长度参数（#IL5685）。
// 仅在字段非空时写入请求 JSON，保持既有调用默认行为不变。
type CompletionOptions struct {
	MaxTokens   int
	Temperature *float64
	TopP        *float64
	Seed        *int64
}

// Complete 仅返回完整的模型产出。上游失败或截断时由调用方展示错误。
func (m *ChatModel) Complete(ctx context.Context, instruction, task string) (Completion, error) {
	return m.CompleteWithMaxTokens(ctx, instruction, task, 4096)
}

// CompleteWithMaxTokens 允许代码生成等多文件输出场景显式扩大 max_tokens 预算，避免输出被截断。
func (m *ChatModel) CompleteWithMaxTokens(ctx context.Context, instruction, task string, maxTokens int) (Completion, error) {
	return m.CompleteWithOptions(ctx, instruction, task, CompletionOptions{MaxTokens: maxTokens})
}

// CompleteWithOptions 允许调用方固定 temperature / top_p / seed 以提高结构化生成的可复现性。
func (m *ChatModel) CompleteWithOptions(ctx context.Context, instruction, task string, opts CompletionOptions) (Completion, error) {
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 4096
	}
	return m.completeMessagesWithOptions(ctx, []chatMessage{
		{Role: "system", Content: instruction},
		{Role: "user", Content: task},
	}, opts)
}

func (m *ChatModel) completeMessages(ctx context.Context, messages []chatMessage) (Completion, error) {
	return m.completeMessagesWithOptions(ctx, messages, CompletionOptions{MaxTokens: 4096})
}

// CompleteWithTools 发送支持 OpenAI 兼容 function calling（tools / tool_calls）的单步对话请求。
// 兼容 finish_reason=="tool_calls" 与 "stop"（以及部分厂商返回 tool_calls 但 finish_reason 为 stop 的情况）；
// 若上游因不支持 tools 参数返回 HTTP 400，则自动降级为无工具普通文本请求以保障可用性。
func (m *ChatModel) CompleteWithTools(ctx context.Context, messages []ToolMessage, tools []ToolDef, maxTokens int) (ToolTurnResult, error) {
	if m.isCLI() {
		return ToolTurnResult{}, ErrCLIToolsUnsupported
	}
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	res, statusCode, err := m.doCompleteWithTools(ctx, messages, tools, maxTokens)
	if err != nil && statusCode == http.StatusBadRequest && len(tools) > 0 {
		// 上游若不接受 tools 参数，自动剥离 tools 降级为普通对话一次。
		plain := make([]ToolMessage, 0, len(messages))
		for _, msg := range messages {
			if msg.Role == "tool" {
				plain = append(plain, ToolMessage{Role: "user", Content: "[工具执行结果]\n" + msg.Content})
				continue
			}
			if msg.Role == "assistant" && len(msg.ToolCalls) > 0 && strings.TrimSpace(msg.Content) == "" {
				continue
			}
			plain = append(plain, ToolMessage{Role: msg.Role, Content: msg.Content})
		}
		fallback, _, fbErr := m.doCompleteWithTools(ctx, plain, nil, maxTokens)
		if fbErr == nil {
			return fallback, nil
		}
	}
	return res, err
}

func (m *ChatModel) doCompleteWithTools(ctx context.Context, messages []ToolMessage, tools []ToolDef, maxTokens int) (ToolTurnResult, int, error) {
	if m.isCLI() {
		return ToolTurnResult{}, 0, ErrCLIToolsUnsupported
	}
	wireMsgs := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		entry := map[string]any{"role": msg.Role}
		if msg.Role == "tool" {
			entry["tool_call_id"] = msg.ToolCallID
			entry["content"] = msg.Content
		} else if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			if msg.Content != "" {
				entry["content"] = msg.Content
			} else {
				entry["content"] = ""
			}
			calls := make([]map[string]any, 0, len(msg.ToolCalls))
			for _, tc := range msg.ToolCalls {
				args := tc.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				calls = append(calls, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": args,
					},
				})
			}
			entry["tool_calls"] = calls
		} else {
			entry["content"] = msg.Content
		}
		wireMsgs = append(wireMsgs, entry)
	}
	payload := map[string]any{
		"model":      m.name,
		"messages":   wireMsgs,
		"max_tokens": maxTokens,
		"thinking":   map[string]string{"type": "disabled"},
	}
	if len(tools) > 0 {
		wireTools := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			wireTools = append(wireTools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  params,
				},
			})
		}
		payload["tools"] = wireTools
		payload["tool_choice"] = "auto"
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return ToolTurnResult{}, 0, err
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(data))
	if err != nil {
		return ToolTurnResult{}, 0, errors.New("无法创建模型请求")
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ToolTurnResult{}, 0, ctx.Err()
		}
		return ToolTurnResult{}, 0, errors.New("模型接口连接失败或超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ToolTurnResult{}, resp.StatusCode, fmt.Errorf("模型接口返回 HTTP %d", resp.StatusCode)
	}
	var result struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&result); err != nil {
		return ToolTurnResult{}, resp.StatusCode, errors.New("无法读取模型回复")
	}
	if len(result.Choices) == 0 || result.ID == "" || result.Model == "" {
		return ToolTurnResult{}, resp.StatusCode, errors.New("模型回复缺少产出或调用信息")
	}
	choice := result.Choices[0]
	redact := func(s string) string { return strings.ReplaceAll(s, m.key, "[已隐藏]") }
	toolCalls := make([]ToolCall, 0, len(choice.Message.ToolCalls))
	for i, tc := range choice.Message.ToolCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			continue
		}
		id := strings.TrimSpace(tc.ID)
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:        id,
			Name:      name,
			Arguments: tc.Function.Arguments,
		})
	}
	text := redact(strings.TrimSpace(choice.Message.Content))
	// 无论是否携带 tool_calls，只要 finish_reason=="length" 都意味着输出（含半截工具参数 JSON）已被截断，必须显式报错拦截（#IL281E）。
	if choice.FinishReason == "length" {
		return ToolTurnResult{}, resp.StatusCode, &OutputTruncatedError{
			Model: redact(result.Model), MaxTokens: maxTokens, Tokens: result.Usage.TotalTokens,
		}
	}
	if len(toolCalls) == 0 && (choice.FinishReason != "stop" || text == "") {
		return ToolTurnResult{}, resp.StatusCode, errors.New("模型未返回完整产出，请缩小任务范围后重试")
	}
	return ToolTurnResult{
		Text:         text,
		ToolCalls:    toolCalls,
		FinishReason: choice.FinishReason,
		Model:        redact(result.Model),
		RequestID:    redact(result.ID),
		Tokens:       result.Usage.TotalTokens,
		Ms:           time.Since(start).Milliseconds(),
	}, resp.StatusCode, nil
}

func (m *ChatModel) completeMessagesWithOptions(ctx context.Context, messages []chatMessage, opts CompletionOptions) (Completion, error) {
	if m.isCLI() {
		return m.completeWithCLI(ctx, messages)
	}
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	allowSampling := ModelSupportsSamplingControls(m.name)
	buildPayload := func(includeSampling, includeSeed bool) map[string]any {
		p := map[string]any{
			"model":      m.name,
			"messages":   messages,
			"max_tokens": maxTokens,
		}
		if includeSampling {
			p["thinking"] = map[string]string{"type": "disabled"}
			if opts.Temperature != nil {
				p["temperature"] = *opts.Temperature
			}
			if opts.TopP != nil {
				p["top_p"] = *opts.TopP
			}
			if includeSeed && opts.Seed != nil {
				p["seed"] = *opts.Seed
			}
		}
		return p
	}
	comp, statusCode, err := m.doCompleteMessages(ctx, buildPayload(allowSampling, allowSampling), maxTokens)
	if err != nil && statusCode == http.StatusBadRequest && allowSampling && opts.Seed != nil {
		// 部分 OpenAI 兼容网关不认 seed 字段会返回 HTTP 400：自动剥离 seed 回退一次，保留 temperature 与 top_p。
		fb, fbCode, fbErr := m.doCompleteMessages(ctx, buildPayload(true, false), maxTokens)
		if fbErr == nil {
			return fb, nil
		}
		statusCode, err = fbCode, fbErr
	}
	if err != nil && statusCode == http.StatusBadRequest && allowSampling && (opts.Temperature != nil || opts.TopP != nil) {
		// 少数推理模型或自定义网关拒收 temperature / top_p / thinking 字段：安全剥离采样控制再试一次，避免 HTTP 400 误杀。
		fb, _, fbErr := m.doCompleteMessages(ctx, buildPayload(false, false), maxTokens)
		if fbErr == nil {
			return fb, nil
		}
	}
	return comp, err
}

func (m *ChatModel) doCompleteMessages(ctx context.Context, payload map[string]any, maxTokens int) (Completion, int, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return Completion{}, 0, err
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(data))
	if err != nil {
		return Completion{}, 0, errors.New("无法创建模型请求")
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Completion{}, 0, ctx.Err()
		}
		return Completion{}, 0, &ModelCallError{Retryable: true, Err: errors.New("模型接口连接失败或超时")}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500
		return Completion{}, resp.StatusCode, &ModelCallError{
			StatusCode: resp.StatusCode,
			Retryable:  retryable,
			Err:        fmt.Errorf("模型接口返回 HTTP %d", resp.StatusCode),
		}
	}
	var result struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message      chatMessage `json:"message"`
			FinishReason string      `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return Completion{}, resp.StatusCode, &ModelCallError{StatusCode: resp.StatusCode, Retryable: true, Err: errors.New("无法读取模型回复")}
	}
	if len(result.Choices) == 0 || result.ID == "" || result.Model == "" {
		return Completion{}, resp.StatusCode, &ModelCallError{StatusCode: resp.StatusCode, Retryable: true, Err: errors.New("模型回复缺少产出或调用信息")}
	}
	choice := result.Choices[0]
	redact := func(s string) string { return strings.ReplaceAll(s, m.key, "[已隐藏]") }
	if choice.FinishReason == "length" {
		return Completion{}, resp.StatusCode, &OutputTruncatedError{
			Model: redact(result.Model), MaxTokens: maxTokens, Tokens: result.Usage.TotalTokens,
		}
	}
	if choice.FinishReason != "stop" || strings.TrimSpace(choice.Message.Content) == "" {
		return Completion{}, resp.StatusCode, errors.New("模型未返回完整产出，请缩小任务范围后重试")
	}
	return Completion{
		Text: redact(strings.TrimSpace(choice.Message.Content)), Model: redact(result.Model),
		RequestID: redact(result.ID), Tokens: result.Usage.TotalTokens, Ms: time.Since(start).Milliseconds(),
	}, resp.StatusCode, nil
}
