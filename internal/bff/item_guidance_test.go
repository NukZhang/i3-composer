package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestItemGuidanceAssistAndDecisionsFlow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "pbc-gz", "name": "智慧监管平台", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建测试单元失败：%d %v", resp.StatusCode, out)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactBRDSaved, "BA", map[string]any{
		"proj": "p1", "v": "0.3", "text": "投资六表元数据建模",
	}); err != nil {
		t.Fatalf("写 BRD 失败：%v", err)
	}

	md := strings.Join([]string{
		"# 智慧监管平台 · Backlog",
		"## US-01 投资六表元数据建模与达梦 DM8 数据库迁移 [8pt] @x-fe",
		"- 验收口径：当系统初始化达梦 DM8 或 H2 时，则应幂等创建 FG-01/02/03 表并保持字段一致。",
		"- [ ] T-011 迁移脚本 [2pt] @x-fe",
	}, "\n")
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-gz", map[string]any{
		"file": "backlog.md", "text": md, "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("导入 backlog.md 失败：%d %v", resp.StatusCode, out)
	}

	resp, raw := h.do(t, http.MethodGet, "/api/items/US-01?pbc=pbc-gz", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET item 失败：%d %v", resp.StatusCode, raw)
	}
	b, _ := json.Marshal(raw)
	var detail struct {
		Guidance domain.ItemGuidance `json:"guidance"`
		Notes    []store.ItemNote    `json:"notes"`
	}
	if err := json.Unmarshal(b, &detail); err != nil {
		t.Fatalf("解析 item 详情失败：%v", err)
	}
	if detail.Guidance.PendingDecision == nil || detail.Guidance.PendingDecision.Kind != "admit" {
		t.Fatalf("应返回 admit 待办，实际为 %+v", detail.Guidance.PendingDecision)
	}
	if !slices.Contains(detail.Guidance.Suggestions.Data, "fg_01") {
		t.Fatalf("应识别候选表 fg_01，实际为 %v", detail.Guidance.Suggestions.Data)
	}

	decRespHTTP, decRaw := h.do(t, http.MethodGet, "/api/item-decisions", nil, RoleBA)
	if decRespHTTP.StatusCode != http.StatusOK {
		t.Fatalf("GET item-decisions 失败：%d %v", decRespHTTP.StatusCode, decRaw)
	}
	db, _ := json.Marshal(decRaw)
	var decResp struct {
		Items []itemDecisionTodo `json:"items"`
	}
	if err := json.Unmarshal(db, &decResp); err != nil {
		t.Fatalf("解析 item-decisions 失败：%v", err)
	}
	var found bool
	for _, row := range decResp.Items {
		if row.PBC == "pbc-gz" && row.ItemID == "US-01" && row.Decision.Kind == "admit" && row.CanQuickRun {
			found = true
		}
	}
	if !found {
		t.Fatalf("未在 /api/item-decisions 中找到 US-01 可一键发起的 admit 待办：%+v", decResp.Items)
	}

	noteHTTP, noteRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-gz", map[string]any{
		"action": "note",
		"mode":   "steer",
		"text":   "补充表与验收人：\n数据范围：dm8.fg_01_invest, dm8.fg_02_partner\n验收人：BA 业务",
	}, RoleBA)
	if noteHTTP.StatusCode != http.StatusOK {
		t.Fatalf("assist note 失败：%d %v", noteHTTP.StatusCode, noteRaw)
	}
	nb, _ := json.Marshal(noteRaw)
	var noteResp struct {
		InputsUpdated bool             `json:"inputsUpdated"`
		Notes         []store.ItemNote `json:"notes"`
	}
	if err := json.Unmarshal(nb, &noteResp); err != nil {
		t.Fatalf("解析 assist note 失败：%v", err)
	}
	if !noteResp.InputsUpdated || len(noteResp.Notes) < 2 {
		t.Fatalf("assist note 应落用户与系统两条消息并更新准入输入：%+v", noteResp)
	}

	runHTTP, runRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-gz", map[string]any{
		"action":   "admit_and_run",
		"complyBy": "SA 系统",
		"text":     "合规由 SA 系统负责，请立即发起",
	}, RoleBA)
	if runHTTP.StatusCode != http.StatusAccepted {
		t.Fatalf("assist admit_and_run 期望 202，实际 %d body=%v", runHTTP.StatusCode, runRaw)
	}
	if runRaw["instance"] == nil || runRaw["instance"] == "" {
		t.Fatalf("admit_and_run 应返回真实 workflow 实例号：%v", runRaw)
	}

	facts, err := h.st.Load(ctx, "pbc-gz")
	if err != nil {
		t.Fatalf("加载账本失败：%v", err)
	}
	replayed, err := store.Project("pbc-gz", facts)
	if err != nil {
		t.Fatalf("重放账本失败：%v", err)
	}
	it := replayed.Items["US-01"]
	if it == nil || it.ComplyBy != "SA 系统" || len(it.Notes) < 4 {
		t.Fatalf("重放后 US-01 状态或协作消息不完整：%+v", it)
	}
}

func TestItemAssistAISpecKitLoop(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// 本地回环模拟方舟 OpenAI 兼容接口
	calls := 0
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var text string
		switch calls {
		case 1:
			text = "## 1. 业务目标与范围\n支持 Vue 3 + Java Spring Boot 表单填报。\n\n## 4. 待澄清问题\n1. 动态合伙人持股比例之和是否允许小于 100%？（推荐：允许并给提示）\n2. FG-07 高亮阈值是否需支持租户配置？（推荐：首版固定阈值）"
		case 2:
			text = "## 1. 澄清决议采纳\n按允许小于 100% 与固定阈值设计。\n\n## 2. 技术实现方案（遵循 AD 架构）\n前端 Vue 3，后端 Java Spring Boot。"
		default:
			text = "已收到你的追问，后端基于 Java Spring Boot 实现。"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-mock-001",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": text},
			}},
			"usage": map[string]any{"total_tokens": 321},
		})
	}))
	t.Cleanup(mockLLM.Close)

	model, err := agentexec.NewChatModel(mockLLM.URL, "test-secret-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatalf("创建模拟模型失败：%v", err)
	}
	h.bff.WorkerModel = model

	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "pbc-ai", "name": "智慧监管平台", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建单元失败：%d %v", resp.StatusCode, out)
	}
	if _, err := h.st.Append(ctx, "pbc-ai", store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.1", MD: "前端使用 Vue 3，后端使用 Java Spring Boot 与达梦 DM8。", Source: domain.SourceManual,
	}); err != nil {
		t.Fatalf("写 AD 失败：%v", err)
	}
	md := "## US-02 填报端分组卡片表单 [8pt] @x-ui\n- 验收口径：当提交表单时，则校验合伙人比例。\n- 数据范围：dm8.fg_02_partner\n- 验收人：BA 业务\n- 合规背责人：SA 系统\n"
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-ai", map[string]any{
		"file": "backlog.md", "text": md, "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("导入失败：%d %v", resp.StatusCode, out)
	}

	// 1. AI Specify
	specHTTP, specRaw := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-ai", map[string]any{
		"action": "ai_specify",
	}, RoleBA)
	if specHTTP.StatusCode != http.StatusOK {
		t.Fatalf("ai_specify 失败：%d %v", specHTTP.StatusCode, specRaw)
	}
	sb, _ := json.Marshal(specRaw)
	var specResp struct {
		Model    string              `json:"model"`
		Tokens   int                 `json:"tokens"`
		Guidance domain.ItemGuidance `json:"guidance"`
	}
	_ = json.Unmarshal(sb, &specResp)
	if specResp.Model != "deepseek-v4.1-flash" || specResp.Tokens != 321 {
		t.Fatalf("应记录真实模型与 token：%v", specResp)
	}
	if specResp.Guidance.PendingDecision == nil || specResp.Guidance.PendingDecision.Kind != "ai_clarify" {
		t.Fatalf("ai_specify 后应挂出 ai_clarify 待办，实际 %+v", specResp.Guidance.PendingDecision)
	}
	if specResp.Guidance.StackNotice == nil || !specResp.Guidance.StackNotice.Mismatch {
		t.Fatalf("应识别 AD 中的 Vue 3 + Java Spring Boot 执行器边界：%+v", specResp.Guidance.StackNotice)
	}

	// 2. Clarify Answer + AutoPlan
	ansHTTP, ansRaw := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-ai", map[string]any{
		"action":   "clarify_answer",
		"text":     "1. 允许小于 100%；2. 首版固定阈值。",
		"autoPlan": true,
	}, RoleBA)
	if ansHTTP.StatusCode != http.StatusOK {
		t.Fatalf("clarify_answer 失败：%d %v", ansHTTP.StatusCode, ansRaw)
	}
	ab, _ := json.Marshal(ansRaw)
	var ansResp struct {
		PlanGenerated bool                `json:"planGenerated"`
		Guidance      domain.ItemGuidance `json:"guidance"`
	}
	_ = json.Unmarshal(ab, &ansResp)
	if !ansResp.PlanGenerated || ansResp.Guidance.Pipeline[1].Status != "done" || ansResp.Guidance.Pipeline[2].Status != "done" {
		t.Fatalf("澄清后自动生成方案应推进 Clarify（第 2 步）与 Plan（第 3 步）：%+v", ansResp)
	}

	// 3. Natural language AI chat
	chatHTTP, chatRaw := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-ai", map[string]any{
		"action": "note",
		"text":   "后端是不是用 Java Spring Boot？",
	}, RoleBA)
	if chatHTTP.StatusCode != http.StatusOK {
		t.Fatalf("AI 对话失败：%d %v", chatHTTP.StatusCode, chatRaw)
	}
	// 4. AI Code Review (ai_review)
	reviewHTTP, reviewRaw := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-ai", map[string]any{
		"action": "ai_review",
	}, RoleBA)
	if reviewHTTP.StatusCode != http.StatusOK || reviewRaw["reviewGenerated"] != true {
		t.Fatalf("AI 代码评审失败：%d %v", reviewHTTP.StatusCode, reviewRaw)
	}
	if calls != 4 {
		t.Fatalf("应真实调用模型 4 次（specify + plan + chat + review），实际 %d 次", calls)
	}
}

