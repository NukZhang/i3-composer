package bff

import (
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 ISS-11「通知改为待办」的只读聚合投影（GET /api/decisions）。
//
// 为什么要一条聚合接口，而不是让页面自己拼：
//   - 决策落在会话私有账本里（ISS-10），派发号由会话绑定派生。通知页没有派发号，
//     只有会话索引（@session/pilot-index）。逐个派发去问就得先把索引读出来再一个个拼，
//     拼错了页面会把「别人的会话」当成自己的待办。
//   - 「拍板后消失」必须是服务端投影的结果：Waiting 的 L2 才会出现在「等你拍板」里。
//     已经落下 conclusion 的决策在投影里就不是 waiting，页面不删也不会再显示——
//     它不需要页面配合，也就不会出现本地数组删了、账本其实没变的情况。
//
// 只读：本文件不追加任何事实（宪法 I）。拍板结论仍走 ISS-10 的
// POST /api/dispatches/{id}/decisions/{decisionID}/resolve。
//
// 权限沿用会话读取的同一套判据（authorizeAgentSession + authorizeBoundSession）：
// 能看到哪条决策，等同于能看到那个会话。没有可信网关身份时如实说「读不到」，
// 不把「没身份」显示成「没有待办」。

// 读取状态。页面据此决定这一区显示列表还是显示原因。
const (
	decisionReadingRead        = "read"        // 读到了：列表是完整的（他人会话按权限跳过，不泄露其存在）
	decisionReadingUnavailable = "unavailable" // 项目会话试点未启用，本部署没有会话可读
	decisionReadingForbidden   = "forbidden"   // 有签名会话，但没有可信网关身份
)

// decisionTodo 是一条待办。级别的判定、证据与结论全部来自账本记录（decisionView），
// 这里只补上「它在哪个会话、哪个项目」，让页面能跳回去核对。
type decisionTodo struct {
	decisionView
	DispatchID string `json:"dispatchId"`
	SessionID  string `json:"sessionId"`
	ProjectID  string `json:"projectId"`
	// ProjectName 只在项目行存在时填；缺行不隐藏待办，页面按 id 显示。
	ProjectName     string `json:"projectName,omitempty"`
	GoalID          string `json:"goalId"`
	ProjectArchived bool   `json:"projectArchived,omitempty"`
	// ConversationHref 是这条决策的出处：证据（tool / artifact / run）与拍板动作都在那里。
	ConversationHref string `json:"conversationHref"`
}

type decisionTodosView struct {
	// At 是这次读取的时刻，只用于页面显示「读于何时」；它不是事实，不进账本。
	At        string         `json:"at"`
	Reading   string         `json:"reading"`
	Reason    string         `json:"reason,omitempty"`
	Waiting   []decisionTodo `json:"waiting"`
	Informing []decisionTodo `json:"informing"`
}

// listDecisionTodos 把各会话的等待中决策按分级归并成两份：
//   - waiting：L2 + waiting，挡住动作，页面上是「等你拍板」（ISS-11）。
//   - informing：L1 + waiting，不挡动作，页面上是「知会你」。
//
// L0 出生即已决、已决与到期的记录都不在列表里：待办只回答「现在有什么在等人」。
func (s *Server) listDecisionTodos(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 读列表沿用只读动作；拍板另有 ActDecide，两个权限不合并。
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActView); err != nil {
		return err
	}
	view := decisionTodosView{
		At:      time.Now().UTC().Format(time.RFC3339),
		Reading: decisionReadingRead,
		Waiting: []decisionTodo{}, Informing: []decisionTodo{},
	}
	if !s.agentSessions.enabled() {
		view.Reading, view.Reason = decisionReadingUnavailable,
			"项目会话试点未启用：本部署没有会话账本，也就没有待拍板。"
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, http.StatusOK, view)
		return nil
	}
	principal, err := s.authorizeAgentSession(w, r, c, false)
	if err != nil {
		view.Reading, view.Reason = decisionReadingForbidden,
			"缺少可信网关身份，读不到项目会话里的待拍板。通知页其余内容不受影响。"
		writeJSON(w, http.StatusOK, view)
		return nil
	}
	ctx := r.Context()
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil {
		return err
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return err
	}
	projects, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	byID := make(map[string]store.ProjectRow, len(projects.Projects))
	for _, row := range projects.Projects {
		byID[row.ID] = row
	}
	for _, id := range ids {
		// 单条读失败不拖垮整张待办表：错过的这条下一轮重读还会再来。
		session, err := s.loadAgentSession(ctx, id)
		if err != nil || session.Session.ID == "" {
			continue
		}
		// 原生与演示模式也接待办，但试点部署的无绑定会话不属于任何项目，仍不列出。
		if session.Session.Binding == nil && !s.agentSessions.openToWorkbench() {
			continue
		}
		// 他人拥有的会话按权限跳过，不把「有这条决策」泄露给读不到它的人。
		if session.Session.Binding != nil && s.authorizeBoundSession(session, principal, c.Role, ActSessionRead) != nil {
			continue
		}
		// 无绑定的历史会话（POST /api/sessions 建的）没有项目可核，归属只能看会话自身：
		// 不是本人拥有一条都不列。native 模式的 principal 是固定的 workbench 摘要，
		// 与其创建的会话归属相同，这条判断对 native 恒真、行为不变；demo 模式则按真实
		// 网关主体收敛，避免主体 A 的待办出现在主体 B 的列表里。
		if session.Session.Binding == nil && session.OwnerDigest != principal {
			continue
		}
		dispatchID := sessionDispatchIDOf(session)
		projectID := sessionProjectIDOf(session)
		goalID := ""
		if session.Session.Binding != nil {
			goalID = session.Session.Binding.GoalID
		}
		project := byID[projectID]
		for _, record := range session.Decisions {
			// 只认等待中的 L2 / L1：L0 出生即已决，已决与到期的都不是待办。
			if record.State != domain.DecisionWaiting {
				continue
			}
			// Blocking / Informing 由投影给出，页面不再按 level 自己推一遍。
			if !record.Blocking() && !record.Informing() {
				continue
			}
			hrefValues := url.Values{"session": {session.Session.ID}, "view": {"chat"}}
			if projectID != "" {
				hrefValues = url.Values{"project": {projectID}, "session": {session.Session.ID}}
			}
			todo := decisionTodo{
				decisionView:     toDecisionView(record),
				DispatchID:       dispatchID,
				SessionID:        session.Session.ID,
				ProjectID:        projectID,
				ProjectName:      project.Name,
				ProjectArchived:  project.Archived,
				GoalID:           goalID,
				ConversationHref: "/conversation?" + hrefValues.Encode(),
			}
			if record.Blocking() {
				view.Waiting = append(view.Waiting, todo)
			} else {
				view.Informing = append(view.Informing, todo)
			}
		}
	}
	sortDecisionTodos(view.Waiting)
	sortDecisionTodos(view.Informing)
	writeJSON(w, http.StatusOK, view)
	return nil
}

// sortDecisionTodos 按请求时间从新到旧，同一时刻按会话与决策标识定序：
// 同一份账本每次读出来顺序一致，页面不会因刷新而跳行。
func sortDecisionTodos(todos []decisionTodo) {
	sort.SliceStable(todos, func(i, j int) bool {
		left, right := todos[i], todos[j]
		if left.RequestedAt != right.RequestedAt {
			return left.RequestedAt > right.RequestedAt
		}
		if left.SessionID != right.SessionID {
			return left.SessionID < right.SessionID
		}
		return left.ID < right.ID
	})
}
