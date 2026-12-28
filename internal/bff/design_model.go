package bff

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 分阶段设计的生产模型适配（Gitee #IL48ZS T3）。
//
// 它把 domain.ADDesignModel 接到平台员工 x-architect 的模型配置上：
//   - 每次阶段调用都要过员工启停与并发槽位（与既有 AI 草稿同一条纪律），
//     停用架构师时阶段直接失败并说明原因，不静默换人；
//   - 提示词由 domain.ADDesignPrompt 拼，版本常量在 domain 里，适配层不自己写提示语；
//   - 模型答的正文按 JSON 读。真实模型对大型阶段可能返回截断/串坏的 JSON 或
//     前后带说明文字；这里做有界的格式重问（总计不超过 designStageMaxAttempts 次），
//     累计 tokens 与尝试次数随输出返回并落入阶段事实；到上限仍失败才交 Activity
//     按 blocked 处理，不静默截断，也不把半截输出当成功。

// designStageMaxTokens 是单阶段输出的默认 token 预算（#IL53N2）。
// 真实 BRD 的 D/E/F 阶段结构化 JSON 容易超过 8k，默认给到 16k，遇截断重试再放宽到 24k；
// 可用 I3_DESIGN_MAX_TOKENS 覆盖基线预算。CLI 后端不读取这个值，仅 HTTP 后端使用。
const (
	designStageMaxTokens      = 16384
	designStageRetryMaxTokens = 24576
)

func designStageSeed(brdDigest, scope, stage string, fixRound, formatAttempt int, promptVersion string) int64 {
	key := fmt.Sprintf("i3-design-seed-v1|%s|%s|%s|%d|%d|%s",
		strings.TrimSpace(brdDigest), strings.TrimSpace(scope), strings.TrimSpace(stage),
		fixRound, formatAttempt, strings.TrimSpace(promptVersion))
	sum := sha256.Sum256([]byte(key))
	return int64(binary.BigEndian.Uint32(sum[:4]) & 0x7fffffff)
}

func designStageTokenBudget(truncatedBefore bool) int {
	base := designStageMaxTokens
	if raw := strings.TrimSpace(os.Getenv("I3_DESIGN_MAX_TOKENS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 2048 && v <= 65536 {
			base = v
		}
	}
	if truncatedBefore && base < designStageRetryMaxTokens {
		return designStageRetryMaxTokens
	}
	return base
}

// designStageMaxAttempts 是单次阶段调用的模型格式尝试上限：首次 + 最多 2 次重问。
// 连续达到上限仍不是合法 JSON 时返回 ADStageModelFailure（含尝试次数与累计 tokens），
// 由 Activity 落 blocked；不在适配层无限重试。
const designStageMaxAttempts = 3

// designTransientRetryWait 是瞬时网络/超时/429/5xx 错误时同模型重试 1 次前的退避时长（单测可调小）。
var designTransientRetryWait = 1200 * time.Millisecond

func designFallbackModelName(configuredModel string, rt WorkerRuntime) string {
	cfg := strings.TrimSpace(configuredModel)
	if envFB := strings.TrimSpace(os.Getenv("I3_AGENT_FALLBACK_MODEL")); envFB != "" && !strings.EqualFold(envFB, cfg) {
		return envFB
	}
	// 当员工配置覆盖了独立模型（如 deepseek-v4.1-flash）且网关默认模型与之不同时，
	// 仅在同模型重试仍失败后允许有记录地回退至默认模型，并在阶段事实与前端透明标示。
	if strings.TrimSpace(rt.Config.ModelOverride) != "" &&
		strings.TrimSpace(rt.DefaultModel) != "" &&
		!strings.EqualFold(strings.TrimSpace(rt.DefaultModel), cfg) {
		return strings.TrimSpace(rt.DefaultModel)
	}
	return ""
}

