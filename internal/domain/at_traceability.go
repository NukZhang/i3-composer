package domain

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// 结构化 AT 的确定性渲染、追溯与覆盖缺口（Gitee #IL48ZS T7 / 阶段 P7）。
//
// 这一处只做确定性的事：
//   - 把已确认、已授权的契约里的验收场景渲染成 AT Markdown。格式与既有解析器
//     （ChecksFromAT）同一口径：`### AT-001 名称` + `- Given：/- When：/- Then：`，
//     不另造一套；编号直接取 ADAcceptanceScenario.ID，不按顺序重编。
//   - 用例图与活动图按契约里的对象生成 Mermaid 代码块；没有就如实写「无法生成」，
//     不补造。
//   - 追溯表从 TraceLinks 与对象自带引用生成，缺哪一段写「缺口」。
//   - 四类高风险检查用固定关键词与状态迁移判据，判不了的类别写「不适用」，
//     需要豁免的类别必须由人写 waiver 才放行。
//
// 为什么这一层不调模型、也不写执行状态：AT 是构建与验收的输入，同一份契约必须
// 永远渲染出同一串字节（digest 可复算、重放不漂移）；而「通过 / 失败」只能来自
// pipeline 的测试结果（FactCheckDefined 那条路径），设计草案冒充执行证据是
// issue 明确禁止的。所以本文件的输出里不允许出现执行结论字样，有自守卫测试盯着。

// 四类高风险检查的类别。取值是稳定字符串：waiver 按它匹配，页面与测试也按它匹配。
const (
	// CodeATScenarioNoReference 表示验收场景没有回指需求或用例。
	CodeATScenarioNoReference = "AT_SCENARIO_NO_REFERENCE"
	// CodeATCriticalRequirementUncovered 表示带业务规则的关键需求没有验收场景覆盖。
	CodeATCriticalRequirementUncovered = "AT_CRITICAL_REQUIREMENT_UNCOVERED"
	// CodeATHighRiskUncovered 表示四类高风险检查适用却没有任何场景覆盖，且没有 waiver。
	CodeATHighRiskUncovered = "AT_HIGH_RISK_UNCOVERED"
	// CodeATWaiverKindUnknown 表示豁免写了一个不认识的高风险类别。
	CodeATWaiverKindUnknown = "AT_WAIVER_KIND_UNKNOWN"
	// CodeATWaiverReasonEmpty 表示豁免没有写理由或确认人，等于没有豁免。
	CodeATWaiverReasonEmpty = "AT_WAIVER_REASON_EMPTY"
)

// 四类高风险检查的类别。取值是稳定字符串：waiver 按它匹配，页面与测试也按它匹配。
const (
	// ATRiskPermission 是权限 / 租户隔离。
	ATRiskPermission = "permission"
	// ATRiskIllegalState 是非法状态迁移（终态被绕过或没有场景覆盖）。
	ATRiskIllegalState = "illegal_state"
	// ATRiskIdempotency 是幂等 / 重复提交。
	ATRiskIdempotency = "idempotency"
	// ATRiskAsyncRetry 是异步失败 / 重试 / 补偿。
	ATRiskAsyncRetry = "async_retry"
)

// atRiskKinds 是四类检查的固定顺序与显示名。渲染与诊断共用这一份：
// 两处各写一遍，迟早出现「表格里四类、诊断里三类」。
var atRiskKinds = []struct {
	Kind  string
	Label string
}{
	{ATRiskPermission, "权限 / 租户隔离"},
	{ATRiskIllegalState, "非法状态迁移"},
	{ATRiskIdempotency, "幂等 / 重复提交"},
	// 标签刻意避开「失败」二字：它是类别名，但渲染正文里出现执行结论字样会
	// 与「设计草案不写执行结论」的自守卫相撞。类别语义由 Kind 与文档说明承担。
	{ATRiskAsyncRetry, "异步、重试与补偿"},
}

// 关键词判据。只收明确的业务词；判不了就不报，不做同义扩展或语义猜测。
var (
	atPermissionWords  = []string{"权限", "越权", "租户", "鉴权", "授权"}
	atIdempotencyWords = []string{"幂等", "重复提交", "重复请求", "重复调用", "重复执行", "重复下单"}
	atAsyncWords       = []string{"异步", "重试", "补偿", "死信", "重放"}
	// atTerminalStateWords 是「走到这里就不能再往前走」的状态写法。
	atTerminalStateWords = []string{"rejected", "canceled", "cancelled", "closed", "archived",
		"驳回", "已驳回", "取消", "已取消", "关闭", "已关闭", "撤销", "已撤销", "终止", "已终止", "作废", "已作废"}
	// atAssertionWords 是 Then 里的「确实断言了某件事」的最小线索。
	// 缺了这些词的 Then 仍可能是一句有效断言，所以只用于高风险类别的覆盖判断，
	// 不当成通用格式校验——那会变成用词表判业务。
	atAssertionWords = []string{"一次", "唯一", "同一", "不重复", "幂等", "拒绝", "返回", "报错",
		"保持不变", "不变", "不生效", "不写入", "不入账", "不扣减", "不重复入账"}
)

