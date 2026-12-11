package bff

import (
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) registerGoalBacklogRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/goals", s.wrap(s.projectGoals))
	m.HandleFunc("POST /api/projects/{id}/goals/{sessionID}/backlog", s.wrap(s.materializeGoalBacklog))
}

func (s *Server) materializeGoalBacklog(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	if c.require(ActBacklog) != nil {
		return ErrForbidden
	}
	projectID := c.ItemID
	if !s.agentSessions.openToWorkbench() {
		project := s.agentSessions.project
		if project == nil || project.id != c.ItemID || !project.canAuthor(principal, c.Role) {
			return ErrForbidden
		}
		projectID = project.id
	} else if !s.agentSessions.authorizeProject(principal, c.Role, ActSessionSend) {
		return ErrForbidden
	}
	view, err := s.readAgentSession(r, r.PathValue("sessionID"))
	if errors.Is(err, errNotFound) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
		return err
	}
	if view.Session.Binding.ProjectID != projectID {
		return ErrForbidden
	}
	var in struct {
		taskCreation
		UnitID     string `json:"unitId"`
		DispatchID string `json:"dispatchId"`
	}
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	binding := view.Session.Binding
	if in.DispatchID != binding.DispatchID || in.UnitID == "" {
		return ErrForbidden
	}

	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	ctx := r.Context()
	units, err := s.loadUnits(ctx)
	if err != nil {
		return err
	}
	unit := goalUnit(units, projectID, in.UnitID)
	if unit == nil {
		return ErrForbidden
	}
	it, err := in.item(unit.ID, c.Role)
	if err != nil {
		return err
	}
	created := store.ItemCreated{Item: it, ConversationLink: &store.ItemConversation{
		ProjectID: binding.ProjectID, SessionID: view.Session.ID, UnitScope: unit.ScopeStartSeq,
	}}
	// 一个 Goal 对应一次建单。签名角色供归因，同主体切换到另一获授权角色后仍可重试原操作。
	command := created
	command.By = ""
	op, err := scopedItemOperation("goal", c.Role, []string{binding.ProjectID, binding.GoalID}, command)
	if err != nil {
		return err
	}
	_, active, err := s.sessionProjectStatus(ctx, binding.ProjectID)
	if err != nil {
		return err
	}
	if !active || (s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion()) {
		writeSessionProblem(w, http.StatusConflict, "GOAL_BACKLOG_INACTIVE", "项目或会话暂不可用于建单")
		return nil
	}
	work, err := s.load(r, unit.ID)
	if err != nil {
		return err
	}
	input := s.admitInput(work, &it)
	// 旧制品可以判发起交付的准入，但不能证明人确认了本次对话的验收口径。
	input.HumanAcceptText = ""
	admission := domain.Admit(input)
	if !admission.Pass {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error": "请补齐建单所需信息", "reasons": admission.Reasons,
		})
		return nil
	}
	id, added, err := s.appendTask(ctx, created, op, units)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if added {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]string{"id": id})
	return nil
}

type goalBacklogItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Progress string `json:"progress"`
	Node     string `json:"node"`
	Href     string `json:"href"`
}

type goalBacklogRow struct {
	ID               string           `json:"id"`
	ActiveDispatches int              `json:"activeDispatches"`
	PendingDecisions int              `json:"pendingDecisions"`
	ConversationHref string           `json:"conversationHref"`
	Item             *goalBacklogItem `json:"item,omitempty"`
}

