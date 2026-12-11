package agentexec

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const SuperAgentID = domain.SuperAgentID

const sessionInstruction = "你是 i3 Composer 的 SuperAgent。结合本会话中已经确认的上下文回答当前问题。你只提供草稿和澄清问题。"

type SessionDraft struct {
	model    *ChatModel
	revision string
	version  string
}

func NewSessionDraft(model *ChatModel, revision string) (*SessionDraft, error) {
	revision = strings.TrimSpace(revision)
	if model == nil || revision == "" || len(revision) > 128 {
		return nil, errors.New("会话草稿需要已配置的模型和固定版本标识")
	}
	// 固定协议、提示词及部署声明的模型版本。切换配置后不能在旧会话中静默换人。
	b, err := json.Marshal([]string{"draft/v1", sessionInstruction, model.endpoint, model.name, revision})
	if err != nil {
		return nil, err
	}
	return &SessionDraft{model: model, revision: revision, version: artifacts.DigestOf(b)}, nil
}

func (d *SessionDraft) Version() string { return d.version }

func (d *SessionDraft) ModelName() string {
	if d == nil || d.model == nil {
		return ""
	}
	return d.model.Name()
}

func (d *SessionDraft) Revision() string {
	if d == nil {
		return ""
	}
	return d.revision
}

// Run 带规则区执行一轮。rules 是本轮生效规则的 prompt 区，由调用方按项目投影拼好
// （见 domain.RulePromptBlock）；空串表示这个项目当前没有生效规则，系统提示词与旧路径相同。
//
// 为什么规则区由调用方传进来而不是 SessionDraft 自己去查：草稿层只认识模型与协议，
// 不持有账本。让它去查规则，就要在 agentexec 里再引一次 store，而规则属于项目，
// 读哪本账只有 BFF 知道。
func (d *SessionDraft) Run(ctx context.Context, history []domain.SessionTranscript, input, rules string) (string, error) {
	return d.RunTurn(ctx, domain.TurnRequest{History: history, Input: input, Rules: rules})
}

// RunTurn 接受完整的 TurnRequest（含可选 PageContext），供默认草稿模式与后续 P0-2 统一对齐。
// 当 PageContext 为空时，拼出的系统提示词与既有 Run 逐字节一致。
func (d *SessionDraft) RunTurn(ctx context.Context, req domain.TurnRequest) (string, error) {
	messages := make([]chatMessage, 0, 2+2*len(req.History))
	system := sessionInstruction
	if req.Rules != "" {
		system += "\n\n" + req.Rules
	}
	if ctxNote := formatPageContextHint(req.PageContext); ctxNote != "" {
		system += "\n\n" + ctxNote
	}
	messages = append(messages, chatMessage{Role: "system", Content: system})
	for _, turn := range req.History {
		messages = append(messages,
			chatMessage{Role: "user", Content: turn.Input},
			chatMessage{Role: "assistant", Content: turn.Reply})
	}
	messages = append(messages, chatMessage{Role: "user", Content: req.Input})
	completion, err := d.model.completeMessages(ctx, messages)
	return completion.Text, err
}

func formatPageContextHint(pc *domain.SessionPageContext) string {
	if pc == nil {
		return ""
	}
	var parts []string
	if pc.View != "" {
		parts = append(parts, "视图="+pc.View)
	}
	if pc.ProjectID != "" {
		parts = append(parts, "项目="+pc.ProjectID)
	}
	if pc.UnitID != "" {
		parts = append(parts, "交付单元="+pc.UnitID)
	}
	if pc.ItemID != "" {
		parts = append(parts, "工作项="+pc.ItemID)
	}
	if pc.Artifact != "" {
		parts = append(parts, "制品="+pc.Artifact)
	}
	if pc.URL != "" {
		parts = append(parts, "URL="+pc.URL)
	}
	if len(parts) == 0 {
		return ""
	}
	return "当前用户页面上下文：" + strings.Join(parts, "，") + "。"
}

const (
	DefaultMaxToolSteps   = 8
	maxToolResultBytes    = 24 << 10
)

// ToolHandler 执行单个工具调用，返回回传给大模型的 JSON 或文本结果。
type ToolHandler func(ctx context.Context, call ToolCall) (string, error)

// ToolLoopConfig 描述一次带多轮 Tool Calling 的 Super Agent 推理配置。
type ToolLoopConfig struct {
	SystemPrompt string
	History      []domain.SessionTranscript
	Input        string
	Tools        []ToolDef
	Handler      ToolHandler
	MaxSteps     int
	MaxTokens    int
}

// RunToolLoop 在单次会话轮次内执行多轮 OpenAI 兼容 Tool Calling 循环：
//   - 上限 MaxSteps（默认 8 步）防死循环；
//   - 每步及每次工具调用前检查 ctx.Done()，支持 /cancel 中途取消；
//   - 工具返回错误时序列化为结构化 JSON 回传给模型，让模型优雅解释而非粗暴中断整轮。
func (m *ChatModel) RunToolLoop(ctx context.Context, cfg ToolLoopConfig) (string, error) {
	if m == nil {
		return "", errors.New("未配置模型客户端")
	}
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxToolSteps
	}
	maxTokens := cfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	messages := make([]ToolMessage, 0, 2+2*len(cfg.History)+maxSteps*2)
	if strings.TrimSpace(cfg.SystemPrompt) != "" {
		messages = append(messages, ToolMessage{Role: "system", Content: cfg.SystemPrompt})
	}
	for _, turn := range cfg.History {
		messages = append(messages,
			ToolMessage{Role: "user", Content: turn.Input},
			ToolMessage{Role: "assistant", Content: turn.Reply})
	}
	messages = append(messages, ToolMessage{Role: "user", Content: cfg.Input})

	for step := 0; step < maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		turn, err := m.CompleteWithTools(ctx, messages, cfg.Tools, maxTokens)
		if err != nil {
			return "", err
		}
		if len(turn.ToolCalls) == 0 {
			return turn.Text, nil
		}
		messages = append(messages, ToolMessage{
			Role:      "assistant",
			Content:   turn.Text,
			ToolCalls: turn.ToolCalls,
		})
		for _, tc := range turn.ToolCalls {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var content string
			if cfg.Handler == nil {
				content = `{"ok":false,"error":"未注册工具执行器"}`
			} else {
				out, toolErr := cfg.Handler(ctx, tc)
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				if toolErr != nil {
					b, _ := json.Marshal(map[string]any{"ok": false, "tool": tc.Name, "error": toolErr.Error()})
					content = string(b)
				} else {
					content = out
				}
			}
			if len(content) > maxToolResultBytes {
				content = string([]rune(content)[:maxToolResultBytes/3]) + "\n…（工具返回内容过长已截断）"
			}
			messages = append(messages, ToolMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    content,
			})
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// 达到最大工具步数后关闭工具列表做一次收尾总结，保证给用户返回明确结论。
	messages = append(messages, ToolMessage{
		Role:    "user",
		Content: "已达到本轮最大工具调用步数，请直接基于已获取的真实结果，用简洁清晰的简体中文 Markdown 总结答复用户，并说明如有未完成项该如何继续。",
	})
	finalTurn, err := m.CompleteWithTools(ctx, messages, nil, maxTokens)
	if err != nil {
		return "", err
	}
	return finalTurn.Text, nil
}
