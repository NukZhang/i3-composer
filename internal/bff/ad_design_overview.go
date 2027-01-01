package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 分阶段设计运行状态与「候选 PBC 预览 / 显式绑定」（Gitee #IL4IIE）。
//
// 这一层只做三件事：
//   - 把设计运行的重放记录整理成总览能解释失败、知道下一步的摘要（规则在 domain）；
//   - 读取完成快照里某个候选 PBC 的只读结构视图；
//   - 在用户显式确认后把候选 PBC 绑定成/关联到真实交付单元，并写入该结构草稿。
//
// 三条边界：
//   - 绑定不自动发生，不覆盖已有 AD 的单元，不自动确认、不自动授权；
//   - 权限、模型与员工启停都按服务端状态判，页面不猜；
//   - 诊断文本先脱敏再截断，透不出密钥与原始请求。

// adDesignRunSummary 把一次重放记录整理成摘要输入，再交给 domain 纯函数。
func adDesignRunSummary(run *store.ADDesignRunView, curVersion, curDigest string) domain.ADDesignRunSummary {
	if run == nil {
		return domain.BuildADDesignRunSummary(domain.ADDesignRunStatusInput{
			CurrentBRDVersion: curVersion, CurrentBRDDigest: curDigest,
		})
	}
	in := domain.ADDesignRunStatusInput{
		RunID: run.Run.RunID, ProjectID: run.Run.ProjectID, Scope: run.Run.Scope,
		Mode: run.Run.Mode, UnitID: run.Run.UnitID, PBCID: run.Run.PBCID,
		MacroRunID: run.Run.MacroRunID, AllowSkipPRD: run.Run.AllowSkipPRD, SourceVersions: run.Run.SourceVersions,
		State: run.State, Stage: run.Stage,
		BRDVersion: run.Run.BRDVersion, BRDDigest: run.Run.BRDDigest,
		Model: run.Run.Model, SpecVersion: run.Run.SpecVersion,
		SkillVersion: run.Run.SkillVersion, SkillDigest: run.Run.SkillDigest,
		InputFingerprint: run.Run.InputFingerprint, ReusedFromRunID: run.Run.ReusedFromRunID,
		StartedAt: run.Run.At, FinishedAt: run.FinishedAt,
		Detail: run.Detail, Voided: run.Voided, Canceled: run.Canceled,
		HasDesign:         run.Design != nil,
		Issues:            run.Issues,
		CurrentBRDVersion: curVersion, CurrentBRDDigest: curDigest,
	}
	for _, s := range run.Stages {
		in.Stages = append(in.Stages, domain.ADDesignStageStatusInput{
			Stage: s.Stage, State: s.State, Seq: s.Seq, At: s.At,
			PromptVersion: s.PromptVersion, SchemaID: s.SchemaID,
			Detail: s.Detail, Model: s.Model,
			ConfiguredModel: s.ConfiguredModel, ActualModel: s.ActualModel,
			FallbackUsed: s.FallbackUsed, FallbackReason: s.FallbackReason,
			Tokens:        s.Tokens,
			ModelAttempts: s.ModelAttempts, Corrections: s.Corrections,
			Attempt: s.Attempt, TargetIDs: s.TargetIDs, Issues: s.Issues,
		})
	}
	return domain.BuildADDesignRunSummary(in)
}

func adDesignRunSummaries(runs *store.ADDesignRunsView, proj, curVersion, curDigest string) (domain.ADDesignRunSummary, []domain.ADDesignRunSummary) {
	all := []domain.ADDesignRunSummary{}
	if runs != nil {
		for i := range runs.Runs {
			if strings.TrimSpace(runs.Runs[i].Run.ProjectID) != proj {
				continue
			}
			// 项目总览只聚焦项目级运行（macro / full / revise），避免单 PBC 详细设计覆盖总览运行摘要（#IL5UIB）。
			if !domain.ADDesignIsProjectRun(runs.Runs[i].Run.Scope, runs.Runs[i].Run.Mode) {
				continue
			}
			all = append(all, adDesignRunSummary(&runs.Runs[i], curVersion, curDigest))
		}
	}
	if len(all) == 0 {
		return adDesignRunSummary(nil, curVersion, curDigest), all
	}
	return all[len(all)-1], all
}