func TestSummarizePrototypeHTML(t *testing.T) {
	raw := []byte(`<!doctype html><html><head><title>智慧国资监管平台 · 原型</title><style>:root{--color-primary:#2481F2;--bg:#F5F6F7;}</style></head><body><button data-act="inv-save" data-route="/ent/invest?tab=fill">FG-01</button></body></html>`)
	got := summarizePrototypeHTML(raw)
	for _, want := range []string{"智慧国资监管平台", "--color-primary:#2481F2", "FG-01", "/ent/invest?tab=fill", "inv-save"} {
		if !strings.Contains(got, want) {
			t.Fatalf("原型摘要缺少 %q，实际：\n%s", want, got)
		}
	}
}

func TestCodeReviewContextIncludesADThreeTierAndMigrationFiles(t *testing.T) {
	h := newHarness(t)
	it := &store.Item{ID: "US-05", PBC: "pbc-gz", Title: "投资全生命周期流转", Kind: "Story"}
	ledger := &itemStatusLedger{
		view: &store.View{
			Items: map[string]*store.Item{"US-05": it},
			Versions: map[domain.Artifact][]domain.Version{
				domain.Code: {{
					T:      domain.Code,
					V:      "1.0.3",
					Source: domain.SourceManual,
					Files: map[string]string{
						"backend/src/main/resources/application.yml":                                 "spring:\n  datasource:\n    url: jdbc:h2:file:/tmp/db",
						"backend/src/main/resources/db/migration/common/V001__init_schema.sql":       "CREATE TABLE IF NOT EXISTS inv_record (id VARCHAR(64) PRIMARY KEY);",
						"backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java": "public class SchemaMigrationRunner {}",
						"backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java":      "public class InvestRepository {}",
						"backend/src/main/java/com/gzw/supervision/invest/InvestService.java":         "public class InvestService {}",
						"backend/src/main/java/com/gzw/supervision/invest/InvestController.java":      "public class InvestController {}",
						"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateRepository.java": "public class RuntimeStateRepository {}",
					},
				}},
			},
		},
	}

	ctxText := h.bff.buildItemCodeReviewContext(ledger, it)
	for _, want := range []string{
		"backend/src/main/resources/db/migration/common/V001__init_schema.sql",
		"backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestService.java",
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateRepository.java",
	} {
		if !strings.Contains(ctxText, "--- 代码摘录："+want+" ---") {
			t.Fatalf("代码评审上下文应优先摘录 %s，实际输出：\n%s", want, ctxText)
		}
	}
	for _, rule := range []string{"Controller → Service → Repository", "V001__init_schema.sql", "TransactionTemplate", "opt_version", "/tmp/*.json"} {
		if !strings.Contains(aiReviewInstructionFor(unitStackJavaVue), rule) {
			t.Fatalf("Java+Vue aiReviewInstructionFor 应包含评审核查要点 %s", rule)
		}
	}
}

func TestDetectUnitStack(t *testing.T) {
	nodePlan := domain.NodeExecutionPlan()
	tests := []struct {
		name     string
		ad       string
		files    map[string]string
		execPlan *domain.ExecutionPlan
		want     string
	}{
		{
			name:  "Go单模块含go.mod且AD无Java",
			ad:    "# AD\n后端采用 Go 1.24 单模块 + Dapr State Store + 本地文件回退，前端原生 HTML/JS。",
			files: map[string]string{"go.mod": "module pbc02-project-review\n\ngo 1.24\n", "main.go": "package main"},
			want:  unitStackGo,
		},
		{
			name:  "AD声明SpringBoot但代码仍为Go脚手架仍判java_vue",
			ad:    "# AD\n前端 Vue 3，后端 Java 21 + Spring Boot 3.3 + 达梦 DM8。",
			files: map[string]string{"go.mod": "module demo\n", "main.go": "package main"},
			want:  unitStackJavaVue,
		},
		{
			name:  "代码含backend/pom.xml判java_vue",
			ad:    "",
			files: map[string]string{"backend/pom.xml": "<project/>"},
			want:  unitStackJavaVue,
		},
		{
			name:  "代码含根目录pom.xml判java_vue",
			ad:    "",
			files: map[string]string{"pom.xml": "<project/>"},
			want:  unitStackJavaVue,
		},
		{
			name:     "带NodeExecutionPlan判typescript",
			ad:       "",
			files:    map[string]string{"package.json": `{"type":"module"}`},
			execPlan: &nodePlan,
			want:     unitStackTypeScript,
		},
		{
			name:  "代码含tsconfig.json判typescript",
			ad:    "",
			files: map[string]string{"tsconfig.json": `{}`, "src/main.ts": "console.log(1)"},
			want:  unitStackTypeScript,
		},
		{
			name: "无代码时按AD关键词判typescript",
			ad:   "本单元采用 Node.js 24 + TypeScript 实现轻量 REST API。",
			want: unitStackTypeScript,
		},
		{
			name: "无代码且无显式AD声明默认企业标准Java V5",
			ad:   "# AD\n单模块 HTTP 服务，持久化走 Dapr State Store。",
			want: unitStackJavaVue,
		},
		{
			name: "中文Go HTTP服务显式判go",
			ad:   "# 单元 AD\nGo HTTP 服务 + SQLite 持久化。",
			want: unitStackGo,
		},
		{
			name: "前端Vue3后端Go不误判Java",
			ad:   "# AD\n前端 Vue 3 + TypeScript，后端 Go。",
			want: unitStackGo,
		},
		{
			name:  "存量业务go.mod且AD未写语言保持go",
			ad:    "# AD\n常规订单台账服务。",
			files: map[string]string{"go.mod": "module demo\n", "main.go": "package main\nfunc main(){ http.HandleFunc(\"/x\", nil) }\n"},
			want:  unitStackGo,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := detectUnitStack(tt.ad, tt.files, tt.execPlan); got != tt.want {
				t.Fatalf("detectUnitStack() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMultiStackAIPlanAndReviewInstructions(t *testing.T) {
	forbiddenForNonJava := []string{
		"Spring Boot",
		"Controller → Service → Repository",
		"spring.datasource",
		"V001__init_schema.sql",
		"TransactionTemplate",
		"opt_version",
		"DM8",
		"JdbcTemplate",
		"MockMvc",
		"SupervisionApplication",
	}
	for _, stack := range []string{unitStackGo, unitStackTypeScript} {
		planInst := aiPlanInstructionFor(stack)
		reviewInst := aiReviewInstructionFor(stack)
		for _, bad := range forbiddenForNonJava {
			if strings.Contains(planInst, bad) {
				t.Fatalf("%s 的 aiPlanInstructionFor 不得包含 Java/Spring 硬编码 %q", stack, bad)
			}
			if strings.Contains(reviewInst, bad) {
				t.Fatalf("%s 的 aiReviewInstructionFor 不得包含 Java/Spring 硬编码 %q", stack, bad)
			}
		}
		if !strings.Contains(reviewInst, "自动代码评审专家") {
			t.Fatalf("%s 的 aiReviewInstructionFor 应保留评审专家角色标识", stack)
		}
	}
	for _, want := range []string{"go.mod", "internal/*", "go test"} {
		if !strings.Contains(aiReviewInstructionFor(unitStackGo), want) {
			t.Fatalf("Go aiReviewInstructionFor 缺少 %q", want)
		}
	}
	for _, want := range []string{"tsconfig.json", "src/*", "node --test"} {
		if !strings.Contains(aiReviewInstructionFor(unitStackTypeScript), want) {
			t.Fatalf("TypeScript aiReviewInstructionFor 缺少 %q", want)
		}
	}

	// 端到端核对：对 Go 单模块单元调用 ai_plan / ai_review 与 SpecKitRunner 时，实际发给模型的 system prompt 为 Go 规范。
	var captured []string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if m.Role == "system" {
				captured = append(captured, m.Content)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-go-stack", "model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）。"},
			}},
			"usage": map[string]any{"total_tokens": 90},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-go", "name": "项目评审系统",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc02-project-review", Name: "项目评审服务", Kind: "pbc", Proj: "p-go",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc02-project-review", store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.0", Source: domain.SourceManual, St: domain.StDraft,
		MD: "# AD\n本单元为 Go 1.24 单模块 HTTP 服务，持久化使用 Dapr State Store 与本地目录回退。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc02-project-review", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", Source: domain.SourceManual, St: domain.StDraft,
		Files: map[string]string{
			"go.mod":                    "module pbc02-project-review\n\ngo 1.24\n",
			"main.go":                   "package main\nfunc main() {}\n",
			"internal/server/server.go": "package server\nfunc HandleReviewFilter() {}\n",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc02-project-review", store.FactItemCreated, "BA", store.Item{
		ID: "US-07", Kind: "Story", Title: "评审列表支持三态筛选", PBC: "pbc02-project-review",
		Accept: []string{"按 pending/approved/rejected 三态筛选项目评审记录"},
	}); err != nil {
		t.Fatal(err)
	}

	runner := h.bff.SpecKitRunner()
	if _, err := runner.GeneratePlan(t.Context(), "pbc02-project-review", "US-07", nil); err != nil {
		t.Fatalf("SpecKitRunner.GeneratePlan failed: %v", err)
	}
	if _, err := runner.GenerateReview(t.Context(), "pbc02-project-review", "US-07", nil); err != nil {
		t.Fatalf("SpecKitRunner.GenerateReview failed: %v", err)
	}
	if len(captured) != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", len(captured))
	}
	for i, sys := range captured {
		for _, bad := range forbiddenForNonJava {
			if strings.Contains(sys, bad) {
				t.Fatalf("第 %d 次模型调用的 system prompt 不应出现 %q", i+1, bad)
			}
		}
	}
}

func TestCodeReviewContextIncludesLongGoBusinessFiles(t *testing.T) {
	h := newHarness(t)
	it := &store.Item{
		ID:     "US-07",
		PBC:    "pbc02-project-review",
		Title:  "评审看板支持三态筛选",
		Kind:   "Story",
		Accept: []string{"支持按待审/通过/驳回三态参数 reviewStatus 筛选列表"},
	}
	// 构造超过 4000 runes 的 server.go 与 store.go，把 US-07 三态筛选逻辑放在文件后半段，
	// 回归验证不会再像旧实现那样被 500 runes 兜底截断。
	padBlock := strings.Repeat("// filler helper comment for routing and middleware setup\nfunc noopHelper() {}\n", 55)
	serverGo := "package server\n\nimport \"net/http\"\n\n" + padBlock +
		"\n// US-07 三态筛选处理器\nfunc (s *Server) handleListProjectReviews(w http.ResponseWriter, r *http.Request) {\n\tstatus := r.URL.Query().Get(\"reviewStatus\")\n\t// pending | approved | rejected\n\t_ = s.store.ListByReviewStatus(status)\n}\n"
	storeGo := "package store\n\n" + padBlock +
		"\n// ListByReviewStatus 支持三态筛选查询\nfunc (st *Store) ListByReviewStatus(reviewStatus string) []string {\n\tif reviewStatus == \"all\" || reviewStatus == \"\" {\n\t\treturn nil\n\t}\n\treturn []string{reviewStatus}\n}\n"

	ledger := &itemStatusLedger{
		view: &store.View{
			Items: map[string]*store.Item{"US-07": it},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{
					T: domain.AD, V: "1.0.0", MD: "# AD\nGo 1.24 单模块服务，Dapr State Store + 本地文件回退。",
				}},
				domain.Code: {{
					T: domain.Code, V: "1.0.5", Source: domain.SourceManual,
					Files: map[string]string{
						"go.mod":                    "module pbc02-project-review\n\ngo 1.24\n",
						"go.sum":                    strings.Repeat("example.com/pkg v1.0.0 h1:abc=\n", 120),
						"main.go":                   "package main\nfunc main() { /* listen= */ }\n",
						"internal/server/server.go": serverGo,
						"internal/store/store.go":   storeGo,
						"web/app.js":                "export function bindReviewStatusFilter() { return 'reviewStatus'; }\n",
						"main_test.go":              "package main\nimport \"testing\"\nfunc TestReviewStatusThreeState(t *testing.T) {}\n",
					},
				}},
			},
		},
	}

	ctxText := h.bff.buildItemCodeReviewContext(ledger, it)
	for _, want := range []string{
		"识别工程技术栈：go",
		"--- 代码摘录：go.mod ---",
		"--- 代码摘录：main.go ---",
		"--- 代码摘录：internal/server/server.go ---",
		"--- 代码摘录：internal/store/store.go ---",
		"--- 代码摘录：web/app.js ---",
		"handleListProjectReviews",
		"ListByReviewStatus",
		"bindReviewStatusFilter",
	} {
		if !strings.Contains(ctxText, want) {
			t.Fatalf("Go 代码评审上下文缺少 %q，实际输出：\n%s", want, ctxText)
		}
	}
	if strings.Contains(ctxText, "--- 代码摘录：go.sum ---") {
		t.Fatalf("代码评审上下文应跳过锁文件 go.sum，避免挤占源码预算")
	}
}

