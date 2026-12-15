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
	"sync"
	"syscall"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const maxConcurrentSessions = 8

// StartAgentSessionQueue 为独占私有卷的实例启动按会话串行、跨会话并发的轮次调度。
func (s *Server) StartAgentSessionQueue(ctx context.Context) (func(), error) {
	if !s.agentSessions.enabled() {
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
	sem := make(chan struct{}, maxConcurrentSessions)
	var wg sync.WaitGroup
	go func() {
		defer close(done)
		defer root.Close()
		defer wg.Wait()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if err := s.drainAgentSessionQueue(ctx, sem, &wg); err != nil && ctx.Err() == nil {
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
			case <-s.agentSessions.wakeCh:
			case <-ticker.C:
			}
		}
	}()
	return func() { <-done }, nil
}

// queueProjectStatus 在每一趟调度里只读一次项目列表，得到「仍存在且未归档」的项目集合。
// 原生/演示模式按会话自己的绑定项目核对；试点仍用授权文件里的唯一项目，返回 nil。
func (s *Server) queueProjectStatus(ctx context.Context) (map[string]bool, error) {
	if !s.agentSessions.openToWorkbench() {
		return nil, nil
	}
	projects, err := s.loadProjects(ctx)
	if err != nil {
		return nil, err
	}
	active := make(map[string]bool, len(projects.Projects))
	for _, p := range projects.Projects {
		active[p.ID] = !p.Archived
	}
	return active, nil
}

// sessionEligibleForQueue 判断这趟调度是否该领取该会话。active 来自本趟一次的
// queueProjectStatus：归档或不存在的项目直接跳过，不占并发槽，也避免每 500ms
// 唤醒一次又在 runNextAgentSessionTurn 里因项目不可用提前返回的空转（评审 P2-2）。
func (s *Server) sessionEligibleForQueue(view store.SessionView, active map[string]bool) bool {
	// 无项目绑定的会话既可能是 SuperAgent 自由会话，也可能是指定具体 Agent 的会话（Gitee #IL2RJ3）：
	// 两者都按会话自己的当事人领取；当事人已不可对话时跳过，等下一次写入口再判。
	if view.Session.ID == "" || view.Session.AgentID == "" {
		return false
	}
	// 绑定的项目会话仍由 SuperAgent 独占：无绑定会话才走 Agent 当事人的判据。
	if view.Session.Binding == nil {
		return s.sessionAllowsAgentTurn(context.Background(), view)
	}
	if view.Session.AgentID != agentexec.SuperAgentID {
		return false
	}
	// 演示与原生模式不按单一项目名单过滤，但绑定项目必须仍可读。
	if s.agentSessions.openToWorkbench() {
		return active[view.Session.Binding.ProjectID]
	}
	project := s.agentSessions.project
	return project != nil && view.Session.Binding != nil &&
		view.Session.Binding.ProjectID == project.id && project.authors[view.OwnerDigest]
}

func (s *Server) sessionHasQueuedMessage(view store.SessionView) bool {
	if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion() {
		return false
	}
	for _, m := range view.Messages {
		if m.State == "queued" {
			return true
		}
	}
	return false
}

func (s *Server) drainAgentSessionQueue(ctx context.Context, sem chan struct{}, wg *sync.WaitGroup) error {
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil || len(facts) == 0 {
		return err
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return err
	}
	// 归档项目的会话在这里就跳过，不再领取后由 runNextAgentSessionTurn 因
	// 项目不可用提前返回——那会每 500ms 空转一次并占一个并发槽。
	active, err := s.queueProjectStatus(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.agentSessions.isInFlight(id) {
			continue
		}
		view, err := s.loadAgentSession(ctx, id)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("项目会话轮次暂不可用", "err", err)
			}
			continue
		}
		if !s.sessionEligibleForQueue(view, active) {
			continue
		}
		if view.Active == "" && !s.sessionHasQueuedMessage(view) {
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			// 全局并发槽已满，等待任一会话结束后通过 wakeCh 立即补位。
			return nil
		}
		if !s.agentSessions.tryMarkInFlight(id) {
			<-sem
			continue
		}
		wg.Add(1)
		go func(sessionID string) {
			defer func() {
				<-sem
				s.agentSessions.unmarkInFlight(sessionID)
				wg.Done()
				s.agentSessions.wake()
			}()
			fresh, err := s.loadAgentSession(ctx, sessionID)
			if err == nil && s.sessionEligibleForQueue(fresh, active) {
				err = s.runNextAgentSessionTurn(ctx, fresh)
			}
			if err != nil && ctx.Err() == nil && !errors.Is(err, store.ErrSnapshotChanged) {
				slog.Warn("项目会话轮次暂不可用", "session", sessionID, "err", err)
			}
		}(id)
	}
	return nil
}

