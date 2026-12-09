package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestPilot(t *testing.T, handler http.HandlerFunc) *pilot {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lease" {
			_ = json.NewEncoder(w).Encode(leaseWindow{Expires: time.Now().Add(time.Minute)})
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	s, dir := sampleScope(), t.TempDir()
	current, err := openState(dir, s)
	if err != nil {
		t.Fatal(err)
	}
	current.Session = session{ID: "fixture-session", Dispatch: "super-fixture-session"}
	current.Cursor = "start"
	return &pilot{bff: newBackend(srv.URL, s), dir: dir, state: current}
}

func TestDecisionCommandOnlyOffersAnExistingAuthorizedL2(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/dispatches/super-fixture-session/decisions" {
			t.Error("card request did not use the existing read-only Decision API")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte(`{"dispatchId":"super-fixture-session","canResolve":true,"decisions":[
			{"id":"a-l1","dispatchId":"super-fixture-session","level":"L1","state":"waiting"},
			{"id":"another-dispatch","dispatchId":"super-other","level":"L2","state":"waiting","blocking":true},
			{"id":"native-l2","dispatchId":"super-fixture-session","level":"L2","state":"waiting","blocking":true,"question":"已有待拍板的问题"}]}`))
	})
	if err := p.message(t.Context(), "id", "/decision"); err != nil {
		t.Fatal(err)
	}
	if len(p.state.Queue) != 1 || !strings.Contains(string(p.state.Queue[0].Content), "已有待拍板的问题") ||
		!strings.Contains(string(p.state.Queue[0].Content), "native-l2") ||
		!strings.Contains(string(p.state.Queue[0].Content), `"form_action_type":"submit"`) {
		t.Fatal("card is not bound to the authorized native L2")
	}
}

func TestMessageConflictsUseSafeFeedbackInsteadOfAnAcceptance(t *testing.T) {
	for _, code := range []string{"SESSION_MESSAGE_ID_CONFLICT", "SESSION_DRAFT_CHANGED", "SESSION_PROJECT_INACTIVE"} {
		t.Run(code, func(t *testing.T) {
			p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": "fixture-private-raw-error"})
			})
			for range 2 {
				if err := p.message(t.Context(), "id", "synthetic message"); err != nil {
					t.Fatal(err)
				}
			}
			if len(p.state.Queue) != 1 || !strings.Contains(string(p.state.Queue[0].Content), "未入账") ||
				strings.Contains(string(p.state.Queue[0].Content), "fixture-private-raw-error") {
				t.Fatal("conflict not recorded as one safe feedback message")
			}
		})
	}
}

func TestSlowDeliveryDoesNotHoldIncomingCallbackLock(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"start"}`))
	})
	if err := p.state.enqueue("test", "text", map[string]string{"text": "fixture"}); err != nil {
		t.Fatal(err)
	}
	sending, release := make(chan struct{}), make(chan struct{})
	sent := make(chan error, 1)
	go func() {
		sent <- p.sendNext(context.Background(), func(context.Context, delivery) (string, error) {
			close(sending)
			<-release
			return "om_fixture", nil
		})
	}()
	defer func() { close(release); <-sent }()
	select {
	case <-sending:
	case <-time.After(time.Second):
		t.Fatal("delivery did not start")
	}
	callback := make(chan error, 1)
	go func() { callback <- p.message(t.Context(), "id", "/start") }()
	select {
	case err := <-callback:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(140 * time.Millisecond):
		t.Error("slow delivery blocked the incoming callback")
	}
}

func TestPendingSendDoesNotOfferTheSameDecisionAgain(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/decisions") {
			_, _ = w.Write([]byte(`{"dispatchId":"super-fixture-session","canResolve":true,"decisions":[{"id":"native-l2","dispatchId":"super-fixture-session","level":"L2","state":"waiting","blocking":true}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"start"}`))
	})
	if err := p.message(t.Context(), "first", "/decision"); err != nil {
		t.Fatal(err)
	}
	sending, release := make(chan struct{}), make(chan struct{})
	sent := make(chan error, 1)
	go func() {
		sent <- p.sendNext(t.Context(), func(context.Context, delivery) (string, error) {
			close(sending)
			<-release
			return "om_fixture", nil
		})
	}()
	defer func() { close(release); <-sent }()
	select {
	case <-sending:
	case <-time.After(time.Second):
		t.Fatal("card delivery did not start")
	}
	if err := p.message(t.Context(), "second", "/decision"); err != nil {
		t.Fatal(err)
	}
	if len(p.state.Queue) != 1 || p.state.Queue[0].Kind != "text" {
		t.Fatal("live card delivery was offered again before its result")
	}
}

func TestLegacyCardRetainsStateButCannotBeDeliveredOrResolved(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sessions/fixture-session/events" {
			t.Error("legacy card reached an active Decision endpoint")
		}
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"start"}`))
	})
	p.state.Nonce = "legacy-nonce"
	if err := p.state.enqueue("legacy-card", "interactive", map[string]string{"nonce": p.state.Nonce}); err != nil {
		t.Fatal(err)
	}
	if err := p.save(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openState(p.dir, p.bff.scope)
	if err != nil {
		t.Fatal(err)
	}
	p.state = reopened
	if err := p.sendNext(t.Context(), func(context.Context, delivery) (string, error) {
		t.Error("legacy card was sent")
		return "", nil
	}); err != nil {
		t.Fatal(err)
	}
	if value, err := p.action(t.Context(), "old-decision", "legacy-nonce", "om_previous", "approved", "test"); err != nil || value != "" {
		t.Fatal("legacy card action was accepted")
	}
	if p.state.Session != reopened.Session || p.state.Retired["legacy-card"].Status != "withdrawn" {
		t.Fatal("legacy card did not preserve the Session and withdraw only its delivery")
	}
}

