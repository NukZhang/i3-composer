package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/zhangkun/i3-composer/internal/connector"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 团队工作空间首页、成员管理（人与 Agent）与外部工具集成位（Gitee #IL2RJE）。
//
// 遵循不变量：
//  1. 成员增删与可见性变更全部落 projects 账本，严格只追加、可重放；
//  2. 权限拒绝在落账前完成，返回 403 且零事实写入；
//  3. 聚合视角直接读账本与 collectWorkersActivity（与 /api/workers/activity 同源），
//     缺失或查不到时显式标注 unknown=true / statusText="判不了"，不伪造、不判绿；
//  4. 未接入的外部工具显式标注「未接入」，不输出伪造可用动作。

const maxWorkspaceMemberNoteRunes = 200

type workspaceCandidateHuman struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type workspaceCandidateAgent struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Role       string `json:"role,omitempty"`
	AgentScope string `json:"agentScope"` // platform | delivery
}

type workspaceCandidates struct {
	Humans []workspaceCandidateHuman `json:"humans"`
	Agents []workspaceCandidateAgent `json:"agents"`
}

type workspaceAgentRow struct {
	AgentID           string               `json:"agentId"`
	Name              string               `json:"name"`
	Role              string               `json:"role,omitempty"`
	AgentScope        string               `json:"agentScope"` // platform | delivery
	Assigned          bool                 `json:"assigned"`
	Status            string               `json:"status"`     // running | idle | published | unknown
	StatusText        string               `json:"statusText"` // 运行中 | 空闲 | 已发布... | 判不了
	Unknown           bool                 `json:"unknown,omitempty"`
	Reason            string               `json:"reason,omitempty"`
	EffectiveModel    string               `json:"effectiveModel,omitempty"`
	Running           bool                 `json:"running"`
	ActiveCount       int                  `json:"activeCount"`
	GlobalActiveCount int                  `json:"globalActiveCount,omitempty"`
	ActiveTasks       []WorkerActiveTask   `json:"activeTasks,omitempty"`
	CurrentTask       *workspaceAgentTask  `json:"currentTask,omitempty"`
	Stats             *WorkerStats         `json:"stats,omitempty"`
	UnitIDs           []string             `json:"unitIds,omitempty"`
	Rollout           int                  `json:"rollout,omitempty"`
	Published         bool                 `json:"published,omitempty"`
}