// ATRiskGap 是一处具体的覆盖缺口：定位到对象路径，并给出人能读懂的一句话。
type ATRiskGap struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// ATRiskStatus 是某一类高风险检查在这份设计上的结论。
//
// 三个布尔值的组合就是全部结论：不适用的不报；适用且覆盖的不报；
// 适用但没覆盖的，有 waiver 才算放行，否则判警告并列出缺口。
type ATRiskStatus struct {
	Kind       string      `json:"kind"`
	Label      string      `json:"label"`
	Applicable bool        `json:"applicable"`
	Covered    bool        `json:"covered"`
	Waived     bool        `json:"waived,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Evidence   []string    `json:"evidence,omitempty"`
	Missing    []ATRiskGap `json:"missing,omitempty"`
}

// ATRiskStatuses 给出四类高风险检查的结论（顺序固定，同一份契约同一份结论）。
//
// 纯函数：不读时钟、不读环境、不调模型。判据全部是关键词与状态迁移的确定性比较。
func ATRiskStatuses(c ADContract) []ATRiskStatus {
	out := make([]ATRiskStatus, 0, len(atRiskKinds))
	for _, k := range atRiskKinds {
		s := ATRiskStatus{Kind: k.Kind, Label: k.Label}
		// 只有「写得完整」的 waiver 才算豁免（Gitee #IL48ZS T7 复核缺陷二）。
		//
		// 为什么严：waiver 的效果是把这一类风险从缺口清单里拿掉。如果空白
		// {"kind":"permission"} 也能算，写一个空对象就等于静默抹掉一整类检查——
		// 审计上只剩一条「豁免没写理由」的提示，而真正的缺口不见了。所以这里只认
		// reason 与 by 都非空的 waiver；无效的那条仍由 ValidateATRisks 给出
		// AT_WAIVER_REASON_EMPTY / AT_WAIVER_KIND_UNKNOWN 说明它为什么无效。
		if w, ok := adATWaiverOf(c, k.Kind); ok {
			s.Applicable = true
			s.Waived = true
			s.Reason = strings.TrimSpace(w.Reason) + "（" + strings.TrimSpace(w.By) + "）"
			out = append(out, s)
			continue
		}
		switch k.Kind {
		case ATRiskPermission:
			s = adATPermissionStatus(c, s)
		case ATRiskIllegalState:
			s = adATIllegalStateStatus(c, s)
		case ATRiskIdempotency:
			s = adATIdempotencyStatus(c, s)
		case ATRiskAsyncRetry:
			s = adATAsyncStatus(c, s)
		}
		out = append(out, s)
	}
	return out
}

// adATWaiverOf 找某类检查的一份**可用** waiver；没有时返回 false。
//
// 只认写得完整的（见 adATWaiverUsable）：空白豁免由 ValidateATRisks 单独报，
// 但它不能改变这一类的风险结论。同一类写了多条时，任意一条完整即可生效。
func adATWaiverOf(c ADContract, kind string) (ATWaiver, bool) {
	for _, w := range c.ATWaivers {
		if strings.TrimSpace(w.Kind) == kind && adATWaiverUsable(w) {
			return w, true
		}
	}
	return ATWaiver{}, false
}

// adATWaiverUsable 判一条 waiver 写得够不够格生效：理由与确认人都非空。
//
// kind 是否在四类之内由调用方按 kind 查表保证（adATWaiverOf 只按已知 kind 找），
// 这里不重复判；写错 kind 的豁免根本匹配不上任何一类，因此不会生效。
func adATWaiverUsable(w ATWaiver) bool {
	return strings.TrimSpace(w.Reason) != "" && strings.TrimSpace(w.By) != ""
}

// adATPermissionStatus：设计里出现权限类词才适用；有一个场景写到该词就算覆盖。
func adATPermissionStatus(c ADContract, s ATRiskStatus) ATRiskStatus {
	if !adATAnyTextHas(atPermissionWords, adATDesignTexts(c)...) {
		s.Reason = "设计里没有出现权限、租户、鉴权相关口径"
		return s
	}
	s.Applicable = true
	for _, x := range c.AcceptanceScenarios {
		if adATContainsAny(adATScenarioText(x), atPermissionWords) && adATContainsAny(x.Then, atAssertionWords) {
			s.Covered = true
			s.Evidence = append(s.Evidence, strings.TrimSpace(x.ID))
		}
	}
	if !s.Covered {
		s.Missing = append(s.Missing, ATRiskGap{
			Path: "acceptanceScenarios",
			Text: "设计涉及权限或租户隔离，但没有任何验收场景断言越权 / 越界访问的结果",
		})
	}
	return s
}

// adATIllegalStateStatus：终态迁移每一条都要有场景覆盖，逐条给缺口。
func adATIllegalStateStatus(c ADContract, s ATRiskStatus) ATRiskStatus {
	type transition struct {
		path string
		id   string
		from string
		to   string
	}
	var terms []transition
	for i, a := range c.Aggregates {
		for j, st := range a.StateMachine {
			if adATTerminalState(st.To) {
				terms = append(terms, transition{
					path: fmt.Sprintf("aggregates[%d].stateMachine[%d]", i, j),
					id:   strings.TrimSpace(st.ID), from: strings.TrimSpace(st.From), to: strings.TrimSpace(st.To),
				})
			}
		}
	}
	for i, st := range c.StateTransitions {
		if adATTerminalState(st.To) {
			terms = append(terms, transition{
				path: fmt.Sprintf("stateTransitions[%d]", i),
				id:   strings.TrimSpace(st.ID), from: strings.TrimSpace(st.From), to: strings.TrimSpace(st.To),
			})
		}
	}
	if len(terms) == 0 {
		s.Reason = "设计里没有以驳回、取消、关闭这类终态收尾的状态迁移"
		return s
	}
	s.Applicable = true
	for _, t := range terms {
		hit := false
		for _, x := range c.AcceptanceScenarios {
			text := adATScenarioText(x)
			if (t.id != "" && strings.Contains(strings.ToLower(text), strings.ToLower(t.id))) ||
				adATContainsFold(text, t.to) {
				hit = true
				s.Evidence = append(s.Evidence, strings.TrimSpace(x.ID))
			}
		}
		if !hit {
			s.Missing = append(s.Missing, ATRiskGap{
				Path: t.path,
				Text: fmt.Sprintf("状态迁移 %s→%s 走到终态，但没有任何验收场景覆盖这条路径", t.from, t.to),
			})
		}
	}
	s.Covered = len(s.Missing) == 0
	if s.Covered {
		s.Evidence = adATUniq(s.Evidence)
	}
	return s
}

// adATIdempotencyStatus：When 或业务规则里出现幂等词才适用；Then 缺断言词就是缺口。
func adATIdempotencyStatus(c ADContract, s ATRiskStatus) ATRiskStatus {
	applicable := false
	for i, x := range c.AcceptanceScenarios {
		if !adATContainsAny(x.When, atIdempotencyWords) {
			continue
		}
		applicable = true
		if adATContainsAny(x.Then, atAssertionWords) {
			s.Evidence = append(s.Evidence, strings.TrimSpace(x.ID))
			continue
		}
		s.Missing = append(s.Missing, ATRiskGap{
			Path: fmt.Sprintf("acceptanceScenarios[%d].then", i),
			Text: fmt.Sprintf("场景 %s 的 When 写了重复提交或幂等，但 Then 没有可核对的断言", strings.TrimSpace(x.ID)),
		})
	}
	for i, r := range c.BusinessRules {
		if !adATContainsAny(r.Statement, atIdempotencyWords) {
			continue
		}
		applicable = true
		if len(s.Evidence) == 0 && len(s.Missing) == 0 {
			s.Missing = append(s.Missing, ATRiskGap{
				Path: fmt.Sprintf("businessRules[%d]", i),
				Text: fmt.Sprintf("业务规则 %s 涉及幂等或重复提交，但没有任何验收场景覆盖", strings.TrimSpace(r.ID)),
			})
		}
	}
	if !applicable {
		s.Reason = "设计里没有出现幂等、重复提交相关口径"
		return s
	}
	s.Applicable = true
	s.Covered = len(s.Evidence) > 0 && len(s.Missing) == 0
	s.Evidence = adATUniq(s.Evidence)
	return s
}

// adATAsyncStatus：出现异步 / 重试 / 补偿 / 死信 / 重放才算适用。
func adATAsyncStatus(c ADContract, s ATRiskStatus) ATRiskStatus {
	applicable := adATAnyTextHas(atAsyncWords, adATDesignTexts(c)...)
	for _, seq := range c.SystemSequences {
		for _, m := range seq.Messages {
			if strings.EqualFold(strings.TrimSpace(m.Kind), "async") {
				applicable = true
			}
		}
	}
	for _, seq := range c.PBCSequences {
		for _, m := range seq.Messages {
			if strings.EqualFold(strings.TrimSpace(m.Kind), "async") {
				applicable = true
			}
		}
	}
	if !applicable {
		s.Reason = "设计里没有异步、重试、补偿或死信相关口径"
		return s
	}
	s.Applicable = true
	for i, x := range c.AcceptanceScenarios {
		if !adATContainsAny(adATScenarioText(x), atAsyncWords) {
			continue
		}
		if adATContainsAny(x.Then, atAssertionWords) {
			s.Evidence = append(s.Evidence, strings.TrimSpace(x.ID))
			continue
		}
		s.Missing = append(s.Missing, ATRiskGap{
			Path: fmt.Sprintf("acceptanceScenarios[%d].then", i),
			Text: fmt.Sprintf("场景 %s 涉及异步或重试，但 Then 没有可核对的断言", strings.TrimSpace(x.ID)),
		})
	}
	if len(s.Evidence) == 0 && len(s.Missing) == 0 {
		s.Missing = append(s.Missing, ATRiskGap{
			Path: "acceptanceScenarios",
			Text: "设计涉及异步、重试或补偿，但没有任何验收场景覆盖",
		})
	}
	s.Covered = len(s.Evidence) > 0 && len(s.Missing) == 0
	s.Evidence = adATUniq(s.Evidence)
	return s
}

// adATDesignTexts 汇总参与「这一类别适不适用」判断的业务文本。
//
// 只收业务事实（需求、规则、场景、用例、角色）与活动步骤：
// 接口路径、表名这类技术写法不参与，避免把技术词误判成业务结论。
func adATDesignTexts(c ADContract) []string {
	var out []string
	for _, r := range c.Requirements {
		out = append(out, r.Title, r.Text)
	}
	for _, r := range c.BusinessRules {
		out = append(out, r.Statement)
	}
	for _, x := range c.AcceptanceScenarios {
		out = append(out, adATScenarioText(x))
	}
	for _, u := range c.UseCases {
		out = append(out, u.Name)
	}
	for _, s := range c.Scenarios {
		out = append(out, s.Name, s.Goal)
	}
	for _, f := range c.ActivityFlows {
		out = append(out, f.Steps...)
	}
	return out
}

func adATScenarioText(s ADAcceptanceScenario) string {
	return strings.Join([]string{s.Name, s.Given, s.When, s.Then}, " ")
}

func adATAnyTextHas(words []string, texts ...string) bool {
	for _, t := range texts {
		if adATContainsAny(t, words) {
			return true
		}
	}
	return false
}

func adATContainsAny(text string, words []string) bool {
	for _, w := range words {
		if adATContainsFold(text, w) {
			return true
		}
	}
	return false
}

func adATContainsFold(text, word string) bool {
	word = strings.TrimSpace(word)
	if word == "" {
		return false
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(word))
}

func adATTerminalState(s string) bool {
	return adATContainsAny(s, atTerminalStateWords)
}

func adATUniq(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// ValidateATCoverage 是 AT 追溯与覆盖的确定性判据。
//
// 四条规则（加 waiver 的形状检查）：
//  1. 每条 AT-* 场景必须回指一个需求与一个用例（对象自带引用或追溯边都算）；
//  2. 关键需求（被业务规则引用的需求）至少要有一条验收场景覆盖，否则逐条阻断；
//  3. 四类高风险检查适用却没有任何场景覆盖、又没有 waiver 时判警告并列出缺口；
//  4. waiver 必须写清理由与人，类别必须是四类之一——写错等于没豁免。
//
// 只判「有没有」，不判「覆盖得好不好」：后者要人读业务语义（宪法 II）。
func ValidateATCoverage(c ADContract) []DesignIssue {
	return ValidateATRequirements(c, ValidateATRisks(c))
}

// ValidateATRequirements 只判追溯与需求覆盖两类：每条场景要回指需求与用例，
// 每个关键需求至少有一条场景覆盖。
//
// 单独入口是给阶段 E 用的（Gitee #IL48ZS T7）：阶段生成循环里，高风险类别的缺口
// 一旦进阻断清单，模型只能靠反复重写场景去「凑」关键词，直到修正轮数用尽——
// 那不是设计收敛，是拿判据当提示词。高风险与 waiver 仍会在同一份结果里作为
// 警告给出（风险诊断由 ValidateATRisks 产出，按 severity 与其它诊断一起展示）。
func ValidateATRequirements(c ADContract, risks []DesignIssue) []DesignIssue {
	d := newDesignCollector()

	for i, s := range c.AcceptanceScenarios {
		id := strings.TrimSpace(s.ID)
		if id == "" {
			continue // 缺 ID 由结构层 ID_MISSING 判
		}
		hasReq := len(adATNonEmpty(s.RequirementIDs)) > 0 ||
			adATTraceLinked(c, "requirement", "acceptanceScenario", id)
		if !hasReq {
			d.add(ADSeverityBlock, CodeATScenarioNoReference, fmt.Sprintf("acceptanceScenarios[%d].requirementIds", i),
				fmt.Sprintf("验收场景 %s 没有回指任何需求", id),
				"每条 AT 场景至少回指一条需求，否则验收断言说不清在验哪条业务要求", id)
		}
		hasUseCase := strings.TrimSpace(s.UseCaseID) != "" ||
			adATTraceLinked(c, "useCase", "acceptanceScenario", id)
		if !hasUseCase {
			d.add(ADSeverityBlock, CodeATScenarioNoReference, fmt.Sprintf("acceptanceScenarios[%d].useCaseId", i),
				fmt.Sprintf("验收场景 %s 没有回指任何用例", id),
				"用例说明这条场景属于哪段业务活动；缺了它，AT 与活动图对不上", id)
		}
	}

	d.out = append(d.out, risks...)

	rulesByReq := map[string][]string{}
	for _, r := range c.BusinessRules {
		for _, rid := range adATNonEmpty(r.RequirementIDs) {
			rulesByReq[rid] = append(rulesByReq[rid], strings.TrimSpace(r.ID))
		}
	}
	scopedPBC, ownedReqs, otherPBCReqs := PBCDetailRequirementScope(c)
	isPBCDetail := strings.TrimSpace(c.StageScope) == ADStageScopePBCDetail
	anyReqCovered := false
	for _, req := range c.Requirements {
		if rid := strings.TrimSpace(req.ID); rid != "" && adATRequirementCovered(c, rid) {
			anyReqCovered = true
			break
		}
	}
	for i, req := range c.Requirements {
		rid := strings.TrimSpace(req.ID)
		if rid == "" {
			continue
		}
		if scopedPBC {
			if otherPBCReqs[rid] {
				continue
			}
			if len(ownedReqs) > 0 && !ownedReqs[rid] {
				continue
			}
		}
		rules := adATUniq(rulesByReq[rid])
		if len(rules) == 0 {
			continue // 非关键需求：由 Stage E 的既有口径判「有没有被覆盖」
		}
		if adATRequirementCovered(c, rid) {
			continue
		}
		sev := ADSeverityBlock
		hint := "关键需求至少要有一条 Given/When/Then 场景；确实不适用时在 atWaivers 里写明理由"
		if isPBCDetail && (!scopedPBC || len(ownedReqs) == 0) && anyReqCovered {
			sev = ADSeverityWarn
			hint = "单 PBC 详细设计仅要求覆盖归属本 PBC 的关键需求；若本需求归属本 PBC，请补充验收场景"
		}
		d.add(sev, CodeATCriticalRequirementUncovered, fmt.Sprintf("requirements[%d]", i),
			fmt.Sprintf("关键需求 %s《%s》关联 %d 条业务规则（%s），但没有任何验收场景覆盖",
				rid, strings.TrimSpace(req.Title), len(rules), strings.Join(rules, "、")),
			hint, rid)
	}

	return sortDesignIssues(d.out)
}

// ValidateATRisks 判四类高风险检查与 waiver 的写法，全部是警告级。
//
// 为什么单独一个入口：它回答的是「这份 AT 有没有覆盖到风险面」，与「需求有没有
// 被追溯」是两件事。两者混在一个阻断清单里，阶段生成与修正会被无关的类别反复打断。
func ValidateATRisks(c ADContract) []DesignIssue {
	d := newDesignCollector()
	for _, s := range ATRiskStatuses(c) {
		if !s.Applicable || s.Covered || s.Waived {
			continue
		}
		missing := s.Missing
		if len(missing) == 0 {
			missing = []ATRiskGap{{Path: "acceptanceScenarios", Text: "没有任何验收场景覆盖该类别"}}
		}
		sort.SliceStable(missing, func(i, j int) bool { return missing[i].Path < missing[j].Path })
		for _, g := range missing {
			d.add(ADSeverityWarn, CodeATHighRiskUncovered, g.Path,
				fmt.Sprintf("高风险类别「%s」有缺口：%s", s.Label, g.Text),
				"补一条覆盖该风险的验收场景，或在 atWaivers 里写明这一类不适用的理由")
		}
	}

	known := map[string]bool{}
	for _, k := range atRiskKinds {
		known[k.Kind] = true
	}
	for i, w := range c.ATWaivers {
		path := fmt.Sprintf("atWaivers[%d]", i)
		if !known[strings.TrimSpace(w.Kind)] {
			d.add(ADSeverityWarn, CodeATWaiverKindUnknown, path+".kind",
				fmt.Sprintf("豁免类别 %q 不在四类高风险检查之内", strings.TrimSpace(w.Kind)),
				"类别取 permission / illegal_state / idempotency / async_retry 之一；写错等于没有豁免")
			continue
		}
		if strings.TrimSpace(w.Reason) == "" || strings.TrimSpace(w.By) == "" {
			d.add(ADSeverityWarn, CodeATWaiverReasonEmpty, path,
				fmt.Sprintf("豁免类别 %s 没有写清理由或确认人", strings.TrimSpace(w.Kind)),
				"豁免要能审计：写清为什么这一类不适用，以及谁确认的", strings.TrimSpace(w.Kind))
		}
	}
	return sortDesignIssues(d.out)
}

// adATTraceLinked 判有没有一条追溯边把 fromType 的对象连到这条验收场景。
func adATTraceLinked(c ADContract, fromType, toType, toID string) bool {
	for _, l := range c.TraceLinks {
		if strings.TrimSpace(l.FromType) == fromType && strings.TrimSpace(l.ToType) == toType &&
			strings.TrimSpace(l.ToID) == toID {
			return true
		}
	}
	return false
}

// adATRequirementCovered 判一条需求有没有验收场景覆盖（对象引用或追溯边）。
func adATRequirementCovered(c ADContract, reqID string) bool {
	for _, s := range c.AcceptanceScenarios {
		for _, id := range s.RequirementIDs {
			if strings.TrimSpace(id) == reqID {
				return true
			}
		}
	}
	return adATHasScenarioTraceFrom(c, reqID)
}

// adATHasScenarioTraceFrom 判追溯边 requirement→acceptanceScenario 的 fromId 是否为该需求。
// 与 adATTraceLinked 的方向相反：覆盖判断关心「从这条需求出发的边」。
func adATHasScenarioTraceFrom(c ADContract, reqID string) bool {
	for _, l := range c.TraceLinks {
		if strings.TrimSpace(l.FromType) == "requirement" && strings.TrimSpace(l.FromID) == reqID &&
			strings.TrimSpace(l.ToType) == "acceptanceScenario" {
			return true
		}
	}
	return false
}

func adATNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ATRenderNote 写清这一版 AT 的口径来源，供版本 Note 使用（Gitee #IL48ZS T7）。
//
// 只有「契约里真有验收场景」时才算结构化渲染；其余情况返回 false，调用方沿用
// 原来的 Note，不冒充来源。adVersion 取契约的 ExtractedFrom，没有时用调用方给的
// 版本号。
func ATRenderNote(c *ADContract, adVersion string) (string, bool) {
	if c == nil || len(c.AcceptanceScenarios) == 0 {
		return "", false
	}
	v := strings.TrimSpace(c.ExtractedFrom)
	if v == "" {
		v = strings.TrimSpace(adVersion)
	}
	if v == "" {
		return "由结构化设计渲染（AD 版本未记录）", true
	}
	return "由结构化设计渲染（AD " + v + "）", true
}

// RenderATFromDesign 把一份已确认、已授权的契约渲染成 AT Markdown。
//
// 前置条件由调用方保证（codegen.Spec.ADContract 只在已确认且已授权时非 nil）。
// 本函数是纯函数：同一份契约永远得到同一串字节，不读时钟、不读环境、不调模型。
//
// 没有验收场景时照样产出可读正文，但明确写「没有登记验收场景，无法渲染断言」，
// 不补造任何 AT- 条目——补造的断言就是编出来的验收标准。
func RenderATFromDesign(c ADContract) (string, []DesignIssue) {
	issues := ValidateATCoverage(c)
	var b strings.Builder
	b.WriteString("# 验收标准 · 由结构化设计渲染\n\n")
	if v := strings.TrimSpace(c.ExtractedFrom); v != "" {
		b.WriteString("> 由结构化设计渲染（AD " + v + "）。")
	} else {
		b.WriteString("> 由结构化设计渲染（AD 版本未记录）。")
	}
	b.WriteString("本正文只有设计口径 Given/When/Then；每条的执行状态由 pipeline 的测试结果写入，设计草案不写执行结论。\n\n")
	adATUseCaseDiagram(&b, c)
	adATActivityDiagrams(&b, c)
	adATScenarios(&b, c)
	adATTraceTable(&b, c)
	adATRiskTable(&b, c)
	adATGapList(&b, issues)
	return b.String(), issues
}

// adATUseCaseDiagram 用参与者和用例画用例图。
func adATUseCaseDiagram(b *strings.Builder, c ADContract) {
	b.WriteString("## 用例图\n\n")
	if len(c.Actors) == 0 && len(c.UseCases) == 0 {
		b.WriteString("本设计没有登记参与者和用例，用例图无法生成（不补造）。\n\n")
		return
	}
	b.WriteString("```mermaid\nflowchart LR\n")
	for _, a := range c.Actors {
		fmt.Fprintf(b, "  %s([\"%s\"])\n", adATNodeID(a.ID), adATLabel(a.Name, a.ID))
	}
	for _, u := range c.UseCases {
		fmt.Fprintf(b, "  %s[\"%s\"]\n", adATNodeID(u.ID), adATLabel(u.Name, u.ID))
		for _, aid := range adATNonEmpty(u.ActorIDs) {
			fmt.Fprintf(b, "  %s --> %s\n", adATNodeID(aid), adATNodeID(u.ID))
		}
	}
	b.WriteString("```\n\n")
}