func TestCallbackWaitingOnAnotherCallbackHonorsItsOwnDeadline(t *testing.T) {
	release, entered := make(chan struct{}), make(chan struct{})
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("{}"))
	})
	finished := make(chan error, 1)
	go func() { finished <- p.message(t.Context(), "slow", "synthetic") }()
	defer func() { close(release); <-finished }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("slow callback did not reach authorized API")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.message(ctx, "other", "/start") }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting callback = %v, want deadline", err)
		}
	case <-time.After(900 * time.Millisecond):
		t.Fatal("callback waited beyond its own deadline")
	}
}

func TestDeliveryBackpressureRetainsCursorUntilQueueCanDrain(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") != "start" {
			t.Error("cursor advanced before accepting events")
		}
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"next",
			"events":[{"id":"native-event","type":"text","data":{"speaker":"superagent","text":"fixture reply"}}]}`))
	})
	for i := range queueLimit {
		if err := p.state.enqueue(fmt.Sprint(i), "text", "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i <= 25; i++ {
		err := p.sendNext(t.Context(), func(context.Context, delivery) (string, error) {
			if i == 0 {
				return "", errNotSent
			}
			return "om_fixture", nil
		})
		if i == 0 && !errors.Is(err, errNotSent) || i > 0 && err != nil {
			t.Fatal(err)
		}
	}
	if p.state.Cursor != "next" || !p.state.hasDelivery(stable(p.state.Scope, "native-event")) ||
		p.state.Retired["0"].Status != "failed" {
		t.Fatal("definite failure or resumed page did not persist")
	}
	reopened, err := openState(p.dir, p.bff.scope)
	if err != nil || reopened.Cursor != "next" {
		t.Fatal("cursor was lost across restart")
	}
}

func TestEventFailureKeepsCursorAndDoesNotBlockOutbox(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/decisions") {
			_, _ = w.Write([]byte(`{"dispatchId":"super-fixture-session","canResolve":true,"decisions":[{"id":"native-l2","dispatchId":"super-fixture-session","level":"L2","state":"waiting","blocking":true}]}`))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if err := p.message(t.Context(), "new-card", "/decision"); err != nil {
		t.Fatal(err)
	}
	if err := p.rejectMessage(t.Context(), "conflicting-message", "SESSION_MESSAGE_ID_CONFLICT"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"interactive", "text"} {
		var sent bool
		err := p.sendNext(t.Context(), func(_ context.Context, item delivery) (string, error) {
			sent = item.Kind == kind
			return "om_fixture", nil
		})
		if !sent || sendDiagnostic(err) != "event_page_unavailable" || p.state.Cursor != "start" {
			t.Fatalf("safe %s not delivered alongside an unavailable event page: %s", kind, sendDiagnostic(err))
		}
	}
}

func TestDeniedEventReadLeavesOutboxPendingWithAnOtherwiseValidLease(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/decisions") {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(status)
			})
			// 队列已满也要回验同一 Session，积压不能绕过权限拒绝。
			for i := range queueLimit {
				if err := p.state.enqueue(fmt.Sprint(i), "text", "fixture reply"); err != nil {
					t.Fatal(err)
				}
			}
			err := p.sendNext(t.Context(), func(context.Context, delivery) (string, error) {
				t.Error("a denied Session did not authorize outbound delivery")
				return "om_fixture", nil
			})
			if err == nil || len(p.state.Queue) != queueLimit || len(p.state.Retired) != 0 || p.state.Cursor != "start" {
				t.Fatal("queued delivery or cursor changed after the read could not authorize sending")
			}
		})
	}
}

func TestLeaseRevokedBeforeSendKeepsQueuedReply(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lease" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"start"}`))
	}))
	defer upstream.Close()
	p.bff = newBackend(upstream.URL, p.bff.scope)
	if err := p.state.enqueue("private", "text", "fixture reply"); err != nil {
		t.Fatal(err)
	}
	err := p.sendNext(t.Context(), func(context.Context, delivery) (string, error) {
		t.Error("revoked lease authorized outbound delivery")
		return "om_fixture", nil
	})
	if !errors.Is(err, errGrant) || len(p.state.Queue) != 1 || len(p.state.Retired) != 0 {
		t.Fatal("queued reply changed after lease revocation")
	}
}

