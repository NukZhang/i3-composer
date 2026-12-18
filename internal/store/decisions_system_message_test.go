package store

import (
	"encoding/json"
	"errors"
	"strings"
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

// startCue 让队列领走一条系统消息：在途轮次就是它，后续提出的卡因此带上「提出于续跑轮」。
func startCue(t *testing.T, s *Store, sessionID, cueID string) {
	t.Helper()
	view := sessionDecisionView(t, s, sessionID)
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionTurnStarted, "superagent",
		SessionTurnStarted{MessageID: cueID}, AppendCondition{AfterSeq: view.Seq}); err != nil {
		t.Fatal(err)
	}
}

// endCue 收尾在途轮次（落失败即解锁，语义与队列一致：这一轮没有产出可交付的回复）。
func endCue(t *testing.T, s *Store, sessionID, cueID string) {
	t.Helper()
	view := sessionDecisionView(t, s, sessionID)
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionTurnFailed, "superagent",
		SessionTurnFailure{MessageID: cueID, Code: "SESSION_DRAFT_FAILED"}, AppendCondition{AfterSeq: view.Seq}); err != nil {
		t.Fatal(err)
	}
}

// approveAndCueInTurn 走完一跳人的拍板：落结论 → 落系统消息，之后把消息排进队列。
// 给了 nextDecisionID 时再把它当作「续跑轮里提出的卡」写进账本，并收尾那一轮——
// 它复刻生产上的顺序：BFF 先 ResolveDecision，再 PostDecisionSystemMessage，队列随后领取。
// 不给 nextDecisionID 时只落消息、不领取，调用方可以据此断言「这一条正等着队列来领」。
func approveAndCueInTurn(t *testing.T, s *Store, sessionID, decisionID, cueID, nextDecisionID, question string) {
	t.Helper()
	if _, err := s.ResolveDecision(t.Context(), sessionID, decisionID, domain.DecisionApproved, "BA", "人点过", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, systemCueMessage(cueID, decisionID)); err != nil {
		t.Fatalf("人拍板后应落系统消息 %s：%v", cueID, err)
	}
	if nextDecisionID == "" {
		return
	}
	startCue(t, s, sessionID, cueID)
	if _, err := s.RequestDecision(t.Context(), sessionID, "superagent", domain.DecisionRequest{
		ID: nextDecisionID, Level: domain.DecisionLevelApprove, Question: question, Evidence: evidenceFixture(nextDecisionID),
	}); err != nil {
		t.Fatal(err)
	}
	endCue(t, s, sessionID, cueID)
}

func systemCueMessage(cueID, decisionID string) SessionSystemMessage {
	body := []byte("结论：" + decisionID)
	return SessionSystemMessage{
		SessionMessage: SessionMessage{ID: cueID, Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionApproved, DecisionID: decisionID,
		Level: domain.DecisionLevelApprove, By: "BA", TurnRole: "BA",
	}
}

// TestHumanDecisionInContinuationTurnStillContinues 是 #IL46CL 的核心用例：
// 续跑轮里提出的卡由人批准后必须照常续跑——人能点，链路天然有界，不构成自己喂自己。
//
// 两跳链：批准卡 A → 系统消息 A → 队列领走 → 这一轮提出卡 B → 人批准 B →
// 必须再落一条 session.system.posted，且队列能再领一轮。
// 旧判据（AutoContinue 为真即拒）在这里返回 ErrSessionAutoContinueClosed，用例因此是红的。
func TestHumanDecisionInContinuationTurnStillContinues(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "第一次拍板", Evidence: evidenceFixture("first"),
	}); err != nil {
		t.Fatal(err)
	}
	approveAndCueInTurn(t, s, sessionID, "D-1", "cue-1", "D-2", "续跑轮里再问一次")

	// 投影仍如实记下「这张卡提出于系统派生轮」：字段本身不变，变的是它关不关续跑。
	if record := findDecision(t, s, sessionID, "D-2"); record == nil || !record.AutoContinue || record.Auto {
		t.Fatalf("续跑轮里提出的 L2 应带 AutoContinue、且不是自动结论：%+v", record)
	}

	// 第二跳：人批准 D-2 —— 必须落第二条系统消息，而不是安静停下。
	approveAndCueInTurn(t, s, sessionID, "D-2", "cue-2", "", "")
	view := sessionDecisionView(t, s, sessionID)
	var cues []string
	for _, message := range view.Messages {
		if message.IsSystem() {
			cues = append(cues, message.ID)
		}
	}
	if len(cues) != 2 || cues[0] != "cue-1" || cues[1] != "cue-2" {
		t.Fatalf("两跳链应各落一条系统消息，实际 %v", cues)
	}
	// 队列能领走第二条，即「再跑一轮」成立。
	if message := view.FindMessage("cue-2"); message == nil || message.State != "queued" {
		t.Fatalf("第二条系统消息应以 queued 等待领取：%+v", message)
	}
	// 再走一遍队列领取：确实还能跑一轮，不靠「事实写进去了」自证。
	startCue(t, s, sessionID, "cue-2")
	claimed := sessionDecisionView(t, s, sessionID)
	if message := claimed.FindMessage("cue-2"); message == nil || message.State != "running" || message.TurnRole != "BA" {
		t.Fatalf("第二条系统消息应被队列领走并沿用拍板角色：%+v", message)
	}
}

