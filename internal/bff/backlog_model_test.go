package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func backlogChat(t *testing.T, reply func(int) string) *agentexec.ChatModel {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["max_tokens"] != float64(16384) || body["temperature"] != float64(0) || body["top_p"] != float64(1) || body["seed"] == nil {
			t.Errorf("采样选项错误 %v", body)
		}
		content := reply(int(n.Add(1)))
		json.NewEncoder(w).Encode(map[string]any{"id": "req", "model": "fixture", "choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": content}}}, "usage": map[string]int{"total_tokens": 21}})
	}))
	t.Cleanup(srv.Close)
	m, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v3")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBacklogModelRetriesInvalidOutput(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = backlogChat(t, func(int) string { return `{"tests":[{"id":"AT","given":"设备","when":"挂接","storyIds":["US"]}]}` })
	r, err := h.bff.BacklogModel().GenerateChecks(t.Context(), "fee", "g", nil, domain.BacklogPlan{Stories: []domain.BacklogStory{{ID: "US"}}})
	if err == nil || r.Attempts != 3 || r.Tokens != 63 {
		t.Fatal(r, err)
	}
}

func TestBacklogModelGinSpaceConfirmationAndMaterialization(t *testing.T) {
	s, blobs, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", "设备管理员登记设备时，必须关联末端空间。")
	ad := &domain.ADContract{SchemaVersion: 2, UseCases: []domain.ADUseCase{{ID: "UC", Name: "设备挂接"}}, Aggregates: []domain.ADAggregate{{ID: "A"}, {ID: "B"}}, Tables: []domain.ADTable{{ID: "T1", Name: "asset_device", AggregateID: "A"}, {ID: "T2", Name: "space_node", AggregateID: "B"}}, APISpecs: []domain.ADAPISpec{{ID: "POST"}, {ID: "GET"}}, AcceptanceScenarios: []domain.ADAcceptanceScenario{{ID: "AT", UseCaseID: "UC", Given: "末端空间存在", When: "登记设备", Then: "保存设备空间关联"}}}
	backlogFact(t, s.Log, "fee", store.FactArtifactDrafted, domain.Version{T: domain.AD, V: "1.0.2", St: domain.StAccepted, MD: "# 设备设计", Structured: ad})
	html := "<html><body><h1>设备挂接</h1><button>选择空间</button></body></html>"
	digest, _, err := blobs.Put([]byte(html))
	if err != nil {
		t.Fatal(err)
	}
	meta := store.PrototypeImport{Digest: digest, FileName: "device.html", MediaType: "text/html", Size: int64(len(html)), ProjectID: "p1", DeliveryVersion: "1.0.2"}
	backlogFact(t, s.Log, "fee", store.FactArtifactDrafted, store.PrototypeDeliveryDraft{Version: domain.Version{T: domain.Proto, V: "1.0.2", St: "draft", PrototypeImportSeq: len(mustFacts(t, s, "fee")) + 1}, Original: &meta})
	pre := backlogPreflight(t, h, backlogInputsPath)
	got := backlogRequest(t, h, http.MethodPost, backlogInputsPath, RolePA, map[string]string{"token": pre.Token}, http.StatusCreated)
	var snap store.BacklogSnapshot
	if err := json.Unmarshal(got.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	s.StartBacklog = func(context.Context, string, wf.BacklogGenerationInput) error { return nil }
	backlogRequest(t, h, http.MethodPost, backlogGenerationPath, RolePA, map[string]any{"snapshotSeq": snap.Seq, "snapshotHash": snap.Hash, "mode": "auto"}, http.StatusAccepted)
	req := mustGenerations(t, s)[0].BacklogGenerationRequest
	src, err := s.BacklogGenerationSources(t.Context(), s.Log, req)
	if err != nil {
		t.Fatal(err)
	}
	var ref domain.BacklogSourceRef
	for _, v := range src {
		if v.Kind == "prd" {
			ref = domain.BacklogSourceRef{Kind: v.Kind, Version: v.Version, Digest: v.Digest, SourceSeq: v.SourceSeq, StartLine: 1, EndLine: 1}
		}
		if v.Kind == "proto" && !strings.Contains(v.ProtoSummary, "设备挂接") {
			t.Fatal(v.ProtoSummary)
		}
	}
	if domain.BacklogAD(src) == nil {
		t.Fatal("锁定 AD 缺失")
	}
	p := domain.BacklogPlan{Stories: []domain.BacklogStory{{ID: "US-01", Title: "设备挂接末端空间", Role: "设备管理员", Capability: "登记设备", Value: "定位设备", ADRefs: []string{"UC", "A", "B", "POST", "GET", "T1", "T2"}, DataScope: []string{"asset_device", "space_node"}, Sources: []domain.BacklogSourceRef{ref}}}, Tasks: []domain.BacklogTask{{ID: "T-01", Title: "实现空间挂接", Owner: "DA", StoryID: "US-01"}}}
	raw, _ := json.Marshal(p)
	s.WorkerModel = backlogChat(t, func(n int) string {
		switch n {
		case 1:
			return strings.Replace(string(raw), "asset_device", "fake_table", 1)
		case 2:
			return strings.Replace(string(raw), `"endLine":1`, `"endLine":99`, 1)
		case 3:
			return string(raw)
		default:
			return `{"tests":[{"id":"AT","title":"设备挂接","storyIds":["US-01"],"given":"末端空间存在","when":"登记设备","then":"保存设备空间关联"}]}`
		}
	})
	model := s.BacklogModel()
	plan, err := model.GeneratePlan(t.Context(), "fee", req.ID, src)
	if err != nil || plan.Attempts != 3 || plan.Tokens != 63 {
		t.Fatal(plan, err)
	}
	checks, err := model.GenerateChecks(t.Context(), "fee", req.ID, src, plan.Output)
	if err != nil {
		t.Fatal(err)
	}
	draft := domain.AssembleBacklogDraft(plan.Output, checks.Output)
	if _, err = s.Log.FinishBacklogGeneration(t.Context(), unitsLog, req, store.BacklogGenerationResult{Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	detail := backlogRequest(t, h, http.MethodGet, backlogGenerationPath+"/"+req.ID, RolePA, nil, http.StatusOK)
	var view struct {
		Draft backlogViewDraft `json:"draft"`
	}
	if err = json.Unmarshal(detail.Body.Bytes(), &view); err != nil || !view.Draft.Confirmable || !view.Draft.Check.Eligible {
		t.Fatal(err, detail.Body)
	}
	edited := signedRequest(t, s, http.MethodPost, editPath(req.ID), RolePA, map[string]any{"edit": map[string]any{"stories": map[string]any{"US-01": map[string]any{"priority": "P0"}}}})
	if edited.Code != http.StatusOK {
		t.Fatal(edited.Body)
	}
	confirmBacklog(t, s, h, req.ID)
	reply := materialize(t, h, req.ID, nil, http.StatusOK)
	if reply.Created != 1 || !reply.Items[0].AdmitPass || !slices.Equal(reply.Items[0].Data, p.Stories[0].DataScope) {
		t.Fatal(reply)
	}
}
