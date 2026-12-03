package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const pilotPath = "/api/items/US-01/spec-delivery?pbc=fee"

type pilotResponse struct {
	Eligible bool                  `json:"eligible"`
	Current  *domain.SpecDelivery  `json:"current"`
	History  []domain.SpecDelivery `json:"history"`
}

func pilotDTO(t *testing.T, out map[string]any) pilotResponse {
	t.Helper()
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var dto pilotResponse
	if err := json.Unmarshal(raw, &dto); err != nil {
		t.Fatal(err)
	}
	return dto
}

func pilotSpec() domain.ServiceSpec {
	required, existing, missing := true, true, false
	return domain.ServiceSpec{
		Entity: "访客申请",
		Fields: []domain.SpecField{{Name: "name", Label: "访客姓名", Kind: "text", Required: &required}},
		Scenarios: []domain.SpecScenario{
			{ID: "AC-1", Title: "登记成功", Given: "姓名已填", When: "登记", Then: "登记成功", Action: "register", Input: map[string]string{"name": "小李"}, ExpectedStatus: 201},
			{ID: "AC-2", Title: "缺姓名", Given: "姓名未填", When: "登记", Then: "拒绝", Action: "register", ExpectedStatus: 400},
			{ID: "AC-3", Title: "查到", Given: "已登记", When: "按编号查询", Then: "返回记录", Action: "lookup", LookupExisting: &existing, Input: map[string]string{"name": "小李"}, ExpectedStatus: 200},
			{ID: "AC-4", Title: "查无", Given: "编号不存在", When: "按编号查询", Then: "查无记录", Action: "lookup", LookupExisting: &missing, ExpectedStatus: 404},
		},
	}
}

func newPilot(t *testing.T, data ...string) *harness {
	t.Helper()
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	it := admittedItem()
	if len(data) != 0 {
		it.Data = data
	} else {
		it.Data = []string{"reception.visitor.name"}
	}
	seedItem(t, h.st, it)
	return h
}

func pilotRequest(t *testing.T, h *harness, method, path string, body any, role Role, want int) map[string]any {
	t.Helper()
	resp, out := h.do(t, method, path, body, role)
	if resp.StatusCode != want {
		t.Fatalf("%s %s %s: want %d, got %d %v", role, method, path, want, resp.StatusCode, out)
	}
	return out
}

func pilotAction(t *testing.T, h *harness, role Role, want int, action string, rev int, extra map[string]any) pilotResponse {
	t.Helper()
	body := map[string]any{"action": action, "revision": rev}
	for key, value := range extra {
		body[key] = value
	}
	return pilotDTO(t, pilotRequest(t, h, http.MethodPost, pilotPath, body, role, want))
}

// 模拟工作流已经追加了状态事实，HTTP 测试仍通过真实账本投影读写。
func pilotWorkflowState(t *testing.T, h *harness, state domain.SpecDelivery) {
	t.Helper()
	if _, err := h.st.Append(t.Context(), "fee", store.FactSpecDelivery, "i3-workflow",
		store.SpecDeliveryFact{ID: "US-01", Action: "observe", State: state}); err != nil {
		t.Fatal(err)
	}
}

func TestSpecDeliveryRequiresScopedSignedRole(t *testing.T) {
	h := newPilot(t)
	before := len(mustLoad(t, h.st))
	body := map[string]any{"action": "save", "revision": 0, "spec": pilotSpec()}
	for _, role := range []Role{"", RoleDA, RolePA, RoleSA} {
		pilotRequest(t, h, http.MethodPost, pilotPath, body, role, http.StatusForbidden)
	}
	pilotRequest(t, h, http.MethodPost, strings.Split(pilotPath, "?")[0], body, RoleBA, http.StatusBadRequest)
	pilotRequest(t, h, http.MethodPost, strings.ReplaceAll(pilotPath, "fee", "other"), body, RoleBA, http.StatusNotFound)
	pilotAction(t, h, RoleBA, http.StatusForbidden, "approve", 0, nil)
	if got := len(mustLoad(t, h.st)); got != before {
		t.Fatalf("被拒的写入追加了 %d 条事实", got-before)
	}
}

