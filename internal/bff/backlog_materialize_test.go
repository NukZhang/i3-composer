package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 按已确认草稿生成工作项（Gitee #IL46D0）。
//
// 判据全部取自账本事实与接口返回，不看页面：
//   - 确认后生成：工作项与准入输入都在账上，且在同一条 item.created 里；
//   - 幂等：同一版生成两次，账本不出现第二组 item.created，重跑得到同一组结果；
//   - 缺必需输入：那一条失败并说清原因，其余照常生成；
//   - 已有人工同名工作项：跳过，不重复建、不覆盖；
//   - 未确认草稿：拒绝且零事实；
//   - 越权：拒绝且零事实。

func backlogItemsPath(jobID string) string {
	return "/api/projects/p1/units/fee/backlog-generations/" + jobID + "/items"
}

type materializeReply struct {
	UnitID       string                      `json:"unitId"`
	GenerationID string                      `json:"generationId"`
	Edition      int                         `json:"edition"`
	Items        []backlogMaterializeOutcome `json:"items"`
	Created      int                         `json:"created"`
	Skipped      int                         `json:"skipped"`
	Failed       int                         `json:"failed"`
	Replayed     bool                        `json:"replayed"`
}

func materialize(t *testing.T, handler http.Handler, jobID string, body any, want int) materializeReply {
	t.Helper()
	got := backlogRequest(t, handler, http.MethodPost, backlogItemsPath(jobID), RolePA, body, want)
	var reply materializeReply
	if got.Code == want && want == http.StatusOK {
		if err := json.Unmarshal(got.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
	}
	return reply
}

// materializeFactCount 数某类事实的条数：一律以账本为准，不拿返回值充当证据。
func materializeFactCount(facts []store.Fact, typ string) int {
	n := 0
	for _, fact := range facts {
		if fact.Type == typ {
			n++
		}
	}
	return n
}

// 确认后生成：工作项存在，且验收口径 / 数据范围 / 责任人随同一条创建事实落账。
func TestMaterializeConfirmedBacklogCreatesItemsWithAdmitInputs(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)

	// 缺数据范围时不生成：AT 用例与锁定 AD 都推不出库表，也不给默认值，如实报失败。
	reply := materialize(t, handler, job.ID, nil, http.StatusOK)
	if reply.Created != 0 || reply.Failed != len(job.Current.Stories) {
		t.Fatalf("推不出数据范围时应逐条失败：%+v", reply)
	}
	for _, item := range reply.Items {
		if item.Status != "failed" || !strings.Contains(item.Reason, "数据范围") {
			t.Fatalf("失败要说清缺数据范围：%+v", item)
		}
	}
	if n := materializeFactCount(mustFacts(t, s, "fee"), store.FactItemCreated); n != 0 {
		t.Fatalf("失败的那几条不该落 item.created，实际 %d 条", n)
	}

	// 给默认数据范围后逐条生成：一条 item.created 同时带齐准入输入。
	reply = materialize(t, handler, job.ID, map[string]any{"data": []string{"fee.claim.order"}}, http.StatusOK)
	if reply.Created != 2 || reply.Skipped != 0 || reply.Failed != 0 || reply.Replayed {
		t.Fatalf("两条 Story 都应生成：%+v", reply)
	}
	facts := mustFacts(t, s, "fee")
	if n := materializeFactCount(facts, store.FactItemCreated); n != 2 {
		t.Fatalf("应有两条 item.created，实际 %d 条", n)
	}
	created := map[string]store.Item{}
	for _, fact := range facts {
		if fact.Type != store.FactItemCreated {
			continue
		}
		var rec store.ItemCreated
		if err := json.Unmarshal(fact.Payload, &rec); err != nil {
			t.Fatal(err)
		}
		created[rec.ID] = rec.Item
	}
	for _, item := range reply.Items {
		if item.Status != "created" || !item.AdmitPass {
			t.Fatalf("生成的条目应带准入自检通过结论：%+v", item)
		}
		got, ok := created[item.ItemID]
		if !ok {
			t.Fatalf("回执里的 %s 不在账本的 item.created 里", item.ItemID)
		}
		if len(got.Accept) == 0 || !strings.Contains(got.Accept[0], "当") || len(got.Data) != 1 ||
			got.Data[0] != "fee.claim.order" || got.AcceptBy == "" || got.ComplyBy == "" {
			t.Fatalf("创建事实要同时带齐准入输入：%+v", got)
		}
		if got.Source == nil || got.Source.Backlog == nil || got.Source.Backlog.Generation != job.ID {
			t.Fatalf("创建工作项要记下出处（哪一版草稿的哪条 Story）：%+v", got.Source)
		}
		if got.Source.Backlog.Story != item.StoryID {
			t.Fatalf("出处里的 Story 应与回执一致：%+v / %s", got.Source.Backlog, item.StoryID)
		}
	}
	if fake.tookCall("startWorkflow") {
		t.Fatal("生成工作项不是发起执行，不该调 sidecar")
	}
}

