package domain

import (
	"encoding/json"
	"sort"
	"strings"
)

// 结构编辑的合并语义（Gitee #IL48ZS 阶段 P8；PR !235 复核后改为字段级合并）。
//
// 编辑只改「被点的那一块」：页面把抽屉里**用户实际改过的字段**回传，其余字段保持
// 原值。合并规则必须只有一份，否则「改一个字段」在不同入口会得到不同结果。
//
// 四条边界（复核缺陷一之后写死在这里）：
//   - 只认契约里已有的块（按 JSON 字段名），不认识的块名报错而不是静默丢掉——
//     静默丢掉会让人以为改动保存成功了；
//   - 块内按稳定 ID 对齐，**字段级合并**：patch 里出现的字段覆盖，没出现的字段保留
//     原值。数组 / 对象字段按「显式给出即整体替换」，JSON null 表示清空该字段。
//     整条替换会让「只改名字」把 decisionStatus、职责、归属全抹掉——那正是让
//     「已确认对象不被改动」失效的原因；
//   - 确认盖章字段（decisionStatus / confirmedBy / confirmedAt / version）不接受 patch
//     改写：patch 里出现就忽略并回一条 warn 诊断（AD_PATCH_STAMP_IGNORED）。撤销确认
//     只有 revoke-confirm 一个入口，它强制写 who/when/reason；
//   - 删除是显式动作：整块给 [] 表示这一块清空，字段给 null 表示清该字段。不提供
//     「按缺省删除」——把漏写的字段当成删除，一次半截回传就能抹掉设计。

// CodePatchBlockUnknown 表示编辑请求里出现了契约没有的块名。
//
// 为什么它是 block 而不是提示：写错块名等于什么都没改，却被当成成功保存，
// 人会据此认为设计已经改过。宁可当场拒绝。
const CodePatchBlockUnknown = "AD_PATCH_BLOCK_UNKNOWN"

// CodePatchShapeInvalid 表示补丁块的形状对不上契约（例如对象块给了字符串数组）。
//
// 为什么单独一条而不是复用块名错误：块名对、形状错是另一种「改了但没生效」。
// 不判出来的话，反序列化失败会被静默跳过，接口回 201 说保存成功。
const CodePatchShapeInvalid = "AD_PATCH_SHAPE_INVALID"

// CodePatchStampIgnored 表示 patch 试图改确认盖章字段，已被忽略。
//
// 为什么是 warn 而不是 block：页面把对象原样回传时本来就会带上 decisionStatus
// （那是服务端下发的值），为此拒绝整次编辑会让「编一个字段」永远存不下去。忽略而
// 不是接受，是因为确认状态只能由 confirm-objects / revoke-confirm 两条显式动作改变。
const CodePatchStampIgnored = "AD_PATCH_STAMP_IGNORED"

// adPatchStampKeys 是 patch 不许改写的字段：它们记录「谁在什么时候确认了哪个版本」，
// 不是设计内容。改它们等于绕过确认/撤销确认两条显式动作。
//
// 不收 provenance / confidence / source：它们是设计陈述的来源与把握程度，人本来就可以改。
var adPatchStampKeys = map[string]bool{
	"decisionStatus": true,
	"confirmedBy":    true,
	"confirmedAt":    true,
	"version":        true,
}

// adPatchDeleteField 是条目级删除标记（Gitee #IL4HNO）。
//
// 为什么用条目内标记而不是「没出现就删」：合并语义是字段级增量，缺省表示不动；
// 删除必须是显式动作，且整条 patch 仍然按块名与稳定 ID 对齐。写法：
//
//	{"components":[{"id":"CMP-001","$delete":true}]}
//
// 嵌套对象数组（聚合实体、表列、序列消息等）同样适用。
const adPatchDeleteField = "$delete"

