package domain

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 平台员工独立配置的合法范围与缺省值。
const (
	DefaultWorkerMaxConcurrency    = 3
	MinWorkerMaxConcurrency        = 1
	MaxWorkerMaxConcurrency        = 10
	DefaultWorkerMaxReworkRounds   = 3
	MinWorkerMaxReworkRounds       = 1
	MaxWorkerMaxReworkRounds       = 5
	MaxWorkerSystemPromptExtraRune = 4000

	ReviewStrictnessStandard = "standard"
	ReviewStrictnessStrict   = "strict"
	ReviewStrictnessRelaxed  = "relaxed"

	WorkerRunSourceLedger   = "ledger"
	WorkerRunSourceBackfill = "backfill"
)

// WorkerRunRecord 记录单名平台员工一次任务的完整执行轨迹，
// 用于 agents 账本事件溯源持久化（source="ledger"）及既有单元账本历史回溯（source="backfill"）。
type WorkerRunRecord struct {
	RunID      string `json:"runId"`
	AgentID    string `json:"agentId"`
	Unit       string `json:"unit,omitempty"`
	UnitName   string `json:"unitName,omitempty"`
	StoryID    string `json:"storyId,omitempty"`
	Stage      string `json:"stage,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Model      string `json:"model,omitempty"`
	Success    bool   `json:"success"`
	Tokens     int    `json:"tokens"`
	DurationMs int64  `json:"durationMs"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt"`
	Source     string `json:"source,omitempty"` // "ledger" | "backfill"
}

// PlatformWorkerIDs 是平台固定 7 名内置员工的规范顺序。
// 顺序对齐交付主链路与制品生成顺序（PRD → 原型 → AD → AT → 代码）：
// 需求分析 → 原型设计 → 架构设计 → 全栈实现 → 代码评审 → 测试验收 → 运维部署。
// x-architect 排在 x-ui 之后、x-fe 之前，因为它产出的 AD 在制品树里紧跟原型、
// 又是编码的输入；这样员工列表的顺序和交付流水线实际经过的顺序一致。
var PlatformWorkerIDs = []string{
	"x-ba",
	"x-ui",
	"x-architect",
	"x-fe",
	"x-reviewer",
	"x-qa",
	"x-ops",
}

// IsPlatformWorker 判断指定 ID 是否属于 7 名内置平台员工。
func IsPlatformWorker(id string) bool {
	return slices.Contains(PlatformWorkerIDs, id)
}

// WorkerConfig 是单名平台员工的独立运行配置，以事件事实持久化于 agents 账本。
//
// 所有字段均具备确定性缺省值，老账本无配置事实时自动回落 DefaultWorkerConfig，
// 保证零停机升级且可完整重放。
type WorkerConfig struct {
	AgentID           string `json:"agentId"`
	ModelOverride     string `json:"modelOverride,omitempty"`
	SystemPromptExtra string `json:"systemPromptExtra,omitempty"`
	MaxConcurrency    int    `json:"maxConcurrency"`
	Enabled           bool   `json:"enabled"`
	MaxReworkRounds   int    `json:"maxReworkRounds,omitempty"`
	ReviewStrictness  string `json:"reviewStrictness,omitempty"` // "standard" | "strict" | "relaxed"
	UpdatedBy         string `json:"updatedBy,omitempty"`
	UpdatedAt         string `json:"updatedAt,omitempty"`
}

// DefaultWorkerConfig 返回指定平台员工的默认配置。
// x-fe 默认开启最多 3 轮自动修复；x-reviewer 默认采用 standard 评审严格度。
func DefaultWorkerConfig(agentID string) WorkerConfig {
	cfg := WorkerConfig{
		AgentID:        strings.TrimSpace(agentID),
		MaxConcurrency: DefaultWorkerMaxConcurrency,
		Enabled:        true,
	}
	switch cfg.AgentID {
	case "x-fe":
		cfg.MaxReworkRounds = DefaultWorkerMaxReworkRounds
	case "x-reviewer":
		cfg.ReviewStrictness = ReviewStrictnessStandard
	}
	return cfg
}

// ValidateAndNormalizeWorkerConfig 校验并规范化平台员工配置。
//
// 校验口径：
//   - AgentID 必须在 PlatformWorkerIDs 白名单中；
//   - MaxConcurrency 必须在 1..10 之间；
//   - MaxReworkRounds 留空（0）时，x-fe 补齐默认值 3，其它员工保持 0；非 0 时必须在 1..5 之间；
//   - ReviewStrictness 仅允许空或 standard / strict / relaxed（x-reviewer 留空补齐 standard）；
//   - SystemPromptExtra 裁剪首尾空白后不超过 4000 rune；
//   - ModelOverride 不能包含换行或任意控制字符。
func ValidateAndNormalizeWorkerConfig(cfg WorkerConfig) (WorkerConfig, error) {
	cfg.AgentID = strings.TrimSpace(cfg.AgentID)
	if !IsPlatformWorker(cfg.AgentID) {
		return WorkerConfig{}, fmt.Errorf("未知平台员工 %q", cfg.AgentID)
	}
	for _, r := range cfg.ModelOverride {
		if r == '\n' || r == '\r' || unicode.IsControl(r) {
			return WorkerConfig{}, fmt.Errorf("模型覆盖名称不能包含换行或控制字符")
		}
	}
	cfg.ModelOverride = strings.TrimSpace(cfg.ModelOverride)
	cfg.SystemPromptExtra = strings.TrimSpace(cfg.SystemPromptExtra)
	if utf8.RuneCountInString(cfg.SystemPromptExtra) > MaxWorkerSystemPromptExtraRune {
		return WorkerConfig{}, fmt.Errorf("补充系统提示词不能超过 %d 个字符", MaxWorkerSystemPromptExtraRune)
	}
	if cfg.MaxConcurrency < MinWorkerMaxConcurrency || cfg.MaxConcurrency > MaxWorkerMaxConcurrency {
		return WorkerConfig{}, fmt.Errorf("并发上限必须在 %d 到 %d 之间", MinWorkerMaxConcurrency, MaxWorkerMaxConcurrency)
	}
	if cfg.MaxReworkRounds < 0 || cfg.MaxReworkRounds > MaxWorkerMaxReworkRounds {
		return WorkerConfig{}, fmt.Errorf("自动修复轮次上限必须在 %d 到 %d 之间", MinWorkerMaxReworkRounds, MaxWorkerMaxReworkRounds)
	}
	if cfg.AgentID == "x-fe" && cfg.MaxReworkRounds == 0 {
		cfg.MaxReworkRounds = DefaultWorkerMaxReworkRounds
	}
	cfg.ReviewStrictness = strings.ToLower(strings.TrimSpace(cfg.ReviewStrictness))
	switch cfg.ReviewStrictness {
	case "":
		if cfg.AgentID == "x-reviewer" {
			cfg.ReviewStrictness = ReviewStrictnessStandard
		}
	case ReviewStrictnessStandard, ReviewStrictnessStrict, ReviewStrictnessRelaxed:
	default:
		return WorkerConfig{}, fmt.Errorf("评审严格度仅支持 standard、strict 或 relaxed，收到 %q", cfg.ReviewStrictness)
	}
	cfg.UpdatedBy = strings.TrimSpace(cfg.UpdatedBy)
	cfg.UpdatedAt = strings.TrimSpace(cfg.UpdatedAt)
	return cfg, nil
}