func TestItemAssistTriggersAsyncDefaultGitLabSpecSync(t *testing.T) {
	var (
		mu             sync.Mutex
		createdRepo    bool
		filesByRepo    = map[string]map[string]string{}
		commitMessages []string
	)
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("PRIVATE-TOKEN") != "gl-spec-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/groups/i3-products":
			_, _ = w.Write([]byte(`{"id":7,"full_path":"i3-products"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fpbc-sync":
			if !createdRepo {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":202,"name":"监管服务 - pbc-sync","path":"pbc-sync","path_with_namespace":"i3-products/pbc-sync","web_url":"http://gitlab.local/i3-products/pbc-sync","default_branch":"main"}`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects":
			createdRepo = true
			filesByRepo["i3-products/pbc-sync"] = map[string]string{"README.md": "init"}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":202,"name":"监管服务 - pbc-sync","path":"pbc-sync","path_with_namespace":"i3-products/pbc-sync","web_url":"http://gitlab.local/i3-products/pbc-sync","default_branch":"main"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fpbc-sync/repository/tree":
			entries := make([]map[string]string, 0)
			for p := range filesByRepo["i3-products/pbc-sync"] {
				entries = append(entries, map[string]string{"path": p, "type": "blob"})
			}
			_ = json.NewEncoder(w).Encode(entries)
		case r.Method == http.MethodPost && esc == "/api/v4/projects/i3-products%2Fpbc-sync/repository/commits":
			var body struct {
				CommitMessage string `json:"commit_message"`
				Actions       []struct {
					Action  string `json:"action"`
					Path    string `json:"file_path"`
					Content string `json:"content"`
				} `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			repoFiles := filesByRepo["i3-products/pbc-sync"]
			if repoFiles == nil {
				repoFiles = map[string]string{}
				filesByRepo["i3-products/pbc-sync"] = repoFiles
			}
			for _, a := range body.Actions {
				repoFiles[a.Path] = a.Content
			}
			commitMessages = append(commitMessages, body.CommitMessage)
			_, _ = w.Write([]byte(`{"id":"sha-spec-sync"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	llmCalls := 0
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalls++
		var text string
		switch llmCalls {
		case 1:
			text = "## 1. 业务目标\n支持投资六表填报。\n\n## 4. 待澄清问题\n1. 是否允许合伙人持股比例小于 100%？"
		case 2:
			text = "## 1. 澄清决议采纳\n按允许小于 100% 实现三层 JDBC 落库。"
		default:
			text = "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-sync-001",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": text},
			}},
			"usage": map[string]any{"total_tokens": 256},
		})
	}))
	defer mockLLM.Close()

	origClient := scmHTTPClient
	scmHTTPClient = gl.Client()
	t.Cleanup(func() { scmHTTPClient = origClient })

	type syncEvent struct {
		pbc, itemID, action string
		synced              bool
		err                 error
	}
	doneCh := make(chan syncEvent, 8)
	origHook := onDefaultGitLabSpecSyncDone
	onDefaultGitLabSpecSyncDone = func(pbc, itemID, action string, synced bool, err error) {
		doneCh <- syncEvent{pbc: pbc, itemID: itemID, action: action, synced: synced, err: err}
	}
	t.Cleanup(func() { onDefaultGitLabSpecSyncDone = origHook })

	waitSync := func(wantAction string) {
		t.Helper()
		select {
		case ev := <-doneCh:
			if ev.action != wantAction || !ev.synced || ev.err != nil {
				t.Fatalf("unexpected async spec sync event for %s: %+v", wantAction, ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for async spec sync (%s)", wantAction)
		}
	}

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-secret-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{
		BaseURL:    gl.URL,
		Group:      "i3-products",
		Token:      "gl-spec-token",
		Branch:     "main",
		Visibility: "private",
	})

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-sync", "name": "自动同步项目",
	}); err != nil {
		t.Fatal(err)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "pbc-sync", "name": "监管服务", "kind": "pbc", "proj": "p-sync",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("createUnit failed: %d %+v", resp.StatusCode, out)
	}
	md := "## US-02 填报端分组卡片表单 [8pt] @BA\n- 验收口径：提交表单时校验合伙人比例。\n"
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-sync", map[string]any{
		"file": "backlog.md", "text": md, "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("import backlog failed: %d %+v", resp.StatusCode, out)
	}

	// 1) ai_specify -> 自动异步推送 spec.md / clarify.md / audit.md
	if resp, out := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-sync", map[string]any{
		"action": "ai_specify",
	}, RoleBA); resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_specify failed: %d %+v", resp.StatusCode, out)
	}
	waitSync("ai_specify")

	// 2) clarify_answer -> 自动异步推送更新后的 clarify.md / audit.md
	if resp, out := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-sync", map[string]any{
		"action": "clarify_answer",
		"text":   "允许小于 100% 并给提示。",
	}, RoleBA); resp.StatusCode != http.StatusOK {
		t.Fatalf("clarify_answer failed: %d %+v", resp.StatusCode, out)
	}
	waitSync("clarify_answer")

	// 3) ai_plan -> 自动异步推送 plan.md
	if resp, out := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-sync", map[string]any{
		"action": "ai_plan",
	}, RoleBA); resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_plan failed: %d %+v", resp.StatusCode, out)
	}
	waitSync("ai_plan")

	// 4) ai_review -> 自动异步推送 review.md
	if resp, out := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-sync", map[string]any{
		"action": "ai_review",
	}, RoleBA); resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_review failed: %d %+v", resp.StatusCode, out)
	}
	waitSync("ai_review")

	mu.Lock()
	gotFiles := filesByRepo["i3-products/pbc-sync"]
	gotMsgs := slices.Clone(commitMessages)
	mu.Unlock()

	for _, want := range []string{
		"README.md",
		"specs/US-02/spec.md",
		"specs/US-02/clarify.md",
		"specs/US-02/plan.md",
		"specs/US-02/review.md",
		"specs/US-02/audit.md",
	} {
		if gotFiles[want] == "" {
			t.Fatalf("expected %q synced to default GitLab, got keys=%v", want, gotFiles)
		}
	}
	for _, wantMsg := range []string{
		"同步工作项 US-02 Spec 过程文档（ai_specify）",
		"同步工作项 US-02 Spec 过程文档（clarify_answer）",
		"同步工作项 US-02 Spec 过程文档（ai_plan）",
		"同步工作项 US-02 Spec 过程文档（ai_review）",
	} {
		if !slices.Contains(gotMsgs, wantMsg) {
			t.Fatalf("missing expected commit message %q in %v", wantMsg, gotMsgs)
		}
	}
}

