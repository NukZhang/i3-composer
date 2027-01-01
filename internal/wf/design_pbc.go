package wf

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

var pbcReqMentionRe = regexp.MustCompile(`(?i)\bREQ-\d{2,4}\b`)

// 两段式 AD 阶段二（pbc_detail）的上下文加载与单元 AD 草稿落账（Gitee #IL5UIB）。

func pbcDetailUnitID(run *store.ADDesignRunView, in DesignStageInput) string {
	if run != nil {
		if u := strings.TrimSpace(run.Run.UnitID); u != "" {
			return u
		}
		if strings.HasPrefix(strings.TrimSpace(run.Run.Scope), domain.ADDesignScopePBC) {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(run.Run.Scope), domain.ADDesignScopePBC))
		}
	}
	if u := strings.TrimSpace(in.UnitID); u != "" {
		return u
	}
	if strings.HasPrefix(strings.TrimSpace(in.Scope), domain.ADDesignScopePBC) {
		return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.Scope), domain.ADDesignScopePBC))
	}
	return ""
}

// pickPreferredArtifactDoc 优先取最新已接受（accepted）且正文非空的版本，否则回退到最新正文非空草稿。
func pickPreferredArtifactDoc(versions []domain.Version) (ver domain.Version, ok bool) {
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.St == domain.StAccepted && strings.TrimSpace(v.MD) != "" {
			return v, true
		}
	}
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.St != domain.StSuperseded && strings.TrimSpace(v.MD) != "" {
			return v, true
		}
	}
	return domain.Version{}, false
}