func TestSpecDeliveryDraftAndExactRetry(t *testing.T) {
	h := newPilot(t)
	empty := pilotDTO(t, pilotRequest(t, h, http.MethodGet, pilotPath, nil, RoleDA, http.StatusOK))
	if !empty.Eligible || empty.Current != nil || empty.History == nil || len(empty.History) != 0 {
		t.Fatalf("初始试点详情 = %+v", empty)
	}
	spec := pilotSpec()
	spec.Scenarios[0].Then = ""
	extra := map[string]any{"spec": spec}
	out := pilotAction(t, h, RoleBA, http.StatusOK, "save", 0, extra)
	if out.Current == nil || out.Current.Stage != domain.SpecDraft || out.Current.Round != 1 || out.Current.Revision != 1 || out.Current.Docs.Spec == "" || len(out.Current.Questions) == 0 {
		t.Fatalf("候选草稿 = %+v", out.Current)
	}
	before := len(mustLoad(t, h.st))
	pilotAction(t, h, RoleBA, http.StatusOK, "save", 0, extra)
	spec.Scenarios[0].Then = "修改过的预期"
	pilotAction(t, h, RoleBA, http.StatusConflict, "save", 0, map[string]any{"spec": spec})
	if len(mustLoad(t, h.st)) != before {
		t.Fatal("重复或陈旧请求追加了事实")
	}
}

func TestSpecDeliveryOnlyOnePristineStoryOwnsUnit(t *testing.T) {
	h := newPilot(t)
	second := admittedItem()
	second.ID = "US-02"
	seedItem(t, h.st, second)
	pilotAction(t, h, RoleBA, http.StatusOK, "save", 0, map[string]any{"spec": pilotSpec()})
	secondPath := strings.ReplaceAll(pilotPath, "US-01", second.ID)
	out := pilotDTO(t, pilotRequest(t, h, http.MethodGet, secondPath, nil, RoleBA, http.StatusOK))
	if out.Eligible || out.Current != nil {
		t.Fatalf("另一工作项被标为可试点: %+v", out)
	}
	pilotRequest(t, h, http.MethodPost, secondPath, map[string]any{
		"action": "save", "revision": 0, "spec": pilotSpec(),
	}, RoleBA, http.StatusConflict)
}

func TestSpecDeliveryApproveChecksDeclaredFieldsAndFreezesInputs(t *testing.T) {
	h := newPilot(t, "visitor.full_name")
	state := domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecReview, Storage: domain.SpecFileStorage,
		Executor: domain.SpecGoExecutor, Spec: pilotSpec(), Docs: domain.SpecDocuments{Spec: "规格", Plan: "方案"}}
	pilotWorkflowState(t, h, state)
	before := len(mustLoad(t, h.st))
	pilotAction(t, h, RoleDA, http.StatusBadRequest, "approve", 2, nil)
	if len(mustLoad(t, h.st)) != before {
		t.Fatal("未声明规格字段仍记录了批准")
	}
	inputsPath := "/api/items/US-01/inputs?pbc=fee"
	pilotRequest(t, h, http.MethodPost, inputsPath, map[string]any{"data": []string{"visitor.name"}}, RoleBA, http.StatusOK)
	after := mustLoad(t, h.st)
	if len(after) != before+2 {
		t.Fatalf("补准入输入与规格版本应同时落链，新增 %d 条", len(after)-before)
	}
	pilotAction(t, h, RoleDA, http.StatusConflict, "approve", 2, nil)
	out := pilotAction(t, h, RoleDA, http.StatusOK, "approve", 3, nil)
	if out.Current == nil || out.Current.Revision != 4 || out.Current.Stage != domain.SpecApproved || out.Current.ApprovedBy != "DA" {
		t.Fatalf("确认状态 = %+v", out.Current)
	}
	before = len(mustLoad(t, h.st))
	pilotRequest(t, h, http.MethodPost, inputsPath, map[string]string{"acceptBy": "另一位 BA"}, RoleBA, http.StatusConflict)
	pilotAction(t, h, RoleBA, http.StatusConflict, "save", 4, map[string]any{"spec": pilotSpec()})
	if len(mustLoad(t, h.st)) != before {
		t.Fatal("确认后的工作项仍能修改输入")
	}
}

