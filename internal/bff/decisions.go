package bff

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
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
	// Options 是这张卡摆给人选的可选项（Gitee #IL41ZX）：有它就渲染多个选项按钮，
	// 没有就还是原来的「批准 / 驳回」两个按钮。
	Options       []domain.DecisionOption `json:"options,omitempty"`
	ActionKind    string                  `json:"actionKind,omitempty"`
	ActionPayload json.RawMessage         `json:"actionPayload,omitempty"`
	Meta          map[string]any          `json:"meta,omitempty"`
	// By 只用于识别「客户端想代填拍板人」。非空即拒；空值等价于没传。
	By string `json:"by"`
}

type agentSessionDecisionResolveInput struct {
	Resolution string `json:"resolution"`
	Decision   string `json:"decision,omitempty"`
	Reason     string `json:"reason"`
	Note       string `json:"note,omitempty"`
	// OptionKey 是这次拍板选中的选项（Gitee #IL41ZX）。字段名与 DecisionOption.Key 对齐，
	// 前端点哪个按钮就送哪个 key。有选项的卡必须给，没有选项的卡必须不给。
	OptionKey string `json:"optionKey,omitempty"`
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
		Evidence: in.Evidence, TimeoutMinutes: in.TimeoutMinutes, Options: in.Options,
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
	// optionKey 原样交给 store：哪里合法由 domain.DecisionRecord.AcceptOption 一处判，
	// 这里不先猜。选错键在追加之前被拒（400），账本一条不留。
	optionKey := strings.TrimSpace(in.OptionKey)
	_, err = s.Log.ResolveDecision(r.Context(), sessionID, decisionID, resolution, c.Role.String(), reason, optionKey)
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
		"optionKey": record.OptionKey,
	})
	resp := map[string]any{
		"dispatchId": sessionDispatchIDOf(view), "decision": toDecisionView(*record),
	}
	// 闭合 L2 拍板执行回路（#IL26GQ）：仅在人工批准且决策携带结构化动作时，校验权限并真实执行业务动作。
	var execResult *decisionExecutionResult
	if record.Resolution == domain.DecisionApproved && strings.TrimSpace(record.ActionKind) != "" {
		result := s.executeApprovedDecisionAction(r.Context(), c.Role, view, *record)
		execResult = &result
		resp["executionResult"] = result
	}
	// 结论接着往下走（Gitee #IL41ZH）：把「结论 + 执行结果」作为一条系统消息入队，模型自己续一轮。
	// 它只是把结论告诉模型，不代替人拍板：能走到这里说明 ActDecide 已经过了，store 也已落链。
	s.continueAfterDecision(r.Context(), view, *record, execResult)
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
	case errors.Is(err, store.ErrDecisionOptionInvalid):
		// 选错键是参数问题：说清楚卡上有什么，账本没有变化。
		writeDecisionProblem(w, http.StatusBadRequest, "DECISION_OPTION_INVALID", err.Error())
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
		expiredIDs, _ := s.Log.ExpireDueDecisions(ctx, id, now)
		if len(expiredIDs) == 0 {
			continue
		}
		if s.agentSessions.native {
			s.notifyNativeSession(id, "", store.FactDecisionExpired, map[string]any{"count": len(expiredIDs)})
		}
		// 到期继续与人工结论语义一致（Gitee #IL41ZH）：结论告诉模型，让它自己接着走。
		// 只续「这一趟真的到期」的那些；自动结论若出自系统派生轮，写入侧按其判据拒绝（#IL46CL）。
		if view, err := s.loadAgentSession(ctx, id); err == nil {
			s.continueExpiredDecisions(ctx, view, expiredIDs)
		}
	}
	return nil
}

// 会话创建者与拍板人都从签名 Cookie 派生，不读请求体。agentexec 的 SuperAgent 标识
// 在 resolve 路径上没有任何入口：它没有签名 Cookie，而 store 也拒绝非真人 actor。