// loadPBCDesignContext 为阶段二（pbc_detail）收集本 PBC 的全部上游输入：
//   1. 项目宏观 AD 快照与目标 PBC 战略边界（无宏观快照时从 BRD 确定性归一构造最小单 PBC 骨架）；
//   2. 本 PBC 最新 PRD（默认强校验，allowSkipPrd=true 可跳过）；
//   3. 本 PBC 最新 AT（可选强吸收）；
//   4. 本 PBC 原型摘要（优先使用入口解析好的 HTML 摘要，其次由单元原型元数据合成）。
func (a *Activities) loadPBCDesignContext(
	ctx context.Context,
	sharedLog *store.Store,
	in DesignStageInput,
	run *store.ADDesignRunView,
	runs *store.ADDesignRunsView,
	facts []store.Fact,
	brd *store.BRDVersion,
	brdText string,
) (initBase domain.ADContract, pctx *domain.ADPBCDesignContext, srcVers *domain.ADSourceVersions, unitID string, blockIssues []domain.DesignIssue, err error) {
	unitID = pbcDetailUnitID(run, in)
	if unitID == "" {
		return domain.ADContract{}, nil, nil, "", []domain.DesignIssue{{
			Code: "PBC_UNIT_MISSING", Path: "scope", Severity: domain.ADSeverityBlock,
			Text: "PBC 级详细设计缺少目标交付单元 ID",
			Hint: "请通过 scope=pbc:<unitId> 指定有效的 PBC 交付单元",
		}}, nil
	}

	unitLog := a.logOf(Input{Ledger: in.Ledger})
	unitFacts, lerr := unitLog.Load(ctx, unitID)
	if lerr != nil {
		return domain.ADContract{}, nil, nil, unitID, nil, fmt.Errorf("读取单元 %s 账本失败：%w", unitID, lerr)
	}
	uv, perr := store.Project(unitID, unitFacts)
	if perr != nil {
		return domain.ADContract{}, nil, nil, unitID, nil, fmt.Errorf("重放单元 %s 账本失败：%w", unitID, perr)
	}

	// 读取单元登记元数据（名称与职责），用于匹配宏观快照或回退构造单 PBC 骨架。
	unitName := unitID
	unitResp := ""
	if regFacts, _, rerr := sharedLog.RegistryFacts(ctx, "units"); rerr == nil {
		if unitsView, uerr := store.ProjectUnits(regFacts); uerr == nil {
			for _, u := range unitsView.Units {
				if u.ID == unitID {
					if strings.TrimSpace(u.Name) != "" {
						unitName = strings.TrimSpace(u.Name)
					}
					unitResp = strings.TrimSpace(u.Responsibility)
					break
				}
			}
		}
	}

	// 1) PRD 输入（默认必须存在，allowSkipPrd=true 放行）。
	prdVer, hasPRD := pickPreferredArtifactDoc(uv.Versions[domain.PRD])
	allowSkipPRD := in.AllowSkipPRD || (run != nil && run.Run.AllowSkipPRD)
	if !hasPRD && !allowSkipPRD {
		return domain.ADContract{}, nil, nil, unitID, []domain.DesignIssue{{
			Code: "PBC_PRD_MISSING", Path: "prd", Severity: domain.ADSeverityBlock,
			Text: fmt.Sprintf("交付单元 %s 尚未编写或导入 PRD，无法执行 PBC 级详细 AD 设计", unitName),
			Hint: "请先在「方案 · PRD」页编写或经 WorkBuddy 导入 PRD 后重试（或显式勾选跳过 PRD 快速生成）",
		}}, nil
	}

	// 2) AT 输入（可选强吸收）。
	atVer, hasAT := pickPreferredArtifactDoc(uv.Versions[domain.AT])

	// 3) 原型输入（可选吸收，与 BFF 口径保持一致）。
	protoVersion := ""
	protoDigest := ""
	var deliveryProtoSeq int
	if pv, ok := domain.LatestVersion(uv.Versions, domain.Proto); ok {
		protoVersion = pv.V
		deliveryProtoSeq = pv.PrototypeImportSeq
		if pv.MD != "" {
			protoDigest = domain.ADBRDDigest(pv.MD)
		}
	}
	if len(uv.ProtoImports) > 0 {
		lastImp := uv.ProtoImports[len(uv.ProtoImports)-1]
		if protoVersion == "" {
			protoVersion = fmt.Sprintf("import#%d", lastImp.Seq)
		} else if lastImp.Seq > 0 && lastImp.Seq != deliveryProtoSeq {
			protoVersion = fmt.Sprintf("%s+import#%d", protoVersion, lastImp.Seq)
		}
		if lastImp.Digest != "" {
			protoDigest = lastImp.Digest
		}
	}
	protoSummary := strings.TrimSpace(in.ProtoSummary)
	if protoSummary == "" && (len(uv.ProtoImports) > 0 || protoVersion != "") {
		protoSummary = fallbackProtoSummary(uv)
	}

	// 4) 查找项目宏观 AD 快照与目标 PBC ID。
	// 优先读取独立持久化的 FactADDesignPBCBound 绑定记录（按账本时间顺序取最新），
	// 使宏观绑定不写 AD 1.0.1 草稿时也能精准锁定绑定的 MacroRunID 与 PBCID。
	unitBinding, hasBinding := store.UnitADDesignBinding(facts, in.ProjectID, unitID)
	macroRunID := strings.TrimSpace(in.MacroRunID)
	if macroRunID == "" && run != nil {
		macroRunID = strings.TrimSpace(run.Run.MacroRunID)
	}
	var existingUnitAD *domain.ADContract
	if adVer, ok := domain.LatestVersion(uv.Versions, domain.AD); ok && adVer.Structured != nil {
		cp := *adVer.Structured
		existingUnitAD = &cp
		if macroRunID == "" && cp.SourceVersions != nil && strings.TrimSpace(cp.SourceVersions.MacroRunID) != "" {
			macroRunID = strings.TrimSpace(cp.SourceVersions.MacroRunID)
		}
		if macroRunID == "" && strings.HasPrefix(strings.TrimSpace(cp.ExtractedFrom), "design-run:") {
			rest := strings.TrimPrefix(strings.TrimSpace(cp.ExtractedFrom), "design-run:")
			if rid, _, ok := strings.Cut(rest, "/"); ok && strings.TrimSpace(rid) != "" {
				macroRunID = strings.TrimSpace(rid)
			}
		}
	}
	if macroRunID == "" && hasBinding {
		macroRunID = strings.TrimSpace(unitBinding.RunID)
	}
	var macroRun *store.ADDesignRunView
	if macroRunID != "" {
		if rv := runs.ADDesignRunOf(macroRunID); rv != nil && rv.State == domain.ADDesignStateDone && !rv.Voided && rv.Design != nil {
			macroRun = rv
		}
	}
	if macroRun == nil && runs != nil {
		for i := len(runs.Runs) - 1; i >= 0; i-- {
			rv := &runs.Runs[i]
			if rv.State == domain.ADDesignStateDone && !rv.Voided && rv.Design != nil &&
				domain.ADDesignIsProjectRun(rv.Run.Scope, rv.Run.Mode) {
				macroRun = rv
				macroRunID = rv.Run.RunID
				break
			}
		}
	}

	// 确定目标 PBC ID。
	targetPBCID := strings.TrimSpace(in.PBCID)
	if targetPBCID == "" && run != nil {
		targetPBCID = strings.TrimSpace(run.Run.PBCID)
	}
	if targetPBCID == "" && existingUnitAD != nil && len(existingUnitAD.PBCs) > 0 {
		targetPBCID = strings.TrimSpace(existingUnitAD.PBCs[0].ID)
	}
	if targetPBCID == "" && hasBinding {
		targetPBCID = strings.TrimSpace(unitBinding.PBCID)
	}

	var macroSummary string
	var siblingPBCs []domain.ADPBCReference
	var targetPBC domain.ADPBC
	if macroRun != nil && macroRun.Design != nil {
		macroDesign := domain.NormalizeADContract(*macroRun.Design)
		if targetPBCID == "" {
			for _, p := range macroDesign.PBCs {
				if p.ID == unitID || strings.EqualFold(strings.TrimSpace(p.Name), unitName) {
					targetPBCID = strings.TrimSpace(p.ID)
					break
				}
			}
		}
		if targetPBCID != "" {
			for _, p := range macroDesign.PBCs {
				if strings.TrimSpace(p.ID) == targetPBCID {
					continue
				}
				siblingPBCs = append(siblingPBCs, domain.ADPBCReference{
					ID:             strings.TrimSpace(p.ID),
					Name:           strings.TrimSpace(p.Name),
					Responsibility: strings.TrimSpace(p.Responsibility),
					Boundary:       strings.TrimSpace(p.Boundary),
				})
			}
			if scoped, ok := domain.ScopeADContractToPBC(macroDesign, targetPBCID); ok {
				initBase = stripTacticalAndPhysicalBlocks(scoped)
				if len(initBase.PBCs) > 0 {
					targetPBC = initBase.PBCs[0]
				}
				macroSummary = buildMacroPBCContextSummary(macroDesign, targetPBCID)
			}
		}
	}
	// 兜底 1：单元已有战略骨架或历史结构化 AD。
	if len(initBase.PBCs) == 0 && existingUnitAD != nil && len(existingUnitAD.PBCs) > 0 && len(existingUnitAD.Requirements) > 0 {
		initBase = stripTacticalAndPhysicalBlocks(domain.NormalizeADContract(*existingUnitAD))
		targetPBC = initBase.PBCs[0]
		targetPBCID = targetPBC.ID
	}
	// 兜底 2：无宏观快照的手工建单元，由已确认 BRD 确定性归一 + 单 PBC 战略骨架起稿。
	if len(initBase.PBCs) == 0 {
		file := ""
		if brd != nil {
			file = brd.V
		}
		parsed, _ := domain.ParseBRDFacts(brdText, domain.BRDParseOptions{File: file})
		initBase = domain.BRDFactsADContract(parsed)
		if targetPBCID == "" {
			targetPBCID = "PBC-001"
		}
		if len(initBase.Domains) == 0 {
			initBase.Domains = []domain.ADDomain{{ID: "DOM-001", Name: unitName}}
		}
		if len(initBase.Subdomains) == 0 {
			initBase.Subdomains = []domain.ADSubdomain{{ID: "SUB-001", Name: unitName, Kind: "core", DomainID: initBase.Domains[0].ID}}
		}
		if len(initBase.BoundedContexts) == 0 {
			initBase.BoundedContexts = []domain.ADBoundedContext{{ID: "CTX-001", Name: unitName + "上下文", SubdomainID: initBase.Subdomains[0].ID}}
		}
		respText := unitResp
		if respText == "" {
			respText = unitName + "核心业务能力"
		}
		targetPBC = domain.ADPBC{
			ID: targetPBCID, Name: unitName, Responsibility: respText,
			ContextID: initBase.BoundedContexts[0].ID,
		}
		initBase.PBCs = []domain.ADPBC{targetPBC}
	}
	// 若本 PBC 的 PRD / AT 显式引用了尚未标注归属的 REQ-xxx，将其归属到当前目标 PBC（绝不覆盖已归属其他 PBC 的需求）。
	if targetPBC.ID != "" && len(initBase.Requirements) > 0 && (hasPRD || hasAT) {
		mentioned := map[string]bool{}
		for _, text := range []string{prdVer.MD, atVer.MD} {
			for _, m := range pbcReqMentionRe.FindAllString(text, -1) {
				mentioned[strings.ToUpper(strings.TrimSpace(m))] = true
			}
		}
		if len(mentioned) > 0 {
			for i := range initBase.Requirements {
				rid := strings.ToUpper(strings.TrimSpace(initBase.Requirements[i].ID))
				if strings.TrimSpace(initBase.Requirements[i].PBCID) == "" && mentioned[rid] {
					initBase.Requirements[i].PBCID = targetPBC.ID
				}
			}
		}
	}
	initBase = domain.StampADSchemaVersion(initBase)

	sv := &domain.ADSourceVersions{
		MacroRunID: macroRunID,
		MacroAD:    macroRunID,
		SkipPRD:    allowSkipPRD && !hasPRD,
	}
	if brd != nil {
		sv.BRD = brd.V
		sv.BRDDigest = domain.ADBRDDigest(brdText)
	}
	if hasPRD {
		sv.PRD = prdVer.V
		sv.PRDDigest = domain.ADBRDDigest(prdVer.MD)
	}
	if hasAT {
		sv.AT = atVer.V
		sv.ATDigest = domain.ADBRDDigest(atVer.MD)
	}
	if protoVersion != "" {
		sv.Proto = protoVersion
		sv.ProtoDigest = protoDigest
	}
	// 如果运行开始事实里已经固化了 SourceVersions，优先保留已固化的版本号以保证重试一致。
	if run != nil && run.Run.SourceVersions != nil {
		sv = run.Run.SourceVersions
	}

	pctx = &domain.ADPBCDesignContext{
		UnitID:         unitID,
		UnitName:       unitName,
		PBCID:          targetPBC.ID,
		PBCName:        targetPBC.Name,
		Responsibility: targetPBC.Responsibility,
		Boundary:       targetPBC.Boundary,
		MacroSummary:   macroSummary,
		SiblingPBCs:    siblingPBCs,
		PRDVersion:     prdVer.V,
		PRDText:        prdVer.MD,
		ATVersion:      atVer.V,
		ATText:         atVer.MD,
		ProtoVersion:   protoVersion,
		ProtoSummary:   protoSummary,
	}
	return initBase, pctx, sv, unitID, nil, nil
}

