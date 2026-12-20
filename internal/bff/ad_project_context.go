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
		}
	}
	if len(inputs) == 0 {
		if in, ok, err := s.adProjectDesignSnapshotInput(r, proj); err != nil {
			return domain.ADProjectOverview{}, nil, err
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
	return out, uv.Units, nil
}
