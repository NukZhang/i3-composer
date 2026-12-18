package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 Gitee #IL41ZH：决策拍板之后会话自动续跑一轮。
//
// 判据只看账本事实与事件投影，不看正文措辞：来源用 actor / Kind / speaker 断言，
// 「该不该再续」也只看投影字段，不按内容字符串猜。

// continuationFixture 造一个项目试点会话，并按给定模型应答返回夹具。
func continuationFixture(t *testing.T, complete func(*http.Request, []draftMessage) string, id string) (sessionPilotFixture, domain.Session, chan []draftMessage) {
	t.Helper()
	calls := make(chan []draftMessage, 8)
	model := newSessionDraftModel(t, func(r *http.Request, messages []draftMessage) string {
		calls <- messages
		return complete(r, messages)
	})
	f := newSessionPilotFixture(t, model)
	goal := sessionPilotGoal(t, f.server, id)
	return f, goal, calls
}

// systemMessages 取账本里所有系统消息事实，按落链顺序返回。
func systemMessages(t *testing.T, s *Server, sessionID string) []store.Fact {
	t.Helper()
	facts := decisionFacts(t, s, sessionID)
	var out []store.Fact
	for _, fact := range facts {
		if fact.Type == store.FactSessionSystemPosted {
			out = append(out, fact)
		}
	}
	return out
}

func decodeSystemMessage(t *testing.T, fact store.Fact) store.SessionSystemMessage {
	t.Helper()
	var message store.SessionSystemMessage
	if err := json.Unmarshal(fact.Payload, &message); err != nil {
		t.Fatalf("系统消息事实无法解析：%v", err)
	}
	return message
}

// waitSessionMessageState 轮询到这条消息进入目标状态，返回当时最新的投影。
func waitSessionMessageState(t *testing.T, s *Server, sessionID, messageID, state string) store.SessionView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		view, err := s.loadAgentSession(t.Context(), sessionID)
		if err != nil {
			t.Fatal(err)
		}
		if message := view.FindMessage(messageID); message != nil && message.State == state {
			return view
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("会话消息 %s 未进入 %s 状态", messageID, state)
	return store.SessionView{}
}

// lastUserInput 取模型本轮实际收到的那句用户输入。
func lastUserInput(messages []draftMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return messages[i].Content
		}
	}
	return ""
}