func TestItemAssistSpecSyncNonBlockingOnFailureAndSkipsExternalRepo(t *testing.T) {
	var (
		mu       sync.Mutex
		glHits   int
		failMode = true
	)
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		glHits++
		shouldFail := failMode
		mu.Unlock()
		if shouldFail {
			time.Sleep(80 * time.Millisecond)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"gitlab down"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer gl.Close()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-nb-001",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "## 1. 业务目标\n测试非阻塞同步。\n\n## 4. 待澄清问题\n1. 是否需要审批？"},
			}},
			"usage": map[string]any{"total_tokens": 99},
		})
	}))
	defer mockLLM.Close()

	origClient := scmHTTPClient
	scmHTTPClient = gl.Client()
	t.Cleanup(func() { scmHTTPClient = origClient })

	type syncEvent struct {
		synced bool
		err    error
	}
	doneCh := make(chan syncEvent, 4)
	origHook := onDefaultGitLabSpecSyncDone
	onDefaultGitLabSpecSyncDone = func(pbc, itemID, action string, synced bool, err error) {
		doneCh <- syncEvent{synced: synced, err: err}
	}
	t.Cleanup(func() { onDefaultGitLabSpecSyncDone = origHook })

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-secret-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{
		BaseURL:    gl.URL,
		Group:      "i3-products",
		Token:      "gl-spec-token",
		Branch:     "main",
		Visibility: "private",
	})

	// A) 默认托管 GitLab 返回 500 时，ai_specify 主接口仍成功返回 200，失败仅在后台异步吞掉记录日志。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-fail", "name": "容错项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc-fail", Name: "容错单元", Kind: "pbc", Proj: "p-fail",
	}); err != nil {
		t.Fatal(err)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-fail", map[string]any{
		"file": "backlog.md", "text": "## US-01 容错测试 [3pt] @BA\n", "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("import failed: %d %+v", resp.StatusCode, out)
	}

	resp, out := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-fail", map[string]any{
		"action": "ai_specify",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_specify must not fail when async GitLab sync fails: %d %+v", resp.StatusCode, out)
	}
	select {
	case ev := <-doneCh:
		if ev.synced || ev.err == nil {
			t.Fatalf("expected async sync failure recorded cleanly, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for failed async sync goroutine")
	}

	// B) 项目已绑定外部仓库时，即使配置了 defaultGitLab 也不应触发默认 GitLab 同步。
	mu.Lock()
	glHits = 0
	mu.Unlock()

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-ext", "name": "外仓项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectRepoBound, "PA", map[string]any{
		"id": "p-ext",
		"repo": store.RepoBinding{
			Provider:     "github",
			Repo:         "acme/external-repo",
			Branch:       "main",
			CredentialID: "cred-1",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc-ext", Name: "外仓单元", Kind: "pbc", Proj: "p-ext",
	}); err != nil {
		t.Fatal(err)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-ext", map[string]any{
		"file": "backlog.md", "text": "## US-09 外仓跳过测试 [3pt] @BA\n", "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("import failed: %d %+v", resp.StatusCode, out)
	}

	resp, out = h.do(t, http.MethodPost, "/api/items/US-09/assist?pbc=pbc-ext", map[string]any{
		"action": "ai_specify",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_specify on external-repo project failed: %d %+v", resp.StatusCode, out)
	}
	select {
	case ev := <-doneCh:
		if ev.synced || ev.err != nil {
			t.Fatalf("expected async sync skipped cleanly for external-repo project, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for skipped async sync goroutine")
	}

	mu.Lock()
	hits := glHits
	mu.Unlock()
	if hits != 0 {
		t.Fatalf("expected 0 requests to default GitLab when external project repo is bound, got %d", hits)
	}
}

// TestItemSpecReadOnlyLockForCompletedAndTagged 验证：
//   - 当 Story 已完成机器五步进入待打 tag（waiting）时：spec.md / clarify_answer / ai_plan / inputs 均被锁定返回 400，
//     ai_review 仍允许执行，协作抽屉 note 可记录验收问答但绝不修改准入字段；
//   - 当 Story 已打 tag（tagged）时：连 ai_review 也一并锁定返回 400，只允许只读查阅与问答留痕。
func TestItemSpecReadOnlyLockForCompletedAndTagged(t *testing.T) {
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-lock-test",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）"},
			}},
			"usage": map[string]any{"total_tokens": 88},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-lock", "name": "只读锁定测试项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc-lock", Name: "锁定单元", Kind: "pbc", Proj: "p-lock",
	}); err != nil {
		t.Fatal(err)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-lock", map[string]any{
		"file": "backlog.md", "text": "## US-01 待打tag锁定测试 [3pt] @BA\n", "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("import failed: %d %+v", resp.StatusCode, out)
	}

	// 将 US-01 推进至机器五步全部完成、等待人工打 tag 状态（run=waiting, step=5）。
	if _, err := h.st.Append(t.Context(), "pbc-lock", store.FactItemRunStarted, "DA", map[string]any{
		"id": "US-01", "instance": "inst-lock-1",
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := h.st.Append(t.Context(), "pbc-lock", store.FactItemStepDone, "DA", map[string]any{
			"id": "US-01", "step": i,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(t.Context(), "pbc-lock", store.FactItemWaiting, "DA", map[string]any{
		"id": "US-01", "step": 5, "reason": "机器五步已完成，等待验收打 tag",
	}); err != nil {
		t.Fatal(err)
	}

	// 1) GET /api/items/US-01 应报告 specLocked=true、reviewLocked=false。
	getHTTP, getRaw := h.do(t, http.MethodGet, "/api/items/US-01?pbc=pbc-lock", nil, RoleBA)
	if getHTTP.StatusCode != http.StatusOK {
		t.Fatalf("get item failed: %d %+v", getHTTP.StatusCode, getRaw)
	}
	var detail struct {
		Guidance domain.ItemGuidance `json:"guidance"`
	}
	b, _ := json.Marshal(getRaw)
	if err := json.Unmarshal(b, &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Guidance.SpecLocked || detail.Guidance.SpecLockedReason == "" {
		t.Fatalf("waiting Story 应锁定 Spec 只读，实际 %+v", detail.Guidance)
	}
	if detail.Guidance.ReviewLocked {
		t.Fatalf("waiting Story 尚未打 tag，应允许 AI 代码评审，实际 reviewLocked=true")
	}

	// 2) waiting 状态下：ai_specify / clarify_answer / ai_plan / /inputs 一律返回 400。
	for _, tc := range []struct {
		name string
		path string
		body map[string]any
	}{
		{"ai_specify", "/api/items/US-01/assist?pbc=pbc-lock", map[string]any{"action": "ai_specify"}},
		{"clarify_answer", "/api/items/US-01/assist?pbc=pbc-lock", map[string]any{"action": "clarify_answer", "text": "1. 按方案A"}},
		{"ai_plan", "/api/items/US-01/assist?pbc=pbc-lock", map[string]any{"action": "ai_plan"}},
		{"admit_inputs", "/api/items/US-01/inputs?pbc=pbc-lock", map[string]any{"data": []string{"t.x"}}},
	} {
		resp, out := h.do(t, http.MethodPost, tc.path, tc.body, RoleBA)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("waiting 状态下 %s 应返回 400 锁定错误，实际 %d %+v", tc.name, resp.StatusCode, out)
		}
	}

	// 3) waiting 状态下：ai_review 仍允许；note 允许验收问答且不篡改准入字段。
	revResp, revOut := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-lock", map[string]any{
		"action": "ai_review",
	}, RoleBA)
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("waiting 状态下 ai_review 应成功，实际 %d %+v", revResp.StatusCode, revOut)
	}
	noteResp, noteOut := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-lock", map[string]any{
		"action": "note",
		"text":   "数据范围：should.not.mutate\n请问当前验收还需要关注什么？",
	}, RoleBA)
	if noteResp.StatusCode != http.StatusOK {
		t.Fatalf("waiting 状态下 note 问答应成功，实际 %d %+v", noteResp.StatusCode, noteOut)
	}
	if updated, _ := noteOut["inputsUpdated"].(bool); updated {
		t.Fatalf("已锁定工作项发送 note 时绝不应修改准入字段，实际 inputsUpdated=true")
	}

	// 4) 打 tag 后：SpecLocked=true 且 ReviewLocked=true，连 ai_review 也返回 400。
	if _, err := h.st.Append(t.Context(), "pbc-lock", store.FactItemPublished, "PA", map[string]any{
		"id": "US-01", "tag": "v1.0.0", "version": "1.0.0",
	}); err != nil {
		t.Fatal(err)
	}
	getHTTP2, getRaw2 := h.do(t, http.MethodGet, "/api/items/US-01?pbc=pbc-lock", nil, RoleBA)
	if getHTTP2.StatusCode != http.StatusOK {
		t.Fatalf("get tagged item failed: %d", getHTTP2.StatusCode)
	}
	b2, _ := json.Marshal(getRaw2)
	detail = struct {
		Guidance domain.ItemGuidance `json:"guidance"`
	}{}
	if err := json.Unmarshal(b2, &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Guidance.SpecLocked || !detail.Guidance.ReviewLocked {
		t.Fatalf("tagged Story 应同时锁定 Spec 与 Review，实际 %+v", detail.Guidance)
	}
	revResp2, revOut2 := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-lock", map[string]any{
		"action": "ai_review",
	}, RoleBA)
	if revResp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("tagged 状态下 ai_review 应返回 400，实际 %d %+v", revResp2.StatusCode, revOut2)
	}
}

