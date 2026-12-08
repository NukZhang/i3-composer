package bff

import (
	"context"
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
//  2. by 只取服务端会话。请求体里即使带了 by 也一律拒绝（400），响应的 by 永远来自
//     HMAC 签名的角色 Cookie；Agent 与请求体都写不出这一项。
//  3. SuperAgent 无 resolve 权限。resolve 只认工作台签名会话（ActDecide 只在
//     workbenchActs 里，guestActs 没有它）；Agent 的接入凭据（X-I3-Session-Key）
//     不参与 resolve 鉴权，就算带着它也只会得到 403。store 再按 actor 判一次，
//     连未来某条绕过 BFF 的路径也写不进「superagent 拍板」。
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
	// By 只用于识别「客户端想代填拍板人」。非空即拒；空值等价于没传。
	By string `json:"by"`
}

type agentSessionDecisionResolveInput struct {
	Resolution string `json:"resolution"`
	Reason     string `json:"reason"`
	// By 同上：结论的执行者只能来自服务端会话。
	By string `json:"by"`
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
	// 通知页的「等你拍板 / 知会你」（ISS-11）：按会话索引把各派发的待办合并成一份。
	m.HandleFunc("GET /api/decisions", s.wrap(s.listDecisionTodos))
}

// decisionDispatch 从「super-<sessionId>」解析派发对应的会话。
// 与消息口同一条约定：派发号由会话绑定派生，客户端不能自带一个别的派发号来借道。
func decisionDispatch(id string) (string, bool) {
	sessionID, ok := strings.CutPrefix(id, "super-")
	return sessionID, ok
}

func writeDecisionProblem(w http.ResponseWriter, status int, code, message string) {
	writeSessionProblem(w, status, code, message)
}

func (s *Server) requestAgentSessionDecision(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 发起请求可以由会话作者（人）发起，也可以经由受信网关的 Agent 发起；两种入口
	// 都要求签名会话 + 接入凭据，但 actor 一律取签名 Cookie 的角色，不取请求体。
	// superagent 这个会话所有者发起 L2 请求是合法的：SuperAgent 不能拍板，
	// 但可以把「这里需要人拍板」的事实摆出来（ISS-10 的验收针对的是 resolve）。
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	project := s.agentSessions.project
	if project == nil || !project.canAuthor(principal, c.Role) {
		return ErrForbidden
	}
	sessionID, coordinator := decisionDispatch(c.ItemID)
	if !coordinator {
		return ErrForbidden
	}
	view, err := s.readAgentSession(r, sessionID)
	if err != nil {
		return err
	}
	if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
		return err
	}
	var in agentSessionDecisionInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if in.By != "" {
		// 代填拍板人是身份冒认，不是参数错误：按越权处理，且不落任何事实。
		writeDecisionProblem(w, http.StatusForbidden, "DECISION_BY_FROM_SESSION", "拍板人只能取服务端会话，请求体不得指定 by")
		return nil
	}
	_, active, err := s.sessionProjectStatus(r.Context(), view.Session.Binding.ProjectID)
	if err != nil {
		return err
	}
	if !active {
		writeDecisionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
		return nil
	}
	req := domain.DecisionRequest{
		ID: in.ID, Level: in.Level, Question: in.Question,
		Evidence: in.Evidence, TimeoutMinutes: in.TimeoutMinutes,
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
	writeJSON(w, http.StatusCreated, map[string]any{
		"dispatchId": view.Session.Binding.DispatchID, "decision": toDecisionView(*record),
	})
	return nil
}

func (s *Server) resolveAgentSessionDecision(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 只有工作台签名会话能拍板：签名 Cookie 是人的凭证，Agent 的接入凭据不是。
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActDecide); err != nil {
		return err
	}
	sessionID, coordinator := decisionDispatch(c.ItemID)
	if !coordinator {
		return ErrForbidden
	}
	view, err := s.readAgentSession(r, sessionID)
	if err != nil {
		return err
	}
	if view.Session.Binding == nil || view.Session.Binding.DispatchID != c.ItemID {
		return errNotFound
	}
	_, active, err := s.sessionProjectStatus(r.Context(), view.Session.Binding.ProjectID)
	if err != nil {
		return err
	}
	if !active {
		writeDecisionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
		return nil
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
	if c.Role != RoleBA && c.Role != RolePA && c.Role != RoleDA && c.Role != RoleSA {
		// 角色来自签名 Cookie，非法值在 Sessions.read 里就被挡掉了；这里再判一次，
		// 是为了让「resolve 只认四种工作台角色」与 domain.HumanDecisionActor 一一对应。
		return ErrForbidden
	}
	decisionID := r.PathValue("decisionID")
	_, err = s.Log.ResolveDecision(r.Context(), sessionID, decisionID, in.Resolution, c.Role.String(), in.Reason)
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
	writeJSON(w, http.StatusOK, map[string]any{
		"dispatchId": view.Session.Binding.DispatchID, "decision": toDecisionView(*record),
	})
	return nil
}

func (s *Server) listAgentSessionDecisions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 读决策需要签名会话；写结论另有 ActDecide，读列表沿用只读的 ActView。
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActView); err != nil {
		return err
	}
	sessionID, coordinator := decisionDispatch(c.ItemID)
	if !coordinator {
		return ErrForbidden
	}
	view, err := s.readAgentSession(r, sessionID)
	if err != nil {
		return err
	}
	if view.Session.Binding == nil || view.Session.Binding.DispatchID != c.ItemID {
		return errNotFound
	}
	decisions := make([]decisionView, 0, len(view.Decisions))
	for _, record := range view.Decisions {
		decisions = append(decisions, toDecisionView(record))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dispatchId": view.Session.Binding.DispatchID, "decisions": decisions,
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
	if s.agentSessions == nil || s.agentSessions.project == nil {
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
		_, _ = s.Log.ExpireDecisions(ctx, id, now)
	}
	return nil
}

// 会话创建者与拍板人都从签名 Cookie 派生，不读请求体。agentexec 的 SuperAgent 标识
// 在 resolve 路径上没有任何入口：它没有签名 Cookie，而 store 也拒绝非真人 actor。