// 幂等：同一版草稿生成两次，账本不出现第二组 item.created，重跑得到同一组结果。
func TestMaterializeBacklogIsIdempotent(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)

	first := materialize(t, handler, job.ID, map[string]any{"data": []string{"fee.claim.order"}}, http.StatusOK)
	if first.Created != 2 {
		t.Fatalf("第一次生成应有两条：%+v", first)
	}
	before := mustFacts(t, s, "fee")
	beforeCreated := materializeFactCount(before, store.FactItemCreated)

	second := materialize(t, handler, job.ID, map[string]any{"data": []string{"fee.claim.order"}}, http.StatusOK)
	if second.Created != 0 || second.Skipped != 2 || !second.Replayed {
		t.Fatalf("第二次应全部跳过并标重放：%+v", second)
	}
	after := mustFacts(t, s, "fee")
	if n := materializeFactCount(after, store.FactItemCreated); n != beforeCreated {
		t.Fatalf("重复生成不该新增 item.created：%d → %d", beforeCreated, n)
	}
	if len(after) != len(before) {
		t.Fatalf("重复生成一条事实都不该多：%d → %d", len(before), len(after))
	}
	for i := range first.Items {
		if second.Items[i].ItemID != first.Items[i].ItemID {
			t.Fatalf("重跑应得到同一组工作项：%+v / %+v", first.Items[i], second.Items[i])
		}
	}
	if fake.tookCall("startWorkflow") {
		t.Fatal("重复生成不该调 sidecar")
	}
}

// 缺必需输入的一条失败并说清原因，其余照常生成。
func TestMaterializeBacklogReportsMissingInputsPerStory(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	base := editableBacklog(t, s, handler)
	_ = fake

	// 落一版「两条 Story，其中一条没有验收用例」的草稿并确认它：确认接口会拦这种草稿，
	// 所以这里直接在账本上造出已确认的那一版，专门核对生成侧自己的判据。
	draft := domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{
		Stories: []domain.BacklogStory{
			{ID: "US-001", Title: "有验收用例的故事", AcceptanceIDs: []string{"AC-001"}},
			{ID: "US-002", Title: "没有验收用例的故事"},
		},
	}, BacklogChecks: domain.BacklogChecks{Tests: []domain.BacklogTest{{
		ID: "AC-001", Title: "超期冻结", Given: "领料单已超期", When: "提交领料单", Then: "提交被拒绝", StoryIDs: []string{"US-001"},
	}}}}
	partial := addBacklogGeneration(t, s, base, "backlog_fee_partial", draft)
	if _, err := s.Log.ConfirmBacklogGeneration(t.Context(), unitsLog, partial.BacklogGenerationRequest,
		domain.BacklogConfirmedSnapshot{Seq: partial.SnapshotSeq, Hash: partial.SnapshotHash}, "PA",
		backlogDraftActionGuard(backlogScope{registryLedger: unitsLog,
			registryFacts: mustFacts(t, s, unitsLog), unitFacts: mustFacts(t, s, "fee")}),
		store.BacklogDraftAction{ExpectedRevision: &partial.Revision}); err != nil {
		t.Fatalf("夹具确认失败：%v", err)
	}

	reply := materialize(t, handler, "backlog_fee_partial", map[string]any{"data": []string{"fee.claim.order"}}, http.StatusOK)
	if reply.Created != 1 || reply.Failed != 1 || reply.Skipped != 0 {
		t.Fatalf("一条生成、一条失败：%+v", reply)
	}
	for _, item := range reply.Items {
		switch item.StoryID {
		case "US-001":
			if item.Status != "created" || item.ItemID == "" {
				t.Fatalf("有用例的那条应生成：%+v", item)
			}
		case "US-002":
			if item.Status != "failed" || !strings.Contains(item.Reason, "验收用例") {
				t.Fatalf("没用例的那条要失败并说清缺什么：%+v", item)
			}
		}
	}
}