type workspaceAgentTask struct {
	Running     bool   `json:"running"`
	Unit        string `json:"unit,omitempty"`
	UnitName    string `json:"unitName,omitempty"`
	ProjectID   string `json:"projectId,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	StoryID     string `json:"storyId,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Model       string `json:"model,omitempty"`
	StartedAt   string `json:"startedAt,omitempty"`
	FinishedAt  string `json:"finishedAt,omitempty"`
	Unknown     bool   `json:"unknown,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type workspaceAgentActivitySection struct {
	Source       string              `json:"source"`
	Status       string              `json:"status"` // ok | unknown
	StatusText   string              `json:"statusText"`
	Unknown      bool                `json:"unknown,omitempty"`
	Reason       string              `json:"reason,omitempty"`
	RunningCount int                 `json:"runningCount"`
	UnknownCount int                 `json:"unknownCount"`
	Items        []workspaceAgentRow `json:"items"`
}

type workspaceIssueRow struct {
	ID          string             `json:"id"`
	Title       string             `json:"title"`
	ProjectID   string             `json:"projectId"`
	ProjectName string             `json:"projectName"`
	UnitID      string             `json:"unitId"`
	UnitName    string             `json:"unitName"`
	UnitKind    string             `json:"unitKind"`
	Owner       string             `json:"owner,omitempty"`
	St          string             `json:"st"`
	Run         string             `json:"run"`
	Blocked     string             `json:"blocked,omitempty"`
	BlockedBy   string             `json:"blockedBy,omitempty"`
	Failed      string             `json:"failed,omitempty"`
	At          string             `json:"at,omitempty"`
	Status      *domain.ItemStatus `json:"status,omitempty"`
	Source      *itemSourceSummary `json:"source,omitempty"`
	Todo        *inboxTodo         `json:"todo,omitempty"`
}

type workspaceIssuesSection struct {
	Source         string              `json:"source"`
	Status         string              `json:"status"` // ok | unknown
	StatusText     string              `json:"statusText"`
	Unknown        bool                `json:"unknown,omitempty"`
	Reason         string              `json:"reason,omitempty"`
	TotalItems     int                 `json:"totalItems"`
	PendingCount   int                 `json:"pendingCount"`
	BlockedCount   int                 `json:"blockedCount"`
	RepoIssueCount int                 `json:"repoIssueCount"`
	UnknownUnits   []string            `json:"unknownUnits,omitempty"`
	Items          []workspaceIssueRow `json:"items"`
}

type workspaceReleaseRow struct {
	ID            string   `json:"id"`
	ProjectID     string   `json:"projectId"`
	ProjectName   string   `json:"projectName"`
	Env           string   `json:"env"`
	Mode          string   `json:"mode"`
	Status        string   `json:"status"` // active | failed | rolledback
	Reason        string   `json:"reason,omitempty"`
	By            string   `json:"by,omitempty"`
	At            string   `json:"at,omitempty"`
	RollbackAt    string   `json:"rollbackAt,omitempty"`
	RollbackBy    string   `json:"rollbackBy,omitempty"`
	UnitCount     int      `json:"unitCount"`
	UnitNames     []string `json:"unitNames,omitempty"`
	FailedBatches []int    `json:"failedBatches,omitempty"`
}

type workspaceReleasesSection struct {
	Source          string                `json:"source"`
	Status          string                `json:"status"` // ok | failed | unknown
	StatusText      string                `json:"statusText"`
	Unknown         bool                  `json:"unknown,omitempty"`
	Reason          string                `json:"reason,omitempty"`
	TotalCount      int                   `json:"totalCount"`
	ActiveCount     int                   `json:"activeCount"`
	FailedCount     int                   `json:"failedCount"`
	RolledbackCount int                   `json:"rolledbackCount"`
	Batches         []workspaceReleaseRow `json:"batches"`
	RecentFailures  []workspaceReleaseRow `json:"recentFailures"`
}

type workspaceIntegrationSlot struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Category      string   `json:"category"`
	Status        string   `json:"status"`     // not_integrated
	StatusText    string   `json:"statusText"` // 未接入
	Integrated    bool     `json:"integrated"`
	Capabilities  []string `json:"capabilities"`
	BoundProjects []string `json:"boundProjects,omitempty"`
	Registered    int      `json:"registeredCount,omitempty"`
	Note          string   `json:"note"`
}

type workspaceProjectSummary struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	Owner     string               `json:"owner,omitempty"`
	Shared    bool                 `json:"shared,omitempty"`
	Private   bool                 `json:"private,omitempty"`
	Archived  bool                 `json:"archived,omitempty"`
	UnitCount int                  `json:"unitCount"`
	BRD       *store.ProjectBRDRef `json:"brd,omitempty"`
	Repo      *store.RepoBinding   `json:"repo,omitempty"`
}

func reverseMemberHistory(in []store.WorkspaceMemberEvent) []store.WorkspaceMemberEvent {
	out := make([]store.WorkspaceMemberEvent, len(in))
	for i := range in {
		out[len(in)-1-i] = in[i]
	}
	return out
}

func nonNilMembers(in []store.WorkspaceMember) []store.WorkspaceMember {
	if len(in) == 0 {
		return []store.WorkspaceMember{}
	}
	out := make([]store.WorkspaceMember, len(in))
	copy(out, in)
	return out
}

func (s *Server) workspaceCandidates(ctx context.Context) workspaceCandidates {
	humans := []workspaceCandidateHuman{
		{ID: string(RoleBA), Name: roleNames[RoleBA], Role: string(RoleBA)},
		{ID: string(RolePA), Name: roleNames[RolePA], Role: string(RolePA)},
		{ID: string(RoleDA), Name: roleNames[RoleDA], Role: string(RoleDA)},
		{ID: string(RoleSA), Name: roleNames[RoleSA], Role: string(RoleSA)},
	}
	agents := make([]workspaceCandidateAgent, 0, len(domain.PlatformWorkerIDs)+4)
	av, _ := s.loadAgents(ctx)
	for _, id := range domain.PlatformWorkerIDs {
		def := defaultPlatformWorkerOf(id)
		name, role := def.Name, def.Role
		if av != nil && av.Agents[id] != nil {
			if strings.TrimSpace(av.Agents[id].Name) != "" {
				name = av.Agents[id].Name
			}
			if strings.TrimSpace(av.Agents[id].Role) != "" {
				role = av.Agents[id].Role
			}
		}
		agents = append(agents, workspaceCandidateAgent{
			ID: id, Name: name, Role: role, AgentScope: store.AgentScopePlatform,
		})
	}
	if av != nil {
		for _, id := range av.Order {
			a := av.Agents[id]
			if a == nil || !a.Product || domain.IsPlatformWorker(id) {
				continue
			}
			agents = append(agents, workspaceCandidateAgent{
				ID: a.ID, Name: a.Name, Role: a.Role, AgentScope: store.AgentScopeDelivery,
			})
		}
	}
	return workspaceCandidates{Humans: humans, Agents: agents}
}

func (s *Server) canManageWorkspace(ws store.Workspace, c reqCtx) bool {
	if !c.can(ActPbc) {
		return false
	}
	return checkWorkspaceAccess(ws, c, true) == nil
}

// workspaceMembers 是 GET /api/workspaces/{id}/members。
func (s *Server) workspaceMembers(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	wsID := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	ws, ok := pv.WorkspaceByID(wsID)
	if !ok {
		return fmt.Errorf("%w：工作空间 %s 不存在", errNotFound, wsID)
	}
	if err := checkWorkspaceAccess(*ws, c, false); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"workspaceId": ws.ID,
		"name":        ws.Name,
		"private":     ws.Private,
		"members":     nonNilMembers(ws.Members),
		"history":     reverseMemberHistory(ws.MemberHistory),
		"canManage":   s.canManageWorkspace(*ws, c),
		"candidates":  s.workspaceCandidates(r.Context()),
	})
	return nil
}

// addWorkspaceMember 是 POST /api/workspaces/{id}/members。
func (s *Server) addWorkspaceMember(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	wsID := r.PathValue("id")
	var in struct {
		Kind       string `json:"kind"`
		ID         string `json:"id"`
		Name       string `json:"name"`
		Role       string `json:"role"`
		Access     string `json:"access"`
		AgentScope string `json:"agentScope"`
		Note       string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind != store.MemberKindHuman && kind != store.MemberKindAgent {
		return fmt.Errorf("%w：成员类型必须是 human（人）或 agent（Agent）", errBadRequest)
	}
	note := strings.TrimSpace(in.Note)
	if len([]rune(note)) > maxWorkspaceMemberNoteRunes {
		return fmt.Errorf("%w：备注不能超过 %d 字", errBadRequest, maxWorkspaceMemberNoteRunes)
	}
	for _, rch := range note {
		if unicode.IsControl(rch) && rch != '\n' {
			return fmt.Errorf("%w：备注不能包含控制字符", errBadRequest)
		}
	}

	payload := store.WorkspaceMemberPayload{
		Ws:   wsID,
		Kind: kind,
		By:   c.Role.String(),
		Note: note,
	}
	if kind == store.MemberKindHuman {
		rawRole := strings.ToUpper(strings.TrimSpace(in.ID))
		if rawRole == "" {
			rawRole = strings.ToUpper(strings.TrimSpace(in.Role))
		}
		role := Role(rawRole)
		if !role.Valid() {
			return fmt.Errorf("%w：人类成员角色必须是 BA / PA / DA / SA", errBadRequest)
		}
		access := strings.ToLower(strings.TrimSpace(in.Access))
		if access == "" {
			access = store.WorkspaceAccessMember
		}
		if access != store.WorkspaceAccessAdmin && access != store.WorkspaceAccessMember && access != store.WorkspaceAccessViewer {
			return fmt.Errorf("%w：权限级别必须是 admin / member / viewer", errBadRequest)
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = roleNames[role]
		}
		if len([]rune(name)) > 40 {
			return fmt.Errorf("%w：成员名称不能超过 40 字", errBadRequest)
		}
		payload.ID = role.String()
		payload.Role = role.String()
		payload.Name = name
		payload.Access = access
	} else {
		agentID := strings.TrimSpace(in.ID)
		if agentID == "" || len([]rune(agentID)) > 64 {
			return fmt.Errorf("%w：请选择有效的 Agent 标识", errBadRequest)
		}
		av, err := s.loadAgents(r.Context())
		if err != nil {
			return err
		}
		var scope, defName, defRole string
		if domain.IsPlatformWorker(agentID) {
			scope = store.AgentScopePlatform
			def := defaultPlatformWorkerOf(agentID)
			defName, defRole = def.Name, def.Role
			if a := av.Agents[agentID]; a != nil {
				if strings.TrimSpace(a.Name) != "" {
					defName = a.Name
				}
				if strings.TrimSpace(a.Role) != "" {
					defRole = a.Role
				}
			}
		} else if a := av.Agents[agentID]; a != nil {
			scope = store.AgentScopeDelivery
			if !a.Product {
				scope = store.AgentScopePlatform
			}
			defName, defRole = a.Name, a.Role
		} else {
			return fmt.Errorf("%w：未知 Agent %s（须为已内置平台员工或已登记的交付 Agent）", errBadRequest, agentID)
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = defName
		}
		if len([]rune(name)) > 60 {
			return fmt.Errorf("%w：Agent 名称不能超过 60 字", errBadRequest)
		}
		role := strings.TrimSpace(in.Role)
		if role == "" {
			role = defRole
		}
		payload.ID = agentID
		payload.Name = name
		payload.Role = role
		payload.AgentScope = scope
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
		ws, ok := pv.WorkspaceByID(wsID)
		if !ok {
			return fmt.Errorf("%w：工作空间 %s 不存在", errNotFound, wsID)
		}
		if err := checkWorkspaceAccess(*ws, c, true); err != nil {
			return err
		}
		payload.At = time.Now().UTC().Format(time.RFC3339)
		fact, err := s.Log.Append(r.Context(), projectsLog, store.FactWorkspaceMemberAdded, c.Role.String(), payload,
			store.AppendCondition{AfterSeq: pv.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		updatedFacts := append(facts, fact)
		updatedView, err := store.ProjectProjects(updatedFacts)
		if err != nil {
			return err
		}
		updatedWs, _ := updatedView.WorkspaceByID(wsID)
		s.publish(projectsLog, store.FactWorkspaceMemberAdded, map[string]any{
			"ws": wsID, "kind": payload.Kind, "id": payload.ID,
		})
		writeJSON(w, http.StatusCreated, map[string]any{
			"workspaceId": wsID,
			"member": store.WorkspaceMember{
				Kind: payload.Kind, ID: payload.ID, Name: payload.Name, Role: payload.Role,
				Access: payload.Access, AgentScope: payload.AgentScope, AddedBy: payload.By, AddedAt: payload.At, Seq: fact.Seq,
			},
			"members": nonNilMembers(updatedWs.Members),
			"history": reverseMemberHistory(updatedWs.MemberHistory),
		})
		return nil
	}
	return store.ErrAppendBusy
}

// removeWorkspaceMember 是 DELETE /api/workspaces/{id}/members/{kind}/{memberId}。
func (s *Server) removeWorkspaceMember(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	wsID := r.PathValue("id")
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	memberID := strings.TrimSpace(r.PathValue("memberId"))
	if kind != store.MemberKindHuman && kind != store.MemberKindAgent {
		return fmt.Errorf("%w：成员类型必须是 human 或 agent", errBadRequest)
	}
	if memberID == "" {
		return fmt.Errorf("%w：缺少成员标识", errBadRequest)
	}
	if kind == store.MemberKindHuman {
		memberID = strings.ToUpper(memberID)
	}
	note := strings.TrimSpace(r.URL.Query().Get("note"))
	if len([]rune(note)) > maxWorkspaceMemberNoteRunes {
		return fmt.Errorf("%w：备注不能超过 %d 字", errBadRequest, maxWorkspaceMemberNoteRunes)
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
		ws, ok := pv.WorkspaceByID(wsID)
		if !ok {
			return fmt.Errorf("%w：工作空间 %s 不存在", errNotFound, wsID)
		}
		if err := checkWorkspaceAccess(*ws, c, true); err != nil {
			return err
		}
		var target *store.WorkspaceMember
		for i := range ws.Members {
			m := &ws.Members[i]
			if m.Kind == kind && ((kind == store.MemberKindHuman && strings.EqualFold(m.ID, memberID)) || (kind == store.MemberKindAgent && m.ID == memberID)) {
				target = m
				break
			}
		}
		if target == nil {
			return fmt.Errorf("%w：工作空间 %s 中不存在成员 %s/%s", errNotFound, wsID, kind, memberID)
		}
		if ws.Private && kind == store.MemberKindHuman && ws.HumanCount() <= 1 {
			return fmt.Errorf("%w：私有工作空间至少保留一名人类成员，避免无人可管理", errBadRequest)
		}
		payload := store.WorkspaceMemberPayload{
			Ws:         wsID,
			Kind:       target.Kind,
			ID:         target.ID,
			Name:       target.Name,
			Role:       target.Role,
			Access:     target.Access,
			AgentScope: target.AgentScope,
			By:         c.Role.String(),
			At:         time.Now().UTC().Format(time.RFC3339),
			Note:       note,
		}
		fact, err := s.Log.Append(r.Context(), projectsLog, store.FactWorkspaceMemberRemoved, c.Role.String(), payload,
			store.AppendCondition{AfterSeq: pv.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		updatedView, err := store.ProjectProjects(append(facts, fact))
		if err != nil {
			return err
		}
		updatedWs, _ := updatedView.WorkspaceByID(wsID)
		s.publish(projectsLog, store.FactWorkspaceMemberRemoved, map[string]any{
			"ws": wsID, "kind": target.Kind, "id": target.ID,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"workspaceId": wsID,
			"removed":     map[string]string{"kind": target.Kind, "id": target.ID},
			"members":     nonNilMembers(updatedWs.Members),
			"history":     reverseMemberHistory(updatedWs.MemberHistory),
		})
		return nil
	}
	return store.ErrAppendBusy
}

// updateWorkspaceVisibility 是 PATCH /api/workspaces/{id}/visibility。
func (s *Server) updateWorkspaceVisibility(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	wsID := r.PathValue("id")
	var in struct {
		Private bool   `json:"private"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	note := strings.TrimSpace(in.Note)
	if len([]rune(note)) > maxWorkspaceMemberNoteRunes {
		return fmt.Errorf("%w：备注不能超过 %d 字", errBadRequest, maxWorkspaceMemberNoteRunes)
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
		ws, ok := pv.WorkspaceByID(wsID)
		if !ok {
			return fmt.Errorf("%w：工作空间 %s 不存在", errNotFound, wsID)
		}
		if err := checkWorkspaceAccess(*ws, c, true); err != nil {
			return err
		}
		if ws.Private == in.Private {
			writeJSON(w, http.StatusOK, map[string]any{
				"workspaceId": ws.ID,
				"private":     ws.Private,
				"members":     nonNilMembers(ws.Members),
				"history":     reverseMemberHistory(ws.MemberHistory),
			})
			return nil
		}
		now := time.Now().UTC().Format(time.RFC3339)
		var before []store.PendingFact
		// 切换为私有空间时若当前操作人尚未在人类成员名单中，原子同批补入 admin 成员，防止操作人将自己锁出空间。
		if in.Private {
			if _, isMember := ws.HumanMember(c.Role.String()); !isMember {
				before = append(before, store.PendingFact{
					Type: store.FactWorkspaceMemberAdded,
					Payload: store.WorkspaceMemberPayload{
						Ws: wsID, Kind: store.MemberKindHuman, ID: c.Role.String(),
						Name: roleNames[c.Role], Role: c.Role.String(), Access: store.WorkspaceAccessAdmin,
						By: c.Role.String(), At: now, Note: "切换为私有工作空间自动加入操作人",
					},
				})
			}
		}
		visPayload := store.WorkspaceVisibilityPayload{
			Ws: wsID, Private: in.Private, By: c.Role.String(), At: now, Note: note,
		}
		if _, err := s.Log.Append(r.Context(), projectsLog, store.FactWorkspaceVisibilityUpdated, c.Role.String(), visPayload,
			store.AppendCondition{AfterSeq: pv.Seq, Before: before}); err != nil {
			if errors.Is(err, store.ErrSnapshotChanged) {
				continue
			}
			return err
		}
		reloaded, err := s.loadProjects(r.Context())
		if err != nil {
			return err
		}
		updatedWs, _ := reloaded.WorkspaceByID(wsID)
		s.publish(projectsLog, store.FactWorkspaceVisibilityUpdated, map[string]any{
			"ws": wsID, "private": in.Private,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"workspaceId": wsID,
			"private":     updatedWs.Private,
			"members":     nonNilMembers(updatedWs.Members),
			"history":     reverseMemberHistory(updatedWs.MemberHistory),
		})
		return nil
	}
	return store.ErrAppendBusy
}