func TestSpecDeliveryBASavesChangedBusinessReturn(t *testing.T) {
	for _, tc := range []struct {
		name, then, wantStage string
	}{
		{"完整输入进入待审", "已核对后登记", domain.SpecReview},
		{"缺项进入澄清", "", domain.SpecClarification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPilot(t)
			pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecReview,
				Storage: domain.SpecFileStorage, Spec: pilotSpec(), Docs: domain.SpecDocuments{Plan: "已生成方案"}})
			pilotAction(t, h, RoleDA, http.StatusOK, "return", 2, map[string]any{"reason": "请 BA 调整登记预期"})
			before := len(mustLoad(t, h.st))
			spec := pilotSpec()
			spec.Fields[0].Values = []string{}
			spec.Scenarios[1].Input = map[string]string{}
			pilotAction(t, h, RoleBA, http.StatusConflict, "save", 3, map[string]any{"spec": spec})
			if len(mustLoad(t, h.st)) != before {
				t.Fatal("原样保存替代了退回决定")
			}
			spec.Scenarios[0].Then = tc.then
			out := pilotAction(t, h, RoleBA, http.StatusOK, "save", 3, map[string]any{
				"spec": spec, "reason": "按业务反馈更新",
			})
			if out.Current == nil || out.Current.Stage != tc.wantStage || out.Current.Revision != 4 ||
				out.Current.Reason != "按业务反馈更新" || out.Current.Spec.Scenarios[0].Then != tc.then ||
				out.History[1].Reason != "请 BA 调整登记预期" {
				t.Fatalf("调整退回规格的结果 = %+v", out)
			}
		})
	}
}

func TestSpecDeliveryReturnAndReviseKeepsUnsupportedStorageBlocked(t *testing.T) {
	h := newPilot(t)
	pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecReview,
		Storage: domain.SpecFileStorage, Spec: pilotSpec(), Docs: domain.SpecDocuments{Plan: "已生成方案"}})
	pilotAction(t, h, RoleDA, http.StatusBadRequest, "return", 2, nil)
	pilotAction(t, h, RoleDA, http.StatusOK, "return", 2, map[string]any{"reason": "补充存储约束"})
	pilotAction(t, h, RoleDA, http.StatusConflict, "approve", 2, nil)
	out := pilotAction(t, h, RoleDA, http.StatusOK, "revise", 3, map[string]any{"storage": "redis"})
	if out.Current == nil || out.Current.Stage != domain.SpecReturned || out.Current.Storage != "redis" || out.Current.Reason == "" {
		t.Fatalf("不支持的存储没有保持退回状态: %+v", out.Current)
	}
	blockReason := out.Current.Reason
	spec := pilotSpec()
	spec.Scenarios[0].Then = ""
	out = pilotAction(t, h, RoleBA, http.StatusOK, "save", 4, map[string]any{"spec": spec})
	if out.Current == nil || out.Current.Stage != domain.SpecReturned || out.Current.Storage != "redis" ||
		out.Current.Reason != blockReason || len(out.Current.Questions) == 0 {
		t.Fatalf("BA 保存应更新业务问题并保留技术阻断: %+v", out.Current)
	}
	pilotAction(t, h, RoleDA, http.StatusConflict, "approve", 5, nil)
	out = pilotAction(t, h, RoleDA, http.StatusOK, "revise", 5, map[string]any{"storage": "file"})
	if out.Current == nil || out.Current.Stage != domain.SpecClarification || out.Current.Storage != "file" {
		t.Fatalf("DA 修改存储后应回到业务澄清: %+v", out.Current)
	}
	out = pilotAction(t, h, RoleBA, http.StatusOK, "save", 6, map[string]any{"spec": pilotSpec()})
	if out.Current == nil || out.Current.Stage != domain.SpecReview || len(out.History) != 6 || out.History[4].Reason != "补充存储约束" {
		t.Fatalf("完成澄清后应重新待审并保留原退回理由: %+v", out)
	}
}