// adATActivityDiagrams 用活动流的步骤画活动图；没有活动流时如实说明。
func adATActivityDiagrams(b *strings.Builder, c ADContract) {
	b.WriteString("## 活动图\n\n")
	if len(c.ActivityFlows) == 0 {
		b.WriteString("本设计没有登记活动流，活动图无法生成（不补造）。\n\n")
		return
	}
	b.WriteString("```mermaid\nflowchart TD\n")
	for _, f := range c.ActivityFlows {
		title := adATLabel(f.Name, f.ID)
		if uc := strings.TrimSpace(f.UseCaseID); uc != "" {
			title += " · " + uc
		}
		fmt.Fprintf(b, "  subgraph %s[\"%s\"]\n", adATNodeID(f.ID), title)
		b.WriteString("  direction LR\n")
		steps := adATNonEmpty(f.Steps)
		if len(steps) == 0 {
			fmt.Fprintf(b, "    %s[\"%s\"]\n", adATNodeID(f.ID+"-STEP-1"), "（未写步骤）")
			b.WriteString("  end\n")
			continue
		}
		for i, step := range steps {
			fmt.Fprintf(b, "    %s[\"%s\"]\n", adATNodeID(fmt.Sprintf("%s-STEP-%d", f.ID, i+1)), adATLabel(step, step))
			if i > 0 {
				fmt.Fprintf(b, "    %s --> %s\n",
					adATNodeID(fmt.Sprintf("%s-STEP-%d", f.ID, i)), adATNodeID(fmt.Sprintf("%s-STEP-%d", f.ID, i+1)))
			}
		}
		b.WriteString("  end\n")
	}
	b.WriteString("```\n\n")
}