// TestItemSpecMultiStageInteractiveQAAndAdvancement 回归完整 Spec Kit 多阶段交互：
//  1. STEP 1 生成超长 spec.md（>1000字，末尾含待澄清问题）→ 挂出 ai_clarify；
//  2. STEP 2 用户在协作抽屉连续 5 轮追问细节 → 确认 prompt 始终携带完整 spec.md 与 Q1/Q2（不被截断或挤出），且 ai_clarify 状态不被破坏；
//  3. STEP 2 仅保存澄清回答（autoPlan=false）→ 状态平滑进入 ai_plan_ready；
//  4. STEP 3 生成 plan.md → prompt 同时携带 spec.md、澄清拍板与最新讨论；
//  5. 另测 0 澄清问题 spec.md 路径 → STEP 2 自动标记 done（无待澄清项）并直接挂出 ai_plan_ready。
func TestItemSpecMultiStageInteractiveQAAndAdvancement(t *testing.T) {
	var (
		mu          sync.Mutex
		lastPrompts []string
		callMode    string
	)
	longPadding := strings.Repeat("架构约束与页面交互细节说明。", 70) // >900 字符，确保第 4 节在 600 字符之后
	specWithQs := "## 1. 业务目标\n" + longPadding + "\n\n## 4. 待澄清问题\n1. 唯一索引是否按企业+基金编码+有效状态联合约束？推荐：联合约束。\n2. 附件上限是否固定为 20MB？推荐：首版固定 20MB。\n"
	specNoQs := "## 1. 业务目标\n需求清晰明确。\n\n## 4. 待澄清问题\n无\n"

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys, usr := "", ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			} else if m.Role == "user" {
				usr = m.Content
			}
		}
		mu.Lock()
		lastPrompts = append(lastPrompts, usr)
		mode := callMode
		mu.Unlock()

		reply := "收到你的追问，关于唯一索引与 20MB 附件上限，推荐按方案执行。"
		switch {
		case strings.Contains(sys, "规格分析师"):
			if mode == "no_qs" {
				reply = specNoQs
			} else {
				reply = specWithQs
			}
		case strings.Contains(sys, "架构与交付规划师"):
			reply = "## 1. 澄清决议采纳\n已按联合唯一索引与 20MB 固定上限规划。\n## 2. 技术实现方案\nController → Service → Repository。"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-qa-reg",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
			}},
			"usage": map[string]any{"total_tokens": 120},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-qa", "name": "多阶段交互回归项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc-qa", Name: "回归单元", Kind: "pbc", Proj: "p-qa",
	}); err != nil {
		t.Fatal(err)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-qa", map[string]any{
		"file": "backlog.md",
		"text": "## US-01 多轮澄清回归 [5pt] @BA\n\n## US-02 无澄清问题回归 [3pt] @BA\n",
		"syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("import failed: %d %+v", resp.StatusCode, out)
	}

	// 1) STEP 1 生成带 2 题待澄清的长 spec.md
	specResp, specRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-qa", map[string]any{
		"action": "ai_specify",
	}, RoleBA)
	if specResp.StatusCode != http.StatusOK {
		t.Fatalf("ai_specify failed: %d %+v", specResp.StatusCode, specRaw)
	}
	parseGuidance := func(raw map[string]any) domain.ItemGuidance {
		b, _ := json.Marshal(raw["guidance"])
		var g domain.ItemGuidance
		if err := json.Unmarshal(b, &g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := parseGuidance(specRaw)
	if g.PendingDecision == nil || g.PendingDecision.Kind != "ai_clarify" || len(g.PendingDecision.Questions) != 2 {
		t.Fatalf("expected ai_clarify with 2 questions, got %+v", g.PendingDecision)
	}

	// 2) 在协作抽屉连续追问 5 轮（共写入 10 条 note），验证上下文不丢失且 ai_clarify 状态不被覆盖
	for i := 1; i <= 5; i++ {
		chatResp, chatRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-qa", map[string]any{
			"action": "note",
			"text":   fmt.Sprintf("第 %d 轮追问：第 2 题的 20MB 附件上限是否影响历史导入？", i),
		}, RoleBA)
		if chatResp.StatusCode != http.StatusOK {
			t.Fatalf("drawer note #%d failed: %d %+v", i, chatResp.StatusCode, chatRaw)
		}
		g = parseGuidance(chatRaw)
		if g.PendingDecision == nil || g.PendingDecision.Kind != "ai_clarify" {
			t.Fatalf("多轮追问后第 %d 轮 ai_clarify 状态不应丢失，实际 %+v", i, g.PendingDecision)
		}
	}
	mu.Lock()
	fifthChatPrompt := lastPrompts[len(lastPrompts)-1]
	mu.Unlock()
	if !strings.Contains(fifthChatPrompt, "Q2: 附件上限是否固定为 20MB") || !strings.Contains(fifthChatPrompt, "当前卡点阶段") {
		t.Fatalf("第 5 轮追问的 prompt 应完整包含 Q2 待澄清问题与当前卡点阶段，实际：\n%s", fifthChatPrompt)
	}

	// 3) 仅保存澄清回答（autoPlan=false）→ 应推进至 ai_plan_ready
	ansResp, ansRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-qa", map[string]any{
		"action":   "clarify_answer",
		"text":     "1. 按联合唯一索引执行；2. 首版固定 20MB 上限。",
		"autoPlan": false,
	}, RoleBA)
	if ansResp.StatusCode != http.StatusOK {
		t.Fatalf("clarify_answer failed: %d %+v", ansResp.StatusCode, ansRaw)
	}
	g = parseGuidance(ansRaw)
	if g.PendingDecision == nil || g.PendingDecision.Kind != "ai_plan_ready" {
		t.Fatalf("仅保存澄清回答后应进入 ai_plan_ready，实际 %+v", g.PendingDecision)
	}

	// 4) 触发 STEP 3 ai_plan → prompt 应同时保留 spec.md 与用户正式澄清拍板
	planResp, planRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-qa", map[string]any{
		"action": "ai_plan",
	}, RoleBA)
	if planResp.StatusCode != http.StatusOK {
		t.Fatalf("ai_plan failed: %d %+v", planResp.StatusCode, planRaw)
	}
	mu.Lock()
	planPrompt := lastPrompts[len(lastPrompts)-1]
	mu.Unlock()
	if !strings.Contains(planPrompt, "【当前 spec.md】") || !strings.Contains(planPrompt, "【用户正式澄清拍板】") || !strings.Contains(planPrompt, "首版固定 20MB 上限") {
		t.Fatalf("ai_plan prompt 应完整保留 spec.md 与澄清拍板，实际：\n%s", planPrompt)
	}
	g = parseGuidance(planRaw)
	if len(g.Pipeline) < 4 || g.Pipeline[2].Status != "done" {
		t.Fatalf("ai_plan 完成后 Plan（第 3 步）应为 done，实际 %+v", g.Pipeline)
	}

	// 5) 0 澄清问题 spec.md 路径（US-02）：STEP 2 自动标记 done（无待澄清项），直接进入 ai_plan_ready
	mu.Lock()
	callMode = "no_qs"
	mu.Unlock()
	spec2Resp, spec2Raw := h.do(t, http.MethodPost, "/api/items/US-02/assist?pbc=pbc-qa", map[string]any{
		"action": "ai_specify",
	}, RoleBA)
	if spec2Resp.StatusCode != http.StatusOK {
		t.Fatalf("US-02 ai_specify failed: %d %+v", spec2Resp.StatusCode, spec2Raw)
	}
	g2 := parseGuidance(spec2Raw)
	if len(g2.Pipeline) < 3 || g2.Pipeline[1].Status != "done" || g2.Pipeline[1].Summary != "无待澄清项" {
		t.Fatalf("0 澄清问题时 Clarify（第 2 步）应为 done/无待澄清项，实际 %+v", g2.Pipeline)
	}
	if g2.PendingDecision == nil || g2.PendingDecision.Kind != "ai_plan_ready" {
		t.Fatalf("0 澄清问题时应直接挂出 ai_plan_ready 引导进入 STEP 3，实际 %+v", g2.PendingDecision)
	}
}