type goalBacklogUnit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) projectGoals(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, false)
	if err != nil {
		return err
	}
	projectID := c.ItemID
	if !s.agentSessions.openToWorkbench() {
		project := s.agentSessions.project
		if project == nil || project.id != c.ItemID || !project.allows(principal, c.Role, ActSessionRead) {
			return ErrForbidden
		}
		projectID = project.id
	} else if !s.agentSessions.authorizeProject(principal, c.Role, ActSessionRead) {
		return ErrForbidden
	}
	ctx := r.Context()
	exists, active, err := s.sessionProjectStatus(ctx, projectID)
	if err != nil {
		return err
	}
	if !exists {
		return errNotFound
	}
	sessions := make([]store.SessionView, 0)
	session, filtered := r.URL.Query()["session"]
	if filtered {
		if len(session) != 1 {
			return errBadRequest
		}
		view, err := s.readAgentSession(r, session[0])
		if errors.Is(err, errNotFound) {
			return ErrForbidden
		}
		if err != nil {
			return err
		}
		if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionRead); err != nil {
			return err
		}
		if view.Session.Binding.ProjectID != projectID {
			return ErrForbidden
		}
		sessions = append(sessions, view)
	} else {
		facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
		if err != nil {
			return err
		}
		ids, err := indexedAgentSessionIDs(facts)
		if err != nil {
			return err
		}
		for _, id := range slices.Backward(ids) {
			view, err := s.loadAgentSession(ctx, id)
			if err != nil {
				// 索引也含其他主体的会话，读取失败只报告投影不可用。
				writeSessionProblem(w, http.StatusServiceUnavailable, "GOALS_UNAVAILABLE", "暂时读不到项目 Goal")
				return nil
			}
			if s.authorizeBoundSession(view, principal, c.Role, ActSessionRead) == nil &&
				view.Session.Binding != nil && view.Session.Binding.ProjectID == projectID {
				sessions = append(sessions, view)
			}
		}
	}

	// 原生与演示模式四角色共用操作权限；试点仍按授权文件的作者名单。
	canAuthor := s.agentSessions.openToWorkbench() || (s.agentSessions.project != nil && s.agentSessions.project.canAuthor(principal, c.Role))
	canMaterialize := active && canAuthor && c.can(ActBacklog)
	if filtered && s.agentSessions.enforcesDraftVersion() {
		canMaterialize = canMaterialize && sessions[0].Session.DraftVersion == s.agentSessions.projectVersion()
	}
	units := []goalBacklogUnit{}
	rows := make([]goalBacklogRow, 0, len(sessions))
	if len(sessions) > 0 || canMaterialize {
		registry, err := s.loadUnits(ctx)
		if err != nil {
			return err
		}
		wanted := make(map[string]bool, len(sessions))
		for _, view := range sessions {
			wanted[view.Session.ID] = true
		}
		items, err := s.goalBacklogItems(r, registry, projectID, wanted)
		if err != nil {
			return err
		}
		for _, view := range sessions {
			binding := view.Session.Binding
			dispatches, err := s.Log.Dispatches(ctx, store.DispatchScope{
				ProjectID: binding.ProjectID, GoalID: binding.GoalID, CoordinatorDispatchID: binding.DispatchID,
				CoordinatorSessionID: view.Session.ID, OwnerDigest: view.OwnerDigest,
			})
			if err != nil {
				return err
			}
			row := goalBacklogRow{ID: binding.GoalID, ConversationHref: conversationHref(binding.ProjectID, view.Session.ID), Item: items[view.Session.ID]}
			for _, d := range dispatches {
				if liveDispatchState(d.State) && (d.UnitID == "" || goalUnit(registry, projectID, d.UnitID) != nil) {
					row.ActiveDispatches++
				}
			}
			for _, decision := range view.Decisions {
				if decision.Blocking() {
					row.PendingDecisions++
				}
			}
			rows = append(rows, row)
		}
		if filtered && canMaterialize && rows[0].Item == nil {
			for _, unit := range registry.Units {
				if unit.Proj == projectID {
					units = append(units, goalBacklogUnit{ID: unit.ID, Name: unit.Name})
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"goals": rows, "units": units, "canMaterialize": canMaterialize})
	return nil
}

func (s *Server) goalBacklogItems(r *http.Request, registry *store.UnitsView, project string, wanted map[string]bool) (map[string]*goalBacklogItem, error) {
	items := make(map[string]*goalBacklogItem)
	if len(wanted) == 0 {
		return items, nil
	}
	for _, unit := range registry.Units {
		if unit.Proj != project {
			continue
		}
		view, err := s.load(r, unit.ID)
		if err != nil {
			return nil, err
		}
		for _, it := range view.Items {
			link := it.Conversation
			if !goalItemInUnit(it, &unit) || !wanted[link.SessionID] {
				continue
			}
			state := domain.ItemStatusOf(domain.ItemStatusInput{
				Kind: it.Kind, Run: it.Run, St: it.St, Step: it.Step, Steps: stepTitles(it.Steps),
			}, domain.ItemStatusOptions{})
			items[link.SessionID] = &goalBacklogItem{ID: it.ID, Title: it.Title, Progress: state.PhaseText, Node: state.Node,
				Href: "/?" + url.Values{"itemProject": {project}, "itemUnit": {unit.ID}, "item": {it.ID}}.Encode()}
		}
	}
	return items, nil
}

func goalUnit(units *store.UnitsView, project, id string) *store.Unit {
	idx := slices.IndexFunc(units.Units, func(u store.Unit) bool { return u.ID == id && u.Proj == project })
	if idx < 0 {
		return nil
	}
	return &units.Units[idx]
}

func goalItemInUnit(it *store.Item, unit *store.Unit) bool {
	link := it.Conversation
	return link != nil && unit != nil && it.PBC == unit.ID && link.ProjectID == unit.Proj && link.UnitScope == unit.ScopeStartSeq
}

func (s *Server) goalBacklogBacklink(w http.ResponseWriter, r *http.Request, c reqCtx, units *store.UnitsView, it *store.Item) string {
	if !s.agentSessions.enabled() {
		return ""
	}
	if it == nil || it.Conversation == nil {
		return ""
	}
	// 缓存策略对试点部署的普通与关联详情一致，未授权时两者走同一个公开投影。
	principal, err := s.authorizeAgentSession(w, r, c, false)
	if err != nil {
		return ""
	}
	projectID := it.Conversation.ProjectID
	// 反向入口只给本人且动作获准的会话；演示与原生模式按会话绑定项目核对，
	// 试点仍要求授权文件里的唯一项目与名单。
	if !s.agentSessions.permitsProject(projectID) || !s.agentSessions.authorizeProject(principal, c.Role, ActSessionRead) {
		return ""
	}
	if !goalItemInUnit(it, goalUnit(units, projectID, c.PBC)) {
		return ""
	}
	view, err := s.readAgentSession(r, it.Conversation.SessionID)
	if err != nil || s.authorizeBoundSession(view, principal, c.Role, ActSessionRead) != nil {
		return ""
	}
	return conversationHref(projectID, view.Session.ID)
}
