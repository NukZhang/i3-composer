package domain

import (
	"regexp"
	"strings"
)

// 候选 PBC 的契约裁剪（Gitee #IL4IIE）。
//
// 系统级设计快照是一整份 ADContract；把它显式绑定到某个交付单元时，单元里只应
// 落「这个 PBC 的结构草稿」，而不是整份系统设计。本函数只做确定性裁剪：
//   - 选中的 PBC 带自己的服务/聚合/表/接口/事件/数据/中间件/域内时序；
//   - 业务事实（需求/角色/场景/规则/待确认/概念/战略层）原样保留，追溯 ID 与来源
//     元数据一个字段都不改写；
//   - 跨 PBC 引用（接口消费方、时序端点、追溯边、决策 affects、迁移表）若指向被裁掉
//     的对象，则从引用列表里剔除——不让裁剪制造新的悬空引用，也不补造对象。
//
// 纯函数：不改输入，不读时钟/账本；找不到 PBC 时返回 false，调用方不得编一个。
func ScopeADContractToPBC(c ADContract, pbcID string) (ADContract, bool) {
	pbcID = strings.TrimSpace(pbcID)
	if pbcID == "" {
		return ADContract{}, false
	}
	var selected *ADPBC
	for i := range c.PBCs {
		if strings.TrimSpace(c.PBCs[i].ID) == pbcID {
			p := c.PBCs[i]
			selected = &p
			break
		}
	}
	if selected == nil {
		return ADContract{}, false
	}

	// 裁剪前先基于完整多 PBC 宏观契约确定性归属需求到对应 PBC，
	// 供单 PBC 详细 AD 阶段 E 精准按当前 PBC 过滤需求覆盖检查（不拿其他 PBC 需求误卡当前 PBC）。
	c = AssignRequirementPBCs(c)
	out := c
	// 选中的 PBC 保留；跨 PBC 的 dependsOn 目标不在本契约内，避免悬空引用。
	pbc := *selected
	pbc.DependsOnPBCIDs = nil
	out.PBCs = []ADPBC{pbc}

	// 服务组件：只归属本 PBC。
	comps := make([]ADComponent, 0)
	compIDs := map[string]bool{}
	for _, x := range c.Components {
		if strings.TrimSpace(x.OwnerPBCID) == pbcID {
			comps = append(comps, x)
			if x.ID != "" {
				compIDs[strings.TrimSpace(x.ID)] = true
			}
		}
	}
	out.Components = comps

	// 聚合与表：只留本 PBC 的；表还必须挂在本 PBC 保留的聚合上。
	aggs := make([]ADAggregate, 0)
	aggIDs := map[string]bool{}
	for _, x := range c.Aggregates {
		if strings.TrimSpace(x.PBCID) == pbcID {
			aggs = append(aggs, x)
			if x.ID != "" {
				aggIDs[strings.TrimSpace(x.ID)] = true
			}
		}
	}
	out.Aggregates = aggs
	tables := make([]ADTable, 0)
	tableIDs := map[string]bool{}
	for _, x := range c.Tables {
		if strings.TrimSpace(x.PBCID) != pbcID {
			continue
		}
		if a := strings.TrimSpace(x.AggregateID); a != "" && !aggIDs[a] {
			continue
		}
		tables = append(tables, x)
		if x.ID != "" {
			tableIDs[strings.TrimSpace(x.ID)] = true
		}
	}
	out.Tables = tables
	migrations := make([]ADMigration, 0)
	for _, x := range c.Migrations {
		ids := make([]string, 0, len(x.TableIDs))
		for _, id := range x.TableIDs {
			if tableIDs[strings.TrimSpace(id)] {
				ids = append(ids, id)
			}
		}
		if len(x.TableIDs) > 0 && len(ids) == 0 {
			continue
		}
		m := x
		m.TableIDs = ids
		migrations = append(migrations, m)
	}
	out.Migrations = migrations

	// 数据存储与中间件：只归属本 PBC；若归属组件被裁掉则清空组件引用。
	dss := make([]ADDatastore, 0)
	for _, x := range c.Datastores {
		if strings.TrimSpace(x.OwnerPBCID) != pbcID {
			continue
		}
		if x.OwnerComponentID != "" && !compIDs[strings.TrimSpace(x.OwnerComponentID)] {
			x.OwnerComponentID = ""
		}
		dss = append(dss, x)
	}
	out.Datastores = dss
	mws := make([]ADMiddleware, 0)
	for _, x := range c.Middleware {
		if strings.TrimSpace(x.OwnerPBCID) != pbcID {
			continue
		}
		if x.OwnerComponentID != "" && !compIDs[strings.TrimSpace(x.OwnerComponentID)] {
			x.OwnerComponentID = ""
		}
		mws = append(mws, x)
	}
	out.Middleware = mws

	// 部署单元：只留归属本 PBC 的，组件引用裁剪到保留的组件。
	deps := make([]ADDeployment, 0)
	for _, x := range c.Deployments {
		if strings.TrimSpace(x.PBCID) != pbcID {
			continue
		}
		ids := make([]string, 0, len(x.ComponentIDs))
		for _, id := range x.ComponentIDs {
			if compIDs[strings.TrimSpace(id)] {
				ids = append(ids, id)
			}
		}
		x.ComponentIDs = ids
		deps = append(deps, x)
	}
	out.Deployments = deps

	// 可被接口/事件消费方引用的已知主体：业务事实（含外部系统）与选中的 PBC。
	knownRef := map[string]bool{pbcID: true}
	for _, a := range c.Actors {
		if id := strings.TrimSpace(a.ID); id != "" {
			knownRef[id] = true
		}
	}
	keepRefs := func(in []string) []string {
		if len(in) == 0 {
			return nil
		}
		out := make([]string, 0, len(in))
		for _, id := range in {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if knownRef[id] || compIDs[id] || tableIDs[id] || aggIDs[id] {
				out = append(out, id)
			}
		}
		return out
	}

	// 接口：只保留本 PBC 提供的；消费方引用裁剪到本作用域仍存在的对象。
	apis := make([]ADAPI, 0)
	apiKeys := map[string]bool{}
	for _, x := range c.APIs {
		if strings.TrimSpace(x.ProviderPBCID) != pbcID {
			continue
		}
		if x.ProviderComponentID != "" && !compIDs[strings.TrimSpace(x.ProviderComponentID)] {
			x.ProviderComponentID = ""
		}
		x.Consumers = keepRefs(x.Consumers)
		apis = append(apis, x)
		if k := adAPIKey(x.Method, x.Path); k != "" {
			apiKeys[k] = true
		}
	}
	out.APIs = apis
	apiSpecs := make([]ADAPISpec, 0)
	for _, x := range c.APISpecs {
		key := strings.TrimSpace(x.APIID)
		if key == "" || !apiKeys[key] {
			continue
		}
		if strings.TrimSpace(x.OwnerPBCID) != pbcID {
			continue
		}
		if x.OwnerComponentID != "" && !compIDs[strings.TrimSpace(x.OwnerComponentID)] {
			x.OwnerComponentID = ""
		}
		x.ConsumerPBCIDs = keepRefs(x.ConsumerPBCIDs)
		apiSpecs = append(apiSpecs, x)
	}
	out.APISpecs = apiSpecs

	// 事件：只保留本 PBC 发布的事件；订阅事件由提供方单元承载，避免跨 PBC 悬空引用。
	events := make([]ADEvent, 0)
	topics := map[string]bool{}
	for _, x := range c.Events {
		if strings.TrimSpace(x.ProducerPBCID) != pbcID {
			continue
		}
		if x.ProducerComponentID != "" && !compIDs[strings.TrimSpace(x.ProducerComponentID)] {
			x.ProducerComponentID = ""
		}
		x.Consumers = keepRefs(x.Consumers)
		events = append(events, x)
		if t := strings.TrimSpace(x.Topic); t != "" && NormalizeEventDirection(x.Direction) == "pub" {
			topics[t] = true
		}
	}
	out.Events = events
	eventSpecs := make([]ADEventSpec, 0)
	for _, x := range c.EventSpecs {
		t := strings.TrimSpace(x.Topic)
		if t == "" || !topics[t] {
			continue
		}
		if strings.TrimSpace(x.ProducerPBCID) != pbcID {
			continue
		}
		if x.OwnerComponentID != "" && !compIDs[strings.TrimSpace(x.OwnerComponentID)] {
			x.OwnerComponentID = ""
		}
		x.ConsumerPBCIDs = keepRefs(x.ConsumerPBCIDs)
		eventSpecs = append(eventSpecs, x)
	}
	out.EventSpecs = eventSpecs

	// 先构造作用域内 ID 全集，再裁剪时序、追溯边与决策的引用。
	scopedIDs := ADIDSet(out)
	// 旧五块的实体/组件等也计入，避免裁剪把仍被引用的对象丢成悬空。
	for _, x := range out.Entities {
		if id := strings.TrimSpace(x.ID); id != "" {
			scopedIDs[id] = true
		}
	}
	keepMessages := func(msgs []ADSequenceMessage) []ADSequenceMessage {
		if len(msgs) == 0 {
			return nil
		}
		outMsgs := make([]ADSequenceMessage, 0, len(msgs))
		for _, m := range msgs {
			from, to := strings.TrimSpace(m.From), strings.TrimSpace(m.To)
			if from == "" || to == "" || !scopedIDs[from] || !scopedIDs[to] {
				continue
			}
			if ref := strings.TrimSpace(m.Ref); ref != "" && !scopedIDs[ref] && !apiKeys[ref] && !topics[ref] {
				// ref 缺失只影响追溯警告，不删消息；引用对不上时如实留给校验。
			}
			outMsgs = append(outMsgs, m)
		}
		return outMsgs
	}
	sysSeqs := make([]ADSystemSequence, 0)
	for _, x := range c.SystemSequences {
		msgs := keepMessages(x.Messages)
		if len(x.Messages) > 0 && len(msgs) == 0 {
			continue
		}
		x.Messages = msgs
		sysSeqs = append(sysSeqs, x)
	}
	out.SystemSequences = sysSeqs
	pbcSeqs := make([]ADPBCSequence, 0)
	for _, x := range c.PBCSequences {
		if strings.TrimSpace(x.PBCID) != pbcID {
			continue
		}
		msgs := keepMessages(x.Messages)
		if len(x.Messages) > 0 && len(msgs) == 0 {
			continue
		}
		x.Messages = msgs
		pbcSeqs = append(pbcSeqs, x)
	}
	out.PBCSequences = pbcSeqs

	// 追溯边只保留两端都在作用域内的。
	traces := make([]ADTraceLink, 0)
	for _, x := range c.TraceLinks {
		if scopedIDs[strings.TrimSpace(x.FromID)] && scopedIDs[strings.TrimSpace(x.ToID)] {
			traces = append(traces, x)
		}
	}
	out.TraceLinks = traces

	// 决策：保留至少命中一个作用域对象的；affects 裁剪到作用域内（含接口键）。
	decisions := make([]ADDecision, 0)
	for _, x := range c.Decisions {
		affects := make([]string, 0, len(x.Affects))
		for _, ref := range x.Affects {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			if scopedIDs[ref] || apiKeys[ref] {
				affects = append(affects, ref)
			}
		}
		if len(x.Affects) > 0 && len(affects) == 0 {
			continue
		}
		x.Affects = affects
		decisions = append(decisions, x)
	}
	out.Decisions = decisions

	// 待确认问题：保留问题正文，但将指向被裁剪掉对象的 refs 过滤到当前作用域内，
	// 避免单个交付单元在绑定后因跨 PBC 的 openQuestions.refs 产生假 REF_TARGET_MISSING 阻断（#IL53N2）。
	if len(c.OpenQuestions) > 0 {
		oqs := make([]ADOpenQuestion, 0, len(c.OpenQuestions))
		for _, q := range c.OpenQuestions {
			if len(q.Refs) > 0 {
				kept := make([]string, 0, len(q.Refs))
				for _, ref := range q.Refs {
					ref = strings.TrimSpace(ref)
					if ref != "" && (scopedIDs[ref] || apiKeys[ref]) {
						kept = append(kept, ref)
					}
				}
				q.Refs = kept
			}
			oqs = append(oqs, q)
		}
		out.OpenQuestions = oqs
	}

	// 跨 PBC 依赖沉淀为单元级 Dependencies（仅保留 api / event，不产生自依赖）：
	// 当项目里多个候选 PBC 分别绑定成独立交付单元后，各单元的接口/事件 consumers 已经裁剪掉
	// 对端 PBC（避免单单元校验报 REF_TARGET_MISSING），必须把「本 PBC 调用了谁的接口 / 订阅了
	// 谁的事件」落进 Dependencies，整体 AD 聚合与下钻上下文才能继续还原跨 PBC 调用与事件流向。
	depSeen := map[string]bool{}
	derivedDeps := make([]ADDependency, 0)
	addDep := func(target, kind, ref string) {
		target = strings.TrimSpace(target)
		ref = strings.TrimSpace(ref)
		if target == "" || target == pbcID || ref == "" {
			return
		}
		if kind != ADDepAPI && kind != ADDepEvent {
			return
		}
		k := target + "|" + kind + "|" + ref
		if depSeen[k] {
			return
		}
		depSeen[k] = true
		derivedDeps = append(derivedDeps, ADDependency{Unit: target, Kind: kind, Ref: ref})
	}
	hasID := func(list []string, target string) bool {
		for _, id := range list {
			if strings.TrimSpace(id) == target {
				return true
			}
		}
		return false
	}
	for _, d := range c.Dependencies {
		addDep(d.Unit, d.Kind, d.Ref)
	}
	for _, a := range c.APIs {
		prov := strings.TrimSpace(a.ProviderPBCID)
		key := adAPIKey(a.Method, a.Path)
		if prov == "" || prov == pbcID || key == "" || !adMethodRe.MatchString(key) {
			continue
		}
		if hasID(a.Consumers, pbcID) {
			addDep(prov, ADDepAPI, key)
		}
	}
	for _, s := range c.APISpecs {
		prov := strings.TrimSpace(s.OwnerPBCID)
		key := strings.TrimSpace(s.APIID)
		if prov == "" || prov == pbcID || key == "" || !adMethodRe.MatchString(key) {
			continue
		}
		if hasID(s.ConsumerPBCIDs, pbcID) {
			addDep(prov, ADDepAPI, key)
		}
	}
	topicProducer := map[string]string{}
	for _, e := range c.Events {
		t := strings.TrimSpace(e.Topic)
		p := strings.TrimSpace(e.ProducerPBCID)
		if t != "" && p != "" && NormalizeEventDirection(e.Direction) == "pub" && topicProducer[t] == "" {
			topicProducer[t] = p
		}
	}
	for _, s := range c.EventSpecs {
		t := strings.TrimSpace(s.Topic)
		p := strings.TrimSpace(s.ProducerPBCID)
		if t != "" && p != "" && NormalizeEventDirection(s.Direction) == "pub" && topicProducer[t] == "" {
			topicProducer[t] = p
		}
	}
	for _, e := range c.Events {
		t := strings.TrimSpace(e.Topic)
		if t == "" || !adTopicValueValid(t) || !hasID(e.Consumers, pbcID) {
			continue
		}
		prod := strings.TrimSpace(e.ProducerPBCID)
		if prod == "" {
			prod = topicProducer[t]
		}
		if prod != "" && prod != pbcID {
			addDep(prod, ADDepEvent, t)
		}
	}
	for _, s := range c.EventSpecs {
		t := strings.TrimSpace(s.Topic)
		if t == "" || !adTopicValueValid(t) || !hasID(s.ConsumerPBCIDs, pbcID) {
			continue
		}
		prod := strings.TrimSpace(s.ProducerPBCID)
		if prod == "" {
			prod = topicProducer[t]
		}
		if prod != "" && prod != pbcID {
			addDep(prod, ADDepEvent, t)
		}
	}
	if len(derivedDeps) > 0 {
		out.Dependencies = derivedDeps
	} else {
		out.Dependencies = nil
	}

	// 业务事实与其余块（需求/角色/场景/规则/待确认/战略/概念/用例/AT/活动流）原样保留。
	return out, true
}