// adATScenarios 输出能被既有解析器识别的验收场景段落。
//
// 缺 Given/When/Then 的场景不渲染成 AT- 条目：渲染出来解析器会判整份 AT 无效，
// 更糟的是拿一句占位文案冒充断言。它们进缺口清单。
func adATScenarios(b *strings.Builder, c ADContract) {
	b.WriteString("## 验收场景（Given / When / Then）\n\n")
	rendered := 0
	for _, s := range c.AcceptanceScenarios {
		id := strings.TrimSpace(s.ID)
		g, w, t := adATOneLine(s.Given), adATOneLine(s.When), adATOneLine(s.Then)
		if id == "" || g == "" || w == "" || t == "" {
			continue
		}
		name := adATOneLine(s.Name)
		fmt.Fprintf(b, "### %s %s\n- Given：%s\n- When：%s\n- Then：%s\n\n", id, name, g, w, t)
		rendered++
	}
	if rendered == 0 {
		b.WriteString("本设计没有可渲染的验收场景（缺 Given/When/Then 的场景列在缺口里）。\n\n")
	}
}

// adATTraceTable 输出「需求 → 用例 → 验收场景 → 聚合/表/接口」追溯表。
//
// 每个单元格只写真实存在的 ID。缺一段写「缺口」，不从名称或顺序推断关联。
func adATTraceTable(b *strings.Builder, c ADContract) {
	b.WriteString("## 追溯表\n\n")
	if len(c.Requirements) == 0 {
		b.WriteString("本设计没有登记需求，追溯表无法生成（不补造）。\n\n")
		return
	}
	b.WriteString("| 需求 | 用例 | 验收场景 | 聚合 / 表 / 接口 |\n|---|---|---|---|\n")
	for _, row := range adATTraceRows(c) {
		fmt.Fprintf(b, "| %s | %s | %s | %s |\n", row[0], row[1], row[2], row[3])
	}
	b.WriteString("\n")
}

