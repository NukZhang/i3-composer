package domain

import (
	"fmt"
	"sort"
	"strings"
)

// GinCode EBC/PBC 规模门禁与七维真实内容核验（pbc-ddd-architect 1.1.1 原生 Go 实现）。
//
// 口径与 .agents/skills/pbc-ddd-architect/references/gincode.md 及 scripts/validate_gincode.py
// 保持一一对应：
//   - 单次运行默认服务单一产品级 EBC（scope=project）；
//   - 项目 PBC：1–4 常规，5 触发 PBC_LIMIT_REVIEW（confirm），≥6 触发 PBC_LIMIT_EXCEEDED（block）；
//   - 每 PBC 独立交付组件：1–4 preferred，5 COMPONENT_COUNT_REVIEW（confirm），
//     6–9 COMPONENT_COUNT_CONFIRM（confirm），0 触发 PBC_COMPONENT_EMPTY（block），
//     ≥10 触发 COMPONENT_LIMIT_EXCEEDED（block）；
//   - 排除前端端/接口/事件/表/中间件/副本，独立发布的异步作业计入组件；
//   - 七维（G/i/n/C/o/d/e）直接基于 ADContract 真实结构核验，不盲信 profile 布尔自声明。

const (
	GinCodeProfileSchemaVersion      = "gincode-profile/v1"
	GinCodeScopeProject              = "project"
	GinCodeScopeEnterprise           = "enterprise"
	GinCodeMaxPBCsPerProject         = 5
	GinCodePreferredComponentsPerPBC = 4
	GinCodeMaxComponentsPerPBC       = 9
)

// GinCode 门禁稳定诊断码（全部在 gincode_test.go 中有负向用例覆盖）。
const (
	CodeGinCodeProfileVersion    = "GINCODE_PROFILE_VERSION"
	CodeGinCodeScopeInvalid      = "GINCODE_SCOPE_INVALID"
	CodeGinCodeScopeUnsupported  = "GINCODE_SCOPE_UNSUPPORTED"
	CodeEBCIdentityMissing       = "EBC_IDENTITY_MISSING"
	CodeEBCProjectMultiple       = "EBC_PROJECT_MULTIPLE"
	CodeGinCodeLimitMutated      = "GINCODE_LIMIT_MUTATED"
	CodePBCLimitReview           = "PBC_LIMIT_REVIEW"
	CodePBCLimitExceeded         = "PBC_LIMIT_EXCEEDED"
	CodeComponentOwnerMissing    = "COMPONENT_OWNER_MISSING"
	CodeComponentOwnerUnknown    = "COMPONENT_OWNER_UNKNOWN"
	CodePBCComponentEmpty        = "PBC_COMPONENT_EMPTY"
	CodeComponentCountReview     = "COMPONENT_COUNT_REVIEW"
	CodeComponentCountConfirm    = "COMPONENT_COUNT_CONFIRM"
	CodeComponentLimitExceeded   = "COMPONENT_LIMIT_EXCEEDED"
	CodeGinCodeCountMismatch     = "GINCODE_COUNT_MISMATCH"
	CodeGinCodeDimensionMissing  = "GINCODE_DIMENSION_MISSING"
	CodeGinCodeDimensionUnbacked = "GINCODE_DIMENSION_UNBACKED"
	CodeGinCodePBCCheckMissing   = "GINCODE_PBC_CHECK_MISSING"
	CodeGinCodePBCCheckIncomplete = "GINCODE_PBC_CHECK_INCOMPLETE"
)

var ginCodeDimensionOrder = []string{"G", "i", "n", "C", "o", "d", "e"}

// GinCodeEBC 描述本次设计所属的单一产品级 EBC。
type GinCodeEBC struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// GinCodeLimits 是固定的 GinCode AI 交付复杂度上限（不允许模型放宽）。
type GinCodeLimits struct {
	MaxPBCsPerProject         int `json:"maxPbcsPerProject"`
	PreferredComponentsPerPBC int `json:"preferredComponentsPerPbc"`
	MaxComponentsPerPBC       int `json:"maxComponentsPerPbc"`
}

