package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 阶段产出的合并与修正请求（Gitee #IL48ZS T3）。
//
// 本文件只做两件纯函数的事：
//   1. 把模型某一阶段的产出合并进已有快照（只认本阶段允许写的块，保护已确认对象）；
//   2. 把「校验诊断 + 目标对象 + 允许修改的块」拼成一次定点修正请求的正文。
//
// 不在这里做的事：调模型、写账本、取时钟。模型调用在 internal/wf 的 Activity，
// 编排在 Workflow；修正轮数的消耗也由 Activity 记账，这里只给请求与合并规则。

// ADStageOutput 是模型一次阶段调用的回答。Design 是增量（只含本阶段允许写的块），
// Model / Tokens 会随阶段事实落账，回答「这次设计用的是哪个模型」。
type ADStageOutput struct {
	Design          json.RawMessage `json:"design,omitempty"`
	Model           string          `json:"model,omitempty"`
	ConfiguredModel string          `json:"configuredModel,omitempty"`
	ActualModel     string          `json:"actualModel,omitempty"`
	FallbackUsed    bool            `json:"fallbackUsed,omitempty"`
	FallbackReason  string          `json:"fallbackReason,omitempty"`
	Tokens          int             `json:"tokens,omitempty"`
	// Attempts 是这次阶段调用实际发出的模型请求次数（首次 + 输出格式重问），至少 1。
	// 累计 Tokens 覆盖全部尝试；两者一起随阶段事实落账，供审计区分「一次写对」与
	// 「重问后成功」，以及计算真实模型消耗。
	Attempts int `json:"attempts,omitempty"`
	// Note 是模型给自己产出的一句说明（例如「这几块材料不足，留作待确认」）。
	Note string `json:"note,omitempty"`
}

// ADStageModelFailure 是模型适配层在完成有界尝试后仍拿不到可用产出时的错误。
//
// Attempts / Tokens 是这一轮阶段调用实际用掉的请求次数与累计 tokens：失败路径也
// 要能落进阶段事实与诊断，不能因为「最后失败了」就把已消耗的调用记成 0。
type ADStageModelFailure struct {
	Attempts int
	Tokens   int
	Err      error
}

func (e *ADStageModelFailure) Error() string {
	if e == nil || e.Err == nil {
		return "模型调用失败"
	}
	return e.Err.Error()
}

func (e *ADStageModelFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ADPBCReference 描述同项目兄弟 PBC 的摘要，供阶段二 Stage D2 准确填写跨 PBC 异步事件消费方。
type ADPBCReference struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	Responsibility string `json:"responsibility,omitempty"`
	Boundary       string `json:"boundary,omitempty"`
}

// ADPBCDesignContext 是两段式 AD 阶段二（pbc_detail）注入给 C–F 阶段的本 PBC 上游上下文（#IL5UIB）。
type ADPBCDesignContext struct {
	UnitID         string           `json:"unitId,omitempty"`
	UnitName       string           `json:"unitName,omitempty"`
	PBCID          string           `json:"pbcId,omitempty"`
	PBCName        string           `json:"pbcName,omitempty"`
	Responsibility string           `json:"responsibility,omitempty"`
	Boundary       string           `json:"boundary,omitempty"`
	MacroSummary   string           `json:"macroSummary,omitempty"`
	SiblingPBCs    []ADPBCReference `json:"siblingPbcs,omitempty"`
	PRDVersion     string           `json:"prdVersion,omitempty"`
	PRDText        string           `json:"prdText,omitempty"`
	ATVersion      string           `json:"atVersion,omitempty"`
	ATText         string           `json:"atText,omitempty"`
	ProtoVersion   string           `json:"protoVersion,omitempty"`
	ProtoSummary   string           `json:"protoSummary,omitempty"`
}

// ADStageInput 是模型一次阶段调用的输入：固定快照摘要 + 已有设计 + 本阶段要求。
//
// 不把整份 BRD 原文塞进每一阶段：A 阶段已经把业务事实结构化，后一阶段看事实；
// 只有 A 阶段自己（确定性解析，不调模型）看原文。两段式阶段二通过 PBCContext 注入本 PBC
// 的 PRD / AT / 原型摘要与宏观上下文边界。
type ADStageInput struct {
	Run ADDesignRun
	Stage string
	// SubStage 为空表示常规整阶段调用；阶段 D 拆解模式下取 D1 或 D2。
	SubStage string
	BRDText  string
	// Base 是已经完成的阶段产物（A 阶段的业务事实 + 此前各阶段的块）。
	Base ADContract
	// PBCContext 在 pbc_detail 模式下非空，承载本 PBC 的 PRD / AT / 原型摘要与宏观边界。
	PBCContext *ADPBCDesignContext
	// Issues 与 Targets 只在修正轮里有值：这是「只改这些」的边界。
	Issues  []DesignIssue
	Targets []string
	// Attempt 是修正轮序号（0 表示首次生成）。
	Attempt int
}

// ADStageSplitCapable 是可选模型能力接口：声明该模型适配器支持阶段 D 内部 D1/D2 拆解执行。
// 生产适配器 bffDesignModel 实现并返回 true；既有单测夹具不实现此接口，保持原有单次 D 语义。
type ADStageSplitCapable interface {
	SupportsStageDSplit() bool
}