// adATTraceRows 生成追溯表的行（每行四列，缺的列写「缺口」）。
func adATTraceRows(c ADContract) [][4]string {
	var rows [][4]string
	for _, r := range c.Requirements {
		rid := strings.TrimSpace(r.ID)
		if rid == "" {
			continue
		}
		useCases := adATUseCasesOf(c, rid)
		scenarios := adATScenariosOf(c, rid, useCases)
		resources := adATResourcesOf(c, rid, useCases, scenarios)
		rows = append(rows, [4]string{
			fmt.Sprintf("%s %s", rid, strings.TrimSpace(r.Title)),
			adATCell(useCases),
			adATCell(scenarios),
			adATCell(resources),
		})
	}
	return rows
}

// ATTraceRow 是追溯表的一行，字段可空（空表示那一段是缺口）。
//
// 为什么把它从 adATTraceRows 的 [4]string 里拆出来（Gitee #IL48ZS P8）：页面要按列
// 渲染表格，也要能按「需求 / 用例 / 验收场景 / 聚合与表与接口」分列高亮缺口。
// 但行的生成规则只能有一份——Markdown 渲染与工作台视图读同一个 ATTraceRows，
// 两处各写一遍迟早出现「文档里四行、页面上三行」。
type ATTraceRow struct {
	// Requirement 是「需求 ID + 标题」，与渲染正文同一写法。
	Requirement string `json:"requirement"`
	UseCases    string `json:"useCases"`
	Scenarios   string `json:"scenarios"`
	Resources   string `json:"resources"`
	// Gaps 列出为空的列名（useCases / scenarios / resources）：页面据此标「缺口」。
	Gaps []string `json:"gaps"`
}