// GinCodeCounts 是 PBC 与每 PBC 独立交付组件计数。
type GinCodeCounts struct {
	PBCs            int            `json:"pbcs"`
	ComponentsByPBC map[string]int `json:"componentsByPbc"`
}

// GinCodePBCCheck 记录单个 PBC 的交付组件层级与边界说明。
type GinCodePBCCheck struct {
	PBCID          string `json:"pbcId"`
	ComponentCount int    `json:"componentCount"`
	Level          string `json:"level"` // preferred | review | confirm | block
	Rationale      string `json:"rationale"`
}

// GinCodeProfile 对应 gincode-profile.json（schemaVersion=gincode-profile/v1）。
type GinCodeProfile struct {
	SchemaVersion    string            `json:"schemaVersion"`
	Scope            string            `json:"scope"`
	EBC              GinCodeEBC        `json:"ebc"`
	EBCs             []GinCodeEBC      `json:"ebcs,omitempty"`
	Limits           GinCodeLimits     `json:"limits"`
	Counts           GinCodeCounts     `json:"counts"`
	PBCChecks        []GinCodePBCCheck `json:"pbcChecks"`
	Dimensions       map[string]bool   `json:"dimensions"`
	DimensionWaivers map[string]string `json:"dimensionWaivers,omitempty"`
	Status           string            `json:"status"` // pass | confirm | block
	OpenQuestions    []string          `json:"openQuestions"`
}

// GinCodeValidationResult 是 GinCode 门禁的完整结构化结果。
type GinCodeValidationResult struct {
	Status           string          `json:"status"` // pass | confirm | block
	Profile          GinCodeProfile  `json:"profile"`
	ActualDimensions map[string]bool `json:"actualDimensions"`
	Issues           []DesignIssue   `json:"issues,omitempty"`
}

// GinCodeComponentLevel 返回单 PBC 交付组件数对应的门禁等级。
func GinCodeComponentLevel(count int) string {
	switch {
	case count == 0 || count > GinCodeMaxComponentsPerPBC:
		return "block"
	case count <= GinCodePreferredComponentsPerPBC:
		return "preferred"
	case count == 5:
		return "review"
	default:
		return "confirm"
	}
}

// IsGinCodeDeliveryComponent 判断 ADComponent 是否计入独立交付单元。
// 排除前端端/门户/接口/事件/数据表/数据存储/中间件/副本；服务与独立发布的异步作业均计入。
func IsGinCodeDeliveryComponent(c ADComponent) bool {
	t := strings.ToLower(strings.TrimSpace(c.Type))
	switch t {
	case "frontend", "client", "portal", "web", "mobile", "ui", "end", "endpoint",
		"api", "event", "table", "datastore", "database", "db", "middleware", "cache", "mq", "replica",
		"前端", "端", "门户", "页面", "接口", "事件", "数据表", "数据库", "存储", "中间件", "副本":
		return false
	}
	return true
}

// adUniquePBCIDs 返回去重、去空白并按字典序排列的有效 PBC ID 集合。
func adUniquePBCIDs(c ADContract) ([]string, map[string]bool) {
	pbcSet := map[string]bool{}
	pbcIDs := make([]string, 0, len(c.PBCs))
	for _, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" || pbcSet[id] {
			continue
		}
		pbcSet[id] = true
		pbcIDs = append(pbcIDs, id)
	}
	sort.Strings(pbcIDs)
	return pbcIDs, pbcSet
}