func waitDesignRetryBackoff(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// DesignModel 返回分阶段设计的模型端口，由装配层注入 wf.Deps.DesignModel。
func (s *Server) DesignModel() domain.ADDesignModel { return bffDesignModel{s: s} }

type bffDesignModel struct{ s *Server }

// SupportsStageDSplit 声明生产适配器支持 Stage D 拆分为 D1（基础设施与物理数据）+ D2（接口/事件/时序）。
func (m bffDesignModel) SupportsStageDSplit() bool { return true }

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
	stageLabel := in.Stage
	if in.SubStage != "" {
		stageLabel = in.SubStage
	}
	rt, release, err := m.s.prepareWorkerRun(ctx, domain.WorkerForArtifact(domain.AD), in.Run.ProjectID, "",
		"AD 分阶段设计·阶段 "+stageLabel, fmt.Sprintf("设计运行 %s 阶段 %s", in.Run.RunID, stageLabel))
	if err != nil {
		return domain.ADStageOutput{}, err
	}
	callModel := rt.Model
	if callModel == nil {
		callModel = m.s.WorkerModel
	}
	success, tokens := false, 0
	defer func() { release(success, tokens) }()

	systemPrompt := appendWorkerPromptExtra(system, rt.SystemPromptExtra)
	task := user
	totalTokens := 0
	attempts := 0
	configuredModel := strings.TrimSpace(rt.EffectiveModel)
	if configuredModel == "" && callModel != nil {
		configuredModel = strings.TrimSpace(callModel.Name())
	}
	fallbackCandidate := designFallbackModelName(configuredModel, rt)
	modelName := ""
	fallbackUsed := false
	fallbackReason := ""
	truncatedBefore := false
	var lastErr error
	spec, _ := domain.ADDesignStageSpecOf(in.Stage)
	for attempt := 1; attempt <= designStageMaxAttempts; attempt++ {
		attempts = attempt
		budget := designStageTokenBudget(truncatedBefore)
		// 固定确定性采样参数（temperature=0, top_p=1, 按输入确定性派生的 seed），
		// 显著降低相同 BRD 在强制重跑时的结构漂移（#IL5685）；不兼容推理模型在 agentexec 层安全跳过（#IL6J17）。
		temp := 0.0
		topP := 1.0
		seedDigest := in.Run.BRDDigest
		if in.Run.InputFingerprint != "" && in.Run.Mode == domain.ADDesignModePBCDetail {
			seedDigest = in.Run.InputFingerprint
		}
		seed := designStageSeed(seedDigest, in.Run.Scope, stageLabel, in.Attempt, attempt, spec.PromptVersion)
		opts := agentexec.CompletionOptions{
			MaxTokens:   budget,
			Temperature: &temp,
			TopP:        &topP,
			Seed:        &seed,
		}
		comp, callErr := callModel.CompleteWithOptions(ctx, systemPrompt, task, opts)
		// 瞬时故障（超时/断连/HTTP 429/5xx）先在同一配置模型上重试 1 次，避免偶发抖动直接失败或过早降级。
		if callErr != nil && agentexec.IsRetryableModelError(callErr) && ctx.Err() == nil {
			if waitErr := waitDesignRetryBackoff(ctx, designTransientRetryWait); waitErr == nil {
				attempts++
				comp, callErr = callModel.CompleteWithOptions(ctx, systemPrompt, task, opts)
			}
		}
		// 同模型仍失败且配置了独立回退模型时，透明回退一次并完整记录 configuredModel / actualModel / fallbackReason。
		if callErr != nil && !errors.Is(callErr, agentexec.ErrOutputTruncated) && ctx.Err() == nil && fallbackCandidate != "" && !fallbackUsed {
			fbModel := callModel.WithModel(fallbackCandidate)
			if fbModel != nil {
				attempts++
				primaryErr := callErr
				fbComp, fbErr := fbModel.CompleteWithOptions(ctx, systemPrompt, task, opts)
				if fbErr == nil {
					comp = fbComp
					callErr = nil
					fallbackUsed = true
					fallbackReason = domain.SanitizeADDesignDiagnostic(
						fmt.Sprintf("主模型 %s 调用失败（%v），同模型重试后回退至 %s", configuredModel, primaryErr, fallbackCandidate),
						180,
					)
				} else {
					callErr = fmt.Errorf("%w；回退模型 %s 同样失败：%v", primaryErr, fallbackCandidate, fbErr)
				}
			}
		}
		if callErr != nil {
			if errors.Is(callErr, agentexec.ErrOutputTruncated) {
				truncatedBefore = true
				var cliTrunc *agentexec.CLIOutputTruncatedError
				if errors.As(callErr, &cliTrunc) {
					totalTokens += cliTrunc.Tokens
					tokens = totalTokens
					if cliTrunc.Model != "" {
						modelName = cliTrunc.Model
					}
				}
				var httpTrunc *agentexec.OutputTruncatedError
				if errors.As(callErr, &httpTrunc) {
					totalTokens += httpTrunc.Tokens
					tokens = totalTokens
					if httpTrunc.Model != "" {
						modelName = httpTrunc.Model
					}
				}
				lastErr = callErr
				if attempt < designStageMaxAttempts {
					task = buildDesignFormatRetryTask(user, attempt,
						"输出达到长度上限被截断（"+callErr.Error()+"）")
					continue
				}
				return domain.ADStageOutput{}, &domain.ADStageModelFailure{
					Attempts: attempts, Tokens: totalTokens,
					Err: fmt.Errorf("调用模型失败（共尝试 %d 次，累计 tokens=%d）：%w；"+
						"输出过长被截断，已要求精简输出（紧凑 JSON、不复述已有快照块、每块只写必要对象），可缩小范围后从本阶段重试",
						attempts, totalTokens, callErr),
				}
			}
			return domain.ADStageOutput{}, &domain.ADStageModelFailure{
				Attempts: attempts, Tokens: totalTokens,
				Err: fmt.Errorf("调用模型失败（第 %d 次尝试，累计 tokens=%d）：%w", attempts, totalTokens, callErr),
			}
		}
		totalTokens += comp.Tokens
		tokens = totalTokens
		if comp.Model != "" {
			modelName = comp.Model
		}
		raw, perr := designJSON(comp.Text)
		if perr == nil {
			// 同时按 domain.ADContract 预解码，拦截「JSON 语法合法但字段类型不匹配」
			//（如 decisions.options.pros 输出为 string 而非 []string），使其直接走本轮
			// 有界格式重问，而不是绕过重试到 Activity 一次就判 DESIGN_OUTPUT_UNPARSABLE（#IL53N2）。
			if _, serr := domain.ParseADStageDesign(raw); serr != nil {
				perr = fmt.Errorf("JSON 字段类型不符合 AD 契约 Schema（%v）；"+
					"请严格按本阶段输出字段契约修正数组/对象/字符串类型（例如 pros/cons/consequences/affects 必须是字符串数组 []string）",
					serr)
			}
		}
		if perr == nil {
			if missing := designStageMissingRequiredBlocksForInput(raw, in); len(missing) > 0 {
				perr = fmt.Errorf("模型回答缺少本阶段必产块 %s（可能只输出了部分 JSON 或被截断）；"+
					"必须一次输出完整 JSON 对象、包含本阶段全部允许块，并遵守阶段提示里的长度预算",
					strings.Join(missing, "、"))
			} else {
				if modelName == "" {
					modelName = callModel.Name()
				}
				actualModel := strings.TrimSpace(modelName)
				if !fallbackUsed && domain.IsModelFallbackMismatch(configuredModel, actualModel) {
					fallbackUsed = true
					fallbackReason = fmt.Sprintf("模型网关返回实际模型 %s，与配置模型 %s 不一致", actualModel, configuredModel)
				}
				success = true
				return domain.ADStageOutput{
					Design:          raw,
					Model:           actualModel,
					ConfiguredModel: configuredModel,
					ActualModel:     actualModel,
					FallbackUsed:    fallbackUsed,
					FallbackReason:  fallbackReason,
					Tokens:          totalTokens,
					Attempts:        attempts,
				}, nil
			}
		}
		lastErr = perr
		if attempt < designStageMaxAttempts {
			task = buildDesignFormatRetryTask(user, attempt, perr.Error())
			continue
		}
	}
	return domain.ADStageOutput{}, &domain.ADStageModelFailure{
		Attempts: attempts, Tokens: totalTokens,
		Err: fmt.Errorf("模型回答连续 %d 次不是合法 JSON 或缺少本阶段必产块（最后一次：%v；累计 tokens=%d）",
			attempts, lastErr, totalTokens),
	}
}