// adIDPrefixByField 是块/嵌套字段名到稳定 ID 前缀的映射（Gitee #IL4HNO）。
//
// 新增对象没带 ID 时由这里补一个稳定 ID（前缀 + 下一个未占用序号），
// 保证「新增后能立刻被引用、删除/编辑不重新编号」。空串表示该字段不使用稳定 ID。
var adIDPrefixByField = map[string]string{
	"requirements": ADPrefixRequirement, "actors": ADPrefixActor, "scenarios": ADPrefixScenario,
	"businessRules": ADPrefixBusinessRule, "openQuestions": ADPrefixOpenQuestion,
	"domains": ADPrefixDomain, "subdomains": ADPrefixSubdomain,
	"boundedContexts": ADPrefixBoundedContext, "contextMappings": ADPrefixContextMapping,
	"pbcs": ADPrefixPBC, "concepts": ADPrefixConcept, "conceptRelations": ADPrefixConceptRelation,
	"aggregates": ADPrefixAggregate, "valueObjects": ADPrefixValueObject,
	"domainServices": ADPrefixDomainService, "commands": ADPrefixCommand,
	"invariants": ADPrefixInvariant, "stateTransitions": ADPrefixStateTransition,
	"domainEvents": ADPrefixDomainEvent, "datastores": ADPrefixDatastore,
	"middleware": ADPrefixMiddleware, "deployments": ADPrefixDeployment,
	"components": ADPrefixComponent, "apis": ADPrefixAPI, "events": ADPrefixEvent,
	"apiSpecs": ADPrefixAPISpec, "eventSpecs": ADPrefixEventSpec,
	"tables": ADPrefixTable, "indexes": ADPrefixIndex, "constraints": ADPrefixConstraint,
	"migrations": ADPrefixMigration, "systemSequences": ADPrefixSystemSequence,
	"pbcSequences": ADPrefixPBCSequence, "useCases": ADPrefixUseCase,
	"activityFlows": ADPrefixActivityFlow, "acceptanceScenarios": ADPrefixAcceptanceScenario,
	"decisions": ADPrefixDecision, "entities": ADPrefixEntity,
	// 嵌套对象数组
	"stateMachine": ADPrefixStateTransition, "columns": ADPrefixColumn,
	"messages": ADPrefixSeqMessage,
}

// adMergeableBlocks 是允许通过 patch 覆盖的顶层块（JSON 字段名）。
//
// 只收 v2 的设计模型各块与旧五块；版本元数据（confirmed / confirmedBy / schemaVersion
// 等）不在表里：它们由服务端按动作决定，请求体说了不算。
var adMergeableBlocks = map[string]bool{
	"components": true, "apis": true, "events": true, "entities": true, "dependencies": true,
	"requirements": true, "actors": true, "scenarios": true, "businessRules": true, "openQuestions": true,
	"domains": true, "subdomains": true, "boundedContexts": true, "contextMappings": true,
	"pbcs": true, "concepts": true, "conceptRelations": true,
	"aggregates": true, "valueObjects": true, "domainServices": true, "commands": true,
	"invariants": true, "stateTransitions": true, "domainEvents": true,
	"datastores": true, "middleware": true, "deployments": true,
	"apiSpecs": true, "eventSpecs": true,
	"tables": true, "indexes": true, "constraints": true, "migrations": true,
	"systemSequences": true, "pbcSequences": true,
	"useCases": true, "activityFlows": true, "acceptanceScenarios": true,
	"traceLinks": true, "atWaivers": true,
	// decisions 是 T10 的设计决策记录：编辑入口要能改它，否则「补一条决策」只能靠
	// 直接改账本。它与别的块一样按稳定 ID 字段级合并。
	"decisions": true,
}

