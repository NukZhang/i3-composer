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
