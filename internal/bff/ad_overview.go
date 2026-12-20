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
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	inputs := []domain.ADProjectUnitInput{}
	for _, u := range uv.Units {
		if strings.TrimSpace(u.Proj) != proj {
			continue
		}
		// Agent 单元没有 PBC AD 契约；只汇总 PBC / hybrid 单元。
		if strings.TrimSpace(u.Kind) == "agent" {
			continue
		}
		in, ok, err := s.adProjectUnitInput(r, u)
		if err != nil {
			return err
		}
		if ok {
			inputs = append(inputs, in)
		}
	}
	if len(inputs) == 0 {
		if in, ok, err := s.adProjectDesignSnapshotInput(r, proj); err != nil {
			return err
		} else if ok {
			inputs = append(inputs, in)
		}
	}
	out := domain.BuildADProjectOverview(inputs)
	// 分阶段设计快照没有单元作用域：按 PBC ID 或名称对上项目内交付单元，
	// 这样卡片仍能点进去看该单元的 PBC AD；对不上就保持不可下钻，不编一个单元。
	if len(inputs) == 1 && inputs[0].Source == domain.ADProjectSourceDesignDraft {
		for i := range out.PBCs {
			if out.PBCs[i].Unit != "" {
				continue
			}
			for _, u := range uv.Units {
				if strings.TrimSpace(u.Proj) != proj || strings.TrimSpace(u.Kind) == "agent" {
					continue
				}
				if out.PBCs[i].ID == u.ID || out.PBCs[i].Name == u.Name {
					out.PBCs[i].Unit = u.ID
					out.PBCs[i].UnitName = u.Name
					break
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"proj": proj, "overview": out,
	})
	return nil
}

// adProjectUnitInput 把一个单元的最新 AD 读成整体 AD 的输入。
// 只收结构化契约（已确认结构或落账草稿）；纯 Markdown 预填不算「单元结构」。
func (s *Server) adProjectUnitInput(r *http.Request, u store.Unit) (domain.ADProjectUnitInput, bool, error) {
	v, err := s.load(r, u.ID)
	if err != nil {
		return domain.ADProjectUnitInput{}, false, err
	}
	ver, ok := adLatestVersion(v)
	if !ok {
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

// adProjectDesignSnapshotInput 取项目最近一次 done 且未作废的分阶段设计运行的
// design 快照，作为「还没有任何单元结构」时的只读草案来源。
func (s *Server) adProjectDesignSnapshotInput(r *http.Request, proj string) (domain.ADProjectUnitInput, bool, error) {
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return domain.ADProjectUnitInput{}, false, err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return domain.ADProjectUnitInput{}, false, err
	}
	for i := len(runs.Runs) - 1; i >= 0; i-- {
		rv := runs.Runs[i]
		if rv.State != domain.ADDesignStateDone || rv.Voided || rv.Design == nil {
			continue
		}
		design := domain.NormalizeADContract(*rv.Design)
		ver := domain.Version{T: domain.AD, V: rv.Run.RunID, Source: domain.SourceManual, Structured: &design}
		view, ok := domain.BuildADDesignWorkbenchView("", ver, []domain.Version{ver}, nil, nil, nil)
		if !ok {
			continue
		}
		return domain.ADProjectUnitInput{
			Unit: "", UnitName: "", View: view,
			Source: domain.ADProjectSourceDesignDraft, Version: rv.Run.RunID,
			Confirmed: false, Authorized: false,
			Authority: view.Authority, AuthorityText: view.AuthorityText, Reason: view.Reason,
		}, true, nil
	}
	return domain.ADProjectUnitInput{}, false, nil
}