// MergeADStructure 把一份 patch（原始 JSON）合进 base，返回新契约与诊断。
//
// patch 的块可以「整块给」也可以「只给被改的那几条」：块内按稳定 ID 对齐，带 ID
// 且 base 里有的做字段级合并，带 ID 但 base 里没有的追加，不带 ID 的追加。patch
// 没出现的块原样保留。出现不认识的块名或块形状对不上时返回阻断诊断且不做任何
// 合并（整体拒绝）——半截生效比整次拒绝更难排查。
//
// 返回的契约是深拷贝：调用方不会被就地改到入参。
func MergeADStructure(base ADContract, patch json.RawMessage) (ADContract, []DesignIssue) {
	out := adCloneContract(base)
	if len(patch) == 0 || string(patch) == "null" {
		return out, []DesignIssue{{
			Code: CodePatchBlockUnknown, Path: "structure", Severity: ADSeverityBlock,
			Text: "编辑请求没有给出 structure",
			Hint: "给出要改的块（可以只给被改的那一条），或改用抽取 / 确认动作",
		}}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(patch, &top); err != nil {
		return out, []DesignIssue{{
			Code: CodePatchBlockUnknown, Path: "structure", Severity: ADSeverityBlock,
			Text: "structure 不是合法的 JSON 对象：" + err.Error(),
			Hint: "structure 是契约的块名到块的映射（例如 {\"pbcs\": [...]}）",
		}}
	}
	issues := []DesignIssue{}
	for _, k := range SortedKeys(top) {
		if adMergeableBlocks[k] {
			continue
		}
		issues = append(issues, DesignIssue{
			Code: CodePatchBlockUnknown, Path: "structure." + k, Severity: ADSeverityBlock,
			Text: "不认识的块名 " + k + "：只能改契约里已有的块",
			Hint: "块名取契约 JSON 的字段名（例如 pbcs / aggregates / apis）；写错等于没改",
		})
	}
	if len(issues) > 0 {
		return adCloneContract(base), issues
	}
	for _, k := range SortedKeys(top) {
		adMergeBlock(&out, k, top[k], &issues)
	}
	if len(BlockingDesignIssues(issues)) > 0 {
		// 有块没合成就整次拒绝：不能返回「一半是新的、一半是旧的」的契约。
		return adCloneContract(base), issues
	}
	return out, issues
}

// adMergeBlock 把一块 patch 合进 out。
//
// 做法是「契约编码成 JSON → 按 ID 对齐 → 字段级合并 → 反序列化回契约」。为什么用
// JSON 中转：块类型有 30 多种，逐块写一遍 switch 会在新增一块时漏掉，而漏掉的那
// 一块恰好是「编辑器改了但没保存」。
func adMergeBlock(out *ADContract, block string, patch json.RawMessage, issues *[]DesignIssue) {
	if len(patch) == 0 || string(patch) == "null" {
		return // 块级 null 表示这一块不改
	}
	holder := map[string]json.RawMessage{}
	cur, err := json.Marshal(out)
	if err != nil {
		adPatchShapeIssue(issues, block, "现有结构无法编码："+err.Error())
		return
	}
	if err := json.Unmarshal(cur, &holder); err != nil {
		adPatchShapeIssue(issues, block, "现有结构无法解码："+err.Error())
		return
	}
	merged, ok := adMergeSliceJSON(block, holder[block], patch, issues)
	if !ok {
		return // adMergeSliceJSON 已经记了阻断诊断
	}
	holder[block] = merged
	mergedOut, err := json.Marshal(holder)
	if err != nil {
		adPatchShapeIssue(issues, block, "合并结果无法编码："+err.Error())
		return
	}
	var next ADContract
	if err := json.Unmarshal(mergedOut, &next); err != nil {
		// 形状对不上（例如对象块给了字符串数组）：说清是哪一块，不静默保存成功。
		adPatchShapeIssue(issues, block, "合并结果对不上契约结构："+err.Error())
		return
	}
	*out = next
}

// adPatchShapeIssue 记一条「块形状对不上」的阻断诊断。
func adPatchShapeIssue(issues *[]DesignIssue, block, detail string) {
	*issues = append(*issues, DesignIssue{
		Code: CodePatchShapeInvalid, Path: "structure." + block, Severity: ADSeverityBlock,
		Text: block + " 的补丁形状对不上契约：" + detail,
		Hint: "块是对象数组，每条对象带稳定 id（例如 {\"pbcs\":[{\"id\":\"PBC-001\",\"name\":\"…\"}]}）",
	})
}

// adMergeSliceJSON 合并两块同类型切片的 JSON：空数组表示显式清空这一块。
func adMergeSliceJSON(block string, base, patch json.RawMessage, issues *[]DesignIssue) (json.RawMessage, bool) {
	var baseRaw []json.RawMessage
	if len(base) > 0 && string(base) != "null" {
		if err := json.Unmarshal(base, &baseRaw); err != nil {
			adPatchShapeIssue(issues, block, "现有块不是数组："+err.Error())
			return nil, false
		}
	}
	var patchRaw []json.RawMessage
	if err := json.Unmarshal(patch, &patchRaw); err != nil {
		adPatchShapeIssue(issues, block, "补丁块不是数组："+err.Error())
		return nil, false
	}
	if patchRaw == nil {
		return nil, false // null：不改
	}
	if len(patchRaw) == 0 {
		return json.RawMessage("[]"), true // 显式清空
	}
	deletes := map[string]bool{}
	for _, raw := range patchRaw {
		if id, del := adDeleteTarget(raw); del && id != "" {
			deletes[id] = true
		}
	}
	out := make([]json.RawMessage, 0, len(baseRaw)+len(patchRaw))
	index := map[string]int{}
	used := map[string]bool{}
	for _, raw := range baseRaw {
		if id := adRawID(raw); id != "" {
			if deletes[id] {
				// 显式删除：从结果里移除该条；ID 仍记入已占用，避免新对象复用被删 ID。
				used[id] = true
				continue
			}
			index[id] = len(out)
			used[id] = true
		}
		out = append(out, raw)
	}
	prefix := adIDPrefixByField[block]
	for i, raw := range patchRaw {
		path := "structure." + block + "[" + itoa(i) + "]"
		if _, del := adDeleteTarget(raw); del {
			continue
		}
		id := adRawID(raw)
		if id != "" {
			if j, ok := index[id]; ok {
				// 已有对象：字段级合并。patch 没写的字段保留 base 的原值。
				merged, ok := adMergeObjectJSON(path, out[j], raw, issues)
				if ok {
					out[j] = merged
					continue
				}
			}
			used[id] = true
			index[id] = len(out)
		} else if prefix != "" {
			// 新增对象没带 ID：补一个稳定 ID，后续引用与再次编辑都有键可依。
			raw = adAssignRawID(raw, adNextArrayID(prefix, used))
			id = adRawID(raw)
			if id != "" {
				used[id] = true
				index[id] = len(out)
			}
		}
		// 新对象：同样不接受盖章字段，其余原样追加。
		cleaned, _ := adStripStampKeys(path, raw, issues)
		out = append(out, cleaned)
	}
	merged, err := json.Marshal(out)
	if err != nil {
		adPatchShapeIssue(issues, block, "合并结果无法编码："+err.Error())
		return nil, false
	}
	return merged, true
}

// adMergeObjectJSON 把一个 patch 对象按字段合进 base 对象。
//
// 语义：patch 里出现的字段覆盖；没出现的字段保留 base 原值；JSON null 表示清空该
// 字段。复合字段（对象数组）不走整体替换：按**每一条子对象**分别判定（带 ID 命中就
// 递归合并、没命中或没 ID 就剥盖章后追加），只有 patch 值根本不是对象数组时才退回
// 整体替换并剥盖章键。盖章字段从不采信 patch；命中已有子对象时因为字段级合并自然
// 保留原盖章。
func adMergeObjectJSON(path string, base, patch json.RawMessage, issues *[]DesignIssue) (json.RawMessage, bool) {
	var b map[string]json.RawMessage
	if err := json.Unmarshal(base, &b); err != nil {
		return nil, false
	}
	var p map[string]json.RawMessage
	if err := json.Unmarshal(patch, &p); err != nil {
		return nil, false
	}
	for _, k := range SortedKeys(p) {
		if adPatchStampKeys[k] {
			adPatchStampIssue(issues, path, k)
			continue
		}
		if adRawIsNull(p[k]) {
			delete(b, k) // 显式清空
			continue
		}
		// 复合字段按子对象逐条合并：聚合的 entities / commands、表的 columns 都是
		// 带 ID 的对象数组，整体替换会把「没回传的字段」清掉，已确认对象于是从
		// 「被改动」变成「被撤销确认」，保护判定就放行了。
		if prev, has := b[k]; has {
			if merged, ok := adMergeNestedObjects(path+"."+k, prev, p[k], issues); ok {
				b[k] = merged
				continue
			}
		}
		// patch 值不是对象数组（字符串数组、对象、标量）：整体替换，但仍然剥掉
		// 盖章键——值是对象时里面可能内嵌 ADMeta，不能从这条路改确认状态。
		cleaned, ok := adStripStampKeys(path+"."+k, p[k], issues)
		if !ok {
			return nil, false
		}
		b[k] = cleaned
	}
	merged, err := json.Marshal(b)
	if err != nil {
		return nil, false
	}
	return merged, true
}

// adMergeNestedObjects 把一个复合字段的 patch 值按子对象稳定 ID 合进 base 的同名字段。
//
// 语义与顶层块一致，但判定是**逐条**做的：
//   - patch 子对象带非空 id、base 里有同 ID → 递归字段级合并（没写的字段保留）；
//   - patch 子对象带非空 id、base 里没有 → 剥掉盖章键后追加；
//   - patch 子对象没有 id → 剥掉盖章键后追加。
//
// 第三条不能受「同一数组里有没有别的条没 ID」影响：抽屉允许「改一条、加一条还没填 ID
// 的」，只要整条数组里混进一条无 ID 的子对象就退回整体替换，已确认的那条就会被清掉
// 盖章、当成「已撤销确认」放行。base 一侧没有 ID 的老子对象原样留在原位，也不影响
// 其它条的对齐。
//
// 只有「patch 值不是对象数组」时才返回 ok=false 让调用方整体替换。
func adMergeNestedObjects(path string, base, patch json.RawMessage, issues *[]DesignIssue) (json.RawMessage, bool) {
	var baseRaw, patchRaw []json.RawMessage
	if json.Unmarshal(base, &baseRaw) != nil || json.Unmarshal(patch, &patchRaw) != nil {
		return nil, false
	}
	if patchRaw == nil {
		return nil, false // null：不改
	}
	if len(patchRaw) == 0 {
		return json.RawMessage("[]"), true // 显式清空
	}
	if !adObjectArray(patchRaw) {
		return nil, false // 不是对象数组：整体替换
	}
	deletes := map[string]bool{}
	for _, raw := range patchRaw {
		if id, del := adDeleteTarget(raw); del && id != "" {
			deletes[id] = true
		}
	}
	out := make([]json.RawMessage, 0, len(baseRaw)+len(patchRaw))
	index := map[string]int{}
	used := map[string]bool{}
	for _, raw := range baseRaw {
		if id := adRawID(raw); id != "" {
			if deletes[id] {
				used[id] = true
				continue
			}
			index[id] = len(out)
			used[id] = true
		}
		out = append(out, raw)
	}
	prefix := adIDPrefixByField[adLastPathField(path)]
	for i, raw := range patchRaw {
		itemPath := path + "[" + itoa(i) + "]"
		if _, del := adDeleteTarget(raw); del {
			continue
		}
		if id := adRawID(raw); id != "" {
			if j, ok := index[id]; ok {
				merged, ok := adMergeObjectJSON(itemPath, out[j], raw, issues)
				if !ok {
					return nil, false
				}
				out[j] = merged
				continue
			}
			used[id] = true
			index[id] = len(out)
		} else if prefix != "" {
			raw = adAssignRawID(raw, adNextArrayID(prefix, used))
			if id := adRawID(raw); id != "" {
				used[id] = true
				index[id] = len(out)
			}
		}
		// 新子对象（带新 ID 或还没填 ID）：统一剥掉盖章键，不能凭空自称已确认。
		cleaned, _ := adStripStampKeys(itemPath, raw, issues)
		out = append(out, cleaned)
	}
	merged, err := json.Marshal(out)
	if err != nil {
		return nil, false
	}
	return merged, true
}

// adObjectArray 判一组 JSON 值是不是「每条都是对象」。
//
// 只判形状，不再要求每条都带 id：是否逐条合并由 adMergeNestedObjects 逐条决定。
func adObjectArray(raws []json.RawMessage) bool {
	for _, raw := range raws {
		var o map[string]json.RawMessage
		if json.Unmarshal(raw, &o) != nil {
			return false
		}
	}
	return true
}

// adStripStampKeys 从 patch 对象里去掉盖章字段（递归到子对象与数组）。
//
// 为什么要递归：聚合下的命令、表下的列同样内嵌 ADMeta，patch 整块给 entities /
// commands 时它们各自带着 decisionStatus。只拦顶层等于留一条从子对象改确认状态的路。
func adStripStampKeys(path string, raw json.RawMessage, issues *[]DesignIssue) (json.RawMessage, bool) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw, false
	}
	cleaned, changed := adStripStampValue(path, v, issues)
	if !changed {
		return raw, true
	}
	out, err := json.Marshal(cleaned)
	if err != nil {
		return raw, false
	}
	return out, true
}