// TestDecisionApproveContinuesSessionTurn 核对「批准 L2 → 账本出现一条 queued 系统消息 →
// 队列能领到它 → 跑完一轮」。
func TestDecisionApproveContinuesSessionTurn(t *testing.T) {
	f, goal, calls := continuationFixture(t, func(*http.Request, []draftMessage) string {
		return "续跑回复：接着推进下一步"
	}, "continue-approve")
	s := f.server

	// 一条带可执行动作的 L2：批准后执行结果要进系统消息。
	evidence := map[string]any{"kind": "diff", "id": "diff-1", "digest": artifacts.DigestOf([]byte("diff-1"))}
	body, _ := json.Marshal(map[string]any{
		"id": "D-1", "level": "L2", "question": "能不能打 tag", "evidence": []any{evidence},
		"actionKind":    "unsupported_kind", // 只走执行失败分支，避免测试里真的去调业务接口。
		"actionPayload": map[string]any{"unitId": "fee"},
	})
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""), string(body),
		RolePA, RolePA, testSessionPrincipal, testSessionIngress), http.StatusCreated)

	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-1/resolve"),
		`{"resolution":"approved","reason":"影响面已核对"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusOK)

	// 1. 账本出现一条系统消息，来源与人的消息分得开，且等待队列领取。
	facts := systemMessages(t, s, goal.ID)
	if len(facts) != 1 {
		t.Fatalf("批准后应恰好追加一条系统消息：%d", len(facts))
	}
	if facts[0].Actor != store.SessionSystemActor {
		t.Fatalf("系统消息的落账主体应固定为 %q，实际 %q", store.SessionSystemActor, facts[0].Actor)
	}
	stored := decodeSystemMessage(t, facts[0])
	if stored.Kind != store.SessionSystemDecisionApproved || stored.DecisionID != "D-1" ||
		stored.By != "BA" || stored.Level != domain.DecisionLevelApprove || stored.TurnRole != "BA" {
		t.Fatalf("系统消息字段不符：%+v", stored)
	}
	view, err := s.loadAgentSession(t.Context(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	message := view.FindMessage(stored.ID)
	if message == nil || message.State != "queued" || !message.IsSystem() || message.DecisionID != "D-1" {
		t.Fatalf("系统消息应以 queued 状态出现在投影里：%+v", message)
	}
	// 人发消息的出处为空，系统消息非空：这就是两者可区分的地方（不看正文）。
	for _, other := range view.Messages {
		if other.ID != stored.ID && other.IsSystem() {
			t.Fatalf("人发的消息不应带系统出处：%+v", other)
		}
	}
	// 事件流里 speaker 取 system，页面据此走系统/弱化样式，不会显示成「你」说的。
	var sawSystemSpeaker bool
	for _, event := range view.Events {
		if event.MessageID == stored.ID {
			sawSystemSpeaker = event.Kind == "text" && event.Speaker == "system" && event.State == "queued"
		}
	}
	if !sawSystemSpeaker {
		t.Fatalf("事件流里的系统消息应记为 speaker=system：%+v", view.Events)
	}

	// 2. 队列能领到它并跑完一轮。
	startSessionPilot(t, s)
	input := lastUserInput(sessionPilotModelCall(t, calls))
	if !strings.Contains(input, "你批准了") || !strings.Contains(input, "unsupported_kind") {
		t.Fatalf("续跑输入没有带上结论与执行动作：%s", input)
	}
	if !strings.Contains(input, "执行失败") || !strings.Contains(input, "unsupported actionKind") {
		t.Fatalf("执行失败时应把错误原文带进续跑输入：%s", input)
	}
	// 等到系统消息这一轮真的收尾：按投影状态轮询，不靠数事实条数（工具证据也会加条数）。
	view = waitSessionMessageState(t, s, goal.ID, stored.ID, "completed")
	if message = view.FindMessage(stored.ID); message == nil || message.State != "completed" {
		t.Fatalf("续跑那一轮应把系统消息跑完：%+v", message)
	}
	// 续跑轮提出的下一句话仍是人发的：一轮结束后队列不会自己再起一轮。
	if got := len(systemMessages(t, s, goal.ID)); got != 1 {
		t.Fatalf("一轮续跑只应有一条系统消息：%d", got)
	}
}

// TestDecisionRejectContinuesWithReason 核对「驳回也续跑，且系统消息带理由」。
func TestDecisionRejectContinuesWithReason(t *testing.T) {
	f, goal, calls := continuationFixture(t, func(*http.Request, []draftMessage) string {
		return "续跑回复：换一个方案"
	}, "continue-reject")
	s := f.server

	evidence := map[string]any{"kind": "diff", "id": "diff-2", "digest": artifacts.DigestOf([]byte("diff-2"))}
	body, _ := json.Marshal(map[string]any{"id": "D-2", "level": "L2", "question": "能不能上生产", "evidence": []any{evidence}})
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, ""), string(body),
		RolePA, RolePA, testSessionPrincipal, testSessionIngress), http.StatusCreated)
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-2/resolve"),
		`{"resolution":"rejected","reason":"影响面没核对完"}`, RoleSA, RoleSA, testSessionPrincipal, testSessionIngress), http.StatusOK)

	facts := systemMessages(t, s, goal.ID)
	if len(facts) != 1 {
		t.Fatalf("驳回后应恰好追加一条系统消息：%d", len(facts))
	}
	stored := decodeSystemMessage(t, facts[0])
	if stored.Kind != store.SessionSystemDecisionRejected || stored.By != "SA" || stored.DecisionID != "D-2" {
		t.Fatalf("驳回的系统消息字段不符：%+v", stored)
	}

	startSessionPilot(t, s)
	input := lastUserInput(sessionPilotModelCall(t, calls))
	if !strings.Contains(input, "你驳回了") || !strings.Contains(input, "影响面没核对完") {
		t.Fatalf("驳回续跑输入没有带上理由：%s", input)
	}
}

// TestExpiredL1ContinuesSessionTurn 核对「L1 到期按策略继续也触发续跑」。
func TestExpiredL1ContinuesSessionTurn(t *testing.T) {
	f, goal, calls := continuationFixture(t, func(*http.Request, []draftMessage) string {
		return "续跑回复：继续执行"
	}, "continue-expire")
	s := f.server

	if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "PA", domain.DecisionRequest{
		ID: "D-L1", Level: domain.DecisionLevelInform, Question: "已生成草稿", TimeoutMinutes: 5,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.expireAgentSessionDecisions(t.Context(), time.Now().UTC().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}

	facts := systemMessages(t, s, goal.ID)
	if len(facts) != 1 {
		t.Fatalf("L1 到期后应恰好追加一条系统消息：%d", len(facts))
	}
	stored := decodeSystemMessage(t, facts[0])
	if stored.Kind != store.SessionSystemDecisionExpired || stored.DecisionID != "D-L1" ||
		stored.Level != domain.DecisionLevelInform || stored.By != "" {
		t.Fatalf("到期续跑的系统消息字段不符：%+v", stored)
	}
	view, err := s.loadAgentSession(t.Context(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if message := view.FindMessage(stored.ID); message == nil || message.State != "queued" {
		t.Fatalf("到期结论应以 queued 状态排队：%+v", message)
	}

	startSessionPilot(t, s)
	input := lastUserInput(sessionPilotModelCall(t, calls))
	if !strings.Contains(input, "到期待确认") || !strings.Contains(input, "按策略继续") {
		t.Fatalf("到期续跑输入没有带上策略：%s", input)
	}
}

// TestContinuationDecisionStillContinues 是 #IL46CL 的核心用例：续跑轮里提出的卡，
// 人批准后必须再落一条系统消息、队列必须再跑一轮——人能点，链路天然有界。
//
// 这里不靠模型真的去提卡：直接按队列的写法把系统消息标成在途，再在期间落一张 L2，
// 投影据此把它标成 AutoContinue；随后人拍板这张卡，续跑必须照常发生。
// 旧判据（AutoContinue 为真即拒）在这里没有第二条系统消息、队列也不会再被领，用例因此是红的。
func TestContinuationDecisionStillContinues(t *testing.T) {
	f, goal, calls := continuationFixture(t, func(*http.Request, []draftMessage) string {
		return "续跑回复：接着推进下一步"
	}, "continue-chain")
	s := f.server

	if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "第一次拍板", Evidence: decisionEvidenceFixture("first"),
	}); err != nil {
		t.Fatal(err)
	}
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-1/resolve"),
		`{"resolution":"approved","reason":"先批"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusOK)
	cue := decodeSystemMessage(t, systemMessages(t, s, goal.ID)[0])

	// 排队消息被队列领走：active 指向系统消息。
	view, err := s.loadAgentSession(t.Context(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), store.SessionLedger(goal.ID), store.FactSessionTurnStarted, "superagent",
		store.SessionTurnStarted{MessageID: cue.ID}, store.AppendCondition{AfterSeq: view.Seq}); err != nil {
		t.Fatal(err)
	}
	// 续跑这一轮里再提一张 L2：投影应把它标成「续跑轮里提出来的」（字段保留，语义收窄）。
	if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "superagent", domain.DecisionRequest{
		ID: "D-2", Level: domain.DecisionLevelApprove, Question: "续跑里再问一次", Evidence: decisionEvidenceFixture("second"),
	}); err != nil {
		t.Fatal(err)
	}
	view, err = s.loadAgentSession(t.Context(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if record := view.FindDecision("D-2"); record == nil || !record.AutoContinue {
		t.Fatalf("续跑轮里提出的卡仍应被标成 AutoContinue：%+v", record)
	}

	// 收尾在途轮次（落失败即解锁，语义与队列一致：这一轮没有产出）。
	if err := s.finishAgentSessionTurn(t.Context(), goal.ID, cue.ID, store.FactSessionTurnFailed,
		store.SessionTurnFailure{MessageID: cue.ID, Code: "SESSION_DRAFT_FAILED", Unknown: true}); err != nil {
		t.Fatal(err)
	}

	// 人批准第二张：必须再落一条系统消息，而不是安静停下。
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-2/resolve"),
		`{"resolution":"approved","reason":"再批一次"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusOK)
	facts := systemMessages(t, s, goal.ID)
	if len(facts) != 2 {
		t.Fatalf("两跳链应落两条系统消息，实际 %d：%+v", len(facts), facts)
	}
	second := decodeSystemMessage(t, facts[1])
	if second.DecisionID != "D-2" || second.Kind != store.SessionSystemDecisionApproved || second.By != "BA" {
		t.Fatalf("第二条系统消息字段不符：%+v", second)
	}

	// 队列确实还能再跑一轮：续跑输入带着第二条结论。
	startSessionPilot(t, s)
	input := lastUserInput(sessionPilotModelCall(t, calls))
	if !strings.Contains(input, "你批准了") || !strings.Contains(input, "续跑里再问一次") {
		t.Fatalf("第二条续跑输入没有带上结论：%s", input)
	}
	waitSessionMessageState(t, s, goal.ID, second.ID, "completed")
}

// TestThreeApprovalsChainWithoutTyping 是 #IL46CL 的三跳链：PRD → AD → AT 连续批准，
// 每一跳都由人点，每一次都自动续跑——人不需要在中间打字。
//
// 每一跳的后两张卡都落成「续跑轮里提出来的卡」：把上一条系统消息标成在途，
// 再以 superagent 的身份提卡，然后收尾那一轮（模型这一轮没有产出可交付的回复）。
func TestThreeApprovalsChainWithoutTyping(t *testing.T) {
	f, goal, _ := continuationFixture(t, func(*http.Request, []draftMessage) string {
		return "续跑回复"
	}, "continue-chain-three")
	s := f.server
	ids := []string{"D-PRD", "D-AD", "D-AT"}
	for i, id := range ids {
		if i > 0 {
			// 上一跳落下的系统消息被队列领走，这一张卡是在那一轮里提出来的。
			cue := decodeSystemMessage(t, systemMessages(t, s, goal.ID)[i-1])
			view, err := s.loadAgentSession(t.Context(), goal.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Log.Append(t.Context(), store.SessionLedger(goal.ID), store.FactSessionTurnStarted, "superagent",
				store.SessionTurnStarted{MessageID: cue.ID}, store.AppendCondition{AfterSeq: view.Seq}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "superagent", domain.DecisionRequest{
				ID: id, Level: domain.DecisionLevelApprove, Question: "接受制品 " + id, Evidence: decisionEvidenceFixture(id),
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.finishAgentSessionTurn(t.Context(), goal.ID, cue.ID, store.FactSessionTurnFailed,
				store.SessionTurnFailure{MessageID: cue.ID, Code: "SESSION_DRAFT_FAILED", Unknown: true}); err != nil {
				t.Fatal(err)
			}
			view, err = s.loadAgentSession(t.Context(), goal.ID)
			if err != nil {
				t.Fatal(err)
			}
			if record := view.FindDecision(id); record == nil || !record.AutoContinue {
				t.Fatalf("第 %d 跳的卡应提出于续跑轮：%+v", i+1, record)
			}
		} else if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "PA", domain.DecisionRequest{
			ID: id, Level: domain.DecisionLevelApprove, Question: "接受制品 " + id, Evidence: decisionEvidenceFixture(id),
		}); err != nil {
			t.Fatal(err)
		}
		requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/"+id+"/resolve"),
			`{"resolution":"approved","reason":"口径一致"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusOK)
		if got := len(systemMessages(t, s, goal.ID)); got != i+1 {
			t.Fatalf("第 %d 跳应落 %d 条系统消息，实际 %d", i+1, i+1, got)
		}
	}
}

