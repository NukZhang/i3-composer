package dapr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