// adStripStampValue 递归去掉盖章键；changed 表示真的去掉过。
func adStripStampValue(path string, v any, issues *[]DesignIssue) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		changed := false
		for k := range x {
			if adPatchStampKeys[k] {
				delete(x, k)
				changed = true
				adPatchStampIssue(issues, path, k)
				continue
			}
			if sub, ok := adStripStampValue(path+"."+k, x[k], issues); ok {
				x[k] = sub
				changed = true
			}
		}
		return x, changed
	case []any:
		changed := false
		for i, item := range x {
			if sub, ok := adStripStampValue(path+"["+itoa(i)+"]", item, issues); ok {
				x[i] = sub
				changed = true
			}
		}
		return x, changed
	}
	return v, false
}

// adPatchStampIssue 记一条「盖章字段被忽略」的 warn。
func adPatchStampIssue(issues *[]DesignIssue, path, key string) {
	*issues = append(*issues, DesignIssue{
		Code: CodePatchStampIgnored, Path: path + "." + key, Severity: ADSeverityWarn,
		Text: "patch 里的 " + key + " 被忽略：确认盖章只能由确认 / 撤销确认动作改变",
		Hint: "要确认对象走 confirm-objects，要撤销确认走 revoke-confirm（必须写原因）",
	})
}

// adRawID 取一个对象 JSON 的稳定 ID（去空白）。
func adRawID(raw json.RawMessage) string {
	var o struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return ""
	}
	return strings.TrimSpace(o.ID)
}