// adOverviewCandidate 是完成快照里一个候选 PBC 的绑定/预览可用性。
type adOverviewCandidate struct {
	Key         string `json:"key"`
	PBCID       string `json:"pbcId"`
	PBCName     string `json:"pbcName,omitempty"`
	RunID       string `json:"runId"`
	Source      string `json:"source"`
	ReadOnly    bool   `json:"readOnly"`
	CanPreview  bool   `json:"canPreview"`
	CanBind     bool   `json:"canBind"`
	BindBlocked string `json:"bindBlocked,omitempty"`
	Bound       bool   `json:"bound"`
	UnitID      string `json:"unitId,omitempty"`
	UnitName    string `json:"unitName,omitempty"`
}

// adFindDoneSnapshotRun 找可用的完成快照。指定 runID 时必须正好是 done 且未作废。
func adFindDoneSnapshotRun(runs *store.ADDesignRunsView, runID string) *store.ADDesignRunView {
	if runs == nil {
		return nil
	}
	runID = strings.TrimSpace(runID)
	if runID != "" {
		rv := runs.ADDesignRunOf(runID)
		if rv == nil || rv.State != domain.ADDesignStateDone || rv.Voided || rv.Design == nil {
			return nil
		}
		return rv
	}
	for i := len(runs.Runs) - 1; i >= 0; i-- {
		rv := &runs.Runs[i]
		if rv.State == domain.ADDesignStateDone && !rv.Voided && rv.Design != nil &&
			domain.ADDesignIsProjectRun(rv.Run.Scope, rv.Run.Mode) {
			return rv
		}
	}
	return nil
}

// adFindPBC 按 ID 或名称找快照里的 PBC。只认逐字相等，不做模糊匹配。
func adFindPBC(c domain.ADContract, pbcID, pbcName string) *domain.ADPBC {
	for i := range c.PBCs {
		if pbcID != "" && strings.TrimSpace(c.PBCs[i].ID) == pbcID {
			p := c.PBCs[i]
			return &p
		}
		if pbcID != "" && strings.TrimSpace(c.PBCs[i].Name) == pbcID {
			p := c.PBCs[i]
			return &p
		}
		if pbcID == "" && pbcName != "" && strings.TrimSpace(c.PBCs[i].Name) == pbcName {
			p := c.PBCs[i]
			return &p
		}
	}
	return nil
}

// adBindOrigin 是写进结构草稿的追溯来源：哪个运行、哪个候选 PBC。
func adBindOrigin(runID, pbcID string) string {
	return "design-run:" + strings.TrimSpace(runID) + "/" + strings.TrimSpace(pbcID)
}