// TestAIReviewToDevReworkClosedLoop 回归「AI 代码评审需修改 → 拦截验收 → 交回研发整改 → 重跑交付 → AI 复审 → 评审通过放行打 tag」完整闭环（#IL1Y69）。
func TestAIReviewToDevReworkClosedLoop(t *testing.T) {
	var (
		mu          sync.Mutex
		reviewRound int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reviewRound++
		round := reviewRound
		mu.Unlock()
		reply := "## 1. 评审结论\n结论：需修改。当前提交仅为 Go 脚手架，未实现业务接口与数据库迁移。\n## 2. 改进建议\n补齐 Controller/Service/Repository 与 SQL 迁移脚本。"
		if round >= 2 {
			reply = "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）。已补齐 Spring Boot 3 三层架构与 9/9 真库测试。\n## 2. 核查结果\n全部通过。"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    fmt.Sprintf("chatcmpl-loop-%d", round),
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
			}},
			"usage": map[string]any{"total_tokens": 210},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-loop", "name": "评审整改闭环测试项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc-loop", Name: "闭环单元", Kind: "pbc", Proj: "p-loop",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemCreated, "BA", store.Item{
		ID: "US-10", Kind: "Story", Title: "异常预警与超时催办看板", PBC: "pbc-loop",
		Accept:   []string{"当点击催办时，则应落库并幂等返回"},
		Data:     []string{"invest_urge_log"},
		AcceptBy: "BA", ComplyBy: "SA",
		Steps: []store.Step{
			{K: "gen", N: "生成源码"}, {K: "conv", N: "收敛过期"}, {K: "commit", N: "原子提交"},
			{K: "test", N: "测试"}, {K: "build", N: "构建产物"}, {K: "tag", N: "打 tag 进池", Human: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// 首轮机器步骤完成进入 waiting
	if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemRunStarted, "BA", map[string]any{"id": "US-10"}); err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 5; step++ {
		if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemStepDone, "i3-pipeline", map[string]any{
			"id": "US-10", "step": step, "at": "12-10 18:10",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemWaiting, "i3-pipeline", map[string]any{"id": "US-10"}); err != nil {
		t.Fatal(err)
	}

	parseG := func(raw map[string]any) domain.ItemGuidance {
		b, _ := json.Marshal(raw["guidance"])
		var g domain.ItemGuidance
		if err := json.Unmarshal(b, &g); err != nil {
			t.Fatal(err)
		}
		return g
	}

	// 1) 首轮 AI 代码评审输出「结论：需修改」→ 拦截 STEP 5，挂出 review_rework
	resp, raw := h.do(t, http.MethodPost, "/api/items/US-10/assist?pbc=pbc-loop", map[string]any{"action": "ai_review"}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first ai_review failed: %d %+v", resp.StatusCode, raw)
	}
	g := parseG(raw)
	if g.ReviewVerdict != "changes_requested" || g.ReviewStale {
		t.Fatalf("expected changes_requested & fresh, got verdict=%q stale=%v", g.ReviewVerdict, g.ReviewStale)
	}
	if g.PendingDecision == nil || g.PendingDecision.Kind != "review_rework" {
		t.Fatalf("expected review_rework decision blocking STEP 5, got %+v", g.PendingDecision)
	}
	if g.Pipeline[3].Status != "blocked" || g.Pipeline[4].Status != "pending" {
		t.Fatalf("expected Build=blocked Verify=pending, got Build=%+v Verify=%+v", g.Pipeline[3], g.Pipeline[4])
	}

	// 2) 点击「交回研发整改」→ 状态落 blocked，解锁 Spec，挂出 rework_pending，reworkCount=1
	rwResp, rwRaw := h.do(t, http.MethodPost, "/api/items/US-10/assist?pbc=pbc-loop", map[string]any{
		"action": "review_rework",
		"text":   "请按 AD 补齐 Spring Boot 3 三层架构与催办持久化表",
	}, RoleBA)
	if rwResp.StatusCode != http.StatusOK {
		t.Fatalf("review_rework failed: %d %+v", rwResp.StatusCode, rwRaw)
	}
	g = parseG(rwRaw)
	if g.ReworkCount != 1 || g.SpecLocked {
		t.Fatalf("expected reworkCount=1 & specLocked=false after handback, got reworkCount=%d locked=%v", g.ReworkCount, g.SpecLocked)
	}
	if g.PendingDecision == nil || g.PendingDecision.Kind != "rework_pending" {
		t.Fatalf("expected rework_pending decision, got %+v", g.PendingDecision)
	}

	// 3) 模拟研发修改后重新跑完一轮机器交付 → 旧 review 标为 stale，挂出 review_recheck 要求 AI 复审
	if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemRunStarted, "DA", map[string]any{"id": "US-10"}); err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 5; step++ {
		if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemStepDone, "i3-pipeline", map[string]any{
			"id": "US-10", "step": step, "at": "12-10 18:20",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(t.Context(), "pbc-loop", store.FactItemWaiting, "i3-pipeline", map[string]any{"id": "US-10"}); err != nil {
		t.Fatal(err)
	}
	getResp, getRaw := h.do(t, http.MethodGet, "/api/items/US-10?pbc=pbc-loop", nil, RoleBA)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("get after rerun failed: %d", getResp.StatusCode)
	}
	g = parseG(getRaw)
	if !g.ReviewStale || g.PendingDecision == nil || g.PendingDecision.Kind != "review_recheck" {
		t.Fatalf("expected stale review & review_recheck decision after rework rerun, got stale=%v decision=%+v", g.ReviewStale, g.PendingDecision)
	}
	if g.Pipeline[3].Status != "waiting" || g.Pipeline[4].Status != "pending" {
		t.Fatalf("expected Build=waiting Verify=pending before recheck, got Build=%+v Verify=%+v", g.Pipeline[3], g.Pipeline[4])
	}

	// 4) 第 2 轮 AI 代码复审输出「结论：通过」→ 正式放行至 STEP 5（Kind=tag）
	rev2Resp, rev2Raw := h.do(t, http.MethodPost, "/api/items/US-10/assist?pbc=pbc-loop", map[string]any{"action": "ai_review"}, RoleBA)
	if rev2Resp.StatusCode != http.StatusOK {
		t.Fatalf("second ai_review failed: %d %+v", rev2Resp.StatusCode, rev2Raw)
	}
	g = parseG(rev2Raw)
	if g.ReviewVerdict != "pass" || g.ReviewStale {
		t.Fatalf("expected pass & fresh after recheck, got verdict=%q stale=%v", g.ReviewVerdict, g.ReviewStale)
	}
	if g.PendingDecision == nil || g.PendingDecision.Kind != "tag" {
		t.Fatalf("expected tag decision after review pass, got %+v", g.PendingDecision)
	}
	if g.Pipeline[3].Status != "done" || g.Pipeline[4].Status != "waiting" {
		t.Fatalf("expected Build=done Verify=waiting after review pass, got Build=%+v Verify=%+v", g.Pipeline[3], g.Pipeline[4])
	}
}

// TestHistoricalStageEvidenceLockedToItemCommit 验证历史已完成项在无独立 AI Spec 时：
// 1) STEP 1~3 如实标为 skipped（不虚打绿勾）；
// 2) guidance.stageEvidence 严格锁定 it.Version 对应提交树固化的 PRD / AD / Backlog，不被后续新版本覆盖；
// 3) 未启动的 idea 项不返回 stageEvidence，已产出 AI/基线 Spec 的项 STEP 1~3 标为 done 且不返回兜底快照（#IL2326）。
func TestHistoricalStageEvidenceLockedToItemCommit(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	const pbc = "pbc-hist-spec"

	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: pbc, Name: "项目视图与评审管理", Kind: string(domain.KindPBC), Proj: "p1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactPBCCreated, "PA", map[string]any{"name": "项目视图与评审管理"}); err != nil {
		t.Fatal(err)
	}
	// 第 1 版制品（将被提交 1.0.1 锁定）
	for _, ver := range []domain.Version{
		{T: domain.PRD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "## US-P2-01-01 全部项目清单\nPMO 进入首页默认查看全部已发起立项清单（历史锁定版 PRD-V1）。"},
		{T: domain.AD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "# AD V1\nGo 1.24 + SQLite 持久化架构（历史锁定版 AD-V1）。"},
		{T: domain.AT, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "### AT-01 列表展示\n- Given PMO 登录\n- When 进入首页\n- Then 展示全部项目"},
		{T: domain.Backlog, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualImport, MD: "## US-01 [US-P2-01-01] PMO 与项目评审人查看全部项目清单\n支持完整展示编号、名称、部门、负责人与状态（历史锁定版 BACKLOG-V1）。"},
		{T: domain.Proto, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "# Proto V1"},
		{T: domain.Code, V: "1.0.1", St: domain.StAccepted, Source: "生成", Files: map[string]string{"main.go": "package main\nfunc main(){}"}},
	} {
		if _, err := h.st.Append(ctx, pbc, store.FactArtifactDrafted, "BA", ver); err != nil {
			t.Fatal(err)
		}
	}
	steps := []store.Step{
		{K: "artifacts", N: "生成源码", St: "todo"},
		{K: "converge", N: "收敛过期", St: "todo"},
		{K: "commit", N: "原子提交", St: "todo"},
		{K: "test", N: "测试", St: "todo"},
		{K: "build", N: "构建产物", St: "todo"},
		{K: "tag", N: "打 tag 进池", St: "todo", Human: true},
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: "US-01", Title: "[US-P2-01-01] PMO 与项目评审人查看全部项目清单", Kind: "Story", Type: "feature", Mode: "fast",
		PBC: pbc, Owner: "x-fe", Run: "idea", St: "todo", Steps: steps,
		Accept:   []string{"当 PMO 进入首页时，则展示全部已发起立项清单"},
		Data:     []string{"project.application_id", "project.project_name"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: "T-011", Title: "搭建后端骨架", Kind: "Task", Parent: "US-01", PT: 2, Owner: "x-fe", PBC: pbc, Run: "verified", St: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: "T-012", Title: "实现项目清单接口", Kind: "Task", Parent: "US-01", PT: 1, Owner: "x-fe", PBC: pbc, Run: "verified", St: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: "US-05", Title: "按立项部门筛选项目", Kind: "Story", Type: "feature", Mode: "fast",
		PBC: pbc, Owner: "x-fe", Run: "idea", St: "todo", Steps: steps,
	}); err != nil {
		t.Fatal(err)
	}

	// US-01 走完历史直通交付（无任何 item.note），绑定提交 1.0.1
	if _, err := h.st.Append(ctx, pbc, store.FactItemAdmitted, "DA", map[string]any{"id": "US-01", "by": "DA"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemRunStarted, "DA", map[string]any{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactCommitCreated, "i3-pipeline", store.CommitCreated{
		Commit: domain.Commit{
			No: "1.0.1", At: "12-11 01:10", By: "fast", Msg: "prd 1.0.1 · ad 1.0.1 · backlog 1.0.1 · code 1.0.1",
			Tree: domain.Tree{
				domain.PRD: "1.0.1", domain.Proto: "1.0.1", domain.AD: "1.0.1",
				domain.AT: "1.0.1", domain.Backlog: "1.0.1", domain.Code: "1.0.1",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for s := 0; s < 5; s++ {
		if _, err := h.st.Append(ctx, pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{"id": "US-01", "step": s, "at": "12-11 01:10"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(ctx, pbc, store.FactTestRun, "x-qa", map[string]any{"id": "US-01", "commit": "1.0.1", "pass": 1, "total": 1, "scope": "scaffold", "by": "x-qa"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactBuildSucceeded, "x-ops", map[string]any{"id": "US-01", "commit": "1.0.1", "digest": "sha256:hist-101"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemWaiting, "i3-pipeline", map[string]any{"id": "US-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactItemVerified, "i3-pipeline", map[string]any{"id": "US-01", "version": "1.0.1"}); err != nil {
		t.Fatal(err)
	}

	// 后续单元演进：上传新版 PRD 1.0.2 / AD 1.0.2，验证 US-01 的历史快照仍精确锁定 1.0.1 而不泄露 1.0.2
	if _, err := h.st.Append(ctx, pbc, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.2", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "## 未来版 PRD-V2 不应污染 1.0.1 快照",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, pbc, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.AD, V: "1.0.2", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "# 未来版 AD-V2 不应污染 1.0.1 快照",
	}); err != nil {
		t.Fatal(err)
	}

	resp, raw := h.do(t, http.MethodGet, "/api/items/US-01?pbc="+pbc, nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET US-01 = %d %+v", resp.StatusCode, raw)
	}
	gb, _ := json.Marshal(raw["guidance"])
	var g domain.ItemGuidance
	if err := json.Unmarshal(gb, &g); err != nil {
		t.Fatalf("unmarshal guidance: %v", err)
	}
	// 五步口径：历史无独立 Spec 项只有 Clarify / Plan 如实标 skipped；
	// Prepare 由准入与规格合成，状态是 done 但必须带 unknown 说明 spec.md 沿用单元基线，
	// 不能只给一个绿勾就当成「已独立生成」（#IL2326 / #IL2RJC）。
	for _, idx := range []int{1, 2} {
		if g.Pipeline[idx].Status != "skipped" {
			t.Fatalf("历史无独立 Spec 项第 %d 步应为 skipped，实际 %+v", idx+1, g.Pipeline[idx])
		}
	}
	if g.Pipeline[0].Status != "done" || len(g.Pipeline[0].Unknown) == 0 {
		t.Fatalf("历史项 Prepare 应 done 且标 unknown，实际 %+v", g.Pipeline[0])
	}
	if g.StageEvidence == nil || g.StageEvidence.Specify == nil || g.StageEvidence.Clarify == nil || g.StageEvidence.Plan == nil {
		t.Fatalf("历史已完成项应返回完整三段只读 stageEvidence，实际 %+v", g.StageEvidence)
	}
	if g.StageEvidence.Specify.Commit != "1.0.1" {
		t.Fatalf("specify 快照应绑定提交 1.0.1，实际 %+v", g.StageEvidence.Specify)
	}
	for _, want := range []string{"当 PMO 进入首页时", "project.application_id", "历史锁定版 BACKLOG-V1", "历史锁定版 PRD-V1"} {
		if !strings.Contains(g.StageEvidence.Specify.Markdown, want) {
			t.Fatalf("specify 快照缺少 %q：\n%s", want, g.StageEvidence.Specify.Markdown)
		}
	}
	if strings.Contains(g.StageEvidence.Specify.Markdown, "PRD-V2") {
		t.Fatalf("specify 快照不得泄露提交 1.0.1 之后的 PRD-V2：\n%s", g.StageEvidence.Specify.Markdown)
	}
	if !strings.Contains(g.StageEvidence.Clarify.Markdown, "admitted") {
		t.Fatalf("clarify 快照应包含准入结论：\n%s", g.StageEvidence.Clarify.Markdown)
	}
	for _, want := range []string{"`1.0.1`", "历史锁定版 AD-V1", "**2**"} {
		if !strings.Contains(g.StageEvidence.Plan.Markdown, want) {
			t.Fatalf("plan 快照缺少 %q：\n%s", want, g.StageEvidence.Plan.Markdown)
		}
	}
	if strings.Contains(g.StageEvidence.Plan.Markdown, "AD-V2") {
		t.Fatalf("plan 快照不得泄露提交 1.0.1 之后的 AD-V2：\n%s", g.StageEvidence.Plan.Markdown)
	}

	// 未启动的 idea 项 US-05 不返回历史 stageEvidence
	resp5, raw5 := h.do(t, http.MethodGet, "/api/items/US-05?pbc="+pbc, nil, RoleBA)
	if resp5.StatusCode != http.StatusOK {
		t.Fatalf("GET US-05 = %d", resp5.StatusCode)
	}
	gb5, _ := json.Marshal(raw5["guidance"])
	var g5 domain.ItemGuidance
	_ = json.Unmarshal(gb5, &g5)
	if g5.StageEvidence != nil {
		t.Fatalf("未启动的 idea 工作项不应返回历史 stageEvidence，实际 %+v", g5.StageEvidence)
	}
}

func TestCodeReviewContextExcludesHistoricalReworkFailureLogsAndAlignsCommit(t *testing.T) {
	h := newHarness(t)
	it := &store.Item{
		ID:     "US-09",
		PBC:    "pbc02-project-review",
		Title:  "空列表区分全库为空与筛选无结果",
		Kind:   "Story",
		Accept: []string{"区分全库为空与筛选无结果空态"},
		Notes: []store.ItemNote{
			{ID: "US-09", Kind: "user", Action: "note", Text: "请重点核对空态区分与重置筛选按钮"},
			{ID: "US-09", Kind: "system", Action: "ai_rework_progress", Text: "第 1 轮自测尝试 1/4 未通过：FAIL pbc02-project-review [build failed]"},
			{ID: "US-09", Kind: "system", Action: "ai_rework_error", Text: "第 1 轮 AI 研发尝试 4 次均未通过编译/测试，已保留现场"},
			{ID: "US-09", Kind: "system", Action: "ai_rework_patched", Text: "第 1 轮已落草稿"},
			{ID: "US-09", Kind: "system", Action: "ai_rework_limit", Text: "已达到最大整改轮次"},
			{ID: "US-09", Kind: "user", Action: "review_rework", Text: "第 1 轮评审打回整改：历史编译报错"},
			{ID: "US-09", Kind: "system", Action: "run_started", Text: "已启动实例 wf-1"},
			{ID: "US-09", Kind: "system", Action: "ai_review_skipped", Text: "直通自动 AI 代码评审未执行"},
			{ID: "US-09", Kind: "system", Action: "ai_error", Text: "历史模型调用超时"},
		},
	}
	ledger := &itemStatusLedger{
		view: &store.View{
			Items: map[string]*store.Item{"US-09": it},
			Commits: []domain.Commit{{
				No:     "1.0.2",
				Tree:   domain.Tree{domain.Code: "1.0.1"},
				Digest: "sha256:head102",
			}},
			Test: &store.TestResult{
				Commit:  "1.0.2",
				Pass:    2,
				Total:   2,
				Sandbox: "go-docker",
				Passed:  []string{"TestEmptyLibraryState", "TestEmptyFilterState"},
			},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{T: domain.AD, V: "1.0.0", MD: "# AD\nGo 1.24 单模块服务"}},
				domain.Code: {
					{
						T: domain.Code, V: "1.0.1", Source: domain.SourceManual,
						Files: map[string]string{
							"go.mod":                    "module pbc02\n\ngo 1.24\n",
							"internal/server/server.go": "package server\nfunc HandleHeadLocked() {}\n",
						},
					},
					{
						T: domain.Code, V: "1.0.2", Source: domain.SourceAIRework,
						Files: map[string]string{
							"go.mod":                    "module pbc02\n\ngo 1.24\n",
							"internal/server/server.go": "package server\nfunc HandleUncommittedDraft() {}\n",
						},
					},
				},
			},
		},
	}

	ctxText := h.bff.buildItemCodeReviewContext(ledger, it)
	for _, forbidden := range []string{
		"FAIL pbc02-project-review [build failed]",
		"尝试 4 次均未通过编译/测试",
		"第 1 轮已落草稿",
		"已达到最大整改轮次",
		"历史编译报错",
		"已启动实例 wf-1",
		"直通自动 AI 代码评审未执行",
		"历史模型调用超时",
		"HandleUncommittedDraft",
	} {
		if strings.Contains(ctxText, forbidden) {
			t.Fatalf("评审上下文不应泄露历史过程日志或未提交草稿 %q，实际：\n%s", forbidden, ctxText)
		}
	}
	for _, want := range []string{
		"【评审证据纪律】",
		"请重点核对空态区分与重置筛选按钮",
		"已通过单测清单（共 2 个）：TestEmptyLibraryState、TestEmptyFilterState",
		"代码版本：1.0.1",
		"HandleHeadLocked",
		"【代码符号大纲",
	} {
		if !strings.Contains(ctxText, want) {
			t.Fatalf("评审上下文缺少 %q，实际：\n%s", want, ctxText)
		}
	}

	planCtx := h.bff.buildItemPlanContext(ledger, it)
	if !strings.Contains(planCtx, "【当前单元现有代码文件清单与符号大纲") || !strings.Contains(planCtx, "HandleHeadLocked") {
		t.Fatalf("Plan 上下文应附带现有代码符号大纲以防杜撰函数名，实际：\n%s", planCtx)
	}
}

func buildLongWebAppJSFixture() string {
	var b strings.Builder
	b.WriteString("const appState = { status: 'all', filter: '', store: [] };\n")
	for i := 2; i <= 515; i++ {
		fmt.Fprintf(&b, "// line %03d: status state filter store query helper boilerplate\n", i)
	}
	b.WriteString("function resetFilters() { appState.status = 'all'; }\n")
	b.WriteString("// US-09 空态区分实现\n")
	b.WriteString("function renderEmpty(libraryTotal, filteredCount) {\n")
	b.WriteString("  if (libraryTotal === 0) return '<div class=\"empty\">暂无评审项目</div>';\n")
	b.WriteString("  if (filteredCount === 0) return '<div class=\"empty\">筛选无结果<button onclick=\"resetFilters()\">重置筛选</button></div>';\n")
	b.WriteString("  return '';\n")
	b.WriteString("}\n")
	for i := 524; i <= 600; i++ {
		fmt.Fprintf(&b, "// footer line %03d\n", i)
	}
	return b.String()
}

func TestAIReviewWithToolsSearchesAndReadsTailRenderEmpty(t *testing.T) {
	longJS := buildLongWebAppJSFixture()
	var (
		mu       sync.Mutex
		stepNum  int
		seenTool = map[string]bool{}
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []map[string]any `json:"tools"`
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		stepNum++
		cur := stepNum
		for _, td := range req.Tools {
			if fn, ok := td["function"].(map[string]any); ok {
				seenTool[fmt.Sprint(fn["name"])] = true
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch cur {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "rev-step-1", "model": "deepseek-v4.1",
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{{
							"id": "call_search", "type": "function",
							"function": map[string]any{
								"name":      "search_code",
								"arguments": `{"query":"renderEmpty"}`,
							},
						}},
					},
				}},
				"usage": map[string]any{"total_tokens": 110},
			})
		case 2:
			last := req.Messages[len(req.Messages)-1]
			if last["role"] != "tool" || !strings.Contains(fmt.Sprint(last["content"]), "web/app.js:518:") {
				http.Error(w, "missing search_code hit for renderEmpty: "+fmt.Sprint(last["content"]), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "rev-step-2", "model": "deepseek-v4.1",
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{{
							"id": "call_read", "type": "function",
							"function": map[string]any{
								"name":      "read_file_lines",
								"arguments": `{"path":"web/app.js","start_line":515,"end_line":530}`,
							},
						}},
					},
				}},
				"usage": map[string]any{"total_tokens": 130},
			})
		default:
			last := req.Messages[len(req.Messages)-1]
			if last["role"] != "tool" || !strings.Contains(fmt.Sprint(last["content"]), "libraryTotal === 0") {
				http.Error(w, "missing read_file_lines content: "+fmt.Sprint(last["content"]), http.StatusBadRequest)
				return
			}
			reply := "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）。已通过工具查证 web/app.js L518 renderEmpty 完整区分空库与筛选无结果。\n\n<!-- i3-review-json\n{\"verdict\":\"pass\",\"summary\":\"已查证 web/app.js L518 renderEmpty 正确区分空库与筛选无结果\",\"blockers\":[],\"needsVerification\":[],\"suggestions\":[]}\n-->"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "rev-step-3", "model": "deepseek-v4.1",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": reply},
				}},
				"usage": map[string]any{"total_tokens": 160},
			})
		}
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-secret-key", "deepseek-v4.1")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	const pbc = "pbc-us09-review"
	_, _ = h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{"id": "p-us09", "name": "US09评审项目"})
	_, _ = h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{ID: pbc, Name: "项目评审服务", Kind: "pbc", Proj: "p-us09"})
	_, _ = h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.0", Source: domain.SourceManual, MD: "# AD\nGo 1.24 单模块服务 + 原生前端 web/app.js",
	})
	_, _ = h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", Source: domain.SourceManual,
		Files: map[string]string{
			"go.mod":     "module pbc02-project-review\n\ngo 1.24\n",
			"main.go":    "package main\nfunc main() {}\n",
			"web/app.js": longJS,
		},
	})
	_, _ = h.st.Append(t.Context(), pbc, store.FactCommitCreated, "i3-pipeline", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:us09"},
	})
	_, _ = h.st.Append(t.Context(), pbc, store.FactItemCreated, "BA", store.Item{
		ID: "US-09", Kind: "Story", Title: "列表空态区分全库为空与筛选无结果", PBC: pbc,
		Accept: []string{"当全库为空与筛选无结果时，renderEmpty 应分别展示不同提示并提供重置筛选"},
		Steps: []store.Step{
			{K: "gen", N: "生成", St: "done"}, {K: "conv", N: "收敛", St: "done"}, {K: "commit", N: "提交", St: "done"},
			{K: "test", N: "测试", St: "done"}, {K: "build", N: "构建", St: "done"}, {K: "tag", N: "打 tag", Human: true, St: "todo"},
		},
		Run: "waiting", Step: 5,
	})

	resp, out := h.do(t, http.MethodPost, "/api/items/US-09/assist?pbc="+pbc, map[string]any{"action": "ai_review"}, RoleBA)
	if resp.StatusCode != http.StatusOK || out["reviewGenerated"] != true {
		t.Fatalf("ai_review 失败：%d %+v", resp.StatusCode, out)
	}
	for _, toolName := range []string{"list_files", "search_code", "read_file_lines", "get_test_evidence"} {
		if !seenTool[toolName] {
			t.Fatalf("ai_review 应向模型暴露只读工具 %q，实际工具集：%v", toolName, seenTool)
		}
	}

	facts, err := h.st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	var reviewNote *store.ItemNote
	for i := range v.Items["US-09"].Notes {
		n := &v.Items["US-09"].Notes[i]
		if n.Action == "ai_review" {
			reviewNote = n
		}
	}
	if reviewNote == nil {
		t.Fatal("未在账本中找到 ai_review note")
	}
	if reviewNote.Tokens != 400 || reviewNote.Model != "deepseek-v4.1" || reviewNote.RequestID != "rev-step-3" {
		t.Fatalf("ai_review 落账元数据应汇总多步 ToolLoop 结果：%+v", reviewNote)
	}
	st := domain.ParseAIReviewStructured(reviewNote.Text)
	if !st.HasStructured || st.Verdict != "pass" || len(st.Blockers) != 0 {
		t.Fatalf("结构化评审结果应解析为 pass 且无 blocker：%+v", st)
	}
}

