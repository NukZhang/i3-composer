package bff

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 与具体 Agent 对话（Gitee #IL2RJ3）。
//
// 背景：会话的 AgentID 字段本来就存在（store.SessionCreated.AgentID），但创建入口和读取
// 校验都把它写死成 SuperAgent。Agent 工厂的卡片要看得到「这一位现在在哪个单元·工作项·阶段」，
// 也要能直接跟它说话——那就得让会话记下「正在跟谁说话」，而不是让每个 Agent 的对话都冒充
// SuperAgent 作答。
//
// 取舍：只为「无项目绑定」的会话放开具体 Agent。项目协调会话（Session.Binding）的 Goal /
// Dispatch 身份由 SuperAgent 独占，换一个 Agent 去协调项目会让 dispatch 与拍板归属说不清；
// 这类会话继续要求 AgentID=superagent（越权/不一致一律 403，且不落事实）。
//
// 另一个取舍是执行路径：具体 Agent 的会话只按它自己的定义作答（岗位提示词 + 各自启用状态 +
// 项目规则区），不挂 SuperAgent 的 17 项业务工具。工具是「能改动工作台」的能力，给每个
// 被交付的 Agent 开放会绕过准入与拍板；对话入口要的是「问清楚这一位在干什么」，不是给它动手。

// errAgentSessionUnavailable 表示这个 Agent 现在不能直接对话：已停用，或这一侧还没接入模型。
// 它发生在任何事实落账之前：被拒的请求不新增会话、不写消息。
// 未登记是另一回事（见 sessionAgentOf 的 errNotFound）：那不是「现在不能」，是「没有这一位」。
var errAgentSessionUnavailable = errors.New("这个 Agent 暂不能直接对话")

// sessionCreationAgent 解析创建会话时要落账的 AgentID。
//   - 空值沿用 SuperAgent：旧的创建入口与页面请求不带 agentId 时行为不变；
//   - 不按标题猜归属：会话标题是给人看的，不是归属依据。
//   - 指定了具体 Agent 时要求它能直接对话（已登记或内置、未停用）；读不到就拒绝，
//     这一步在任何事实落账之前，被拒的请求不新增会话、不写索引。
func (s *Server) sessionCreationAgent(ctx context.Context, requested string) (string, error) {
	agentID := strings.TrimSpace(requested)
	if agentID == "" || agentID == agentexec.SuperAgentID {
		return agentexec.SuperAgentID, nil
	}
	a, err := s.sessionAgentOf(ctx, agentID)
	if err != nil {
		return "", err
	}
	if _, err := s.agentSessionPrompt(ctx, a); err != nil {
		return "", err
	}
	return a.ID, nil
}

// sessionAllowsAgentTurn 判这条会话的当事人是否还能作答。
// 项目协调会话（Binding）固定归 SuperAgent：Goal / Dispatch 身份只属于它；
// 无绑定的会话允许具体 Agent，但必须是可对话主体（停用后立即拒绝，不留事实）。
func (s *Server) sessionAllowsAgentTurn(ctx context.Context, view store.SessionView) bool {
	if view.Session.Binding != nil {
		return view.Session.AgentID == agentexec.SuperAgentID
	}
	if view.Session.AgentID == "" {
		return false
	}
	if view.Session.AgentID == agentexec.SuperAgentID {
		return true
	}
	if _, err := s.sessionAgentOf(ctx, view.Session.AgentID); err != nil {
		return false
	}
	return true
}

// sessionAgentTurnActor 是规则印记的发起主体：SuperAgent 会话沿用人类角色（这次对话是角色发起的），
// 具体 Agent 的会话用 Agent ID（与平台员工派发写印记的口径一致），这样回查时认得出是哪一位答的。
func sessionAgentTurnActor(view store.SessionView) string {
	if view.Session.AgentID == "" || view.Session.AgentID == agentexec.SuperAgentID {
		return view.LastActor
	}
	return view.Session.AgentID
}

// sessionAgentTurnKey 是印记的幂等键。沿用各自既有的轮次前缀，另加 Agent 维度避免同号轮次互相覆盖。
func sessionAgentTurnKey(view store.SessionView, turnID string) string {
	if view.Session.AgentID == "" || view.Session.AgentID == agentexec.SuperAgentID {
		return "superagent-turn/" + turnID
	}
	return "agent-turn/" + view.Session.AgentID + "/" + turnID
}

// sessionAgentName 返回会话当事人的显示名。superagent 保持既有称呼，其余取账本定义。
func sessionAgentName(a *domain.Agent) string {
	if a == nil {
		return ""
	}
	if strings.TrimSpace(a.Name) != "" {
		return a.Name
	}
	return a.ID
}