// ATTraceRows 生成追溯表的行（导出给工作台视图用）。
//
// 顺序与 Requirements 一致；没有需求时返回空切片（表判不了，由调用方说明原因）。
func ATTraceRows(c ADContract) []ATTraceRow {
	raw := adATTraceRows(c)
	out := make([]ATTraceRow, 0, len(raw))
	for _, r := range raw {
		row := ATTraceRow{Requirement: r[0], UseCases: r[1], Scenarios: r[2], Resources: r[3], Gaps: []string{}}
		for i, name := range []string{"useCases", "scenarios", "resources"} {
			if strings.TrimSpace(r[i+1]) == "缺口" {
				row.Gaps = append(row.Gaps, name)
			}
		}
		out = append(out, row)
	}
	return out
}

func adATUseCasesOf(c ADContract, reqID string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, u := range c.UseCases {
		for _, id := range u.RequirementIDs {
			if strings.TrimSpace(id) == reqID {
				add(u.ID)
			}
		}
	}
	for _, l := range c.TraceLinks {
		if strings.TrimSpace(l.FromType) == "requirement" && strings.TrimSpace(l.FromID) == reqID &&
			strings.TrimSpace(l.ToType) == "useCase" {
			add(l.ToID)
		}
	}
	return out
}

func adATScenariosOf(c ADContract, reqID string, useCases []string) []string {
	inUseCase := map[string]bool{}
	for _, id := range useCases {
		inUseCase[id] = true
	}
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, s := range c.AcceptanceScenarios {
		for _, id := range s.RequirementIDs {
			if strings.TrimSpace(id) == reqID {
				add(s.ID)
			}
		}
		if uc := strings.TrimSpace(s.UseCaseID); uc != "" && inUseCase[uc] {
			add(s.ID)
		}
	}
	for _, l := range c.TraceLinks {
		from, to := strings.TrimSpace(l.FromType), strings.TrimSpace(l.ToType)
		if to != "acceptanceScenario" {
			continue
		}
		if from == "requirement" && strings.TrimSpace(l.FromID) == reqID {
			add(l.ToID)
		}
		if from == "useCase" && inUseCase[strings.TrimSpace(l.FromID)] {
			add(l.ToID)
		}
	}
	return out
}

