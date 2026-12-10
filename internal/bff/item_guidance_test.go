package bff

import (
	"context"
	"encoding/json"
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
	if !ansResp.PlanGenerated || ansResp.Guidance.Pipeline[2].Status != "done" || ansResp.Guidance.Pipeline[3].Status != "done" {
		t.Fatalf("澄清后自动生成方案应推进 Clarify 与 Plan 轨道：%+v", ansResp)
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
		if !strings.Contains(aiReviewInstruction, rule) {
			t.Fatalf("aiReviewInstruction 应包含评审核查要点 %s", rule)
		}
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