// TestThreeHopDecisionChainNeedsOnlyClicks 核对 PRD → AD → AT 那样的连续批准不断：
// 三跳都由人拍板，每一跳都自动续跑，人一次字都不用打。
func TestThreeHopDecisionChainNeedsOnlyClicks(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	// 第一张卡由人的一句需求提出。
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-PRD", Level: domain.DecisionLevelApprove, Question: "接受 PRD 1.0.1", Evidence: evidenceFixture("prd"),
	}); err != nil {
		t.Fatal(err)
	}
	approveAndCueInTurn(t, s, sessionID, "D-PRD", "cue-1", "D-AD", "接受 AD 1.0.1")
	approveAndCueInTurn(t, s, sessionID, "D-AD", "cue-2", "D-AT", "接受 AT 1.0.1")
	approveAndCueInTurn(t, s, sessionID, "D-AT", "cue-3", "", "")

	view := sessionDecisionView(t, s, sessionID)
	count := 0
	for _, message := range view.Messages {
		if message.IsSystem() {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("三跳连续批准应落三条系统消息，实际 %d：%+v", count, view.Messages)
	}
	for _, id := range []string{"D-PRD", "D-AD", "D-AT"} {
		if record := view.FindDecision(id); record == nil || record.State != domain.DecisionResolved {
			t.Fatalf("决策 %s 应已由人拍板：%+v", id, record)
		}
	}
}

// TestAutomaticDecisionInContinuationTurnStopsContinue 核对上界只落在自动结论上（#IL46CL）：
// 自动结论（L1 到期继续；L0 出生即已决）若本身出自系统派生轮，再续一圈就是自己喂自己。
func TestAutomaticDecisionInContinuationTurnStopsContinue(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "第一次拍板", Evidence: evidenceFixture("first"),
	}); err != nil {
		t.Fatal(err)
	}
	approveAndCueInTurn(t, s, sessionID, "D-1", "cue-1", "", "")
	startCue(t, s, sessionID, "cue-1")
	// 续跑轮里落一条 L1，随后到期：它的输入来自系统消息，到期再续就成环。
	if _, err := s.RequestDecision(t.Context(), sessionID, "superagent", domain.DecisionRequest{
		ID: "D-L1", Level: domain.DecisionLevelInform, Question: "已生成草稿", TimeoutMinutes: 5,
	}); err != nil {
		t.Fatal(err)
	}
	endCue(t, s, sessionID, "cue-1")
	expired, err := s.ExpireDueDecisions(t.Context(), sessionID, time.Now().UTC().Add(10*time.Minute))
	if err != nil || len(expired) != 1 || expired[0] != "D-L1" {
		t.Fatalf("L1 到期处置：ids=%v err=%v", expired, err)
	}
	if record := findDecision(t, s, sessionID, "D-L1"); !record.AutoContinueClosed() {
		t.Fatalf("续跑轮里提出的 L1 到期后应判为「不再叠加续跑」：%+v", record)
	}
	before := len(mustLoad(t, s, sessionID))
	body := []byte("到期继续")
	message := SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-l1", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionExpired, DecisionID: "D-L1", Level: domain.DecisionLevelInform, TurnRole: "PA",
	}
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrSessionAutoContinueClosed) {
		t.Fatalf("系统派生轮里的 L1 到期不应再续：%v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("被拒的到期续跑落进了账本：%d → %d", before, got)
	}
}

