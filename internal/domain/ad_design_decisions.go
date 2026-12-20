package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 设计决策记录（ADR）的校验与追溯（Gitee #IL48ZS T10）。
//
// 本文件只做三件事，全部是纯函数（不读时钟、不读账本、不碰网络）：
//  1. 结构层校验：ID、状态、类别、取代关系、affects 必须指向真实对象；
//  2. 四类关键决策的覆盖判定：PBC 边界、聚合一致性边界、同步/异步选择、数据所有权；
//  3. 设计变化 → 受影响的 AT 场景：给「旧快照 / 新快照」，按决策的 affects 与
//     traceLinks 求交，输出需要复核的场景 ID。
//
// 三条口径写死在这里：
//   - 判不了的绝不编。四类判定只回答「有没有记录」，不回答「这个决策对不对」；
//     没有可比对的旧快照时，AT 复核结论是 available=false（判不了），不是空清单。
//   - 结构层的坏引用是阻断（DECISION_AFFECTS_UNKNOWN / DECISION_SUPERSEDED_UNKNOWN /
//     决策 ID 重复），覆盖缺口只是警告：缺决策不等于设计错，但必须显式出现在缺口清单里。
//   - 两类诊断都经 ValidateADDesignForGateAgainst 进入确认 / 授权 / 生成三道闸，
//     但只有 block 级按 adIssueGateBlocks 拦（PR !236 复核缺陷：只接视图不接闸，
//     坏决策能被确认、被授权成构建输入）。分级与理由见
//     docs/ad-design-decisions.md「这些诊断拦哪道闸」。

// 本文件新增的稳定 code。同一判据永远同一个码；页面与测试都按码匹配。
const (
	// CodeDecisionAffectsUnknown 表示决策声明的受影响对象在契约里不存在。
	CodeDecisionAffectsUnknown = "DECISION_AFFECTS_UNKNOWN"
	// CodeDecisionStatusUnknown 表示决策状态不在枚举内。
	CodeDecisionStatusUnknown = "DECISION_STATUS_UNKNOWN"
	// CodeDecisionKindUnknown 表示决策类别不在四类之内。
	CodeDecisionKindUnknown = "DECISION_KIND_UNKNOWN"
	// CodeDecisionSupersededUnknown 表示取代关系指向不存在或自身的决策。
	CodeDecisionSupersededUnknown = "DECISION_SUPERSEDED_UNKNOWN"
	// CodeDecisionIncomplete 表示一条决策缺了「为什么」：没有候选方案或没有取舍理由。
	CodeDecisionIncomplete = "DECISION_INCOMPLETE"
	// 以下四条是四类关键决策的覆盖缺口（warn）：只报「没有决策记录」。
	CodeDecisionPBCBoundaryMissing          = "DECISION_PBC_BOUNDARY_MISSING"
	CodeDecisionAggregateConsistencyMissing = "DECISION_AGGREGATE_CONSISTENCY_MISSING"
	CodeDecisionSyncAsyncMissing            = "DECISION_SYNC_ASYNC_MISSING"
	CodeDecisionDataOwnershipMissing        = "DECISION_DATA_OWNERSHIP_MISSING"
	// CodeDecisionOwnershipConflict 表示同一份数据被两个 PBC 同时拥有（跨 PBC 写库嫌疑）。
	CodeDecisionOwnershipConflict = "DECISION_DATA_OWNERSHIP_CONFLICT"
)

// ADDecisionKindLabel 返回四类决策的中文名（页面与诊断共用一份）。
func ADDecisionKindLabel(kind string) string {
	switch kind {
	case ADDecisionKindPBCBoundary:
		return "PBC 边界"
	case ADDecisionKindAggregateConsistency:
		return "聚合一致性边界"
	case ADDecisionKindSyncAsync:
		return "同步 / 异步选择"
	case ADDecisionKindDataOwnership:
		return "数据所有权"
	}
	return kind
}