// designStageMissingRequiredBlocks 检查模型回答是否包含本阶段的必产块（非空）。
//
// 只检查 JSON 形状，不替代确定性校验：模型有时因输出过长被 CLI 截掉前缀，
// 剩下的尾段可能恰好仍是合法 JSON（例如只剩 tables/sequences），或者只回了
// 部分块；这种回答交给校验闸只会落成「必产块为空」并耗掉一轮定点修正，不如
// 在适配层按「格式不合格」做同样的有界重问，让模型在重问提示里看到「必须完整
// 输出全部允许块 + 遵守长度预算」。
// designStageMissingRequiredBlocksForInput 在首次生成时执行完整必产块校验；
// 在定点修正轮（Attempt > 0）仅校验本次诊断实际命中的必产块，避免仅修复 events/sequences 等块时
// 因未重复输出无错的 apis/components 触发无意义格式重问。
func designStageMissingRequiredBlocksForInput(raw json.RawMessage, in domain.ADStageInput) []string {
	if in.Attempt == 0 || len(in.Issues) == 0 {
		return designStageMissingRequiredBlocks(raw, in.Stage, in.SubStage)
	}
	baseMissing := designStageMissingRequiredBlocks(raw, in.Stage, in.SubStage)
	if len(baseMissing) == 0 {
		return nil
	}
	touched := map[string]bool{}
	for _, is := range in.Issues {
		p := strings.TrimSpace(is.Path)
		if idx := strings.IndexAny(p, ".["); idx > 0 {
			p = p[:idx]
		}
		if p != "" {
			touched[p] = true
		}
	}
	if len(touched) == 0 {
		return nil
	}
	out := make([]string, 0, len(baseMissing))
	for _, blk := range baseMissing {
		if touched[blk] {
			out = append(out, blk)
		}
	}
	return out
}

