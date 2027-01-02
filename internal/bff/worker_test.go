package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestWorkerRunSendsRoleSpecificContract(t *testing.T) {
	tests := []struct {
		id, section string
		role        Role
	}{
		{"x-ba", "### 待确认", RoleBA},
		{"x-ui", "## 批注落实", RolePA},
		{"x-fe", "## 验收映射", RoleDA},
		{"x-qa", "## 还原对比", RoleDA},
		{"x-ops", "## 回滚条件", RoleDA},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			h := newHarness(t)
			a := goodAgent()
			a.ID = tt.id
			seedAgent(t, h.st, a, 0, 0)
			const task = "请按当前交付单元的材料处理待复核项。"
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Messages []struct{ Role, Content string } `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Messages) != 2 {
					t.Errorf("模型请求应包含系统指令和原始任务：%v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				system := in.Messages[0]
				if system.Role != "system" || !strings.HasPrefix(system.Content, "你是"+a.Name+"。") {
					t.Errorf("系统角色没有使用员工身份：%s", system.Content)
				}
				for _, section := range []string{"输入", "输出格式", "验收标准", tt.section, "交给发起人审核", "Spec Kit", "100% 原型像素级还原"} {
					if !strings.Contains(system.Content, section) {
						t.Errorf("系统提示词缺少 %q", section)
					}
				}
				if in.Messages[1].Role != "user" || in.Messages[1].Content != task {
					t.Error("原始任务应独立保留在用户消息中")
				}
				_, _ = w.Write([]byte(`{"id":"req-test","model":"resolved-model","choices":[{"finish_reason":"stop","message":{"content":"草稿"}}]}`))
			}))
			t.Cleanup(upstream.Close)
			prepareWorkerHarness(t, h, upstream.URL)
			resp, _ := h.do(t, http.MethodPost, "/api/agents/"+tt.id+"/work", map[string]any{"task": task}, tt.role)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("任务执行未成功，HTTP %d", resp.StatusCode)
			}
		})
	}
}

func TestWorkerRunCallsModelAndReportsActivity(t *testing.T) {
	h := newHarness(t)
	a := goodAgent()
	a.ID = "x-ba"
	seedAgent(t, h.st, a, 0, 0)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string                     `json:"model"`
			Messages []struct{ Content string } `json:"messages"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		if err != nil || r.URL.Path != "/api/plan/v3/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" || in.Model != "test-model" || len(in.Messages) != 2 || !strings.Contains(in.Messages[1].Content, "按日计费") {
			t.Errorf("模型请求没有使用正确协议或任务内容：%v", err)
		}
		_, state := h.do(t, http.MethodGet, "/api/agents/x-ba", nil, RoleBA)
		if worker, _ := state["worker"].(map[string]any); worker["running"] != true {
			t.Errorf("模型请求尚未返回，员工应在执行：%v", worker)
		}
		resp, _ := h.do(t, http.MethodPost, "/api/agents/x-ba/work", map[string]any{"task": "重复任务"}, RoleBA)
		if resp.StatusCode != http.StatusConflict {
			t.Errorf("同岗位并发任务应返回 409，实际 %d", resp.StatusCode)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"req-test","model":"resolved-model","choices":[{"finish_reason":"stop","message":{"content":"## 按日计费规则"}}],"usage":{"total_tokens":42}}`))
	}))
	t.Cleanup(upstream.Close)
	prepareWorkerHarness(t, h, upstream.URL+"/api/plan/v3")

	task := map[string]any{"task": "梳理按日计费规则"}
	resp, result := h.do(t, http.MethodPost, "/api/agents/x-ba/work", task, RoleSA)
	if resp.StatusCode != http.StatusOK || result["text"] != "## 按日计费规则" || result["model"] != "resolved-model" || result["requestId"] != "req-test" || result["tokens"] != float64(42) {
		t.Fatalf("应返回本次真实模型调用结果：HTTP %d %v", resp.StatusCode, result)
	}
	_, state := h.do(t, http.MethodGet, "/api/agents/x-ba", nil, RoleBA)
	if worker, _ := state["worker"].(map[string]any); worker["running"] != false {
		t.Fatalf("任务结束后应为空闲：%v", worker)
	}
}

func TestWorkerRunReportsProviderFailure(t *testing.T) {
	h := newHarness(t)
	a := goodAgent()
	a.ID = "x-ba"
	seedAgent(t, h.st, a, 0, 0)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "test-key", http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)
	prepareWorkerHarness(t, h, upstream.URL)
	resp, out := h.do(t, http.MethodPost, "/api/agents/x-ba/work", map[string]any{"task": "写业务规则"}, RoleBA)
	if resp.StatusCode != http.StatusBadGateway || out["text"] != nil || strings.Contains(out["error"].(string), "test-key") {
		t.Fatalf("调用失败应明确返回上游错误，且隐藏密钥：HTTP %d %v", resp.StatusCode, out)
	}
	_, state := h.do(t, http.MethodGet, "/api/agents/x-ba", nil, RoleBA)
	if worker, _ := state["worker"].(map[string]any); worker["running"] != false {
		t.Fatalf("请求失败后应释放岗位：%v", worker)
	}
}

func TestOpsReportUsesExactLedgerDigest(t *testing.T) {
	h := newHarness(t)
	a := goodAgent()
	a.ID = "x-ops"
	seedAgent(t, h.st, a, 0, 0)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", store.Unit{ID: "fee", Name: "收费缴费"}); err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("f015", 16)
	if _, err := h.st.Append(ctx, "fee", store.FactCommitCreated, "i3-pipeline", domain.Commit{No: "1.0.1", Digest: digest}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, modelText string
		status          int
	}{
		{"替换引用", "构建摘要：[[HEAD_DIGEST]]", http.StatusOK},
		{"拒绝有误的摘要", "构建摘要：sha256:抄写错误", http.StatusBadGateway},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Messages []struct{ Content string } `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Messages) != 2 || !strings.Contains(in.Messages[1].Content, digest) {
					t.Errorf("模型应收到原始账本摘要：%v", err)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "test-ops", "model": "resolved-model", "choices": []map[string]any{{
						"finish_reason": "stop", "message": map[string]string{"content": tt.modelText},
					}},
				})
			}))
			defer upstream.Close()
			prepareWorkerHarness(t, h, upstream.URL)
			resp, out := h.do(t, http.MethodPost, "/api/agents/x-ops/work", map[string]any{"task": "检查制品摘要", "unit": "fee"}, RoleDA)
			if resp.StatusCode != tt.status {
				t.Fatalf("应返回 HTTP %d，实际 %d：%v", tt.status, resp.StatusCode, out)
			}
			if tt.status == http.StatusOK && out["text"] != "构建摘要："+digest {
				t.Fatalf("报告应保留完整账本摘要：%v", out)
			}
		})
	}
}