// ADDecisionKinds 返回四类决策的固定顺序（覆盖判定的顺序与页面一致）。
func ADDecisionKinds() []string {
	return []string{
		ADDecisionKindPBCBoundary,
		ADDecisionKindAggregateConsistency,
		ADDecisionKindSyncAsync,
		ADDecisionKindDataOwnership,
	}
}

// ValidateADDecisions 校验决策记录本身的结构，返回稳定排序的诊断。
//
// 不判「决策好不好」：那要人读业务语义。这里只判确定性的事——
// 状态/类别认得、取代关系接得上、affects 指向真实对象、accepted 的决策写清了
// 候选方案与取舍理由。没有决策时返回空切片（缺决策由 ADDecisionCoverageOf 报）。
func ValidateADDecisions(c ADContract) []DesignIssue {
	d := newDesignCollector()
	ids := ADIDSet(c)
	decisionIDs := map[string]bool{}
	for _, x := range c.Decisions {
		if id := strings.TrimSpace(x.ID); id != "" {
			decisionIDs[id] = true
		}
	}
	// 决策 ID 也要查重（Gitee #IL48ZS T10 / PR !236 复核）：ValidateADDesignModel 的
	// seenID 只登记它遍历的块，decisions 不在其中，于是两条 ADR-001 在那边一条诊断
	// 都没有。这里按同一口径判「决策之间重号」：后出现的报 ID_DUPLICATE，并指出先出现
	// 的是哪一条。与其它块重号不由这里管——ADR 前缀与各块前缀互斥，跨块的全局查重
	// 仍归 ValidateADDesignModel。
	seenDecisionID := map[string]string{}
	for i, x := range c.Decisions {
		p := fmt.Sprintf("decisions[%d]", i)
		id := strings.TrimSpace(x.ID)
		if id != "" {
			if prev, dup := seenDecisionID[id]; dup {
				d.add(ADSeverityBlock, CodeIDDuplicate, p,
					fmt.Sprintf("ID %s 重复登记（已出现在 %s）", id, prev),
					"决策 ID 与其它对象一样是全局引用键，同一串字符只能指一条决策", id)
			} else {
				seenDecisionID[id] = p
			}
		}
		d.validateID(p, x.ID)
		if strings.TrimSpace(x.Title) == "" {
			// 标题是「这条决策在说什么」的唯一入口；空标题在页面上是一行空白。
			d.add(ADSeverityWarn, CodeDecisionIncomplete, p+".title",
				p+" 没有标题", "给决策写一句能独立读懂的话，例如「验收与计量拆成两个 PBC」", x.ID)
		}
		if status := strings.TrimSpace(x.Status); status != "" && !ADDecisionStatusValid(status) {
			d.add(ADSeverityWarn, CodeDecisionStatusUnknown, p+".status",
				fmt.Sprintf("决策 %s 的状态 %q 不认识", x.ID, status),
				"只认 proposed / accepted / rejected / superseded；还没定就留空", x.ID)
		}
		if kind := strings.TrimSpace(x.Kind); kind != "" && !ADDecisionKindValid(kind) {
			d.add(ADSeverityWarn, CodeDecisionKindUnknown, p+".kind",
				fmt.Sprintf("决策 %s 的类别 %q 不在四类之内", x.ID, kind),
				"只认 pbc_boundary / aggregate_consistency / sync_async / data_ownership；写错等于这条不参与覆盖判定", x.ID)
		}
		for j, ref := range x.Affects {
			ref = strings.TrimSpace(ref)
			if ref == "" || ids[ref] || adDecisionAffectsAPIKeyKnown(c, ref) {
				continue
			}
			d.add(ADSeverityBlock, CodeDecisionAffectsUnknown, fmt.Sprintf("%s.affects[%d]", p, j),
				fmt.Sprintf("决策 %s 声明影响 %q，但契约里没有这个对象", x.ID, ref),
				"affects 只写真实存在的稳定 ID（PBC / 聚合 / 接口 / 事件 / 表）或已登记的接口键（METHOD 路径）；删除对象时要同步改决策", x.ID)
		}
		if sup := strings.TrimSpace(x.SupersededBy); sup != "" {
			if !decisionIDs[sup] || sup == strings.TrimSpace(x.ID) {
				d.add(ADSeverityBlock, CodeDecisionSupersededUnknown, p+".supersededBy",
					fmt.Sprintf("决策 %s 的被取代指向 %q，它不是另一条已登记的决策", x.ID, sup),
					"supersededBy 指向取代它的那条决策 ID；不存在就把该字段留空", x.ID)
			}
		}
		// accepted 却没有候选方案或取舍理由：这不是格式问题，是「决策过程」缺失。
		if strings.TrimSpace(x.Status) == ADDecisionStatusAccepted {
			if len(x.Options) == 0 || strings.TrimSpace(x.Choice) == "" {
				d.add(ADSeverityWarn, CodeDecisionIncomplete, p+".options",
					fmt.Sprintf("决策 %s 已接受，但没有记录候选方案或选中的方案", x.ID),
					"写下至少两个候选与该选哪个；只写结论的决策无法复核", x.ID)
			}
			if strings.TrimSpace(x.Rationale) == "" {
				d.add(ADSeverityWarn, CodeDecisionIncomplete, p+".rationale",
					fmt.Sprintf("决策 %s 已接受，但没有写取舍理由", x.ID),
					"理由要能回指需求或约束（requirementIds / constraints），否则无法判断后来的改动是否推翻它", x.ID)
			}
		}
	}
	sort.SliceStable(d.out, func(i, j int) bool {
		if d.out[i].Code != d.out[j].Code {
			return d.out[i].Code < d.out[j].Code
		}
		return d.out[i].Path < d.out[j].Path
	})
	return d.out
}