func TestSpecDeliveryReopenResetsRoundAndUsesLatestBaseline(t *testing.T) {
	h := newPilot(t)
	commit := domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}}
	baseline := domain.SpecDelivery{Round: 1, Revision: 3, Stage: domain.SpecRunning, ApprovedRevision: 2,
		Spec: pilotSpec(), Architecture: domain.GoLayeredV1}
	pilotWorkflowState(t, h, baseline)
	if _, err := h.st.Append(t.Context(), "fee", store.FactCommitCreated, "i3-pipeline", store.CommitCreated{
		Commit: commit, Spec: &store.SpecCommit{ItemID: "US-01", Round: 1, Revision: 2, Architecture: domain.GoLayeredV1},
	}); err != nil {
		t.Fatal(err)
	}
	pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 5, Stage: domain.SpecVerified,
		Instance: "old_instance", Commit: commit.No, ApprovedBy: "DA", Spec: pilotSpec(), Storage: domain.SpecFileStorage,
		Docs: domain.SpecDocuments{Spec: "旧规格", Plan: "旧方案", Tasks: "旧任务"}})
	out := pilotAction(t, h, RoleDA, http.StatusOK, "reopen", 5, nil)
	if out.Current == nil || out.Current.Stage != domain.SpecDraft || out.Current.Round != 2 || out.Current.Revision != 6 ||
		out.Current.Instance != "" || out.Current.Commit != "" || out.Current.ApprovedBy != "" || out.Current.ApprovedRevision != 0 ||
		!out.Current.Docs.CompleteDesign() || slices.ContainsFunc(out.Current.Trace, func(link domain.SpecTrace) bool { return link.Result != "" }) {
		t.Fatalf("新轮次没有重置机器证据: %+v", out.Current)
	}
	review := *out.Current
	review.Stage = domain.SpecReview
	review.Docs.Plan = "第二轮方案"
	pilotWorkflowState(t, h, review)
	pilotAction(t, h, RoleDA, http.StatusConflict, "approve", 6, nil)
	out = pilotAction(t, h, RoleDA, http.StatusOK, "approve", 6, map[string]any{
		"codeMode": "increment", "base": map[string]string{"commit": "1.0.1", "code": "1.0.1"},
	})
	if out.Current == nil || out.Current.BaseCommit != "1.0.1" || out.Current.CodeChange == nil ||
		out.Current.CodeChange.Code != "1.0.1" || out.Current.CodeChange.Mode != domain.CodeIncrement {
		t.Fatalf("确认没有固定最新基线: %+v", out.Current)
	}
}

