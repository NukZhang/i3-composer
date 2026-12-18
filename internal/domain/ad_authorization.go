package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// AD 授权事实与授权闸（Gitee #IL48ZS T6 / 本单阶段 P6）。
//
// 为什么授权要独立成一条事实，而不是在 ADContract.Confirmed 上再加一个旗子：
// 「人确认过这份设计」与「这份设计可以作为构建输入」是两件事。确认回答的是
// 「内容我认了」，授权回答的是「这一版、这一份内容、这个范围，可以拿去生成代码」，
// 而且授权可以撤销、可以随后续编辑失效。合成一个布尔之后，撤销授权就只能改写
// 已确认状态——那等于把「人确认过」这件事本身抹掉，历史也就不可信了。
//
// 三条口径写死在这里，别处不要各写一份：
//   - 授权记的是**内容摘要**，不是版本号：同一版本号在不同时间的结构内容可能不同
//     （历史账本里有同号条目），只比版本号会把改动过的内容当成原授权内容；
//   - 授权是只追加的事实：撤销写一条撤销事实，不删除、不改写原授权；撤销之后再授权
//     拿到新的 GrantID，旧授权仍可读、可比较；
//   - 没有任何授权/撤销事实的旧单元按「已确认即视为已授权（来源=legacy）」处理，
//     一旦该单元出现过任意一条授权或撤销事实，就严格按新口径——没有有效授权就
//     不能生成。这条迁移口径保证旧账本重放不变，见 docs/ad-authorization.md。

// 授权的来源。
const (
	// ADAuthorizationSourceGrant 表示这条授权来自 `ad.authorization.granted` 事实。
	ADAuthorizationSourceGrant = "grant"
	// ADAuthorizationSourceLegacy 表示旧单元的迁移口径：没有授权事实、
	// 结构已确认且过授权闸，按已授权处理。生成输入会带 legacyAuthorization 标记。
	ADAuthorizationSourceLegacy = "legacy"
)

// 撤销原因。稳定取值：页面按它分类显示，账本里也不用自然语言。
const (
	// ADRevokeReasonManual 是人显式撤销。
	ADRevokeReasonManual = "manual"
	// ADRevokeReasonContentChanged 是编辑使授权内容变化后自动撤销。
	ADRevokeReasonContentChanged = "content-changed"
	// ADRevokeReasonRollback 是回退产生新版本时自动撤销：回退不继承授权。
	ADRevokeReasonRollback = "rollback"
)

// 授权判定用到的稳定诊断码。与其它 DesignIssue code 同一口径：同一判据同一个码。
const (
	// CodeADAuthorizationRequired 表示严格口径下没有有效授权。
	CodeADAuthorizationRequired = "AD_AUTHORIZATION_REQUIRED"
	// CodeADAuthorizationContentChanged 表示授权记的摘要与当前结构不一致。
	CodeADAuthorizationContentChanged = "AD_AUTHORIZATION_CONTENT_CHANGED"
	// CodeADAuthorizationVersionMissing 表示授权指向的 AD 版本在账本里不存在。
	CodeADAuthorizationVersionMissing = "AD_AUTHORIZATION_VERSION_MISSING"
	// CodeADAuthorizationGateBlocked 表示被授权的结构按今天的规则过不了授权闸。
	CodeADAuthorizationGateBlocked = "AD_AUTHORIZATION_GATE_BLOCKED"
	// CodeADAuthorizationNotConfirmed 表示授权目标结构尚未确认（未确认不能授权）。
	CodeADAuthorizationNotConfirmed = "AD_AUTHORIZATION_NOT_CONFIRMED"
	// CodeADAuthorizationIncomplete 表示授权/撤销缺少 who/when/digest 等必要项。
	CodeADAuthorizationIncomplete = "AD_AUTHORIZATION_INCOMPLETE"
	// CodeADAuthorizationGrantUnknown 表示撤销指向的 GrantID 不是当前有效授权。
	CodeADAuthorizationGrantUnknown = "AD_AUTHORIZATION_GRANT_UNKNOWN"
	// CodeADAuthorizationScopeInvalid 表示授权范围写法不合法（scope 只认 pbc:<id> 这样的段）。
	CodeADAuthorizationScopeInvalid = "AD_AUTHORIZATION_SCOPE_INVALID"
)

// ADAuthorization 是一条授权事实（ad.authorization.granted 的载荷）。
//
// Digest 是被授权内容的摘要（结构快照的 sha256）。Scope 为空表示整份结构；
// 非空时只记录授权范围，摘要仍按整份快照计算——范围的收紧不会让范围外的
// 改动逃过「内容已变更」的判定（宁可更保守）。
type ADAuthorization struct {
	Unit      string   `json:"unit"`
	ADVersion string   `json:"adVersion"`
	Digest    string   `json:"digest"`
	Scope     []string `json:"scope,omitempty"`
	By        string   `json:"by"`
	At        string   `json:"at"`
	// Model / SpecVersion 是设计运行时用的模型与规范版本；空表示没记（旧运行）。
	Model       string `json:"model,omitempty"`
	SpecVersion string `json:"specVersion,omitempty"`
	// GrantID 是这条授权的稳定 ID。撤销之后再授权是新的 GrantID。
	GrantID string `json:"grantId"`
}

