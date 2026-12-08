package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// StartAgentSessionQueue 仅为独占私有卷的单实例试点启动轮次调度。
func (s *Server) StartAgentSessionQueue(ctx context.Context) (func(), error) {
	if s.agentSessions == nil || s.agentSessions.project == nil {
		return func() {}, nil
	}
	root, err := os.Open(s.agentSessions.transcripts.Root())
	if err != nil {
		return nil, err
	}
	// 重启后可判定旧进程已退出。独立私有卷的两个副本不属于这个试点的部署方式。
	if err := syscall.Flock(int(root.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		root.Close()
		return nil, fmt.Errorf("项目会话需要独占可加锁的私有卷：%w", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer root.Close()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if err := s.drainAgentSessionQueue(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("项目会话队列暂不可用", "err", err)
			}
			// 到期处置挂在同一轮调度里（ISS-10）：只给到期的 L1 落 decision.expired，
			// L2 超时仍保持等待。它不写日志、不重试模型，失败只影响这一轮。
			if err := s.expireAgentSessionDecisions(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
				slog.Warn("拍板到期处置暂不可用", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { <-done }, nil
}

func (s *Server) drainAgentSessionQueue(ctx context.Context) error {
	project := s.agentSessions.project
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
		view, err := s.loadAgentSession(ctx, id)
		if err == nil && view.Session.Binding != nil && view.Session.Binding.ProjectID == project.id &&
			view.Session.AgentID == agentexec.SuperAgentID && project.authors[view.OwnerDigest] {
			err = s.runNextAgentSessionTurn(ctx, view)
		}
		if err != nil && ctx.Err() == nil && !errors.Is(err, store.ErrSnapshotChanged) {
			slog.Warn("项目会话轮次暂不可用", "err", err)
		}
	}
	return nil
}

func (s *Server) runNextAgentSessionTurn(ctx context.Context, view store.SessionView) error {
	id := view.Session.ID
	if view.Active != "" {
		// 唯一执行器已失去在途结果。保留可核对的 Unknown，避免自动重投给模型。
		return s.finishAgentSessionTurn(ctx, id, view.Active, store.FactSessionTurnFailed,
			store.SessionTurnFailure{MessageID: view.Active, Code: "SESSION_TURN_INTERRUPTED", Unknown: true})
	}
	if view.Session.DraftVersion != s.agentSessions.projectVersion() {
		return nil
	}
	for _, message := range view.Messages {
		if message.State != "queued" {
			continue
		}
		_, active, err := s.sessionProjectStatus(ctx, view.Session.Binding.ProjectID)
		if err != nil || !active {
			return err
		}
		// 在一个截止位置冻结已提交历史与新输入。后续入队只推进账本 head。
		started := store.SessionTurnStarted{MessageID: message.ID}
		if s.agentSessions.executor != nil {
			started.ExecutionID = rand.Text()
		}
		_, err = s.Log.Append(ctx, store.SessionLedger(id), store.FactSessionTurnStarted, agentexec.SuperAgentID,
			started, store.AppendCondition{AfterSeq: view.Seq})
		if err != nil {
			return err
		}
		return s.executeAgentSessionTurn(ctx, view, message, started.ExecutionID)
	}
	return nil
}

func (s *Server) executeAgentSessionTurn(ctx context.Context, view store.SessionView, message store.SessionMessageRecord, executionID string) error {
	fail := func(code string, unknown bool) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.finishAgentSessionTurn(ctx, view.Session.ID, message.ID, store.FactSessionTurnFailed,
			store.SessionTurnFailure{MessageID: message.ID, Code: code, Unknown: unknown})
	}
	input, err := s.sessionMessageText(message.Ref)
	if err != nil {
		return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
	}
	history, bytes, err := s.agentSessionHistory(view, input)
	if err != nil {
		return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
	}
	if bytes >= maxSessionContext || len(history) >= maxSessionTurns {
		return fail("SESSION_CONTEXT_LIMIT", false)
	}
	applied, err := s.projectRulePrompt(ctx, view.Session.Binding.ProjectID)
	if err != nil {
		return err
	}
	reply, err := s.runProjectSessionExecutor(ctx, view, message.ID, executionID, history, input, applied.Block)
	if err != nil || strings.TrimSpace(reply) == "" {
		return fail("SESSION_DRAFT_FAILED", true)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(reply) > maxSessionReply || bytes+len(reply) > maxSessionContext {
		return fail("SESSION_CONTEXT_LIMIT", false)
	}
	ref, err := s.putAgentSessionTranscript(input, reply)
	if err != nil {
		return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
	}
	if err := s.finishAgentSessionTurn(ctx, view.Session.ID, message.ID, store.FactSessionAppended,
		store.SessionTurn{ID: message.ID, Kind: "text", Status: "completed", Ref: ref}); err != nil {
		return err
	}
	// 规则印记与回复同一轮落账，见 recordRuleApplied 的取舍说明。
	s.recordRuleApplied(ctx, agentexec.SuperAgentID, "session-turn/"+message.ID, view.Session.Binding.ProjectID, applied)
	return nil
}

func (s *Server) agentSessionHistory(view store.SessionView, input string) ([]domain.SessionTranscript, int, error) {
	history := make([]domain.SessionTranscript, 0, len(view.Turns))
	bytes := len(input)
	for _, record := range view.Turns {
		turn, err := s.sessionTranscript(record.Ref)
		if err != nil {
			return nil, 0, err
		}
		bytes += len(turn.Input) + len(turn.Reply)
		history = append(history, turn)
	}
	return history, bytes, nil
}

func (s *Server) putAgentSessionTranscript(input, reply string) (store.SessionTranscriptRef, error) {
	body, err := json.Marshal(domain.SessionTranscript{Version: 1, Input: input, Reply: reply})
	if err != nil {
		return store.SessionTranscriptRef{}, err
	}
	digest, size, err := s.agentSessions.transcripts.PutVerified(body)
	return store.SessionTranscriptRef{Digest: digest, Bytes: size}, err
}

func (s *Server) finishAgentSessionTurn(ctx context.Context, id, messageID, typ string, payload any) error {
	for ctx.Err() == nil {
		view, err := s.loadAgentSession(ctx, id)
		if err != nil {
			return err
		}
		if view.Active != messageID {
			if message := view.FindMessage(messageID); message != nil && (message.State == "completed" || message.State == "failed") {
				return nil
			}
			return errors.New("会话已失去原活动轮次")
		}
		// 排队可能刚推进 head。只重试提交同一轮结果，不再次执行模型。
		_, err = s.Log.AppendOp(ctx, store.SessionLedger(id), "finish/"+messageID, typ, agentexec.SuperAgentID,
			payload, store.AppendCondition{AfterSeq: view.Seq})
		if !errors.Is(err, store.ErrSnapshotChanged) && !errors.Is(err, store.ErrAppendBusy) {
			return err
		}
	}
	return ctx.Err()
}