func TestSpecDeliveryStartsDedicatedWorkflowWithoutBFFFacts(t *testing.T) {
	h := newPilot(t)
	pilotAction(t, h, RoleBA, http.StatusOK, "save", 0, map[string]any{"spec": pilotSpec()})
	started := make(chan struct {
		path, instance string
		body           map[string]any
	}, 1)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			started <- struct {
				path, instance string
				body           map[string]any
			}{r.URL.Path, r.URL.Query().Get("instanceID"), body}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	bff := NewServer(h.st, dapr.New(sidecar.URL), NewSessions([]byte("test-key")), "dapr")
	bff.WfName = "test-delivery"
	srv := httptest.NewServer(bff.Handler())
	t.Cleanup(srv.Close)

	before := len(mustLoad(t, h.st))
	path := "/api/items/US-01/run?pbc=fee"
	resp, body := h.doOn(t, srv, http.MethodPost, path, nil, RoleDA)
	if resp.StatusCode != http.StatusAccepted || body["instance"] != "fee_US-01_spec_1_1" {
		t.Fatalf("发起响应 = %d %v", resp.StatusCode, body)
	}
	select {
	case got := <-started:
		start, _ := got.body["specStart"].(map[string]any)
		if got.path != "/v1.0/workflows/dapr/"+wf.SpecWorkflowName("test-delivery")+"/start" ||
			got.instance != "fee_US-01_spec_1_1" || start["round"] != float64(1) || start["revision"] != float64(1) ||
			start["by"] != "DA" || start["instance"] != got.instance || start["waivers"] == nil {
			t.Fatalf("Dapr 发起请求 = %+v", got)
		}
	default:
		t.Fatal("没有发起 Dapr workflow")
	}
	if len(mustLoad(t, h.st)) != before {
		t.Fatal("BFF 提前写入了工作流负责的事实")
	}

	// 第一版尚未由活动认领，BA 可以修改草稿。重发不能占用第一版的 Dapr 实例号。
	pilotAction(t, h, RoleBA, http.StatusOK, "save", 1, map[string]any{"spec": pilotSpec()})
	resp, body = h.doOn(t, srv, http.MethodPost, path, nil, RoleDA)
	if resp.StatusCode != http.StatusAccepted || body["instance"] != "fee_US-01_spec_1_2" {
		t.Fatalf("新版草稿应使用新实例号，实际 %d %v", resp.StatusCode, body)
	}
	select {
	case got := <-started:
		start, _ := got.body["specStart"].(map[string]any)
		if got.instance != "fee_US-01_spec_1_2" || start["round"] != float64(1) || start["revision"] != float64(2) {
			t.Fatalf("新版草稿发起请求 = %+v", got)
		}
	default:
		t.Fatal("未发起新版草稿")
	}
}

func TestSpecDeliveryConcurrentOpposingDecisionsOnlyWriteOnce(t *testing.T) {
	h := newPilot(t)
	review, err := domain.PrepareSpecDelivery(domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecReview,
		Storage: domain.SpecFileStorage, Spec: pilotSpec()}, "访客申请", nil)
	if err != nil {
		t.Fatal(err)
	}
	pilotWorkflowState(t, h, review)
	// 两个 BFF 共享账本，进程内的注册表锁无法为这两个请求串行化。
	otherLog := store.New(dapr.New(h.ds.URL), "fake")
	other := httptest.NewServer(NewServer(otherLog, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler())
	t.Cleanup(other.Close)
	before := len(mustLoad(t, h.st))
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, set := range []struct {
		srv *httptest.Server
		in  map[string]any
	}{
		{h.srv, map[string]any{"action": "approve", "revision": 2}},
		{other, map[string]any{"action": "return", "revision": 2, "reason": "请补约束"}},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, _ := h.doOn(t, set.srv, http.MethodPost, pilotPath, set.in, RoleDA)
			codes <- resp.StatusCode
		}()
	}
	wg.Wait()
	close(codes)
	seen := map[int]int{}
	for code := range codes {
		seen[code]++
	}
	if seen[http.StatusOK] != 1 || seen[http.StatusConflict] != 1 || len(mustLoad(t, h.st)) != before+1 {
		t.Fatalf("并发相反决定的状态码 = %v", seen)
	}
}

func TestSpecDeliveryDecisionSurvivesLostWake(t *testing.T) {
	h := newPilot(t)
	const instance = "fee_US-01_spec_1_1"
	review, err := domain.PrepareSpecDelivery(domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecReview, Instance: instance,
		Storage: domain.SpecFileStorage, Spec: pilotSpec()}, "访客申请", nil)
	if err != nil {
		t.Fatal(err)
	}
	pilotWorkflowState(t, h, review)
	wake := make(chan string, 2)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "raiseEvent") {
			// 事件发送时必须已经能从账本读取批准状态。
			facts, err := h.st.Load(r.Context(), "fee")
			if err != nil {
				t.Error(err)
			} else if v, err := store.Project("fee", facts); err != nil || v.Items["US-01"].SpecDelivery.Stage != domain.SpecApproved {
				t.Errorf("发出唤醒时批准尚未落账: %v", err)
			}
			wake <- r.URL.Path
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h.fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	bff := NewServer(h.st, dapr.New(sidecar.URL), NewSessions([]byte("test-key")), "dapr")
	srv := httptest.NewServer(bff.Handler())
	t.Cleanup(srv.Close)

	resp, body := h.doOn(t, srv, http.MethodPost, pilotPath, map[string]any{"action": "approve", "revision": 2}, RoleDA)
	if resp.StatusCode != http.StatusOK || pilotDTO(t, body).Current.Stage != domain.SpecApproved {
		t.Fatalf("唤醒失败后应读到批准: %d %v", resp.StatusCode, body)
	}
	select {
	case path := <-wake:
		if !strings.HasSuffix(path, "/"+instance+"/raiseEvent/"+wf.SpecWakeEvent) {
			t.Fatalf("唤醒路径 = %s", path)
		}
	default:
		t.Fatal("未尝试唤醒")
	}
}