// adOverviewCandidateView 返回候选 PBC 的只读结构视图（形状与 ad-design 兼容，
// 页面复用同一套 PBC AD 展示，但 readonly=true、来源标 design_draft）。
func (s *Server) adOverviewCandidateView(w http.ResponseWriter, r *http.Request, c reqCtx) error {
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
	pbcKey := strings.TrimSpace(r.URL.Query().Get("pbc"))
	if pbcKey == "" {
		return fmt.Errorf("%w：需要 ?pbc=<候选 PBC ID>", errBadRequest)
	}
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	run := adFindDoneSnapshotRun(runs, r.URL.Query().Get("runId"))
	if run == nil {
		return fmt.Errorf("%w：没有可用的完成设计快照（需要 done 且未作废的运行）", errNotFound)
	}
	design := domain.NormalizeADContract(*run.Design)
	pbc := adFindPBC(design, pbcKey, "")
	if pbc == nil {
		return fmt.Errorf("%w：快照 %s 里没有候选 PBC %s", errNotFound, run.Run.RunID, pbcKey)
	}
	scoped, ok := domain.ScopeADContractToPBC(design, pbc.ID)
	if !ok {
		return fmt.Errorf("%w：无法裁剪候选 PBC %s 的结构视图", errBadRequest, pbc.ID)
	}
	scoped = domain.NormalizeADContract(scoped)
	ver := domain.Version{T: domain.AD, V: run.Run.RunID, Source: domain.SourceManual, Structured: &scoped}
	view, ok := domain.BuildADDesignWorkbenchView("", ver, []domain.Version{ver}, nil, nil, nil)
	if !ok {
		return fmt.Errorf("%w：候选 PBC %s 没有可展示的结构视图", errNotFound, pbc.ID)
	}
	// 预览来源标设计草案（只读），不冒充落账草稿或已确认结构。
	view.Source = domain.ADProjectSourceDesignDraft
	view.Confirmed = false

	bindings := store.ProjectADDesignBindings(facts, proj)
	bind := bindings[store.ADDesignBindingKey(run.Run.RunID, pbc.ID)]
	uv, uerr := s.loadUnits(r.Context())
	bound := false
	unitID := ""
	unitName := ""
	if strings.TrimSpace(bind.UnitID) != "" {
		if uerr == nil {
			for _, u := range uv.Units {
				if u.ID == strings.TrimSpace(bind.UnitID) && strings.TrimSpace(u.Proj) == proj && strings.TrimSpace(u.Kind) != "agent" {
					bound = true
					unitID = u.ID
					unitName = nonEmptyOr(u.Name, bind.UnitName)
					break
				}
			}
		} else {
			bound = true
			unitID = strings.TrimSpace(bind.UnitID)
			unitName = bind.UnitName
		}
	}
	canBind := false
	blocked := ""
	// 未显式绑定过时，看是否已有同名/同 ID 的交付单元可关联（不自动建、不覆盖）。
	if !bound && uerr == nil {
		for _, u := range uv.Units {
			if strings.TrimSpace(u.Proj) != proj || strings.TrimSpace(u.Kind) == "agent" {
				continue
			}
			if u.ID == pbc.ID || u.ID == pbcKey || strings.EqualFold(strings.TrimSpace(u.Name), strings.TrimSpace(pbc.Name)) {
				unitID, unitName = u.ID, u.Name
				if v, verr := s.load(r, u.ID); verr == nil {
					if _, has := adLatestVersion(v); has {
						blocked = fmt.Sprintf("交付单元「%s」已有 AD 版本，不覆盖已有单元", u.Name)
					}
				}
				break
			}
		}
	}
	writable := c.can(ActPbc) && c.can(ActAcceptProto)
	switch {
	case bound:
		blocked = fmt.Sprintf("已绑定到交付单元「%s」", nonEmptyOr(unitName, unitID))
	case blocked != "":
	case !writable:
		blocked = "当前会话没有创建/关联单元与写入 AD 的权限"
	default:
		canBind = true
	}
	actions := domain.ADDesignActions{Reason: map[string]string{
		"edit": "这是分阶段设计快照的只读预览；请先显式确认绑定到交付单元",
	}}
	writeJSON(w, http.StatusOK, struct {
		domain.ADDesignWorkbenchView
		Proj          string                 `json:"proj"`
		RunID         string                 `json:"runId"`
		PBCID         string                 `json:"pbcId"`
		PBCName       string                 `json:"pbcName,omitempty"`
		ReadOnly      bool                   `json:"readOnly"`
		Candidate     bool                   `json:"candidate"`
		Bound         bool                   `json:"bound"`
		BoundUnit     string                 `json:"boundUnit,omitempty"`
		BoundUnitName string                 `json:"boundUnitName,omitempty"`
		CanBind       bool                   `json:"canBind"`
		BindBlocked   string                 `json:"bindBlocked,omitempty"`
		Actions       domain.ADDesignActions `json:"actions"`
	}{
		ADDesignWorkbenchView: view,
		Proj:                  proj, RunID: run.Run.RunID, PBCID: pbc.ID, PBCName: pbc.Name,
		ReadOnly: true, Candidate: true, Bound: bound,
		BoundUnit: unitID, BoundUnitName: unitName,
		CanBind: canBind, BindBlocked: blocked, Actions: actions,
	})
	return nil
}

