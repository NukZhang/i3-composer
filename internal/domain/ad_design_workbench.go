package domain

import (
	"fmt"
	"strings"
)

// 工作台设计视图（Gitee #IL48ZS 阶段 P8）。
//
// 这一层只做「把一份契约摆到页面要的格子里」，一条规则都不重写：
//   - 取哪份契约由 ResolveADStructure 决定（结构 → 草稿 → Markdown 预填），
//     本文件只按它给的指针选，不另起一套口径；
//   - 哪些块判不了由 ADDesignCoverageOf 决定，页面据 Missing 显示「判不了」；
//   - 校验结论由 ValidateADDesignForGate* 给出，闸的阻断数由 GateBlockingIssues 数；
//   - AT 的四类高风险结论与追溯表来自 ATRiskStatuses / ATTraceRows，不在这里重判。
//
// 唯一「新增的判断」是分组：哪个聚合/表/接口/事件属于哪个 PBC、接口方向分南北与
// 东西、资源有没有主。分组只按对象自己的字段（pbcId / ownerPbcId / direction /
// providerPbcId / producerPbcId）与引用关系（表的 aggregateId 指到哪个聚合）做，
// 不按名字猜、不按顺序猜。归不了组的对象进 Unowned / Ungrouped，页面显示
// 「无主 / 未归属」，不静默丢掉。

// ADDesignSource 是这份视图取用的契约来自哪里。
const (
	// ADDesignSourceStructure 是已确认且过授权闸的结构（ResolveADStructure 的 Structure）。
	ADDesignSourceStructure = "structure"
	// ADDesignSourceDraft 是落账了但未确认的结构（Draft）。
	ADDesignSourceDraft = "draft"
	// ADDesignSourcePreview 是按当前 Markdown 现抽的预填（Preview）。
	ADDesignSourcePreview = "preview"
)

// ADDesignWorkbenchView 是「这一版 AD 的设计视图」，页面一次读全量。
type ADDesignWorkbenchView struct {
	Unit string `json:"unit"`
	// Version 是看的是哪一版 AD。
	Version string `json:"version"`
	// Source 取 ADDesignSource*：结构 / 草稿 / 正文预填。页面据此说「这是未确认草稿」。
	Source string `json:"source"`
	// Authority / AuthorityText / Reason 沿用 ResolveADStructure 的结论，不重算。
	Authority     string `json:"authority"`
	AuthorityText string `json:"authorityText"`
	Reason        string `json:"reason,omitempty"`
	// Confirmed 表示这份契约本身已确认；草稿与预填一律 false。
	Confirmed bool `json:"confirmed"`
	// Legacy 表示 schemaVersion<2（旧五块语义）。
	Legacy        bool `json:"legacy"`
	SchemaVersion int  `json:"schemaVersion"`
	// Counts 是旧五块的计数（组件/接口/事件/实体/依赖）。
	Counts ADCounts `json:"counts"`
	// Coverage 说明 v2 各块写了没有；页面据 Missing 说「判不了」。
	Coverage ADDesignCoverage `json:"coverage"`
	// Authorization 是这一版的有效授权结论（复用 T6 的读取口径）。
	Authorization ADAuthorizationState `json:"authorization"`
	// Grants 是授权与撤销的完整历史（被撤销/被取代的也在，带标记）。
	Grants []ADAuthorizationRecord `json:"grants"`

	Strategic ADDesignStrategic `json:"strategic"`

	Concepts         []ADConcept         `json:"concepts"`
	ConceptRelations []ADConceptRelation `json:"conceptRelations"`

	// PBCGroups 是按 PBC 分好的战术层与物理层对象。
	PBCGroups []ADPBCGroup `json:"pbcGroups"`
	// Ungrouped 是挂在聚合之外的顶层战术对象（没有 PBC 归属可依）。
	Ungrouped ADDesignUngrouped `json:"ungrouped"`
	// Unowned 是没有归属 PBC 的资源（数据存储与中间件）。
	Unowned ADDesignUnowned `json:"unowned"`

	APIs   ADDesignAPIGroups   `json:"apis"`
	Events ADDesignEventGroups `json:"events"`

	// Design 是这一版**原样**的契约（取用的那一份：结构 / 草稿 / 预填）。
	//
	// 为什么整份带上：编辑抽屉要能拿到「被点的那一块」的完整字段、对象级确认要按
	// 稳定 ID 点名、页面也不用为大图再拉一次接口。它与各分组是同一份内容，分组只是
	// 摆法；规则仍只认 Design 这一份。
	Design *ADContract `json:"design"`

	Sequences  ADDesignSequences  `json:"sequences"`
	AT         ADDesignAT         `json:"at"`
	Validation ADDesignValidation `json:"validation"`
	// Decisions 是设计决策记录分区（Gitee #IL48ZS T10）：记录本身、四类覆盖与
	// 「上次确认以来哪些 AT 场景需要复核」。判定全部来自 domain 的纯函数，
	// 本结构只负责摆好。
	Decisions ADDesignDecisions `json:"decisions"`
}