// workspaceHome 是 GET /api/workspaces/{id}/home：团队工作空间统一首页投影。
func (s *Server) workspaceHome(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	wsID := r.PathValue("id")
	ctx := r.Context()

	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	ws, ok := pv.WorkspaceByID(wsID)
	if !ok {
		return fmt.Errorf("%w：工作空间 %s 不存在", errNotFound, wsID)
	}
	if err := checkWorkspaceAccess(*ws, c, false); err != nil {
		return err
	}

	// 1. 空间内项目与单元归集（仅纳入当前主体可读且未归档的项目）。
	uv, unitsErr := s.loadUnits(ctx)
	unitCounts := map[string]int{}
	if unitsErr == nil && uv != nil {
		for _, u := range uv.Units {
			unitCounts[u.Proj]++
		}
	}

	wsProjects := make([]store.ProjectRow, 0)
	projByID := map[string]store.ProjectRow{}
	projectSummaries := make([]workspaceProjectSummary, 0)
	for _, p := range pv.Projects {
		if p.Ws != ws.ID || p.Archived {
			continue
		}
		if err := checkProjectAccess(pv, p.ID, c, false); err != nil {
			continue
		}
		wsProjects = append(wsProjects, p)
		projByID[p.ID] = p
		projectSummaries = append(projectSummaries, workspaceProjectSummary{
			ID: p.ID, Name: p.Name, Owner: p.Owner, Shared: p.Shared,
			Private: p.Private || ws.Private, Archived: p.Archived,
			UnitCount: unitCounts[p.ID], BRD: p.BRD, Repo: p.Repo,
		})
	}

	// 收敛每个单元的最新登记，过滤出属于本工作空间项目的单元。
	wsUnits := make([]store.Unit, 0)
	unitByID := map[string]store.Unit{}
	if unitsErr == nil && uv != nil {
		latest := map[string]store.Unit{}
		for _, u := range uv.Units {
			if prev, exists := latest[u.ID]; !exists || u.RegistrySeq >= prev.RegistrySeq {
				latest[u.ID] = u
			}
		}
		for _, u := range uv.Units {
			last := latest[u.ID]
			if last.RegistrySeq != u.RegistrySeq || last.Proj != u.Proj {
				continue
			}
			if _, ok := projByID[u.Proj]; !ok {
				continue
			}
			wsUnits = append(wsUnits, u)
			unitByID[u.ID] = u
		}
	}

	// 2. Agent 活跃状态（来自账本 + collectWorkersActivity，与 /api/workers/activity 同源）。
	agentSection := s.buildWorkspaceAgentActivity(ctx, c, *ws, wsUnits, unitByID, projByID)

	// 3. 待办 Issue / 工作项（来自空间内各单元账本，口径与 /api/inbox 一致）。
	issuesSection := s.buildWorkspaceIssues(r, c, wsProjects, wsUnits, projByID, unitsErr)

	// 4. 最近发布与失败（来自共享 releases 账本，按空间项目过滤）。
	releasesSection := s.buildWorkspaceReleases(ctx, wsProjects, projByID)

	// 5. 外部工具集成位（衔接已有仓库绑定与通用连接器元数据，未接入显式标注「未接入」）。
	integrations := s.buildWorkspaceIntegrations(ctx, wsProjects)

	memberAccess := ""
	if c.Signed {
		if m, exists := ws.HumanMember(c.Role.String()); exists {
			memberAccess = m.Access
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": map[string]any{
			"id":           ws.ID,
			"name":         ws.Name,
			"use":          ws.Use,
			"shared":       ws.Shared,
			"private":      ws.Private,
			"archived":     ws.Archived,
			"projectCount": len(wsProjects),
			"unitCount":    len(wsUnits),
		},
		"projects":      projectSummaries,
		"members":       nonNilMembers(ws.Members),
		"memberHistory": reverseMemberHistory(ws.MemberHistory),
		"candidates":    s.workspaceCandidates(ctx),
		"permissions": map[string]any{
			"role":         c.Role,
			"signed":       c.Signed,
			"acts":         c.acts(),
			"canManage":    s.canManageWorkspace(*ws, c),
			"memberAccess": memberAccess,
		},
		"agentActivity": agentSection,
		"issues":        issuesSection,
		"releases":      releasesSection,
		"integrations":  integrations,
	})
	return nil
}

