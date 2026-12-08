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

// ChatModel 调用方舟 Agent Plan 的 OpenAI 兼容接口。密钥只在服务端使用。
type ChatModel struct {
	endpoint string
	key      string
	name     string
	client   *http.Client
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
			Timeout: 90 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}}, nil
}

func (m *ChatModel) Name() string { return m.name }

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

// Complete 仅返回完整的模型产出。上游失败或截断时由调用方展示错误。
func (m *ChatModel) Complete(ctx context.Context, instruction, task string) (Completion, error) {
	return m.completeMessages(ctx, []chatMessage{
		{Role: "system", Content: instruction},
		{Role: "user", Content: task},
	})
}

func (m *ChatModel) completeMessages(ctx context.Context, messages []chatMessage) (Completion, error) {
	data, err := json.Marshal(map[string]any{
		"model":      m.name,
		"messages":   messages,
		"max_tokens": 4096,
		"thinking":   map[string]string{"type": "disabled"},
	})
	if err != nil {
		return Completion{}, err
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(data))
	if err != nil {
		return Completion{}, errors.New("无法创建模型请求")
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return Completion{}, errors.New("模型接口连接失败或超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Completion{}, fmt.Errorf("模型接口返回 HTTP %d", resp.StatusCode)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&result); err != nil {
		return Completion{}, errors.New("无法读取模型回复")
	}
	if len(result.Choices) == 0 || result.ID == "" || result.Model == "" {
		return Completion{}, errors.New("模型回复缺少产出或调用信息")
	}
	choice := result.Choices[0]
	if choice.FinishReason != "stop" || strings.TrimSpace(choice.Message.Content) == "" {
		return Completion{}, errors.New("模型未返回完整产出，请缩小任务范围后重试")
	}
	redact := func(s string) string { return strings.ReplaceAll(s, m.key, "[已隐藏]") }
	return Completion{
		Text: redact(strings.TrimSpace(choice.Message.Content)), Model: redact(result.Model),
		RequestID: redact(result.ID), Tokens: result.Usage.TotalTokens, Ms: time.Since(start).Milliseconds(),
	}, nil
}