// adDecisionAffectsAPIKeyKnown 判决策的 affects 里是否写了一个已登记的接口键（METHOD 路径）。
// 四类覆盖判定允许 sync_async 决策用接口键作为 affected 对象；结构校验必须认同一口径，
// 否则「按契约写接口键」会被判成 DECISION_AFFECTS_UNKNOWN 而永远补不齐。
func adDecisionAffectsAPIKeyKnown(c ADContract, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	for _, a := range c.APIs {
		if adAPIKey(a.Method, a.Path) == ref {
			return true
		}
	}
	for _, s := range c.APISpecs {
		if strings.TrimSpace(s.APIID) == ref {
			return true
		}
	}
	return false
}

// ADDecisionKindStatus 是某一类决策的覆盖情况。
type ADDecisionKindStatus struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Recorded 是覆盖到这一类、且状态不是 rejected 的决策条数。
	Recorded int `json:"recorded"`
	// Missing 是「有对象但没有这一类的决策记录」的对象 ID（稳定排序）。
	Missing []string `json:"missing"`
	// Unjudged 是这一类在结构上没有可判对象时的一句话（判不了的原因）。
	Unjudged string `json:"unjudged,omitempty"`
}

// ADDecisionCoverage 是四类关键决策的覆盖结论。
//
// Available=false 表示这份契约里没有可以按四类判定的对象（例如只有需求没有 PBC），
// 此时 Missing 全空、Issues 全空，页面显示「判不了」而不是「全部覆盖」。
type ADDecisionCoverage struct {
	Available bool                   `json:"available"`
	Kinds     []ADDecisionKindStatus `json:"kinds"`
	Issues    []DesignIssue          `json:"issues"`
	Decisions int                    `json:"decisions"`
}

