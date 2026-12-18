package store

import (
	"errors"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本组用例核对 Gitee #IL41ZH 的账本与投影语义：决策结论落成系统消息、来源可分、
// 只续一轮、越权不落事实。判据只看事实类型、actor 与投影字段。

// recordSystemCue 造一条形状合法的系统消息事实并落链。
func recordSystemCue(t *testing.T, s *Store, sessionID, messageID string, message SessionSystemMessage) Fact {
	t.Helper()
	view := sessionDecisionView(t, s, sessionID)
	body := []byte("结论：" + message.DecisionID + "/" + message.Kind)
	message.SessionMessage = SessionMessage{
		ID: messageID, Mode: "queue",
		Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))},
	}
	f, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionSystemPosted, SessionSystemActor, message,
		AppendCondition{AfterSeq: view.Seq})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestDecisionSystemMessageIsQueuedAndDistinguishable 核对「系统消息入队且来源可分」：
// 投影里 state=queued、Kind 与 DecisionID 可读，actor 是系统主体而不是人；
// 人发的消息 Kind 为空——续跑判据就靠这一条，不看正文。
func TestDecisionSystemMessageIsQueuedAndDistinguishable(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	// 先由人发一条排队消息：系统消息与它在投影里必须分得开。
	humanBody := []byte("能不能打 tag")
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionMessagePosted, "PA",
		SessionMessage{ID: "m-1", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(humanBody), Bytes: int64(len(humanBody))}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	recordSystemCue(t, s, sessionID, "cue-1", SessionSystemMessage{
		Kind: SessionSystemDecisionApproved, DecisionID: "D-1", Level: domain.DecisionLevelApprove,
		By: "BA", TurnRole: "BA",
	})

	view := sessionDecisionView(t, s, sessionID)
	message := view.FindMessage("cue-1")
	if message == nil || message.State != "queued" || message.Actor != SessionSystemActor {
		t.Fatalf("系统消息应以 queued 状态、系统主体入账：%+v", message)
	}
	if !message.IsSystem() || message.Kind != SessionSystemDecisionApproved || message.DecisionID != "D-1" || message.TurnRole != "BA" {
		t.Fatalf("系统消息的出处字段不符：%+v", message)
	}
	// 人发的消息没有出处，续跑判据据此区分。
	if human := view.FindMessage("m-1"); human == nil || human.IsSystem() || human.Kind != "" || human.DecisionID != "" {
		t.Fatalf("人发的消息不应带系统出处：%+v", human)
	}
	// 事件流用 speaker=system 表达，页面走弱化样式，不显示成「你」。
	for _, event := range view.Events {
		if event.MessageID == "cue-1" && (event.Kind != "text" || event.Speaker != "system") {
			t.Fatalf("系统消息事件应为 text/system：%+v", event)
		}
		if event.MessageID == "m-1" && event.Speaker != "human" {
			t.Fatalf("人发的消息事件应仍是 human：%+v", event)
		}
	}
}

// TestDecisionSystemMessageReplayRejectsImpostors 核对「系统消息不能冒充结论」：
// 主体不是系统、结论对不上、决策不存在的事实，重放一律判无效。
func TestDecisionSystemMessageReplayRejectsImpostors(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	body := []byte("伪造")
	base := SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-x", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionApproved, DecisionID: "D-1", Level: domain.DecisionLevelApprove, By: "BA", TurnRole: "BA",
	}
	for _, tt := range []struct {
		name  string
		actor string
		edit  func(*SessionSystemMessage)
	}{
		{"冒充真人落账", "BA", func(*SessionSystemMessage) {}},
		{"结论方向对不上", SessionSystemActor, func(m *SessionSystemMessage) { m.Kind = SessionSystemDecisionRejected }},
		{"决策不存在", SessionSystemActor, func(m *SessionSystemMessage) { m.DecisionID = "D-404" }},
		{"拍板人对不上", SessionSystemActor, func(m *SessionSystemMessage) { m.By = "SA" }},
		{"出处不在白名单", SessionSystemActor, func(m *SessionSystemMessage) { m.Kind = "decision.whatever" }},
		{"续跑角色不是工作台角色", SessionSystemActor, func(m *SessionSystemMessage) { m.TurnRole = "superagent" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, sessionID, _ := seedBoundSession(t, "p1")
			if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
				ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
				t.Fatal(err)
			}
			message := base
			tt.edit(&message)
			view := sessionDecisionView(t, s, sessionID)
			if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionSystemPosted, tt.actor, message,
				AppendCondition{AfterSeq: view.Seq}); err != nil {
				t.Fatal(err)
			}
			if _, err := ProjectSession(sessionID, mustLoad(t, s, sessionID)); err == nil {
				t.Fatal("投影接受了不该存在的系统消息")
			}
		})
	}
}

// TestPostDecisionSystemMessageGuards 核对写入侧的三道闸：
// 结论没落链、同一条结论重复播报、续跑轮里再提的卡，都不落事实。
func TestPostDecisionSystemMessageGuards(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	message := SessionSystemMessage{
		Kind: SessionSystemDecisionApproved, DecisionID: "D-1", Level: domain.DecisionLevelApprove, By: "BA", TurnRole: "BA",
	}
	body := []byte("结论")
	message.SessionMessage = SessionMessage{ID: "cue-1", Mode: "queue",
		Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}}

	// 1. 结论还没落链：拒绝，账本不变。
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatal(err)
	}
	before := len(mustLoad(t, s, sessionID))
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrDecisionInvalid) {
		t.Fatalf("结论未落链时应拒绝：%v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("被拒的系统消息落进了账本：%d → %d", before, got)
	}

	// 2. 正常落一条，同一决策再播报一遍：拒绝，账本不变。
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); err != nil {
		t.Fatal(err)
	}
	before = len(mustLoad(t, s, sessionID))
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("同一条结论应只播报一次：%v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("重复播报落进了账本：%d → %d", before, got)
	}
}

