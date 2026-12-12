package agentexec

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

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
	messages = append(messages, chatMessage{Role: "user", Content: ComposeUserInput(req.Input, req.Attachments)})
	// 每轮可选覆盖模型（Gitee #IL2D3K）：WithModel 是浅拷贝，不污染全局默认实例。
	completion, err := d.model.WithModel(req.Model).completeMessages(ctx, messages)
	return completion.Text, err
}

// 附件在主消息之后拼接，格式固定、可核对（Gitee #IL2D3O）：
//
//	<附件 name="BRD.md" digest="sha256:…">
//	正文
//	</附件>
//
// 单条附件的正文裁剪由 BFF 按 maxSessionContext 预算完成并写明「已截断」，这里不再截断，
// 否则模型实际收到的字节与账本里提交的引用对不上。
// ComposeUserInput 拼出模型实际收到的本轮用户消息；BFF 也用它算上下文字节量，
// 保证「判超限」与「真正发给模型」是同一份文本。
func ComposeUserInput(input string, attachments []domain.SessionAttachment) string {
	if len(attachments) == 0 {
		return input
	}
	var b strings.Builder
	b.WriteString(input)
	for _, att := range attachments {
		b.WriteString("\n\n<附件 name=\"")
		b.WriteString(att.Name)
		b.WriteString("\" digest=\"")
		b.WriteString(att.Digest)
		b.WriteString("\">\n")
		b.WriteString(att.Text)
		b.WriteString("\n</附件>")
	}
	return b.String()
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
	DefaultMaxToolSteps = 8
	maxToolResultBytes  = 24 << 10
)

// ToolHandler 执行单个工具调用，返回回传给大模型的 JSON 或文本结果。
type ToolHandler func(ctx context.Context, call ToolCall) (string, error)

// ToolLoopConfig 描述一次带多轮 Tool Calling 的推理配置。
type ToolLoopConfig struct {
	// Model 可选的单次请求模型覆盖；留空时沿用 ChatModel 默认模型名，不污染全局实例。
	Model          string
	SystemPrompt   string
	History        []domain.SessionTranscript
	Input          string
	Tools          []ToolDef
	Handler        ToolHandler
	MaxSteps       int
	MaxTokens      int
	MaxResultBytes int
	OnStep         func(step int, toolNames []string)
}

// ToolLoopResult 汇总多轮 Tool Calling 的最终回复与真实模型消耗元数据，便于账本如实留痕（#IL281E）。
type ToolLoopResult struct {
	Text           string
	Model          string
	Tokens         int
	Ms             int64
	RequestID      string
	Steps          int
	ToolCallsCount int
}

// truncateToolResultBytes 按 UTF-8 字节上限在完整 rune 边界处安全截断，
// 避免 4 字节 UTF-8（如 emoji）场景下用字节比例切片 []rune 触发越界 panic（#IL281E）。
func truncateToolResultBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut] + "\n…（工具返回内容过长已截断）"
}

// RunToolLoop 在单次会话轮次内执行多轮 OpenAI 兼容 Tool Calling 循环，向后兼容仅需最终文本的调用方。
func (m *ChatModel) RunToolLoop(ctx context.Context, cfg ToolLoopConfig) (string, error) {
	res, err := m.RunToolLoopDetailed(ctx, cfg)
	return res.Text, err
}

// RunToolLoopDetailed 在单次会话轮次内执行多轮 OpenAI 兼容 Tool Calling 循环并返回累计观测指标：
//   - 上限 MaxSteps（默认 8 步）防死循环；
//   - 每步及每次工具调用前检查 ctx.Done()，支持 /cancel 中途取消；
//   - 工具返回错误时序列化为结构化 JSON 回传给模型，让模型优雅解释而非粗暴中断整轮。
func (m *ChatModel) RunToolLoopDetailed(ctx context.Context, cfg ToolLoopConfig) (ToolLoopResult, error) {
	if m == nil {
		return ToolLoopResult{}, errors.New("未配置模型客户端")
	}
	// 通过浅拷贝应用单次模型覆盖，确保并发请求与全局默认模型彼此隔离。
	callModel := m.WithModel(cfg.Model)
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxToolSteps
	}
	maxTokens := cfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	maxResultBytes := cfg.MaxResultBytes
	if maxResultBytes <= 0 {
		maxResultBytes = maxToolResultBytes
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

	start := time.Now()
	var (
		res         ToolLoopResult
		totalTurnMs int64
	)
	recordTurn := func(turn ToolTurnResult) {
		res.Steps++
		res.Tokens += turn.Tokens
		totalTurnMs += turn.Ms
		if turn.Model != "" {
			res.Model = turn.Model
		}
		if turn.RequestID != "" {
			res.RequestID = turn.RequestID
		}
	}
	finalizeMs := func() {
		elapsed := time.Since(start).Milliseconds()
		if elapsed < totalTurnMs {
			elapsed = totalTurnMs
		}
		res.Ms = elapsed
	}

	for step := 0; step < maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			finalizeMs()
			return res, err
		}
		turn, err := callModel.CompleteWithTools(ctx, messages, cfg.Tools, maxTokens)
		if err != nil {
			finalizeMs()
			return res, err
		}
		recordTurn(turn)
		if len(turn.ToolCalls) == 0 {
			res.Text = turn.Text
			finalizeMs()
			return res, nil
		}
		res.ToolCallsCount += len(turn.ToolCalls)
		if cfg.OnStep != nil {
			names := make([]string, 0, len(turn.ToolCalls))
			for _, tc := range turn.ToolCalls {
				names = append(names, tc.Name)
			}
			cfg.OnStep(res.Steps, names)
		}
		messages = append(messages, ToolMessage{
			Role:      "assistant",
			Content:   turn.Text,
			ToolCalls: turn.ToolCalls,
		})
		for _, tc := range turn.ToolCalls {
			if err := ctx.Err(); err != nil {
				finalizeMs()
				return res, err
			}
			var content string
			if cfg.Handler == nil {
				content = `{"ok":false,"error":"未注册工具执行器"}`
			} else {
				out, toolErr := cfg.Handler(ctx, tc)
				if ctx.Err() != nil {
					finalizeMs()
					return res, ctx.Err()
				}
				if toolErr != nil {
					b, _ := json.Marshal(map[string]any{"ok": false, "tool": tc.Name, "error": toolErr.Error()})
					content = string(b)
				} else {
					content = out
				}
			}
			content = truncateToolResultBytes(content, maxResultBytes)
			messages = append(messages, ToolMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    content,
			})
		}
	}
	if err := ctx.Err(); err != nil {
		finalizeMs()
		return res, err
	}
	// 达到最大工具步数后关闭工具列表做一次收尾总结，保证给用户返回明确结论。
	messages = append(messages, ToolMessage{
		Role:    "user",
		Content: "已达到本轮最大工具调用步数，请直接基于已获取的真实结果，用简洁清晰的简体中文 Markdown 总结答复用户，并说明如有未完成项该如何继续。",
	})
	finalTurn, err := callModel.CompleteWithTools(ctx, messages, nil, maxTokens)
	if err != nil {
		finalizeMs()
		return res, err
	}
	recordTurn(finalTurn)
	res.Text = finalTurn.Text
	finalizeMs()
	return res, nil
}
