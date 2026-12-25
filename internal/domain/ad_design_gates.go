package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 领域校验的统一入口（Gitee #IL48ZS T5）。
//
// 为什么要有这一层：同一份设计会在四个地方被问「能不能过」——保存草稿、确认设计、
// 授权作为构建输入、代码生成。以前每个入口自己挑一套规则（确认只跑旧五块 + v2 结构、
// 代码生成完全不跑 v2、权威判定只看旧五块），于是同一份结构在一个入口被拒、在另一个
// 入口被采信。这里把「规则」与「这道闸筛什么」分开：
//
//   - 规则只有一份：旧五块契约判定（ValidateADContract）、v2 结构判定
//     （ValidateADDesignModel）、代码生成的落点判据、已确认对象保护；
//   - 闸只决定筛选范围：draft 全记录不拦，confirm 拦 block，authorize/codegen 另把
//     「阻止授权的待确认问题」算成不放行，codegen 再加生成落点判据。
//
// severity 一个字都不改：OPEN_QUESTION_BLOCKS_AUTHORIZATION 仍是 confirm 级，是筛
// 选逻辑把它算成「这道闸不放行」。改写成 block 会让「确认」也被拦——确认设计的方法
// 是「先把这条问题标成已知、留待授权前解决」，不该在确认这一步就被卡死。
//
// 每条返回的诊断都带 Blocks：它拦哪几道闸。调用方用 GateBlockingIssues 取本闸的
// 阻断项，不再自己按 severity 猜。

// ADGate 是设计要过的一道闸。
type ADGate string

const (
	// ADGateDraft 保存草稿：结构规则不拦，只记录。
	ADGateDraft ADGate = "draft"
	// ADGateConfirm 确认设计：severity=block 拦，confirm 级只提示。
	ADGateConfirm ADGate = "confirm"
	// ADGateAuthorize 授权作为构建输入：block + 阻止授权的待确认问题都拦。
	ADGateAuthorize ADGate = "authorize"
	// ADGateCodegen 代码生成：同 authorize，另加旧五块的生成闸。
	ADGateCodegen ADGate = "codegen"
)

// ADGateValid 判闸名是否在枚举内。
func ADGateValid(gate ADGate) bool {
	switch gate {
	case ADGateDraft, ADGateConfirm, ADGateAuthorize, ADGateCodegen:
		return true
	}
	return false
}

// 本阶段（P5）新增的稳定 code。与既有 code 同一口径：同一判据永远同一个码。
const (
	// CodeGateUnknown 表示调用方传了一个不在枚举里的闸名。
	CodeGateUnknown = "GATE_UNKNOWN"
	// CodeContractBlocked 是旧五块契约判定（ValidateADContract）的阻断结论。
	// 那条判定从 #IL2RJA 起就没有稳定码与对象下标，这里统一挂这个码、位置带分类标签。
	CodeContractBlocked = "AD_CONTRACT_BLOCKED"
	// 以下五条是代码生成的落点判据：写得出来才生成得出来。
	CodeAPIDTOMissing           = "API_DTO_MISSING"
	CodeEntityFieldsMissing     = "ENTITY_FIELDS_MISSING"
	CodeAPIErrorDuplicate       = "API_ERROR_CODE_DUPLICATE"
	CodeAPIErrorMeaningConflict = "API_ERROR_MEANING_CONFLICT"
	CodeEventDirectionMissing   = "EVENT_DIRECTION_MISSING"
	// CodeDependencyUnregistered 表示跨单元依赖指向未登记单元（生成阶段阻断）。
	CodeDependencyUnregistered = "DEPENDENCY_UNREGISTERED"
	// CodeDependencyRegistryUnknown 表示读不到单元登记：判不了，只提示不拦。
	CodeDependencyRegistryUnknown = "DEPENDENCY_REGISTRY_UNKNOWN"
	// CodeConfirmedObjectChanged 表示已确认对象在确认新快照时被改动或删除。
	CodeConfirmedObjectChanged = "CONFIRMED_OBJECT_CHANGED"
	// CodeConfirmRevokeIncomplete 表示撤销确认没有留下 who/when/reason。
	CodeConfirmRevokeIncomplete = "CONFIRM_REVOKE_INCOMPLETE"
	// CodeMacroSkeletonIncomplete 表示当前单元 AD 仅为阶段一项目宏观 AD 绑定的战略骨架，
	// 尚未基于本 PBC 的 PRD / AT 生成详细 AD（C–F），阻止将其误当作完整设计确认或授权（#IL5UIB）。
	CodeMacroSkeletonIncomplete = "AD_MACRO_SKELETON_INCOMPLETE"
)