func TestSpecDeliveryReconcilesItsOwnFailedInstance(t *testing.T) {
	ds := sidecarWithWorkflow(t, map[string]string{
		"fee_US-01_spec_1_1": `{"instanceID":"fee_US-01_spec_1_1","runtimeStatus":"FAILED","properties":{"dapr.workflow.failure.error_message":"spec worker stopped"}}`,
	})
	st := store.New(dapr.New(ds.URL), "fake")
	srv := httptest.NewServer(NewServer(st, dapr.New(ds.URL), NewSessions([]byte("test-key")), "dapr").Handler())
	t.Cleanup(srv.Close)
	h := &harness{srv: srv, st: st}
	registerUnit(t, st, "fee")
	seedItem(t, st, admittedItem())
	pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecRunning,
		Instance: "fee_US-01_spec_1_1", Spec: pilotSpec()})
	if _, err := st.Append(t.Context(), "fee", store.FactItemRunStarted, "DA", map[string]any{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}
	pilotRequest(t, h, http.MethodGet, pilotPath, nil, RoleDA, http.StatusOK)
	pilotRequest(t, h, http.MethodGet, pilotPath, nil, RoleDA, http.StatusOK)
	got := 0
	for _, fact := range mustLoad(t, st) {
		if fact.Type == store.FactItemRunFailed {
			got++
			if !strings.Contains(string(fact.Payload), "spec worker stopped") {
				t.Fatalf("对账读取了错误实例: %s", fact.Payload)
			}
		}
	}
	if got != 1 {
		t.Fatalf("失败事实应只落一次，得到 %d", got)
	}
	pilotAction(t, h, RoleDA, http.StatusOK, "reopen", 2, nil)
}

func TestSpecDeliveryBlocksUnrelatedStoryUntilPilotCommitTagged(t *testing.T) {
	for _, stage := range []string{domain.SpecDraft, domain.SpecReview, domain.SpecBlocked, domain.SpecVerified} {
		t.Run(stage, func(t *testing.T) {
			h := newPilot(t)
			second := admittedItem()
			second.ID = "US-02"
			seedItem(t, h.st, second)
			pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 2, Stage: stage, Commit: "1.0.1"})
			before := len(mustLoad(t, h.st))
			pilotRequest(t, h, http.MethodPost, "/api/items/US-02/run?pbc=fee", nil, RoleDA, http.StatusConflict)
			if len(mustLoad(t, h.st)) != before || h.fake.tookCall("/start") {
				t.Fatal("试点打 tag 前启动了其他交付")
			}
		})
	}
}