// ADAuthorizationRevocation 是一条撤销事实（ad.authorization.revoked 的载荷）。
type ADAuthorizationRevocation struct {
	Unit    string `json:"unit"`
	GrantID string `json:"grantId"`
	// ADVersion / Digest 是撤销时被撤销授权指向的版本与摘要，便于审计时不必回查。
	ADVersion string `json:"adVersion,omitempty"`
	Digest    string `json:"digest,omitempty"`
	By        string `json:"by"`
	At        string `json:"at"`
	Reason    string `json:"reason"`
	// Auto 表示这条撤销是编辑内容变化后服务端自动追加的（不是人点的撤销）。
	Auto bool `json:"auto,omitempty"`
}

// ADAuthorizationState 是「当前有效授权」的读取结论。
//
// Authorized=true 时 ADVersion/Digest/Authorization 是构建输入该用的那一版；
// 否则 Code/Reason 写清为什么未授权（判不了也要说清是哪种判不了）。
type ADAuthorizationState struct {
	Unit       string           `json:"unit"`
	Authorized bool             `json:"authorized"`
	Source     string           `json:"source,omitempty"`
	Auth       *ADAuthorization `json:"authorization,omitempty"`
	ADVersion  string           `json:"adVersion,omitempty"`
	Digest     string           `json:"digest,omitempty"`
	// Legacy 是迁移标记：按「已确认即视为已授权」处理时为 true。
	Legacy bool `json:"legacy,omitempty"`
	// Migration 表示这个单元归迁移口径管：账本里一条授权/撤销事实都没有。
	// 它与 Legacy 分开：旧单元即使没有可用的结构化契约（Legacy=false），
	// 生成侧也照旧按 AD 正文走——这是既有路径，不能被授权闸拦死。
	Migration bool   `json:"migration,omitempty"`
	Code      string `json:"code,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ADStructureDigest 是一份结构快照的**设计内容**摘要（sha256）。
//
// 先 Normalize 再渲染：同一份语义的结构不会因为字段顺序或多余空白得到不同摘要。
//
// 摘要把「确认盖章」从内容里拿掉（整份的 Confirmed/ConfirmedBy/ConfirmedAt，以及
// 每个对象的 ConfirmedBy/ConfirmedAt）：盖章回答的是「谁在什么时候确认的」，
// 不是设计内容。把它们算进摘要会带来一个错误的副作用——确认之后按同一份正文重新
// 抽取（内容一个字没变、只是新的未确认草稿）也会被判成「授权内容已变更」并自动撤销。
// decisionStatus 仍然算内容：它表达的是对象级设计决策，不是盖章。
//
// 除盖章与来源版本（ExtractedFrom，它是「从哪一版正文抽的」而不是设计内容）外，
// 任何会进入构建输入的改动都换摘要，这样「授权的是哪份内容」不依赖版本号这一个
// 容易撞车的字段。不排除 ExtractedFrom 会把「同一份内容在新版正文下重新抽取」
// 也算成内容变更，从而误撤销授权。
func ADStructureDigest(c ADContract) string {
	content := adCloneContract(c)
	content.Confirmed, content.ConfirmedBy, content.ConfirmedAt = false, "", ""
	content.ExtractedFrom = ""
	for _, o := range adDesignObjects(&content) {
		if o.Meta == nil {
			continue
		}
		o.Meta.ConfirmedBy, o.Meta.ConfirmedAt = "", ""
	}
	sum := sha256.Sum256([]byte(RenderADContract(content)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ADScopeValid 判授权范围的写法：空表示整份；非空时每段只认 pbc:<id>。
//
// 为什么只认这一种：范围要能在别的单元、别的模块里被照着核对，写法自由就没法
// 判「这次改动落在不在授权范围内」。
func ADScopeValid(scope []string) bool {
	for _, s := range scope {
		s = strings.TrimSpace(s)
		if !strings.HasPrefix(s, ADDesignScopePBC) {
			return false
		}
		if strings.TrimSpace(strings.TrimPrefix(s, ADDesignScopePBC)) == "" {
			return false
		}
	}
	return true
}

// NewADAuthorization 构造一条授权事实（纯函数：不读时钟、不写账本）。
//
// 调用方给出 who/when、范围、模型与规范版本；内容摘要由这里按 Normalize 后的
// 结构算出，不接受调用方自报——否则「授权的摘要」与「实际内容」可以是两份东西。
// existing 是该单元已有授权事实数，用来算新的 GrantID（撤销后再授权自然换号）。
//
// 返回的 issues 是所有阻断项：有阻断时调用方不得落授权事实。
func NewADAuthorization(unit string, v Version, scope []string, by, at, model, specVersion string, existing int) (ADAuthorization, []DesignIssue) {
	unit = strings.TrimSpace(unit)
	issues := ValidateADAuthorizationTarget(unit, v)
	grant := ADAuthorization{
		Unit: unit, ADVersion: strings.TrimSpace(v.V),
		Scope: normalizeADScope(scope),
		By:    strings.TrimSpace(by), At: strings.TrimSpace(at),
		Model: strings.TrimSpace(model), SpecVersion: strings.TrimSpace(specVersion),
		GrantID: ADGrantID(unit, existing),
	}
	if v.Structured != nil {
		grant.Digest = ADStructureDigest(NormalizeADContract(*v.Structured))
	}
	if !ADScopeValid(grant.Scope) {
		issues = append(issues, ValidateADAuthorizationScope(grant.Scope)...)
	}
	// 必要项校验放在摘要算完之后：摘要本身也是必要项之一。
	for _, i := range ValidateADAuthorization(grant) {
		if i.Code == CodeADAuthorizationScopeInvalid {
			continue // 上面已按原写法判过一次，避免同一条报两遍
		}
		issues = append(issues, i)
	}
	return grant, issues
}

// NewADAuthorizationRevocation 构造一条撤销事实（纯函数）。
func NewADAuthorizationRevocation(unit string, grant ADAuthorization, by, at, reason string, auto bool) ADAuthorizationRevocation {
	return ADAuthorizationRevocation{
		Unit: strings.TrimSpace(unit), GrantID: strings.TrimSpace(grant.GrantID),
		ADVersion: grant.ADVersion, Digest: grant.Digest,
		By: strings.TrimSpace(by), At: strings.TrimSpace(at),
		Reason: strings.TrimSpace(reason), Auto: auto,
	}
}

// ADLegacyGrantID 是迁移口径那条「授权」的稳定 ID。
//
// 旧单元没有授权事实，按「已确认即视为已授权」处理。这个口径不是永久的：
// 一旦内容被改动（或回退），服务端要能把它撤掉，而撤销必须指向一个确定的对象。
// 这条 ID 就是那个对象——它以 -legacy 结尾，不与真实 GrantID（ADG-<unit>-<n>）混淆，
// 审计里一眼看得出「撤的是迁移口径，不是某次真实授权」。
func ADLegacyGrantID(unit string) string {
	return "ADG-" + strings.TrimSpace(unit) + "-legacy"
}

// ADRevocationForContentChange 判定一次结构写入之后要不要自动撤销当前授权。
//
// 只在这两种情况下撤销：
//   - 当前有未撤销的授权，且这次落出的结构摘要与授权摘要不同（编辑改了授权内容）；
//   - 当前有未撤销的授权，且这次是回退（reason=rollback，回退不继承授权）。
//
// 迁移口径（source=legacy、没有授权事实）同样会被撤：撤销指向 ADLegacyGrantID，
// 于是这个单元从此进入严格口径，必须重新授权才能再生成。不这样做，「回退不继承
// 授权」和「编辑即清授权」在旧单元上就是空的——它会让新版本靠「已确认」继续通过。
func ADRevocationForContentChange(cur *ADAuthorizationState, nextDigest, by, at, reason string, auto bool) *ADAuthorizationRevocation {
	if cur == nil || !cur.Authorized {
		return nil
	}
	grant := ADAuthorization{Unit: cur.Unit, ADVersion: cur.ADVersion, Digest: cur.Digest}
	if cur.Auth != nil {
		grant = *cur.Auth
	} else if cur.Legacy {
		grant.GrantID = ADLegacyGrantID(cur.Unit)
	} else {
		return nil
	}
	if reason != ADRevokeReasonRollback && strings.TrimSpace(grant.Digest) == strings.TrimSpace(nextDigest) {
		return nil
	}
	rev := NewADAuthorizationRevocation(cur.Unit, grant, by, at, reason, auto)
	return &rev
}

// normalizeADScope 去空白、去重、保持顺序稳定。
func normalizeADScope(scope []string) []string {
	out := make([]string, 0, len(scope))
	seen := map[string]bool{}
	for _, s := range scope {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// ValidateADAuthorizationScope 只判授权范围写法；授权入口与回退入口共用。
func ValidateADAuthorizationScope(scope []string) []DesignIssue {
	if ADScopeValid(scope) {
		return nil
	}
	return []DesignIssue{{
		Code: CodeADAuthorizationScopeInvalid, Path: "scope", Severity: ADSeverityBlock,
		Text:   "授权范围写法不合法：只认 pbc:<id>",
		Hint:   "范围要能被别的入口照着核对，写法自由就判不了改动是否落在范围内",
		Blocks: adGateAllBlocking(),
	}}
}

// ValidateADAuthorization 校验一条授权请求的必要项（不含结构判定）。
//
// 返回的诊断与其它入口同一形状：稳定 code + 对象路径。它是纯函数，不读时钟。
func ValidateADAuthorization(a ADAuthorization) []DesignIssue {
	out := []DesignIssue{}
	add := func(code, path, text, hint string) {
		out = append(out, DesignIssue{
			Code: code, Path: path, Severity: ADSeverityBlock, Text: text, Hint: hint,
			Blocks: adGateAllBlocking(),
		})
	}
	if strings.TrimSpace(a.Unit) == "" {
		add(CodeADAuthorizationIncomplete, "unit", "授权没有写被授权的单元",
			"授权是按单元生效的；不知道给谁授权，就不能记成一条授权事实")
	}
	if strings.TrimSpace(a.ADVersion) == "" {
		add(CodeADAuthorizationIncomplete, "adVersion", "授权没有写 AD 版本",
			"授权的是确定的某一版，不是「最新」；版本号是追溯链的一环")
	}
	if strings.TrimSpace(a.Digest) == "" {
		add(CodeADAuthorizationIncomplete, "digest", "授权没有写内容摘要",
			"没有摘要就只能在版本号上判，内容改过也看不出来")
	}
	if strings.TrimSpace(a.By) == "" {
		add(CodeADAuthorizationIncomplete, "by", "授权没有记录授权人",
			"授权是人的动作；不知道是谁授权的，追溯链就断了")
	}
	if strings.TrimSpace(a.At) == "" {
		add(CodeADAuthorizationIncomplete, "at", "授权没有记录时间",
			"授权是人的动作；没有时间就无法与版本线对齐")
	}
	if strings.TrimSpace(a.GrantID) == "" {
		add(CodeADAuthorizationIncomplete, "grantId", "授权没有 GrantID",
			"撤销要指向一条具体的授权事实；没有稳定 ID 就撤不精确")
	}
	if !ADScopeValid(a.Scope) {
		out = append(out, ValidateADAuthorizationScope(a.Scope)...)
	}
	return out
}

// ADAuthorizationFor 按「严格口径优先、旧单元兜底」读一版 AD 的授权结论。
//
// 这是 UI 侧要的读法：给定当前看到的这一版，回答「它能不能当构建输入」。
//   - 账本里有授权/撤销事实 → 严格口径：只有「当前有效授权指向的版本、摘要对得上、
//     过授权闸」时才 Authorized；看的是别的版本（包括被授权版本之外的任何一版）都说未授权；
//   - 一条事实都没有 → 迁移口径：这一版结构已确认且过授权闸即视为已授权（Legacy）。
//
// 与 ADAuthorizationOf 的分工：那个函数以「最新一版」为对象，构建输入与生成侧用；
// 这个函数以「你手上这一版」为对象，页面看历史版本时用。两者共用同一套判定与 code。
func ADAuthorizationFor(unit string, v Version, versions []Version, grants []ADAuthorization, revocations []ADAuthorizationRevocation) ADAuthorizationState {
	if len(grants) == 0 && len(revocations) == 0 {
		st := ADAuthorizationState{Unit: unit, Source: ADAuthorizationSourceLegacy, Legacy: true, Migration: true}
		if v.Structured == nil || !v.Structured.Confirmed {
			st.Code = CodeADAuthorizationRequired
			st.Reason = "结构未确认，且没有任何授权事实；未授权的版本不能作为构建输入"
			return st
		}
		c := NormalizeADContract(*v.Structured)
		if issues := GateBlockingIssues(ADGateAuthorize,
			ValidateADDesignForGate(ADGateAuthorize, unit, c, nil, false)); len(issues) > 0 {
			st.Code = CodeADAuthorizationGateBlocked
			st.Reason = "已确认的结构按授权闸有 " + itoa(len(issues)) + " 处阻断：" + issues[0].Text
			return st
		}
		st.Authorized = true
		st.ADVersion, st.Digest = v.V, ADStructureDigest(c)
		return st
	}
	st := ADAuthorizationOf(unit, versions, grants, revocations)
	if !st.Authorized {
		return st
	}
	if strings.TrimSpace(st.ADVersion) != strings.TrimSpace(v.V) {
		// 有有效授权，但不在这一版上：这一版是未授权的。不能拿「别的版本被授权了」
		// 给这一版背书——构建输入按版本取，页面也得按版本说。
		other := st.ADVersion
		st.Authorized = false
		st.Code = CodeADAuthorizationRequired
		st.Reason = "这一版没有被授权（当前有效授权在 AD " + other + "）"
		return st
	}
	return st
}

// ValidateADAuthorizationTarget 判一版 AD 能不能被授权为构建输入。
//
// 三件事：结构存在、结构已确认、结构按今天的规则过授权闸。三条都不满足时给阻断，
// 路径指到「哪一版、哪一块」。撤销与回退不继承授权，所以回退产生的新版本一定
// 走一次这个判定——「当时能过、现在未必能过」的差异在这里如实暴露。
//
// 这是纯函数：不读时钟、不读账本，只看传进来的那一版。
func ValidateADAuthorizationTarget(unit string, v Version) []DesignIssue {
	out := []DesignIssue{}
	if v.Structured == nil {
		return append(out, DesignIssue{
			Code: CodeADAuthorizationVersionMissing, Path: "ad." + nonEmpty(v.V, "（空）"), Severity: ADSeverityBlock,
			Text:   "AD " + nonEmpty(v.V, "（空）") + " 没有结构化契约，没有可授权的对象",
			Hint:   "先把结构抽取并确认落账，再授权这一版",
			Blocks: adGateAllBlocking(),
		})
	}
	c := NormalizeADContract(*v.Structured)
	if !c.Confirmed {
		out = append(out, DesignIssue{
			Code: CodeADAuthorizationNotConfirmed, Path: "ad." + nonEmpty(v.V, "（空）") + ".confirmed",
			Severity: ADSeverityBlock,
			Text:     "AD " + nonEmpty(v.V, "（空）") + " 的结构尚未确认，未确认的设计不能授权",
			Hint:     "确认是人的判断，授权是在确认之上再问一句「能不能拿去构建」；两步不能合并",
			Blocks:   adGateAllBlocking(),
		})
		return out
	}
	for _, i := range GateBlockingIssues(ADGateAuthorize, ValidateADDesignForGate(ADGateAuthorize, unit, c, nil, false)) {
		i.Blocks = adGateAllBlocking()
		out = append(out, i)
	}
	return out
}

// ValidateADAuthorizationRevocation 校验一条撤销请求的必要项。
func ValidateADAuthorizationRevocation(r ADAuthorizationRevocation) []DesignIssue {
	out := []DesignIssue{}
	add := func(code, path, text, hint string) {
		out = append(out, DesignIssue{
			Code: code, Path: path, Severity: ADSeverityBlock, Text: text, Hint: hint,
			Blocks: adGateAllBlocking(),
		})
	}
	if strings.TrimSpace(r.Unit) == "" {
		add(CodeADAuthorizationIncomplete, "unit", "撤销没有写单元", "撤销按单元生效")
	}
	if strings.TrimSpace(r.GrantID) == "" {
		add(CodeADAuthorizationIncomplete, "grantId", "撤销没有指向 GrantID",
			"撤销的是某一条具体授权，不是「撤掉所有授权」")
	}
	if strings.TrimSpace(r.By) == "" {
		add(CodeADAuthorizationIncomplete, "by", "撤销没有记录操作人", "撤销是人的动作")
	}
	if strings.TrimSpace(r.At) == "" {
		add(CodeADAuthorizationIncomplete, "at", "撤销没有记录时间", "撤销是人的动作")
	}
	if strings.TrimSpace(r.Reason) == "" {
		add(CodeADAuthorizationIncomplete, "reason", "撤销没有写原因",
			"没有原因就无法区分「人主动撤销」与「内容变了自动撤销」")
	}
	return out
}

// ADAuthorizationBlocking 取「拦授权闸」的诊断。
//
// 为什么不能只用 BlockingDesignIssues（按 severity=block 过滤）：授权闸与严重度是
// 两件事——一条「阻止授权的待确认问题」severity 是 confirm（确认这一步只提示），
// 但它拦授权与生成。T5 的 GateBlockingIssues 按 Blocks 判，这里把它与 severity=block
// 合起来，任何一条都能拦住授权。
func ADAuthorizationBlocking(issues []DesignIssue) []DesignIssue {
	seen := map[string]bool{}
	out := []DesignIssue{}
	for _, i := range GateBlockingIssues(ADGateAuthorize, issues) {
		key := i.Code + "\x00" + i.Path + "\x00" + i.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, i)
	}
	for _, i := range BlockingDesignIssues(issues) {
		key := i.Code + "\x00" + i.Path + "\x00" + i.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, i)
	}
	return out
}

// ADInvalidRevocations 找出撤销里「指向的 GrantID 不是任何一条授权」的那些事实。
//
// 这不是错误（事实不可撤销），而是账本异常：页面据此把撤销标成「对不上任何授权」，
// 不把它当成「某条授权被撤了」。
func ADInvalidRevocations(grants []ADAuthorization, revocations []ADAuthorizationRevocation) []DesignIssue {
	known := map[string]bool{}
	for _, g := range grants {
		known[strings.TrimSpace(g.GrantID)] = true
	}
	out := []DesignIssue{}
	for _, r := range revocations {
		id := strings.TrimSpace(r.GrantID)
		// 迁移口径的撤销指向合成 ID：它在账本里没有对应的授权事实，
		// 但它是「撤掉旧口径」的正当对象，不是对不上的脏数据。
		if id != "" && id == ADLegacyGrantID(r.Unit) {
			continue
		}
		if id == "" || known[id] {
			continue
		}
		out = append(out, DesignIssue{
			Code: CodeADAuthorizationGrantUnknown, Path: "revocations." + id, Severity: ADSeverityWarn,
			Text: "撤销指向 " + id + "，但账本里没有这条授权",
			Hint: "撤销是对某一条具体授权的动作；对不上时它不改变任何授权的有效性",
		})
	}
	return out
}

// EffectiveADAuthorization 读出当前有效的授权：**只有最近一条授权算数**。
//
// 为什么不是「最后一条未被撤销的授权」（PR !233 复核缺陷一）：同一版可以被连续授权
// 多次（接口不拦），如果撤销之后回头找更早的授权，最常见的路径——授权、发现不对
// 再授一次、然后撤销——就会让撤销失效：被撤的是 ADG-x-2，而 ADG-x-1 被当成仍然有效，
// 单元依旧是「已授权」，可以直接构建。
//
// 口径写死为「后一次授权取代前一次」：
//   - 取账本里最后一条授权（按账本顺序，重放确定）；
//   - 它被撤销就返回未授权，不再往前扫；
//   - 更早的授权在审计视图里标 superseded（被哪一条取代），历史一条不删。
func EffectiveADAuthorization(grants []ADAuthorization, revocations []ADAuthorizationRevocation) (ADAuthorization, bool) {
	last := -1
	for i := range grants {
		if strings.TrimSpace(grants[i].GrantID) != "" {
			last = i
		}
	}
	if last < 0 {
		return ADAuthorization{}, false
	}
	revoked := map[string]bool{}
	for _, r := range revocations {
		if id := strings.TrimSpace(r.GrantID); id != "" {
			revoked[id] = true
		}
	}
	if revoked[strings.TrimSpace(grants[last].GrantID)] {
		return ADAuthorization{}, false
	}
	return grants[last], true
}

// ADAuthorizationOf 读出某个单元当前有效的授权，并核对到账本里的那一版。
//
// 判定顺序（每一步都有稳定 code，不猜）：
//   - 该单元没有任何授权/撤销事实 → 迁移口径：最新一版 AD 的结构已确认且过授权闸
//     即视为已授权（Source=legacy）；
//   - 有事实但没有有效授权 → AD_AUTHORIZATION_REQUIRED；
//   - 授权指向的版本不存在 → AD_AUTHORIZATION_VERSION_MISSING；
//   - 版本存在但结构摘要对不上 → AD_AUTHORIZATION_CONTENT_CHANGED（「授权内容已变更」）；
//   - 结构按今天的规则过不了授权闸 → AD_AUTHORIZATION_GATE_BLOCKED。
//
// versions 是该单元 AD 版本线（账本顺序）。函数是纯函数：不读时钟、不写账本。
func ADAuthorizationOf(unit string, versions []Version, grants []ADAuthorization, revocations []ADAuthorizationRevocation) ADAuthorizationState {
	st := ADAuthorizationState{Unit: unit}
	// 迁移口径的判据是「账本里一条授权/撤销事实都没有」：出现过任意一条，
	// 这个单元就归严格口径管——否则「授权后撤销」会悄悄退回 legacy 放行，
	// 撤销就白做了。
	legacy := len(grants) == 0 && len(revocations) == 0
	if legacy {
		st.Migration = true
		// 旧单元：按「已确认即视为已授权」处理。只看最新一版——旧口径本来就只读最新版。
		if len(versions) == 0 {
			st.Code = CodeADAuthorizationRequired
			st.Reason = "这个单元还没有 AD 版本，也没有授权事实"
			return st
		}
		ad := versions[len(versions)-1]
		if ad.Structured == nil || !ad.Structured.Confirmed {
			st.Code = CodeADAuthorizationRequired
			st.Reason = "结构未确认，且没有任何授权事实；未授权的版本不能作为构建输入"
			return st
		}
		c := NormalizeADContract(*ad.Structured)
		if issues := GateBlockingIssues(ADGateAuthorize,
			ValidateADDesignForGate(ADGateAuthorize, unit, c, nil, false)); len(issues) > 0 {
			st.Code = CodeADAuthorizationGateBlocked
			st.Reason = "已确认的结构按授权闸有 " + itoa(len(issues)) + " 处阻断：" + issues[0].Text
			return st
		}
		st.Authorized, st.Source, st.Legacy = true, ADAuthorizationSourceLegacy, true
		st.ADVersion, st.Digest = ad.V, ADStructureDigest(c)
		return st
	}

	grant, ok := EffectiveADAuthorization(grants, revocations)
	if !ok {
		st.Code = CodeADAuthorizationRequired
		st.Reason = "当前没有有效授权（最后一条授权已被撤销，或从未授权）"
		return st
	}
	st.Auth = &grant
	ad, ok := adVersionByNumber(versions, grant.ADVersion)
	if !ok || ad.Structured == nil {
		st.Code = CodeADAuthorizationVersionMissing
		st.Reason = "授权指向 AD " + nonEmpty(grant.ADVersion, "（空）") + "，但账本里没有这一版的结构化契约"
		return st
	}
	c := NormalizeADContract(*ad.Structured)
	digest := ADStructureDigest(c)
	if want := strings.TrimSpace(grant.Digest); want != "" && want != digest {
		st.Code = CodeADAuthorizationContentChanged
		st.Reason = "授权内容已变更：授权记的是 " + want + "，当前结构是 " + digest
		return st
	}
	if issues := GateBlockingIssues(ADGateAuthorize,
		ValidateADDesignForGate(ADGateAuthorize, unit, c, nil, false)); len(issues) > 0 {
		st.Code = CodeADAuthorizationGateBlocked
		st.Reason = "被授权的结构按今天的授权闸有 " + itoa(len(issues)) + " 处阻断：" + issues[0].Text
		return st
	}
	st.Authorized, st.Source = true, ADAuthorizationSourceGrant
	st.ADVersion, st.Digest = ad.V, digest
	return st
}

// ADGenerationBlock 是「严格口径下当前未授权」时生成侧的阻断说明（Gitee #IL48ZS T6）。
//
// 口径（PR !233 复核缺陷二）：该单元出现过授权/撤销事实、当前没有有效授权时，
// 生成必须**拒绝**并把原因（AD_AUTHORIZATION_REQUIRED / CONTENT_CHANGED /
// GATE_BLOCKED 原样带出）交给调用方——不能把 ADContract 置空、再回退到 AD 正文
// 继续生成。回退只留给「从来没有结构化契约、也没有任何授权事实」的旧路径
// （迁移口径，Legacy=true）。
//
// 返回 nil 表示不拦：已授权，或迁移口径。
func ADGenerationBlock(st ADAuthorizationState) *DesignIssue {
	if st.Authorized || st.Migration {
		return nil
	}
	code := strings.TrimSpace(st.Code)
	if code == "" {
		code = CodeADAuthorizationRequired
	}
	return &DesignIssue{
		Code: code, Path: "authorization", Severity: ADSeverityBlock,
		Text: "AD " + nonEmpty(st.ADVersion, "（未授权）") + " 不能作为构建输入：" + nonEmpty(st.Reason, "没有有效授权"),
		Hint: "先在 AD 页给这一版重新授权；未授权的版本不能回退到 AD 正文继续生成",
		Refs: idRef(st.Unit), Blocks: adGateAllBlocking(),
	}
}

// ADRollbackDraft 由一历史版本复制出一版**新的**结构（Gitee #IL48ZS T6）。
//
// 三件事：
//   - 新版本、新内容：返回值是复制出来的快照，历史版本对象一个字节都不改；
//   - 不继承授权：复制出来的结构不带任何授权信息（授权是事实，不在结构里），
//     调用方据此必然把它读成「未授权」；
//   - 过今天的闸：目标历史版本的结构按**现在的**规则过 authorize 闸，过不了就
//     如实拒绝并给出诊断——「当时能过、现在就能过」是错的。
//
// 返回的 issues 是阻断项；有阻断时调用方不得落新版本。
func ADRollbackDraft(unit string, versions []Version, target string) (ADContract, []DesignIssue, bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return ADContract{}, []DesignIssue{{
			Code: CodeADAuthorizationVersionMissing, Path: "rollback.from", Severity: ADSeverityBlock,
			Text: "回退没有写目标历史版本", Hint: "回退是「把某一历史版本复制成新版本」，目标必须点名",
			Blocks: adGateAllBlocking(),
		}}, false
	}
	src, ok := adVersionByNumber(versions, target)
	if !ok {
		return ADContract{}, []DesignIssue{{
			Code: CodeADAuthorizationVersionMissing, Path: "rollback." + target, Severity: ADSeverityBlock,
			Text: "AD 没有版本 " + target + "，无从回退",
			Hint: "回退的目标必须是账本里已有的历史版本", Blocks: adGateAllBlocking(),
		}}, false
	}
	if src.Structured == nil {
		return ADContract{}, []DesignIssue{{
			Code: CodeADAuthorizationVersionMissing, Path: "rollback." + target + ".structure",
			Severity: ADSeverityBlock,
			Text:     "AD " + target + " 没有结构化契约，复制不出一版结构",
			Hint:     "没有结构的版本只能回退正文；结构回退要求目标版本带结构",
			Blocks:   adGateAllBlocking(),
		}}, false
	}
	// 按今天的规则重判：确认态保持原样（未确认的历史结构回退出来仍是未确认），
	// 但校验用的是当前的统一入口，不看它当年过没过。
	next := NormalizeADContract(adCloneContract(*src.Structured))
	var issues []DesignIssue
	if next.Confirmed {
		for _, i := range GateBlockingIssues(ADGateAuthorize,
			ValidateADDesignForGate(ADGateAuthorize, unit, next, nil, false)) {
			i.Blocks = adGateAllBlocking()
			issues = append(issues, i)
		}
	}
	return next, issues, true
}

// adVersionByNumber 在版本线里按版本号找一版（优先未被取代的，与 Find 同口径）。
func adVersionByNumber(versions []Version, v string) (Version, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return Version{}, false
	}
	var superseded Version
	found := false
	for _, x := range versions {
		if x.V != v {
			continue
		}
		if x.St != StSuperseded {
			return x, true
		}
		superseded, found = x, true
	}
	return superseded, found
}

// ADVersionOf 在版本线里按版本号取一版；供调用方（回退、生成输入）复用同一口径。
func ADVersionOf(versions []Version, v string) (Version, bool) { return adVersionByNumber(versions, v) }

// WithADAuthorization 把授权结论挂到「以谁为准」的结论上。
//
// 为什么必须在这里改权威：ResolveADStructure 只看「确认 + 校验」，它回答不了
// 「这一版被授权了吗」。有了授权事实之后，已确认但未授权的结构不能再当构建输入，
// 否则新口径形同虚设。未授权时把结构移进 Draft、回退到 Markdown，并在 Reason 里
// 写清是哪种未授权——页面与生成侧看到的是同一个结论。
func WithADAuthorization(res ADResolution, st ADAuthorizationState) ADResolution {
	res.Authorization = &st
	if st.Authorized || res.Authority != ADAuthorityStructure {
		return res
	}
	if res.Structure != nil {
		res.Draft = res.Structure
		res.Structure = nil
	}
	res.Authority = ADAuthorityMarkdown
	res.AuthorityText = "以 Markdown 为准"
	res.Reason = "结构已确认但未授权：" + st.Reason + "（" + st.Code + "）"
	res.Counts = res.Preview.Counts()
	return res
}

// ADGrantID 给一条授权算出稳定 ID：ADG-<unit>-<n>。
//
// n 取该单元已有授权事实数 + 1：重放确定、不读时钟，也不会在同一分钟内两次授权
// 撞出同一个 ID。撤销后再授权自然得到新的 n。
func ADGrantID(unit string, existing int) string {
	return fmt.Sprintf("ADG-%s-%d", strings.TrimSpace(unit), existing+1)
}

// ADRevocationID 给一条撤销算出稳定 ID（只用于展示与排序，撤销靠 GrantID 匹配）。
func ADRevocationID(unit string, existing int) string {
	return fmt.Sprintf("ADR-%s-%d", strings.TrimSpace(unit), existing+1)
}

// ADAuthorizationHistory 把授权与撤销拼成一份审计视图。
//
// 历史不删，每条授权的状态都在这里说清：
//   - revoked：它被撤销了（带撤销原因与 who/when）；
//   - superseded：它被更晚的授权取代了（「只有最近一条授权算数」）。
//
// 顺序按账本顺序（GrantID 的序号就是账本序号），不按字典序：ADG-x-10 排在
// ADG-x-9 之后，页面上「谁取代了谁」才读得对。
func ADAuthorizationHistory(grants []ADAuthorization, revocations []ADAuthorizationRevocation) []ADAuthorizationRecord {
	byGrant := map[string]ADAuthorizationRevocation{}
	for _, r := range revocations {
		byGrant[strings.TrimSpace(r.GrantID)] = r
	}
	out := make([]ADAuthorizationRecord, 0, len(grants))
	last := -1
	for i := range grants {
		if strings.TrimSpace(grants[i].GrantID) != "" {
			last = i
		}
	}
	for i, g := range grants {
		rec := ADAuthorizationRecord{ADAuthorization: g}
		if r, ok := byGrant[strings.TrimSpace(g.GrantID)]; ok {
			rec.Revoked = true
			rec.Revocation = &r
		}
		if i < last && strings.TrimSpace(grants[last].GrantID) != "" {
			rec.Superseded = true
			rec.SupersededBy = strings.TrimSpace(grants[last].GrantID)
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return ADGrantSeq(out[i].GrantID) < ADGrantSeq(out[j].GrantID)
	})
	return out
}

// ADGrantSeq 取 GrantID 末尾的序号（ADG-<unit>-<n> → n）；认不出返回 0。
//
// unit 里可能带连字符，所以从右往左取最后一段数字：这是 GrantID 的唯一生成格式，
// 不靠正则猜。
func ADGrantSeq(id string) int {
	id = strings.TrimSpace(id)
	if i := strings.LastIndex(id, "-"); i >= 0 && i+1 < len(id) {
		n, err := strconv.Atoi(id[i+1:])
		if err == nil {
			return n
		}
	}
	return 0
}

// ADAuthorizationRecord 是一条授权在审计视图里的样子。
type ADAuthorizationRecord struct {
	ADAuthorization
	// Revoked 表示这条授权被撤销了（Revocation 给原因）。
	Revoked    bool                       `json:"revoked,omitempty"`
	Revocation *ADAuthorizationRevocation `json:"revocation,omitempty"`
	// Superseded 表示它被更晚的授权取代：按「只有最近一条授权算数」，
	// 它不参与有效性判定，但仍留在历史里可查。
	Superseded   bool   `json:"superseded,omitempty"`
	SupersededBy string `json:"supersededBy,omitempty"`
}