func (s *Server) buildWorkspaceAgentActivity(
	ctx context.Context,
	c reqCtx,
	ws store.Workspace,
	wsUnits []store.Unit,
	unitByID map[string]store.Unit,
	projByID map[string]store.ProjectRow,
) workspaceAgentActivitySection {
	section := workspaceAgentActivitySection{
		Source: "ledger + /api/workers/activity",
		Status: "ok",
		Items:  []workspaceAgentRow{},
	}

	workerItems, _, workerErr := s.collectWorkersActivity(ctx, c)
	if workerErr != nil {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "无法读取 /api/workers/activity 运行态：" + workerErr.Error()
		return section
	}
	av, agentsErr := s.loadAgents(ctx)

	assignedAgents := map[string]store.WorkspaceMember{}
	for _, m := range ws.Members {
		if m.Kind == store.MemberKindAgent {
			assignedAgents[m.ID] = m
		}
	}

	// 空间内交付单元引用的交付 Agent。
	unitAgentIDs := map[string][]string{}
	for _, u := range wsUnits {
		if u.AgentID != "" {
			unitAgentIDs[u.AgentID] = append(unitAgentIDs[u.AgentID], u.ID)
		}
	}

	seen := map[string]bool{}
	for _, wi := range workerItems {
		wsActiveTasks := make([]WorkerActiveTask, 0, len(wi.ActiveTasks))
		for _, t := range wi.ActiveTasks {
			if _, inWs := unitByID[t.Unit]; inWs {
				wsActiveTasks = append(wsActiveTasks, t)
			}
		}
		_, assigned := assignedAgents[wi.AgentID]
		currentInWs := wi.CurrentTask.Unit != "" && unitByID[wi.CurrentTask.Unit].ID != ""
		if !assigned && len(wsActiveTasks) == 0 && !currentInWs {
			continue
		}
		seen[wi.AgentID] = true

		row := workspaceAgentRow{
			AgentID:           wi.AgentID,
			Name:              wi.Name,
			Role:              wi.Role,
			AgentScope:        store.AgentScopePlatform,
			Assigned:          assigned,
			EffectiveModel:    wi.EffectiveModel,
			GlobalActiveCount: wi.ActiveCount,
			Stats:             &wi.Stats,
		}
		if len(wsActiveTasks) > 0 {
			row.Running = true
			row.ActiveCount = len(wsActiveTasks)
			row.ActiveTasks = wsActiveTasks
			latest := wsActiveTasks[len(wsActiveTasks)-1]
			u := unitByID[latest.Unit]
			row.Status = "running"
			row.StatusText = "运行中"
			row.CurrentTask = &workspaceAgentTask{
				Running: true, Unit: latest.Unit, UnitName: u.Name,
				ProjectID: u.Proj, ProjectName: projByID[u.Proj].Name,
				StoryID: latest.StoryID, Stage: latest.Stage, Detail: latest.Detail,
				Model: latest.Model, StartedAt: latest.StartedAt,
			}
			section.RunningCount++
		} else if assigned && wi.Running {
			// 已归属本空间的平台员工正在运行其他任务：如实标明在跑，并携带当前任务上下文。
			row.Running = true
			row.ActiveCount = wi.ActiveCount
			row.ActiveTasks = wi.ActiveTasks
			row.Status = "running"
			row.StatusText = "运行中"
			ct := wi.CurrentTask
			u := unitByID[ct.Unit]
			row.CurrentTask = &workspaceAgentTask{
				Running: true, Unit: ct.Unit, UnitName: ct.UnitName,
				ProjectID: u.Proj, ProjectName: projByID[u.Proj].Name,
				StoryID: ct.StoryID, Stage: ct.Stage, Detail: ct.Detail,
				Model: ct.Model, StartedAt: ct.StartedAt,
			}
			section.RunningCount++
		} else if wi.CurrentTask.Unknown {
			row.Status = "unknown"
			row.StatusText = "判不了"
			row.Unknown = true
			row.Reason = wi.CurrentTask.Reason
			if row.Reason == "" {
				row.Reason = "账本与运行态均缺少该 Agent 的执行记录"
			}
			row.CurrentTask = &workspaceAgentTask{Unknown: true, Reason: row.Reason}
			section.UnknownCount++
		} else {
			ct := wi.CurrentTask
			u := unitByID[ct.Unit]
			row.Status = "idle"
			row.StatusText = "空闲"
			row.CurrentTask = &workspaceAgentTask{
				Running: false, Unit: ct.Unit, UnitName: ct.UnitName,
				ProjectID: u.Proj, ProjectName: projByID[u.Proj].Name,
				StoryID: ct.StoryID, Stage: ct.Stage, Detail: ct.Detail,
				Model: ct.Model, StartedAt: ct.StartedAt, FinishedAt: ct.FinishedAt,
				Reason: ct.Reason,
			}
		}
		section.Items = append(section.Items, row)
	}

	// 补充交付 Agent（显式归属本工作空间或挂在空间内交付单元上的 Agent）。
	deliveryIDs := make([]string, 0)
	for id := range assignedAgents {
		if !seen[id] {
			deliveryIDs = append(deliveryIDs, id)
		}
	}
	for id := range unitAgentIDs {
		if !seen[id] && !slices.Contains(deliveryIDs, id) {
			deliveryIDs = append(deliveryIDs, id)
		}
	}
	sort.Strings(deliveryIDs)

	for _, id := range deliveryIDs {
		m, assigned := assignedAgents[id]
		row := workspaceAgentRow{
			AgentID:    id,
			Name:       m.Name,
			Role:       m.Role,
			AgentScope: store.AgentScopeDelivery,
			Assigned:   assigned,
			UnitIDs:    unitAgentIDs[id],
		}
		if row.Name == "" {
			row.Name = id
		}
		if agentsErr != nil || av == nil || av.Agents[id] == nil {
			row.Status = "unknown"
			row.StatusText = "判不了"
			row.Unknown = true
			if agentsErr != nil {
				row.Reason = "无法读取 agents 账本：" + agentsErr.Error()
			} else {
				row.Reason = "agents 账本中未找到该交付 Agent 的定义与状态"
			}
			section.UnknownCount++
			section.Items = append(section.Items, row)
			continue
		}
		a := av.Agents[id]
		if strings.TrimSpace(a.Name) != "" {
			row.Name = a.Name
		}
		if strings.TrimSpace(a.Role) != "" {
			row.Role = a.Role
		}
		row.Published = a.Published
		row.Rollout = a.Rollout
		if a.Published {
			row.Status = "published"
			row.StatusText = fmt.Sprintf("已发布 · 放量 %d%%", a.Rollout)
		} else if len(a.Runs) > 0 {
			last := a.Runs[0]
			row.Status = "idle"
			row.StatusText = fmt.Sprintf("未发布 · 评测 %d/%d", last.Pass, last.Total)
		} else {
			row.Status = "unknown"
			row.StatusText = "判不了"
			row.Unknown = true
			row.Reason = "缺少发布与评测记录，无法判定该交付 Agent 的运行态"
			section.UnknownCount++
		}
		section.Items = append(section.Items, row)
	}

	if len(section.Items) == 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "工作空间尚未归属 Agent，且空间内项目暂无 Agent 运行或历史记录"
		return section
	}
	if section.RunningCount > 0 {
		section.StatusText = fmt.Sprintf("%d 个运行中", section.RunningCount)
	} else if section.UnknownCount == len(section.Items) {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "归属 Agent 在账本与 /api/workers/activity 中均暂无执行记录"
	} else {
		section.StatusText = fmt.Sprintf("%d 个已跟踪 · 0 运行中", len(section.Items))
	}
	return section
}

