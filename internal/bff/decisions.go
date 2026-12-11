package bff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 ISS-10 的拍板接口：发起请求、落人工结论、读列表。
//
// 三条硬语义在这里收口（其余判据在 domain 与 store，同一份规则不复制第二遍）：
//
//  1. L2 必须带证据：没有证据的请求在追加事实之前就被拒（422），账本一条不留。
//     这不是礼仪问题——没有差异、影响面与可选项，人只能凭感觉批，批完也无法复核。
//  2. by 只取服务端会话。请求体代填 by 会被拒（403），响应的 by 来自签名 Cookie。
//  3. 私有决策沿用项目会话的主体权限。发起仍须作者授权，拍板对四种已获准角色开放。
//     拍板另需 ActDecide，store 仍校验人工 actor，保证旧事实按原有规则重放。
//
// 级别判定依据（为什么不按动作名二次猜）：动作属于哪一级由发起方写进事实，
// 审计可回看；投影按事实里的 level 走。按动作名猜会让旧账本在新规则下改判（宪法 II）。

type agentSessionDecisionInput struct {
	ID       string `json:"id"`
	Level    string `json:"level"`
	Question string `json:"question"`
	// Evidence 是引用而非正文：种类、标识、内容摘要。正文留在产物仓库或 Git。
	Evidence       []domain.DecisionEvidence `json:"evidence"`
	TimeoutMinutes int                       `json:"timeoutMinutes"`
	ActionKind     string                    `json:"actionKind,omitempty"`
	ActionPayload  json.RawMessage           `json:"actionPayload,omitempty"`
	Meta           map[string]any            `json:"meta,omitempty"`
	// By 只用于识别「客户端想代填拍板人」。非空即拒；空值等价于没传。
	By string `json:"by"`
}

type agentSessionDecisionResolveInput struct {
	Resolution string `json:"resolution"`
	Decision   string `json:"decision,omitempty"`
	Reason     string `json:"reason"`
	Note       string `json:"note,omitempty"`
	// By 同上：结论的执行者只能来自服务端会话。
	By string `json:"by"`
}

func (in agentSessionDecisionResolveInput) normalized(native bool) (resolution, reason string) {
	resolution = strings.TrimSpace(in.Resolution)
	if resolution == "" {
		switch strings.ToLower(strings.TrimSpace(in.Decision)) {
		case "approve", "approved":
			resolution = domain.DecisionApproved
		case "reject", "rejected":
			resolution = domain.DecisionRejected
		default:
			resolution = strings.TrimSpace(in.Decision)
		}
	}
	reason = strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = strings.TrimSpace(in.Note)
	}
	if reason == "" && native {
		if resolution == domain.DecisionApproved {
			reason = "确认批准执行"
		} else if resolution == domain.DecisionRejected {
			reason = "已驳回"
		}
	}
	return resolution, reason
}

// decisionView 是列表与回执的形状：记录本身 + 两个派生标记。
// blocking / informing 由投影算出来，页面不用再按 level 自己推一遍。
type decisionView struct {
	domain.DecisionRecord
	Blocking  bool `json:"blocking"`
	Informing bool `json:"informing"`
}

func toDecisionView(record domain.DecisionRecord) decisionView {
	return decisionView{DecisionRecord: record, Blocking: record.Blocking(), Informing: record.Informing()}
}

func (s *Server) registerDecisionRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/dispatches/{id}/decisions", s.wrap(s.requestAgentSessionDecision))
	m.HandleFunc("POST /api/dispatches/{id}/decisions/{decisionID}/resolve", s.wrap(s.resolveAgentSessionDecision))
	m.HandleFunc("GET /api/dispatches/{id}/decisions", s.wrap(s.listAgentSessionDecisions))
	// 原生会话直连路由别名（#IL26GQ）：与 /api/dispatches/super-{id}/decisions 共用同一份账本与执行逻辑。
	m.HandleFunc("POST /api/sessions/{id}/decisions", s.wrap(s.requestAgentSessionDecisionBySession))
	m.HandleFunc("POST /api/sessions/{id}/decisions/{decisionID}/resolve", s.wrap(s.resolveAgentSessionDecisionBySession))
	m.HandleFunc("GET /api/sessions/{id}/decisions", s.wrap(s.listAgentSessionDecisionsBySession))
	// 通知页的「等你拍板 / 知会你」（ISS-11）：按会话索引把各派发的待办合并成一份。
	m.HandleFunc("GET /api/decisions", s.wrap(s.listDecisionTodos))
}

