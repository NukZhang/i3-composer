package bff

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) postAgentSessionSteer(w http.ResponseWriter, r *http.Request, role Role, view store.SessionView,
	in agentSessionMessageInput, ref store.SessionTranscriptRef,
) error {
	ctx := r.Context()
	id := view.Session.ID
	steerer, supported := s.agentSessions.executor.(ProjectSessionSteerer)
	for ctx.Err() == nil {
		if prior := view.FindSteer(in.ID); prior != nil {
			if prior.Ref != ref || prior.TurnID != in.ExpectedTurnID {
				writeSessionProblem(w, http.StatusConflict, "SESSION_MESSAGE_ID_CONFLICT", "同一消息标识已用于其他输入或轮次")
				return nil
			}
			writeSessionSteerReceipt(w, view, *prior)
			return nil
		}
		if !supported {
			writeSessionProblem(w, http.StatusNotImplemented, "SESSION_STEER_UNAVAILABLE", "当前执行器不支持同轮插话")
			return nil
		}
		if view.FindMessage(in.ID) != nil {
			writeSessionProblem(w, http.StatusConflict, "SESSION_MESSAGE_ID_CONFLICT", "同一消息标识已用于排队")
			return nil
		}
		if in.ExpectedTurnID == "" {
			return errBadRequest
		}
		if len(view.Messages)+len(view.Steers) >= maxSessionTurns {
			return errTooLarge
		}
		if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion() {
			writeSessionProblem(w, http.StatusConflict, "SESSION_DRAFT_CHANGED", "会话绑定的执行器版本不可用")
			return nil
		}
		if view.Active != in.ExpectedTurnID || !s.agentSessions.runtimeIsActive(id, view.Runtime) {
			writeSessionProblem(w, http.StatusConflict, "SESSION_STEER_TURN_CHANGED", "预期轮次已变化或尚未确认运行时绑定")
			return nil
		}
		_, active, err := s.sessionProjectStatus(ctx, view.Session.Binding.ProjectID)
		if err != nil {
			return err
		}
		if !active {
			writeSessionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
			return nil
		}
		if _, _, err := s.agentSessions.transcripts.PutVerified([]byte(in.Text)); err != nil {
			sessionEvidenceUnavailable(w)
			return nil
		}
		intent := store.SessionSteerIntent{MessageID: in.ID, TurnID: in.ExpectedTurnID, Ref: ref, Runtime: view.Runtime}
		// 只有本次 CAS 明确获胜才投递。重复 HTTP 请求只能回读旧意图及结果。
		_, err = s.Log.Append(ctx, store.SessionLedger(id), store.FactSessionSteerRequested, role.String(), intent,
			store.AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			return s.deliverAgentSessionSteer(w, ctx, steerer, view, intent, in.Text)
		}
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
		view, err = s.loadAgentSession(ctx, id)
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *Server) deliverAgentSessionSteer(w http.ResponseWriter, ctx context.Context, steerer ProjectSessionSteerer,
	view store.SessionView, intent store.SessionSteerIntent, input string,
) error {
	id := view.Session.ID
	// 客户端断开也不触发重投。允许已返回的证据在独立短时限内提交。
	runtimeCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	var evidence domain.ProjectSessionConsumption
	var err error
	if runtimeCtx.Err() == nil && s.agentSessions.runtimeIsActive(id, intent.Runtime) {
		evidence, err = steerer.Steer(runtimeCtx, domain.ProjectSessionSteer{SessionID: id, MessageID: intent.MessageID,
			Input: input, InputDigest: intent.Ref.Digest, Runtime: intent.Runtime})
	}
	cancel()
	typ, state := store.FactSessionSteerUnknown, "unknown"
	var payload any = map[string]string{"messageId": intent.MessageID}
	if err == nil && intent.Confirms(evidence) {
		typ, state, payload = store.FactSessionSteerConsumed, "steered", evidence
	}
	commitCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer finish()
	if err := s.finishAgentSessionSteer(commitCtx, id, intent.MessageID, typ, payload); err != nil {
		// 账本仍持有投递意图。无法核对最终事实时不得回成功或重投。
		state = "unknown"
	}
	writeSessionSteerReceipt(w, view, store.SessionSteerRecord{SessionSteerIntent: intent, State: state})
	return nil
}

func (s *Server) finishAgentSessionSteer(ctx context.Context, id, messageID, typ string, payload any) error {
	for ctx.Err() == nil {
		view, err := s.loadAgentSession(ctx, id)
		if err != nil {
			return err
		}
		prior := view.FindSteer(messageID)
		if prior == nil || prior.State != "pending" {
			return errors.New("会话没有待确认的插话意图")
		}
		_, err = s.Log.AppendOp(ctx, store.SessionLedger(id), "steer/result/"+messageID, typ, agentexec.SuperAgentID, payload,
			store.AppendCondition{AfterSeq: view.Seq})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
	return ctx.Err()
}

func writeSessionSteerReceipt(w http.ResponseWriter, view store.SessionView, record store.SessionSteerRecord) {
	if record.State != "steered" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code": "SESSION_STEER_UNKNOWN", "unknown": true, "error": "判不了该消息是否进入原轮推理，可用同一消息标识查证",
			"messageId": record.MessageID, "turnId": record.TurnID,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"messageId": record.MessageID, "mode": "steer", "state": "steered",
		"sessionId": view.Session.ID, "dispatchId": view.Session.Binding.DispatchID, "turnId": record.TurnID})
}