var pbcIDMentionRe = regexp.MustCompile(`(?i)\bPBC-\d{2,4}\b`)

// AssignRequirementPBCs 基于完整多 PBC 契约确定性推导每条需求的归属 PBCID（已有 PBCID 原样保留）：
//   1. PBC.CapabilityRefs 显式引用；
//   2. 需求来源章节 / 标题 / 正文中唯一点名某个 PBC-xxx；
//   3. 需求来源章节 / 标题与唯一 PBC 名称、主上下文名或所属子域名匹配；
//   4. TraceLinks 中需求唯一追溯到某个 PBC 拥有的对象。
// 命中多个 PBC 或无法唯一归属时保持 PBCID 为空，不猜不编。
func AssignRequirementPBCs(c ADContract) ADContract {
	if len(c.Requirements) == 0 || len(c.PBCs) <= 1 {
		return c
	}
	pbcByID := map[string]ADPBC{}
	pbcOrder := make([]string, 0, len(c.PBCs))
	for _, p := range c.PBCs {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		pbcByID[id] = p
		pbcOrder = append(pbcOrder, id)
	}
	if len(pbcOrder) <= 1 {
		return c
	}

	capOwners := map[string]map[string]bool{}
	for _, p := range c.PBCs {
		pid := strings.TrimSpace(p.ID)
		if pid == "" {
			continue
		}
		for _, ref := range p.CapabilityRefs {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			if capOwners[ref] == nil {
				capOwners[ref] = map[string]bool{}
			}
			capOwners[ref][pid] = true
		}
	}

	ctxName := map[string]string{}
	ctxSub := map[string]string{}
	for _, bc := range c.BoundedContexts {
		if id := strings.TrimSpace(bc.ID); id != "" {
			ctxName[id] = strings.TrimSpace(bc.Name)
			ctxSub[id] = strings.TrimSpace(bc.SubdomainID)
		}
	}
	subName := map[string]string{}
	for _, sd := range c.Subdomains {
		if id := strings.TrimSpace(sd.ID); id != "" {
			subName[id] = strings.TrimSpace(sd.Name)
		}
	}

	// 每个 PBC 的强领域标识词（名称、去掉「域/管理域」的核心词、主上下文名、子域名）。
	pbcTokens := map[string][]string{}
	addToken := func(pid, raw string) {
		t := strings.TrimSpace(raw)
		if len([]rune(t)) < 2 {
			return
		}
		for _, existing := range pbcTokens[pid] {
			if existing == t {
				return
			}
		}
		pbcTokens[pid] = append(pbcTokens[pid], t)
	}
	for _, pid := range pbcOrder {
		p := pbcByID[pid]
		addToken(pid, p.Name)
		trimmed := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(p.Name), "管理域"), "域")
		if len([]rune(trimmed)) >= 2 {
			addToken(pid, trimmed)
		}
		if cn := ctxName[strings.TrimSpace(p.ContextID)]; cn != "" {
			addToken(pid, cn)
			ct := strings.TrimSuffix(strings.TrimSuffix(cn, "上下文"), "域")
			if len([]rune(ct)) >= 2 {
				addToken(pid, ct)
			}
		}
		if sn := subName[ctxSub[strings.TrimSpace(p.ContextID)]]; sn != "" {
			addToken(pid, sn)
		}
	}

	// 对象 ID → 归属 PBC ID（供 TraceLinks 唯一归属判据）。
	objPBC := map[string]string{}
	for _, pid := range pbcOrder {
		objPBC[pid] = pid
	}
	for _, a := range c.Aggregates {
		if id, p := strings.TrimSpace(a.ID), strings.TrimSpace(a.PBCID); id != "" && p != "" {
			objPBC[id] = p
		}
	}
	for _, t := range c.Tables {
		if id, p := strings.TrimSpace(t.ID), strings.TrimSpace(t.PBCID); id != "" && p != "" {
			objPBC[id] = p
		}
	}
	for _, a := range c.APIs {
		if id, p := strings.TrimSpace(a.ID), strings.TrimSpace(a.ProviderPBCID); id != "" && p != "" {
			objPBC[id] = p
		}
	}
	traceOwners := map[string]map[string]bool{}
	for _, tl := range c.TraceLinks {
		ft, tt := strings.TrimSpace(tl.FromType), strings.TrimSpace(tl.ToType)
		fid, tid := strings.TrimSpace(tl.FromID), strings.TrimSpace(tl.ToID)
		if ft == "requirement" && fid != "" {
			if owner := objPBC[tid]; owner != "" {
				if traceOwners[fid] == nil {
					traceOwners[fid] = map[string]bool{}
				}
				traceOwners[fid][owner] = true
			}
		} else if tt == "requirement" && tid != "" {
			if owner := objPBC[fid]; owner != "" {
				if traceOwners[tid] == nil {
					traceOwners[tid] = map[string]bool{}
				}
				traceOwners[tid][owner] = true
			}
		}
	}

	uniqueKey := func(m map[string]bool) string {
		if len(m) != 1 {
			return ""
		}
		for k := range m {
			return k
		}
		return ""
	}

	reqs := make([]ADRequirement, len(c.Requirements))
	copy(reqs, c.Requirements)
	for i, r := range reqs {
		if strings.TrimSpace(r.PBCID) != "" {
			continue
		}
		rid := strings.TrimSpace(r.ID)
		if rid != "" {
			if pid := uniqueKey(capOwners[rid]); pid != "" {
				reqs[i].PBCID = pid
				continue
			}
		}
		sec := ""
		if r.Source != nil {
			sec = strings.TrimSpace(r.Source.Section)
		}
		combined := strings.Join([]string{sec, strings.TrimSpace(r.Title), strings.TrimSpace(r.Text)}, " ")
		// 显式点名 PBC-xxx
		mentioned := map[string]bool{}
		for _, hit := range pbcIDMentionRe.FindAllString(combined, -1) {
			up := strings.ToUpper(strings.TrimSpace(hit))
			if _, ok := pbcByID[up]; ok {
				mentioned[up] = true
			}
		}
		if pid := uniqueKey(mentioned); pid != "" {
			reqs[i].PBCID = pid
			continue
		}
		// 来源章节优先按 PBC 名称/上下文/子域词唯一匹配，其次看标题。
		for _, hay := range []string{sec, strings.TrimSpace(r.Title)} {
			if hay == "" {
				continue
			}
			matched := map[string]bool{}
			for _, pid := range pbcOrder {
				for _, tok := range pbcTokens[pid] {
					if strings.Contains(hay, tok) {
						matched[pid] = true
						break
					}
				}
			}
			if pid := uniqueKey(matched); pid != "" {
				reqs[i].PBCID = pid
				break
			}
		}
		if reqs[i].PBCID != "" {
			continue
		}
		if rid != "" {
			if pid := uniqueKey(traceOwners[rid]); pid != "" {
				reqs[i].PBCID = pid
			}
		}
	}
	c.Requirements = reqs
	return c
}