// adRawIsNull 判一个 JSON 值是不是字面量 null。
func adRawIsNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// adDeleteTarget 判一条 patch 对象是不是显式删除标记。
func adDeleteTarget(raw json.RawMessage) (string, bool) {
	var o map[string]json.RawMessage
	if json.Unmarshal(raw, &o) != nil {
		return "", false
	}
	v, ok := o[adPatchDeleteField]
	if !ok {
		return "", false
	}
	var del bool
	if json.Unmarshal(v, &del) != nil || !del {
		return "", false
	}
	return adRawID(raw), true
}

// adNextArrayID 在同块已占用 ID 里挑下一个未占用的稳定 ID。
func adNextArrayID(prefix string, used map[string]bool) string {
	for n := 1; ; n++ {
		id := ADStableID(prefix, n)
		if !used[id] {
			used[id] = true
			return id
		}
	}
}

// adAssignRawID 给一个 JSON 对象补上 id 字段；不是对象或解析失败时原样返回。
func adAssignRawID(raw json.RawMessage, id string) json.RawMessage {
	if id == "" {
		return raw
	}
	var o map[string]json.RawMessage
	if json.Unmarshal(raw, &o) != nil {
		return raw
	}
	o["id"], _ = json.Marshal(id)
	out, err := json.Marshal(o)
	if err != nil {
		return raw
	}
	return out
}

