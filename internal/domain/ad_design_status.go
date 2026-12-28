package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 分阶段设计运行的状态摘要（Gitee #IL4IIE）。
//
// 这一层是纯函数：把一次设计运行的重放记录整理成「总览页能解释失败、知道下一步」
// 的形状，不读时钟、不读账本。
//
// 三条口径：
//   - 未开始 / 运行中 / 阻塞 / 完成 / 失败 / 已取消 都各有稳定取值与中文文案，
//     页面不再靠「有没有 PBC 卡片」猜运行状态；
//   - 错误摘要只保留可操作的诊断，并先脱敏再截断——不把密钥、令牌或原始请求透出；
//   - 可执行动作（发起 / 续跑 / 取消）由服务端按权限、模型与员工状态算好，
//     前端不自己猜「能不能点」。

// 设计运行在总览页的状态取值。除 not_started 外与 ADDesignState* 同名。
const (
	ADDesignStatusNotStarted = "not_started"
	// 运行记录尚未落账时的展示状态：没有运行，不等于失败。
	ADDesignStatusTextNotStarted = "未开始"
)

// ADDesignStageLabel 把阶段字母翻成人能读的短名。
func ADDesignStageLabel(stage string) string {
	switch strings.TrimSpace(stage) {
	case ADDesignStageA:
		return "BRD 归一"
	case ADDesignStageB:
		return "业务本体与 DDD 战略模型"
	case ADDesignStageC:
		return "战术模型"
	case ADDesignStageD:
		return "技术投影"
	case ADDesignStageE:
		return "AT 推导"
	case ADDesignStageF:
		return "整体收敛"
	}
	return ""
}

// ADDesignStatusText 返回运行状态的中文文案。
func ADDesignStatusText(status string) string {
	switch strings.TrimSpace(status) {
	case ADDesignStatusNotStarted, "":
		return ADDesignStatusTextNotStarted
	case ADDesignStateRunning:
		return "运行中"
	case ADDesignStateBlocked:
		return "阻塞"
	case ADDesignStateDone:
		return "完成"
	case ADDesignStateFailed:
		return "失败"
	case ADDesignStateCanceled:
		return "已取消"
	}
	return "判不了"
}

// ADDesignStageStateText 返回阶段记录状态的中文文案。
func ADDesignStageStateText(state string) string {
	switch strings.TrimSpace(state) {
	case "finished":
		return "已完成"
	case "failed":
		return "失败"
	case "corrected":
		return "定点修正"
	case "":
		return "未开始"
	}
	return state
}

// ADDesignIssueSummary 是给页面看的一条诊断（已脱敏、已截断）。
type ADDesignIssueSummary struct {
	Code     string   `json:"code"`
	Path     string   `json:"path,omitempty"`
	Severity string   `json:"severity"`
	Text     string   `json:"text"`
	Hint     string   `json:"hint,omitempty"`
	Blocks   []string `json:"blocks,omitempty"`
}

// ADDesignStageSummary 是一条阶段记录（每次 finished / failed / corrected 一条）。
type ADDesignStageSummary struct {
	Stage         string                 `json:"stage"`
	Label         string                 `json:"label,omitempty"`
	State         string                 `json:"state"`
	StateText     string                 `json:"stateText,omitempty"`
	Seq           int                    `json:"seq,omitempty"`
	At            string                 `json:"at,omitempty"`
	PromptVersion string                 `json:"promptVersion,omitempty"`
	SchemaID      string                 `json:"schemaId,omitempty"`
	Detail          string                 `json:"detail,omitempty"`
	Model           string                 `json:"model,omitempty"`
	ConfiguredModel string                 `json:"configuredModel,omitempty"`
	ActualModel     string                 `json:"actualModel,omitempty"`
	FallbackUsed    bool                   `json:"fallbackUsed,omitempty"`
	FallbackReason  string                 `json:"fallbackReason,omitempty"`
	Tokens          int                    `json:"tokens,omitempty"`
	ModelAttempts int                    `json:"modelAttempts,omitempty"`
	Corrections   int                    `json:"corrections,omitempty"`
	Attempt       int                    `json:"attempt,omitempty"`
	TargetIDs     []string               `json:"targetIds,omitempty"`
	IssueCount    int                    `json:"issueCount,omitempty"`
	Issues        []ADDesignIssueSummary `json:"issues,omitempty"`
}