// ADDesignDecisions 是工作台的决策记录分区。
type ADDesignDecisions struct {
	Items []ADDecision `json:"items"`
	// Coverage 是四类关键决策的覆盖结论；Available=false 表示判不了（页面显示原因）。
	Coverage ADDecisionCoverage `json:"coverage"`
	// Impact 是「与旧快照比，改了哪些决策、牵动哪些 AT 场景」。
	Impact ATDecisionImpact `json:"impact"`
	// Validation 是决策记录自身的结构诊断（悬空 affects、取代关系等）。
	Validation []DesignIssue `json:"validation"`
}

// ADDesignStrategic 是战略层：领域、子域、限界上下文、上下文映射与 PBC 概况。
type ADDesignStrategic struct {
	Domains         []ADDomain         `json:"domains"`
	Subdomains      []ADSubdomain      `json:"subdomains"`
	BoundedContexts []ADBoundedContext `json:"boundedContexts"`
	ContextMappings []ADContextMapping `json:"contextMappings"`
	PBCs            []ADPBCSummary     `json:"pbcs"`
}

// ADPBCSummary 是一个 PBC 的概况：原对象 + 四个计数。
//
// 计数按引用关系数：聚合/表看 pbcId，接口看 providerPbcId，事件看
// producerPbcId 或「本 PBC 在 consumers 里」。没有可数的时候是 0，不是判不了——
// 计数回答「这一块写了几个」，写没写由 Coverage 回答。
type ADPBCSummary struct {
	ADPBC
	AggregateCount int `json:"aggregateCount"`
	TableCount     int `json:"tableCount"`
	APICount       int `json:"apiCount"`
	EventCount     int `json:"eventCount"`
}

// ADPBCGroup 是一个 PBC 下的战术层与物理层对象。
type ADPBCGroup struct {
	PBC ADPBCSummary `json:"pbc"`
	// Components 是归属本 PBC 的服务组件（ownerPbcId）。空表示这一 PBC 没登记服务，
	// 页面据此说「未登记服务组件」而不是画一个假节点。
	Components     []ADComponent     `json:"components"`
	Aggregates     []ADAggregate     `json:"aggregates"`
	Tables         []ADTable         `json:"tables"`
	DomainServices []ADDomainService `json:"domainServices"`
	Commands       []ADCommand       `json:"commands"`
	APIs           []ADAPI           `json:"apis"`
	Events         []ADEvent         `json:"events"`
	Datastores     []ADDatastore     `json:"datastores"`
	Middleware     []ADMiddleware    `json:"middleware"`
	Sequences      []ADPBCSequence   `json:"sequences"`
}

// ADDesignUngrouped 是顶层声明、不挂在任何 PBC 聚合下的战术对象。
type ADDesignUngrouped struct {
	ValueObjects     []ADValueObject     `json:"valueObjects"`
	DomainServices   []ADDomainService   `json:"domainServices"`
	Commands         []ADCommand         `json:"commands"`
	Invariants       []ADInvariant       `json:"invariants"`
	StateTransitions []ADStateTransition `json:"stateTransitions"`
	DomainEvents     []ADDomainEvent     `json:"domainEvents"`
}

// ADDesignUnowned 是没有归属 PBC 的资源。
//
// 归属为空、或指向一个契约里不存在的 PBC，都进这里：页面把「无主」显式列出来。
// 判定这类资源算不算阻断由校验（PBC_RESOURCE_NO_OWNER）给，本结构只负责不把它
// 静默塞进某个 PBC。
type ADDesignUnowned struct {
	Datastores []ADDatastore  `json:"datastores"`
	Middleware []ADMiddleware `json:"middleware"`
}