func writeDecisionProblem(w http.ResponseWriter, status int, code, message string) {
	writeSessionProblem(w, status, code, message)
}

func decisionDispatch(id string) (string, bool) {
	return strings.CutPrefix(id, "super-")
}

func (s *Server) authorizedDecisionSession(w http.ResponseWriter, r *http.Request, c reqCtx, act Act, bySessionID bool) (store.SessionView, string, error) {
	principal, err := s.authorizeAgentSession(w, r, c, act != ActSessionRead)
	if err != nil {
		return store.SessionView{}, "", err
	}
	if err := c.require(act); err != nil {
		return store.SessionView{}, "", err
	}
	if !s.agentSessions.native && !s.agentSessions.authorizeProject(principal, c.Role, act) {
		return store.SessionView{}, "", ErrForbidden
	}
	sessionID := c.ItemID
	if !bySessionID {
		var coordinator bool
		sessionID, coordinator = decisionDispatch(c.ItemID)
		if !coordinator {
			return store.SessionView{}, "", ErrForbidden
		}
	}
	view, err := s.readAgentSession(r, sessionID)
	if errors.Is(err, errNotFound) {
		return store.SessionView{}, "", ErrForbidden
	}
	if err != nil {
		return store.SessionView{}, "", err
	}
	if view.Session.Binding != nil {
		// 先核对项目和所有者，未获授权的调用者无法从响应判断派发是否存在。
		if err := s.authorizeBoundSession(view, principal, c.Role, act); err != nil {
			return store.SessionView{}, "", err
		}
		if !bySessionID && view.Session.Binding.DispatchID != c.ItemID {
			return store.SessionView{}, "", ErrForbidden
		}
	} else {
		// 无绑定会话没有项目可核，归属仍只认会话所有者（评审 P1）：
		// native 模式的 principal 固定为 workbench 摘要，与其创建的会话一致；
		// demo 模式按真实网关主体收敛，他人既不能发起也不能看到这里的决策。
		if !s.agentSessions.openToWorkbench() || view.Session.AgentID != "superagent" || view.OwnerDigest != principal {
			return store.SessionView{}, "", ErrForbidden
		}
	}
	return view, principal, nil
}

func sessionDispatchIDOf(view store.SessionView) string {
	if view.Session.Binding != nil && view.Session.Binding.DispatchID != "" {
		return view.Session.Binding.DispatchID
	}
	return "super-" + view.Session.ID
}

func sessionProjectIDOf(view store.SessionView) string {
	if view.Session.Binding != nil {
		return view.Session.Binding.ProjectID
	}
	return ""
}

func (s *Server) requestAgentSessionDecision(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.handleRequestAgentSessionDecision(w, r, c, false)
}

func (s *Server) requestAgentSessionDecisionBySession(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.handleRequestAgentSessionDecision(w, r, c, true)
}

