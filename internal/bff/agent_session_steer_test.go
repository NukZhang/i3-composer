package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type sessionSteerFixture struct {
	ready   chan domain.ProjectSessionRun
	finish  chan struct{}
	deliver func(domain.ProjectSessionSteer) domain.ProjectSessionConsumption
}

func (f sessionSteerFixture) Version() string {
	return artifacts.DigestOf([]byte("session-executor-fixture"))
}

func (f sessionSteerFixture) Run(ctx context.Context, req domain.ProjectSessionRun,
	started func(domain.SessionRuntimeBinding) error,
) (string, error) {
	if err := started(domain.SessionRuntimeBinding{ThreadID: "runtime-thread", TurnID: "runtime-turn", ExecutionID: req.ExecutionID}); err != nil {
		return "", err
	}
	f.ready <- req
	select {
	case <-f.finish:
		return "fixture reply", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (f sessionSteerFixture) Steer(_ context.Context, req domain.ProjectSessionSteer) (domain.ProjectSessionConsumption, error) {
	return f.deliver(req), nil
}

func TestAgentSessionPilotExecutorRejectsDifferentProject(t *testing.T) {
	draft := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "legacy draft" })
	s := newSessionPilotFixture(t, draft).server
	version := s.agentSessions.projectVersion()
	if err := s.ConfigureAgentSessionExecutor("other-project", sessionSteerFixture{}); err == nil {
		t.Fatal("装配了与授权项目不一致的执行器")
	}
	if s.agentSessions.executor != nil || s.agentSessions.projectVersion() != version {
		t.Fatal("拒绝项目错配后改变了缺省草稿")
	}
}

func TestAgentSessionPilotSteerRequiresMatchingConsumption(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*domain.ProjectSessionConsumption)
		want   int
	}{
		{"exact", func(_ *domain.ProjectSessionConsumption) {}, http.StatusOK},
		{"receipt_only", func(e *domain.ProjectSessionConsumption) { e.EvidenceDigest = "" }, http.StatusServiceUnavailable},
		{"other_turn", func(e *domain.ProjectSessionConsumption) { e.Runtime.TurnID = "other-turn" }, http.StatusServiceUnavailable},
		{"other_execution", func(e *domain.ProjectSessionConsumption) { e.Runtime.ExecutionID = "old-process" }, http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "legacy draft" })
			fixture := newSessionPilotFixture(t, draft)
			s := fixture.server
			var calls atomic.Int32
			requests := make(chan domain.ProjectSessionSteer, 2)
			confirm := make(chan struct{})
			executor := sessionSteerFixture{ready: make(chan domain.ProjectSessionRun, 1), finish: make(chan struct{}),
				deliver: func(req domain.ProjectSessionSteer) domain.ProjectSessionConsumption {
					calls.Add(1)
					requests <- req
					<-confirm
					e := domain.ProjectSessionConsumption{MessageID: req.MessageID, InputDigest: req.InputDigest,
						Runtime: req.Runtime, EvidenceDigest: artifacts.DigestOf([]byte("fixture consumption evidence"))}
					tt.mutate(&e)
					return e
				}}
			defer func() {
				select {
				case <-confirm:
				default:
					close(confirm)
				}
			}()
			if err := s.ConfigureAgentSessionExecutor(pilotProjectID, executor); err != nil {
				t.Fatal(err)
			}
			goal := sessionPilotGoal(t, s, "adapter")
			path := "/api/dispatches/" + goal.Binding.DispatchID + "/messages"
			startSessionPilot(t, s)
			requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, `{"messageId":"A","text":"fixture initial"}`), 202)
			var run domain.ProjectSessionRun
			select {
			case run = <-executor.ready:
			case <-time.After(10 * time.Second):
				t.Fatal("试点执行器没有报告原轮绑定")
			}
			if run.SessionID != goal.ID || run.TurnID != "A" || run.ExecutionID == "" {
				t.Fatal("首次轮次没有独立的执行代次")
			}
			requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path,
				`{"mode":"steer","messageId":"STALE","expectedTurnId":"B","text":"fixture stale"}`), 409)
			body := `{"mode":"steer","messageId":"S","expectedTurnId":"A","text":"fixture steer input"}`
			first := make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- sessionAuthor(s, http.MethodPost, path, body) }()
			select {
			case req := <-requests:
				if req.Runtime.ExecutionID != run.ExecutionID || req.Runtime.TurnID != "runtime-turn" || req.MessageID != "S" {
					t.Fatal("原轮投递缺少绑定")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("未发出首次插话投递")
			}
			facts := sessionPilotFacts(t, fixture.log, goal.ID)
			if facts[len(facts)-1].Type != store.FactSessionSteerRequested {
				t.Fatal("运行时调用前未保存投递意图")
			}
			requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, body), 503)
			requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, `{"messageId":"S","text":"fixture steer input"}`), 409)
			if calls.Load() != 1 {
				t.Fatal("未确认的投递被重发")
			}
			close(confirm)
			select {
			case response := <-first:
				requireSessionResponse(t, response, tt.want)
			case <-time.After(10 * time.Second):
				t.Fatal("投递确认未返回")
			}
			close(executor.finish)
			facts = sessionPilotWaitFacts(t, fixture.log, goal.ID, 8)
			if facts[6].Type == store.FactSessionSteerConsumed && tt.want != http.StatusOK {
				t.Fatal("未经原轮消费核对写入成功事实")
			}
			if tt.want == http.StatusOK && facts[6].Type != store.FactSessionSteerConsumed {
				t.Fatal("已匹配证据缺少成功事实")
			}
			for _, fact := range facts {
				if strings.Contains(string(fact.Payload), "fixture steer input") {
					t.Fatal("插话原文进入了账本")
				}
			}
			view, err := store.ProjectSession(goal.ID, facts)
			if err != nil || len(view.Messages) != 1 {
				t.Fatalf("插话改变了排队计数：%v", err)
			}
			out := sessionAuthor(s, http.MethodGet, "/api/sessions/"+goal.ID+"/events", "")
			requireSessionResponse(t, out, 200)
			var page struct {
				Events []sessionEventPageRow `json:"events"`
			}
			if err := json.Unmarshal(out.Body.Bytes(), &page); err != nil || len(page.Events) != 4 || page.Events[2].TurnID != "A" ||
				page.Events[2].Unknown != (tt.want != http.StatusOK) || strings.Contains(out.Body.String(), "runtime-thread") {
				t.Fatalf("事件丢失原轮关联或暴露运行时绑定：%v", err)
			}
			requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, body), tt.want)
			if calls.Load() != 1 {
				t.Fatal("已有最终状态的投递被重发")
			}
			t.Logf("接缝夹具 %s，投递次数=%d，结果事实=%s，队列条数=%d", tt.name, calls.Load(), facts[6].Type, len(view.Messages))
		})
	}
}