// TestAutomaticDecisionOutsideContinuationTurnContinues 是上一条的反面：
// 人在自己的那一轮里落下的 L1 到期时照常续跑一次——它不是自喂。
func TestAutomaticDecisionOutsideContinuationTurnContinues(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-L1", Level: domain.DecisionLevelInform, Question: "已生成草稿", TimeoutMinutes: 5,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireDueDecisions(t.Context(), sessionID, time.Now().UTC().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	record := findDecision(t, s, sessionID, "D-L1")
	if !record.Auto || record.AutoContinue || record.AutoContinueClosed() {
		t.Fatalf("人工轮里的 L1 到期应记为自动结论但可续：%+v", record)
	}
	body := []byte("到期继续")
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-l1", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionExpired, DecisionID: "D-L1", Level: domain.DecisionLevelInform, TurnRole: "PA",
	}); err != nil {
		t.Fatalf("人工轮里的 L1 到期应续跑一次：%v", err)
	}
}

// TestL0NeverProducesContinuation 钉住 L0 这条自动结论路径：它出生即已决，
// 既没有续跑生产者（只有 L2 拍板与 L1 到期会落系统消息），也不能被手写一条系统消息喂进队列。
func TestL0NeverProducesContinuation(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "i3-pipeline", domain.DecisionRequest{
		ID: "D-L0", Level: domain.DecisionLevelAuto, Question: "编译与测试是否全绿",
	}); err != nil {
		t.Fatal(err)
	}
	record := findDecision(t, s, sessionID, "D-L0")
	if record.State != domain.DecisionResolved || !record.Auto {
		t.Fatalf("L0 应出生即已决：%+v", record)
	}
	// 到期处置不碰 L0（Due 只对 L1 为真），所以它不会再产生任何结论。
	if expired, err := s.ExpireDueDecisions(t.Context(), sessionID, time.Now().UTC().Add(7*24*time.Hour)); err != nil || len(expired) != 0 {
		t.Fatalf("L0 不应有到期处置：ids=%v err=%v", expired, err)
	}
	// 即便有人手写一条「批准了 L0」的系统消息，投影也判它答不上一份结论（结论方向对不上）。
	before := len(mustLoad(t, s, sessionID))
	body := []byte("伪造 L0 结论")
	message := SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-l0", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemDecisionApproved, DecisionID: "D-L0", Level: domain.DecisionLevelAuto, By: "BA", TurnRole: "BA",
	}
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrDecisionInvalid) {
		t.Fatalf("L0 不接受结论派生的系统消息：%v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("伪造的 L0 续跑落进了账本：%d → %d", before, got)
	}
}

// TestDecisionCueIsPostedOncePerDecision 核对「同一条决策只播报一次」（#IL46CL 要求保留去重）：
// 重复处置同一条决策不会让模型把同一份结论读第二遍，也不重复排队。
func TestDecisionCueIsPostedOncePerDecision(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "第一次拍板", Evidence: evidenceFixture("first"),
	}); err != nil {
		t.Fatal(err)
	}
	approveAndCueInTurn(t, s, sessionID, "D-1", "cue-1", "", "")
	before := len(mustLoad(t, s, sessionID))
	message := systemCueMessage("cue-1-again", "D-1")
	if _, err := s.PostDecisionSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("同一条决策应只播报一次：%v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("重复播报落进了账本：%d → %d", before, got)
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
	// 字节不变：老账本没有 session.system.posted，重放出的决策重新序列化不能多出
	// autoContinue（它是投影字段、带 omitempty），也不能多出任何系统消息字段。
	encoded, err := json.Marshal(view.FindDecision("D-1"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "autoContinue") || strings.Contains(string(encoded), "system") {
		t.Fatalf("老账本重放后多出了续跑相关字段：%s", encoded)
	}
}