func TestDecisionOutcomeUsesNativeLevelAndResolution(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/decisions") {
			_, _ = w.Write([]byte(`{"dispatchId":"super-fixture-session","decisions":[
				{"id":"automatic","dispatchId":"super-fixture-session","level":"L0","state":"resolved","resolution":"auto"},
				{"id":"elapsed","dispatchId":"super-fixture-session","level":"L1","state":"expired","resolution":"continued"},
				{"id":"approved","dispatchId":"super-fixture-session","level":"L2","state":"resolved","resolution":"approved"},
				{"id":"rejected","dispatchId":"super-fixture-session","level":"L2","state":"resolved","resolution":"rejected"},
				{"id":"unknown","dispatchId":"super-fixture-session","level":"L2","state":"resolved","resolution":"new-provider-value"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"next","events":[
			{"id":"1","type":"decision","data":{"decisionId":"automatic","level":"L0","state":"resolved"}},
			{"id":"2","type":"decision","data":{"decisionId":"elapsed","level":"L1","state":"resolved"}},
			{"id":"3","type":"decision","data":{"decisionId":"approved","level":"L2","state":"resolved"}},
			{"id":"4","type":"decision","data":{"decisionId":"rejected","level":"L2","state":"resolved"}},
			{"id":"5","type":"decision","data":{"decisionId":"unknown","level":"L2","state":"resolved"}}]}`))
	})
	if err := p.poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"L0 · 自动结论", "L1 · 到期继续", "L2 · 批准", "L2 · 驳回", "L2 · 已拍板 · 结论判不了"}
	if len(p.state.Queue) != len(want) {
		t.Fatalf("got %d results, want %d", len(p.state.Queue), len(want))
	}
	for i, expected := range want {
		if !strings.Contains(string(p.state.Queue[i].Content), expected) {
			t.Errorf("native event %d did not show %q", i, expected)
		}
	}
}

func TestCallbackDeadlineIncludesSharedStateAndDurableWrite(t *testing.T) {
	newPilot := func() *pilot {
		return newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
			t.Error("the start command used an unexpected route")
		})
	}
	wait := func(p *pilot, id string) error {
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
		defer cancel()
		_, err := awaitCallback(ctx, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, p.message(ctx, id, "/start")
		})
		return err
	}
	p := newPilot()
	p.mu.Lock()
	if err := wait(p, "shared-lock"); !errors.Is(err, context.DeadlineExceeded) {
		p.mu.Unlock()
		t.Fatalf("wait for state lock did not yield a callback deadline: %v", err)
	}
	p.mu.Unlock()
	if err := p.lockCallback(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.unlockCallback()
	if len(p.state.Queue) != 0 {
		t.Fatal("timed-out callback changed state after the lock became available")
	}

	p = newPilot()
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	p.persistState = func(dir string, current state) error {
		close(entered)
		<-release
		return persist(dir, current)
	}
	go func() { finished <- wait(p, "slow-persist") }()
	<-entered
	select {
	case err := <-finished:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("sync write should yield a callback deadline, got %v", err)
		}
	case <-time.After(time.Second):
		t.Error("sync write held the callback beyond its budget")
	}
	close(release)
	if err := p.message(t.Context(), "slow-persist", "/start"); err != nil {
		t.Fatal(err)
	}
	reopened, err := openState(p.dir, p.bff.scope)
	if err != nil || len(reopened.Queue) != 1 {
		t.Fatalf("replay must retain one durable acknowledgement: %v", err)
	}
}