// ADDesignAPIGroups 是按方向分好的接口。空方向单独一组，不替它猜方向。
type ADDesignAPIGroups struct {
	NorthSouth []ADAPI `json:"northSouth"`
	EastWest   []ADAPI `json:"eastWest"`
	Unlabeled  []ADAPI `json:"unlabeled"`
}

// ADDesignEventGroups 是按发布/订阅分好的事件。空方向单独一组。
type ADDesignEventGroups struct {
	Published  []ADEvent `json:"published"`
	Subscribed []ADEvent `json:"subscribed"`
	Unlabeled  []ADEvent `json:"unlabeled"`
}

// ADDesignSequences 是两级时序：系统时序（跨域）与 PBC 内时序。
type ADDesignSequences struct {
	System []ADSystemSequence `json:"system"`
	PBC    []ADPBCSequence    `json:"pbc"`
}

// ADDesignAT 是验收设计的展示面：场景、四类高风险结论、追溯表行。
type ADDesignAT struct {
	Scenarios []ADAcceptanceScenario `json:"scenarios"`
	// Risks 是 ATRiskStatuses 的原样结论（顺序固定：权限、非法状态、幂等、异步）。
	Risks []ATRiskStatus `json:"risks"`
	// TraceRows 是追溯表的行；TraceAvailable=false 表示没有登记需求，表判不了。
	TraceRows      []ATTraceRow `json:"traceRows"`
	TraceAvailable bool         `json:"traceAvailable"`
}

// ADDesignActions 是设计视图上各动作能不能点，由服务端按权限与状态算出。
//
// 为什么放在服务端（Gitee #IL48ZS P8）：页面自己判「现在能不能授权」等于把授权闸、
// 迁移口径、版本状态抄进前端；抄一遍就会与接口各说各话。这里每一项都只把已有的
// 结论翻成布尔，并写清不能点的原因（Reason 只填被拦的那些动作）。
type ADDesignActions struct {
	// CanEdit：有写权限即可编辑。没有结构时同样可编辑（编辑按正文预填起稿）。
	CanEdit bool `json:"canEdit"`
	// CanConfirm：有写权限、存在未确认结构且确认闸无阻断，可整份确认结构化契约（#IL7LQF）。
	CanConfirm bool `json:"canConfirm"`
	// CanConfirmObjects：这份契约里有可被单独确认的对象（带稳定 ID 的对象）。
	CanConfirmObjects bool `json:"canConfirmObjects"`
	// CanRevokeConfirm：当前契约里有确认的事（整份确认或对象级确认）。
	CanRevokeConfirm bool `json:"canRevokeConfirm"`
	// CanAuthorize：这一版已确认且过授权闸。
	CanAuthorize bool `json:"canAuthorize"`
	// CanRevokeAuthorization / CanRollback：当前有有效授权。
	CanRevokeAuthorization bool `json:"canRevokeAuthorization"`
	CanRollback            bool `json:"canRollback"`
	// CanTransitionToStrict：当前走迁移口径（legacy），可以显式切到严格口径。
	CanTransitionToStrict bool `json:"canTransitionToStrict"`
	// Reason 是「为什么现在不能做」的一句话，键是动作名。
	Reason map[string]string `json:"reason,omitempty"`
}

