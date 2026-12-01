package bff

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogReplacementBlocksConfirmationAndNewExecution(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	s, handler = signedReviewServer(t, s, fake)
	confirmBacklog(t, s, handler, job.ID)
	seedItem(t, s.Log, store.Item{
		ID: "US-02", Title: "打印凭条", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Accept: []string{"当领料已完成 1 次，则打印凭条留痕"}, Data: []string{"fee.claim.print"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	historyPath := fmt.Sprintf("%s/%d/prd", backlogInputsPath, job.SnapshotSeq)
	old := signedRequest(t, s, http.MethodGet, historyPath, RolePA, nil)
	if old.Code != http.StatusOK {
		t.Fatalf("应可读到原锁定 PRD：%d %s", old.Code, old.Body)
	}
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.9", "draft", "# 领料需求更新\n打印凭条使用新的标题。")
	seq := len(mustFacts(t, s, "fee"))

	confirm := signedRequest(t, s, http.MethodPost, confirmPath(job.ID), RolePA, nil)
	if confirm.Code != http.StatusOK || !strings.Contains(confirm.Body.String(), `"state":"blocked"`) ||
		!strings.Contains(confirm.Body.String(), "输入已变化") {
		t.Fatalf("过期快照必须重新锁定后才能确认：%d %s", confirm.Code, confirm.Body)
	}
	if len(mustFacts(t, s, "fee")) != seq {
		t.Fatal("输入已替换后的确认请求不应新增事实")
	}

	run := backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusBadRequest)
	if !strings.Contains(run.Body.String(), "输入已变化") || fake.tookCall("startWorkflow") {
		t.Fatalf("输入已变化时，已确认的历史版本也不能启动：%s", run.Body)
	}
	for _, fact := range mustFacts(t, s, "fee")[seq:] {
		if fact.Type != store.FactItemAdmitRejected {
			t.Fatalf("应只记录准入拒绝事实：%+v", fact)
		}
	}
	again := signedRequest(t, s, http.MethodGet, historyPath, RolePA, nil)
	if again.Code != http.StatusOK || again.Body.String() != old.Body.String() {
		t.Fatalf("替换之后，锁定 PRD 应逐字可回读：%d %s", again.Code, again.Body)
	}
}