// adHasCrossPBCEvent 判断契约中是否存在跨 PBC 协作事件（生产者与消费者归属不同 PBC）。
func adHasCrossPBCEvent(c ADContract, pbcSet map[string]bool) bool {
	topicPBCs := map[string]map[string]bool{}
	recordTopic := func(topic, pbcID string) bool {
		t := strings.TrimSpace(topic)
		p := strings.TrimSpace(pbcID)
		if t == "" || p == "" || !pbcSet[p] {
			return false
		}
		if topicPBCs[t] == nil {
			topicPBCs[t] = map[string]bool{}
		}
		topicPBCs[t][p] = true
		return len(topicPBCs[t]) >= 2
	}
	for _, e := range c.Events {
		prod := strings.TrimSpace(e.ProducerPBCID)
		if recordTopic(e.Topic, prod) {
			return true
		}
		for _, cons := range e.Consumers {
			cp := strings.TrimSpace(cons)
			if pbcSet[cp] && prod != "" && cp != prod {
				return true
			}
			if recordTopic(e.Topic, cp) {
				return true
			}
		}
	}
	for _, es := range c.EventSpecs {
		prod := strings.TrimSpace(es.ProducerPBCID)
		if recordTopic(es.Topic, prod) {
			return true
		}
		for _, cons := range es.ConsumerPBCIDs {
			cp := strings.TrimSpace(cons)
			if pbcSet[cp] && prod != "" && cp != prod {
				return true
			}
			if recordTopic(es.Topic, cp) {
				return true
			}
		}
	}
	return false
}

// adHasSyncAsyncDecision 判断契约是否记录了显式的 sync_async 同步/异步决策。
func adHasSyncAsyncDecision(c ADContract) bool {
	for _, d := range c.Decisions {
		if strings.TrimSpace(d.Kind) == ADDecisionKindSyncAsync {
			return true
		}
	}
	return false
}

// EvaluateGinCodeDimensions 直接基于 ADContract 真实结构判定 GinCode 七维（G/i/n/C/o/d/e）是否具备实体支撑。
func EvaluateGinCodeDimensions(c ADContract) map[string]bool {
	pbcIDs, pbcSet := adUniquePBCIDs(c)
	deliveryComps := 0
	for _, comp := range c.Components {
		if IsGinCodeDeliveryComponent(comp) {
			deliveryComps++
		}
	}
	hasNS := false
	hasEW := false
	for _, a := range c.APIs {
		switch strings.TrimSpace(a.Direction) {
		case ADAPIDirectionNorthSouth:
			hasNS = true
		case ADAPIDirectionEastWest:
			hasEW = true
		}
	}
	for _, s := range c.APISpecs {
		switch strings.TrimSpace(s.Direction) {
		case ADAPIDirectionNorthSouth:
			hasNS = true
		case ADAPIDirectionEastWest:
			hasEW = true
		}
	}
	hasAggInvariants := len(c.Invariants) > 0
	hasAggEvents := len(c.DomainEvents) > 0
	for _, a := range c.Aggregates {
		if len(a.Invariants) > 0 {
			hasAggInvariants = true
		}
		if len(a.DomainEvents) > 0 {
			hasAggEvents = true
		}
	}
	hasEvents := len(c.Events) > 0 || len(c.EventSpecs) > 0 || hasAggEvents
	hasSyncAsyncDecision := adHasSyncAsyncDecision(c)
	hasCrossPBCEvent := adHasCrossPBCEvent(c, pbcSet)
	// 维度 i（Interservice）：
	// - 有显式东西向接口（east_west）；
	// - 或多 PBC 纯事件驱动（EDA）场景：存在跨 PBC 协作事件且有显式 sync_async 决策；
	// - 或单 PBC 场景（len(pbcIDs) <= 1）：存在跨边界事件或显式 sync_async 决策。
	interserviceOK := hasEW ||
		(len(pbcIDs) >= 2 && hasCrossPBCEvent && hasSyncAsyncDecision) ||
		(len(pbcIDs) <= 1 && (hasEvents || hasSyncAsyncDecision))

	return map[string]bool{
		"G": len(pbcIDs) > 0 && deliveryComps > 0 && (len(c.Deployments) > 0 || len(c.Domains) > 0 || len(c.BoundedContexts) > 0),
		"i": interserviceOK,
		"n": hasNS,
		"C": len(c.Aggregates) > 0 && (len(c.Concepts) > 0 || hasAggInvariants),
		"o": len(c.SystemSequences) > 0 || len(c.PBCSequences) > 0 || len(c.ActivityFlows) > 0 || len(c.UseCases) > 0,
		"d": len(c.Tables) > 0 && (len(c.Datastores) > 0 || len(c.Migrations) > 0),
		"e": hasEvents,
	}
}