func TestSpecDeliveryTaggedPilotGuardsLegacyRegeneration(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		openTag      bool
		adoptCode    bool
		want         int
	}{
		{name: "拒绝重算规格代码", change: "backlog", openTag: true, want: http.StatusConflict},
		{name: "拒绝重算规格验收清单", change: "doc", openTag: true, adoptCode: true, want: http.StatusConflict},
		{name: "允许保留代码和验收清单的旧流程", change: "backlog", openTag: true, adoptCode: true, want: http.StatusAccepted},
		{name: "其他提交的tag不能解锁", change: "backlog", adoptCode: true, want: http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPilot(t)
			second := admittedItem()
			second.ID, second.Type = "US-02", tc.change
			seedItem(t, h.st, second)
			const baseline = "1.0.1"
			tree := domain.Tree{}
			for _, kind := range domain.Order {
				source := "规格生成"
				if kind == domain.Code && tc.adoptCode {
					source = domain.SourceManual
				}
				draft := domain.Version{T: kind, V: baseline, Source: source, St: domain.StDraft,
					DF: domain.DeriveRefs(kind, func(k domain.Artifact) string { return tree[k] })}
				if _, err := h.st.Append(t.Context(), "fee", store.FactArtifactDrafted, "i3-pipeline", draft); err != nil {
					t.Fatal(err)
				}
				tree[kind] = baseline
			}
			commit := store.CommitCreated{Commit: domain.Commit{No: baseline, Tree: tree},
				Spec: &store.SpecCommit{ItemID: "US-01", Round: 1, Revision: 3}}
			if _, err := h.st.Append(t.Context(), "fee", store.FactCommitCreated, "i3-pipeline", commit); err != nil {
				t.Fatal(err)
			}
			pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 5, Stage: domain.SpecVerified, Commit: baseline, Tree: tree, ApprovedRevision: 3})
			taggedCommit := "unrelated"
			if tc.openTag {
				taggedCommit = baseline
			}
			if _, err := h.st.Append(t.Context(), "fee", store.FactTagCreated, "SA", map[string]string{
				"tag": "v1.0.0", "commit": taggedCommit,
			}); err != nil {
				t.Fatal(err)
			}
			before := len(mustLoad(t, h.st))
			pilotRequest(t, h, http.MethodPost, "/api/items/US-02/run?pbc=fee", nil, RoleDA, tc.want)
			if tc.want == http.StatusConflict && (h.fake.tookCall("/start") || len(mustLoad(t, h.st)) != before) {
				t.Fatal("不兼容的旧流程执行了副作用")
			}
			if tc.want == http.StatusAccepted && !h.fake.tookCall("/i3-delivery/start") {
				t.Fatal("兼容交付没有进入原工作流")
			}
		})
	}
}

func TestSpecDeliveryPilotWinsBeforeOrdinaryClaim(t *testing.T) {
	h := newPilot(t)
	second := admittedItem()
	second.ID = "US-02"
	seedItem(t, h.st, second)

	scheduled := make(chan wf.Input, 1)
	resume := make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(resume) }) }
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			var in wf.Input
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			scheduled <- in
			<-resume
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	otherLog := store.New(dapr.New(sidecar.URL), "fake")
	other := httptest.NewServer(NewServer(otherLog, dapr.New(sidecar.URL), NewSessions([]byte("test-key")), "dapr").Handler())
	t.Cleanup(other.Close)
	t.Cleanup(unblock)

	response := make(chan int, 1)
	go func() {
		resp, _ := h.doOn(t, other, http.MethodPost, "/api/items/US-02/run?pbc=fee", nil, RoleDA)
		response <- resp.StatusCode
	}()
	var in wf.Input
	select {
	case in = <-scheduled:
		if in.OrdinaryStart == nil {
			t.Fatal("新普通交付缺少账本发起凭据")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("普通交付没有进入 Dapr start")
	}
	pilotAction(t, h, RoleBA, http.StatusOK, "save", 0, map[string]any{"spec": pilotSpec()})
	activities := &wf.Activities{D: wf.Deps{Log: h.st}}
	step := wf.StepInput{Input: in, OpID: in.OrdinaryStart.OpID + "/0"}
	result, err := activities.GenArtifacts(t.Context(), step)
	if err != nil || result.OK || result.Detail == "" {
		t.Fatalf("首个 Activity 应拒绝已被试点占用的单元，实际 %+v %v", result, err)
	}
	step.OpID += "/blocked"
	if _, err := activities.Blocked(t.Context(), wf.BlockInput{StepInput: step, Reason: result.Detail, By: "i3-pipeline"}); err != nil {
		t.Fatal(err)
	}
	unblock()
	if code := <-response; code != http.StatusConflict {
		t.Fatalf("普通交付在试点先占账本后返回 %d，需返回 409", code)
	}
	for _, f := range mustLoad(t, h.st) {
		switch f.Type {
		case store.FactItemAdmitted, store.FactItemRunStarted, store.FactArtifactDrafted, store.FactItemBlocked:
			t.Fatalf("试点赢得仲裁后普通交付仍写入了事实: %s", f.Type)
		}
	}
}