// ValidateADDesignForGate 是一份设计过某道闸时的全部诊断。
//
// registered / registryKnown 只有 codegen 闸用得上（跨单元依赖能否核对）；其余闸传
// nil / false 不影响结论。返回顺序稳定（按 code、path、text），同一份输入同一输出。
//
// 返回值是「这道闸会看的东西」的超集：draft 也返回全部诊断（只记录，不拦），
// 这样页面与修正请求拿到的是同一套问题，不会因为换了入口就少看几条。
func ValidateADDesignForGate(gate ADGate, unit string, c ADContract, registered map[string]bool, registryKnown bool) []DesignIssue {
	return ValidateADDesignForGateAgainst(gate, unit, nil, c, registered, registryKnown)
}

// ValidateADDesignForGateAgainst 是带「上一份已确认快照」的闸。
//
// prev 只在确认/授权/代码生成三道闸上参与判定：已确认对象被改动或删除要拦。草稿闸
// 不比对——草稿本来就可以随便改，保护发生在确认这一步。prev 为 nil 表示没有可比对
// 的已确认快照（第一份设计），不做保护判定。
func ValidateADDesignForGateAgainst(gate ADGate, unit string, prev *ADContract, c ADContract,
	registered map[string]bool, registryKnown bool) []DesignIssue {
	if !ADGateValid(gate) {
		return []DesignIssue{{
			Code: CodeGateUnknown, Path: "gate", Severity: ADSeverityBlock,
			Text:   fmt.Sprintf("闸名 %q 不在 draft / confirm / authorize / codegen 之内", string(gate)),
			Hint:   "闸的枚举只在 ADGate* 常量里登记；未知闸不能当成「什么都不拦」",
			Blocks: adGateAllBlocking(),
		}}
	}

	issues := []DesignIssue{}
	// 旧五块契约判定：确认与生成一直都要求它先过，这里保持不变。
	// 只取阻断项：它的提示项从来没进过确认/生成闸，加进来会改变既有入口的结论。
	for _, i := range BlockingADIssues(ValidateADContract(unit, c)) {
		issues = append(issues, DesignIssue{
			Code: CodeContractBlocked, Path: "legacy/" + i.Where, Severity: ADSeverityBlock,
			Text: i.Text,
			Hint: "旧五块契约（组件/接口/事件/实体/依赖）的判定见 ValidateADContract；它没有对象下标，位置只到分类",
		})
	}
	issues = append(issues, ValidateADDesignModel(c)...)
	// AT 追溯与覆盖判据（Gitee #IL48ZS T7）：block 级（场景没有回指需求/用例、
	// 关键需求没有场景覆盖）按同一套 adIssueGateBlocks 口径拦确认、授权与生成。
	//
	// 为什么必须接在闸上而不是只在阶段 E：阶段 E 只覆盖「分阶段生成」这一条路径。
	// 人手工确认、从别处导入一份契约、或回退到历史版本时，阶段 E 根本不跑——
	// 之前那两个 block 级判据在这三条入口上完全不设防（PR !234 复核缺陷一）。
	//
	// 高风险与 waiver 诊断也一并返回，但它们仍是 warn 级（adIssueGateBlocks 不给
	// Blocks），不拦任何闸：阶段 E 的修正循环不能因为「模型没写幂等场景」被反复
	// 推着重写——那会把判据当提示词用。
	issues = append(issues, ValidateATCoverage(c)...)
	// 设计决策记录（Gitee #IL48ZS T10 / PR !236 复核缺陷）：决策的结构判据也要接在闸上，
	// 否则 DECISION_AFFECTS_UNKNOWN / DECISION_SUPERSEDED_UNKNOWN 这两个 block 级判据
	// 只活在工作台视图里，坏决策照样能被确认、被授权成构建输入——和 P7 之前 AT 判据
	// 的缺口是同一个形状。
	//
	// 分级口径（与 AT 一致，别按 severity 猜）：
	//   - block（affects 悬空、取代关系悬空、决策 ID 重复）按 adIssueGateBlocks 拦三道闸；
	//   - warn（四类覆盖缺口、已接受却缺方案/理由、状态/类别写错）不拦任何闸：
	//     它们是「还没补」，不是「补错了」。一上来就拦会让所有旧单元确认不了，
	//     也会让阶段生成因为「模型没写决策」被反复推着重写——那是把判据当提示词用。
	//     取舍写在 docs/ad-design-decisions.md「这些诊断拦哪道闸」。
	//
	// 覆盖缺口仍要进闸的返回（warn，不阻断）：闸的返回既是「能不能过」的判据，
	// 也是「还差什么」的清单——与 P7 把 AT 高风险诊断接进闸是同一个口径。
	// 只做前者会让确认页对「一条决策都没写」完全沉默。
	issues = append(issues, ValidateADDecisions(c)...)
	issues = append(issues, ADDecisionCoverageOf(c).Issues...)
	// GinCode 规模门禁（pbc-ddd-architect 1.1.1）：
	// block 级（PBC>=6、组件>=10、无主/空组件）按 adIssueGateBlocks 拦三道闸；
	// confirm 级（5 PBC 边界复核、5 或 6-9 组件复核）仅提示不阻断，保持确认/授权语义清晰。
	issues = append(issues, ValidateADContractGinCodeGate(c)...)
	if gate == ADGateCodegen {
		issues = append(issues, adCodegenPlacementIssues(unit, c, registered, registryKnown)...)
	}
	if gate != ADGateDraft && prev != nil {
		issues = append(issues, adConfirmedObjectIssues(*prev, c)...)
	}
	if c.IsMacroSkeleton() {
		issues = append(issues, DesignIssue{
			Code: CodeMacroSkeletonIncomplete, Path: "stageScope", Severity: ADSeverityBlock,
			Text: "当前仅为项目宏观 AD 绑定的战略骨架，尚未基于本 PBC 的 PRD / AT 生成详细 AD",
			Hint: "请先在「方案 · PRD」页编写或导入本 PBC 的 PRD（及可选 AT/原型），再触发「生成 PBC 详细 AD」完成 C–F 阶段设计",
		})
	}

	out := make([]DesignIssue, 0, len(issues))
	for _, i := range issues {
		// 落点判据自带 Blocks（只拦 codegen）；其余按 severity 与 code 推。
		if i.Blocks == nil {
			i.Blocks = adIssueGateBlocks(i)
		}
		out = append(out, i)
	}
	return sortDesignIssues(out)
}