// ADDecisionCoverageOf 判四类关键决策有没有记录。
//
// 判据逐条写死，全部只查「有没有」：
//
//	PBC 边界：每个 PBC 至少要有一条 kind=pbc_boundary 且 affects 含该 PBC 的决策；
//	聚合一致性：每个聚合要有一条 kind=aggregate_consistency 且 affects 含该聚合
//	  或其表的决策（表跟着聚合走，指向表等于指向聚合）；
//	同步/异步：每条东西向接口（direction=east_west）要有一条 kind=sync_async
//	  且 affects 含该接口的决策；纯同步 API 不适用，但东西向必须说明为什么同步/异步；
//	数据所有权：每个拥有表或数据存储的 PBC 要有一条 kind=data_ownership 且 affects
//	  含该 PBC、它的某张表或某个库的决策。
//
// 另外单独判一条冲突：同名表或同名库被两个不同 PBC 拥有 → 跨 PBC 写库嫌疑。
// 判据不改任何既有结论，也不拦任何闸；它只把缺口列出来。
func ADDecisionCoverageOf(c ADContract) ADDecisionCoverage {
	out := ADDecisionCoverage{
		Kinds: []ADDecisionKindStatus{}, Issues: []DesignIssue{}, Decisions: len(c.Decisions),
	}
	// 决策提供的受影响对象：按 kind 分组；rejected 的决策视为「考虑过但没采纳」，
	// 不算覆盖——它没有说明当前设计为什么要这样。
	affectsByKind := map[string]map[string]bool{}
	for _, k := range ADDecisionKinds() {
		affectsByKind[k] = map[string]bool{}
	}
	for _, d := range c.Decisions {
		kind := strings.TrimSpace(d.Kind)
		if !ADDecisionKindValid(kind) || strings.TrimSpace(d.Status) == ADDecisionRejected {
			continue
		}
		for _, a := range d.Affects {
			affectsByKind[kind][strings.TrimSpace(a)] = true
		}
	}

	judged := 0

	// ---------- PBC 边界 ----------
	pbcMissing := []string{}
	for _, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		judged++
		if !affectsByKind[ADDecisionKindPBCBoundary][id] {
			pbcMissing = append(pbcMissing, id)
			out.Issues = append(out.Issues, DesignIssue{
				Code: CodeDecisionPBCBoundaryMissing, Path: "pbcs[" + pbcIndex(c, id) + "]",
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("PBC %s《%s》没有边界决策记录", id, strings.TrimSpace(p.Name)),
				Hint:     "补一条 kind=pbc_boundary 的决策：负责什么、谁拥有数据、为什么与相邻 PBC 分开", Refs: idRef(id),
			})
		}
	}
	out.Kinds = append(out.Kinds, ADDecisionKindStatus{Kind: ADDecisionKindPBCBoundary,
		Label: ADDecisionKindLabel(ADDecisionKindPBCBoundary), Missing: pbcMissing,
		Recorded: countDecisions(c, ADDecisionKindPBCBoundary)})
	if len(c.PBCs) == 0 {
		out.Kinds[len(out.Kinds)-1].Unjudged = "没有登记 PBC，判不了边界决策"
	}

	// ---------- 聚合一致性边界 ----------
	aggMissing := []string{}
	tableOfAgg := map[string][]string{}
	for _, t := range c.Tables {
		agg := strings.TrimSpace(t.AggregateID)
		if agg != "" {
			tableOfAgg[agg] = append(tableOfAgg[agg], strings.TrimSpace(t.ID))
		}
	}
	for i, a := range c.Aggregates {
		id := strings.TrimSpace(a.ID)
		if id == "" {
			continue
		}
		judged++
		covered := affectsByKind[ADDecisionKindAggregateConsistency][id]
		for _, tbl := range tableOfAgg[id] {
			if tbl != "" && affectsByKind[ADDecisionKindAggregateConsistency][tbl] {
				covered = true
			}
		}
		if !covered {
			aggMissing = append(aggMissing, id)
			out.Issues = append(out.Issues, DesignIssue{
				Code: CodeDecisionAggregateConsistencyMissing, Path: fmt.Sprintf("aggregates[%d]", i),
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("聚合 %s《%s》没有一致性边界决策记录", id, strings.TrimSpace(a.Name)),
				Hint:     "补一条 kind=aggregate_consistency 的决策：哪些不变量必须同一事务内成立、哪些走最终一致", Refs: idRef(id),
			})
		}
	}
	out.Kinds = append(out.Kinds, ADDecisionKindStatus{Kind: ADDecisionKindAggregateConsistency,
		Label: ADDecisionKindLabel(ADDecisionKindAggregateConsistency), Missing: aggMissing,
		Recorded: countDecisions(c, ADDecisionKindAggregateConsistency)})
	if len(c.Aggregates) == 0 {
		out.Kinds[len(out.Kinds)-1].Unjudged = "没有登记聚合，判不了一致性边界决策"
	}

	// ---------- 同步 / 异步选择 ----------
	ewMissing := []string{}
	// 东西向接口的 ID 可以是 apis 的 ID，也可以是 apiSpecs 的 ID（后者是 PBC 间的
	// 归属记录，方向冲突也只在那一层判）。两处都认，写入方不用猜该记哪一个。
	for _, s := range c.APISpecs {
		if strings.TrimSpace(s.Direction) != ADAPIDirectionEastWest {
			continue
		}
		id := strings.TrimSpace(s.ID)
		if id == "" {
			continue
		}
		judged++
		if !affectsByKind[ADDecisionKindSyncAsync][id] && !affectsByKind[ADDecisionKindSyncAsync][strings.TrimSpace(s.APIID)] {
			ewMissing = append(ewMissing, id)
			out.Issues = append(out.Issues, DesignIssue{
				Code: CodeDecisionSyncAsyncMissing, Path: "apiSpecs[" + apiSpecIndex(c, id) + "]",
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("东西向接口 %s 没有同步/异步选择记录", id),
				Hint:     "补一条 kind=sync_async 的决策：为什么同步（下游必须当场答复）或异步（允许最终一致、可重试）", Refs: idRef(id),
			})
		}
	}
	for i, a := range c.APIs {
		if strings.TrimSpace(a.Direction) != ADAPIDirectionEastWest {
			continue
		}
		id := strings.TrimSpace(a.ID)
		if id == "" {
			continue
		}
		judged++
		key := adAPIKey(a.Method, a.Path)
		if affectsByKind[ADDecisionKindSyncAsync][id] || (key != "" && affectsByKind[ADDecisionKindSyncAsync][key]) {
			continue
		}
		// 同一接口在 apiSpecs 里已经报过时不再报第二遍：同一件事只给一个位置。
		if alreadyReported(out.Issues, CodeDecisionSyncAsyncMissing, key) {
			continue
		}
		ewMissing = append(ewMissing, id)
		out.Issues = append(out.Issues, DesignIssue{
			Code: CodeDecisionSyncAsyncMissing, Path: fmt.Sprintf("apis[%d]", i),
			Severity: ADSeverityWarn,
			Text:     fmt.Sprintf("东西向接口 %s（%s）没有同步/异步选择记录", id, key),
			Hint:     "补一条 kind=sync_async 的决策：为什么同步或异步，失败与重试怎么处理", Refs: idRef(id),
		})
	}
	out.Kinds = append(out.Kinds, ADDecisionKindStatus{Kind: ADDecisionKindSyncAsync,
		Label: ADDecisionKindLabel(ADDecisionKindSyncAsync), Missing: ewMissing,
		Recorded: countDecisions(c, ADDecisionKindSyncAsync)})
	if len(c.APIs) == 0 && len(c.APISpecs) == 0 {
		out.Kinds[len(out.Kinds)-1].Unjudged = "没有登记接口，判不了同步/异步选择"
	}

	// ---------- 数据所有权 ----------
	// 每个拥有表或数据存储的 PBC 都要说明数据归谁。
	ownerMissing := []string{}
	owners := map[string][]string{} // pbcID → 证据对象（表 ID、库 ID），顺序稳定
	for _, t := range c.Tables {
		if p := strings.TrimSpace(t.PBCID); p != "" {
			owners[p] = append(owners[p], strings.TrimSpace(t.ID))
		}
	}
	for _, d := range c.Datastores {
		if p := strings.TrimSpace(d.OwnerPBCID); p != "" {
			owners[p] = append(owners[p], strings.TrimSpace(d.ID))
		}
	}
	for _, pbcID := range SortedKeys(owners) {
		judged++
		covered := affectsByKind[ADDecisionKindDataOwnership][pbcID]
		for _, obj := range owners[pbcID] {
			if obj != "" && affectsByKind[ADDecisionKindDataOwnership][obj] {
				covered = true
			}
		}
		if !covered {
			ownerMissing = append(ownerMissing, pbcID)
			out.Issues = append(out.Issues, DesignIssue{
				Code: CodeDecisionDataOwnershipMissing, Path: "pbcs[" + pbcIndex(c, pbcID) + "]",
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("PBC %s 拥有数据但没有数据所有权决策记录", pbcID),
				Hint:     "补一条 kind=data_ownership 的决策：哪张表/哪个库归它、其他 PBC 只能通过接口或事件读写", Refs: idRef(pbcID),
			})
		}
	}
	// 同一个名字的表或库出现在两个 PBC 下：这是确定性的「同一实体被两个 PBC 拥有」。
	seenTable := map[string]string{} // 表名 → pbc
	for i, t := range c.Tables {
		name, pbc := strings.TrimSpace(t.Name), strings.TrimSpace(t.PBCID)
		if name == "" || pbc == "" {
			continue
		}
		if prev, ok := seenTable[name]; ok && prev != pbc {
			out.Issues = append(out.Issues, DesignIssue{
				Code: CodeDecisionOwnershipConflict, Path: fmt.Sprintf("tables[%d]", i),
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("表 %q 同时被 %s 与 %s 拥有（跨 PBC 写库嫌疑）", name, prev, pbc),
				Hint:     "同名表分属两个 PBC 说明数据边界没定；先在数据所有权决策里定一个所有者，另一方只能通过接口/事件读写",
				Refs:     idRef(t.ID),
			})
			continue
		}
		seenTable[name] = pbc
	}
	seenStore := map[string]string{}
	for i, d := range c.Datastores {
		name, pbc := strings.TrimSpace(d.Name), strings.TrimSpace(d.OwnerPBCID)
		if name == "" || pbc == "" {
			continue
		}
		if prev, ok := seenStore[name]; ok && prev != pbc {
			out.Issues = append(out.Issues, DesignIssue{
				Code: CodeDecisionOwnershipConflict, Path: fmt.Sprintf("datastores[%d]", i),
				Severity: ADSeverityWarn,
				Text:     fmt.Sprintf("数据存储 %q 同时被 %s 与 %s 拥有（跨 PBC 写库嫌疑）", name, prev, pbc),
				Hint:     "一个库只能有一个所有者；共享读取要走只读接口或副本，不能两边都写", Refs: idRef(d.ID),
			})
			continue
		}
		seenStore[name] = pbc
	}
	out.Kinds = append(out.Kinds, ADDecisionKindStatus{Kind: ADDecisionKindDataOwnership,
		Label: ADDecisionKindLabel(ADDecisionKindDataOwnership), Missing: ownerMissing,
		Recorded: countDecisions(c, ADDecisionKindDataOwnership)})
	if len(owners) == 0 {
		out.Kinds[len(out.Kinds)-1].Unjudged = "没有登记表或数据存储，判不了数据所有权决策"
	}

	out.Available = judged > 0
	sortDesignIssueList(out.Issues)
	return out
}