// stripTacticalAndPhysicalBlocks 清空 C–F 阶段块，确保阶段二重新推导时只保留 A+B 战略与业务事实骨架。
func stripTacticalAndPhysicalBlocks(c domain.ADContract) domain.ADContract {
	c.Aggregates = nil
	c.ValueObjects = nil
	c.DomainServices = nil
	c.Commands = nil
	c.Invariants = nil
	c.StateTransitions = nil
	c.DomainEvents = nil
	c.Components = nil
	c.Datastores = nil
	c.Middleware = nil
	c.Deployments = nil
	c.APIs = nil
	c.APISpecs = nil
	c.Events = nil
	c.EventSpecs = nil
	c.Tables = nil
	c.Indexes = nil
	c.Constraints = nil
	c.Migrations = nil
	c.SystemSequences = nil
	c.PBCSequences = nil
	c.UseCases = nil
	c.ActivityFlows = nil
	c.AcceptanceScenarios = nil
	c.TraceLinks = nil
	c.Decisions = nil
	c.Confirmed = false
	c.ConfirmedBy = ""
	c.ConfirmedAt = ""
	return c
}

// buildMacroPBCContextSummary 从项目宏观 AD 快照拼出精简的跨 PBC 边界摘要，
// 帮助单 PBC 详细设计看清上下游 PBC 职责与上下文映射关系，不越界重复建模。
func buildMacroPBCContextSummary(macro domain.ADContract, targetPBCID string) string {
	var b strings.Builder
	ctxNames := map[string]string{}
	for _, bc := range macro.BoundedContexts {
		ctxNames[strings.TrimSpace(bc.ID)] = strings.TrimSpace(bc.Name)
	}
	peers := 0
	for _, p := range macro.PBCs {
		if strings.TrimSpace(p.ID) == targetPBCID {
			continue
		}
		peers++
		fmt.Fprintf(&b, "- 兄弟 PBC %s《%s》：%s", p.ID, p.Name, strings.TrimSpace(p.Responsibility))
		if strings.TrimSpace(p.Boundary) != "" {
			fmt.Fprintf(&b, "（边界：%s）", strings.TrimSpace(p.Boundary))
		}
		b.WriteString("\n")
	}
	if len(macro.ContextMappings) > 0 {
		b.WriteString("上下文映射：\n")
		for _, m := range macro.ContextMappings {
			fn := ctxNames[strings.TrimSpace(m.FromContextID)]
			tn := ctxNames[strings.TrimSpace(m.ToContextID)]
			if fn == "" {
				fn = m.FromContextID
			}
			if tn == "" {
				tn = m.ToContextID
			}
			fmt.Fprintf(&b, "- %s → %s（%s）\n", fn, tn, strings.TrimSpace(m.Kind))
		}
	}
	if peers == 0 && len(macro.ContextMappings) == 0 {
		return ""
	}
	return strings.TrimSpace(b.String())
}

