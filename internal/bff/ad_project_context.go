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
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return domain.ADProjectOverview{}, nil, err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return domain.ADProjectOverview{}, nil, err
	}
	doneRun := adFindDoneSnapshotRun(runs, "")
	bindings := store.ProjectADDesignBindings(facts, proj)
	activeUnits := map[string]store.Unit{}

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
		activeUnits[u.ID] = u
		// 存在宏观完成快照时跳过存量纯 macro_skeleton 骨架单元，统一由宏观快照承载并回填绑定单元信息，
		// 避免老数据在总览冒出「1 阻断（AD_MACRO_SKELETON_INCOMPLETE）」与「1.0.1 草稿」噪音。
		in, ok, err := s.adProjectUnitInput(r, u, doneRun != nil)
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
	//   - 尚无任何单元详细 AD：完整复用该快照；
	//   - 已有部分 PBC 产出真实单元 AD：保留这些单元的输入，同时把快照里尚未被真实单元 AD 覆盖的
	//     其余 PBC（含已绑定但尚未生成详细 AD 的单元）继续并入总览，避免关系图与其余 PBC 消失（#IL53N2）。
	if doneRun != nil {
		if len(inputs) == 0 {
			if in, ok := adDesignSnapshotInputFromRun(doneRun); ok {
				inputs = append(inputs, in)
			}
		} else {
			covered := adCoveredSnapshotPBCs(doneRun, bindings, unitHasAD)
			if in, ok := adRemainingDesignSnapshotInput(doneRun, covered, existingSeqIDs); ok {
				inputs = append(inputs, in)
			}
		}
	}
	out := domain.BuildADProjectOverview(inputs)
	// 分阶段设计快照没有单元作用域：优先按独立持久化的 FactADDesignPBCBound 绑定记录回填活跃单元
	// （支持自定义单元名），再按 PBC ID 或名称兜底匹配；对不上则保持不可下钻，不编造单元。
	for i := range out.PBCs {
		if out.PBCs[i].Source != domain.ADProjectSourceDesignDraft || out.PBCs[i].Unit != "" {
			continue
		}
		if doneRun != nil {
			if b, ok := bindings[store.ADDesignBindingKey(doneRun.Run.RunID, out.PBCs[i].ID)]; ok {
				if u, active := activeUnits[strings.TrimSpace(b.UnitID)]; active {
					out.PBCs[i].Unit = u.ID
					out.PBCs[i].UnitName = nonEmptyOr(u.Name, b.UnitName)
					continue
				}
			}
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