// countDecisions 数某一类里「算数」的决策：类别匹配且没有被否决。
func countDecisions(c ADContract, kind string) int {
	n := 0
	for _, d := range c.Decisions {
		if strings.TrimSpace(d.Kind) == kind && strings.TrimSpace(d.Status) != ADDecisionRejected {
			n++
		}
	}
	return n
}

// sortDesignIssueList 按 code / path / text 稳定排序（与 ValidateADDesignModel 同口径）。
func sortDesignIssueList(in []DesignIssue) {
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].Code != in[j].Code {
			return in[i].Code < in[j].Code
		}
		if in[i].Path != in[j].Path {
			return in[i].Path < in[j].Path
		}
		return in[i].Text < in[j].Text
	})
}

func pbcIndex(c ADContract, id string) string {
	for i, p := range c.PBCs {
		if strings.TrimSpace(p.ID) == id {
			return fmt.Sprint(i)
		}
	}
	return "?"
}

func apiSpecIndex(c ADContract, id string) string {
	for i, s := range c.APISpecs {
		if strings.TrimSpace(s.ID) == id {
			return fmt.Sprint(i)
		}
	}
	return "?"
}

// alreadyReported 判同一 code 在某位置上是否已经报过（避免同一条接口被报两遍）。
func alreadyReported(issues []DesignIssue, code, needle string) bool {
	if needle == "" {
		return false
	}
	for _, i := range issues {
		if i.Code != code {
			continue
		}
		for _, r := range i.Refs {
			if strings.TrimSpace(r) == needle {
				return true
			}
		}
		if strings.Contains(i.Text, needle) {
			return true
		}
	}
	return false
}