// TestDecisionInContinuationTurnStopsAutoContinue 核对「续跑轮里提出的卡不再自动续」：
// 提出时正在执行的那一轮是系统消息，投影把它标成 AutoContinue，写入侧据此拒绝再落系统消息。
func TestDecisionInContinuationTurnStopsAutoContinue(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "第一次拍板", Evidence: evidenceFixture("first"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "先批", ""); err != nil {
		t.Fatal(err)
	}
	recordSystemCue(t, s, sessionID, "cue-1", SessionSystemMessage{
		Kind: SessionSystemDecisionApproved, DecisionID: "D-1", Level: domain.DecisionLevelApprove, By: "BA", TurnRole: "BA",
	})
	// 队列领走这条系统消息：在途轮次就是它。
	view := sessionDecisionView(t, s, sessionID)
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionTurnStarted, "superagent",
		SessionTurnStarted{MessageID: "cue-1"}, AppendCondition{AfterSeq: view.Seq}); err != nil {
		t.Fatal(err)
	}
	// 续跑这一轮里再提一张 L2。
	if _, err := s.RequestDecision(t.Context(), sessionID, "superagent", domain.DecisionRequest{
		ID: "D-2", Level: domain.DecisionLevelApprove, Question: "续跑里再问", Evidence: evidenceFixture("second"),
	}); err != nil {
		t.Fatal(err)
	}
	if record := findDecision(t, s, sessionID, "D-2"); record == nil || !record.AutoContinue {
		t.Fatalf("续跑轮里提出的卡应被标成 AutoContinue：%+v", record)
	}
	// 收尾这一轮，再拍 D-2：写入侧拒绝落系统消息——不续跑，正常停下等人。
	view = sessionDecisionView(t, s, sessionID)
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionTurnFailed, "superagent",
		SessionTurnFailure{MessageID: "cue-1", Code: "SESSION_DRAFT_FAILED"}, AppendCondition{AfterSeq: view.Seq}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-2", domain.DecisionApproved, "BA", "再批一次", ""); err != nil {
		t.Fatal(err)
	}
	before := len(mustLoad(t, s, sessionID))
	body := []byte("续跑里的结论")
	message := SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-2", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionApproved, DecisionID: "D-2", Level: domain.DecisionLevelApprove, By: "BA", TurnRole: "BA",
	}
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrSessionAutoContinueClosed) {
		t.Fatalf("续跑轮里的卡不应再自动续：%v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("被拒的续跑落进了账本：%d → %d", before, got)
	}
}

// TestExpiredL1SystemMessageKeepsDecisionSet 核对 L1 到期合成一条系统消息可以覆盖多条决策，
// 且同一条决策不会再被重复播报（重复处置不会让模型把同一份结论读第二遍）。
func TestExpiredL1SystemMessageKeepsDecisionSet(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	for _, id := range []string{"D-L1a", "D-L1b"} {
		if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
			ID: id, Level: domain.DecisionLevelInform, Question: "已生成草稿 " + id, TimeoutMinutes: 5,
		}); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := s.ExpireDueDecisions(t.Context(), sessionID, time.Now().UTC().Add(10*time.Minute))
	if err != nil || len(ids) != 2 || ids[0] != "D-L1a" || ids[1] != "D-L1b" {
		t.Fatalf("L1 到期处置：ids=%v err=%v", ids, err)
	}
	body := []byte("两条 L1 到期")
	message := SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-l1", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionExpired, DecisionID: "D-L1a", DecisionIDs: []string{"D-L1a", "D-L1b"},
		Level: domain.DecisionLevelInform, TurnRole: "PA",
	}
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); err != nil {
		t.Fatal(err)
	}
	view := sessionDecisionView(t, s, sessionID)
	if pointer := view.FindSystemMessageFor("D-L1b"); pointer == nil || pointer.ID != "cue-l1" {
		t.Fatalf("合成消息应覆盖每一条到期决策：%+v", pointer)
	}
	// 同一条决策再播报：拒绝。
	message.SessionMessage.ID = "cue-l1-again"
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("到期结论应只播报一次：%v", err)
	}
}

// TestSystemMessageDoesNotChangeOldLedgerReplay 核对「老账本重放结果不变」：
// 没有系统消息事实的账本，投影里既没有 Kind 也没有 speaker=system 的事件。
func TestSystemMessageDoesNotChangeOldLedgerReplay(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	view := sessionDecisionView(t, s, sessionID)
	for _, message := range view.Messages {
		if message.IsSystem() {
			t.Fatalf("旧账本不应读出新字段：%+v", message)
		}
	}
	for _, event := range view.Events {
		if event.Speaker == "system" {
			t.Fatalf("旧账本不应读出系统事件：%+v", event)
		}
	}
	if record := view.FindDecision("D-1"); record.AutoContinue {
		t.Fatalf("没有续跑事实时不应标成续跑轮：%+v", record)
	}
}