func designStageMissingRequiredBlocks(raw json.RawMessage, stage string, subStage ...string) []string {
	var required []string
	sub := ""
	if len(subStage) > 0 {
		sub = subStage[0]
	}
	if stage == domain.ADDesignStageD && sub == domain.ADDesignStageD1 {
		required = []string{"components", "tables"}
	} else if stage == domain.ADDesignStageD && sub == domain.ADDesignStageD2 {
		required = []string{"apis"}
	} else {
		spec, ok := domain.ADDesignStageSpecOf(stage)
		if !ok || len(spec.RequiredBlocks) == 0 {
			return nil
		}
		required = spec.RequiredBlocks
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return required
	}
	missing := make([]string, 0, len(required))
	for _, block := range required {
		v, ok := m[block]
		if !ok {
			missing = append(missing, block)
			continue
		}
		t := strings.TrimSpace(string(v))
		if t == "" || t == "null" || t == "[]" || t == "{}" {
			missing = append(missing, block)
		}
	}
	return missing
}

// buildDesignFormatRetryTask 在原阶段任务后追加格式重问说明。
//
// 每次重问都明确：上一次回答不是合法 JSON、原因是什么、只输出一个合法 JSON 对象、
// 不要解释/围栏/多个对象、尽量简洁并满足本阶段字段契约。原任务不裁剪：已有设计
// 快照仍是模型做设计的依据，重问只纠正输出格式与体积。
func buildDesignFormatRetryTask(user string, attempt int, reason string) string {
	return strings.TrimSpace(user) + fmt.Sprintf(
		"\n\n【JSON 格式重试（第 %d 次重问）】\n"+
			"上一次回答不是合法 JSON（原因：%s）。\n"+
			"请只输出一个合法 JSON 对象：不要任何解释文字，不要 Markdown 代码围栏，不要输出多个 JSON 对象；"+
			"JSON 保持紧凑（不要缩进与多余空白），不要重复「已有设计快照」里已经写过的块，"+
			"每个块只保留本阶段必要的对象，并严格满足本阶段输出字段契约。",
		attempt, reason)
}