func (s *Server) runNextAgentSessionTurn(ctx context.Context, view store.SessionView) error {
	id := view.Session.ID
	projectID := ""
	if view.Session.Binding != nil {
		projectID = view.Session.Binding.ProjectID
	}
	if view.Active != "" {
		// 唯一执行器已失去在途结果。保留可核对的 Unknown，避免自动重投给模型。
		err := s.finishAgentSessionTurn(ctx, id, view.Active, store.FactSessionTurnFailed,
			store.SessionTurnFailure{MessageID: view.Active, Code: "SESSION_TURN_INTERRUPTED", Unknown: true})
		if err == nil {
			s.notifyNativeSession(id, projectID, "session.turn.failed", map[string]any{"turnId": view.Active, "code": "SESSION_TURN_INTERRUPTED"})
		}
		return err
	}
	if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion() {
		return nil
	}
	for _, message := range view.Messages {
		if message.State != "queued" {
			continue
		}
		if projectID != "" {
			_, active, err := s.sessionProjectStatus(ctx, projectID)
			if err != nil || !active {
				return err
			}
		}
		// 在一个截止位置冻结已提交历史与新输入。后续入队只推进账本 head。
		started := store.SessionTurnStarted{MessageID: message.ID}
		if s.agentSessions.executor != nil {
			started.ExecutionID = rand.Text()
		}
		_, err := s.Log.Append(ctx, store.SessionLedger(id), store.FactSessionTurnStarted, agentexec.SuperAgentID,
			started, store.AppendCondition{AfterSeq: view.Seq})
		if err != nil {
			return err
		}
		s.notifyNativeSession(id, projectID, store.FactSessionTurnStarted, map[string]any{"turnId": message.ID})
		return s.executeAgentSessionTurn(ctx, view, message, started.ExecutionID)
	}
	return nil
}

