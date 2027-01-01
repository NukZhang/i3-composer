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
	V                string `json:"v"`
	File             string `json:"file"`
	ConfirmedVersion string `json:"confirmedVersion,omitempty"`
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

	// 项目登记只存摘要，是否已确认由 BRD 版本线决定。
	brd, err := s.loadBRD(r.Context(), proj)
	if err != nil {
		return err
	}
	if brd.Latest() != nil {
		row.BRD = &store.ProjectBRDRef{V: brd.V, File: row.Name + " · 需求说明书", At: brd.At}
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
		v, err := s.Log.LoadUnitSummary(r.Context(), u.ID)
		if err != nil {
			return err
		}

		states := v.Artifacts
		artifacts := make([]overviewArtifact, 0, len(states))
		for _, st := range states {
			artifacts = append(artifacts, overviewArtifact{
				T: string(st.T), Name: domain.ArtifactCN(st.T), V: st.V, St: st.St, Ready: st.Ready,
			})
		}
		missing := v.MissingArtifacts
		missStr := make([]string, 0, len(missing))
		for _, m := range missing {
			missStr = append(missStr, string(m))
		}

		head, tag, backlog := v.Head, v.HeadTag, v.BacklogVersion
		units = append(units, overviewUnit{
			ID: u.ID, Name: u.Name, Kind: u.Kind, Head: head, Tag: tag,
			Artifacts: artifacts, Missing: missStr, Backlog: backlog,
			LastRun: v.LastRunLabel,
		})
		dunits = append(dunits, domain.UnitOverview{
			ID: u.ID, Name: u.Name, Kind: u.Kind, Head: head, Tag: tag,
			Missing: missing, Backlog: backlog, LastRun: v.LastRunLabel,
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
		view.BRD = &overviewBRD{V: row.BRD.V, File: row.BRD.File, ConfirmedVersion: brd.ConfirmedVersion}
	}
	view.NextStep = domain.ComputeNextStep(row.BRD != nil, brd.ConfirmedVersion != "", dunits, hasRelease)

	writeJSON(w, http.StatusOK, view)
	return nil
}

func lastRunLabel(v *store.View) string { return store.LastRunLabel(v) }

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