// ADDesignStageStatusInput 是重放记录到摘要的输入（stage 记录）。
type ADDesignStageStatusInput struct {
	Stage         string
	State         string
	Seq           int
	At            string
	PromptVersion string
	SchemaID      string
	Detail          string
	Model           string
	ConfiguredModel string
	ActualModel     string
	FallbackUsed    bool
	FallbackReason  string
	Tokens          int
	ModelAttempts int
	Corrections   int
	Attempt       int
	TargetIDs     []string
	Issues        []DesignIssue
}

// ADDesignRunStatusInput 是一次运行的重放记录摘要输入。
type ADDesignRunStatusInput struct {
	RunID        string
	ProjectID    string
	Scope        string
	Mode         string
	UnitID       string
	PBCID        string
	MacroRunID   string
	AllowSkipPRD bool
	SourceVersions *ADSourceVersions
	State        string
	Stage        string
	BRDVersion   string
	BRDDigest    string
	Model        string
	SpecVersion  string
	SkillVersion string
	SkillDigest  string
	// InputFingerprint / ReusedFromRunID 记录输入指纹与跨项目确定性复用来源（#IL5685）。
	InputFingerprint string
	ReusedFromRunID  string
	StartedAt        string
	FinishedAt   string
	Detail       string
	Voided       bool
	Canceled     bool
	HasDesign    bool
	Issues       []DesignIssue
	Stages       []ADDesignStageStatusInput

	// 当前项目最新 BRD 的版本与摘要：用来提示「运行固定的 BRD 已变更」。
	CurrentBRDVersion string
	CurrentBRDDigest  string
}

// ADDesignRunSummary 是总览页展示的一次设计运行摘要。
type ADDesignRunSummary struct {
	Status            string                 `json:"status"`
	StatusText        string                 `json:"statusText"`
	RunID             string                 `json:"runId,omitempty"`
	ProjectID         string                 `json:"projectId,omitempty"`
	Scope             string                 `json:"scope,omitempty"`
	Mode              string                 `json:"mode,omitempty"`
	ModeLabel         string                 `json:"modeLabel,omitempty"`
	UnitID            string                 `json:"unitId,omitempty"`
	PBCID             string                 `json:"pbcId,omitempty"`
	MacroRunID        string                 `json:"macroRunId,omitempty"`
	AllowSkipPRD      bool                   `json:"allowSkipPrd,omitempty"`
	SourceVersions    *ADSourceVersions      `json:"sourceVersions,omitempty"`
	State             string                 `json:"state,omitempty"`
	Stage             string                 `json:"stage,omitempty"`
	StageLabel        string                 `json:"stageLabel,omitempty"`
	StageText         string                 `json:"stageText,omitempty"`
	BRDVersion        string                 `json:"brdVersion,omitempty"`
	BRDDigest         string                 `json:"brdDigest,omitempty"`
	CurrentBRDVersion string                 `json:"currentBrdVersion,omitempty"`
	CurrentBRDDigest  string                 `json:"currentBrdDigest,omitempty"`
	BRDChanged        bool                   `json:"brdChanged,omitempty"`
	BRDChangeText     string                 `json:"brdChangeText,omitempty"`
	Model              string                 `json:"model,omitempty"`
	FallbackUsed       bool                   `json:"fallbackUsed,omitempty"`
	FallbackNotice     string                 `json:"fallbackNotice,omitempty"`
	SpecVersion        string                 `json:"specVersion,omitempty"`
	SkillVersion       string                 `json:"skillVersion,omitempty"`
	SkillDigest        string                 `json:"skillDigest,omitempty"`
	InputFingerprint   string                 `json:"inputFingerprint,omitempty"`
	ReusedFromRunID    string                 `json:"reusedFromRunId,omitempty"`
	DeterministicReuse bool                   `json:"deterministicReuse,omitempty"`
	StartedAt          string                 `json:"startedAt,omitempty"`
	FinishedAt        string                 `json:"finishedAt,omitempty"`
	Detail            string                 `json:"detail,omitempty"`
	ErrorSummary      string                 `json:"errorSummary,omitempty"`
	Suggestion        string                 `json:"suggestion,omitempty"`
	Voided            bool                   `json:"voided,omitempty"`
	Canceled          bool                   `json:"canceled,omitempty"`
	DesignAvailable   bool                   `json:"designAvailable,omitempty"`
	Issues            []ADDesignIssueSummary `json:"issues,omitempty"`
	Stages            []ADDesignStageSummary `json:"stages,omitempty"`
}

