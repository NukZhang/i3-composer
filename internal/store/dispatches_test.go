package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func createDispatchScope(t *testing.T, s *Store) DispatchScope {
	t.Helper()
	const coordinator = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	binding := domain.CoordinatorSessionBinding("synthetic", coordinator)
	owner := artifacts.DigestOf([]byte("synthetic owner"))
	created := SessionCreated{ID: coordinator, AgentID: domain.SuperAgentID,
		OwnerDigest: owner, DraftVersion: artifacts.DigestOf([]byte("synthetic draft"))}
	_, err := s.AppendOp(t.Context(), SessionLedger(coordinator), "goal/create", FactSessionBound, "BA", binding,
		AppendCondition{AfterSeq: 0, Before: []PendingFact{{Type: FactSessionCreated, Payload: created}}})
	if err != nil {
		t.Fatal(err)
	}
	return DispatchScope{
		ProjectID: binding.ProjectID, GoalID: binding.GoalID, CoordinatorDispatchID: binding.DispatchID,
		CoordinatorSessionID: coordinator, OwnerDigest: owner,
	}
}

func dispatchFixtureRequest(scope DispatchScope, id string) domain.DispatchRequest {
	return domain.DispatchRequest{ID: id, GoalID: scope.GoalID, Stage: "build", AgentID: "x-dev", SessionID: "session-" + id}
}

func dispatchFixtureClaim(id, job string) domain.DispatchClaim {
	return domain.DispatchClaim{DispatchID: id, JobID: job, WorktreeID: "workspace-" + job, BaseSHA: strings.Repeat("a", 40)}
}

func TestDispatchClaimExactlyOneAcquisition(t *testing.T) {
	for _, sameClaim := range []bool{true, false} {
		t.Run(map[bool]string{true: "同参重放", false: "异参竞争"}[sameClaim], func(t *testing.T) {
			log, baseSHA := dispatchAcceptanceStore(t)
			replica := New(log.Client(), log.StateStore(), log.Prefix())
			scope := createDispatchScope(t, log)
			request := dispatchFixtureRequest(scope, "build")
			if _, err := log.RequestDispatch(t.Context(), scope, request); err != nil {
				t.Fatal(err)
			}
			type result struct {
				receipt DispatchClaimReceipt
				err     error
			}
			results := make(chan result, 2)
			start := make(chan struct{})
			claim := dispatchFixtureClaim(request.ID, "job-a")
			other := claim
			if !sameClaim {
				other = dispatchFixtureClaim(request.ID, "job-b")
			}
			claim.BaseSHA, other.BaseSHA = baseSHA, baseSHA
			var wg sync.WaitGroup
			for _, contender := range []struct {
				log   *Store
				claim domain.DispatchClaim
			}{{log, claim}, {replica, other}} {
				wg.Go(func() {
					<-start
					receipt, err := contender.log.ClaimDispatch(t.Context(), scope, contender.claim)
					results <- result{receipt, err}
				})
			}
			close(start)
			wg.Wait()
			close(results)
			facts, err := log.Load(t.Context(), DispatchLedger(scope.GoalID))
			if err != nil || len(facts) != 2 || facts[1].Type != FactDispatchClaimed ||
				facts[1].Prev != facts[0].Hash || facts[1].Actor != request.AgentID ||
				!bytes.Contains(facts[1].Payload, []byte(claim.BaseSHA)) {
				t.Fatalf("事实链：%+v，错误：%v", facts, err)
			}
			acquired := 0
			for result := range results {
				if result.receipt.Acquired {
					acquired++
				}
				if result.receipt.Acquired || sameClaim {
					if result.err != nil || result.receipt.Fact.Hash != facts[1].Hash {
						t.Fatalf("领取回执：%+v，错误：%v", result.receipt, result.err)
					}
				} else if !errors.Is(result.err, ErrDispatchConflict) {
					t.Fatalf("异参输家未拒绝：%+v", result)
				}
			}
			if acquired != 1 {
				t.Fatalf("持有启动权的调用：%d", acquired)
			}
			session, err := log.Load(t.Context(), SessionLedger(scope.CoordinatorSessionID))
			if err != nil || len(session) != 2 || session[1].Type != FactSessionBound {
				t.Fatalf("协调会话被改写：%+v，错误：%v", session, err)
			}
		})
	}
}

