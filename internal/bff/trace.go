package bff

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是只读「轨迹」出口（#135）：
//
//	GET /api/units/{id}/trace?limit=&sinceSeq=
//	GET /api/projects/{id}/trace?limit=&sinceSeq=
//
// 它把账本读成「线路 + 站点」，数据全部来自 store.MergeTrace——这个 handler
// 只负责挑哪几本账、补线路名字。越权沿用会话鉴权：单元不存在 / 不属于该项目时 404，
// 不留任何事实（宪法 I 的只读语义）。

// traceMaxDefault 是一次返回的站点上限：与 /api/facts 只取最近 60 条同理，
// 不把整本账一次吐给页面。
const traceMaxDefault = 200

func traceParams(r *http.Request) (limit, sinceSeq int) {
	limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = traceMaxDefault
	}
	sinceSeq, _ = strconv.Atoi(r.URL.Query().Get("sinceSeq"))
	return limit, sinceSeq
}

// unitTrace 是单个单元的轨迹：只读这个单元自己的账本。
func (s *Server) unitTrace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	id := r.PathValue("id")
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	var u store.Unit
	found := false
	for _, x := range uv.Units {
		if x.ID == id {
			u, found = x, true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w：单元 %s 不存在", errNotFound, id)
	}
	facts, err := s.Log.Load(r.Context(), id)
	if err != nil {
		return err
	}
	limit, sinceSeq := traceParams(r)
	line := store.TraceLine{ID: u.ID, Name: u.Name, Kind: u.Kind, Proj: u.Proj, AgentID: u.AgentID}
	view, err := store.MergeTrace([]store.TraceLine{line},
		[]store.TraceLedger{{Line: u.ID, Facts: facts}}, limit, sinceSeq)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, view)
	return nil
}

// projectTrace 是项目级轨迹：合并项目下每个单元的账本、单元登记、以及共享的 releases 账本。
//
// 单元账本各写各的，批次在共享 releases 账本——单看一本都是断的。
// 这里按 ReleaseUnit.Tag 把批次与前面对应单元的 tag 站点连起来（#135 目标 5）。
func (s *Server) projectTrace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	exists := false
	for _, p := range pv.Projects {
		if p.ID == proj {
			exists = true
			break
		}
	}
	if !exists {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	var lines []store.TraceLine
	var ledgers []store.TraceLedger
	for _, u := range uv.Units {
		if u.Proj != proj {
			continue
		}
		facts, err := s.Log.Load(r.Context(), u.ID)
		if err != nil {
			return err
		}
		lines = append(lines, store.TraceLine{ID: u.ID, Name: u.Name, Kind: u.Kind, Proj: u.Proj, AgentID: u.AgentID})
		ledgers = append(ledgers, store.TraceLedger{Line: u.ID, Facts: facts})
	}
	// releases 是项目级资产、落在共享账本上；把它作为一条「发布」线路并入。
	rel, err := s.sharedLog().Load(r.Context(), releasesLog)
	if err != nil {
		return err
	}
	if len(rel) > 0 {
		lines = append(lines, store.TraceLine{ID: releasesLog, Name: "发布编排", Kind: "release", Proj: proj})
		ledgers = append(ledgers, store.TraceLedger{Line: releasesLog, Facts: rel})
	}
	limit, sinceSeq := traceParams(r)
	view, err := store.MergeTrace(lines, ledgers, limit, sinceSeq)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, view)
	return nil
}