// GateBlockingIssues 取某道闸的阻断项，顺序沿用输入。
//
// 只认 ValidateADDesignForGate 产出的诊断（它们带 Blocks）。不要拿别的诊断源硬塞进
// 来再期望它按 severity 猜：闸与严重度本来就是两件事。
func GateBlockingIssues(gate ADGate, issues []DesignIssue) []DesignIssue {
	out := make([]DesignIssue, 0, len(issues))
	for _, i := range issues {
		for _, g := range i.Blocks {
			if g == string(gate) {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

// adGateAllBlocking 是「三道需要放行的闸」：未知闸名不能当成什么都不拦。
func adGateAllBlocking() []string {
	return []string{string(ADGateConfirm), string(ADGateAuthorize), string(ADGateCodegen)}
}

// adIssueGateBlocks 推一条诊断会拦哪几道闸。
//
// block 级拦确认、授权与生成；阻止授权的待确认问题只拦授权与生成（它的 severity
// 保持 confirm，确认这一步只提示）；其余不拦任何闸。
func adIssueGateBlocks(i DesignIssue) []string {
	switch {
	case i.Severity == ADSeverityBlock:
		return adGateAllBlocking()
	case i.Code == CodeOpenQuestionBlocks:
		// 只有「被标记为阻止授权」的待确认问题才走到这里；普通 confirm 级提示不拦。
		return []string{string(ADGateAuthorize), string(ADGateCodegen)}
	}
	return nil
}

// adCodegenPlacementIssues 是代码生成的落点判据：写得出来才生成得出来。
//
// 这些判据只属于生成闸：确认时「接口还没写出参」只是提示，生成时就必须拦——
// 生成不出来 DTO 的接口不是「写得不完整」，是「这份契约落不了代码」。
// 每条都带稳定 code 与对象路径（下标），便于逐条点名与定点修正。
func adCodegenPlacementIssues(unit string, c ADContract, registered map[string]bool, registryKnown bool) []DesignIssue {
	out := []DesignIssue{}
	add := func(path, code, text, hint string, refs ...string) {
		out = append(out, DesignIssue{
			Code: code, Path: path, Severity: ADSeverityBlock, Text: text, Hint: hint,
			Refs: refs, Blocks: []string{string(ADGateCodegen)},
		})
	}

	// 实体写了名字却没有字段：推导不出领域结构。
	for i, ent := range c.Entities {
		name := strings.TrimSpace(ent.Name)
		if name == "" {
			continue
		}
		if len(ent.Fields) == 0 {
			add(fmt.Sprintf("entities[%d]", i), CodeEntityFieldsMissing,
				"实体 "+name+" 没有字段，生成不出领域层结构",
				"补上字段（名称与类型）；只声明实体名生成不出可编译的领域模型", ent.ID)
		}
	}

	// 错误码：同一接口内重复、或同一码在不同接口里含义相左，都生成不出常量表。
	for _, errIss := range adAPIErrorCodeIssues(c) {
		errIss.Blocks = []string{string(ADGateCodegen)}
		out = append(out, errIss)
	}

	// 事件没写方向：生成不出发布还是订阅骨架。
	for i, e := range c.Events {
		topic := strings.TrimSpace(e.Topic)
		if topic == "" {
			continue
		}
		if strings.TrimSpace(e.Direction) == "" {
			add(fmt.Sprintf("events[%d].direction", i), CodeEventDirectionMissing,
				"事件 "+topic+" 没写方向（pub / sub），生成不出发布还是订阅骨架",
				"每条事件都要写 pub 或 sub；方向决定生成发布端还是订阅端", e.ID)
		}
	}

	// 接口入参与出参都没写：生成不出 DTO 骨架。
	for i, a := range c.APIs {
		key := adAPIKey(a.Method, a.Path)
		if key == "" {
			continue
		}
		if strings.TrimSpace(a.Request) == "" && strings.TrimSpace(a.Response) == "" {
			add(fmt.Sprintf("apis[%d]", i), CodeAPIDTOMissing,
				"接口 "+key+" 的入参与出参都没写，生成不出 DTO 骨架",
				"至少写出参摘要；接口是代码的入口，没有载荷就落不了 DTO", a.ID)
		}
	}

	// 跨单元依赖：读不到登记时只提示，不拦（宪法 II：缺证据不判绿，也不当违规）。
	for i, d := range c.Dependencies {
		target := strings.TrimSpace(d.Unit)
		if target == "" || target == strings.TrimSpace(unit) {
			continue // 空目标与自依赖已由旧五块判定拦过
		}
		if !registryKnown {
			out = append(out, DesignIssue{
				Code: CodeDependencyRegistryUnknown, Path: fmt.Sprintf("dependencies[%d]", i),
				Severity: ADSeverityWarn,
				Text:     "依赖 " + target + "：读不到单元登记，是否登记判不了（生成继续，但契约里这条依赖没有被核过）",
				Hint:     "账本里读得到单元登记后再核对；缺登记不等于依赖违规",
				Refs:     idRef(d.Unit),
			})
			continue
		}
		if !registered[target] {
			add(fmt.Sprintf("dependencies[%d]", i), CodeDependencyUnregistered,
				"依赖 "+target+"：单元登记里没有这个单元，跨单元只能依赖已登记单元",
				"先在项目里登记目标单元，或把这条依赖改成已登记的单元", target)
		}
	}
	return out
}

// adAPIErrorCodeIssues 校验接口错误码字典一致性：单接口内错误码不重复，跨接口同错误码含义必须一致。
// 同时供 Stage D 校验闸前置拦截与 ADGateCodegen 复核，避免全流程完成后才在代码生成闸被拦。
func adAPIErrorCodeIssues(c ADContract) []DesignIssue {
	var out []DesignIssue
	errMeaning := map[string]string{}
	errWhere := map[string]string{}
	for i, a := range c.APIs {
		key := adAPIKey(a.Method, a.Path)
		seen := map[string]bool{}
		for j, e := range a.Errors {
			code := strings.TrimSpace(e.Code)
			if code == "" {
				continue
			}
			if seen[code] {
				out = append(out, DesignIssue{
					Code: CodeAPIErrorDuplicate, Path: fmt.Sprintf("apis[%d].errors[%d]", i, j),
					Severity: ADSeverityBlock,
					Text:     "接口 " + key + " 的错误码 " + code + " 重复出现，无法生成错误码常量",
					Hint:     "同一接口内一个错误码只留一条；两条含义不同就拆成两个码",
					Refs:     idRef(a.ID),
				})
				continue
			}
			seen[code] = true
			meaning := strings.TrimSpace(e.Meaning)
			if prev, ok := errMeaning[code]; ok && prev != meaning {
				out = append(out, DesignIssue{
					Code: CodeAPIErrorMeaningConflict, Path: fmt.Sprintf("apis[%d].errors[%d]", i, j),
					Severity: ADSeverityBlock,
					Text:     fmt.Sprintf("错误码 %s 在 %s 与 %s 里含义不一致（%q / %q）", code, errWhere[code], key, prev, meaning),
					Hint:     "同一个错误码在全系统只能有一种完全一致的中文含义；不同业务场景请拆成不同的错误码（如 E_WORKORDER_SELF_ACCEPT vs E_HAZARD_SELF_ACCEPT）",
					Refs:     idRef(a.ID),
				})
				continue
			}
			errMeaning[code] = meaning
			errWhere[code] = key
		}
	}
	return out
}

// adConfirmedObjectIssues 比对上一份已确认快照与这次要确认的快照。
//
// 判定只在「上一份快照里 DecisionStatus=confirmed」的对象上做：
//   - 新快照里找不到 → 删除，拦；
//   - 找到了、内容（去掉元数据后）变了、且它仍然是 confirmed → 改动，拦；
//   - 找到了、内容变了、但它已不是 confirmed → 视为显式撤销确认，不拦；
//   - 内容没变 → 不拦，由 PreserveADConfirmedObjectStamps 原样保留 Version/By/At。
//
// 内容比较不看 ADMeta：decisionStatus 从 confirmed 变成别的就是撤销动作本身，
// 把它算成「内容变了」会让撤销永远做不到。
func adConfirmedObjectIssues(prev, next ADContract) []DesignIssue {
	out := []DesignIssue{}
	prevObjects := adDesignObjects(&prev)
	nextIndex := adObjectIndex(&next)
	for _, p := range prevObjects {
		if p.Meta == nil || p.Meta.DecisionStatus != ADDecisionConfirmed {
			continue
		}
		n, ok := nextIndex[adObjectIndexKeyOf(p)]
		if !ok {
			out = append(out, DesignIssue{
				Code: CodeConfirmedObjectChanged, Path: "before." + p.Path, Severity: ADSeverityBlock,
				Text: fmt.Sprintf("已确认对象 %s 在确认新快照时被删除（原位置 %s）",
					adObjectLabel(p), p.Path),
				Hint: "要删已确认对象，先显式撤销确认（对象级或整份，记录 who/when/reason），再提交新的确认快照",
				Refs: idRef(p.ID),
			})
			continue
		}
		if n.Meta == nil || n.Meta.DecisionStatus != ADDecisionConfirmed {
			continue // 已撤销确认：该对象不再受保护
		}
		if p.canon == n.canon {
			continue
		}
		out = append(out, DesignIssue{
			Code: CodeConfirmedObjectChanged, Path: n.Path, Severity: ADSeverityBlock,
			Text: fmt.Sprintf("已确认对象 %s 在确认新快照时被改动（%s）；要改已确认对象，先显式撤销确认",
				adObjectLabel(n), adConfirmedChangeSummary(p.fields, n.fields)),
			Hint: "撤销确认是一个明确动作：记录 who/when/reason 之后该对象不再受保护，再提交新的确认快照",
			Refs: idRef(n.ID),
		})
	}
	return out
}

// adConfirmedChangeSummary 把改动写成「字段：旧 → 新」，最多三处，避免正文过长。
func adConfirmedChangeSummary(before, after map[string]string) string {
	changes := adFieldChanges(before, after)
	parts := make([]string, 0, 3)
	for i, c := range changes {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("等 %d 处", len(changes)))
			break
		}
		parts = append(parts, fmt.Sprintf("字段 %s：旧「%s」→ 新「%s」", c.Field, c.Before, c.After))
	}
	if len(parts) == 0 {
		return "元数据之外的字段没有变化"
	}
	return strings.Join(parts, "；")
}

// adObjectLabel 给一个人能读的对象标签：有稳定 ID 用 ID，没有就用键的可读部分。
func adObjectLabel(o adDesignObject) string {
	return o.Label
}

// PreserveADConfirmedObjectStamps 让内容没变的已确认对象保留原来的 Version/By/At。
//
// 确认一版新快照时，重复确认同一批对象不该把它们重新盖章：那会让「这个对象上一次
// 被谁在什么时候确认」随时间漂移，追溯链也就失效了。
//
// 返回副本：调用方传进来的 next 不被就地改写（切片是浅拷贝，就地改会连带改到调用方）。
func PreserveADConfirmedObjectStamps(prev, next ADContract) ADContract {
	out := adCloneContract(next)
	prevIndex := adObjectIndex(&prev)
	for _, o := range adDesignObjects(&out) {
		if o.Meta == nil || o.Meta.DecisionStatus != ADDecisionConfirmed {
			continue
		}
		p, ok := prevIndex[adObjectIndexKeyOf(o)]
		if !ok || p.Meta == nil || p.Meta.DecisionStatus != ADDecisionConfirmed {
			continue
		}
		if p.canon != o.canon {
			continue
		}
		o.Meta.Version = p.Meta.Version
		o.Meta.ConfirmedBy = p.Meta.ConfirmedBy
		o.Meta.ConfirmedAt = p.Meta.ConfirmedAt
	}
	return out
}

// ADConfirmedObjectChanged 取「已确认对象被改动或删除」的诊断（Gitee #IL48ZS P8）。
//
// 编辑入口要用它：一次普通的草稿编辑不该被「结构里别处有阻断」拦下（草稿闸本来
// 只记录不拦），但改动一个已确认对象必须拦——那是保护，不是提示。判定仍是
// adConfirmedObjectIssues 那一份（经确认闸跑出来再筛 code），本函数不新增规则。
func ADConfirmedObjectChanged(unit string, prev, next ADContract) []DesignIssue {
	out := []DesignIssue{}
	for _, i := range ValidateADDesignForGateAgainst(ADGateConfirm, unit, &prev, next, nil, false) {
		if i.Code == CodeConfirmedObjectChanged {
			out = append(out, i)
		}
	}
	return out
}

// ADConfirmRevocation 是一次显式撤销确认。
//
// ObjectIDs 为空表示整份撤销。By / At / Reason 三个字段都必须有值：撤销是人的动作，
// 没有记录就等于没人撤销过——这种「悄悄撤销、再悄悄改」正是要拦住的东西。
type ADConfirmRevocation struct {
	ObjectIDs []string `json:"objectIds,omitempty"`
	By        string   `json:"by,omitempty"`
	At        string   `json:"at,omitempty"`
	Reason    string   `json:"reason,omitempty"`
}

// RevokeADDesignConfirmation 撤销确认：指定的（或全部）已确认对象回到 open，清掉盖章。
//
// 撤销之后该对象不再受「已确认对象不被改动」保护；撤销记录本身由调用方写成事实
// （who/when/reason 在 P6 的授权账本里），本函数只做纯投影变换，不读时钟、不写账本。
//
// 返回的诊断：
//   - CONFIRM_REVOKE_INCOMPLETE（block）：缺 who/when/reason，什么都不改；
//   - CONFIRM_REVOKE_INCOMPLETE（warn）：点名的对象当前不是已确认状态，撤销无效果；
//   - REF_TARGET_MISSING（block）：点名的对象在契约里不存在。
func RevokeADDesignConfirmation(c ADContract, rev ADConfirmRevocation) (ADContract, []DesignIssue) {
	issues := []DesignIssue{}
	if strings.TrimSpace(rev.By) == "" || strings.TrimSpace(rev.At) == "" || strings.TrimSpace(rev.Reason) == "" {
		issues = append(issues, DesignIssue{
			Code: CodeConfirmRevokeIncomplete, Path: "revocation", Severity: ADSeverityBlock,
			Text: "撤销确认必须记录 who/when/reason",
			Hint: "撤销是一个明确动作：写清谁在什么时候、因为什么撤销；缺任何一项都不执行",
		})
		return c, issues
	}

	out := adCloneContract(c)
	want := map[string]bool{}
	for _, id := range rev.ObjectIDs {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	objects := adDesignObjects(&out)
	found := map[string]bool{}
	for _, o := range objects {
		if o.Meta == nil || strings.TrimSpace(o.ID) == "" {
			continue
		}
		if len(want) > 0 && !want[o.ID] {
			continue
		}
		found[o.ID] = true
		if o.Meta.DecisionStatus != ADDecisionConfirmed {
			issues = append(issues, DesignIssue{
				Code: CodeConfirmRevokeIncomplete, Path: o.Path, Severity: ADSeverityWarn,
				Text: fmt.Sprintf("对象 %s 当前不是已确认状态，撤销无效果", o.ID),
				Hint: "只有 DecisionStatus=confirmed 的对象需要撤销", Refs: idRef(o.ID),
			})
			continue
		}
		o.Meta.DecisionStatus = ADDecisionOpen
		// 盖章随确认一起撤掉：撤销之后它不再是「某某确认过的版本」。
		o.Meta.Version = ""
		o.Meta.ConfirmedBy = ""
		o.Meta.ConfirmedAt = ""
	}
	for _, id := range SortedKeys(want) {
		if !found[id] {
			issues = append(issues, DesignIssue{
				Code: CodeRefTargetMissing, Path: "revocation.objectIds", Severity: ADSeverityBlock,
				Text: fmt.Sprintf("撤销目标 %q 在契约里不存在", id),
				Hint: "撤销只能点名契约里已有的对象 ID", Refs: idRef(id),
			})
		}
	}
	return out, issues
}

// adCloneContract 深拷贝一份契约。
//
// 为什么不用简单赋值：ADContract 的切片是浅拷贝，经指针就地改写会连带改到调用方的
// 底层数组，纯函数就变成了「顺手改了入参」。JSON 往返是最省事的深拷贝，字段全部
// omitempty，语义与字节都不变。
func adCloneContract(c ADContract) ADContract {
	raw, err := json.Marshal(c)
	if err != nil {
		return c
	}
	var out ADContract
	if err := json.Unmarshal(raw, &out); err != nil {
		return c
	}
	return out
}