// adOverviewBindRequest 是 POST /api/projects/{id}/ad-overview/bind 的请求体。
type adOverviewBindRequest struct {
	Confirm  bool   `json:"confirm"`
	RunID    string `json:"runId"`
	PBCID    string `json:"pbcId"`
	UnitID   string `json:"unitId"`
	UnitName string `json:"unitName"`
}

// adOverviewBind 显式确认把完成快照里的候选 PBC 绑定成/关联到真实交付单元，
// 并写入该 PBC 的结构草稿（未确认、未授权）。
//
// 明确不做的事：不自动建单元（必须显式调用本接口且 confirm=true）、不覆盖已有
// AD 的单元、不自动确认、不自动授权、不改旧有效 AD。
func (s *Server) adOverviewBind(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	if err := c.require(ActAcceptProto); err != nil {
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
	var in adOverviewBindRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：请求体应为 JSON 对象（confirm / runId / pbcId / unitId / unitName）：%v", errBadRequest, err)
	}
	in.RunID = strings.TrimSpace(in.RunID)
	in.PBCID = strings.TrimSpace(in.PBCID)
	in.UnitID = strings.TrimSpace(in.UnitID)
	in.UnitName = strings.TrimSpace(in.UnitName)
	if !in.Confirm {
		return fmt.Errorf("%w：绑定交付单元需要显式确认（请求体 confirm=true）", errBadRequest)
	}
	if in.PBCID == "" {
		return fmt.Errorf("%w：需要指定要绑定的候选 PBC（pbcId）", errBadRequest)
	}
	if len([]rune(in.UnitName)) > 40 {
		return fmt.Errorf("%w：交付单元名称不得超过 40 字", errBadRequest)
	}
	ctx := r.Context()
	facts, err := s.sharedLog().Load(ctx, store.ADDesignLedger)
	if err != nil {
		return err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	run := adFindDoneSnapshotRun(runs, in.RunID)
	if run == nil {
		return fmt.Errorf("%w：没有可用的完成设计快照（需要 done 且未作废的运行）", errNotFound)
	}
	design := domain.NormalizeADContract(*run.Design)
	pbc := adFindPBC(design, in.PBCID, "")
	if pbc == nil {
		return fmt.Errorf("%w：快照 %s 里没有候选 PBC %s", errNotFound, run.Run.RunID, in.PBCID)
	}
	origin := adBindOrigin(run.Run.RunID, pbc.ID)
	isMacroSnapshot := run.Run.Mode == domain.ADDesignModeMacro ||
		(len(design.Aggregates) == 0 && len(design.Tables) == 0 && len(design.APIs) == 0 && len(design.Components) == 0)

	s.unitRegistryMu.Lock()
	registryLocked := true
	unlockRegistry := func() {
		if registryLocked {
			registryLocked = false
			s.unitRegistryMu.Unlock()
		}
	}
	defer unlockRegistry()

	// 幂等：同一运行同一 PBC 已经绑定过且单元仍在，直接回执，不重复写事实。
	// 宏观战略快照绑定不写入 AD 1.0.1 草稿，因此无论该单元当前是否已有 AD 版本，只要绑定事实与单元均有效即幂等回执。
	bindings := store.ProjectADDesignBindings(facts, proj)
	if prev, exists := bindings[store.ADDesignBindingKey(run.Run.RunID, pbc.ID)]; exists {
		uv, uerr := s.loadUnits(ctx)
		if uerr == nil {
			for _, u := range uv.Units {
				if u.ID != prev.UnitID {
					continue
				}
				var (
					adVer string
					ver   domain.Version
					view  *store.View
				)
				if v, verr := s.load(r, u.ID); verr == nil {
					view = v
					if latestVer, has := adLatestVersion(v); has {
						adVer, ver = latestVer.V, latestVer
					}
				}
				writeJSON(w, http.StatusOK, adBindResponse(proj, run.Run.RunID, pbc, u, adVer, ver, view, isMacroSnapshot && adVer == "", true))
				return nil
			}
		}
	}

	uv, err := s.loadUnits(ctx)
	if err != nil {
		return err
	}
	var unit store.Unit
	found := false
	if in.UnitID != "" {
		for _, u := range uv.Units {
			if u.ID == in.UnitID {
				unit, found = u, true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w：交付单元 %s 不存在", errNotFound, in.UnitID)
		}
	} else {
		for _, u := range uv.Units {
			if strings.TrimSpace(u.Proj) != proj || strings.TrimSpace(u.Kind) == "agent" {
				continue
			}
			if u.ID == pbc.ID || strings.TrimSpace(u.ID) == in.PBCID ||
				strings.EqualFold(strings.TrimSpace(u.Name), strings.TrimSpace(pbc.Name)) ||
				strings.EqualFold(strings.TrimSpace(u.Name), in.UnitName) && in.UnitName != "" {
				unit, found = u, true
				break
			}
		}
	}
	if found {
		if strings.TrimSpace(unit.Proj) != proj || strings.TrimSpace(unit.Kind) == "agent" {
			return fmt.Errorf("%w：单元 %s 不属于本项目或不是 PBC 单元", errBadRequest, unit.ID)
		}
		// 已有 AD 的单元不能被覆盖；若那一版就是本次显式绑定写的，按幂等回执。
		v, err := s.load(r, unit.ID)
		if err != nil {
			return err
		}
		if ver, has := adLatestVersion(v); has {
			if ver.Structured != nil && strings.TrimSpace(ver.Structured.ExtractedFrom) == origin {
				if err := s.appendADBindFact(ctx, c, proj, run.Run.RunID, *pbc, unit, ver.V); err != nil {
					return err
				}
				writeJSON(w, http.StatusOK, adBindResponse(proj, run.Run.RunID, pbc, unit, ver.V, ver, v, false, true))
				return nil
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": fmt.Sprintf("交付单元「%s」已有 AD 版本 %s，不覆盖已有单元", unit.Name, ver.V),
				"code":  "UNIT_AD_EXISTS",
				"unit":  unit.ID,
			})
			return nil
		}
	} else {
		// 显式确认后创建新的交付单元（PBC 构成）。
		name := in.UnitName
		if name == "" {
			name = strings.TrimSpace(pbc.Name)
		}
		if name == "" {
			name = pbc.ID
		}
		if utf8.RuneCountInString(name) > 40 {
			name = strings.TrimSpace(string([]rune(name)[:40]))
		}
		id := adBindUnitID(proj, run.Run.RunID, pbc.ID, uv)
		if id == "" {
			return fmt.Errorf("无法为候选 PBC %s 生成可用的交付单元编号", pbc.ID)
		}
		unit, err = s.createBindUnit(ctx, c, uv, proj, id, name, strings.TrimSpace(pbc.Responsibility))
		if err != nil {
			return err
		}
	}

	createdNewUnit := !found
	// 宏观战略快照（仅 A+B）：只创建/关联交付单元并持久化绑定关系（FactADDesignPBCBound），
	// 不向单元账本写入半截 AD 1.0.1 骨架草稿；等补齐 PRD / AT（及可选原型）后再生成首版完整详细 AD 1.0.1。
	if isMacroSnapshot {
		if err := s.appendADBindFact(ctx, c, proj, run.Run.RunID, *pbc, unit, ""); err != nil {
			return err
		}
		unlockRegistry()
		out := adBindResponse(proj, run.Run.RunID, pbc, unit, "", domain.Version{}, nil, true, false)
		if createdNewUnit {
			if syncRes, repoErr := s.provisionUnitDefaultGitLab(ctx, unit, c.Role.String()); repoErr != nil {
				out["repoError"] = repoErr.Error()
			} else if syncRes != nil {
				out["repo"] = syncRes.Repo
				out["repoSync"] = syncRes
			}
		}
		writeJSON(w, http.StatusCreated, out)
		return nil
	}

	scoped, ok := domain.ScopeADContractToPBC(design, pbc.ID)
	if !ok {
		return fmt.Errorf("%w：无法裁剪候选 PBC %s 的结构草稿", errBadRequest, pbc.ID)
	}
	scoped = domain.NormalizeADContract(scoped)
	scoped.Confirmed = false
	scoped.ConfirmedBy, scoped.ConfirmedAt = "", ""
	// 保留追溯来源：这份草稿来自哪个运行、哪个候选 PBC。
	scoped.ExtractedFrom = origin
	scoped = domain.StampADSchemaVersion(scoped)

	v, err := s.load(r, unit.ID)
	if err != nil {
		return err
	}
	curV := ""
	if latest, has := adLatestVersion(v); has {
		if latest.Structured != nil && strings.TrimSpace(latest.Structured.ExtractedFrom) == origin {
			if err := s.appendADBindFact(ctx, c, proj, run.Run.RunID, *pbc, unit, latest.V); err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, adBindResponse(proj, run.Run.RunID, pbc, unit, latest.V, latest, v, false, true))
			return nil
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": fmt.Sprintf("交付单元「%s」已有 AD 版本 %s，不覆盖已有单元", unit.Name, latest.V),
			"code":  "UNIT_AD_EXISTS",
			"unit":  unit.ID,
		})
		return nil
	}
	nv, err := domain.NextVersion(curV)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	bindNote := fmt.Sprintf("显式确认绑定自分阶段设计快照 %s 的候选 PBC %s（未确认、未授权）", run.Run.RunID, pbc.ID)
	stamp := nowStamp()
	projName := ""
	if pv, perr := s.loadProjects(ctx); perr == nil {
		for _, pr := range pv.Projects {
			if pr.ID == proj {
				projName = pr.Name
				break
			}
		}
	}
	bindMD := domain.RenderADMarkdown(scoped, domain.ADMarkdownMeta{
		ProjectID:   proj,
		ProjectName: projName,
		UnitID:      unit.ID,
		UnitName:    unit.Name,
		Version:     nv,
		StageScope:  scoped.StageScope,
		RunID:       run.Run.RunID,
		By:          c.Role.String(),
		At:          stamp,
	})
	ver := domain.Version{
		T: domain.AD, V: nv, At: stamp, By: c.Role.String(),
		Source: domain.SourceManual, DF: domain.DeriveRefs(domain.AD, latest), St: domain.StDraft,
		Note:       bindNote,
		MD:         bindMD,
		Structured: &scoped,
	}
	if _, err := s.Log.Append(ctx, unit.ID, store.FactArtifactDrafted, c.Role.String(), ver,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "单元账本已更新，请刷新后重试绑定", "code": "AD_BIND_CONFLICT", "retryable": true,
			})
			return nil
		}
		return err
	}
	s.publish(unit.ID, "artifact.drafted", map[string]any{"artifact": string(domain.AD), "version": nv})
	if err := s.appendADBindFact(ctx, c, proj, run.Run.RunID, *pbc, unit, nv); err != nil {
		return err
	}
	unlockRegistry()
	out := adBindResponse(proj, run.Run.RunID, pbc, unit, nv, ver, nil, false, false)
	if createdNewUnit {
		if syncRes, repoErr := s.provisionUnitDefaultGitLab(ctx, unit, c.Role.String()); repoErr != nil {
			out["repoError"] = repoErr.Error()
		} else if syncRes != nil {
			out["repo"] = syncRes.Repo
			out["repoSync"] = syncRes
		}
	} else {
		s.TriggerDefaultGitLabDocSync(unit.ID, c.Role.String(), fmt.Sprintf("同步绑定 AD %s（%s）", nv, run.Run.RunID))
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

func adBindResponse(proj, runID string, pbc *domain.ADPBC, unit store.Unit, adVersion string,
	ver domain.Version, view *store.View, macroBound, already bool) map[string]any {
	auths := 0
	if view != nil {
		auths = view.ADAuthorizations().Writes()
	}
	stageScope := ""
	isMacro := false
	if ver.Structured != nil {
		stageScope = strings.TrimSpace(ver.Structured.StageScope)
		isMacro = ver.Structured.IsMacroSkeleton()
	}
	etag := ""
	if strings.TrimSpace(adVersion) != "" {
		etag = adStructureETag(ver, auths)
	}
	return map[string]any{
		"proj": proj, "runId": runID, "pbcId": pbc.ID, "pbcName": pbc.Name,
		"unitId": unit.ID, "unitName": unit.Name, "unitKind": unit.Kind,
		"adVersion": adVersion, "version": adVersion,
		"source": domain.ADProjectSourceDesignDraft, "origin": adBindOrigin(runID, pbc.ID),
		"stageScope": stageScope, "isMacroSkeleton": isMacro, "macroBound": macroBound,
		"confirmed": false, "authorized": false, "alreadyBound": already,
		"etag": etag,
	}
}

func (s *Server) appendADBindFact(ctx context.Context, c reqCtx, proj, runID string,
	pbc domain.ADPBC, unit store.Unit, adVersion string) error {
	payload := store.ADDesignBinding{
		ProjectID: proj, RunID: runID, PBCID: pbc.ID, PBCName: pbc.Name,
		UnitID: unit.ID, UnitName: unit.Name, ADVersion: adVersion,
		By: c.Role.String(), At: nowStamp(),
	}
	opID := fmt.Sprintf("%s/bound/%s", runID, pbc.ID)
	if _, err := s.sharedLog().AppendOp(ctx, store.ADDesignLedger, opID,
		store.FactADDesignPBCBound, c.Role.String(), payload); err != nil {
		return err
	}
	s.publish(store.ADDesignLedger, store.FactADDesignPBCBound, map[string]any{
		"proj": proj, "runId": runID, "pbcId": pbc.ID, "unitId": unit.ID,
	})
	return nil
}

// adBindUnitID 为绑定生成稳定且可用的 PBC 单元编号：pbc- + 短哈希。
// 已被占用的编号追加序号，长度保持在 unitIDRe 的 2–24 位以内。
func adBindUnitID(proj, runID, pbcID string, uv *store.UnitsView) string {
	base := "pbc-" + shortHash(proj + "|" + runID + "|" + pbcID)[:8]
	taken := map[string]bool{}
	if uv != nil {
		for _, u := range uv.Units {
			taken[u.ID] = true
		}
		for id := range uv.Removed {
			taken[id] = true
		}
	}
	for i := 1; i < 100; i++ {
		id := base
		if i > 1 {
			id = fmt.Sprintf("%s-%d", base, i)
		}
		if !taken[id] && unitIDRe.MatchString(id) {
			return id
		}
	}
	return ""
}

// createBindUnit 在已持有 unitRegistryMu 的前提下登记新 PBC 单元。
// 与 createUnit 同一账本形状：units 账本登记 + 单元轨迹 unit.created。
func (s *Server) createBindUnit(ctx context.Context, c reqCtx, uv *store.UnitsView,
	proj, id, name, responsibility string) (store.Unit, error) {
	for _, u := range uv.Units {
		if strings.TrimSpace(u.Proj) == proj && strings.TrimSpace(u.Kind) == domain.KindPBC.String() &&
			strings.EqualFold(strings.TrimSpace(u.Name), name) {
			return store.Unit{}, fmt.Errorf("%w：项目中已存在同名 PBC「%s」，请选择已有单元或更换名称", errBadRequest, u.Name)
		}
		if u.ID == id {
			return store.Unit{}, fmt.Errorf("%w：单元 %s 已存在", errBadRequest, id)
		}
	}
	unit := store.Unit{
		ID: id, Name: name, Code: "PBC-" + strings.ToUpper(id), Kind: domain.KindPBC.String(),
		Proj: proj, Responsibility: responsibility,
	}
	var record store.Fact
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
			if uv, err = s.loadUnits(ctx); err != nil {
				return store.Unit{}, err
			}
		}
		record, err = s.sharedLog().Append(ctx, unitsLog, store.FactUnitCreated, c.Role.String(), unit,
			store.AppendCondition{AfterSeq: uv.Seq})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			break
		}
	}
	if err != nil {
		return store.Unit{}, err
	}
	if _, err := s.Log.Append(ctx, id, store.FactUnitCreated, c.Role.String(), map[string]any{
		"name": name, "kind": domain.KindPBC.String(), "registrySeq": record.Seq,
	}); err != nil {
		slog.Warn("绑定单元登记已落账，单元轨迹未记录登记", "unit", id, "registrySeq", record.Seq, "err", err)
	}
	s.publish(id, "unit.created", map[string]any{"id": id})
	return unit, nil
}