// buildGinCodeProfile 按 ADContract 确定性组装尚未执行状态回填的 gincode-profile/v1 结构体。
func buildGinCodeProfile(c ADContract, ebc GinCodeEBC) GinCodeProfile {
	if strings.TrimSpace(ebc.ID) == "" {
		ebc.ID = "EBC-001"
	}
	if strings.TrimSpace(ebc.Name) == "" {
		if len(c.Domains) > 0 && strings.TrimSpace(c.Domains[0].Name) != "" {
			ebc.Name = strings.TrimSpace(c.Domains[0].Name)
		} else {
			ebc.Name = "未命名产品级 EBC"
		}
	}
	if strings.TrimSpace(ebc.Value) == "" {
		if len(c.Requirements) > 0 && strings.TrimSpace(c.Requirements[0].Title) != "" {
			ebc.Value = fmt.Sprintf("围绕 %d 条需求与 %d 个 PBC 交付完整产品能力", len(c.Requirements), len(c.PBCs))
		} else {
			ebc.Value = "基于 AD 契约派生的产品级 EBC 范围"
		}
	}

	pbcIDs, _ := adUniquePBCIDs(c)
	pbcNames := map[string]string{}
	pbcResp := map[string]string{}
	for _, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		if _, seen := pbcNames[id]; !seen {
			pbcNames[id] = strings.TrimSpace(p.Name)
			pbcResp[id] = strings.TrimSpace(p.Responsibility)
		}
	}

	compCounts := map[string]int{}
	for _, id := range pbcIDs {
		compCounts[id] = 0
	}
	for _, comp := range c.Components {
		if !IsGinCodeDeliveryComponent(comp) {
			continue
		}
		owner := strings.TrimSpace(comp.OwnerPBCID)
		if _, ok := compCounts[owner]; ok {
			compCounts[owner]++
		}
	}

	checks := make([]GinCodePBCCheck, 0, len(pbcIDs))
	for _, id := range pbcIDs {
		cnt := compCounts[id]
		lvl := GinCodeComponentLevel(cnt)
		rationale := pbcResp[id]
		if rationale == "" {
			rationale = fmt.Sprintf("PBC %s（%s）承载独立业务边界，当前含 %d 个独立交付组件", id, pbcNames[id], cnt)
		} else {
			rationale = fmt.Sprintf("%s（当前 %d 个独立交付组件）", rationale, cnt)
		}
		checks = append(checks, GinCodePBCCheck{
			PBCID:          id,
			ComponentCount: cnt,
			Level:          lvl,
			Rationale:      rationale,
		})
	}

	dims := EvaluateGinCodeDimensions(c)
	var waivers map[string]string
	if len(pbcIDs) <= 1 && adHasSyncAsyncDecision(c) {
		for _, d := range []string{"i", "e"} {
			if !dims[d] {
				if waivers == nil {
					waivers = map[string]string{}
				}
				waivers[d] = "单 PBC 同步能力且已登记 sync_async 决策，暂不涉及该异步/跨服务维度"
			}
		}
	}
	oqs := make([]string, 0)
	for _, oq := range c.OpenQuestions {
		if q := strings.TrimSpace(oq.Question); q != "" {
			oqs = append(oqs, q)
		}
	}

	return GinCodeProfile{
		SchemaVersion: GinCodeProfileSchemaVersion,
		Scope:         GinCodeScopeProject,
		EBC:           ebc,
		Limits: GinCodeLimits{
			MaxPBCsPerProject:         GinCodeMaxPBCsPerProject,
			PreferredComponentsPerPBC: GinCodePreferredComponentsPerPBC,
			MaxComponentsPerPBC:       GinCodeMaxComponentsPerPBC,
		},
		Counts: GinCodeCounts{
			PBCs:            len(c.PBCs),
			ComponentsByPBC: compCounts,
		},
		PBCChecks:        checks,
		Dimensions:       dims,
		DimensionWaivers: waivers,
		OpenQuestions:    oqs,
	}
}

// EvaluateADContractGinCode 单次派生并校验 ADContract 的 GinCode 门禁，避免重复执行 ValidateGinCodeProfile。
func EvaluateADContractGinCode(c ADContract, ebc GinCodeEBC) GinCodeValidationResult {
	return ValidateGinCodeProfile(c, buildGinCodeProfile(c, ebc))
}