// ADDesignActionsFor 按视图结论与调用方权限算出按钮可用性。
//
// 纯函数：不读时钟、不读账本。writable 为假（当前会话没有写权限）时全部不可点，
// 原因统一写成权限——与结构视图的 confirmBlocked 同一句话。
func ADDesignActionsFor(view ADDesignWorkbenchView, writable bool) ADDesignActions {
	a := ADDesignActions{Reason: map[string]string{}}
	if !writable {
		for _, k := range []string{"edit", "confirm", "authorize", "transition", "revoke", "revokeConfirm", "confirmObjects"} {
			a.Reason[k] = "当前会话没有确认 PO / AD 的权限"
		}
		return a
	}
	a.CanEdit = true
	if view.Design == nil {
		a.Reason["confirm"] = "当前没有可确认的结构化契约"
	} else if view.Confirmed {
		a.Reason["confirm"] = "这一版结构已确认，可直接授权或继续编辑"
	} else if blocking := GateBlockingIssues(ADGateConfirm, view.Validation.Issues); len(blocking) > 0 {
		a.Reason["confirm"] = fmt.Sprintf("确认闸有 %d 处阻断：%s", len(blocking), blocking[0].Text)
	} else {
		a.CanConfirm = true
	}
	a.CanConfirmObjects = adHasIdentifiedObjects(view.Design)
	a.CanRevokeConfirm = view.Confirmed || adHasConfirmedObjects(view.Design)
	if !view.Confirmed {
		a.Reason["authorize"] = "这一版结构还没有确认，未确认的设计不能授权"
	} else if len(view.Validation.AuthorizeBlocking) > 0 {
		a.Reason["authorize"] = fmt.Sprintf("授权闸有 %d 处阻断：%s",
			len(view.Validation.AuthorizeBlocking), view.Validation.AuthorizeBlocking[0].Text)
	} else {
		a.CanAuthorize = true
	}
	// 撤销只撤「真实存在的授权事实」：迁移口径没有任何授权事实，撤销接口会 400
	// （EffectiveADAuthorization 拿不到 grant），所以这里也不把它说成能点。
	if view.Authorization.Authorized && !view.Authorization.Legacy {
		a.CanRevokeAuthorization = true
	} else if view.Authorization.Legacy {
		a.Reason["revoke"] = "迁移口径没有授权事实可撤销；要收紧口径请先「转严格口径」"
	} else {
		a.Reason["revoke"] = nonEmpty(view.Authorization.Reason, "当前没有有效授权可撤销")
	}
	// 回退：历史里有授权记录才有可回退的版本可点（按版本复制的动作本身不继承授权）。
	a.CanRollback = len(view.Grants) > 0
	if !a.CanRollback {
		a.Reason["rollback"] = "还没有任何授权历史版本可回退"
	}
	if view.Authorization.Legacy {
		a.CanTransitionToStrict = true
	} else {
		a.Reason["transition"] = "当前已按严格口径判定（账本里存在授权或撤销事实）"
	}
	if !a.CanRevokeConfirm {
		a.Reason["revokeConfirm"] = "这份契约里没有已确认的对象或整份确认"
	}
	if !a.CanConfirmObjects {
		a.Reason["confirmObjects"] = "这份契约里没有带稳定 ID 的对象可点名确认"
	}
	return a
}

// adHasIdentifiedObjects 判契约里有没有带稳定 ID 的设计对象。
func adHasIdentifiedObjects(c *ADContract) bool {
	for _, o := range adDesignObjects(c) {
		if strings.TrimSpace(o.ID) != "" {
			return true
		}
	}
	return false
}

// adHasConfirmedObjects 判契约里有没有对象级确认过的对象。
func adHasConfirmedObjects(c *ADContract) bool {
	for _, o := range adDesignObjects(c) {
		if o.Meta != nil && o.Meta.DecisionStatus == ADDecisionConfirmed {
			return true
		}
	}
	return false
}

// ADDesignValidation 是校验结论：主线用授权闸的全部诊断，另给各闸的阻断数。
//
// 为什么主线用授权闸：它是「能不能当构建输入」的那道闸，包含确认闸的全部规则
// 加上代码生成的落点判据之外的部分。页面按 severity 与 Blocks 分组，不按 code 写文案。
type ADDesignValidation struct {
	// Issues 是授权闸的全部诊断（阻断与提示都在，稳定排序）。
	Issues []DesignIssue `json:"issues"`
	// AuthorizeBlocking 是其中拦授权闸的那些（页面「阻断在前」用它）。
	AuthorizeBlocking []DesignIssue `json:"authorizeBlocking"`
	// Gates 是 draft / confirm / authorize / codegen 各自的阻断数。
	Gates map[string]int `json:"gates"`
}

