package bff

import (
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// buildADProjectOverview 是 GET /api/projects/{id}/ad-overview 与 PBC AD 下钻上下文
// 共用的项目级聚合入口（Gitee #IL4IG5）：只选来源、拼装，规则仍由 internal/domain 给出。
func (s *Server) buildADProjectOverview(r *http.Request, proj string) (domain.ADProjectOverview, []store.Unit, error) {
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return domain.ADProjectOverview{}, nil, err
	}
	inputs := []domain.ADProjectUnitInput{}
	unitHasAD := map[string]store.Unit{}
	existingSeqIDs := map[string]bool{}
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
			return domain.ADProjectOverview{}, nil, err
		}
		if ok {
			inputs = append(inputs, in)
			unitHasAD[u.ID] = u
			for _, seq := range in.View.Sequences.System {
				if id := strings.TrimSpace(seq.ID); id != "" {
					existingSeqIDs[id] = true
				}
			}
		}
	}
	// 当项目存在最近一次 done 且未作废的分阶段设计快照时：
	//   - 尚无任何单元 AD：完整退回该快照；
	//   - 已有部分候选 PBC 绑定为真实交付单元：保留已绑定单元的草稿输入，同时把快照里
	//     尚未绑定/覆盖的其余候选 PBC 继续并入总览，避免绑定第一个 PBC 后其余候选与
	//     系统关系图瞬间消失（#IL53N2）；全部绑定完成后不再附加 design_draft 来源。
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return domain.ADProjectOverview{}, nil, err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return domain.ADProjectOverview{}, nil, err
	}
	if doneRun := adFindDoneSnapshotRun(runs, ""); doneRun != nil {
		if len(inputs) == 0 {
			if in, ok := adDesignSnapshotInputFromRun(doneRun); ok {
				inputs = append(inputs, in)
			}
		} else {
			bindings := store.ProjectADDesignBindings(facts, proj)
			covered := adCoveredSnapshotPBCs(doneRun, bindings, unitHasAD)
			if in, ok := adRemainingDesignSnapshotInput(doneRun, covered, existingSeqIDs); ok {
				inputs = append(inputs, in)
			}
		}
	}
	out := domain.BuildADProjectOverview(inputs)
	// 分阶段设计快照没有单元作用域：按 PBC ID 或名称对上项目内交付单元，
	// 这样卡片仍能点进去看该单元的 PBC AD；对不上就保持不可下钻，不编一个单元。
	for i := range out.PBCs {
		if out.PBCs[i].Source != domain.ADProjectSourceDesignDraft || out.PBCs[i].Unit != "" {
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
	return out, uv.Units, nil
}
