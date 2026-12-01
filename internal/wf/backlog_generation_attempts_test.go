package wf

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogFailureReasonKeepsSafeDuplicateLocation(t *testing.T) {
	const text = "# PRD\n## US-INTERNAL-SECRET 私密标题\n## US-INTERNAL-SECRET 重复"
	_, err := domain.GenerateBacklogPlan([]domain.BacklogSource{{
		Kind: "prd", Version: "v1", Format: "markdown", Digest: artifacts.DigestOf([]byte(text)), SourceSeq: 1, Text: text,
	}})
	if err == nil {
		t.Fatal("重复编号应由真实生成器拒绝")
	}
	const fallback = "PA Agent 无法生成 Story 与 Task"
	reason := backlogFailureReason(err, fallback)
	if !strings.Contains(reason, "Story") || !strings.Contains(reason, "重复") || !strings.Contains(reason, "第 3 行") ||
		strings.Contains(reason, "SECRET") || strings.Contains(reason, "私密标题") {
		t.Fatalf("原因应描述锁定输入中的问题并省略原始编号与正文：%q", reason)
	}
	if got := backlogFailureReason(errors.New("internal transport error with secret"), fallback); got != fallback {
		t.Fatalf("未知错误泄露了内部详情：%q", got)
	}
}

func TestBacklogProgressStorageFailureIsRetryableAndSanitizedAfterAwait(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal-state-key", http.StatusBadGateway)
	}))
	t.Cleanup(sidecar.Close)
	acts := &Activities{D: Deps{Log: store.New(dapr.New(sidecar.URL), "state")}}
	result, err := acts.trackedBacklogPlan(t.Context(), BacklogGenerationInput{Request: store.BacklogGenerationRequest{
		ID: "tracked", UnitID: "fee", WorkflowVersion: 2,
	}})
	if err == nil || result.Reason != "" {
		t.Fatalf("进度账本错误应作为 activity 错误交给 Dapr 重试：%+v / %v", result, err)
	}

	// 当前 SDK 的 Await 把失败详情折叠为固定前缀加 activity 的错误消息。
	awaitErr := fmt.Errorf("task failed with an error: %v", err)
	reason := backlogActivityFailureReason(awaitErr, backlogPlanFailure)
	if reason != "未能将生成进度写入账本" || strings.Contains(reason, "internal-state-key") {
		t.Fatalf("重试耗尽后应报告安全的账本诊断：%q", reason)
	}
}

func TestBacklogActivityFailureReasonRecognizesOnlyRecordedCategories(t *testing.T) {
	for _, test := range []struct{ message, want string }{
		{"task failed with an error: i3-backlog:source-read: internal-source-path", "未能读取锁定输入"},
		{"task failed with an error: worker detail mentions i3-backlog:progress-write: secret", backlogChecksFailure},
		{"task failed with an error: internal RPC error", backlogChecksFailure},
	} {
		if got := backlogActivityFailureReason(errors.New(test.message), backlogChecksFailure); got != test.want {
			t.Errorf("原因 = %q，期望 %q", got, test.want)
		}
	}
}