// BuildADDesignWorkbenchView 把一版 AD 读成工作台设计视图。
//
// 纯函数：不读时钟、不读账本；grants / revocations / prev 由调用方从视图里取。
// 返回 ok=false 表示这一版没有可展示的结构（页面回 404 并说清是哪一种没有）。
func BuildADDesignWorkbenchView(unit string, v Version, versions []Version,
	grants []ADAuthorization, revocations []ADAuthorizationRevocation, prev *ADContract) (ADDesignWorkbenchView, bool) {
	res := ResolveADStructure(unit, v)
	var c *ADContract
	source := ""
	switch {
	case res.Structure != nil:
		c, source = res.Structure, ADDesignSourceStructure
	case res.Draft != nil:
		c, source = res.Draft, ADDesignSourceDraft
	case res.Preview != nil:
		c, source = res.Preview, ADDesignSourcePreview
	}
	if c == nil {
		return ADDesignWorkbenchView{}, false
	}
	// 正文预填一份对象都抽不到（纯散文的 AD）：没有可展示的结构，不能返一份
	// 全是空数组的视图冒充「这一版设计是空的」。
	if source == ADDesignSourcePreview && adDesignBlocksEmpty(*c) &&
		len(c.Components)+len(c.APIs)+len(c.Events)+len(c.Entities)+len(c.Dependencies) == 0 {
		return ADDesignWorkbenchView{}, false
	}

	auth := ADAuthorizationFor(unit, v, versions, grants, revocations)
	view := ADDesignWorkbenchView{
		Unit: unit, Version: v.V, Source: source,
		Authority: res.Authority, AuthorityText: res.AuthorityText, Reason: res.Reason,
		Confirmed: c.Confirmed, Legacy: EffectiveADSchemaVersion(*c) < ADContractSchemaVersion,
		SchemaVersion: EffectiveADSchemaVersion(*c), Counts: c.Counts(), Coverage: adDesignCoverageWithNested(*c),
		Authorization: auth, Grants: ADAuthorizationHistory(grants, revocations),
		Design: c,
	}
	if view.Grants == nil {
		view.Grants = []ADAuthorizationRecord{}
	}
	view.Strategic = adDesignStrategic(*c)
	view.Concepts = nonNilConcepts(c.Concepts)
	view.ConceptRelations = nonNilRelations(c.ConceptRelations)
	view.PBCGroups = adDesignPBCGroups(*c)
	view.Ungrouped = adDesignUngrouped(*c)
	view.Unowned = adDesignUnowned(*c)
	view.APIs = adDesignAPIGroups(c.APIs)
	view.Events = adDesignEventGroups(c.Events)
	view.Sequences = ADDesignSequences{System: nonNilSystemSeq(c.SystemSequences), PBC: nonNilPBCSeq(c.PBCSequences)}
	view.AT = ADDesignAT{
		Scenarios:      nonNilScenarios(c.AcceptanceScenarios),
		Risks:          ATRiskStatuses(*c),
		TraceRows:      ATTraceRows(*c),
		TraceAvailable: len(c.Requirements) > 0,
	}
	view.Validation = adDesignValidation(unit, c, prev)
	view.Decisions = BuildADDesignDecisions(*c, prev)
	return view, true
}

// BuildADDesignDecisions 组装决策记录分区。
//
// before 是「用来比对的旧设计」：没有时为 nil，Impact 标 available=false 并写原因——
// 空清单会被读成「没有场景要复核」。调用方可以传上一份已确认快照（默认口径），
// 也可以传上一个 AD 版本的结构（工作台读某一版时，那一版之前的设计才是「变化前」）。
func BuildADDesignDecisions(c ADContract, before *ADContract) ADDesignDecisions {
	out := ADDesignDecisions{
		Items:      c.Decisions,
		Coverage:   ADDecisionCoverageOf(c),
		Validation: ValidateADDecisions(c),
	}
	if out.Items == nil {
		out.Items = []ADDecision{}
	}
	if out.Validation == nil {
		out.Validation = []DesignIssue{}
	}
	if before == nil {
		out.Impact = ATDecisionImpact{
			ChangedDecisions: []string{}, AffectedObjects: []string{}, Scenarios: []string{},
			Reason: "没有可比的旧设计快照，判不了决策变化影响了哪些 AT 场景",
		}
		return out
	}
	out.Impact = ATScenariosAffectedByChanges(*before, c)
	return out
}