func TestBuildRepoSymbolOutlineAndTailWindowFallback(t *testing.T) {
	longJS := buildLongWebAppJSFixture()
	files := map[string]string{
		"internal/server/server.go": "package server\n\ntype ReviewHandler struct{}\n\nfunc (h *ReviewHandler) HandleList(w any) {\n\tmux.HandleFunc(\"/api/v1/reviews\", h.HandleList)\n}\n",
		"web/app.js":                longJS,
		"backend/src/main/java/com/gzw/ReviewController.java": "@RestController\npublic class ReviewController {\n@GetMapping(\"/api/v1/reviews\")\npublic String listReviews() { return \"ok\"; }\n}\n",
	}
	outline := buildRepoSymbolOutline(files, 3500)
	for _, want := range []string{
		"internal/server/server.go",
		"L1 package server",
		"L3 type ReviewHandler",
		"L5 func (h *ReviewHandler) HandleList",
		"route /api/v1/reviews",
		"web/app.js",
		"L518 function renderEmpty()",
		"ReviewController.java",
		"L1 @RestController",
		"L3 @GetMapping(\"/api/v1/reviews\")",
		"L4 method listReviews()",
	} {
		if !strings.Contains(outline, want) {
			t.Fatalf("buildRepoSymbolOutline 缺少 %q，实际输出：\n%s", want, outline)
		}
	}

	// 验证非 Tool 降级模式下，改进的关键词稀缺度打分窗口不再被前段 status/state/filter 耗尽，能准确命中第 518 行的 renderEmpty。
	it := &store.Item{
		ID:     "US-09",
		Title:  "评审列表筛选与空态区分",
		Accept: []string{"按状态筛选后无数据时展示空态并支持重置"},
		Notes: []store.ItemNote{{
			Kind: "ai", Action: "ai_plan", Text: "前端在 renderEmpty 中按 libraryTotal 区分空库与筛选无结果。",
		}},
	}
	kws := collectCodeContextKeywords(it)
	excerpt := extractRelevantCodeExcerpt(longJS, kws, 2400)
	if !strings.Contains(excerpt, "function renderEmpty(libraryTotal") {
		t.Fatalf("降级模式 extractRelevantCodeExcerpt 应越过前段泛词命中尾部 renderEmpty，实际：\n%s", excerpt)
	}
}