// continueAfterDecision 把一次人工结论告诉模型，让对话自己往下走（Gitee #IL41ZH）。
//
// 为什么必须落成一条排队消息：会话队列只领「有在途轮次」或「有 state=queued 消息」的会话
// （agent_session_queue.go 的领取条件）。决策解析原先既不追加消息也不唤醒，队列就再也不会
// 领这个会话，人得再打一句话模型才动。这里落一条系统消息并 wake()，语义仍是「把结论告诉模型」，
// 不是「代替人拍板」——能走到这里说明 ActDecide 已经过了、decision.resolved 已经落链。
//
// 失败一律不改变接口结果：这条消息只是加速，写不进去时页面上的结论与执行结果照样成立；
// 写进去了但续跑失败，走既有的 session.turn.failed / SESSION_TURN_INTERRUPTED，不重投。
func (s *Server) continueAfterDecision(ctx context.Context, view store.SessionView, record domain.DecisionRecord, execResult *decisionExecutionResult) {
	if s.agentSessions == nil || !s.agentSessions.enabled() || view.Session.ID == "" {
		return
	}
	kind := store.SessionSystemDecisionApproved
	if record.Resolution == domain.DecisionRejected {
		kind = store.SessionSystemDecisionRejected
	}
	text := decisionContinuationText(record, execResult)
	if err := s.postDecisionSystemMessage(ctx, view, store.SessionSystemMessage{
		Kind: kind, DecisionID: record.ID, Level: record.Level, ActionKind: record.ActionKind,
		By: record.By, TurnRole: continuationRole(record.By, view.LastActor),
	}, text); err != nil {
		slogContinuation(view.Session.ID, record.ID, err)
	}
}

// continueExpiredDecisions 是 L1 到期的续跑出口，语义与人工结论一致（Gitee #IL41ZH）。
// 一次到期处置可能覆盖多条 L1：合成一条系统消息，正文逐条写明，账本只多一条事实。
func (s *Server) continueExpiredDecisions(ctx context.Context, view store.SessionView, expiredIDs []string) {
	if s.agentSessions == nil || !s.agentSessions.enabled() || view.Session.ID == "" {
		return
	}
	expired := make([]domain.DecisionRecord, 0, len(expiredIDs))
	for _, id := range expiredIDs {
		record := view.FindDecision(id)
		// 只续「这一趟真的到期、还没播报过」的那些：同一条 L1 只喂给模型一次。
		// 自动结论若本身出自系统派生轮（AutoContinueClosed），写入侧会拒绝，这里先跳过，
		// 免得一次到期处置把整组消息都挡在门外（Gitee #IL46CL）。
		if record == nil || record.State != domain.DecisionExpired || record.AutoContinueClosed() ||
			view.FindSystemMessageFor(record.ID) != nil {
			continue
		}
		expired = append(expired, *record)
	}
	if len(expired) == 0 {
		return
	}
	ids := make([]string, 0, len(expired))
	lines := make([]string, 0, len(expired))
	for _, record := range expired {
		ids = append(ids, record.ID)
		lines = append(lines, "「"+compactSessionSummary(record.Question, 60)+"」（L1 告知）到期待确认，按策略继续。")
	}
	first := expired[0]
	if err := s.postDecisionSystemMessage(ctx, view, store.SessionSystemMessage{
		Kind: store.SessionSystemDecisionExpired, DecisionID: first.ID, DecisionIDs: ids,
		Level: first.Level, ActionKind: first.ActionKind,
		TurnRole: continuationRole("", view.LastActor),
	}, strings.Join(lines, "\n")+"\n"+decisionContinuationHint); err != nil {
		slogContinuation(view.Session.ID, first.ID, err)
	}
}

// decisionContinuationText 拼出给人看、也给模型读的结论正文。
// 文案只描述账本里已经发生的事（谁批准/驳回、执行成功与否、错误原文），不替模型编下一步。
func decisionContinuationText(record domain.DecisionRecord, execResult *decisionExecutionResult) string {
	question := compactSessionSummary(record.Question, 120)
	action := strings.TrimSpace(record.ActionKind)
	var b strings.Builder
	switch {
	case record.Resolution == domain.DecisionApproved && action != "":
		b.WriteString("你批准了「" + question + "」")
		// 有选项的卡要说清「选了哪一项」：模型据此换分支，也让人回看时不必点开详情。
		// key 一并写出来：模型下一轮要用它拼参数，只给中文标签还得再翻译回去。
		if record.OptionKey != "" {
			b.WriteString("（选中：" + record.OptionLabel() + "（" + record.OptionKey + "））")
		}
		b.WriteString("（动作 " + action + "），")
		if execResult == nil {
			b.WriteString("执行结果：未执行（决策没有可执行的业务动作）。")
		} else if execResult.OK {
			b.WriteString("执行结果：" + compactSessionSummary(execResult.Summary, 300))
		} else {
			// 失败如实带上原文：模型据此决定是换方案还是回头问人，而不是当成已成功。
			msg := compactSessionSummary(execResult.Summary, 300)
			if strings.TrimSpace(execResult.Error) != "" {
				msg += "；错误原文：" + compactSessionSummary(execResult.Error, 300)
			}
			b.WriteString("执行失败：" + msg)
		}
	case record.Resolution == domain.DecisionApproved:
		b.WriteString("你批准了「" + question + "」")
		if record.OptionKey != "" {
			b.WriteString("（选中：" + record.OptionLabel() + "（" + record.OptionKey + "））")
		}
		b.WriteString("，理由：" + compactSessionSummary(record.Reason, 200) + "。")
	case record.Resolution == domain.DecisionRejected:
		b.WriteString("你驳回了「" + question + "」，理由：" + compactSessionSummary(record.Reason, 200) + "。")
	default:
		b.WriteString("「" + question + "」已有结论：" + record.Resolution + "。")
	}
	if record.By != "" {
		b.WriteString("（拍板人 " + record.By + "）")
	}
	b.WriteString("\n" + decisionContinuationHint)
	return b.String()
}

