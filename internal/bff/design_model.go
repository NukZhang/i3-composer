package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 分阶段设计的生产模型适配（Gitee #IL48ZS T3）。
//
// 它把 domain.ADDesignModel 接到平台员工 x-architect 的模型配置上：
//   - 每次阶段调用都要过员工启停与并发槽位（与既有 AI 草稿同一条纪律），
//     停用架构师时阶段直接失败并说明原因，不静默换人；
//   - 提示词由 domain.ADDesignPrompt 拼，版本常量在 domain 里，适配层不自己写提示语；
//   - 模型答的正文按 JSON 读，解析失败由 Activity 落 blocked，不在这里兜底重试。

// designStageMaxTokens 是单阶段输出的 token 预算。D 阶段（组件/接口/表/时序）最大，
// 8k 对结构化 JSON 够用；超了会被 agentexec 报 ErrOutputTruncated，按失败处理。
const designStageMaxTokens = 8192

// DesignModel 返回分阶段设计的模型端口，由装配层注入 wf.Deps.DesignModel。
func (s *Server) DesignModel() domain.ADDesignModel { return bffDesignModel{s: s} }

type bffDesignModel struct{ s *Server }

// ModelName 报告这个适配器实际会用的模型名（供运行记录）。
//
// 员工可以按配置覆盖模型名，所以这里优先读有效覆盖；读不到就报默认模型名。
// 都没有时返回空串——运行记录里空模型表示「判不了」，不拿猜的名字冒充。
func (m bffDesignModel) ModelName() string {
	if m.s == nil {
		return ""
	}
	if m.s.WorkerModel == nil {
		return ""
	}
	if m.s.Log != nil {
		if rt, err := m.s.ResolveWorkerRuntime(context.Background(), domain.WorkerForArtifact(domain.AD)); err == nil {
			if rt.EffectiveModel != "" {
				return rt.EffectiveModel
			}
			if rt.Model != nil {
				return rt.Model.Name()
			}
		}
	}
	return m.s.WorkerModel.Name()
}

func (m bffDesignModel) Complete(ctx context.Context, in domain.ADStageInput) (domain.ADStageOutput, error) {
	if m.s == nil {
		return domain.ADStageOutput{}, fmt.Errorf("服务实例未初始化")
	}
	system, user, ok := domain.ADDesignPrompt(in)
	if !ok {
		return domain.ADStageOutput{}, fmt.Errorf("阶段 %s 不需要调模型", in.Stage)
	}
	if m.s.WorkerModel == nil {
		return domain.ADStageOutput{}, fmt.Errorf("未配置 AI 模型网关")
	}
	rt, release, err := m.s.prepareWorkerRun(ctx, domain.WorkerForArtifact(domain.AD), in.Run.ProjectID, "",
		"AD 分阶段设计·阶段 "+in.Stage, fmt.Sprintf("设计运行 %s 阶段 %s", in.Run.RunID, in.Stage))
	if err != nil {
		return domain.ADStageOutput{}, err
	}
	callModel := rt.Model
	if callModel == nil {
		callModel = m.s.WorkerModel
	}
	success, tokens := false, 0
	defer func() { release(success, tokens) }()

	comp, err := callModel.CompleteWithMaxTokens(ctx,
		appendWorkerPromptExtra(system, rt.SystemPromptExtra), user, designStageMaxTokens)
	if err != nil {
		return domain.ADStageOutput{}, fmt.Errorf("调用模型失败：%w", err)
	}
	raw, err := designJSON(comp.Text)
	if err != nil {
		return domain.ADStageOutput{}, err
	}
	success, tokens = true, comp.Tokens
	model := comp.Model
	if model == "" {
		model = callModel.Name()
	}
	return domain.ADStageOutput{Design: raw, Model: model, Tokens: tokens}, nil
}

// designJSON 从模型回答里取出 JSON 对象。
//
// 模型常把 JSON 包进 ```json 围栏或前后加一句说明：先剥围栏，再取第一对花括号
// 之间的内容。取不到就报错——这里不做「猜字段」的兜底，解析失败要留诊断。
func designJSON(text string) (json.RawMessage, error) {
	body := strings.TrimSpace(domain.UnwrapMarkdownFence(text))
	if !json.Valid([]byte(body)) {
		start := strings.Index(body, "{")
		end := strings.LastIndex(body, "}")
		if start < 0 || end <= start {
			return nil, fmt.Errorf("模型回答里没有 JSON 对象")
		}
		body = body[start : end+1]
	}
	if !json.Valid([]byte(body)) {
		return nil, fmt.Errorf("模型回答不是合法 JSON")
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(body), &probe); err != nil {
		return nil, fmt.Errorf("模型回答不是 JSON 对象：%w", err)
	}
	return json.RawMessage(body), nil
}