func fallbackProtoSummary(uv *store.View) string {
	if uv == nil {
		return ""
	}
	var b strings.Builder
	if len(uv.ProtoImports) > 0 {
		b.WriteString("已导入原型文件：\n")
		for _, imp := range uv.ProtoImports {
			extra := imp.MediaType
			if imp.Width > 0 && imp.Height > 0 {
				extra += fmt.Sprintf(" · %dx%d", imp.Width, imp.Height)
			}
			fmt.Fprintf(&b, "- %s（%s，seq=%d）\n", imp.FileName, extra, imp.Seq)
		}
	}
	if pv, ok := domain.LatestVersion(uv.Versions, domain.Proto); ok && strings.TrimSpace(pv.MD) != "" {
		b.WriteString("原型说明正文摘要：\n")
		rs := []rune(strings.TrimSpace(pv.MD))
		if len(rs) > 1500 {
			rs = rs[:1500]
		}
		b.WriteString(string(rs))
		b.WriteString("\n")
	}
	if len(uv.Annos) > 0 {
		b.WriteString("原型评审批注：\n")
		for _, a := range uv.Annos {
			if txt := strings.TrimSpace(a.Text); txt != "" {
				fmt.Fprintf(&b, "- %s\n", txt)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// writePBCDetailDraft 在阶段二 F 阶段完成后，将 PBC 详细 AD 幂等写入该 PBC 单元的 AD 草稿版本，
// 同时记录 SourceVersions 与包含 PRD / Proto / AT 的 DF 衍生引用（#IL5UIB）。
func (a *Activities) writePBCDetailDraft(ctx context.Context, in DesignStageInput, unitID string, design domain.ADContract, srcVers *domain.ADSourceVersions) error {
	unitID = strings.TrimSpace(unitID)
	if unitID == "" {
		return nil
	}
	unitLog := a.logOf(Input{Ledger: in.Ledger})
	facts, err := unitLog.Load(ctx, unitID)
	if err != nil {
		return fmt.Errorf("写入 PBC 详细 AD 前读取单元 %s 账本失败：%w", unitID, err)
	}
	opID := strings.TrimSpace(in.RunID) + "/unit-ad-draft"
	alreadyDrafted := store.HasOp(facts, opID)
	uv, err := store.Project(unitID, facts)
	if err != nil {
		return fmt.Errorf("写入 PBC 详细 AD 前重放单元 %s 账本失败：%w", unitID, err)
	}
	unitName, projectName := uv.Name, ""
	if shared := unitLog.Shared(); shared != nil {
		if regFacts, _, rerr := shared.RegistryFacts(ctx, "units"); rerr == nil {
			if unitsView, uerr := store.ProjectUnits(regFacts); uerr == nil {
				for _, u := range unitsView.Units {
					if u.ID == unitID {
						if strings.TrimSpace(u.Name) != "" {
							unitName = strings.TrimSpace(u.Name)
						}
						break
					}
				}
			}
		}
		if projFacts, perr := shared.Load(ctx, "projects"); perr == nil {
			if pv, pvErr := store.ProjectProjects(projFacts); pvErr == nil {
				for _, p := range pv.Projects {
					if p.ID == strings.TrimSpace(in.ProjectID) {
						projectName = strings.TrimSpace(p.Name)
						break
					}
				}
			}
		}
	}
	if strings.TrimSpace(unitName) == "" {
		unitName = unitID
	}
	curV := domain.Latest(uv.Versions, domain.AD)
	nv, err := domain.NextVersion(curV)
	if err != nil {
		return fmt.Errorf("分配 PBC 详细 AD 版本号失败：%w", err)
	}
	clean := domain.NormalizeADContract(design)
	clean.Confirmed = false
	clean.ConfirmedBy = ""
	clean.ConfirmedAt = ""
	clean.StageScope = domain.ADStageScopePBCDetail
	clean.ExtractedFrom = "pbc-detail-run:" + strings.TrimSpace(in.RunID)
	if srcVers != nil {
		cp := *srcVers
		clean.SourceVersions = &cp
	}
	clean = domain.StampADSchemaVersion(clean)

	latest := func(t domain.Artifact) string { return domain.Latest(uv.Versions, t) }
	df := domain.DeriveRefs(domain.AD, latest)
	// 同时记录 AT 衍生引用，确保 PRD / 原型 / AT 版本在账本 DF 中全链可追溯。
	atV := latest(domain.AT)
	if srcVers != nil && strings.TrimSpace(srcVers.AT) != "" {
		atV = strings.TrimSpace(srcVers.AT)
	}
	if atV != "" {
		df = append(df, domain.Ref{T: domain.AT, V: atV})
	}
	// 如果生成时消费的是特定 PRD 版本，也确保 DF 中的 PRD 版本号准确对齐。
	if srcVers != nil && strings.TrimSpace(srcVers.PRD) != "" {
		for i := range df {
			if df[i].T == domain.PRD {
				df[i].V = strings.TrimSpace(srcVers.PRD)
			}
		}
	}

	noteParts := []string{fmt.Sprintf("PBC 级详细 AD 设计完成（运行 %s，未确认、未授权）", strings.TrimSpace(in.RunID))}
	if srcVers != nil {
		refs := []string{}
		if srcVers.PRD != "" {
			refs = append(refs, "PRD "+srcVers.PRD)
		} else if srcVers.SkipPRD {
			refs = append(refs, "跳过 PRD")
		}
		if srcVers.AT != "" {
			refs = append(refs, "AT "+srcVers.AT)
		}
		if srcVers.Proto != "" {
			refs = append(refs, "原型 "+srcVers.Proto)
		}
		if len(refs) > 0 {
			noteParts = append(noteParts, "依据："+strings.Join(refs, " / "))
		}
	}
	stamp := now()
	actor := designAgentID(in.AgentID)
	md := domain.RenderADMarkdown(clean, domain.ADMarkdownMeta{
		ProjectID:   strings.TrimSpace(in.ProjectID),
		ProjectName: projectName,
		UnitID:      unitID,
		UnitName:    unitName,
		Version:     nv,
		StageScope:  domain.ADStageScopePBCDetail,
		RunID:       strings.TrimSpace(in.RunID),
		By:          actor,
		At:          stamp,
	})
	ver := domain.Version{
		T: domain.AD, V: nv, At: stamp, By: actor,
		Source: domain.SourceManual, DF: df, St: domain.StDraft,
		Note:       strings.Join(noteParts, " · "),
		MD:         md,
		Structured: &clean,
	}
	if _, err := unitLog.AppendOp(ctx, unitID, opID,
		store.FactArtifactDrafted, actor, ver); err != nil {
		return fmt.Errorf("写入单元 %s PBC 详细 AD 草稿失败：%w", unitID, err)
	}
	if a.D.Pub != nil {
		_ = a.D.Pub.Publish(ctx, "artifact.drafted", map[string]any{
			"pbc": unitID, "artifact": string(domain.AD), "version": nv, "runId": in.RunID,
		})
	}
	if !alreadyDrafted && a.D.SyncUnitRepoDoc != nil {
		a.D.SyncUnitRepoDoc(unitID, actor, fmt.Sprintf("同步 PBC 详细 AD %s 文档与契约（%s）", nv, strings.TrimSpace(in.RunID)))
	}
	return nil
}