func TestRateLimitedDeliveryReservesCapacityAndRestartsWithSameID(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"start"}`))
	})
	for i := range queueLimit {
		if err := p.state.enqueue(fmt.Sprint(i), "text", map[string]string{"text": "synthetic"}); err != nil {
			t.Fatal(err)
		}
	}
	err := p.sendNext(t.Context(), func(_ context.Context, item delivery) (string, error) {
		if item.ID != "0" || !errors.Is(p.queueText(t.Context(), "concurrent", "new input"), errQueueFull) {
			return "", errors.New("in-flight message lost its queue reservation")
		}
		return "", errRateLimit
	})
	if !errors.Is(err, errRateLimit) || len(p.state.Queue) != queueLimit {
		t.Fatalf("rate limit broke capacity: %v", err)
	}
	restored, err := openState(p.dir, p.bff.scope)
	if err != nil || restored.Queue[queueLimit-1].Retries != 1 || restored.Queue[queueLimit-1].ID != "0" ||
		!restored.Queue[queueLimit-1].RetryAt.After(time.Now()) {
		t.Fatalf("persisted retry lost its stable ID or backoff: %v", err)
	}
	p.state = restored
	for retries := 1; retries <= 2; retries++ {
		item := restored.Queue[queueLimit-1]
		item.Retries, item.RetryAt = retries, time.Time{}
		p.state.Queue = []delivery{item}
		if err := p.sendNext(t.Context(), func(_ context.Context, item delivery) (string, error) { return "", errRateLimit }); !errors.Is(err, errRateLimit) {
			t.Fatal(err)
		}
	}
	if len(p.state.Queue) != 0 || p.state.Retired["0"].Status != "failed" {
		t.Fatal("rate-limited send must stop after its bounded retries")
	}
}

func TestCardReclaimRotatesAndRendersNativeOutcome(t *testing.T) {
	p := newTestPilot(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/decisions") {
			_, _ = w.Write([]byte(`{"dispatchId":"super-fixture-session","canResolve":true,"decisions":[{"id":"first","dispatchId":"super-fixture-session","level":"L2","state":"waiting","blocking":true},{"id":"second","dispatchId":"super-fixture-session","level":"L2","state":"waiting","blocking":true},{"id":"approved","dispatchId":"super-fixture-session","level":"L2","state":"resolved","resolution":"approved"},{"id":"rejected","dispatchId":"super-fixture-session","level":"L2","state":"resolved","resolution":"rejected"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"sessionId":"fixture-session","dispatchId":"super-fixture-session","nextCursor":"next","events":[{"id":"one","type":"decision","data":{"decisionId":"approved","level":"L2","state":"resolved"}},{"id":"two","type":"decision","data":{"decisionId":"rejected","level":"L2","state":"resolved"}}]}`))
	})
	now := time.Now()
	p.state.keepReceipt("old", deliveryReceipt{Status: "sent", Card: &cardBinding{DecisionID: "first", Nonce: "old", MessageID: "om_old"}, RecordedAt: now.Add(-cardActivityWindow - time.Hour)})
	p.state.keepReceipt("second", deliveryReceipt{Status: "unknown", Card: &cardBinding{DecisionID: "second"}, RecordedAt: now.Add(-time.Hour)})
	if text, err := p.action(t.Context(), "first", "old", "om_old", "approved", "synthetic"); err != nil || text != expiredDecision {
		t.Fatalf("expired card must offer safe reissue: %s %v", text, err)
	}
	if err := p.poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(p.state.Queue) != 2 || !strings.Contains(string(p.state.Queue[0].Content), "批准") || !strings.Contains(string(p.state.Queue[1].Content), "驳回") {
		t.Fatal("event projection did not carry the native approved and rejected outcomes")
	}
	p.state.Queue = nil
	for _, id := range []string{"first", "second"} {
		if err := p.message(t.Context(), "retry-"+id, "/decision"); err != nil {
			t.Fatal(err)
		}
		if err := p.sendNext(t.Context(), func(_ context.Context, item delivery) (string, error) {
			if item.Card == nil || item.Card.DecisionID != id {
				t.Errorf("expected to reclaim %s", id)
			}
			return "", errNotSent
		}); !errors.Is(err, errNotSent) {
			t.Fatal(err)
		}
	}
}
