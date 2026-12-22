package dapr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestCreateStateAcknowledgesCASWithoutReadingETag(t *testing.T) {
	created := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1.0/state/statestore" {
			t.Error("只需写入 CAS 成功，不需要重新 GET 取 ETag")
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		var items []struct {
			Key     string
			ETag    string
			Options map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&items); err != nil || len(items) != 1 ||
			items[0].Key != "fixture" || items[0].ETag != "0" || items[0].Options["concurrency"] != ConcurrencyFirstWrite {
			t.Error("只有尚未创建的写入标记才能成功")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if created {
			w.WriteHeader(http.StatusConflict)
			return
		}
		created = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client := New(server.URL)
	if err := client.CreateState(t.Context(), "statestore", "fixture", "value"); err != nil {
		t.Fatal(err)
	}
	if err := client.CreateState(t.Context(), "statestore", "fixture", "value"); !errors.Is(err, ErrConflict) {
		t.Fatalf("重复领取写入权 = %v", err)
	}
}

// Unreachable 只认「连不上 / 暂时不可用」；业务错误（etag 冲突、参数错）不能被它吞成重试。
func TestUnreachableOnlyForTransportAndTransient(t *testing.T) {
	c := New("http://127.0.0.1:1") // 没有进程监听这个端口：连不上
	_, _, err := c.GetState(context.Background(), "statestore", "k")
	if err == nil || !Unreachable(err) {
		t.Fatalf("连不上 sidecar 应判为可重试，err=%v", err)
	}

	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{ErrConflict, false},
		{ErrWriteBlocked, false},
		{fmt.Errorf("wrap: %w", ErrWriteBlocked), false},
		{errors.New("dapr set state statestore/x: 400 bad request"), false},
		{errors.New("dapr get state statestore/x: 503 service unavailable"), true},
		{fmt.Errorf("wrap: %w", context.DeadlineExceeded), true},
	} {
		if got := Unreachable(tc.err); got != tc.want {
			t.Errorf("Unreachable(%v) = %v，期望 %v", tc.err, got, tc.want)
		}
	}
}

func TestStartWorkflowRecognizesExistingInstance(t *testing.T) {
	const instance = "backlog_run_123"
	for _, tt := range []struct {
		name     string
		status   int
		body     string
		conflict bool
	}{
		{"HTTP 409", http.StatusConflict, "", true},
		{"包装的 AlreadyExists", http.StatusInternalServerError,
			`{"errorCode":"ERR_START_WORKFLOW","message":"failed to start workflow: rpc error: code = AlreadyExists desc = an active workflow with ID 'backlog_run_123' already exists"}`, true},
		{"另一个实例", http.StatusInternalServerError,
			`{"errorCode":"ERR_START_WORKFLOW","message":"rpc error: code = AlreadyExists desc = an active workflow with ID 'backlog_run_456' already exists"}`, false},
		{"外层错误包含实例冲突字符串", http.StatusInternalServerError,
			`{"errorCode":"ERR_START_WORKFLOW","message":"rpc error: code = Internal desc = upstream rpc error: code = AlreadyExists desc = an active workflow with ID 'backlog_run_123' already exists"}`, false},
		{"其他运行时错误", http.StatusInternalServerError,
			`{"errorCode":"ERR_START_WORKFLOW","message":"rpc error: code = Unavailable desc = no worker"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)
			err := New(server.URL).StartWorkflow(t.Context(), "dapr", "backlog-run", instance, nil)
			if err == nil || errors.Is(err, ErrConflict) != tt.conflict {
				t.Fatalf("启动结果应保持真实冲突语义：%v", err)
			}
		})
	}
}

func TestWriteGuardBlocksAllMutatingCallsAndCancelsInFlight(t *testing.T) {
	var hits atomic.Int32
	entered := make(chan struct{})
	releaseSrv := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/v1.0/state/statestore" && r.Method == http.MethodPost {
			select {
			case <-entered:
			default:
				close(entered)
			}
			select {
			case <-r.Context().Done():
			case <-releaseSrv:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer func() {
		close(releaseSrv)
		server.Close()
	}()

	c := New(server.URL)
	// 1. 写闸门已拒绝时，所有写方法在发包前即被拦截，不得触达服务端。
	c.SetWriteGuard(func(ctx context.Context) (context.Context, func(), error) {
		return nil, nil, ErrWriteBlocked
	})
	for name, call := range map[string]func() error{
		"SetState": func() error {
			_, err := c.SetState(context.Background(), "statestore", "k", "v", "")
			return err
		},
		"CreateState":        func() error { return c.CreateState(context.Background(), "statestore", "k", "v") },
		"DeleteState":        func() error { return c.DeleteState(context.Background(), "statestore", "k") },
		"CompareAndSetState": func() error { return c.CompareAndSetState(context.Background(), "statestore", StateCAS{Key: "k", Value: "v"}) },
		"Publish":            func() error { return c.Publish(context.Background(), "pubsub", "t", map[string]string{"a": "b"}) },
		"StartWorkflow":      func() error { return c.StartWorkflow(context.Background(), "dapr", "wf", "id", nil) },
		"RaiseEvent":         func() error { return c.RaiseEvent(context.Background(), "dapr", "id", "ev", nil) },
		"TerminateWorkflow":  func() error { return c.TerminateWorkflow(context.Background(), "dapr", "id") },
	} {
		if err := call(); !errors.Is(err, ErrWriteBlocked) || Unreachable(err) {
			t.Fatalf("%s 应被 ErrWriteBlocked 拦截且不可重试：%v", name, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("被拦截的写操作不应访问服务端，hits=%d", hits.Load())
	}

	// 2. 在途写进行中发生失证取消时，即使调用方用 context.Background() 也会立即中止并返回 ErrWriteBlocked。
	leaseCtx, leaseCancel := context.WithCancelCause(t.Context())
	c.SetWriteGuard(func(ctx context.Context) (context.Context, func(), error) {
		wctx, cancel := context.WithCancelCause(ctx)
		stop := context.AfterFunc(leaseCtx, func() { cancel(ErrWriteBlocked) })
		return wctx, func() { stop(); cancel(nil) }, nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := c.SetState(context.Background(), "statestore", "k", "v", "")
		done <- err
	}()
	<-entered
	leaseCancel(ErrWriteBlocked)
	if err := <-done; !errors.Is(err, ErrWriteBlocked) || Unreachable(err) {
		t.Fatalf("在途写失证应返回 ErrWriteBlocked 且不可重试：%v", err)
	}
}
