package bff

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 项目级整体 AD（Gitee #IL4HNO）：系统上下文视图的只读聚合。
//
// 数据来源优先级（写死在这里，页面只读结论）：
//  1. 项目内各交付单元最新一版 AD 里已确认或草稿形态的结构化契约（按单元作用域汇总）；
//  2. 没有任何单元结构化契约时，退到项目最近一次 done 的分阶段设计运行快照，
//     来源标 design_draft（只读草案，不冒充已确认契约）；
//  3. 都没有时返回 available=false 与原因，页面显示「判不了 / 未登记」。
//
// 一条规则都不在这里重写：设计视图、分组、接口方向、事件归属、校验与覆盖缺口全部
// 复用 internal/domain 的既有结论；本层只负责选来源、跨单元拼装与项目内单元匹配。

// adProjectOverview 是 GET /api/projects/{id}/ad-overview。
func (s *Server) adProjectOverview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	proj := strings.TrimSpace(r.PathValue("id"))
	if proj == "" {
		return fmt.Errorf("%w：缺少项目 ID", errBadRequest)
	}
	ok, err := s.projectExists(r.Context(), proj)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	out, units, err := s.buildADProjectOverview(r, proj)
	if err != nil {
		return err
	}

	// 当前 BRD 版本与摘要：用来提示「运行固定的 BRD 已变更」，不预判任何根因。
	brd, err := s.loadBRD(r.Context(), proj)
	if err != nil {
		return err
	}
	curVersion, curDigest := "", ""
	curConfirmed := false
	confirmedVersion := ""
	if brd != nil {
		if latest := brd.Latest(); latest != nil {
			curVersion = latest.V
			curDigest = domain.ADBRDDigest(latest.Text)
			curConfirmed = latest.St == domain.StAccepted
		}
		if conf := brd.Confirmed(); conf != nil {
			confirmedVersion = conf.V
		}
	}

	// 设计运行状态与候选 PBC：与 overview.available 分开给出，未开始/失败时也能解释。
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	bindings := store.ProjectADDesignBindings(facts, proj)
	designRun, runList := adDesignRunSummaries(runs, proj, curVersion, curDigest)

	activeUnits := map[string]store.Unit{}
	for _, u := range units {
		if strings.TrimSpace(u.Proj) == proj && strings.TrimSpace(u.Kind) != "agent" {
			activeUnits[u.ID] = u
		}
	}

	// 候选 PBC：只要最近一次 done 且未作废的设计快照里仍有未绑定的候选 PBC，
	// 就继续列出快照中的候选（已绑定的标「已绑定」，未绑定的保持可预览/可显式绑定）；
	// 全部候选 PBC 均已完成绑定后返回空列表，避免总览残留只读草案卡片（#IL53N2）。
	candidates := []adOverviewCandidate{}
	if doneRun := adFindDoneSnapshotRun(runs, ""); doneRun != nil {
		runID := strings.TrimSpace(doneRun.Run.RunID)
		design := domain.NormalizeADContract(*doneRun.Design)
		writableBind := c.can(ActPbc) && c.can(ActAcceptProto)
		built := make([]adOverviewCandidate, 0, len(design.PBCs))
		hasUnbound := false
		for _, p := range design.PBCs {
			pbcID := strings.TrimSpace(p.ID)
			if pbcID == "" {
				continue
			}
			var card *domain.ADOverviewPBC
			for i := range out.PBCs {
				if strings.TrimSpace(out.PBCs[i].ID) == pbcID {
					card = &out.PBCs[i]
					if out.PBCs[i].Source != domain.ADProjectSourceDesignDraft {
						break
					}
				}
			}
			key := pbcID
			if card != nil && card.Key != "" {
				key = card.Key
			}
			cand := adOverviewCandidate{
				Key: key, PBCID: pbcID, PBCName: p.Name, RunID: runID,
				Source: domain.ADProjectSourceDesignDraft, ReadOnly: true, CanPreview: true,
			}
			b, boundOK := bindings[store.ADDesignBindingKey(runID, pbcID)]
			boundUnit, boundActive := activeUnits[strings.TrimSpace(b.UnitID)]
			if boundOK && boundActive {
				cand.Bound = true
				cand.UnitID = boundUnit.ID
				cand.UnitName = nonEmptyOr(boundUnit.Name, b.UnitName)
				if card != nil && card.Unit == "" {
					card.Unit, card.UnitName = cand.UnitID, cand.UnitName
				}
				cand.BindBlocked = fmt.Sprintf("已绑定到交付单元「%s」", nonEmptyOr(cand.UnitName, cand.UnitID))
			} else {
				hasUnbound = true
				// 对已有同名/同 ID 的交付单元：只关联，不覆盖已有 AD。
				for _, u := range units {
					if strings.TrimSpace(u.Proj) != proj || strings.TrimSpace(u.Kind) == "agent" {
						continue
					}
					if pbcID == u.ID || strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(u.Name)) {
						if card != nil && card.Unit == "" {
							card.Unit = u.ID
							card.UnitName = u.Name
						}
						cand.UnitID, cand.UnitName = u.ID, u.Name
						if v, verr := s.load(r, u.ID); verr == nil {
							if ver, has := adLatestVersion(v); has {
								cand.BindBlocked = fmt.Sprintf("交付单元「%s」已有 AD 版本 %s，不覆盖已有单元", u.Name, ver.V)
							}
						}
						break
					}
				}
				switch {
				case cand.BindBlocked != "":
				case !writableBind:
					cand.BindBlocked = "当前会话没有创建/关联单元与写入 AD 的权限"
				default:
					cand.CanBind = true
				}
			}
			built = append(built, cand)
		}
		if hasUnbound {
			candidates = built
		}
	}

	// 运行入口可用性：权限、模型网关与架构师启停都按服务端状态算。
	writableRun := c.can(actFor(domain.AD))
	modelReady := s.WorkerModel != nil
	workerEnabled := false
	if modelReady && s.Log != nil {
		if rt, rerr := s.ResolveWorkerRuntime(r.Context(), domain.WorkerForArtifact(domain.AD)); rerr == nil {
			workerEnabled = rt.Enabled
		}
	}
	actions := domain.ADDesignRunActionsForBRD(designRun, writableRun, modelReady, workerEnabled, curVersion, curConfirmed)

	resp := map[string]any{
		"proj": proj, "overview": out,
		"designRun":  designRun,
		"runs":       runList,
		"actions":    actions,
		"candidates": candidates,
		"brd": map[string]any{
			"version": curVersion, "digest": curDigest,
			"changed":          designRun.BRDChanged,
			"confirmed":        curConfirmed,
			"confirmedVersion": confirmedVersion,
		},
	}
	if doneRun := adFindDoneSnapshotRun(runs, ""); doneRun != nil && doneRun.Design != nil && len(doneRun.Design.PBCs) > 0 {
		resp["gincode"] = domain.EvaluateADContractGinCode(*doneRun.Design, domain.GinCodeEBC{ID: "EBC-001", Name: proj})
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// adProjectUnitInput 把一个单元的最新 AD 读成整体 AD 的输入。
// 只收结构化契约（已确认结构或落账草稿）；纯 Markdown 预填不算「单元结构」。
// skipMacroSkeleton=true 时跳过存量纯 macro_skeleton 骨架草稿，由项目宏观快照统一承载并去噪。
func (s *Server) adProjectUnitInput(r *http.Request, u store.Unit, skipMacroSkeleton bool) (domain.ADProjectUnitInput, bool, error) {
	v, err := s.load(r, u.ID)
	if err != nil {
		return domain.ADProjectUnitInput{}, false, err
	}
	ver, ok := adLatestVersion(v)
	if !ok {
		return domain.ADProjectUnitInput{}, false, nil
	}
	if skipMacroSkeleton && ver.Structured != nil && ver.Structured.IsMacroSkeleton() {
		return domain.ADProjectUnitInput{}, false, nil
	}
	res := domain.ResolveADStructure(u.ID, ver)
	if res.Structure == nil && res.Draft == nil {
		return domain.ADProjectUnitInput{}, false, nil
	}
	av := v.ADAuthorizations()
	auth := domain.ADAuthorizationFor(u.ID, ver, v.Versions[domain.AD], av.Grants, av.Revokes)
	view, ok := domain.BuildADDesignWorkbenchView(u.ID, ver, v.Versions[domain.AD], av.Grants, av.Revokes,
		adLastConfirmedStructure(v, ver.V))
	if !ok || view.Source == domain.ADDesignSourcePreview {
		return domain.ADProjectUnitInput{}, false, nil
	}
	source := domain.ADProjectSourceDraft
	if view.Source == domain.ADDesignSourceStructure {
		source = domain.ADProjectSourceStructure
	}
	return domain.ADProjectUnitInput{
		Unit: u.ID, UnitName: u.Name, View: view,
		Source: source, Version: ver.V,
		Confirmed: view.Confirmed, Authorized: auth.Authorized,
		Authority: view.Authority, AuthorityText: view.AuthorityText, Reason: view.Reason,
	}, true, nil
}

// adDesignSnapshotInputFromRun 把一次 done 设计运行快照构造成整体 AD 的只读输入。
func adDesignSnapshotInputFromRun(rv *store.ADDesignRunView) (domain.ADProjectUnitInput, bool) {
	if rv == nil || rv.State != domain.ADDesignStateDone || rv.Voided || rv.Design == nil {
		return domain.ADProjectUnitInput{}, false
	}
	design := domain.NormalizeADContract(*rv.Design)
	ver := domain.Version{T: domain.AD, V: rv.Run.RunID, Source: domain.SourceManual, Structured: &design}
	view, ok := domain.BuildADDesignWorkbenchView("", ver, []domain.Version{ver}, nil, nil, nil)
	if !ok {
		return domain.ADProjectUnitInput{}, false
	}
	return domain.ADProjectUnitInput{
		Unit: "", UnitName: "", View: view,
		Source: domain.ADProjectSourceDesignDraft, Version: rv.Run.RunID,
		Confirmed: false, Authorized: false,
		Authority: view.Authority, AuthorityText: view.AuthorityText, Reason: view.Reason,
	}, true
}

// adCoveredSnapshotPBCs 找出快照里已经被真实交付单元（且该单元已有结构化 AD）覆盖的 PBC ID。
func adCoveredSnapshotPBCs(rv *store.ADDesignRunView, bindings map[string]store.ADDesignBinding, unitHasAD map[string]store.Unit) map[string]bool {
	covered := map[string]bool{}
	if rv == nil || rv.Design == nil {
		return covered
	}
	runID := strings.TrimSpace(rv.Run.RunID)
	for _, p := range rv.Design.PBCs {
		pbcID := strings.TrimSpace(p.ID)
		if pbcID == "" {
			continue
		}
		if b, ok := bindings[store.ADDesignBindingKey(runID, pbcID)]; ok {
			if _, has := unitHasAD[strings.TrimSpace(b.UnitID)]; has {
				covered[pbcID] = true
				continue
			}
		}
		for _, u := range unitHasAD {
			if u.ID == pbcID || strings.EqualFold(strings.TrimSpace(u.Name), strings.TrimSpace(p.Name)) {
				covered[pbcID] = true
				break
			}
		}
	}
	return covered
}

// adRemainingDesignSnapshotInput 在部分候选 PBC 已绑定为真实交付单元时，从完整快照视图里
// 只保留尚未被覆盖的候选 PBC 及其接口/事件/未重复的跨域时序，避免先裁剪原契约制造
// 假的 REF_TARGET_MISSING 阻断项，也不重复已绑定单元携带的概念与设计检查。
func adRemainingDesignSnapshotInput(rv *store.ADDesignRunView, covered map[string]bool, existingSeqIDs map[string]bool) (domain.ADProjectUnitInput, bool) {
	in, ok := adDesignSnapshotInputFromRun(rv)
	if !ok {
		return domain.ADProjectUnitInput{}, false
	}
	view := in.View
	remPBCs := map[string]bool{}
	remGroups := make([]domain.ADPBCGroup, 0, len(view.PBCGroups))
	for _, g := range view.PBCGroups {
		if id := strings.TrimSpace(g.PBC.ID); id != "" && !covered[id] {
			remGroups = append(remGroups, g)
			remPBCs[id] = true
		}
	}
	if len(remGroups) == 0 {
		return domain.ADProjectUnitInput{}, false
	}
	view.PBCGroups = remGroups

	uncoveredConsumers := func(list []string) []string {
		out := make([]string, 0, len(list))
		for _, cid := range list {
			if cid = strings.TrimSpace(cid); cid != "" && remPBCs[cid] {
				out = append(out, cid)
			}
		}
		return out
	}

	// 南北向接口只留未覆盖 PBC 提供的；已被绑定单元覆盖的接口若被未覆盖 PBC 消费，
	// 把这部分跨 PBC 调用转成东西向保留（不重复入口边，只保留未绑定 PBC → 已绑定 PBC 的调用）。
	nsAPIs := make([]domain.ADAPI, 0, len(view.APIs.NorthSouth))
	ewAPIs := make([]domain.ADAPI, 0, len(view.APIs.EastWest))
	for _, a := range view.APIs.NorthSouth {
		if !covered[strings.TrimSpace(a.ProviderPBCID)] {
			nsAPIs = append(nsAPIs, a)
			continue
		}
		if remCons := uncoveredConsumers(a.Consumers); len(remCons) > 0 {
			copyAPI := a
			copyAPI.Direction = domain.ADAPIDirectionEastWest
			copyAPI.Consumers = remCons
			ewAPIs = append(ewAPIs, copyAPI)
		}
	}
	for _, a := range view.APIs.EastWest {
		if !covered[strings.TrimSpace(a.ProviderPBCID)] {
			ewAPIs = append(ewAPIs, a)
			continue
		}
		if remCons := uncoveredConsumers(a.Consumers); len(remCons) > 0 {
			copyAPI := a
			copyAPI.Consumers = remCons
			ewAPIs = append(ewAPIs, copyAPI)
		}
	}
	unlabeledAPIs := make([]domain.ADAPI, 0, len(view.APIs.Unlabeled))
	for _, a := range view.APIs.Unlabeled {
		if !covered[strings.TrimSpace(a.ProviderPBCID)] {
			unlabeledAPIs = append(unlabeledAPIs, a)
		}
	}
	view.APIs.NorthSouth = nsAPIs
	view.APIs.EastWest = ewAPIs
	view.APIs.Unlabeled = unlabeledAPIs

	// 事件：已覆盖 PBC 发布的事件由绑定单元承载发布证据；若仍有未覆盖 PBC 消费该主题，
	// 在剩余快照视图里保留一条订阅条目，使已绑定发布方 → 未绑定消费方的事件流在部分绑定期间不断裂。
	pubEvents := make([]domain.ADEvent, 0, len(view.Events.Published))
	subEvents := make([]domain.ADEvent, 0, len(view.Events.Subscribed))
	for _, e := range view.Events.Published {
		if !covered[strings.TrimSpace(e.ProducerPBCID)] {
			pubEvents = append(pubEvents, e)
			continue
		}
		if remCons := uncoveredConsumers(e.Consumers); len(remCons) > 0 {
			subCopy := e
			subCopy.Direction = "sub"
			subCopy.ProducerPBCID = ""
			subCopy.ProducerComponentID = ""
			subCopy.Consumers = remCons
			subEvents = append(subEvents, subCopy)
		}
	}
	view.Events.Published = pubEvents
	for _, e := range view.Events.Subscribed {
		if remCons := uncoveredConsumers(e.Consumers); len(remCons) > 0 {
			e.Consumers = remCons
			subEvents = append(subEvents, e)
		}
	}
	view.Events.Subscribed = subEvents

	remSeqs := make([]domain.ADSystemSequence, 0, len(view.Sequences.System))
	for _, s := range view.Sequences.System {
		if id := strings.TrimSpace(s.ID); id == "" || !existingSeqIDs[id] {
			remSeqs = append(remSeqs, s)
		}
	}
	view.Sequences.System = remSeqs
	// 已绑定单元的草稿已经保留全部业务概念与校验诊断；临时合并视图不再重复统计。
	view.Concepts = nil
	view.ConceptRelations = nil
	view.Validation = domain.ADDesignValidation{}
	view.Coverage = domain.ADDesignCoverage{}

	in.View = view
	return in, true
}