// adDesignCoverageWithNested 在覆盖报告上把聚合内的子对象算进对应块。
//
// 为什么需要这一层：ADDesignCoverageOf 数的是顶层块，而命令、不变量、状态迁移、
// 领域事件、值对象、领域服务在 v2 里既可作为聚合成员、也可顶层声明。只看顶层会
// 把「写在聚合里的命令」报成「这块没写（判不了）」，页面据此显示一个假的缺口。
// 这里只把聚合里的子对象数加进去，并把 Present 重算一遍；顶层块为空但子对象有内容
// 的块因此变成「写了 N 条」。其余块的判定一个字不动。
func adDesignCoverageWithNested(c ADContract) ADDesignCoverage {
	cov := ADDesignCoverageOf(c)
	nested := map[string]int{}
	for _, a := range c.Aggregates {
		nested["valueObjects"] += len(a.ValueObjects)
		nested["commands"] += len(a.Commands)
		nested["invariants"] += len(a.Invariants)
		nested["stateTransitions"] += len(a.StateMachine)
		nested["domainEvents"] += len(a.DomainEvents)
		nested["domainServices"] += len(a.DomainServices)
	}
	if len(nested) == 0 {
		return cov
	}
	missing := make([]string, 0, len(cov.Blocks))
	for i := range cov.Blocks {
		b := &cov.Blocks[i]
		if add, ok := nested[b.Name]; ok && add > 0 {
			b.Count += add
			b.Present = true
		}
		if !b.Present {
			missing = append(missing, b.Name)
		}
	}
	cov.Missing = missing
	return cov
}

// adDesignValidation 跑四道闸并数出各自的阻断项。
//
// 为什么会跑四遍：同一份诊断在不同的闸上结论不同（阻止授权的待确认问题在确认闸
// 只提示、在授权闸拦），页面要显示「三道闸各自阻断数」就得按闸各取一次。规则没有
// 任何一份是这里写的，全部来自 domain 的统一入口。
func adDesignValidation(unit string, c *ADContract, prev *ADContract) ADDesignValidation {
	gates := map[string]int{}
	all := map[ADGate][]DesignIssue{}
	for _, g := range []ADGate{ADGateDraft, ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
		// 草稿闸不比已确认对象：草稿本来就可以随便改，保护发生在确认这一步。
		p := prev
		if g == ADGateDraft {
			p = nil
		}
		issues := ValidateADDesignForGateAgainst(g, unit, p, *c, nil, false)
		all[g] = issues
		gates[string(g)] = len(GateBlockingIssues(g, issues))
	}
	issues := all[ADGateAuthorize]
	return ADDesignValidation{
		Issues:            issues,
		AuthorizeBlocking: GateBlockingIssues(ADGateAuthorize, issues),
		Gates:             gates,
	}
}

// adDesignStrategic 数出每个 PBC 的聚合/表/接口/事件。
func adDesignStrategic(c ADContract) ADDesignStrategic {
	out := ADDesignStrategic{
		Domains:         nonNilDomains(c.Domains),
		Subdomains:      nonNilSubdomains(c.Subdomains),
		BoundedContexts: nonNilContexts(c.BoundedContexts),
		ContextMappings: nonNilMappings(c.ContextMappings),
		PBCs:            []ADPBCSummary{},
	}
	for _, p := range c.PBCs {
		s := ADPBCSummary{ADPBC: p}
		for _, a := range c.Aggregates {
			if a.PBCID == p.ID {
				s.AggregateCount++
			}
		}
		for _, t := range c.Tables {
			if adTablePBC(c, t) == p.ID {
				s.TableCount++
			}
		}
		for _, a := range c.APIs {
			if a.ProviderPBCID == p.ID {
				s.APICount++
			}
		}
		for _, e := range c.Events {
			if adEventTouchesPBC(e, p.ID) {
				s.EventCount++
			}
		}
		out.PBCs = append(out.PBCs, s)
	}
	return out
}