func TestAgentSessionPilotRestartDoesNotRedeliverSavedSteerIntent(t *testing.T) {
	draft := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "legacy draft" })
	fixture := newSessionPilotFixture(t, draft)
	s := fixture.server
	var calls atomic.Int32
	executor := sessionSteerFixture{ready: make(chan domain.ProjectSessionRun, 1), finish: make(chan struct{}),
		deliver: func(_ domain.ProjectSessionSteer) domain.ProjectSessionConsumption {
			calls.Add(1)
			return domain.ProjectSessionConsumption{}
		}}
	if err := s.ConfigureAgentSessionExecutor(pilotProjectID, executor); err != nil {
		t.Fatal(err)
	}
	goal := sessionPilotGoal(t, s, "steer-restart")
	path := "/api/dispatches/" + goal.Binding.DispatchID + "/messages"
	stop := startSessionPilot(t, s)
	requireSessionResponse(t, sessionAuthor(s, http.MethodPost, path, `{"messageId":"A","text":"fixture initial"}`), 202)
	facts := sessionPilotWaitFacts(t, fixture.log, goal.ID, 5)
	view, err := store.ProjectSession(goal.ID, facts)
	if err != nil || view.Runtime.TurnID == "" {
		t.Fatalf("未读回原轮绑定：%v", err)
	}
	input := []byte("fixture interrupted delivery")
	digest, bytes, err := s.agentSessions.transcripts.PutVerified(input)
	if err != nil {
		t.Fatal(err)
	}
	// 将进程退出点固定在意图已提交、结果未知的位置。
	intent := store.SessionSteerIntent{MessageID: "S", TurnID: "A", Runtime: view.Runtime,
		Ref: store.SessionTranscriptRef{Digest: digest, Bytes: bytes}}
	if _, err := fixture.log.Append(t.Context(), store.SessionLedger(goal.ID), store.FactSessionSteerRequested,
		RoleBA.String(), intent, store.AppendCondition{AfterSeq: view.Seq}); err != nil {
		t.Fatal(err)
	}
	stop()
	client := fixture.log.Client()
	log := store.New(client, fixture.log.StateStore(), fixture.log.Prefix())
	restarted := NewServer(log, client, s.Sess, "dapr")
	fixture.configure(t, restarted)
	if err := restarted.ConfigureAgentSessionExecutor(pilotProjectID, executor); err != nil {
		t.Fatal(err)
	}
	// 新进程尚未开始任何轮次，账本上的旧运行时绑定不能授权新投递。
	requireSessionResponse(t, sessionAuthor(restarted, http.MethodPost, path,
		`{"mode":"steer","messageId":"STALE","expectedTurnId":"A","text":"fixture stale delivery"}`), 409)
	if calls.Load() != 0 || len(sessionPilotFacts(t, log, goal.ID)) != 6 {
		t.Fatal("旧执行代次触发了新投递")
	}
	startSessionPilot(t, restarted)
	sessionPilotWaitFacts(t, log, goal.ID, 7)
	retry := sessionAuthor(restarted, http.MethodPost, path,
		`{"mode":"steer","messageId":"S","expectedTurnId":"A","text":"fixture interrupted delivery"}`)
	requireSessionResponse(t, retry, 503)
	if !strings.Contains(retry.Body.String(), `"unknown":true`) || calls.Load() != 0 || len(sessionPilotFacts(t, log, goal.ID)) != 7 {
		t.Fatal("重启重试未保留 Unknown 或发生了二次投递")
	}
	t.Log("重启重试：已保存的插话意图仍为 Unknown，再投递和转排队次数均为零")
}
