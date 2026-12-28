package bff

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 两段式 AD 阶段二（PBC 级详细 AD）的上游输入收集、就绪状态与漂移检测（Gitee #IL5UIB）。

// adPBCDesignInputState 描述单 PBC 详细 AD 的一项上游输入就绪状态。
type adPBCDesignInputState struct {
	Ready    bool   `json:"ready"`
	Version  string `json:"version,omitempty"`
	Status   string `json:"status,omitempty"` // accepted | draft | ""
	Label    string `json:"label,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// adPBCDesignStatus 是 GET /api/artifacts/ad-design 与 GET /api/state 下发的 PBC 两段式状态摘要。
type adPBCDesignStatus struct {
	ProjectID         string                           `json:"projectId,omitempty"`
	UnitID            string                           `json:"unitId"`
	PBCID             string                           `json:"pbcId,omitempty"`
	PBCName           string                           `json:"pbcName,omitempty"`
	MacroBound        bool                             `json:"macroBound,omitempty"`
	MacroRunID        string                           `json:"macroRunId,omitempty"`
	PBCResponsibility string                           `json:"pbcResponsibility,omitempty"`
	PBCBoundary       string                           `json:"pbcBoundary,omitempty"`
	ContextNames      []string                         `json:"contextNames,omitempty"`
	StageScope        string                           `json:"stageScope,omitempty"`
	IsMacroSkeleton   bool                             `json:"isMacroSkeleton,omitempty"`
	Inputs            map[string]adPBCDesignInputState `json:"inputs"`
	Run               *domain.ADDesignRunSummary       `json:"run,omitempty"`
	CanGenerate       bool                             `json:"canGenerate"`
	CanSkipPRD        bool                             `json:"canSkipPrd"`
	NeedsPRD          bool                             `json:"needsPrd,omitempty"`
	BlockedReason     string                           `json:"blockedReason,omitempty"`
	CanResume         bool                             `json:"canResume,omitempty"`
	ResumeStage       string                           `json:"resumeStage,omitempty"`
	CanCancel         bool                             `json:"canCancel,omitempty"`
}

type pbcUpstreamSnapshot struct {
	ProjectID         string
	Unit              store.Unit
	PBCID             string
	PBCName           string
	MacroBound        bool
	PBCResponsibility string
	PBCBoundary       string
	ContextNames      []string
	BRD               *store.BRDVersion
	BRDConfirmed      bool
	MacroRun          *store.ADDesignRunView
	PRD               *domain.Version
	AT                *domain.Version
	ProtoVersion      string
	ProtoDigest       string
	ProtoSummary      string
	SourceVers        *domain.ADSourceVersions
	LatestPBCRun      *store.ADDesignRunView
}

func pickLatestNonEmptyDoc(versions []domain.Version) *domain.Version {
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.St == domain.StAccepted && strings.TrimSpace(v.MD) != "" {
			cp := v
			return &cp
		}
	}
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.St != domain.StSuperseded && strings.TrimSpace(v.MD) != "" {
			cp := v
			return &cp
		}
	}
	return nil
}

// collectPBCUpstreamSnapshot 统一收集本 PBC 的全部上游输入（已确认 BRD、项目宏观 AD、PRD、AT、原型），
// 供 startDesignRun（受理校验与启动）、adDesignWorkbenchView 与 state 共享同一口径。
func (s *Server) collectPBCUpstreamSnapshot(
	ctx context.Context,
	proj string,
	unit store.Unit,
	uv *store.View,
	requestedMacroRunID string,
	extractProtoHTML bool,
) (*pbcUpstreamSnapshot, error) {
	if proj == "" {
		proj = strings.TrimSpace(unit.Proj)
	}
	snap := &pbcUpstreamSnapshot{
		ProjectID:         proj,
		Unit:              unit,
		PBCName:           strings.TrimSpace(unit.Name),
		PBCResponsibility: strings.TrimSpace(unit.Responsibility),
	}
	if proj != "" {
		if brd, err := s.loadBRD(ctx, proj); err == nil && brd != nil {
			if conf := brd.Confirmed(); conf != nil {
				snap.BRD = conf
				snap.BRDConfirmed = true
			} else if lat := brd.Latest(); lat != nil {
				snap.BRD = lat
				snap.BRDConfirmed = lat.St == domain.StAccepted
			}
		}
	}

	var existingAD *domain.ADContract
	if uv != nil {
		if ver, ok := adLatestVersion(uv); ok && ver.Structured != nil {
			cp := *ver.Structured
			existingAD = &cp
			if len(cp.PBCs) > 0 && strings.TrimSpace(cp.PBCs[0].ID) != "" {
				snap.PBCID = strings.TrimSpace(cp.PBCs[0].ID)
				if strings.TrimSpace(cp.PBCs[0].Name) != "" {
					snap.PBCName = strings.TrimSpace(cp.PBCs[0].Name)
				}
			}
		}
		snap.PRD = pickLatestNonEmptyDoc(uv.Versions[domain.PRD])
		snap.AT = pickLatestNonEmptyDoc(uv.Versions[domain.AT])

		// 原型：综合交付原型版本（Versions[Proto]）与评审导入原件（ProtoImports），
		// 若有更新的导入原件则合并其序号与摘要，确保每次新上传原型都会被纳入参考并触发漂移检测。
		var deliveryProtoSeq int
		if pv, ok := domain.LatestVersion(uv.Versions, domain.Proto); ok {
			snap.ProtoVersion = pv.V
			deliveryProtoSeq = pv.PrototypeImportSeq
			if strings.TrimSpace(pv.MD) != "" {
				snap.ProtoDigest = domain.ADBRDDigest(pv.MD)
			}
		}
		if len(uv.ProtoImports) > 0 {
			lastImp := uv.ProtoImports[len(uv.ProtoImports)-1]
			if snap.ProtoVersion == "" {
				snap.ProtoVersion = fmt.Sprintf("import#%d", lastImp.Seq)
			} else if lastImp.Seq > 0 && lastImp.Seq != deliveryProtoSeq {
				snap.ProtoVersion = fmt.Sprintf("%s+import#%d", snap.ProtoVersion, lastImp.Seq)
			}
			if lastImp.Digest != "" {
				snap.ProtoDigest = lastImp.Digest
			}
			if extractProtoHTML {
				snap.ProtoSummary = s.extractPrototypeSummary(uv)
			}
		} else if extractProtoHTML && snap.ProtoVersion != "" {
			snap.ProtoSummary = s.extractPrototypeSummary(uv)
		}
	}

	if proj != "" {
		if facts, err := s.sharedLog().Load(ctx, store.ADDesignLedger); err == nil {
			if runs, rerr := store.ProjectADDesignRuns(facts, proj); rerr == nil {
				unitBinding, hasBinding := store.UnitADDesignBinding(facts, proj, unit.ID)
				if hasBinding {
					snap.MacroBound = true
					if snap.PBCID == "" {
						snap.PBCID = strings.TrimSpace(unitBinding.PBCID)
					}
					if strings.TrimSpace(unitBinding.PBCName) != "" && existingAD == nil {
						snap.PBCName = strings.TrimSpace(unitBinding.PBCName)
					}
				}
				macroID := strings.TrimSpace(requestedMacroRunID)
				if macroID == "" && existingAD != nil {
					if existingAD.SourceVersions != nil && strings.TrimSpace(existingAD.SourceVersions.MacroRunID) != "" {
						macroID = strings.TrimSpace(existingAD.SourceVersions.MacroRunID)
					} else if strings.HasPrefix(strings.TrimSpace(existingAD.ExtractedFrom), "design-run:") {
						rest := strings.TrimPrefix(strings.TrimSpace(existingAD.ExtractedFrom), "design-run:")
						if rid, pid, ok := strings.Cut(rest, "/"); ok {
							macroID = strings.TrimSpace(rid)
							if snap.PBCID == "" {
								snap.PBCID = strings.TrimSpace(pid)
							}
						}
					}
				}
				if macroID == "" && hasBinding {
					macroID = strings.TrimSpace(unitBinding.RunID)
				}
				if macroID != "" {
					snap.MacroRun = adFindDoneSnapshotRun(runs, macroID)
				}
				if snap.MacroRun == nil {
					snap.MacroRun = adFindDoneSnapshotRun(runs, "")
				}
				if snap.PBCID == "" && snap.MacroRun != nil && snap.MacroRun.Design != nil {
					for _, p := range snap.MacroRun.Design.PBCs {
						if p.ID == unit.ID || strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(unit.Name)) {
							snap.PBCID = strings.TrimSpace(p.ID)
							if strings.TrimSpace(p.Name) != "" {
								snap.PBCName = strings.TrimSpace(p.Name)
							}
							break
						}
					}
				}
				// 从绑定的宏观快照（或已有结构化 AD）提取本 PBC 职责、边界与限界上下文标签，供无 AD 阶段二引导卡直接展示。
				if snap.MacroRun != nil && snap.MacroRun.Design != nil && snap.PBCID != "" {
					fillPBCMacroBoundaryMeta(snap, *snap.MacroRun.Design)
				} else if existingAD != nil && snap.PBCID != "" {
					fillPBCMacroBoundaryMeta(snap, *existingAD)
				}
				snap.LatestPBCRun = adFindLatestPBCRun(runs, unit.ID, snap.PBCID)
			}
		}
	}

	sv := &domain.ADSourceVersions{}
	if snap.BRD != nil {
		sv.BRD = snap.BRD.V
		sv.BRDDigest = domain.ADBRDDigest(snap.BRD.Text)
	}
	if snap.MacroRun != nil {
		sv.MacroRunID = snap.MacroRun.Run.RunID
		sv.MacroAD = snap.MacroRun.Run.RunID
	}
	if snap.PRD != nil {
		sv.PRD = snap.PRD.V
		sv.PRDDigest = domain.ADBRDDigest(snap.PRD.MD)
	}
	if snap.AT != nil {
		sv.AT = snap.AT.V
		sv.ATDigest = domain.ADBRDDigest(snap.AT.MD)
	}
	if snap.ProtoVersion != "" {
		sv.Proto = snap.ProtoVersion
		sv.ProtoDigest = snap.ProtoDigest
	}
	snap.SourceVers = sv
	return snap, nil
}

// fillPBCMacroBoundaryMeta 从宏观设计契约中提取目标 PBC 的职责、边界与限界上下文名称，
// 与 BuildADProjectOverview 同口径归集同子域未归属其他 PBC 的辅助上下文。
func fillPBCMacroBoundaryMeta(snap *pbcUpstreamSnapshot, design domain.ADContract) {
	if snap == nil || strings.TrimSpace(snap.PBCID) == "" {
		return
	}
	targetID := strings.TrimSpace(snap.PBCID)
	var target *domain.ADPBC
	otherPBCContexts := map[string]bool{}
	for i := range design.PBCs {
		pid := strings.TrimSpace(design.PBCs[i].ID)
		cid := strings.TrimSpace(design.PBCs[i].ContextID)
		if pid == targetID {
			p := design.PBCs[i]
			target = &p
		} else if cid != "" && pid != "" {
			otherPBCContexts[cid] = true
		}
	}
	if target == nil {
		return
	}
	if strings.TrimSpace(target.Name) != "" {
		snap.PBCName = strings.TrimSpace(target.Name)
	}
	if strings.TrimSpace(target.Responsibility) != "" {
		snap.PBCResponsibility = strings.TrimSpace(target.Responsibility)
	}
	if strings.TrimSpace(target.Boundary) != "" {
		snap.PBCBoundary = strings.TrimSpace(target.Boundary)
	}
	bcNameByID := map[string]string{}
	bcSubByID := map[string]string{}
	for _, bc := range design.BoundedContexts {
		bid := strings.TrimSpace(bc.ID)
		if bid == "" {
			continue
		}
		bcNameByID[bid] = strings.TrimSpace(bc.Name)
		bcSubByID[bid] = strings.TrimSpace(bc.SubdomainID)
	}
	ctxSeen := map[string]bool{}
	ctxNames := []string{}
	addCtx := func(cid string) {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			return
		}
		label := bcNameByID[cid]
		if label == "" {
			label = cid
		}
		if ctxSeen[label] {
			return
		}
		ctxSeen[label] = true
		ctxNames = append(ctxNames, label)
	}
	primaryCID := strings.TrimSpace(target.ContextID)
	addCtx(primaryCID)
	if primarySub := bcSubByID[primaryCID]; primarySub != "" {
		extra := []string{}
		for _, bc := range design.BoundedContexts {
			bid := strings.TrimSpace(bc.ID)
			if bid == "" || bid == primaryCID || otherPBCContexts[bid] {
				continue
			}
			if strings.TrimSpace(bc.SubdomainID) == primarySub {
				extra = append(extra, bid)
			}
		}
		sort.Strings(extra)
		for _, bid := range extra {
			addCtx(bid)
		}
	}
	if len(ctxNames) > 0 {
		snap.ContextNames = ctxNames
	}
}

// extractPrototypeSummary 从原件仓库深度提取 HTML 原型的页面标题/导航页签/表格列/表单字段/筛选/状态标签/按钮，
// 同时汇总图片/PDF 原型元数据、原型文档说明与原型评审批注，并控制总体积防止撑爆模型上下文（#IL5UIB）。
func (s *Server) extractPrototypeSummary(uv *store.View) string {
	if uv == nil {
		return ""
	}
	parts := []string{}
	seenDigest := map[string]bool{}
	if len(uv.ProtoImports) > 0 {
		// 最多读取最近 3 个不同摘要的导入原型（最新优先），控制总摘要体积。
		count := 0
		for i := len(uv.ProtoImports) - 1; i >= 0 && count < 3; i-- {
			imp := uv.ProtoImports[i]
			if imp.Digest != "" && seenDigest[imp.Digest] {
				continue
			}
			if imp.Digest != "" {
				seenDigest[imp.Digest] = true
			}
			count++
			if s.Pipe != nil && s.Pipe.Store != nil && imp.Digest != "" &&
				(strings.Contains(strings.ToLower(imp.MediaType), "html") || strings.HasSuffix(strings.ToLower(imp.FileName), ".html")) {
				if raw, err := s.Pipe.Store.Get(imp.Digest); err == nil && len(raw) > 0 {
					parts = append(parts, domain.BuildPBCProtoSummaryFromHTML(imp.FileName, raw, 2200))
					continue
				}
			}
			metaParts := []string{imp.MediaType}
			if imp.Width > 0 && imp.Height > 0 {
				metaParts = append(metaParts, fmt.Sprintf("%dx%d", imp.Width, imp.Height))
			}
			if imp.DeliveryVersion != "" {
				metaParts = append(metaParts, "交付版 "+imp.DeliveryVersion)
			}
			parts = append(parts, fmt.Sprintf("原型文件：%s（%s，seq=%d）", imp.FileName, strings.Join(metaParts, " · "), imp.Seq))
		}
	}
	if pv, ok := domain.LatestVersion(uv.Versions, domain.Proto); ok {
		if strings.TrimSpace(pv.Note) != "" && len(uv.ProtoImports) == 0 {
			parts = append(parts, fmt.Sprintf("交付原型版本 %s：%s", pv.V, strings.TrimSpace(pv.Note)))
		}
		if strings.TrimSpace(pv.MD) != "" {
			rs := []rune(strings.TrimSpace(pv.MD))
			if len(rs) > 1200 {
				rs = rs[:1200]
			}
			parts = append(parts, "原型文档说明："+string(rs))
		}
	}
	if len(uv.Annos) > 0 {
		annoLines := []string{}
		start := len(uv.Annos) - 12
		if start < 0 {
			start = 0
		}
		for i := start; i < len(uv.Annos); i++ {
			a := uv.Annos[i]
			txt := strings.TrimSpace(a.Text)
			if txt == "" {
				continue
			}
			route := ""
			if a.Preview != nil && strings.TrimSpace(a.Preview.Route) != "" {
				route = "[" + strings.TrimSpace(a.Preview.Route) + "] "
			}
			annoLines = append(annoLines, "- "+route+txt)
		}
		if len(annoLines) > 0 {
			parts = append(parts, "原型评审批注：\n"+strings.Join(annoLines, "\n"))
		}
	}
	joined := strings.TrimSpace(strings.Join(parts, "\n\n"))
	rs := []rune(joined)
	if len(rs) > 4500 {
		return strings.TrimSpace(string(rs[:4500])) + "\n…（原型摘要已按上限截断）"
	}
	return joined
}

// adFindLatestPBCRun 查找目标交付单元最近一次 pbc_detail 运行记录。
func adFindLatestPBCRun(runs *store.ADDesignRunsView, unitID, pbcID string) *store.ADDesignRunView {
	if runs == nil {
		return nil
	}
	unitID = strings.TrimSpace(unitID)
	pbcID = strings.TrimSpace(pbcID)
	for i := len(runs.Runs) - 1; i >= 0; i-- {
		rv := &runs.Runs[i]
		if domain.ADDesignIsProjectRun(rv.Run.Scope, rv.Run.Mode) {
			continue
		}
		scopeTarget := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rv.Run.Scope), domain.ADDesignScopePBC))
		if unitID != "" && (strings.TrimSpace(rv.Run.UnitID) == unitID || scopeTarget == unitID) {
			return rv
		}
		if pbcID != "" && strings.TrimSpace(rv.Run.PBCID) == pbcID {
			return rv
		}
	}
	return nil
}

// buildPBCDesignStatusAndDrift 组装本 PBC 的两段式就绪状态与上游漂移结论，供 ad-design 与 state 共用。
func (s *Server) buildPBCDesignStatusAndDrift(r *http.Request, c reqCtx, unit store.Unit, uv *store.View) (*adPBCDesignStatus, *domain.ADUpstreamDrift) {
	if strings.TrimSpace(unit.Kind) == "agent" {
		return nil, nil
	}
	snap, err := s.collectPBCUpstreamSnapshot(r.Context(), unit.Proj, unit, uv, "", false)
	if err != nil || snap == nil {
		return nil, nil
	}
	inputs := map[string]adPBCDesignInputState{
		"brd": {
			Ready:   snap.BRD != nil && snap.BRDConfirmed,
			Version: func() string { if snap.BRD != nil { return snap.BRD.V }; return "" }(),
			Status:  func() string { if snap.BRD != nil { return snap.BRD.St }; return "" }(),
			Label:   "项目 BRD",
			Detail: func() string {
				if snap.BRD == nil {
					return "未编写项目 BRD"
				}
				if !snap.BRDConfirmed {
					return "BRD " + snap.BRD.V + " 尚未确认"
				}
				return "已确认 " + snap.BRD.V
			}(),
		},
		"macroAd": {
			Ready:    snap.MacroRun != nil,
			Version:  func() string { if snap.MacroRun != nil { return snap.MacroRun.Run.RunID }; return "" }(),
			Optional: true,
			Label:    "项目宏观 AD",
			Detail: func() string {
				if snap.MacroRun != nil {
					if snap.MacroBound && snap.PBCID != "" {
						return fmt.Sprintf("已绑定 %s（%s）", snap.PBCID, snap.MacroRun.Run.RunID)
					}
					return "已就绪（" + snap.MacroRun.Run.RunID + "）"
				}
				return "未生成（将直接从 BRD 起步）"
			}(),
		},
		"prd": {
			Ready:   snap.PRD != nil,
			Version: func() string { if snap.PRD != nil { return snap.PRD.V }; return "" }(),
			Status:  func() string { if snap.PRD != nil { return snap.PRD.St }; return "" }(),
			Label:   "本 PBC PRD",
			Detail: func() string {
				if snap.PRD == nil {
					return "待编写或经 WorkBuddy 导入"
				}
				st := "草稿"
				if snap.PRD.St == domain.StAccepted {
					st = "已接受"
				}
				return fmt.Sprintf("v%s（%s）", snap.PRD.V, st)
			}(),
		},
		"at": {
			Ready:    snap.AT != nil,
			Version:  func() string { if snap.AT != nil { return snap.AT.V }; return "" }(),
			Status:   func() string { if snap.AT != nil { return snap.AT.St }; return "" }(),
			Optional: true,
			Label:    "本 PBC AT",
			Detail: func() string {
				if snap.AT == nil {
					return "可选（未导入时由阶段 E 自动推导）"
				}
				st := "草稿"
				if snap.AT.St == domain.StAccepted {
					st = "已接受"
				}
				return fmt.Sprintf("v%s（%s）", snap.AT.V, st)
			}(),
		},
		"proto": {
			Ready:    snap.ProtoVersion != "",
			Version:  snap.ProtoVersion,
			Optional: true,
			Label:    "本 PBC 原型",
			Detail: func() string {
				if snap.ProtoVersion == "" {
					return "未上传（可选；上传 HTML/图片原型后将在生成详细 AD 时自动提取界面字段与操作作为参考）"
				}
				if uv != nil && len(uv.ProtoImports) > 0 {
					last := uv.ProtoImports[len(uv.ProtoImports)-1]
					return fmt.Sprintf("已纳入参考（%s · %s）", last.FileName, snap.ProtoVersion)
				}
				return "已纳入参考（" + snap.ProtoVersion + "）"
			}(),
		},
	}

	stageScope := ""
	isMacroSkeleton := false
	var drift *domain.ADUpstreamDrift
	if uv != nil {
		if ver, ok := adLatestVersion(uv); ok && ver.Structured != nil {
			stageScope = strings.TrimSpace(ver.Structured.StageScope)
			isMacroSkeleton = ver.Structured.IsMacroSkeleton()
			d := domain.DetectADUpstreamDrift(isMacroSkeleton, ver.Structured.SourceVersions, snap.SourceVers, ver.DF)
			drift = &d
		}
	}

	var runSum *domain.ADDesignRunSummary
	if snap.LatestPBCRun != nil {
		curV, curD := "", ""
		if snap.BRD != nil {
			curV = snap.BRD.V
			curD = domain.ADBRDDigest(snap.BRD.Text)
		}
		sum := adDesignRunSummary(snap.LatestPBCRun, curV, curD)
		runSum = &sum
	}

	writable := c.can(actFor(domain.AD))
	modelReady := s.WorkerModel != nil
	workerEnabled := false
	if modelReady && s.Log != nil {
		if rt, rerr := s.ResolveWorkerRuntime(r.Context(), domain.WorkerForArtifact(domain.AD)); rerr == nil {
			workerEnabled = rt.Enabled
		}
	}
	macroRunID := ""
	if snap.MacroRun != nil {
		macroRunID = snap.MacroRun.Run.RunID
	}
	status := &adPBCDesignStatus{
		ProjectID:         snap.ProjectID,
		UnitID:            unit.ID,
		PBCID:             snap.PBCID,
		PBCName:           snap.PBCName,
		MacroBound:        snap.MacroBound,
		MacroRunID:        macroRunID,
		PBCResponsibility: snap.PBCResponsibility,
		PBCBoundary:       snap.PBCBoundary,
		ContextNames:      snap.ContextNames,
		StageScope:        stageScope,
		IsMacroSkeleton:   isMacroSkeleton,
		Inputs:            inputs,
		Run:               runSum,
		NeedsPRD:          snap.PRD == nil,
	}

	running := runSum != nil && runSum.Status == domain.ADDesignStateRunning
	blocked := runSum != nil && runSum.Status == domain.ADDesignStateBlocked
	switch {
	case !writable:
		status.BlockedReason = "当前会话没有 AD 架构设计权限"
	case !modelReady:
		status.BlockedReason = "未配置 AI 模型网关，无法生成 PBC 详细 AD"
	case !workerEnabled:
		status.BlockedReason = "平台员工 x-architect 已停用，请先启用"
	case snap.ProjectID == "":
		status.BlockedReason = "当前单元未归属项目，无法发起 PBC 详细 AD 设计"
	case snap.BRD == nil || !snap.BRDConfirmed:
		status.BlockedReason = "请先在项目 BRD 页面确认项目 BRD 后再生成 PBC 详细 AD"
	case running:
		status.CanCancel = true
		status.BlockedReason = "PBC 详细 AD 正在生成中"
	default:
		if blocked && runSum.Stage != "" {
			status.CanResume = true
			status.ResumeStage = runSum.Stage
		}
		status.CanSkipPRD = true
		if snap.PRD != nil {
			status.CanGenerate = true
		} else {
			status.BlockedReason = "本 PBC 尚未编写或导入 PRD，请先在 PRD 页补充或勾选「跳过 PRD 快速生成」"
		}
	}
	return status, drift
}