// adLastPathField 取路径最后一段字段名（例如 structure.aggregates[0].entities → entities）。
func adLastPathField(path string) string {
	if i := strings.LastIndex(path, "."); i >= 0 {
		return path[i+1:]
	}
	return path
}

// ADRemovedIDReferences 判一份编辑删掉了仍被引用的对象（Gitee #IL4HNO）。
//
// 删除是显式动作，但删掉的对象如果还被别的对象引用（表指向的聚合、接口指向的
// 组件/PBC、追溯边指向的对象、决策影响对象），落出来的契约就是悬空的。这里只报
// 「这次删除造成的悬空引用」：before 有、after 没有的 ID，且 after 里仍有引用；
// 不把历史上已有的其它诊断混进来。返回阻断诊断，调用方据此拒绝整次编辑。
func ADRemovedIDReferences(before, after ADContract) []DesignIssue {
	beforeIDs := ADIDSet(before)
	afterIDs := ADIDSet(after)
	removed := map[string]bool{}
	for id := range beforeIDs {
		if !afterIDs[id] {
			removed[id] = true
		}
	}
	if len(removed) == 0 {
		return []DesignIssue{}
	}
	out := []DesignIssue{}
	seen := map[string]bool{}
	add := func(is DesignIssue) {
		k := is.Code + "|" + is.Path + "|" + is.Text
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, is)
	}
	for _, is := range ValidateADDesignModel(after) {
		if is.Severity != ADSeverityBlock {
			continue
		}
		hit := false
		for _, ref := range is.Refs {
			if removed[ref] {
				hit = true
				break
			}
		}
		if hit {
			add(is)
		}
	}
	// 决策记录的 affects 不在模型校验里，但删掉被决策影响的对象同样会让引用悬空。
	for i, d := range after.Decisions {
		for j, ref := range d.Affects {
			if removed[strings.TrimSpace(ref)] {
				id := strings.TrimSpace(ref)
				add(DesignIssue{
					Code: CodeRefTargetMissing, Path: "decisions[" + itoa(i) + "].affects[" + itoa(j) + "]",
					Severity: ADSeverityBlock,
					Text:     "决策 " + d.ID + " 影响的 " + id + " 已被删除",
					Hint:     "先调整决策记录的 affects，再删除被引用的对象", Refs: []string{id},
				})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return out[i].Path < out[j].Path
	})
	return out
}