func isSettledItemRun(run string) bool {
	switch run {
	case "waiting", "verified", "tagged", "published":
		return true
	default:
		return false
	}
}

func (s *Server) buildWorkspaceIssues(
	r *http.Request,
	c reqCtx,
	wsProjects []store.ProjectRow,
	wsUnits []store.Unit,
	projByID map[string]store.ProjectRow,
	unitsErr error,
) workspaceIssuesSection {
	section := workspaceIssuesSection{
		Source: "unit-ledgers",
		Status: "ok",
		Items:  []workspaceIssueRow{},
	}
	if unitsErr != nil {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "无法读取单元登记账本：" + unitsErr.Error()
		return section
	}
	if len(wsProjects) == 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "工作空间下暂无项目，无法统计待办 Issue 与工作项"
		return section
	}
	if len(wsUnits) == 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "空间内项目尚未登记交付单元，无法读取待办 Issue 与工作项"
		return section
	}

	for _, u := range wsUnits {
		v, err := s.load(r, u.ID)
		if err != nil {
			section.UnknownUnits = append(section.UnknownUnits, u.ID)
			continue
		}
		if len(v.Items) == 0 {
			continue
		}
		ledger, err := s.loadItemStatusLedger(r, u.ID)
		if err != nil {
			section.UnknownUnits = append(section.UnknownUnits, u.ID)
			continue
		}
		projName := projByID[u.Proj].Name
		for _, it := range v.Items {
			eff := s.applyLiveReviewState(u.ID, effectiveTaskItem(v, it))
			section.TotalItems++
			if eff.Source != nil && eff.Source.Kind == "issue" {
				section.RepoIssueCount++
			}
			pending := (eff.St != "done" && !isSettledItemRun(eff.Run)) || eff.Blocked != "" || eff.Failed != ""
			if !pending {
				continue
			}
			st := itemStatus(ledger, eff, c)
			todo := inboxTodoOf(eff)
			tws := toTaskWithSource(eff)
			if eff.Blocked != "" || eff.Failed != "" || st.Phase == "stuck" {
				section.BlockedCount++
			}
			section.Items = append(section.Items, workspaceIssueRow{
				ID:          eff.ID,
				Title:       eff.Title,
				ProjectID:   u.Proj,
				ProjectName: projName,
				UnitID:      u.ID,
				UnitName:    u.Name,
				UnitKind:    u.Kind,
				Owner:       eff.Owner,
				St:          eff.St,
				Run:         eff.Run,
				Blocked:     eff.Blocked,
				BlockedBy:   eff.BlockedBy,
				Failed:      eff.Failed,
				At:          eff.At,
				Status:      &st,
				Source:      tws.Source,
				Todo:        &todo,
			})
		}
	}

	sort.Slice(section.Items, func(i, j int) bool {
		// 阻塞/失败优先排在前面，其次按项目、单元、工作项编号排序。
		bi := section.Items[i].Blocked != "" || section.Items[i].Failed != ""
		bj := section.Items[j].Blocked != "" || section.Items[j].Failed != ""
		if bi != bj {
			return bi
		}
		if section.Items[i].ProjectID != section.Items[j].ProjectID {
			return section.Items[i].ProjectID < section.Items[j].ProjectID
		}
		if section.Items[i].UnitID != section.Items[j].UnitID {
			return section.Items[i].UnitID < section.Items[j].UnitID
		}
		return section.Items[i].ID < section.Items[j].ID
	})
	section.PendingCount = len(section.Items)

	if len(section.UnknownUnits) > 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = fmt.Sprintf("以下单元账本读取失败，无法确认完整待办：%s", strings.Join(section.UnknownUnits, "、"))
		return section
	}
	if section.TotalItems == 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "空间内单元账本尚无任何工作项或已同步 Issue 记录"
		return section
	}
	section.StatusText = fmt.Sprintf("%d 条待办", section.PendingCount)
	return section
}