// sessionAgentOf 校验会话当事人是否可对话：必须是 superagent、已登记 Agent 或内置平台员工。
// 未登记返回 errNotFound（「没有这一位」），读不到主体本身返回真实错误；
// 两者都不落账，调用方按错误映射拒绝，页面能分清「查无此 Agent」与「现在不能用」。
func (s *Server) sessionAgentOf(ctx context.Context, id string) (*domain.Agent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errAgentSessionUnavailable
	}
	if id == agentexec.SuperAgentID {
		return &domain.Agent{ID: agentexec.SuperAgentID, Name: "SuperAgent"}, nil
	}
	av, err := s.loadAgents(ctx)
	if err != nil {
		return nil, err
	}
	if a := av.Agents[id]; a != nil {
		return a, nil
	}
	// 洁净环境（未灌入演示种子）里内置 7 名平台员工还没登记在 agents 账本上，
	// 与 /api/worker、/api/workers/activity 一致地按内置岗位表回退。
	if domain.IsPlatformWorker(id) {
		def := defaultPlatformWorkerOf(id)
		return &domain.Agent{ID: id, Name: def.Name, Spe: def.Spe, Role: def.Role, Prompt: def.Prompt}, nil
	}
	return nil, fmt.Errorf("%w：Agent %s 未登记", errNotFound, id)
}

// agentSessionPrompt 拼出具体 Agent 的作答提示词：岗位身份 + 它自己的定义 + 启停状态。
// 平台员工沿用其启用状态与补充系统提示词；已停用即拒绝，避免「停用了却还在对话里出结论」。
func (s *Server) agentSessionPrompt(ctx context.Context, a *domain.Agent) (string, error) {
	if a == nil || a.ID == "" {
		return "", errAgentSessionUnavailable
	}
	base := strings.TrimSpace(a.Prompt)
	var b strings.Builder
	name := sessionAgentName(a)
	fmt.Fprintf(&b, "你是 %s（%s），i3 Composer 交付工作台里的数字执行者。\n", name, a.ID)
	if strings.TrimSpace(a.Spe) != "" {
		fmt.Fprintf(&b, "岗位职责：%s。\n", strings.TrimSpace(a.Spe))
	}
	if a.Product {
		b.WriteString("你是这个项目的交付产物；回答以你自己的定义与工具边界为准。\n")
	}
	if base != "" {
		b.WriteString("\n")
		b.WriteString(base)
		b.WriteString("\n")
	}
	if a.ID != agentexec.SuperAgentID && domain.IsPlatformWorker(a.ID) {
		rt, err := s.ResolveWorkerRuntime(ctx, a.ID)
		if err != nil {
			return "", err
		}
		if !rt.Enabled {
			return "", fmt.Errorf("%w：%s 已停用", errAgentSessionUnavailable, name)
		}
		if extra := strings.TrimSpace(rt.SystemPromptExtra); extra != "" {
			b.WriteString("\n【补充系统提示词】\n")
			b.WriteString(extra)
			b.WriteString("\n")
		}
	}
	b.WriteString("\n对话要求：只提供草稿、判断与澄清问题；涉及工作台状态、制品、门禁、交付历史时说明依据，")
	b.WriteString("读不到证据就如实说「判不了」，不要猜，也不要声称自己已经执行了需要人拍板的操作。\n")
	return b.String(), nil
}

// runAgentSessionTurn 用具体 Agent 的定义执行一轮对话。
//
// 走 RunToolLoopDetailed 而不是 Complete：前者天然带多轮历史，且这里不传 tools，
// 也就不会把 SuperAgent 的写工具带进这个会话。返回值里的 model 是上游实际报告的模型名，
// 转录照实记录「这句话是哪一版 Agent、哪个模型答的」。
func (s *Server) runAgentSessionTurn(ctx context.Context, view store.SessionView, message store.SessionMessageRecord,
	history []domain.SessionTranscript, input string, attachments []domain.SessionAttachment, rules string,
) (string, string, error) {
	if s.WorkerModel == nil {
		// 没接模型不是「这个 Agent 的问题」，而是这一侧没有执行能力：如实说，且在落账之前拒绝。
		return "", "", fmt.Errorf("%w：未配置大模型客户端", errAgentSessionUnavailable)
	}
	a, err := s.sessionAgentOf(ctx, view.Session.AgentID)
	if err != nil {
		return "", "", err
	}
	instruction, err := s.agentSessionPrompt(ctx, a)
	if err != nil {
		return "", "", err
	}
	if rules != "" {
		instruction += "\n\n" + rules
	}
	if hint := agentPageContextHint(message.PageContext); hint != "" {
		instruction += "\n\n" + hint
	}
	result, err := s.WorkerModel.RunToolLoopDetailed(ctx, agentexec.ToolLoopConfig{
		Model:        s.sessionExecutorModel(message.Model),
		SystemPrompt: instruction,
		History:      history,
		Input:        agentexec.ComposeUserInput(input, attachments),
		MaxSteps:     1,
	})
	if err != nil {
		return "", "", err
	}
	return result.Text, result.Model, nil
}

// agentPageContextHint 把页面上下文拼成一句人话。与 SuperAgent 的注入口径保持一致，
// 但只作为「用户此刻在看哪里」的补充信息，不参与权限判断。
func agentPageContextHint(pc *domain.SessionPageContext) string {
	if pc == nil {
		return ""
	}
	var parts []string
	appendPart := func(label, value string) {
		if value != "" {
			parts = append(parts, label+"="+value)
		}
	}
	appendPart("视图", pc.View)
	appendPart("项目", pc.ProjectID)
	appendPart("交付单元", pc.UnitID)
	appendPart("工作项", pc.ItemID)
	appendPart("制品", pc.Artifact)
	if len(parts) == 0 {
		return ""
	}
	return "用户当前所在的页面上下文：" + strings.Join(parts, "，") + "。"
}