// PBCDetailRequirementScope 在单 PBC 详细设计（StageScope == pbc_detail 且仅 1 个目标 PBC）下，
// 将契约中的需求划分为「归属当前 PBC（owned）」与「明确归属其他 PBC（otherPBC）」，
// 供 Stage E 校验闸、AT 覆盖校验与 Stage E Prompt 共用同一口径，绝不拿其他 PBC 需求误卡当前 PBC。
func PBCDetailRequirementScope(c ADContract) (active bool, owned map[string]bool, otherPBC map[string]bool) {
	if strings.TrimSpace(c.StageScope) != ADStageScopePBCDetail || len(c.PBCs) != 1 {
		return false, nil, nil
	}
	targetPBC := c.PBCs[0]
	targetID := strings.ToUpper(strings.TrimSpace(targetPBC.ID))
	if targetID == "" {
		return false, nil, nil
	}
	owned = map[string]bool{}
	otherPBC = map[string]bool{}

	capSet := map[string]bool{}
	for _, ref := range targetPBC.CapabilityRefs {
		if ref = strings.TrimSpace(ref); ref != "" {
			capSet[ref] = true
		}
	}

	for _, r := range c.Requirements {
		rid := strings.TrimSpace(r.ID)
		if rid == "" {
			continue
		}
		if reqPBC := strings.ToUpper(strings.TrimSpace(r.PBCID)); reqPBC != "" {
			if reqPBC == targetID {
				owned[rid] = true
			} else {
				otherPBC[rid] = true
			}
			continue
		}
		if capSet[rid] {
			owned[rid] = true
			continue
		}
		sec := ""
		if r.Source != nil {
			sec = strings.TrimSpace(r.Source.Section)
		}
		combined := strings.Join([]string{sec, strings.TrimSpace(r.Title), strings.TrimSpace(r.Text)}, " ")
		hits := pbcIDMentionRe.FindAllString(combined, -1)
		if len(hits) > 0 {
			hasTarget, hasOther := false, false
			for _, h := range hits {
				up := strings.ToUpper(strings.TrimSpace(h))
				if up == targetID {
					hasTarget = true
				} else {
					hasOther = true
				}
			}
			if hasTarget && !hasOther {
				owned[rid] = true
			} else if hasOther && !hasTarget {
				otherPBC[rid] = true
			}
		}
	}
	return true, owned, otherPBC
}