// designJSON 从模型回答里取出第一个完整 JSON 对象。
//
// 模型常把 JSON 包进 ```json 围栏、前后加说明文字，或在超大输出时返回截断/串坏的
// 片段：先剥完整围栏，再从第一个 `{` 用 json.Decoder 解码一个完整 JSON 值，允许
// 尾部带解释文字（不再用「首个 { 到末个 }」的切片，那会把尾部说明里的大括号一起
// 吞进来）。取不到或语法不成立时给出具体原因与尾部片段，交给上层做有界重问。
func designJSON(text string) (json.RawMessage, error) {
	body := strings.TrimSpace(extractEmbeddedJSONFence(domain.UnwrapMarkdownFence(text)))
	if body == "" {
		return nil, fmt.Errorf("模型回答为空")
	}
	start := strings.Index(body, "{")
	if start < 0 {
		return nil, fmt.Errorf("模型回答里没有 JSON 对象；开头片段（≤200 字）：%s",
			designJSONHeadSnippet(body, 200))
	}
	if looksLikeJSONFragmentPrefix(body[:start]) {
		return nil, fmt.Errorf("模型回答不是合法 JSON：首个对象之前出现 JSON 片段（可能被截断或串坏）；"+
			"开头片段（≤200 字）：%s；尾部片段（≤200 字）：%s",
			designJSONHeadSnippet(body, 200), designJSONTailSnippet(body, 200))
	}
	candidate := body[start:]
	raw, err := decodeFirstJSONObject(candidate)
	if err != nil {
		// 确定性轻度容错：仅剥离字符串外部紧邻 `}` / `]` 的非法尾随逗号（常见于 flash 模型），
		// 不补造缺失字段也不截断有效内容。
		if cleaned := stripJSONTrailingCommas(candidate); cleaned != candidate {
			if repaired, rerr := decodeFirstJSONObject(cleaned); rerr == nil {
				return repaired, nil
			}
		}
		return nil, fmt.Errorf("模型回答不是合法 JSON：%s；尾部片段（≤200 字）：%s",
			describeDesignJSONError(err), designJSONTailSnippet(candidate, 200))
	}
	return raw, nil
}

func decodeFirstJSONObject(candidate string) (json.RawMessage, error) {
	dec := json.NewDecoder(strings.NewReader(candidate))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, fmt.Errorf("首个 JSON 值不是对象")
	}
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	return json.RawMessage(trimmed), nil
}

// extractEmbeddedJSONFence 当模型在 ```json 围栏前后附带中文说明时，精准取出围栏内 JSON 正文。
func extractEmbeddedJSONFence(s string) string {
	idx := strings.Index(s, "```")
	if idx < 0 {
		return s
	}
	after := s[idx+3:]
	nl := strings.IndexByte(after, '\n')
	if nl < 0 {
		return s
	}
	lang := strings.ToLower(strings.TrimSpace(after[:nl]))
	if lang != "" && lang != "json" && lang != "jsonc" {
		return s
	}
	rest := after[nl+1:]
	end := strings.Index(rest, "```")
	if end >= 0 {
		return strings.TrimSpace(rest[:end])
	}
	return strings.TrimSpace(rest)
}

// stripJSONTrailingCommas 确定性移除 JSON 字符串字面量之外、紧邻 `}` 或 `]` 前的尾随逗号。
func stripJSONTrailingCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inString {
			b.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			b.WriteByte(ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// describeDesignJSONError 把 json.Decoder 的错误翻成可定位的诊断：语法错误带字节位置，
// 提前结束明确指出可能被截断。不把整段输出写进错误或账本。
func describeDesignJSONError(err error) string {
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		return fmt.Sprintf("JSON 语法错误（第 %d 字节附近：%s）", syn.Offset, syn.Error())
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "unexpected EOF") {
		return "JSON 不完整或提前结束（可能被截断）"
	}
	return fmt.Sprintf("JSON 解析错误：%v", err)
}

func designJSONTailSnippet(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) > maxRunes {
		s = "…" + string(rs[len(rs)-maxRunes:])
	}
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "\\r")
	return s
}

func designJSONHeadSnippet(s string, maxRunes int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) > maxRunes {
		rs = rs[:maxRunes]
	}
	s = string(rs)
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "\\r")
	return s
}

// looksLikeJSONFragmentPrefix 判断第一个 `{` 之前的前缀是不是残缺 JSON 片段而不是
// 普通说明文字：超大输出被从中间截断/串坏时，结果可能以字段尾部（含 `"`、`}`、`]`
// 或逗号/冒号结尾）开头。命中后直接报「不是合法 JSON」，交给格式重问，避免把后面
// 某个嵌套对象误当成顶层设计对象。
func looksLikeJSONFragmentPrefix(prefix string) bool {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return false
	}
	if strings.ContainsAny(p, "}]") {
		return true
	}
	if strings.Contains(p, `"`) && strings.ContainsAny(p, ",:") {
		return true
	}
	if strings.HasSuffix(p, ",") || strings.HasSuffix(p, ":") {
		return true
	}
	return false
}