func TestReviewPromptAndContextCalibratedBeforeBuild(t *testing.T) {
	// 1) 三种技术栈评审提示词均须明确告知当前位于「测试之后、构建产物之前」，严禁因尚无构建产物 digest 判需修改或判不了。
	for _, stack := range []string{unitStackGo, unitStackJavaVue, unitStackTypeScript} {
		inst := aiReviewInstructionFor(stack)
		for _, want := range []string{"测试之后、构建产物之前", "严禁", "digest"} {
			if !strings.Contains(inst, want) {
				t.Fatalf("技术栈 %s 评审提示词缺少 %q", stack, want)
			}
		}
	}

	// 2) buildItemCodeReviewContext 在当前 commit 尚未执行 Build（Digest == ""）时，应显式说明流程顺序，防止误判。
	s := &Server{}
	ledger := &itemStatusLedger{
		view: &store.View{
			PBC: "u-prebuild",
			Commits: []domain.Commit{{
				No:     "1.0.1",
				Tree:   map[domain.Artifact]string{domain.Code: "1.0.1"},
				Digest: "", // 第 5/7 步评审时尚未执行第 6/7 步构建产物
			}},
			Test: &store.TestResult{
				Commit: "1.0.1", Pass: 8, Total: 8, Sandbox: "go-test", Scope: "business",
			},
			Versions: map[domain.Artifact][]domain.Version{
				domain.Code: {{T: domain.Code, V: "1.0.1", St: domain.StAccepted, Files: map[string]string{"main.go": "package main\nfunc main(){}\n"}}},
			},
		},
	}
	it := &store.Item{ID: "US-08", Kind: "Story", Title: "构建前评审证据校准", PBC: "u-prebuild"}
	ctxText := s.buildItemCodeReviewContext(ledger, it)
	for _, want := range []string{
		"测试之后、构建产物之前",
		"尚未执行构建产物",
		"严禁因此判需修改或判不了",
		"通过=8/8",
	} {
		if !strings.Contains(ctxText, want) {
			t.Fatalf("buildItemCodeReviewContext 缺少 %q，实际：\n%s", want, ctxText)
		}
	}

	// 3) get_test_evidence 工具回包同步携带 pipelineStage 与 stageNote。
	evJSON, err := reviewGetTestEvidence(ledger.view.Test)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"after_test_before_build", "测试之后、构建产物之前", "严禁因此判需修改或判不了"} {
		if !strings.Contains(evJSON, want) {
			t.Fatalf("reviewGetTestEvidence 缺少 %q，实际：%s", want, evJSON)
		}
	}
}

func TestMultiStackPlanAndReviewPromptsIncludeDataPersistenceRedlines(t *testing.T) {
	commonRedlineTokens := []string{
		"跨版本数据保留红线",
		"jdbc:h2:mem:",
		"${java.io.tmpdir}",
		"/tmp",
		"./data",
		"I3_SPEC_DATA_DIR",
		"I3_DATA_DIR",
		"DM_JDBC_URL",
		"DAPR_HTTP_ENDPOINT",
		"DROP TABLE",
		"TRUNCATE TABLE",
		"DELETE FROM",
		"schemaVersion",
		"Fail-Closed",
		"哨兵",
		"SIGINT",
		"SIGTERM",
	}
	for _, stack := range []string{unitStackJavaVue, unitStackGo, unitStackTypeScript} {
		planInst := aiPlanInstructionFor(stack)
		reviewInst := aiReviewInstructionFor(stack)
		for _, tok := range commonRedlineTokens {
			if !strings.Contains(planInst, tok) {
				t.Fatalf("技术栈 %s 的 aiPlanInstructionFor 缺少数据保留红线关键词 %q", stack, tok)
			}
			if !strings.Contains(reviewInst, tok) {
				t.Fatalf("技术栈 %s 的 aiReviewInstructionFor 缺少数据保留红线关键词 %q", stack, tok)
			}
		}
		for _, reviewTok := range []string{"静态数据持久化风险扫描", "changes_requested", "blockers"} {
			if !strings.Contains(reviewInst, reviewTok) {
				t.Fatalf("技术栈 %s 的 aiReviewInstructionFor 缺少静态门禁阻断要求 %q", stack, reviewTok)
			}
		}
	}
	// Java+Vue 方案与评审提示词须额外明确 V00N__*.sql 增量迁移规范
	for _, pair := range []struct {
		name string
		text string
	}{
		{"JavaVue Plan", aiPlanInstructionFor(unitStackJavaVue)},
		{"JavaVue Review", aiReviewInstructionFor(unitStackJavaVue)},
	} {
		if !strings.Contains(pair.text, "V00N__*.sql") {
			t.Fatalf("%s 缺少增量迁移脚本规范 V00N__*.sql", pair.name)
		}
	}
}

func TestBuildItemCodeReviewContextInjectsDataPersistenceRisks(t *testing.T) {
	s := &Server{}
	riskyLedger := &itemStatusLedger{
		view: &store.View{
			PBC: "u-persist-risk",
			Commits: []domain.Commit{{
				No: "1.0.2", Tree: domain.Tree{domain.Code: "1.0.2"},
			}},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{T: domain.AD, V: "1.0.0", MD: "Vue 3 + Java 21 + Spring Boot 3 + DM8"}},
				domain.Code: {{
					T: domain.Code, V: "1.0.2", Source: domain.SourceManual,
					Files: map[string]string{
						"backend/src/main/resources/application.yml": "spring:\n  datasource:\n    url: jdbc:h2:mem:prod_loss\n",
						"backend/src/main/resources/db/migration/common/V002__bad.sql": "DROP TABLE IF EXISTS inv_record;\n",
						"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java": `package com.gzw.supervision.runtime;
public class RuntimeStateController {
  Map<String,Object> parse(String raw) {
    try { return mapper.readValue(raw, Map.class); }
    catch (Exception ex) { return new LinkedHashMap<>(); }
  }
}
`,
					},
				}},
			},
		},
	}
	it := &store.Item{ID: "US-19", Kind: "Story", Title: "持久化红线拦截验证", PBC: "u-persist-risk"}
	ctxText := s.buildItemCodeReviewContext(riskyLedger, it)
	for _, want := range []string{
		"【静态数据持久化风险扫描（高危阻断门禁，共 3 项）】",
		DataRiskH2InMemory,
		DataRiskDestructiveDDL,
		DataRiskSilentDeserializationReturn,
		"changes_requested",
		"--- 代码摘录：backend/src/main/resources/application.yml ---",
	} {
		if !strings.Contains(ctxText, want) {
			t.Fatalf("buildItemCodeReviewContext 缺少静态风险提示 %q，实际：\n%s", want, ctxText)
		}
	}

	// 合规代码不得注入高危阻断告警段落
	cleanLedger := &itemStatusLedger{
		view: &store.View{
			PBC: "u-persist-clean",
			Versions: map[domain.Artifact][]domain.Version{
				domain.Code: {{
					T: domain.Code, V: "1.0.1", Source: domain.SourceManual,
					Files: map[string]string{
						"go.mod":  "module clean\n\ngo 1.24\n",
						"main.go": "package main\nfunc main() {}\n",
					},
				}},
			},
		},
	}
	cleanCtx := s.buildItemCodeReviewContext(cleanLedger, it)
	if strings.Contains(cleanCtx, "【静态数据持久化风险扫描") {
		t.Fatalf("合规代码不应注入静态风险告警段落，实际：\n%s", cleanCtx)
	}
}