// ATDecisionImpact 是「设计决策变化 → 需要复核的 AT 场景」的结论。
//
// Available=false 表示没有可比对的旧快照，或新旧快照都没有决策：此时判不了，
// 页面显示原因而不是一张空表（空表会被读成「没有场景要复核」）。
type ATDecisionImpact struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// ChangedDecisions 是新增、修改或被删除的决策 ID（稳定排序）。
	ChangedDecisions []string `json:"changedDecisions"`
	// AffectedObjects 是这些决策声明影响、且在新旧快照里真实存在的对象 ID。
	AffectedObjects []string `json:"affectedObjects"`
	// Scenarios 是需要复核的 AT 场景 ID（按 traceLinks 与需求关联求交）。
	Scenarios []string `json:"scenarios"`
}

// ATScenariosAffectedByChanges 给「旧快照 / 新快照」，列出受决策变化影响的 AT 场景。
//
// 算法（全部确定性，不猜业务语义）：
//  1. 按稳定 ID 对齐两边的 decisions，比较去掉元数据后的内容；新增、删除、
//     内容变化（状态从 proposed 改成 accepted 也算，因为它改变了「设计依据」）都算变化；
//  2. 取变化决策的 affects 作为种子对象；指向不存在对象的 ID 不进种子（悬空引用
//     由 DECISION_AFFECTS_UNKNOWN 报，这里不重复算影响面）；
//  3. 在 traceLinks 上做无向闭包：与种子相连的对象都算受影响；
//  4. 验收场景命中条件：场景 ID 在闭包里，或场景的 requirementIds 与闭包相交。
//
// 它接在哪一步：工作台读设计视图时（BuildADDesignWorkbenchView 已经拿得到上一份
// 已确认快照 prev），结果随视图的 at.decisionImpact 返回；确认与授权接口本身不改语义
// ——P9 只读、只调，不新增拦截。人看到清单后决定是否重跑阶段 E 或补 AT。
func ATScenariosAffectedByChanges(before, after ADContract) ATDecisionImpact {
	out := ATDecisionImpact{ChangedDecisions: []string{}, AffectedObjects: []string{}, Scenarios: []string{}}
	if len(before.Decisions) == 0 && len(after.Decisions) == 0 {
		out.Reason = "新旧两份设计都没有决策记录，判不了哪些 AT 场景需要复核"
		return out
	}
	beforeIdx := map[string]string{} // id → canon
	for _, d := range adDesignObjects(&before) {
		if d.Block == "decisions" && d.ID != "" {
			beforeIdx[d.ID] = d.canon
		}
	}
	afterIdx := map[string]string{}
	for _, d := range adDesignObjects(&after) {
		if d.Block == "decisions" && d.ID != "" {
			afterIdx[d.ID] = d.canon
		}
	}
	changed := map[string]bool{}
	all := map[string]bool{}
	for id := range beforeIdx {
		all[id] = true
	}
	for id := range afterIdx {
		all[id] = true
	}
	for _, id := range SortedKeys(all) {
		bc, bok := beforeIdx[id]
		ac, aok := afterIdx[id]
		if !bok || !aok || bc != ac {
			changed[id] = true
		}
	}
	if len(changed) == 0 {
		out.Available = true
		out.Reason = "决策记录没有变化"
		return out
	}

	ids := ADIDSet(after)
	idsBefore := ADIDSet(before)
	seeds := map[string]bool{}
	for _, d := range after.Decisions {
		if !changed[strings.TrimSpace(d.ID)] {
			continue
		}
		out.ChangedDecisions = append(out.ChangedDecisions, strings.TrimSpace(d.ID))
		for _, a := range d.Affects {
			a = strings.TrimSpace(a)
			if a != "" && ids[a] {
				seeds[a] = true
			}
		}
	}
	// 被删除的决策只在旧快照里：它的 affects 仍指向旧设计，按旧快照核对存在性。
	if len(changed) > 0 {
		for _, d := range before.Decisions {
			id := strings.TrimSpace(d.ID)
			if !changed[id] {
				continue
			}
			if _, still := afterIdx[id]; still {
				continue
			}
			out.ChangedDecisions = append(out.ChangedDecisions, id)
			for _, a := range d.Affects {
				a = strings.TrimSpace(a)
				if a != "" && idsBefore[a] {
					seeds[a] = true
				}
			}
		}
	}
	sort.Strings(out.ChangedDecisions)
	out.ChangedDecisions = dedupeSorted(out.ChangedDecisions)

	// traceLinks 无向闭包。
	adj := map[string][]string{}
	link := func(a, b string) {
		a, b = strings.TrimSpace(a), strings.TrimSpace(b)
		if a == "" || b == "" {
			return
		}
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}
	for _, l := range after.TraceLinks {
		link(l.FromID, l.ToID)
	}
	for _, l := range before.TraceLinks {
		link(l.FromID, l.ToID)
	}
	closure := map[string]bool{}
	queue := SortedKeys(seeds)
	for _, s := range queue {
		closure[s] = true
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if closure[next] {
				continue
			}
			closure[next] = true
			queue = append(queue, next)
		}
	}
	out.AffectedObjects = SortedKeys(seeds)

	scenarioIDs := map[string]bool{}
	for _, s := range after.AcceptanceScenarios {
		scenarioIDs[strings.TrimSpace(s.ID)] = true
	}
	for _, s := range before.AcceptanceScenarios {
		scenarioIDs[strings.TrimSpace(s.ID)] = true
	}
	affected := map[string]bool{}
	for id := range closure {
		if id != "" && scenarioIDs[id] {
			affected[id] = true
		}
	}
	// 场景还可以通过 requirementIds 与闭包相交被命中：需求是 AT 的追溯起点，
	// 只走 traceLinks 会漏掉「场景直接写 requirementIds、没画追溯边」的写法。
	for _, s := range after.AcceptanceScenarios {
		for _, rid := range s.RequirementIDs {
			if closure[strings.TrimSpace(rid)] {
				affected[strings.TrimSpace(s.ID)] = true
			}
		}
	}
	for _, s := range before.AcceptanceScenarios {
		for _, rid := range s.RequirementIDs {
			if closure[strings.TrimSpace(rid)] {
				affected[strings.TrimSpace(s.ID)] = true
			}
		}
	}
	for _, id := range SortedKeys(affected) {
		if id != "" {
			out.Scenarios = append(out.Scenarios, id)
		}
	}
	out.Available = true
	if len(out.Scenarios) == 0 {
		out.Reason = "决策有变化，但没有 AT 场景通过 traceLinks 或 requirementIds 连到受影响对象"
	}
	return out
}

// dedupeSorted 去重一个已排序的字符串切片（保留首次出现）。
func dedupeSorted(in []string) []string {
	out := make([]string, 0, len(in))
	for i, s := range in {
		if i > 0 && s == in[i-1] {
			continue
		}
		out = append(out, s)
	}
	return out
}
