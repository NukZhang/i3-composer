package bff

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogRunPlanRequiresConfirmedCurrentInputs(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	path := backlogGenerationPath + "/" + job.ID + "/run-plan"
	selection := map[string]any{"environment": "test", "excludedStoryIds": []string{"US-001"}}

	readPlan := func(status int, body any) string {
		t.Helper()
		before := len(mustFacts(t, s, "fee"))
		reply := signedRequest(t, s, http.MethodPost, path, RoleDA, body)
		if reply.Code != status {
			t.Fatalf("预期 HTTP %d：%d %s", status, reply.Code, reply.Body)
		}
		if len(mustFacts(t, s, "fee")) != before {
			t.Fatal("预览执行范围不能写账本")
		}
		return reply.Body.String()
	}
	if body := readPlan(http.StatusConflict, selection); !strings.Contains(body, "还没有确认") {
		t.Fatalf("未确认时应指出原因：%s", body)
	}
	confirmBacklog(t, s, handler, job.ID)
	body := readPlan(http.StatusOK, selection)
	var plan struct {
		Environment string                  `json:"environment"`
		ConfirmSeq  int                     `json:"confirmationSeq"`
		SnapshotSeq int                     `json:"snapshotSeq"`
		Pins        []store.BacklogInputPin `json:"inputs"`
		Stories     []struct {
			ID       string `json:"id"`
			Included bool   `json:"included"`
		} `json:"stories"`
		AutomaticTestIDs []string `json:"automaticTestIds"`
		Boundary         string   `json:"boundary"`
	}
	if err := json.Unmarshal([]byte(body), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.ConfirmSeq <= job.SnapshotSeq || plan.SnapshotSeq != job.SnapshotSeq ||
		len(plan.Pins) != 5 || plan.Environment != "test" || !strings.Contains(plan.Boundary, "不会发布生产") ||
		len(plan.Stories) != 2 || plan.Stories[0].ID != "US-001" || plan.Stories[0].Included ||
		plan.Stories[1].ID != "US-002" || !plan.Stories[1].Included ||
		!slices.Equal(plan.AutomaticTestIDs, []string{"AC-002"}) {
		t.Fatalf("预览必须显示固定版本、输入、环境、显式排除与应执行用例：%s", body)
	}
	readPlan(http.StatusBadRequest, map[string]any{"environment": "prod"})
	readPlan(http.StatusBadRequest, map[string]any{"environment": "test", "excludedStoryIds": []string{"US-NOT-IN-BACKLOG"}})
	readPlan(http.StatusBadRequest, map[string]any{"environment": "test", "excludedStoryIds": []string{"US-001", "US-002"}})

	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.9", "draft", "# 新版领料需求")
	if body := readPlan(http.StatusConflict, selection); !strings.Contains(body, "输入已变化") {
		t.Fatalf("替换输入后应拦截旧执行范围：%s", body)
	}
}

func TestBacklogRunPinsConfirmationBeforeAskingForContract(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	path := backlogGenerationPath + "/" + job.ID + "/runs"
	plan := signedRequest(t, s, http.MethodPost, backlogGenerationPath+"/"+job.ID+"/run-plan", RolePA,
		map[string]any{"environment": "test", "excludedStoryIds": []string{"US-001"}})
	var expected struct {
		ConfirmationSeq int `json:"confirmationSeq"`
	}
	if plan.Code != http.StatusOK || json.Unmarshal(plan.Body.Bytes(), &expected) != nil || expected.ConfirmationSeq == 0 {
		t.Fatalf("准备执行摘要失败：%d %s", plan.Code, plan.Body)
	}
	in := map[string]any{
		"environment": "test", "excludedStoryIds": []string{"US-001"},
		"confirmationSeq": expected.ConfirmationSeq, "requestId": "1c6a737f-256e-41f2-9c83-7d76bfd54c7e",
	}
	first := signedRequest(t, s, http.MethodPost, path, RolePA, in)
	var run struct {
		ID          string            `json:"id"`
		Status      string            `json:"status"`
		Gaps        []json.RawMessage `json:"gaps"`
		SnapshotSeq int               `json:"snapshotSeq"`
	}
	if first.Code != http.StatusAccepted || json.Unmarshal(first.Body.Bytes(), &run) != nil ||
		run.ID == "" || run.Status != "clarification" || len(run.Gaps) == 0 || run.SnapshotSeq != job.SnapshotSeq {
		t.Fatalf("缺少可执行契约时须保留执行 ID、原快照及澄清项：%d %s", first.Code, first.Body)
	}
	retryPath := path + "/" + run.ID + "/dispatch"
	if retry := signedRequest(t, s, http.MethodPost, retryPath, RoleDA, nil); retry.Code != http.StatusConflict {
		t.Fatalf("重试入口不得绕过澄清：%d %s", retry.Code, retry.Body)
	}
	if retry := signedRequest(t, s, http.MethodPost, retryPath, RoleSA, nil); retry.Code != http.StatusForbidden {
		t.Fatalf("只允许发起角色或补契约的 DA 重试：%d %s", retry.Code, retry.Body)
	}
	sameScope := map[string]any{
		"environment": "dev", "excludedStoryIds": []string{"US-001"},
		"confirmationSeq": expected.ConfirmationSeq, "requestId": "f05a349d-7b90-4eb1-bfdb-8934ab505c03",
	}
	if duplicate := signedRequest(t, s, http.MethodPost, path, RolePA, sameScope); duplicate.Code != http.StatusConflict ||
		!strings.Contains(duplicate.Body.String(), run.ID) {
		t.Fatalf("不允许同一确认版本并发发起：%d %s", duplicate.Code, duplicate.Body)
	}
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.9", "draft", "# 已替换的 PRD")
	repeated := signedRequest(t, s, http.MethodPost, path, RolePA, in)
	if repeated.Code != http.StatusAccepted || first.Body.String() != repeated.Body.String() {
		t.Fatalf("重复请求应回到原执行，而不是重新采纳输入：%d %s", repeated.Code, repeated.Body)
	}
	in["requestId"] = "21c811df-256e-41f2-9c83-7d76bfd54c7e"
	stale := signedRequest(t, s, http.MethodPost, path, RolePA, in)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "输入已变化") {
		t.Fatalf("替换后的新发起应受拦截：%d %s", stale.Code, stale.Body)
	}
	if fake.tookCall("startWorkflow") {
		t.Fatal("契约尚未补齐前不应启动工程工作流")
	}
}