// decisionContinuationHint 说清这条消息的来路：它是系统消息，不是用户发言。
// 模型据此知道「结论已定，继续推进」，也不会把它当成新的一句需求。
const decisionContinuationHint = "（系统消息：以上是决策结论，不是用户发言。请据此继续推进下一步；需要人拍板的仍按原规则提卡等人。）"

// continuationRole 选出续跑轮的执行角色：优先结论的拍板人，其次最近一位发言的人。
// 只接受工作台四角色——系统消息不能把续跑变成 Agent 身份的执行（工具权限仍按人算）。
func continuationRole(by, lastActor string) string {
	if domain.HumanDecisionActor(by) {
		return by
	}
	if domain.HumanDecisionActor(lastActor) {
		return lastActor
	}
	return ""
}

// postDecisionSystemMessage 写入正文、追加系统消息并唤醒队列。
//
// 写之前的几道闸都只回答「这条消息会不会被队列领走」：项目已归档、执行器版本已变、
// 队列长度已满时都不落事实——排一条永远不会被领的消息只会让账本多一条读不懂的排队项。
func (s *Server) postDecisionSystemMessage(ctx context.Context, view store.SessionView, message store.SessionSystemMessage, text string) error {
	if strings.TrimSpace(text) == "" || len(text) > maxSessionInput {
		return errors.New("系统消息正文为空或超长")
	}
	if len(view.Messages)+len(view.Steers) >= maxSessionTurns {
		return errors.New("会话消息已满，不再追加系统消息")
	}
	if view.Session.Binding != nil {
		_, active, err := s.sessionProjectStatus(ctx, view.Session.Binding.ProjectID)
		if err != nil {
			return err
		}
		if !active {
			return errors.New("项目暂不可用，不续跑")
		}
	}
	if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion() {
		return errors.New("会话绑定的执行器版本已不可用，不续跑")
	}
	body := []byte(text)
	if _, _, err := s.agentSessions.transcripts.PutVerified(body); err != nil {
		return err
	}
	// 消息标识由「会话 + 决策」派生，不用正文摘要：同一句问题被两次拍板时正文可能一字不差，
	// 用正文派生会让第二条系统消息撞上第一条而整条判无效。同一决策重复处置仍拿到同一个 ID，
	// store 按 OpID 与投影双重去重。
	message.SessionMessage = store.SessionMessage{
		ID:   "cue-" + strings.TrimPrefix(artifacts.DigestOf([]byte(view.Session.ID+"\x00"+message.DecisionID+"\x00"+message.Kind)), "sha256:")[:40],
		Mode: "queue",
		Ref:  store.SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))},
	}
	_, err := s.Log.PostDecisionSystemMessage(ctx, view.Session.ID, message)
	switch {
	case err == nil:
		projectID := ""
		if view.Session.Binding != nil {
			projectID = view.Session.Binding.ProjectID
		}
		// 队列按 state=queued 领取：唤醒它，别等下一次 tick。
		s.agentSessions.wake()
		s.notifyNativeSession(view.Session.ID, projectID, store.FactSessionSystemPosted, map[string]any{
			"messageId": message.ID, "decisionId": message.DecisionID, "kind": message.Kind,
		})
		return nil
	case errors.Is(err, store.ErrSessionAutoContinueClosed), errors.Is(err, store.ErrDecisionConflict):
		// 自动结论不再叠加续跑 / 这条结论已经播报过：都不是错误，安静停下等人。
		return nil
	default:
		return err
	}
}

// slogContinuation 记录续跑投递失败。它不影响已经落链的结论，只说明这一次没有自动往下走。
func slogContinuation(sessionID, decisionID string, err error) {
	if err == nil {
		return
	}
	slog.Warn("决策结论未能自动续跑", "session", sessionID, "decision", decisionID, "err", err)
}