// DeriveGinCodeProfile 从 ADContract 确定性派生一份 gincode-profile/v1 摘要。
func DeriveGinCodeProfile(c ADContract, ebc GinCodeEBC) GinCodeProfile {
	return EvaluateADContractGinCode(c, ebc).Profile
}

// ValidateGinCodeProfile 按 1.1.1 规模门禁与七维真实内容交叉核验校验 profile 与 ADContract。
func ValidateGinCodeProfile(c ADContract, p GinCodeProfile) GinCodeValidationResult {
	var issues []DesignIssue
	add := func(code, sev, path, text, hint string, refs ...string) {
		issues = append(issues, DesignIssue{
			Code: code, Severity: sev, Path: path, Text: text, Hint: hint, Refs: refs,
		})
	}

	if strings.TrimSpace(p.SchemaVersion) != GinCodeProfileSchemaVersion {
		add(CodeGinCodeProfileVersion, ADSeverityBlock, "schemaVersion",
			"profile 必须使用 gincode-profile/v1", "将 schemaVersion 设为 gincode-profile/v1")
	}
	scope := strings.TrimSpace(p.Scope)
	switch scope {
	case GinCodeScopeProject:
	case GinCodeScopeEnterprise:
		add(CodeGinCodeScopeUnsupported, ADSeverityBlock, "scope",
			"一次 AD/AT 运行只生成一个产品级 EBC；企业级多个 EBC 必须拆成多次设计运行",
			"拆分为多个 project 级 EBC 设计运行")
	default:
		add(CodeGinCodeScopeInvalid, ADSeverityBlock, "scope",
			"scope 只能是 project", "将 scope 设为 project")
	}
	if strings.TrimSpace(p.EBC.ID) == "" || strings.TrimSpace(p.EBC.Name) == "" || strings.TrimSpace(p.EBC.Value) == "" {
		add(CodeEBCIdentityMissing, ADSeverityBlock, "ebc",
			"必须说明本次设计所属的 EBC、名称和产品价值", "补全 ebc.id、ebc.name 与 ebc.value")
	}
	if len(p.EBCs) > 0 {
		add(CodeEBCProjectMultiple, ADSeverityBlock, "ebcs",
			"一次设计运行只能有一个 EBC；多个产品领域应拆分设计范围", "移除多余 EBC 并拆成独立运行")
	}
	if p.Limits.MaxPBCsPerProject != GinCodeMaxPBCsPerProject {
		add(CodeGinCodeLimitMutated, ADSeverityBlock, "limits.maxPbcsPerProject",
			"项目 PBC 上限固定为 5，不能由模型自行放宽或置零", "保持 maxPbcsPerProject=5")
	}
	if p.Limits.PreferredComponentsPerPBC != GinCodePreferredComponentsPerPBC {
		add(CodeGinCodeLimitMutated, ADSeverityBlock, "limits.preferredComponentsPerPbc",
			"PBC 首选交付组件上限固定为 4，不能由模型自行放宽或置零", "保持 preferredComponentsPerPbc=4")
	}
	if p.Limits.MaxComponentsPerPBC != GinCodeMaxComponentsPerPBC {
		add(CodeGinCodeLimitMutated, ADSeverityBlock, "limits.maxComponentsPerPbc",
			"PBC 交付组件上限固定为 9，不能由模型自行放宽或置零", "保持 maxComponentsPerPbc=9")
	}

	// 1. PBC 数量规模门禁
	issues = append(issues, adValidateGinCodePBCLimits(c)...)

	// 2. 独立交付组件归属与每 PBC 计数门禁
	compIssues, actualCounts, pbcIDs := adValidateGinCodeComponents(c)
	issues = append(issues, compIssues...)

	// 3. profile 计数与契约一致
	if p.Counts.PBCs != len(c.PBCs) {
		add(CodeGinCodeCountMismatch, ADSeverityBlock, "counts.pbcs",
			fmt.Sprintf("profile=%d，contract=%d", p.Counts.PBCs, len(c.PBCs)),
			"保持 profile.counts.pbcs 与 AD 契约 pbcs 长度一致")
	}
	if !equalIntMap(p.Counts.ComponentsByPBC, actualCounts) {
		add(CodeGinCodeCountMismatch, ADSeverityBlock, "counts.componentsByPbc",
			fmt.Sprintf("profile=%v，contract=%v", p.Counts.ComponentsByPBC, actualCounts),
			"保持 profile.counts.componentsByPbc 与 AD 契约独立交付组件计数一致")
	}

	// 4. 七维声明与 ADContract 真实内容交叉核验
	// 单 PBC 且存在显式 sync_async 决策时，允许通过 dimensionWaivers["i"/"e"] 书面豁免不适用维度，
	// 避免极简同步单 PBC 陷入缺少维度与未实证自声明的双重死锁；若自声明 true 但无实证仍一律阻断。
	actualDims := EvaluateGinCodeDimensions(c)
	canWaiveSinglePBC := len(pbcIDs) <= 1 && adHasSyncAsyncDecision(c)
	missingDims := []string{}
	for _, d := range ginCodeDimensionOrder {
		if !p.Dimensions[d] {
			if canWaiveSinglePBC && (d == "i" || d == "e") && strings.TrimSpace(p.DimensionWaivers[d]) != "" {
				continue
			}
			missingDims = append(missingDims, d)
		} else if !actualDims[d] {
			add(CodeGinCodeDimensionUnbacked, ADSeverityBlock, "dimensions."+d,
				fmt.Sprintf("profile 声明维度 %s 已覆盖，但 AD 契约缺少该维度的真实设计对象", d),
				"在 AD 契约补齐对应维度的真实对象（G/i/n/C/o/d/e），不得仅在 profile 标 true")
		}
	}
	if len(missingDims) > 0 {
		add(CodeGinCodeDimensionMissing, ADSeverityBlock, "dimensions",
			"缺少 GinCode 维度："+strings.Join(missingDims, ", "),
			"补齐七维设计与 profile.dimensions 声明")
	}

	// 5. pbcChecks 逐 PBC 核对
	checkByPBC := map[string]GinCodePBCCheck{}
	for _, chk := range p.PBCChecks {
		checkByPBC[strings.TrimSpace(chk.PBCID)] = chk
	}
	for _, pid := range pbcIDs {
		chk, ok := checkByPBC[pid]
		if !ok {
			add(CodeGinCodePBCCheckMissing, ADSeverityBlock, "pbcChecks",
				fmt.Sprintf("PBC %s 没有拆分理由与交付组件检查", pid),
				"为每个 PBC 补全 pbcChecks 条目", pid)
			continue
		}
		cnt := actualCounts[pid]
		if chk.ComponentCount != cnt {
			add(CodeGinCodeCountMismatch, ADSeverityBlock, fmt.Sprintf("pbcChecks[%s].componentCount", pid),
				"PBC 检查中的组件数与契约不一致", "同步 componentCount 与契约真实交付组件数", pid)
		}
		if strings.TrimSpace(chk.Rationale) == "" {
			add(CodeGinCodePBCCheckIncomplete, ADSeverityBlock, fmt.Sprintf("pbcChecks[%s].rationale", pid),
				"PBC 检查必须说明为什么保持当前边界和组件数量", "填写边界与组件拆分理由", pid)
		}
		wantLevel := GinCodeComponentLevel(cnt)
		chkLevel := strings.TrimSpace(chk.Level)
		switch chkLevel {
		case "preferred", "review", "confirm", "block":
			if chkLevel != wantLevel {
				add(CodeGinCodePBCCheckIncomplete, ADSeverityBlock, fmt.Sprintf("pbcChecks[%s].level", pid),
					fmt.Sprintf("PBC 有 %d 个组件时 level 应为 %s", cnt, wantLevel),
					"按 1-4=preferred、5=review、6-9=confirm、0或>=10=block 修正 level", pid)
			}
		default:
			add(CodeGinCodePBCCheckIncomplete, ADSeverityBlock, fmt.Sprintf("pbcChecks[%s].level", pid),
				"PBC 检查 level 必须是 preferred、review、confirm 或 block",
				"填写合法 level 枚举", pid)
		}
	}

	issues = sortDesignIssues(issues)
	status := "pass"
	for _, is := range issues {
		if is.Severity == ADSeverityBlock {
			status = "block"
			break
		}
		if is.Severity == ADSeverityConfirm {
			status = "confirm"
		}
	}
	p.Status = status
	return GinCodeValidationResult{
		Status:           status,
		Profile:          p,
		ActualDimensions: actualDims,
		Issues:           issues,
	}
}

