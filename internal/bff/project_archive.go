package bff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 项目 / 工作空间的归档与演示数据清理（#231）。
//
// 账本只追加：归档是一条事实，原有 project.created / unit.removed 历史一条不动。
// 默认列表与侧栏不显示已归档项，?archived=1 时才带出来，供「恢复」入口使用。

// archiveReason 读取可选的归档原因；空请求体等于没写原因。
func archiveReason(w http.ResponseWriter, r *http.Request) (string, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	if err != nil {
		return "", fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if len(raw) == 0 {
		return "", nil
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("%w：%v", errBadRequest, err)
	}
	return in.Reason, nil
}

func (s *Server) archiveProject(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.setProjectArchived(w, r, c, true)
}

func (s *Server) restoreProject(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.setProjectArchived(w, r, c, false)
}

func (s *Server) setProjectArchived(w http.ResponseWriter, r *http.Request, c reqCtx, archived bool) error {
	if err := Require(c.Role, ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	reason, err := archiveReason(w, r)
	if err != nil {
		return err
	}
	for range 8 {
		facts, err := s.Log.Load(r.Context(), projectsLog)
		if err != nil {
			return err
		}
		pv, err := store.ProjectProjects(facts)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(pv.Projects, func(p store.ProjectRow) bool { return p.ID == id })
		if i < 0 {
			return fmt.Errorf("%w：项目 %s 不存在", errNotFound, id)
		}
		if pv.Projects[i].Archived == archived {
			// 幂等：重复点归档/恢复不重复落事实。
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "archived": archived, "archivedAt": pv.Projects[i].ArchivedAt})
			return nil
		}
		typ := store.FactProjectArchived
		if !archived {
			typ = store.FactProjectRestored
		}
		at := time.Now().UTC().Format(time.RFC3339)
		payload := map[string]any{"id": id, "by": c.Role.String(), "at": at}
		if archived && reason != "" {
			payload["reason"] = reason
		}
		_, err = s.Log.Append(r.Context(), projectsLog, typ, c.Role.String(), payload,
			store.AppendCondition{AfterSeq: pv.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		s.publish("projects", typ, map[string]any{"id": id, "archived": archived})
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "archived": archived, "archivedAt": at})
		return nil
	}
	return store.ErrAppendBusy
}

func (s *Server) archiveWorkspace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.setWorkspaceArchived(w, r, c, true)
}

func (s *Server) restoreWorkspace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.setWorkspaceArchived(w, r, c, false)
}

func (s *Server) setWorkspaceArchived(w http.ResponseWriter, r *http.Request, c reqCtx, archived bool) error {
	if err := Require(c.Role, ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	reason, err := archiveReason(w, r)
	if err != nil {
		return err
	}
	for range 8 {
		facts, err := s.Log.Load(r.Context(), projectsLog)
		if err != nil {
			return err
		}
		pv, err := store.ProjectProjects(facts)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(pv.Workspaces, func(w store.Workspace) bool { return w.ID == id })
		if i < 0 {
			return fmt.Errorf("%w：工作空间 %s 不存在", errNotFound, id)
		}
		if pv.Workspaces[i].Archived == archived {
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "archived": archived, "archivedAt": pv.Workspaces[i].ArchivedAt})
			return nil
		}
		typ := store.FactWorkspaceArchived
		if !archived {
			typ = store.FactWorkspaceRestored
		}
		at := time.Now().UTC().Format(time.RFC3339)
		payload := map[string]any{"id": id, "by": c.Role.String(), "at": at}
		if archived && reason != "" {
			payload["reason"] = reason
		}
		_, err = s.Log.Append(r.Context(), projectsLog, typ, c.Role.String(), payload,
			store.AppendCondition{AfterSeq: pv.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		s.publish("projects", typ, map[string]any{"id": id, "archived": archived})
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "archived": archived, "archivedAt": at})
		return nil
	}
	return store.ErrAppendBusy
}

// purgeDemo 清理演示数据：归档所有 actor=seed 的项目与工作空间，并作废其下种子单元。
//
// 不物理删除账本键；用与手工归档同形的 project.archived / unit.removed 事实表达，
// 因此可重放、可追溯，也能在必须时恢复。仅 PA 可操作。
func (s *Server) purgeDemo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActPbc); err != nil {
		return err
	}
	ctx := r.Context()
	role := c.Role.String()
	at := time.Now().UTC().Format(time.RFC3339)

	pf, err := s.Log.Load(ctx, projectsLog)
	if err != nil {
		return err
	}
	pv, err := store.ProjectProjects(pf)
	if err != nil {
		return err
	}
	projects, workspaces := 0, 0
	for _, p := range pv.Projects {
		if !p.Seed || p.Archived {
			continue
		}
		if _, err := s.Log.AppendOp(ctx, projectsLog, "demo/purge/project/"+p.ID, store.FactProjectArchived, role,
			map[string]any{"id": p.ID, "by": role, "at": at, "reason": "清理演示数据"}); err != nil {
			return err
		}
		projects++
	}
	for _, ws := range pv.Workspaces {
		if !ws.Seed || ws.Archived {
			continue
		}
		if _, err := s.Log.AppendOp(ctx, projectsLog, "demo/purge/workspace/"+ws.ID, store.FactWorkspaceArchived, role,
			map[string]any{"id": ws.ID, "by": role, "at": at, "reason": "清理演示数据"}); err != nil {
			return err
		}
		workspaces++
	}

	// 种子单元：按「创建事实的作者是 seed」识别，再对当前登记追加 unit.removed。
	uf, err := s.Log.Load(ctx, unitsLog)
	if err != nil {
		return err
	}
	seedIDs := map[string]bool{}
	for _, f := range uf {
		if f.Type != store.FactUnitCreated || f.Actor != "seed" {
			continue
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(f.Payload, &p); err == nil && p.ID != "" {
			seedIDs[p.ID] = true
		}
	}
	uv, err := store.ProjectUnits(uf)
	if err != nil {
		return err
	}
	units := 0
	for _, u := range uv.Units {
		if !seedIDs[u.ID] {
			continue
		}
		op := fmt.Sprintf("demo/purge/unit/%s/%d", u.ID, u.RegistrySeq)
		if _, err := s.Log.AppendOp(ctx, unitsLog, op, store.FactUnitRemoved, role,
			map[string]any{"id": u.ID, "createdSeq": u.RegistrySeq}); err != nil {
			return err
		}
		units++
	}

	// 留一条审计事实：谁在什么时候清了哪些演示数据（数字，不含业务内容）。
	if _, err := s.Log.AppendOp(ctx, projectsLog, "demo/purge/audit/"+at, store.FactDemoPurged, role,
		map[string]any{"by": role, "at": at, "projects": projects, "workspaces": workspaces, "units": units}); err != nil {
		return err
	}
	s.publish("projects", "demo.purged", map[string]any{"projects": projects, "units": units})
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects, "workspaces": workspaces, "units": units})
	return nil
}