// adDesignPBCGroups 按 PBC 归组战术层与物理层对象。
//
// 每个 PBC 的四个计数取自战略层同一份结论（adDesignStrategic），两处各数一遍会
// 出现「系统层说 3 个聚合、下钻里只有 2 个」。
func adDesignPBCGroups(c ADContract) []ADPBCGroup {
	out := []ADPBCGroup{}
	strategic := adDesignStrategic(c)
	for _, p := range strategic.PBCs {
		g := ADPBCGroup{
			PBC:            p,
			Components:     []ADComponent{},
			Aggregates:     []ADAggregate{},
			Tables:         []ADTable{},
			DomainServices: []ADDomainService{},
			Commands:       []ADCommand{},
			APIs:           []ADAPI{},
			Events:         []ADEvent{},
			Datastores:     []ADDatastore{},
			Middleware:     []ADMiddleware{},
			Sequences:      []ADPBCSequence{},
		}
		for _, comp := range c.Components {
			if comp.OwnerPBCID == p.ID {
				g.Components = append(g.Components, comp)
			}
		}
		for _, a := range c.Aggregates {
			if a.PBCID != p.ID {
				continue
			}
			g.Aggregates = append(g.Aggregates, a)
			g.DomainServices = append(g.DomainServices, a.DomainServices...)
			g.Commands = append(g.Commands, a.Commands...)
		}
		for _, t := range c.Tables {
			if adTablePBC(c, t) == p.ID {
				g.Tables = append(g.Tables, t)
			}
		}
		for _, a := range c.APIs {
			if a.ProviderPBCID == p.ID {
				g.APIs = append(g.APIs, a)
			}
		}
		for _, e := range c.Events {
			if adEventTouchesPBC(e, p.ID) {
				g.Events = append(g.Events, e)
			}
		}
		for _, d := range c.Datastores {
			if d.OwnerPBCID == p.ID {
				g.Datastores = append(g.Datastores, d)
			}
		}
		for _, m := range c.Middleware {
			if m.OwnerPBCID == p.ID {
				g.Middleware = append(g.Middleware, m)
			}
		}
		for _, s := range c.PBCSequences {
			if s.PBCID == p.ID {
				g.Sequences = append(g.Sequences, s)
			}
		}
		out = append(out, g)
	}
	return out
}

// adTablePBC 判一张表属于哪个 PBC：优先自己写的 pbcId；没写时按它引用的聚合的
// pbcId 归（这是引用解析，不是按名字猜）。两处都没有就返回空（无归属）。
func adTablePBC(c ADContract, t ADTable) string {
	if t.PBCID != "" {
		return t.PBCID
	}
	for _, a := range c.Aggregates {
		if a.ID != "" && a.ID == t.AggregateID {
			return a.PBCID
		}
	}
	return ""
}

// adEventTouchesPBC 判一条事件与本 PBC 有关：它是生产者，或它把本 PBC 列为消费方。
func adEventTouchesPBC(e ADEvent, pbcID string) bool {
	if pbcID == "" {
		return false
	}
	if e.ProducerPBCID == pbcID {
		return true
	}
	for _, c := range e.Consumers {
		if c == pbcID {
			return true
		}
	}
	return false
}

// adDesignUngrouped 取顶层声明的战术对象（它们没有 PBC 字段可依）。
func adDesignUngrouped(c ADContract) ADDesignUngrouped {
	return ADDesignUngrouped{
		ValueObjects:     nonNilValueObjects(c.ValueObjects),
		DomainServices:   nonNilDomainServices(c.DomainServices),
		Commands:         nonNilCommands(c.Commands),
		Invariants:       nonNilInvariants(c.Invariants),
		StateTransitions: nonNilTransitions(c.StateTransitions),
		DomainEvents:     nonNilDomainEvents(c.DomainEvents),
	}
}

// adDesignUnowned 取没有归属 PBC 的资源。
//
// 归属写了一个契约里不存在的 PBC 同样算无主：页面不能把它算到某个 PBC 名下，
// 那会让人以为有主。它算不算阻断由校验的 PBC_RESOURCE_NO_OWNER 说。
func adDesignUnowned(c ADContract) ADDesignUnowned {
	known := map[string]bool{}
	for _, p := range c.PBCs {
		if p.ID != "" {
			known[p.ID] = true
		}
	}
	out := ADDesignUnowned{Datastores: []ADDatastore{}, Middleware: []ADMiddleware{}}
	for _, d := range c.Datastores {
		if d.OwnerPBCID == "" || !known[d.OwnerPBCID] {
			out.Datastores = append(out.Datastores, d)
		}
	}
	for _, m := range c.Middleware {
		if m.OwnerPBCID == "" || !known[m.OwnerPBCID] {
			out.Middleware = append(out.Middleware, m)
		}
	}
	return out
}