func TestSpecDeliveryOrdinaryActivityClaimWinsAndBFFReusesIt(t *testing.T) {
	h := newPilot(t)
	second := admittedItem()
	second.ID = "US-02"
	seedItem(t, h.st, second)
	claimed := make(chan error, 1)
	resume := make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(resume) }) }
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			var in wf.Input
			err := json.NewDecoder(r.Body).Decode(&in)
			if err == nil && in.OrdinaryStart == nil {
				err = fmt.Errorf("新普通交付缺少账本发起凭据")
			}
			if err == nil {
				activities := &wf.Activities{D: wf.Deps{Log: h.st}}
				step := wf.StepInput{Input: in, OpID: in.OrdinaryStart.OpID + "/0"}
				var result wf.StepResult
				result, err = activities.GenArtifacts(r.Context(), step)
				if err == nil && !result.OK {
					err = fmt.Errorf("首个 Activity 没有生成制品草稿: %s", result.Detail)
				}
			}
			claimed <- err
			<-resume
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	otherLog := store.New(dapr.New(sidecar.URL), "fake")
	other := httptest.NewServer(NewServer(otherLog, dapr.New(sidecar.URL), NewSessions([]byte("test-key")), "dapr").Handler())
	t.Cleanup(other.Close)
	t.Cleanup(unblock)

	response := make(chan int, 1)
	go func() {
		resp, _ := h.doOn(t, other, http.MethodPost, "/api/items/US-02/run?pbc=fee", nil, RoleDA)
		response <- resp.StatusCode
	}()
	select {
	case err := <-claimed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("普通交付没有进入首个 Activity")
	}
	pilotAction(t, h, RoleBA, http.StatusConflict, "save", 0, map[string]any{"spec": pilotSpec()})
	// 等 Dapr 响应期间流水线和其他写入可推进账本，使原启动凭据移出 AppendOp 的快速查重窗口。
	for range 65 {
		if _, err := h.st.Append(t.Context(), "fee", "test.observation", "test", struct{}{}); err != nil {
			t.Fatal(err)
		}
	}
	unblock()
	if code := <-response; code != http.StatusAccepted {
		t.Fatalf("普通交付赢得仲裁后返回 %d，需返回 202", code)
	}
	count := map[string]int{}
	for _, f := range mustLoad(t, h.st) {
		count[f.Type]++
	}
	if count[store.FactItemAdmitted] != 1 || count[store.FactItemRunStarted] != 1 ||
		count[store.FactSpecDelivery] != 0 || count[store.FactArtifactDrafted] == 0 {
		t.Fatalf("首个 Activity 与 BFF 未复用同一对启动事实: %v", count)
	}
}

func TestSpecDeliveryLegacyReviewRequiresFullDesignBeforeApproval(t *testing.T) {
	h := newPilot(t)
	pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Revision: 2, Stage: domain.SpecReview,
		Storage: domain.SpecFileStorage, Spec: pilotSpec(), Docs: domain.SpecDocuments{Plan: "早期方案"}})
	before := len(mustLoad(t, h.st))
	pilotAction(t, h, RoleDA, http.StatusConflict, "approve", 2, nil)
	if len(mustLoad(t, h.st)) != before {
		t.Fatal("未展示完整设计的方案不能记录批准")
	}
	out := pilotAction(t, h, RoleDA, http.StatusOK, "refresh-design", 2, nil)
	if out.Current.Stage != domain.SpecReview || out.Current.Revision != 3 || out.Current.Docs.Tasks == "" {
		t.Fatalf("重新准备设计后应停在完整的新待审版本：%+v", out.Current)
	}
	pilotAction(t, h, RoleDA, http.StatusConflict, "approve", 2, nil)
	pilotAction(t, h, RoleDA, http.StatusOK, "approve", 3, nil)
}