// 已经有人工建的同名工作项：跳过而不是重复建。
func TestMaterializeBacklogSkipsExistingSameTitleItem(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	// 人工先建了一条同名 Story（没有出处）：不能被覆盖，也不该被重复建。
	seedItem(t, s.Log, store.Item{
		ID: "US-90", Title: "打印凭条", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
		Accept: []string{"当领料已完成 1 次，则打印凭条留痕"}, Data: []string{"fee.claim.print"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	_ = fake
	before := materializeFactCount(mustFacts(t, s, "fee"), store.FactItemCreated)

	reply := materialize(t, handler, job.ID, map[string]any{"data": []string{"fee.claim.order"}}, http.StatusOK)
	if reply.Created != 1 || reply.Skipped != 1 {
		t.Fatalf("同名那条应跳过、另一条照常生成：%+v", reply)
	}
	var skipped backlogMaterializeOutcome
	for _, item := range reply.Items {
		if item.Status == "skipped" {
			skipped = item
		}
	}
	if skipped.ItemID != "US-90" || !strings.Contains(skipped.Reason, "同名") {
		t.Fatalf("跳过要说清是已有的哪一条、为什么跳：%+v", skipped)
	}
	after := materializeFactCount(mustFacts(t, s, "fee"), store.FactItemCreated)
	if after != before+1 {
		t.Fatalf("只应新增一条 item.created：%d → %d", before, after)
	}
	if it := itemOf(t, s, "US-90"); it.Source != nil && it.Source.Backlog != nil {
		t.Fatalf("人工建的工作项不该被改写出处：%+v", it.Source)
	}
}

// 未确认的草稿不能生成：确认是前置，拒绝且零事实。
func TestMaterializeRequiresConfirmation(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	_ = fake
	before := len(mustFacts(t, s, "fee"))

	got := backlogRequest(t, handler, http.MethodPost, backlogItemsPath(job.ID), RolePA,
		map[string]any{"data": []string{"fee.claim.order"}}, http.StatusConflict)
	if !strings.Contains(got.Body.String(), "还没有确认") {
		t.Fatalf("拒绝要说清是没确认：%s", got.Body)
	}
	after := mustFacts(t, s, "fee")
	if len(after) != before || materializeFactCount(after, store.FactItemCreated) != 0 {
		t.Fatalf("未确认时不该落任何事实：%d → %d", before, len(after))
	}

	// 确认之后又保存了一版修订：已确认的那一版不再是当前版本，同样不能生成——
	// 否则生成出来的工作项说不清依据的是确认的还是改过的那一版。
	confirmBacklog(t, s, handler, job.ID)
	if got := signedRequest(t, s, http.MethodPost, editPath(job.ID), RolePA, map[string]any{"edit": map[string]any{
		"stories": map[string]any{"US-002": map[string]any{"priority": "P1"}},
	}}); got.Code != http.StatusOK {
		t.Fatalf("保存修订应成功：%d %s", got.Code, got.Body)
	}
	before = len(mustFacts(t, s, "fee"))
	refused := backlogRequest(t, handler, http.MethodPost, backlogItemsPath(job.ID), RolePA,
		map[string]any{"data": []string{"fee.claim.order"}}, http.StatusConflict)
	if !strings.Contains(refused.Body.String(), "还没有确认") {
		t.Fatalf("确认后又有修订时要说清这一版已不是确认版：%s", refused.Body)
	}
	if after = mustFacts(t, s, "fee"); len(after) != before {
		t.Fatalf("拒绝时不该落任何事实：%d → %d", before, len(after))
	}
}

// 越权（没有签名会话）拒绝且账本零事实。
func TestMaterializeRejectsUnsignedSession(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	_ = fake
	before := len(mustFacts(t, s, "fee"))

	backlogRequest(t, handler, http.MethodPost, backlogItemsPath(job.ID), "", nil, http.StatusForbidden)
	after := mustFacts(t, s, "fee")
	if len(after) != before {
		t.Fatalf("越权不能落账：%d → %d", before, len(after))
	}
}

// 确认接口带 materialize=true 时，同一响应里给出逐条结论，且事实顺序是
// backlog.generation.confirmed 之后才是 item.created。
func TestConfirmWithMaterializeLedgersConfirmationThenItems(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	_ = fake
	before := len(mustFacts(t, s, "fee"))

	got := signedRequest(t, s, http.MethodPost, confirmPath(job.ID), RolePA, map[string]any{
		"materialize": true, "materializeData": []string{"fee.claim.order"},
	})
	if got.Code != http.StatusOK {
		t.Fatalf("确认并生成应成功：%d %s", got.Code, got.Body)
	}
	var reply struct {
		Confirmed   bool                      `json:"confirmed"`
		Materialize *backlogMaterializeReport `json:"materialize"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if !reply.Confirmed || reply.Materialize == nil || reply.Materialize.Created != 2 {
		t.Fatalf("响应里要给出确认结论与逐条生成结果：%s", got.Body)
	}
	facts := mustFacts(t, s, "fee")[before:]
	var order []string
	for _, fact := range facts {
		if fact.Type == store.FactBacklogGenerationConfirmed || fact.Type == store.FactItemCreated {
			order = append(order, fact.Type)
		}
	}
	want := []string{store.FactBacklogGenerationConfirmed, store.FactItemCreated, store.FactItemCreated}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("事实顺序应是确认之后才建工作项：%v", order)
	}
}

// 草稿里没有可断言验收口径的 Story 不能生成：失败并说清缺什么。
// 这里直接调领域层的构造，因为「确认」本身会拦下没有验收用例的草稿，
// 端到端走不到这条分支；但生成侧仍要自己判一次，不能依赖确认已经判过。
func TestBuildBacklogItemRejectsMissingAcceptance(t *testing.T) {
	s, _, _, _ := prototypeReviewFixture(t)
	job := store.BacklogGeneration{
		BacklogGenerationRequest: store.BacklogGenerationRequest{ID: "backlog_x"}, Confirmed: 12,
	}
	job.Current = domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{
		Stories: []domain.BacklogStory{{ID: "US-001", Title: "没有用例的故事"}},
	}}
	job.ConfirmedDraft = &job.Current

	view, err := store.Project("fee", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, outcome, ok := s.buildBacklogItem(view, "fee", job, job.Current.Stories[0],
		"BA 业务", "SA 系统", []string{"fee.claim.order"}, "", "PA")
	if ok {
		t.Fatal("没有验收用例的 Story 不能生成工作项")
	}
	if outcome.Status != "failed" || !strings.Contains(outcome.Reason, "验收用例") {
		t.Fatalf("失败要说清缺验收用例：%+v", outcome)
	}
}

// 对话台工具 materialize_backlog_items：参数只认 unitId + generationId，
// 返回逐条清单；同一版重复调用是重放（不重复建）。
func TestToolMaterializeBacklogItemsReportsPerStory(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	job := editableBacklog(t, s, handler)
	_ = fake
	confirmBacklog(t, s, handler, job.ID)

	// 默认数据范围推不出来：工具如实返回 failed，不假装成功。
	out, err := s.toolMaterializeBacklogItems(t.Context(), domain.ProjectSessionRun{Role: "PA"}, `{
		"unitId": "fee", "generationId": "`+job.ID+`"
	}`)
	if err != nil {
		t.Fatalf("工具不该因为逐条失败而报错：%v", err)
	}
	raw, _ := json.Marshal(out.Payload)
	var payload struct {
		OK      bool                        `json:"ok"`
		Created int                         `json:"created"`
		Failed  int                         `json:"failed"`
		Items   []backlogMaterializeOutcome `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.OK || payload.Created != 0 || payload.Failed != len(payload.Items) {
		t.Fatalf("推不出输入时应逐条失败并置 ok=false：%s", raw)
	}
	if out.NotifyUnit != "fee" || out.NavTarget == nil || !strings.Contains(out.Summary, "失败") {
		t.Fatalf("工具要说明结果并给出跳转：%+v", out)
	}

	// 未确认的纪录拒绝：另起一版没确认的生成记录，工具把后端原话带回。
	addBacklogGeneration(t, s, job, "backlog_fee_tool", job.Current)
	if _, err := s.toolMaterializeBacklogItems(t.Context(), domain.ProjectSessionRun{Role: "PA"}, `{
		"unitId": "fee", "generationId": "backlog_fee_tool"
	}`); err == nil || !strings.Contains(err.Error(), "还没有确认") {
		t.Fatalf("未确认的草稿要拒绝：%v", err)
	}
}
