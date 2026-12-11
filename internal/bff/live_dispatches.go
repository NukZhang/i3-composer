package bff

import (
	"net/http"
	"net/url"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const liveKindDispatch = "dispatch"

func (s *Server) liveDispatchJobs(w http.ResponseWriter, r *http.Request, c reqCtx,
	project store.ProjectRow, units map[string]store.Unit) ([]liveJob, error) {
	if s.agentSessions == nil {
		return nil, nil
	}
	if !s.agentSessions.native && (s.agentSessions.project == nil || s.agentSessions.project.id != project.ID) {
		return nil, nil
	}
	principal, err := s.authorizeAgentSession(w, r, c, false)
	if err != nil {
		return nil, nil
	}
	if !s.agentSessions.native && !s.agentSessions.project.allows(principal, c.Role, ActSessionRead) {
		return nil, nil
	}
	ctx := r.Context()
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil {
		return nil, err
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return nil, err
	}
	var jobs []liveJob
	for _, id := range ids {
		view, err := s.loadAgentSession(ctx, id)
		if err != nil {
			return nil, err
		}
		// 索引只提供定位。绑定、主体和角色沿用会话读取，继续操作还要求会话版本有效。
		if s.authorizeBoundSession(view, principal, c.Role, ActSessionRead) != nil ||
			view.Session.Binding == nil || view.Session.Binding.ProjectID != project.ID ||
			(!s.agentSessions.native && view.Session.DraftVersion != s.agentSessions.projectVersion()) {
			continue
		}
		binding := view.Session.Binding
		scope := store.DispatchScope{
			ProjectID: binding.ProjectID, GoalID: binding.GoalID, CoordinatorDispatchID: binding.DispatchID,
			CoordinatorSessionID: view.Session.ID, OwnerDigest: view.OwnerDigest,
		}
		dispatches, err := s.Log.Dispatches(ctx, scope)
		if err != nil {
			return nil, err
		}
		for _, dispatch := range dispatches {
			if !liveDispatchState(dispatch.State) {
				continue
			}
			unit := units[dispatch.UnitID]
			if dispatch.UnitID != "" && unit.Proj != project.ID {
				continue
			}
			job := liveJob{
				Kind: liveKindDispatch, ID: dispatch.ID, ProjectID: project.ID, ProjectName: project.Name,
				UnitID: dispatch.UnitID, UnitName: unit.Name, Status: string(dispatch.State),
				Stage: dispatch.Stage, Executor: dispatch.AgentID, ExecutorKnown: true,
				ConversationHref: conversationHref(binding.ProjectID, view.Session.ID),
			}
			if dispatch.State == domain.DispatchWaitingInput {
				job.Waiting = &liveWaiting{Code: "input", Label: "等待输入"}
			}
			jobs = append(jobs, job)
		}
	}
	return jobs, nil
}

func liveDispatchState(state domain.DispatchState) bool {
	return state == domain.DispatchClaimed || state == domain.DispatchRunning || state == domain.DispatchWaitingInput
}

func conversationHref(project, session string) string {
	return "/conversation?" + url.Values{"project": {project}, "session": {session}}.Encode()
}