// ADDesignModel 是一次阶段生成的模型端口。
//
// 为什么是接口：分阶段编排的测试必须能在无模型凭据的环境里跑通全链路——
// 模型生成质量不是本阶段的验收对象，编排、校验闸、失败恢复才是。
// 生产实现接 agentexec（见对应包的 DesignModel 适配），测试用夹具实现。
//
// 用标准库的 context.Context 而不是自造一个：取消与超时是 Activity 的既有语言，
// 再造一层只会让装配处多一次无意义的转换。
type ADDesignModel interface {
	Complete(ctx context.Context, in ADStageInput) (ADStageOutput, error)
}

// ParseADStageDesign 解析模型给出的设计增量。
//
// 宽松解码：只按 ADContract 读，缺字段保持空；不在这里做「模型答得对不对」的判断，
// 那是 ValidateADDesignStage 的事。解析失败返回错误，调用方按 blocked 处理并保留诊断。
func ParseADStageDesign(raw []byte) (ADContract, error) {
	var c ADContract
	if len(strings.TrimSpace(string(raw))) == 0 {
		return ADContract{}, fmt.Errorf("模型没有给出设计内容")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return ADContract{}, fmt.Errorf("模型给出的设计不是合法 JSON：%w", err)
	}
	return c, nil
}

// ADStageCorrectionRequest 是一次定点修正请求的正文（模型看得到的就是这些）。
//
// 它刻意不带整份 Base：修正只能看到「有问题的对象」与「允许改的块」。
// 带整份设计进来，模型几乎必然顺手重写没问题的部分——那不是修正。
type ADStageCorrectionRequest struct {
	RunID   string `json:"runId"`
	Stage   string `json:"stage"`
	Attempt int    `json:"attempt"`
	// AllowedBlocks 是本阶段允许回写的顶层块（JSON 字段名）。
	AllowedBlocks []string `json:"allowedBlocks"`
	// Issues 是这一轮要解决的诊断（已按 code/path 排序）。
	Issues []DesignIssue `json:"issues"`
	// Targets 是允许修改/重写的对象稳定 ID；不在此列的对象不得改动。
	Targets []string `json:"targets"`
	// Objects 是这些对象在快照里的当前值（只读，供模型参考）。
	Objects json.RawMessage `json:"objects,omitempty"`
	// Confirmed 是不得被覆盖的已确认对象 ID 清单。
	Confirmed []string `json:"confirmed,omitempty"`
	// FieldContracts 是按诊断 code / 路径挑出的相关字段契约，与阶段提示同源，
	// 让模型在定点修正时知道确切字段名、枚举与引用要求，而不是继续猜字段。
	FieldContracts []ADStageFieldContract `json:"fieldContracts,omitempty"`
}

// ADStageFieldContract 描述一个相关块的字段契约（用于定点修正请求）。
type ADStageFieldContract struct {
	Block  string   `json:"block"`
	Object string   `json:"object"`
	Reason []string `json:"reason,omitempty"`
	Fields []string `json:"fields"`
	Nested []string `json:"nested,omitempty"`
}

// BuildADStageCorrectionRequest 组装一次修正请求。
//
// 目标为空时仍返回一个请求：模型需要看到「没有可定位的目标」，此时允许它按诊断
// 在本阶段允许的块里补缺口——但这仍不是整份重写，allowedBlocks 之外一律不认。
func BuildADStageCorrectionRequest(runID, stage string, attempt int, base ADContract,
	issues []DesignIssue) ADStageCorrectionRequest {
	return BuildADStageCorrectionRequestForBlocks(runID, stage, attempt, base, issues, ADDesignStageAllowedBlocks(stage))
}

// BuildADStageCorrectionRequestForBlocks 按显式允许块（用于 Stage D1/D2 子步骤修正）组装定点修正请求。
func BuildADStageCorrectionRequestForBlocks(runID, stage string, attempt int, base ADContract,
	issues []DesignIssue, allowedBlocks []string) ADStageCorrectionRequest {
	targets := ADDesignCorrectionTargets(base, issues)
	if len(allowedBlocks) == 0 {
		allowedBlocks = ADDesignStageAllowedBlocks(stage)
	}
	return ADStageCorrectionRequest{
		RunID: runID, Stage: stage, Attempt: attempt,
		AllowedBlocks:  allowedBlocks,
		Issues:         SortIssuesForRequest(issues),
		Targets:        targets,
		Objects:        ADDesignCorrectionPayload(base, targets),
		Confirmed:      ADConfirmedIDs(base),
		FieldContracts: adStageRelevantContractsForBlocks(stage, issues, allowedBlocks),
	}
}

// ADConfirmedIDs 列出快照里已人工确认的对象 ID（稳定排序）。
//
// 本阶段先用 DecisionStatus=confirmed 判定；完整的授权账本留给 P6。
// 把就已确认对象列进修正请求，是让模型知道「这些不许动」，而不是靠它自觉。
func ADConfirmedIDs(c ADContract) []string {
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" {
			seen[id] = true
		}
	}
	for _, x := range c.Requirements {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Actors {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Scenarios {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.BusinessRules {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.OpenQuestions {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Domains {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Subdomains {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.BoundedContexts {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.ContextMappings {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.PBCs {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Concepts {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.ConceptRelations {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Aggregates {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Datastores {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Middleware {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Deployments {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.APIs {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Events {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.APISpecs {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.EventSpecs {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Tables {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.UseCases {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.ActivityFlows {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.AcceptanceScenarios {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	for _, x := range c.Decisions {
		if x.DecisionStatus == ADDecisionConfirmed {
			add(x.ID)
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