// FilterContractForPBCStageEPrompt 为单 PBC 详细 AD 的阶段 E Prompt 裁剪需求、场景与规则视图，
// 仅呈现归属当前 PBC 的需求（剔除明确归属其他 PBC 的需求），避免模型为其他域需求硬编用例。
func FilterContractForPBCStageEPrompt(c ADContract) ADContract {
	active, owned, otherPBC := PBCDetailRequirementScope(c)
	if !active || (len(owned) == 0 && len(otherPBC) == 0) {
		return c
	}
	keepReq := map[string]bool{}
	keptReqs := make([]ADRequirement, 0, len(c.Requirements))
	for _, r := range c.Requirements {
		rid := strings.TrimSpace(r.ID)
		if rid == "" {
			continue
		}
		if otherPBC[rid] {
			continue
		}
		if len(owned) > 0 && !owned[rid] {
			continue
		}
		keepReq[rid] = true
		keptReqs = append(keptReqs, r)
	}
	if len(keptReqs) == 0 {
		return c
	}
	out := c
	out.Requirements = keptReqs
	if len(c.BusinessRules) > 0 {
		rules := make([]ADBusinessRule, 0, len(c.BusinessRules))
		for _, r := range c.BusinessRules {
			if len(r.RequirementIDs) == 0 {
				rules = append(rules, r)
				continue
			}
			anyKept := false
			for _, rid := range r.RequirementIDs {
				if keepReq[strings.TrimSpace(rid)] {
					anyKept = true
					break
				}
			}
			if anyKept {
				rules = append(rules, r)
			}
		}
		out.BusinessRules = rules
	}
	if len(c.Scenarios) > 0 {
		scns := make([]ADScenario, 0, len(c.Scenarios))
		for _, s := range c.Scenarios {
			if len(s.RequirementIDs) == 0 {
				scns = append(scns, s)
				continue
			}
			anyKept := false
			for _, rid := range s.RequirementIDs {
				if keepReq[strings.TrimSpace(rid)] {
					anyKept = true
					break
				}
			}
			if anyKept {
				scns = append(scns, s)
			}
		}
		out.Scenarios = scns
	}
	return out
}