// adATResourcesOf 取追溯边里指向聚合 / 表 / 接口的端点。
func adATResourcesOf(c ADContract, reqID string, useCases, scenarios []string) []string {
	nodes := map[string]bool{reqID: true}
	for _, id := range useCases {
		nodes[id] = true
	}
	for _, id := range scenarios {
		nodes[id] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, l := range c.TraceLinks {
		to := strings.TrimSpace(l.ToType)
		if to != "aggregate" && to != "table" && to != "api" {
			continue
		}
		if !nodes[strings.TrimSpace(l.FromID)] {
			continue
		}
		id := strings.TrimSpace(l.ToID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func adATCell(ids []string) string {
	if len(ids) == 0 {
		return "缺口"
	}
	return strings.Join(ids, "、")
}

// adATRiskTable 输出四类高风险检查的结论。
func adATRiskTable(b *strings.Builder, c ADContract) {
	b.WriteString("## 高风险类别\n\n")
	b.WriteString("| 类别 | 结论 | 依据 |\n|---|---|---|\n")
	for _, s := range ATRiskStatuses(c) {
		verdict := "不适用"
		reason := s.Reason
		switch {
		case s.Waived:
			verdict = "豁免"
		case s.Covered:
			verdict = "覆盖"
			reason = strings.Join(s.Evidence, "、")
		case s.Applicable:
			verdict = "缺口"
			texts := make([]string, 0, len(s.Missing))
			for _, g := range s.Missing {
				texts = append(texts, g.Path+"："+g.Text)
			}
			reason = strings.Join(texts, "；")
		}
		fmt.Fprintf(b, "| %s | %s | %s |\n", s.Label, verdict, adATOneLine(reason))
	}
	b.WriteString("\n")
}

// adATGapList 把确定性判据给出的缺口逐条列出来。
func adATGapList(b *strings.Builder, issues []DesignIssue) {
	b.WriteString("## 缺口\n\n")
	if len(issues) == 0 {
		b.WriteString("按确定性判据未发现缺口；业务语义的覆盖质量仍由人审查。\n\n")
		return
	}
	for _, i := range issues {
		fmt.Fprintf(b, "- %s（%s，%s）\n", adATOneLine(i.Text), i.Path, i.Code)
	}
	b.WriteString("\n")
}

// adATNodeID 把稳定 ID 换成 Mermaid 节点名。
func adATNodeID(id string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(id) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" {
		return "node"
	}
	return out
}

// adATLabel 生成 Mermaid 节点标签：双引号与竖线会破坏语法，换成安全字符。
func adATLabel(name, fallback string) string {
	s := adATOneLine(name)
	if s == "" {
		s = strings.TrimSpace(fallback)
	}
	if s == "" {
		s = "（未命名）"
	}
	r := strings.NewReplacer("\"", "'", "|", "/", "[", "(", "]", ")", "{", "(", "}", ")")
	return r.Replace(s)
}

// adATOneLine 把可能带换行的正文压成一行：表格与 Markdown 段落都不能被正文拆开。
func adATOneLine(s string) string {
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}