func (s *Server) handleRequestAgentSessionDecision(w http.ResponseWriter, r *http.Request, c reqCtx, bySessionID bool) error {
	view, _, err := s.authorizedDecisionSession(w, r, c, ActSessionSend, bySessionID)
	if err != nil {
		return err
	}
	sessionID := view.Session.ID
	var in agentSessionDecisionInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if in.By != "" {
		// 代填拍板人是身份冒认，不是参数错误：按越权处理，且不落任何事实。
		writeDecisionProblem(w, http.StatusForbidden, "DECISION_BY_FROM_SESSION", "拍板人只能取服务端会话，请求体不得指定 by")
		return nil
	}
	projectID := sessionProjectIDOf(view)
	if projectID != "" {
		_, active, err := s.sessionProjectStatus(r.Context(), projectID)
		if err != nil {
			return err
		}
		if !active {
			writeDecisionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
			return nil
		}
	}
	req := domain.DecisionRequest{
		ID: in.ID, Level: in.Level, Question: in.Question,
		Evidence: in.Evidence, TimeoutMinutes: in.TimeoutMinutes,
		ActionKind: in.ActionKind, ActionPayload: in.ActionPayload, Meta: in.Meta,
	}
	_, err = s.Log.RequestDecision(r.Context(), sessionID, c.Role.String(), req)
	if err != nil {
		return writeDecisionStoreError(w, err)
	}
	view, err = s.readAgentSession(r, sessionID)
	if err != nil {
		return err
	}
	record := view.FindDecision(in.ID)
	if record == nil {
		return errNotFound
	}
	s.notifyNativeSession(sessionID, projectID, store.FactDecisionRequested, map[string]any{
		"decisionId": record.ID, "level": record.Level, "state": record.State,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"dispatchId": sessionDispatchIDOf(view), "decision": toDecisionView(*record),
	})
	return nil
}

func (s *Server) resolveAgentSessionDecision(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.handleResolveAgentSessionDecision(w, r, c, false)
}

func (s *Server) resolveAgentSessionDecisionBySession(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.handleResolveAgentSessionDecision(w, r, c, true)
}

func (s *Server) handleResolveAgentSessionDecision(w http.ResponseWriter, r *http.Request, c reqCtx, bySessionID bool) error {
	view, _, err := s.authorizedDecisionSession(w, r, c, ActDecide, bySessionID)
	if err != nil {
		return err
	}
	sessionID := view.Session.ID
	projectID := sessionProjectIDOf(view)
	if projectID != "" {
		_, active, err := s.sessionProjectStatus(r.Context(), projectID)
		if err != nil {
			return err
		}
		if !active {
			writeDecisionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
			return nil
		}
	}
	var in agentSessionDecisionResolveInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if in.By != "" {
		// 代填拍板人是身份冒认，不是参数错误：按越权处理，且不落任何事实。
		writeDecisionProblem(w, http.StatusForbidden, "DECISION_BY_FROM_SESSION", "拍板人只能取服务端会话，请求体不得指定 by")
		return nil
	}
	// 省略理由的放宽只给原生工作台模式：页面就在这里让本人当场点确认，结论有操作上下文。
	// 演示模式走网关主体，与试点一致要求 reason，L2 结论不能缺人工依据（评审 P2-1）。
	resolution, reason := in.normalized(s.agentSessions.native)
	decisionID := r.PathValue("decisionID")
	_, err = s.Log.ResolveDecision(r.Context(), sessionID, decisionID, resolution, c.Role.String(), reason)
	if err != nil {
		return writeDecisionStoreError(w, err)
	}
	view, err = s.readAgentSession(r, sessionID)
	if err != nil {
		return err
	}
	record := view.FindDecision(decisionID)
	if record == nil {
		return errNotFound
	}
	s.notifyNativeSession(sessionID, projectID, store.FactDecisionResolved, map[string]any{
		"decisionId": record.ID, "resolution": record.Resolution, "by": record.By,
	})
	resp := map[string]any{
		"dispatchId": sessionDispatchIDOf(view), "decision": toDecisionView(*record),
	}
	// 闭合 L2 拍板执行回路（#IL26GQ）：仅在人工批准且决策携带结构化动作时，校验权限并真实执行业务动作。
	if record.Resolution == domain.DecisionApproved && strings.TrimSpace(record.ActionKind) != "" {
		execResult := s.executeApprovedDecisionAction(r.Context(), c.Role, view, *record)
		resp["executionResult"] = execResult
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) listAgentSessionDecisions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.handleListAgentSessionDecisions(w, r, c, false)
}

func (s *Server) listAgentSessionDecisionsBySession(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.handleListAgentSessionDecisions(w, r, c, true)
}