func (s *Server) buildWorkspaceReleases(
	ctx context.Context,
	wsProjects []store.ProjectRow,
	projByID map[string]store.ProjectRow,
) workspaceReleasesSection {
	section := workspaceReleasesSection{
		Source:         "releases-ledger",
		Status:         "ok",
		Batches:        []workspaceReleaseRow{},
		RecentFailures: []workspaceReleaseRow{},
	}
	if len(wsProjects) == 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "工作空间下暂无项目，无法判定最近发布状态"
		return section
	}
	rel, err := s.loadReleases(ctx)
	if err != nil {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "发布账本读取失败：" + err.Error()
		return section
	}

	const maxBatches = 20
	for _, b := range rel.Batches {
		proj, ok := projByID[b.Proj]
		if !ok {
			continue
		}
		section.TotalCount++
		switch b.Status {
		case "failed":
			section.FailedCount++
		case "rolledback":
			section.RolledbackCount++
		default:
			section.ActiveCount++
		}
		unitNames := make([]string, 0, len(b.Units))
		for _, u := range b.Units {
			if u.Name != "" {
				unitNames = append(unitNames, u.Name)
			} else if u.ID != "" {
				unitNames = append(unitNames, u.ID)
			}
		}
		row := workspaceReleaseRow{
			ID:            b.ID,
			ProjectID:     b.Proj,
			ProjectName:   proj.Name,
			Env:           b.Env,
			Mode:          b.Mode,
			Status:        b.Status,
			Reason:        b.Reason,
			By:            b.By,
			At:            b.At,
			RollbackAt:    b.RollbackAt,
			RollbackBy:    b.RollbackBy,
			UnitCount:     len(b.Units),
			UnitNames:     unitNames,
			FailedBatches: b.FailedBatches,
		}
		if len(section.Batches) < maxBatches {
			section.Batches = append(section.Batches, row)
		}
		if b.Status == "failed" && len(section.RecentFailures) < 10 {
			section.RecentFailures = append(section.RecentFailures, row)
		}
	}

	if section.TotalCount == 0 {
		section.Status = "unknown"
		section.StatusText = "判不了"
		section.Unknown = true
		section.Reason = "账本中暂无本工作空间项目的发布批次记录"
		return section
	}
	if len(section.Batches) > 0 && section.Batches[0].Status == "failed" {
		section.Status = "failed"
		section.StatusText = fmt.Sprintf("最近批次失败（累计 %d 次失败）", section.FailedCount)
	} else if section.FailedCount > 0 {
		section.Status = "ok"
		section.StatusText = fmt.Sprintf("%d 个批次（含 %d 次失败）", section.TotalCount, section.FailedCount)
	} else {
		section.Status = "ok"
		section.StatusText = fmt.Sprintf("%d 个批次", section.TotalCount)
	}
	return section
}