func (s *Server) executeAgentSessionTurn(ctx context.Context, view store.SessionView, message store.SessionMessageRecord, executionID string) error {
	projectID := ""
	if view.Session.Binding != nil {
		projectID = view.Session.Binding.ProjectID
	}
	fail := func(code string, unknown bool) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := s.finishAgentSessionTurn(ctx, view.Session.ID, message.ID, store.FactSessionTurnFailed,
			store.SessionTurnFailure{MessageID: message.ID, Code: code, Unknown: unknown})
		if err == nil {
			eventType := "session.turn.failed"
			if code == "SESSION_TURN_CANCELLED" {
				eventType = "session.turn.cancelled"
			}
			s.notifyNativeSession(view.Session.ID, projectID, eventType, map[string]any{"turnId": message.ID, "code": code})
		}
		return err
	}
	input, err := s.sessionMessageText(message.Ref)
	if err != nil {
		return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
	}
	history, bytes, err := s.agentSessionHistory(view, input)
	if err != nil {
		return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
	}
	// 附件正文也吃 maxSessionContext：先按剩余预算裁剪（超出部分注明「已截断」），
	// 连裁剪后的骨架都放不下时整轮失败为 SESSION_CONTEXT_LIMIT，不静默丢历史。
	attachments, err := s.loadSessionAttachments(message.Attachments, maxSessionContext-bytes)
	if err != nil {
		if errors.Is(err, errSessionEvidence) {
			return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
		}
		return fail("SESSION_CONTEXT_LIMIT", false)
	}
	composed := agentexec.ComposeUserInput(input, attachments)
	bytes += len(composed) - len(input)
	if bytes >= maxSessionContext || len(history) >= maxSessionTurns {
		return fail("SESSION_CONTEXT_LIMIT", false)
	}
	applied, err := s.projectRulePrompt(ctx, projectID)
	if err != nil {
		return err
	}
	turnCtx, cancel := context.WithCancel(ctx)
	activeRun := s.agentSessions.registerRun(view.Session.ID, message.ID, cancel)
	defer func() {
		s.agentSessions.unregisterRun(view.Session.ID, activeRun)
		cancel()
	}()
	// 具体 Agent 的会话（Gitee #IL2RJ3）不经过项目协调执行器：那里挂着 SuperAgent 的业务工具
	// 与 dispatch 身份，换一个 Agent 去用会把准入与拍板绕过去。它只按自己的定义作答。
	reply, runModel, err := "", "", error(nil)
	if view.Session.AgentID == agentexec.SuperAgentID {
		reply, err = s.runProjectSessionExecutor(turnCtx, view, message, executionID, history, input, attachments, applied.Block)
	} else {
		reply, runModel, err = s.runAgentSessionTurn(turnCtx, view, message, history, input, attachments, applied.Block)
	}
	if activeRun.cancelled.Load() && ctx.Err() == nil {
		commitCtx, commitCancel := context.WithTimeout(ctx, 5*time.Second)
		defer commitCancel()
		commitErr := s.finishAgentSessionTurn(commitCtx, view.Session.ID, message.ID, store.FactSessionTurnFailed,
			store.SessionTurnFailure{MessageID: message.ID, Code: "SESSION_TURN_CANCELLED", Unknown: false})
		if commitErr == nil {
			s.notifyNativeSession(view.Session.ID, projectID, "session.turn.cancelled", map[string]any{"turnId": message.ID})
		}
		return commitErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(reply) == "" {
		return fail("SESSION_DRAFT_FAILED", true)
	}
	if len(reply) > maxSessionReply || bytes+len(reply) > maxSessionContext {
		return fail("SESSION_CONTEXT_LIMIT", false)
	}
	var modelName, rev string
	// 演示与原生模式都记录当轮实际使用的模型与草稿版本，事后可核对「这句话是哪版
	// 提示词和模型答的」。模型选择是每轮参数（Gitee #IL2D3K）：转录写实际值，
	// 账本事实另存请求值，覆盖与默认可以分开核对。
	if s.agentSessions.openToWorkbench() {
		modelName, rev = s.agentSessions.draft.ModelName(), s.agentSessions.draft.Revision()
		if message.Model != "" {
			modelName = message.Model
		}
		if runModel != "" {
			modelName = runModel
		}
	}
	ref, err := s.putAgentSessionTranscriptMeta(input, reply, modelName, rev, message.PageContext)
	if err != nil {
		return fail("SESSION_TRANSCRIPT_UNAVAILABLE", true)
	}
	if err := s.finishAgentSessionTurn(ctx, view.Session.ID, message.ID, store.FactSessionAppended,
		store.SessionTurn{ID: message.ID, Kind: "text", Status: "completed", Ref: ref, Model: modelName,
			Revision: rev, RequestedModel: message.Model}); err != nil {
		return err
	}
	// 规则印记与回复同一轮落账，见 recordRuleApplied 的取舍说明。具体 Agent 的会话按它自己的 ID
	// 落印记（与平台员工派发同一口径），回查时认得出是哪位答的这一轮。
	ruleActor, ruleKey := agentexec.SuperAgentID, "session-turn/"+message.ID
	if view.Session.AgentID != "" && view.Session.AgentID != agentexec.SuperAgentID {
		ruleActor = view.Session.AgentID
		ruleKey = "agent-turn/" + view.Session.AgentID + "/" + message.ID
	}
	s.recordRuleApplied(ctx, ruleActor, ruleKey, projectID, applied)
	s.notifyNativeSession(view.Session.ID, projectID, "session.turn.completed", map[string]any{"turnId": message.ID})
	return nil
}

func (s *Server) agentSessionHistory(view store.SessionView, input string) ([]domain.SessionTranscript, int, error) {
	history := make([]domain.SessionTranscript, 0, len(view.Turns))
	bytes := len(input)
	for _, record := range view.Turns {
		turn, err := s.sessionTranscript(record.Ref)
		if err != nil {
			// 原生模式跳过磁盘缺失的历史轮次，允许用户在同一会话继续发送新消息并落盘新转录；
			// 外部受信网关模式维持严格失败语义，拒绝在缺失历史证据下继续推理（#IL27G6）。
			if s.agentSessions.isNativeMode() && errors.Is(err, errSessionEvidence) {
				slog.Warn("原生会话历史轮次转录缺失，续聊上下文跳过该轮", "session", view.Session.ID, "turn", record.ID)
				continue
			}
			return nil, 0, err
		}
		bytes += len(turn.Input) + len(turn.Reply)
		history = append(history, turn)
	}
	return history, bytes, nil
}

func (s *Server) putAgentSessionTranscript(input, reply string) (store.SessionTranscriptRef, error) {
	return s.putAgentSessionTranscriptMeta(input, reply, "", "", nil)
}

func (s *Server) putAgentSessionTranscriptMeta(input, reply, model, revision string, pageCtx *domain.SessionPageContext) (store.SessionTranscriptRef, error) {
	body, err := json.Marshal(domain.SessionTranscript{
		Version: 1, Input: input, Reply: reply, Model: model, Revision: revision, PageContext: pageCtx,
	})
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