func TestDispatchClaimRejectedWithoutFacts(t *testing.T) {
	log := newStore(t)
	scope := createDispatchScope(t, log)
	request := dispatchFixtureRequest(scope, "build")
	claim := dispatchFixtureClaim(request.ID, "job-a")
	wrong := scope
	wrong.OwnerDigest = artifacts.DigestOf([]byte("other owner"))
	if _, err := log.RequestDispatch(t.Context(), wrong, request); !errors.Is(err, ErrDispatchForbidden) {
		t.Fatalf("错误主体排队：%v", err)
	}
	if _, err := log.RequestDispatch(t.Context(), scope, request); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []DispatchScope{
		wrong,
		{ProjectID: "other", GoalID: scope.GoalID, CoordinatorDispatchID: scope.CoordinatorDispatchID,
			CoordinatorSessionID: scope.CoordinatorSessionID, OwnerDigest: scope.OwnerDigest},
	} {
		if r, err := log.ClaimDispatch(t.Context(), wrong, claim); r.Acquired || !errors.Is(err, ErrDispatchForbidden) {
			t.Fatalf("越权领取：%+v，错误：%v", r, err)
		}
	}
	for _, invalid := range []domain.DispatchClaim{
		{DispatchID: request.ID, JobID: claim.JobID, WorktreeID: "/private/checkout", BaseSHA: claim.BaseSHA},
		{DispatchID: request.ID, JobID: claim.JobID, WorktreeID: claim.WorktreeID, BaseSHA: "HEAD"},
		{DispatchID: request.ID, JobID: claim.JobID, WorktreeID: claim.WorktreeID, BaseSHA: strings.Repeat("0", 40)},
	} {
		if r, err := log.ClaimDispatch(t.Context(), scope, invalid); r.Acquired || !errors.Is(err, ErrDispatchInvalid) {
			t.Fatalf("无效凭据领取：%+v，错误：%v", r, err)
		}
	}
	facts, err := log.Load(t.Context(), DispatchLedger(scope.GoalID))
	if err != nil || len(facts) != 1 || facts[0].Type != FactDispatchRequested {
		t.Fatalf("拒绝之后的事实：%+v，错误：%v", facts, err)
	}
}

func TestDispatchClaimFencedOnLedgerWriteFailure(t *testing.T) {
	for _, wasCommitted := range []bool{false, true} {
		t.Run(map[bool]string{false: "写入失败", true: "游标已推进但响应丢失"}[wasCommitted], func(t *testing.T) {
			mem := newMem()
			var fail atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if fail.Load() && r.Method == http.MethodPost {
					data, err := io.ReadAll(r.Body)
					if err != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(data))
					if bytes.Contains(data, []byte(`:head"`)) && bytes.Contains(data, []byte(`"seq":2`)) {
						if wasCommitted {
							mem.ServeHTTP(httptest.NewRecorder(), r)
						}
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
				}
				mem.ServeHTTP(w, r)
			}))
			defer srv.Close()
			log := New(dapr.New(srv.URL), "mem")
			scope := createDispatchScope(t, log)
			request := dispatchFixtureRequest(scope, "build")
			if _, err := log.RequestDispatch(t.Context(), scope, request); err != nil {
				t.Fatal(err)
			}
			claim := dispatchFixtureClaim(request.ID, "job-a")
			fail.Store(true)
			if r, err := log.ClaimDispatch(t.Context(), scope, claim); err == nil || r.Acquired {
				t.Fatalf("失败写入放行：%+v，错误：%v", r, err)
			}
			fail.Store(false)
			receipt, err := log.ClaimDispatch(t.Context(), scope, claim)
			if err != nil || receipt.Acquired == wasCommitted || receipt.Fact.Type != FactDispatchClaimed {
				t.Fatalf("重试回执：%+v，错误：%v", receipt, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if receipt, err := log.ClaimDispatch(ctx, scope, claim); err == nil || receipt.Acquired {
				t.Fatalf("取消请求放行：%+v，错误：%v", receipt, err)
			}
		})
	}
}

func TestDispatchParallelWaitAndRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	log, baseSHA := dispatchAcceptanceStore(t)
	scope := createDispatchScope(t, log)
	build := dispatchFixtureRequest(scope, "build")
	verify := dispatchFixtureRequest(scope, "verify")
	for _, request := range []domain.DispatchRequest{build, verify} {
		if _, err := log.RequestDispatch(ctx, scope, request); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(s *Store, request domain.DispatchRequest, job string) (DispatchClaimReceipt, error) {
		input := dispatchFixtureClaim(request.ID, job)
		input.BaseSHA = baseSHA
		return s.ClaimDispatch(ctx, scope, input)
	}
	a, err := claim(log, build, "build-job")
	if err != nil || !a.Acquired {
		t.Fatalf("首个作业未领取：%+v，错误：%v", a, err)
	}
	if _, err := log.UpdateDispatch(ctx, a, domain.DispatchUpdate{OperationID: "start", State: domain.DispatchRunning}); err != nil {
		t.Fatal(err)
	}

	replica := New(log.Client(), log.StateStore(), log.Prefix())
	running := make(chan error, 1)
	release := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		b, err := claim(replica, verify, "verify-job")
		if err == nil && !b.Acquired {
			err = errors.New("兄弟作业未取得领取权")
		}
		if err == nil {
			_, err = replica.UpdateDispatch(ctx, b, domain.DispatchUpdate{OperationID: "start", State: domain.DispatchRunning})
		}
		running <- err
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			finished <- ctx.Err()
		case <-release:
			_, err := replica.UpdateDispatch(ctx, b, domain.DispatchUpdate{
				OperationID: "finish", State: domain.DispatchSucceeded, Artifacts: []string{"verify-synthetic-report"},
			})
			finished <- err
		}
	}()
	if err := <-running; err != nil {
		t.Fatal(err)
	}
	assertDispatchStates(t, replica, scope, domain.DispatchRunning, domain.DispatchRunning)
	if _, err := log.UpdateDispatch(ctx, a, domain.DispatchUpdate{OperationID: "wait", State: domain.DispatchWaitingInput}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	assertDispatchStates(t, replica, scope, domain.DispatchWaitingInput, domain.DispatchSucceeded)
	if _, err := log.UpdateDispatch(ctx, a, domain.DispatchUpdate{OperationID: "resume", State: domain.DispatchRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.UpdateDispatch(ctx, a, domain.DispatchUpdate{
		OperationID: "finish", State: domain.DispatchFailed, Retryable: true, Note: "synthetic failure",
	}); err != nil {
		t.Fatal(err)
	}
	retry := dispatchFixtureRequest(scope, "build-retry")
	retry.AttemptOf = build.ID
	if _, err := log.RequestDispatch(ctx, scope, retry); err != nil {
		t.Fatal(err)
	}
	retryReceipt, err := claim(replica, retry, "retry-job")
	if err != nil || !retryReceipt.Acquired {
		t.Fatalf("重试未领取：%+v，错误：%v", retryReceipt, err)
	}
	replay, err := claim(replica, build, "build-job")
	if err != nil || replay.Acquired || replay.Fact.Hash != a.Fact.Hash {
		t.Fatalf("重试改动了首次领取：%+v，错误：%v", replay, err)
	}
	views := assertDispatchStates(t, replica, scope, domain.DispatchFailed, domain.DispatchSucceeded, domain.DispatchClaimed)
	if views[0].Claim.JobID != "build-job" || views[2].AttemptOf != views[0].ID ||
		views[2].Claim.JobID != "retry-job" || views[1].Artifacts[0] != "verify-synthetic-report" {
		t.Fatalf("重放丢失作业历史：%+v", views)
	}
	facts, err := replica.Load(ctx, DispatchLedger(scope.GoalID))
	if err != nil || len(facts) != 12 {
		t.Fatalf("作业事实：%+v，错误：%v", facts, err)
	}
	if os.Getenv("I3_TEST_DISPATCH_DAPR_URL") != "" {
		data, err := json.Marshal(struct {
			LedgerPrefix string `json:"ledgerPrefix"`
			GitBaseSHA   string `json:"gitBaseSHA"`
			Facts        []Fact `json:"facts"`
		}{log.Prefix(), baseSHA, facts})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("DISPATCH_FACTS %s", data)
	}
}

func TestDispatchCompletionRequiresAcquiredReceipt(t *testing.T) {
	log := newStore(t)
	ctx := t.Context()
	scope := createDispatchScope(t, log)
	request := dispatchFixtureRequest(scope, "race")
	if _, err := log.RequestDispatch(ctx, scope, request); err != nil {
		t.Fatal(err)
	}
	input := dispatchFixtureClaim(request.ID, "job-race")
	winner, err := log.ClaimDispatch(ctx, scope, input)
	if err != nil || !winner.Acquired {
		t.Fatalf("缺少领取权：%+v，错误：%v", winner, err)
	}
	replay, err := log.ClaimDispatch(ctx, scope, input)
	if err != nil || replay.Acquired {
		t.Fatalf("同参重放：%+v，错误：%v", replay, err)
	}
	replay.Acquired = true
	start := domain.DispatchUpdate{OperationID: "start", State: domain.DispatchRunning}
	if _, err := log.UpdateDispatch(ctx, replay, start); !errors.Is(err, ErrDispatchForbidden) {
		t.Fatalf("回放取得写入授权：%v", err)
	}
	if _, err := log.UpdateDispatch(ctx, winner, start); err != nil {
		t.Fatal(err)
	}
	if _, err := log.UpdateDispatch(ctx, winner, domain.DispatchUpdate{
		OperationID: "no-artifacts", State: domain.DispatchSucceeded,
	}); !errors.Is(err, ErrDispatchInvalid) {
		t.Fatalf("缺少制品仍接受完成：%v", err)
	}
	wrong := scope
	wrong.GoalID = "goal-unrelated"
	if _, err := log.CancelDispatch(ctx, wrong, request.ID, "cancel", "unrelated"); !errors.Is(err, ErrDispatchForbidden) {
		t.Fatalf("跨 Goal 取消：%v", err)
	}
	replica := New(log.Client(), log.StateStore())
	complete := domain.DispatchUpdate{OperationID: "complete", State: domain.DispatchSucceeded, Artifacts: []string{"report"}}
	updates := make(chan error, 2)
	go func() { _, err := log.UpdateDispatch(ctx, winner, complete); updates <- err }()
	go func() {
		_, err := replica.CancelDispatch(ctx, scope, request.ID, "cancel", "synthetic cancellation")
		updates <- err
	}()
	accepted := 0
	for range 2 {
		err := <-updates
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrDispatchConflict) {
			t.Fatal(err)
		}
	}
	facts, err := replica.Load(ctx, DispatchLedger(scope.GoalID))
	if err != nil || len(facts) != 4 || accepted != 1 {
		t.Fatalf("应仅成功写入一个终态，实际 %d，事实：%+v，错误：%v", accepted, facts, err)
	}
	if facts[3].Type == FactDispatchCompleted {
		fact, err := log.UpdateDispatch(ctx, winner, complete)
		if err != nil || fact.Hash != facts[3].Hash {
			t.Fatalf("完成重放变更了事实：%+v，错误：%v", fact, err)
		}
	}
}

func assertDispatchStates(t *testing.T, s *Store, scope DispatchScope, states ...domain.DispatchState) []domain.Dispatch {
	t.Helper()
	views, err := s.Dispatches(t.Context(), scope)
	if err != nil || len(views) != len(states) {
		t.Fatalf("作业投影：%+v，错误：%v", views, err)
	}
	for i, status := range states {
		if views[i].State != status {
			t.Fatalf("%s 状态为 %s，期望 %s", views[i].ID, views[i].State, status)
		}
	}
	return views
}

func dispatchAcceptanceStore(t *testing.T) (*Store, string) {
	t.Helper()
	endpoint := os.Getenv("I3_TEST_DISPATCH_DAPR_URL")
	if endpoint == "" {
		return newStore(t), strings.Repeat("a", 40)
	}
	gitDir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", gitDir}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + gitDir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("本地合成 Git：%s，错误：%v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("-c", "init.templateDir=", "init", "--object-format=sha1", "--quiet")
	git("-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false", "-c", "user.name=Synthetic",
		"-c", "user.email=synthetic@example.invalid", "commit", "--allow-empty", "--quiet", "-m", "Synthetic Dispatch base")
	return New(dapr.New(endpoint), "statestore", "il1byl-"+rand.Text()+"/"), git("rev-parse", "HEAD")
}