// TestDecisionResolveWithoutActDecideDoesNotContinue 核对「越权解析 → 不落事实、不续跑、
// 队列不变」：没有签名会话的解析在 ActDecide 闸上就被挡下。
func TestDecisionResolveWithoutActDecideDoesNotContinue(t *testing.T) {
	f, goal, calls := continuationFixture(t, func(*http.Request, []draftMessage) string {
		return "不该跑到这里"
	}, "continue-forbidden")
	s := f.server

	if _, err := s.Log.RequestDecision(t.Context(), goal.ID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能上生产", Evidence: decisionEvidenceFixture("acl"),
	}); err != nil {
		t.Fatal(err)
	}
	before := decisionFacts(t, s, goal.ID)
	reply := sessionFixtureRequest(s, http.MethodPost, decisionPath(goal, "/D-1/resolve"),
		`{"resolution":"approved","reason":"我说了算"}`, "", RoleSA, "superagent", testSessionIngress)
	requireSessionResponse(t, reply, http.StatusForbidden)
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("越权解析改写了账本：%d → %d", len(before), len(got))
	}
	view, err := s.loadAgentSession(t.Context(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.sessionHasQueuedMessage(view) || len(view.Messages) != 0 {
		t.Fatalf("越权解析不应留下排队消息：%+v", view.Messages)
	}
	if record := view.FindDecision("D-1"); record == nil || record.State != domain.DecisionWaiting {
		t.Fatalf("越权解析不应改动决策状态：%+v", record)
	}
	// 队列即使跑起来也没有东西可领。
	startSessionPilot(t, s)
	select {
	case messages := <-calls:
		t.Fatalf("越权解析后队列仍发起了模型调用：%+v", messages)
	case <-time.After(1200 * time.Millisecond):
	}
}