func (s *Server) buildWorkspaceIntegrations(ctx context.Context, wsProjects []store.ProjectRow) []workspaceIntegrationSlot {
	var gitlabBound, otherGitBound []string
	for _, p := range wsProjects {
		if p.Repo == nil {
			continue
		}
		label := p.Name + "（" + p.Repo.Repo + "）"
		if p.Repo.Provider == "gitlab" {
			gitlabBound = append(gitlabBound, label)
		} else {
			otherGitBound = append(otherGitBound, p.Repo.Provider+": "+label)
		}
	}
	registeredConnectors := 0
	if cv, err := s.loadConnectors(ctx); err == nil && cv != nil {
		for _, row := range cv.List {
			if !row.Disabled {
				registeredConnectors++
			}
		}
	}

	gitlabNote := "工作空间级 GitLab 群组/Webhook/统一 Issue 流尚未接入；当前仅支持在单个项目内手动绑定 GitLab 仓库并同步 Issue。"
	if len(gitlabBound) > 0 {
		gitlabNote = fmt.Sprintf("空间内已有 %d 个项目完成项目级 GitLab 仓库绑定；工作空间级群组/Webhook 统一接入仍未接入。", len(gitlabBound))
	}

	connectorNote := "平台级通用连接器（WorkBuddy / HTTP）登记位于「配置」页（SA）；工作空间级自动拉取 Issue 与回写状态未接入真实外部服务（" + connector.WorkBuddyContractNote + "）。"
	if registeredConnectors > 0 {
		connectorNote = fmt.Sprintf("平台已登记 %d 个通用连接器（仅支持项目内显式拉取 BRD，未联调真实服务）；工作空间级 Issue 拉取与状态回写仍未接入。", registeredConnectors)
	}

	return []workspaceIntegrationSlot{
		{
			ID:            "gitlab",
			Name:          "GitLab 工作空间集成",
			Category:      "代码与 Issue 协同",
			Status:        "not_integrated",
			StatusText:    "未接入",
			Integrated:    false,
			Capabilities:  []string{"群组仓库发现", "统一 Issue 流同步", "Webhook 事件接入"},
			BoundProjects: gitlabBound,
			Note:          gitlabNote,
		},
		{
			ID:            "git_hosts",
			Name:          "GitHub / Gitee 组织集成",
			Category:      "外部代码托管",
			Status:        "not_integrated",
			StatusText:    "未接入",
			Integrated:    false,
			Capabilities:  []string{"组织级 Issue 聚合", "PR/MR 状态回写"},
			BoundProjects: otherGitBound,
			Note:          "工作空间级 GitHub / Gitee 组织同步与状态回写尚未接入；可在项目页按需配置单仓库绑定。",
		},
		{
			ID:           "connectors",
			Name:         "外部需求与知识连接器（WorkBuddy / HTTP）",
			Category:     "需求与知识库",
			Status:       "not_integrated",
			StatusText:   "未接入",
			Integrated:   false,
			Capabilities: []string{"工作空间级需求拉取", "状态回写", "知识库联动"},
			Registered:   registeredConnectors,
			Note:         connectorNote,
		},
		{
			ID:           "im_notify",
			Name:         "IM 协作与审批通知（飞书 / 钉钉 / 企业微信）",
			Category:     "团队协作",
			Status:       "not_integrated",
			StatusText:   "未接入",
			Integrated:   false,
			Capabilities: []string{"待办提醒推送", "发布审批卡片", "Agent 异常告警"},
			Note:         "工作空间级 IM 通知通道与审批卡片尚未接入。",
		},
	}
}