// ADDesignRunActions 是总览页运行入口的可用性（服务端按权限与状态算出）。
type ADDesignRunActions struct {
	Writable        bool              `json:"writable"`
	CanStart        bool              `json:"canStart"`
	CanResume       bool              `json:"canResume"`
	CanCancel       bool              `json:"canCancel"`
	ResumeStage     string            `json:"resumeStage,omitempty"`
	StartBRDVersion string            `json:"startBrdVersion,omitempty"`
	Reason          map[string]string `json:"reason,omitempty"`
}

// 密钥/令牌类文本的脱敏规则。摘要只给人看，绝不把凭据带出去。
var (
	adDiagSecretKVRe = regexp.MustCompile(`(?i)\b(authorization|api[-_ ]?key|access[-_ ]?token|refresh[-_ ]?token|token|secret|password|passwd|pwd)\s*[:=]\s*[^\s,;，；"']+`)
	adDiagBearerRe   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	adDiagKeyRe      = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}\b`)
)

// SanitizeADDesignDiagnostic 脱敏并截断一段诊断文本。
//
// 只留一行、最多 maxRunes 个字符：错误可能带着上游响应或请求片段，页面与接口
// 都不该把它们原样透出；截断后末尾加「…」表示后面还有内容。
func SanitizeADDesignDiagnostic(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = adDiagBearerRe.ReplaceAllString(s, "Bearer ***")
	s = adDiagKeyRe.ReplaceAllString(s, "sk-***")
	// 键值形态：保留键名，值换成 ***（$1 是键名）。
	s = adDiagSecretKVRe.ReplaceAllStringFunc(s, func(m string) string {
		for i := 0; i < len(m); i++ {
			if m[i] == ':' || m[i] == '=' {
				return m[:i] + ":***"
			}
		}
		return "***"
	})
	s = strings.Join(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")), " ")
	if maxRunes <= 0 {
		maxRunes = 240
	}
	if utf8.RuneCountInString(s) > maxRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxRunes])) + "…"
	}
	return s
}

// adIssueSummaries 把一组诊断翻成脱敏摘要。
func adIssueSummaries(issues []DesignIssue) []ADDesignIssueSummary {
	if len(issues) == 0 {
		return nil
	}
	out := make([]ADDesignIssueSummary, 0, len(issues))
	for _, i := range issues {
		blocks := append([]string(nil), i.Blocks...)
		out = append(out, ADDesignIssueSummary{
			Code: i.Code, Path: i.Path, Severity: i.Severity,
			Text:   SanitizeADDesignDiagnostic(i.Text, 360),
			Hint:   SanitizeADDesignDiagnostic(i.Hint, 240),
			Blocks: blocks,
		})
	}
	return out
}

// BuildADDesignRunSummary 把一次运行的重放记录整理成摘要。
//
// 没有运行记录时传零值输入，得到 status=not_started 的摘要，页面据此显示「未开始」。
func BuildADDesignRunSummary(in ADDesignRunStatusInput) ADDesignRunSummary {
	status := strings.TrimSpace(in.State)
	if strings.TrimSpace(in.RunID) == "" {
		status = ADDesignStatusNotStarted
	}
	out := ADDesignRunSummary{
		Status: status, StatusText: ADDesignStatusText(status),
		RunID: in.RunID, ProjectID: in.ProjectID, Scope: in.Scope,
		Mode: in.Mode, ModeLabel: ADDesignModeLabel(in.Mode),
		UnitID: in.UnitID, PBCID: in.PBCID, MacroRunID: in.MacroRunID,
		AllowSkipPRD: in.AllowSkipPRD, SourceVersions: in.SourceVersions,
		State: status,
		Stage: in.Stage, StageLabel: ADDesignStageLabel(in.Stage),
		BRDVersion: in.BRDVersion, BRDDigest: in.BRDDigest,
		CurrentBRDVersion: in.CurrentBRDVersion, CurrentBRDDigest: in.CurrentBRDDigest,
		Model: in.Model, SpecVersion: in.SpecVersion,
		SkillVersion: in.SkillVersion, SkillDigest: in.SkillDigest,
		InputFingerprint: in.InputFingerprint, ReusedFromRunID: in.ReusedFromRunID,
		DeterministicReuse: strings.TrimSpace(in.ReusedFromRunID) != "",
		StartedAt:          in.StartedAt, FinishedAt: in.FinishedAt,
		Voided: in.Voided, Canceled: in.Canceled, DesignAvailable: in.HasDesign,
		Issues: adIssueSummaries(in.Issues),
	}
	if out.Stage != "" {
		out.StageText = adStageText(out.Stage)
	}
	if in.RunID != "" && (in.BRDVersion != "" || in.BRDDigest != "") {
		curVersion := strings.TrimSpace(in.CurrentBRDVersion)
		curDigest := strings.TrimSpace(in.CurrentBRDDigest)
		if (curVersion != "" && curVersion != strings.TrimSpace(in.BRDVersion)) ||
			(curDigest != "" && in.BRDDigest != "" && curDigest != strings.TrimSpace(in.BRDDigest)) {
			out.BRDChanged = true
			out.BRDChangeText = fmt.Sprintf(
				"本次运行固定 BRD %s（%s）；当前最新 BRD %s（%s）。BRD 已变更，请重新校验后再发起；旧运行和旧有效 AD 均保留。",
				nonEmptyText(in.BRDVersion, "—"), shortDigestText(in.BRDDigest),
				nonEmptyText(curVersion, "—"), shortDigestText(curDigest))
		}
	}
	out.Stages = make([]ADDesignStageSummary, 0, len(in.Stages))
	fallbackNotices := make([]string, 0, 2)
	fallbackSeen := map[string]bool{}
	for _, s := range in.Stages {
		cfgModel := strings.TrimSpace(s.ConfiguredModel)
		actModel := strings.TrimSpace(s.ActualModel)
		if actModel == "" {
			actModel = strings.TrimSpace(s.Model)
		}
		fbUsed := s.FallbackUsed
		fbReason := SanitizeADDesignDiagnostic(s.FallbackReason, 180)
		// 兼容旧账本或续跑换模型：运行启动配置的模型与阶段实际完成模型不一致时同样透明标出。
		if !fbUsed && s.State == "finished" && actModel != "" {
			refCfg := cfgModel
			if refCfg == "" {
				refCfg = strings.TrimSpace(in.Model)
			}
			if refCfg != "" && IsModelFallbackMismatch(refCfg, actModel) {
				cfgModel = refCfg
				fbUsed = true
				if fbReason == "" {
					fbReason = "实际执行模型与配置模型不一致"
				}
			}
		}
		st := ADDesignStageSummary{
			Stage: s.Stage, Label: ADDesignStageLabel(s.Stage),
			State: s.State, StateText: ADDesignStageStateText(s.State),
			Seq: s.Seq, At: s.At, PromptVersion: s.PromptVersion, SchemaID: s.SchemaID,
			Detail:          SanitizeADDesignDiagnostic(s.Detail, 240),
			Model:           s.Model,
			ConfiguredModel: cfgModel,
			ActualModel:     actModel,
			FallbackUsed:    fbUsed,
			FallbackReason:  fbReason,
			Tokens:          s.Tokens, ModelAttempts: s.ModelAttempts,
			Corrections: s.Corrections, Attempt: s.Attempt,
			TargetIDs:  append([]string(nil), s.TargetIDs...),
			IssueCount: len(s.Issues), Issues: adIssueSummaries(s.Issues),
		}
		if fbUsed && cfgModel != "" && actModel != "" {
			noticeKey := s.Stage + "|" + cfgModel + "|" + actModel
			if !fallbackSeen[noticeKey] {
				fallbackSeen[noticeKey] = true
				msg := fmt.Sprintf("阶段 %s 已从 %s 回退至 %s（输出粒度可能偏精简）", s.Stage, cfgModel, actModel)
				fallbackNotices = append(fallbackNotices, msg)
			}
		}
		out.Stages = append(out.Stages, st)
	}
	if len(fallbackNotices) > 0 {
		out.FallbackUsed = true
		out.FallbackNotice = strings.Join(fallbackNotices, "；")
	}
	out.Detail = SanitizeADDesignDiagnostic(in.Detail, 360)
	out.ErrorSummary = adErrorSummary(out)
	out.Suggestion = adRunSuggestion(out)
	return out
}

func adStageText(stage string) string {
	if label := ADDesignStageLabel(stage); label != "" {
		return "阶段 " + stage + " · " + label
	}
	return "阶段 " + stage
}

func nonEmptyText(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}

// shortDigestText 取摘要前 19 位（"sha256:" + 12 位十六进制），方便在页面上识别。
func shortDigestText(digest string) string {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return "摘要未记录"
	}
	if len(digest) > 19 && strings.HasPrefix(digest, "sha256:") {
		return digest[:19] + "…"
	}
	return digest
}

// adErrorSummary 从运行级诊断与失败阶段里挑出可读的错误摘要。
// 运行已正常完成（done）时，Detail 记录的是完成/复用说明而非错误，不作为错误摘要展示（#IL5685）。
func adErrorSummary(s ADDesignRunSummary) string {
	if s.Status == ADDesignStateDone {
		return ""
	}
	for _, i := range s.Issues {
		if i.Severity == ADSeverityBlock && i.Text != "" {
			return i.Code + "：" + i.Text
		}
	}
	if len(s.Issues) > 0 && s.Issues[0].Text != "" {
		return s.Issues[0].Code + "：" + s.Issues[0].Text
	}
	for i := len(s.Stages) - 1; i >= 0; i-- {
		st := s.Stages[i]
		if st.State != "failed" {
			continue
		}
		if len(st.Issues) > 0 && st.Issues[0].Text != "" {
			return st.Issues[0].Code + "：" + st.Issues[0].Text
		}
		if st.Detail != "" {
			return st.Detail
		}
		return adStageText(st.Stage) + "失败（未记录诊断）"
	}
	if s.Detail != "" {
		return s.Detail
	}
	return ""
}

// adRunSuggestion 给出下一步的可操作建议。只讲能做什么，不预判外部网关或模型根因。
func adRunSuggestion(s ADDesignRunSummary) string {
	switch s.Status {
	case ADDesignStatusNotStarted:
		return "请先确认项目 BRD，再发起「项目宏观 AD（拆解 PBC）」（A–B 战略层），绑定 PBC 后在各 PBC 补齐 PRD / AT 生成详细 AD。"
	case ADDesignStateRunning:
		if s.Mode == ADDesignModeMacro {
			return "项目宏观 AD（A–B 战略拆解）正在运行，完成后可预览候选 PBC 并绑定交付单元。"
		}
		if s.Mode == ADDesignModePBCDetail {
			return "PBC 详细 AD（C–F 战术与技术投影）正在运行，完成后会自动写入本 PBC 单元 AD 草稿。"
		}
		return "设计运行正在进行，完成后本页会自动刷新；可先查看各阶段的时间与诊断。"
	case ADDesignStateBlocked:
		if s.BRDChanged {
			return "BRD 已变更：请重新校验新版本 BRD 后重新发起设计运行，不要直接续跑旧版本运行。"
		}
		stage := s.Stage
		if stage == "" {
			stage = "失败"
		}
		if adHasIssueCode(s, "DESIGN_MODEL_FAILED") || adHasIssueCode(s, "DESIGN_MODEL_UNAVAILABLE") {
			return fmt.Sprintf("阶段 %s 调用模型失败，已完成的阶段产物仍保留，旧的有效 AD 不受影响。确认模型网关可用后使用「从阶段 %s 继续」，复用已完成阶段，不重复发起。", stage, stage)
		}
		return fmt.Sprintf("按阶段 %s 的诊断修复后使用「从阶段 %s 继续」，已完成的阶段产物保留，不重复发起。", stage, stage)
	case ADDesignStateDone:
		if s.BRDChanged {
			return "设计已完成，但 BRD 已变更：请重新校验后按新版本发起新运行；当前完成快照仍可只读预览，不会自动授权。"
		}
		if s.Mode == ADDesignModeMacro {
			if s.DeterministicReuse {
				return fmt.Sprintf("项目宏观 AD（A–B）已完成（确定性复用自 %s）：请预览并绑定候选 PBC 为交付单元，随后进入各 PBC 补齐或导入 PRD / AT（及可选原型）生成详细 AD。", s.ReusedFromRunID)
			}
			return "项目宏观 AD（A–B）已完成：请预览并绑定候选 PBC 为交付单元，随后进入各 PBC 补齐或导入 PRD / AT（及可选原型）生成详细 AD。"
		}
		if s.DeterministicReuse {
			return fmt.Sprintf("设计已完成（命中输入指纹，确定性复用自 %s，与原运行结果完全一致）：可只读预览候选 PBC 卡片；需要编辑时先显式确认绑定到交付单元，绑定不会自动确认或授权。", s.ReusedFromRunID)
		}
		return "设计已完成：可只读预览候选 PBC 卡片；需要编辑时先显式确认绑定到交付单元，绑定不会自动确认或授权。"
	case ADDesignStateFailed:
		if s.Voided {
			return "这次运行因 BRD 换版/改稿作废，不覆盖新稿；请按当前 BRD 版本重新发起设计运行。"
		}
		return "运行失败；请检查诊断后重新发起设计运行。"
	case ADDesignStateCanceled:
		return "运行已取消；需要时重新发起设计运行。"
	}
	return ""
}

func adHasIssueCode(s ADDesignRunSummary, code string) bool {
	for _, i := range s.Issues {
		if i.Code == code {
			return true
		}
	}
	for _, st := range s.Stages {
		for _, i := range st.Issues {
			if i.Code == code {
				return true
			}
		}
	}
	return false
}

// ADDesignRunActionsFor 按权限、模型网关、架构师启停与运行状态算出可用动作（兼容默认 BRD 已确认）。
//
// 前端不猜权限：服务端给什么就画什么。reason 写清不能点的原因，避免按钮灰着不说为什么。
func ADDesignRunActionsFor(sum ADDesignRunSummary, writable, modelReady, workerEnabled bool, startBRDVersion string) ADDesignRunActions {
	return ADDesignRunActionsForBRD(sum, writable, modelReady, workerEnabled, startBRDVersion, true)
}

// ADDesignRunActionsForBRD 在 ADDesignRunActionsFor 基础上加入项目 BRD 确认状态门禁（#IL5UIB）：
// 当项目 BRD 尚未存在或最新 BRD 尚未确认（St != accepted）时，禁用发起按钮并说明先确认 BRD。
func ADDesignRunActionsForBRD(sum ADDesignRunSummary, writable, modelReady, workerEnabled bool, startBRDVersion string, brdConfirmed bool) ADDesignRunActions {
	a := ADDesignRunActions{
		Writable: writable, StartBRDVersion: strings.TrimSpace(startBRDVersion),
		Reason: map[string]string{},
	}
	status := sum.Status
	if status == "" {
		status = ADDesignStatusNotStarted
	}
	if !writable {
		a.Reason["start"] = "当前会话没有 AD 设计运行权限"
		a.Reason["resume"] = a.Reason["start"]
		a.Reason["cancel"] = a.Reason["start"]
		return a
	}
	if !modelReady {
		a.Reason["start"] = "未配置 AI 模型网关，无法执行分阶段设计"
		a.Reason["resume"] = a.Reason["start"]
	} else if !workerEnabled {
		a.Reason["start"] = "平台员工 x-architect 已停用，请先启用"
		a.Reason["resume"] = a.Reason["start"]
	}
	canRun := modelReady && workerEnabled
	brdReady := strings.TrimSpace(startBRDVersion) != "" && brdConfirmed
	if canRun && !brdReady {
		if strings.TrimSpace(startBRDVersion) == "" {
			a.Reason["start"] = "请先在项目 BRD 页面编写或导入并确认 BRD 后再发起项目级架构设计"
		} else {
			a.Reason["start"] = "请先在项目 BRD 页面确认 BRD 后再发起项目级架构设计"
		}
	}

	switch status {
	case ADDesignStatusNotStarted:
		a.CanStart = canRun && brdReady
		if !canRun {
			a.Reason["resume"] = "运行尚未发起"
		}
	case ADDesignStateRunning:
		a.CanCancel = true
		if canRun {
			a.Reason["start"] = "这次设计运行正在执行，不重复发起"
			a.Reason["resume"] = "运行正在执行，只有停在 blocked 的运行才能用 resumeFrom 续跑"
		}
	case ADDesignStateBlocked:
		if sum.BRDChanged {
			if canRun && brdReady && sum.CurrentBRDVersion != "" && sum.CurrentBRDVersion != sum.BRDVersion {
				a.CanStart = true
			}
			a.Reason["resume"] = "BRD 已变更，不能直接续跑旧运行；请重新校验并确认新版本 BRD 后重新发起"
			if !a.CanStart && canRun && brdReady {
				a.Reason["start"] = "BRD 正文已变更但版本号未变；请先保存并确认新的 BRD 版本再发起"
			}
		} else if canRun && sum.Stage != "" {
			a.CanResume = true
			a.ResumeStage = sum.Stage
			a.Reason["start"] = "运行停在阶段 " + sum.Stage + "，请从失败阶段继续"
		} else if canRun {
			a.Reason["resume"] = "运行缺少停下的阶段，无法按阶段续跑"
		}
	case ADDesignStateDone:
		if sum.BRDChanged && canRun && brdReady && sum.CurrentBRDVersion != "" && sum.CurrentBRDVersion != sum.BRDVersion {
			a.CanStart = true
		} else if canRun && brdReady {
			a.Reason["start"] = "这次设计运行已完成；要重跑请换 BRD 版本或点击强制重新推导"
			a.Reason["resume"] = "已完成的运行不需要续跑"
		}
	case ADDesignStateFailed, ADDesignStateCanceled:
		if sum.BRDChanged && canRun && brdReady && sum.CurrentBRDVersion != "" && sum.CurrentBRDVersion != sum.BRDVersion {
			a.CanStart = true
		}
		if canRun && brdReady && !a.CanStart {
			a.Reason["start"] = "同一 BRD 版本与范围的运行已经结束（" + status + "）；要重跑请换 BRD 版本或点击强制重新推导"
		}
		a.Reason["resume"] = "已结束的运行不能按阶段续跑"
	}
	if len(a.Reason) == 0 {
		a.Reason = nil
	}
	return a
}