// adDesignAPIGroups 按方向分接口。空方向不猜，单独一组。
func adDesignAPIGroups(apis []ADAPI) ADDesignAPIGroups {
	out := ADDesignAPIGroups{NorthSouth: []ADAPI{}, EastWest: []ADAPI{}, Unlabeled: []ADAPI{}}
	for _, a := range apis {
		switch a.Direction {
		case ADAPIDirectionNorthSouth:
			out.NorthSouth = append(out.NorthSouth, a)
		case ADAPIDirectionEastWest:
			out.EastWest = append(out.EastWest, a)
		default:
			// 认不出的方向与空方向一样进「未标方向」：把 "north" 之类写法当成南北向
			// 等于替人补一个判断，而方向决定这条接口能不能跨 PBC 调用。
			out.Unlabeled = append(out.Unlabeled, a)
		}
	}
	return out
}

// adDesignEventGroups 按发布/订阅分事件。空方向与认不出的方向单独一组。
func adDesignEventGroups(events []ADEvent) ADDesignEventGroups {
	out := ADDesignEventGroups{Published: []ADEvent{}, Subscribed: []ADEvent{}, Unlabeled: []ADEvent{}}
	for _, e := range events {
		switch adEventDirectionState(e.Direction) {
		case "pub":
			out.Published = append(out.Published, e)
		case "sub":
			out.Subscribed = append(out.Subscribed, e)
		default:
			out.Unlabeled = append(out.Unlabeled, e)
		}
	}
	return out
}

// adEventDirectionState 判一条事件的方向，认不出时返回空串。
//
// 为什么不直接用 NormalizeEventDirection：那个函数把空方向也收敛成 pub（蓝图摘要
// 用它的口径），而工作台要区分「没写方向」与「写了发布」——把没写的显示成发布，
// 等于替人补了一个决定。词表与 NormalizeEventDirection 保持一致，只是多保留一个
// 「认不出」态。
func adEventDirectionState(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pub", "publish", "发布":
		return "pub"
	case "sub", "subscribe", "订阅":
		return "sub"
	}
	return ""
}

// 下面这组 nonNil* 让 JSON 里空块是 [] 而不是 null：页面把「没登记」与
// 「读过、确实是 0 条」分开说，null 会让 v-for 直接炸掉。

func nonNilDomains(in []ADDomain) []ADDomain {
	if in == nil {
		return []ADDomain{}
	}
	return in
}

func nonNilSubdomains(in []ADSubdomain) []ADSubdomain {
	if in == nil {
		return []ADSubdomain{}
	}
	return in
}

func nonNilContexts(in []ADBoundedContext) []ADBoundedContext {
	if in == nil {
		return []ADBoundedContext{}
	}
	return in
}

func nonNilMappings(in []ADContextMapping) []ADContextMapping {
	if in == nil {
		return []ADContextMapping{}
	}
	return in
}

func nonNilConcepts(in []ADConcept) []ADConcept {
	if in == nil {
		return []ADConcept{}
	}
	return in
}

func nonNilRelations(in []ADConceptRelation) []ADConceptRelation {
	if in == nil {
		return []ADConceptRelation{}
	}
	return in
}

func nonNilValueObjects(in []ADValueObject) []ADValueObject {
	if in == nil {
		return []ADValueObject{}
	}
	return in
}

func nonNilDomainServices(in []ADDomainService) []ADDomainService {
	if in == nil {
		return []ADDomainService{}
	}
	return in
}

func nonNilCommands(in []ADCommand) []ADCommand {
	if in == nil {
		return []ADCommand{}
	}
	return in
}

func nonNilInvariants(in []ADInvariant) []ADInvariant {
	if in == nil {
		return []ADInvariant{}
	}
	return in
}

func nonNilTransitions(in []ADStateTransition) []ADStateTransition {
	if in == nil {
		return []ADStateTransition{}
	}
	return in
}

func nonNilDomainEvents(in []ADDomainEvent) []ADDomainEvent {
	if in == nil {
		return []ADDomainEvent{}
	}
	return in
}

func nonNilSystemSeq(in []ADSystemSequence) []ADSystemSequence {
	if in == nil {
		return []ADSystemSequence{}
	}
	return in
}

func nonNilPBCSeq(in []ADPBCSequence) []ADPBCSequence {
	if in == nil {
		return []ADPBCSequence{}
	}
	return in
}

func nonNilScenarios(in []ADAcceptanceScenario) []ADAcceptanceScenario {
	if in == nil {
		return []ADAcceptanceScenario{}
	}
	return in
}