func adValidateGinCodePBCLimits(c ADContract) []DesignIssue {
	var out []DesignIssue
	n := len(c.PBCs)
	if n > GinCodeMaxPBCsPerProject {
		out = append(out, DesignIssue{
			Code: CodePBCLimitExceeded, Path: "pbcs", Severity: ADSeverityBlock,
			Text: fmt.Sprintf("项目有 %d 个 PBC，超过 GinCode 上限 %d", n, GinCodeMaxPBCsPerProject),
			Hint: "查重合并没有独立决策权的能力，或拆分为多个产品级 EBC / 项目，严禁超过 5 个 PBC",
		})
	} else if n == GinCodeMaxPBCsPerProject {
		out = append(out, DesignIssue{
			Code: CodePBCLimitReview, Path: "pbcs", Severity: ADSeverityConfirm,
			Text: "项目使用了 5 个 PBC，进入 GinCode 边界复核，须说明为什么不能合并为 4 个及以下",
			Hint: "在决策记录或 gincode-profile.json 说明第 5 个 PBC 的独立业务边界，由评审人确认",
		})
	}
	return out
}

func adValidateGinCodeComponents(c ADContract) ([]DesignIssue, map[string]int, []string) {
	var out []DesignIssue
	pbcSet := map[string]bool{}
	pbcIDs := make([]string, 0, len(c.PBCs))
	for _, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		if !pbcSet[id] {
			pbcSet[id] = true
			pbcIDs = append(pbcIDs, id)
		}
	}
	sort.Strings(pbcIDs)

	counts := map[string]int{}
	for _, pid := range pbcIDs {
		counts[pid] = 0
	}
	for i, comp := range c.Components {
		if !IsGinCodeDeliveryComponent(comp) {
			continue
		}
		owner := strings.TrimSpace(comp.OwnerPBCID)
		if owner == "" {
			out = append(out, DesignIssue{
				Code: CodeComponentOwnerMissing, Path: fmt.Sprintf("components[%d].ownerPbcId", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("独立交付组件 %q 没有唯一 ownerPbcId", strings.TrimSpace(comp.Name)),
				Hint:     "每个独立交付组件必须归属唯一 PBC（填写 ownerPbcId）", Refs: idRef(comp.ID),
			})
			continue
		}
		if !pbcSet[owner] {
			out = append(out, DesignIssue{
				Code: CodeComponentOwnerUnknown, Path: fmt.Sprintf("components[%d].ownerPbcId", i),
				Severity: ADSeverityBlock,
				Text:     fmt.Sprintf("组件归属 %s 不存在于 pbcs", owner),
				Hint:     "将 ownerPbcId 修正为 pbcs 中真实存在的稳定 ID", Refs: idRef(comp.ID),
			})
			continue
		}
		counts[owner]++
	}

	for _, pid := range pbcIDs {
		cnt := counts[pid]
		path := fmt.Sprintf("components[ownerPbcId=%s]", pid)
		switch {
		case cnt == 0:
			out = append(out, DesignIssue{
				Code: CodePBCComponentEmpty, Path: path, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("PBC %s 没有可独立构建、发布和验收的交付组件", pid),
				Hint: "为该 PBC 登记至少 1 个独立服务或独立作业组件（ownerPbcId 指向该 PBC）", Refs: idRef(pid),
			})
		case cnt > GinCodeMaxComponentsPerPBC:
			out = append(out, DesignIssue{
				Code: CodeComponentLimitExceeded, Path: path, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("PBC %s 有 %d 个独立交付组件，超过上限 %d", pid, cnt, GinCodeMaxComponentsPerPBC),
				Hint: "收敛组件边界或拆分交付范围，不得超过 9 个独立交付组件", Refs: idRef(pid),
			})
		case cnt >= 6:
			out = append(out, DesignIssue{
				Code: CodeComponentCountConfirm, Path: path, Severity: ADSeverityConfirm,
				Text: fmt.Sprintf("PBC %s 有 %d 个组件，必须说明独立发布与验收的必要性", pid, cnt),
				Hint: "逐一说明独立发布理由、合并代价、故障隔离与验收方式并交评审人确认", Refs: idRef(pid),
			})
		case cnt == 5:
			out = append(out, DesignIssue{
				Code: CodeComponentCountReview, Path: path, Severity: ADSeverityConfirm,
				Text: fmt.Sprintf("PBC %s 有 5 个组件，必须复核是否能由现有组件承接", pid),
				Hint: "复核第 5 个组件是否必要并在 profile 中记录理由", Refs: idRef(pid),
			})
		}
	}
	return out, counts, pbcIDs
}

