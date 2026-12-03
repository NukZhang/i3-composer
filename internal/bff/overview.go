package bff

import (
	"fmt"
	"net/http"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 US-002「项目概览」的只读出口（#140）：
//
//	GET /api/projects/{id}/overview
//
// 它回答「重新进入项目后，下一步该做什么」：五类制品齐不齐、当前 Backlog 版本、
// 最近一次执行状态、以及唯一的主操作。判断全在 domain（纯函数），这里只负责装配
// 各账本的投影——不产生事实，也不留副作用（宪法 I）。越权沿用会话鉴权：
// 项目不存在时 404，账本不留痕。

// overviewArtifact 是概览里单类制品的展示形态（带中文名，省得前端再映射一份）。
type overviewArtifact struct {
	T     string `json:"t"`
	Name  string `json:"name"`
	V     string `json:"v,omitempty"`
	St    string `json:"st"`
	Ready bool   `json:"ready"`
}

// overviewUnit 是概览里单个单元的摘要。
type overviewUnit struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Kind      string             `json:"kind"`
	Head      string             `json:"head,omitempty"`
	Tag       string             `json:"tag,omitempty"`
	Artifacts []overviewArtifact `json:"artifacts"`
	Missing   []string           `json:"missing"`
	Backlog   string             `json:"backlog,omitempty"`
	LastRun   string             `json:"lastRun,omitempty"`
}

// overviewView 是 /api/projects/{id}/overview 的响应体。
type overviewView struct {
	Project  overviewProject `json:"project"`
	BRD      *overviewBRD    `json:"brd"`
	Units    []overviewUnit  `json:"units"`
	NextStep domain.NextStep `json:"nextStep"`
	Counts   map[string]int  `json:"counts"`
}

type overviewProject struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner,omitempty"`
}

type overviewBRD struct {
	V    string `json:"v"`
	File string `json:"file"`
}

// projectOverview 汇总项目下所有单元的制品状态，给出唯一下一步。
func (s *Server) projectOverview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj := r.PathValue("id")

	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var row *store.ProjectRow
	for i := range pv.Projects {
		if pv.Projects[i].ID == proj {
			row = &pv.Projects[i]
			break
		}
	}
	if row == nil {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}

	// BRD 版本线在 units 账本里，项目日志只存「挂了哪份 BRD」。
	// 这里按项目重放一次，与 /api/projects 保持同一口径——否则概览会把
	// 已经写了 BRD 的项目报成「还没有 BRD」，下一步也就永远停在 create_brd。
	if facts, err := s.sharedLog().Load(r.Context(), unitsLog); err == nil {
		if brd, err := store.ProjectBRD(facts, proj); err == nil && len(brd.Vers) > 0 {
			row.BRD = &store.ProjectBRDRef{V: brd.V, File: row.Name + " · 需求说明书", At: brd.At}
		}
	}

	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}

	units := make([]overviewUnit, 0)
	// domain 判断用的单元摘要（比展示形态少中文名与大数组）。
	dunits := make([]domain.UnitOverview, 0)
	for _, u := range uv.Units {
		if u.Proj != proj {
			continue
		}
		v, err := s.load(r, u.ID)
		if err != nil {
			return err
		}

		states := domain.ArtifactReadiness(v.Versions)
		artifacts := make([]overviewArtifact, 0, len(states))
		for _, st := range states {
			artifacts = append(artifacts, overviewArtifact{
				T: string(st.T), Name: domain.ArtifactCN(st.T), V: st.V, St: st.St, Ready: st.Ready,
			})
		}
		missing := domain.MissingArtifacts(states)
		missStr := make([]string, 0, len(missing))
		for _, m := range missing {
			missStr = append(missStr, string(m))
		}

		var head, tag string
		if len(v.Commits) > 0 {
			head = v.Commits[0].No
			tag = v.Commits[0].Tag
		}

		// 当前 Backlog 版本：就绪名单里 Backlog 那一项的版本号。
		var backlog string
		for _, st := range states {
			if st.T == domain.Backlog && st.Ready {
				backlog = st.V
			}
		}

		units = append(units, overviewUnit{
			ID: u.ID, Name: u.Name, Kind: u.Kind, Head: head, Tag: tag,
			Artifacts: artifacts, Missing: missStr, Backlog: backlog,
			LastRun: lastRunLabel(v),
		})
		dunits = append(dunits, domain.UnitOverview{
			ID: u.ID, Name: u.Name, Kind: u.Kind, Head: head, Tag: tag,
			Missing: missing, Backlog: backlog, LastRun: lastRunLabel(v),
		})
	}

	// 是否已发布过批次：共享 releases 账本里带本项目 Proj 的批次存在即可。
	hasRelease := false
	if rel, err := s.loadReleases(r.Context()); err == nil {
		for _, b := range rel.Batches {
			if b.Proj == proj {
				hasRelease = true
				break
			}
		}
	}

	view := overviewView{
		Project: overviewProject{ID: row.ID, Name: row.Name, Owner: row.Owner},
		Units:   units,
		Counts: map[string]int{
			"units":     len(units),
			"artifacts": len(domain.OverviewArtifacts),
			"ready":     countReady(dunits),
			"missing":   countMissing(dunits),
		},
	}
	if row.BRD != nil {
		view.BRD = &overviewBRD{V: row.BRD.V, File: row.BRD.File}
	}
	// 空项目（无 BRD、无单元）也会得到 create_brd，页面据此展示空态入口而非空白。
	view.NextStep = domain.ComputeNextStep(row.BRD != nil, dunits, hasRelease)

	writeJSON(w, http.StatusOK, view)
	return nil
}

// lastRunLabel 把最近一次执行折成一句粗状态：看 HEAD 提交上的测试与部署。
// 没有提交就说「未发起」——这是如实反映，不是伪造进度（宪法 II）。
func lastRunLabel(v *store.View) string {
	if len(v.Commits) == 0 {
		return "未发起"
	}
	if v.Test != nil {
		// TestResult 的记录本身代表「真跑过一次」：Pass==Total 才算通过，否则就是没全过。
		if v.Test.Pass == v.Test.Total && v.Test.Total > 0 {
			return fmt.Sprintf("测试通过 %d/%d", v.Test.Pass, v.Test.Total)
		}
		return fmt.Sprintf("测试未全过 %d/%d", v.Test.Pass, v.Test.Total)
	}
	if len(v.Deploys) > 0 {
		return "已部署"
	}
	return "已提交待执行"
}

func countReady(units []domain.UnitOverview) int {
	n := 0
	for _, u := range units {
		for _, a := range domain.OverviewArtifacts {
			ready := true
			for _, m := range u.Missing {
				if m == a {
					ready = false
					break
				}
			}
			if ready {
				n++
			}
		}
	}
	return n
}

func countMissing(units []domain.UnitOverview) int {
	n := 0
	for _, u := range units {
		n += len(u.Missing)
	}
	return n
}