func (s *Server) handleListAgentSessionDecisions(w http.ResponseWriter, r *http.Request, c reqCtx, bySessionID bool) error {
	view, principal, err := s.authorizedDecisionSession(w, r, c, ActSessionRead, bySessionID)
	if err != nil {
		return err
	}
	// 拍板能力独立于消息发送能力。读时给页面动作提示，写入仍须重新校验权限和项目状态。
	canResolve := c.can(ActDecide) && (view.Session.Binding == nil || s.authorizeBoundSession(view, principal, c.Role, ActDecide) == nil)
	inactive := false
	projectID := sessionProjectIDOf(view)
	if canResolve && projectID != "" {
		_, active, err := s.sessionProjectStatus(r.Context(), projectID)
		if err != nil {
			return err
		}
		inactive = !active
	}
	decisions := make([]decisionView, 0, len(view.Decisions))
	for _, record := range view.Decisions {
		decisions = append(decisions, toDecisionView(record))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dispatchId": sessionDispatchIDOf(view), "decisions": decisions,
		"canResolve": canResolve && !inactive, "projectInactive": inactive,
	})
	return nil
}

// writeDecisionStoreError 把 store 的拒绝映射成固定状态码与机器可读的 code。
//
// 缺证据与越权都发生在追加之前，所以它们对应的响应也意味着「账本没有变化」。
func writeDecisionStoreError(w http.ResponseWriter, err error) error {
	switch {
	case errors.Is(err, store.ErrDecisionEvidenceRequired):
		writeDecisionProblem(w, http.StatusUnprocessableEntity, "DECISION_EVIDENCE_REQUIRED", err.Error())
	case errors.Is(err, store.ErrDecisionInvalid):
		writeDecisionProblem(w, http.StatusBadRequest, "DECISION_INVALID", err.Error())
	case errors.Is(err, store.ErrDecisionScope):
		writeDecisionProblem(w, http.StatusForbidden, "DECISION_SCOPE_MISMATCH", err.Error())
	case errors.Is(err, store.ErrDecisionConflict):
		writeDecisionProblem(w, http.StatusConflict, "DECISION_ID_CONFLICT", err.Error())
	case errors.Is(err, store.ErrDecisionNotFound):
		writeDecisionProblem(w, http.StatusNotFound, "DECISION_NOT_FOUND", err.Error())
	case errors.Is(err, store.ErrDecisionClosed):
		writeDecisionProblem(w, http.StatusConflict, "DECISION_CLOSED", err.Error())
	case errors.Is(err, store.ErrDecisionResolveForbidden):
		writeDecisionProblem(w, http.StatusForbidden, "DECISION_RESOLVE_FORBIDDEN", err.Error())
	case errors.Is(err, store.ErrDecisionExpireForbidden):
		writeDecisionProblem(w, http.StatusConflict, "DECISION_EXPIRE_FORBIDDEN", err.Error())
	default:
		return err
	}
	return nil
}

// expireAgentSessionDecisions 是 L1「告知」的到期出口：只给到期的 L1 落 decision.expired。
//
// 为什么放到会话调度循环里而不是加一条新的后台计时器：会话调度已经在按固定节奏读索引，
// 到期处置与它共用同一份「哪些会话是活的」判断，少一处会漂移的状态。
// L2 即使写了时限也永远不会在这里产生事实——超时保持等待，由 store.ExpireDecisions 保证。
func (s *Server) expireAgentSessionDecisions(ctx context.Context, now time.Time) error {
	if !s.agentSessions.enabled() {
		return nil
	}
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil || len(facts) == 0 {
		return err
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 单条失败不拖垮其它会话：这里只做到期处置，错过的下一轮会再试一次。
		expired, _ := s.Log.ExpireDecisions(ctx, id, now)
		if expired > 0 && s.agentSessions.native {
			s.notifyNativeSession(id, "", store.FactDecisionExpired, map[string]any{"count": expired})
		}
	}
	return nil
}

// 会话创建者与拍板人都从签名 Cookie 派生，不读请求体。agentexec 的 SuperAgent 标识
// 在 resolve 路径上没有任何入口：它没有签名 Cookie，而 store 也拒绝非真人 actor。