// ValidateADContractGinCodeStage 在阶段 B / D / D1 执行原生的 GinCode 规模与七维检查。
func ValidateADContractGinCodeStage(stage string, c ADContract) []DesignIssue {
	if len(c.PBCs) == 0 {
		return nil
	}
	switch stage {
	case ADDesignStageB:
		return adValidateGinCodePBCLimits(c)
	case ADDesignStageD1:
		var out []DesignIssue
		out = append(out, adValidateGinCodePBCLimits(c)...)
		compIssues, _, _ := adValidateGinCodeComponents(c)
		out = append(out, compIssues...)
		return out
	case ADDesignStageD:
		var out []DesignIssue
		out = append(out, adValidateGinCodePBCLimits(c)...)
		compIssues, _, _ := adValidateGinCodeComponents(c)
		out = append(out, compIssues...)
		// 仅当存在完整多块设计（有表、有接口）时核对七维闭合，避免对半成品误报。
		if len(c.Tables) > 0 && len(c.APIs) > 0 {
			dims := EvaluateGinCodeDimensions(c)
			missing := []string{}
			for _, d := range ginCodeDimensionOrder {
				if !dims[d] {
					missing = append(missing, d)
				}
			}
			if len(missing) > 0 {
				out = append(out, DesignIssue{
					Code: CodeGinCodeDimensionMissing, Path: "gincode.dimensions",
					Severity: ADSeverityWarn,
					Text:     "GinCode 七维尚未完全闭合，缺少维度：" + strings.Join(missing, ", "),
					Hint:     "确认架构全景(G)、东西向(i)、南北向(n)、领域概念(C)、编排时序(o)、物理数据(d)、领域事件(e)均具备真实设计对象",
				})
			}
		}
		return out
	}
	return nil
}