func prepareWorkerHarness(t *testing.T, h *harness, url string) {
	t.Helper()
	model, err := agentexec.NewChatModel(url, "test-key", "test-model")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
}

func TestWorkerEvidenceReportsAccurateADStack(t *testing.T) {
	tests := []struct {
		unitID string
		adMD   string
		want   string
	}{
		{"u-go", "# AD\n采用 Go 1.24 单模块服务与 Dapr State Store。", "Go / 通用服务"},
		{"u-ts", "# AD\n采用 Node.js 24 + TypeScript 服务。", "TypeScript / Node.js 24"},
		{"u-java", "# AD\n前端 Vue 3，后端 Java 21 + Spring Boot 3.3。", "Java 21 + Spring Boot 3 (V5) + Vue 3"},
		{"u-default", "# AD\n订单与台账核心服务，未指定开发语言。", "Java 21 + Spring Boot 3 (V5) + Vue 3"},
	}
	for _, tt := range tests {
		t.Run(tt.unitID, func(t *testing.T) {
			h := newHarness(t)
			ctx := t.Context()
			if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", store.Unit{
				ID: tt.unitID, Name: tt.unitID, Kind: "pbc",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.st.Append(ctx, tt.unitID, store.FactArtifactDrafted, "SA", domain.Version{
				T: domain.AD, V: "1.0.0", Source: domain.SourceManual, St: domain.StDraft, MD: tt.adMD,
			}); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/agents/x-fe/work", nil)
			ev, err := h.bff.workerEvidence(req, "x-fe", tt.unitID)
			if err != nil {
				t.Fatalf("workerEvidence failed: %v", err)
			}
			adStack, _ := ev["adStack"].(map[string]string)
			if adStack["stack"] != tt.want {
				t.Fatalf("adStack.stack = %q, want %q", adStack["stack"], tt.want)
			}
		})
	}
}

func TestWorkerRunCleanEnvFallbackAndUnknown404(t *testing.T) {
	h := newHarness(t)
	var seenSystem string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Messages) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		seenSystem = in.Messages[0].Content
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"req-clean","model":"resolved-model","choices":[{"finish_reason":"stop","message":{"content":"洁净环境回执"}}],"usage":{"total_tokens":18}}`))
	}))
	t.Cleanup(upstream.Close)
	prepareWorkerHarness(t, h, upstream.URL)

	// 1. 洁净环境（未种入任何 agent）下，内置 6 名平台员工可直接派发任务并使用缺省中文岗位名。
	resp, out := h.do(t, http.MethodPost, "/api/agents/x-ba/work", map[string]any{"task": "梳理洁净环境需求"}, RoleBA)
	if resp.StatusCode != http.StatusOK || out["text"] != "洁净环境回执" {
		t.Fatalf("洁净环境下派发 x-ba 任务应成功，HTTP %d: %v", resp.StatusCode, out)
	}
	if !strings.HasPrefix(seenSystem, "你是X-业务分析工程师。") {
		t.Fatalf("洁净环境回退系统提示词应带默认岗位名，实际 %q", seenSystem)
	}

	// 2. 非内置未知员工 ID 仍返回 404。
	respUnknown, _ := h.do(t, http.MethodPost, "/api/agents/unknown-worker/work", map[string]any{"task": "测试未知员工"}, RoleDA)
	if respUnknown.StatusCode != http.StatusNotFound {
		t.Fatalf("未知员工 ID 应返回 404，实际 %d", respUnknown.StatusCode)
	}
}
