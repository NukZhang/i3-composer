package dapr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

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