// ValidateADContractGinCodeGate 在统一门禁入口（confirm/authorize/codegen）执行 GinCode 规模检查。
// 仅对 v2 且声明了 pbcs 的契约生效，保持旧 v1 契约与无 pbcs 单元契约 100% 向后兼容；
// 无主组件已由主门禁以 PBC_RESOURCE_NO_OWNER 精确拦截，此处不重复输出 COMPONENT_OWNER_MISSING
// 或因无主组件导致的伪 PBC_COMPONENT_EMPTY，确保主错误码稳定且无冗余噪音。
func ValidateADContractGinCodeGate(c ADContract) []DesignIssue {
	if EffectiveADSchemaVersion(c) < ADContractSchemaVersion || len(c.PBCs) == 0 {
		return nil
	}
	var out []DesignIssue
	out = append(out, adValidateGinCodePBCLimits(c)...)
	if len(c.Components) > 0 {
		compIssues, _, _ := adValidateGinCodeComponents(c)
		hasUnowned := false
		for _, is := range compIssues {
			if is.Code == CodeComponentOwnerMissing {
				hasUnowned = true
				break
			}
		}
		for _, is := range compIssues {
			if is.Code == CodeComponentOwnerMissing {
				continue
			}
			if is.Code == CodePBCComponentEmpty && hasUnowned {
				continue
			}
			out = append(out, is)
		}
	}
	return out
}

func equalIntMap(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
