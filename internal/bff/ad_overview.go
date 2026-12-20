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
	if brd != nil {
		if latest := brd.Latest(); latest != nil {
			curVersion = latest.V
			curDigest = domain.ADBRDDigest(latest.Text)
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

	// 分阶段设计快照没有单元作用域：先按绑定事实、再按 PBC ID 或名称对上项目内
	// 交付单元；对不上就保持不可下钻，不编一个单元。
	candidates := []adOverviewCandidate{}
	if len(out.Sources) == 1 && out.Sources[0].Source == domain.ADProjectSourceDesignDraft {
		runID := strings.TrimSpace(out.Sources[0].Version)
		writableBind := c.can(ActPbc) && c.can(ActAcceptProto)
		for i := range out.PBCs {
			card := &out.PBCs[i]
			cand := adOverviewCandidate{
				Key: card.Key, PBCID: card.ID, PBCName: card.Name, RunID: runID,
				Source: domain.ADProjectSourceDesignDraft, ReadOnly: true, CanPreview: true,
			}
			if b, ok := bindings[store.ADDesignBindingKey(runID, card.ID)]; ok {
				cand.Bound = true
				cand.UnitID, cand.UnitName = b.UnitID, b.UnitName
				card.Unit, card.UnitName = b.UnitID, b.UnitName
				cand.BindBlocked = fmt.Sprintf("已绑定到交付单元「%s」", nonEmptyOr(b.UnitName, b.UnitID))
			} else {
				// 对已有同名/同 ID 的交付单元：只关联，不覆盖已有 AD。
				for _, u := range units {
					if strings.TrimSpace(u.Proj) != proj || strings.TrimSpace(u.Kind) == "agent" {
						continue
					}
					if card.ID == u.ID || card.Name == u.Name {
						card.Unit = u.ID
						card.UnitName = u.Name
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
			candidates = append(candidates, cand)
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
	actions := domain.ADDesignRunActionsFor(designRun, writableRun, modelReady, workerEnabled, curVersion)

	writeJSON(w, http.StatusOK, map[string]any{
		"proj": proj, "overview": out,
		"designRun":  designRun,
		"runs":       runList,
		"actions":    actions,
		"candidates": candidates,
		"brd": map[string]any{
			"version": curVersion, "digest": curDigest,
			"changed": designRun.BRDChanged,
		},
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
