package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// TestAIReworkEmptyDefaultJavaSeedsV5InsteadOfJavaStoryCode 验证 #IL7NPK：
// 当 PBC 的 AD 未指定语言（默认 Java V5）、仓内尚无代码且未上传 HTML 原型/Story 契约块时，
// 触发 AI 自动整改不会误闯 JavaStoryCode 报「缺少冻结的 HTML 原型」，而是自动播种企业标准 Java V5
// 骨架并进入常规 AI 编码自愈闭环，同时提示词显式禁引 lombok/springdoc/dapr-sdk。
func TestAIReworkEmptyDefaultJavaSeedsV5InsteadOfJavaStoryCode(t *testing.T) {
	inst := aiReworkCodingInstructionFor(unitStackJavaVue)
	for _, want := range []string{"mybatis-plus-spring-boot3-starter", "flyway-database-postgresql", "ArchUnit", "lombok", "springdoc"} {
		if !strings.Contains(inst, want) {
			t.Fatalf("Java AI 整改编码指令缺少离线依赖边界说明 %q", want)
		}
	}

	h := newHarness(t)
	ctx := t.Context()
	const unitID = "pbc-empty-v5"
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-v5", "name": "默认 V5 项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: "空树默认 V5 单元", Kind: "pbc", Proj: "p-v5",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.1", Source: domain.SourceManual, St: domain.StAccepted,
		MD: "# 架构设计\n管理常规业务单据，未指定开发语言与数据库。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactItemCreated, "BA", store.Item{
		ID: "US-01", Kind: "Story", Title: "新增业务单据说明", PBC: unitID,
		Accept: []string{"补充业务 README 说明"},
	}); err != nil {
		t.Fatal(err)
	}

	// 验证 wf.HasJavaStoryContractTrigger 对普通首次交付返回 false，不误闯 JavaStoryCode。
	facts, err := h.st.Load(ctx, unitID)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(unitID, facts)
	if err != nil {
		t.Fatal(err)
	}
	if wf.HasJavaStoryContractTrigger(wf.UnitInfo{ID: unitID, Kind: "pbc"}, "US-01", view) {
		t.Fatal("普通未带 i3-pbc-v5/v4/i3-java-list 契约块的首次交付不应触发 JavaStoryCode")
	}

	var sawV5PomInPrompt bool
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "mybatis-plus-spring-boot3-starter") || strings.Contains(m.Content, "pbc.yaml") {
				sawV5PomInPrompt = true
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-v5-rework", "model": "mock-coder",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "===FILE: README.md===\n# 空树默认 V5 单元\n已按 US-01 补充业务说明。\n===END_FILE===",
				},
			}},
			"usage": map[string]any{"total_tokens": 64},
		})
	}))
	defer mockLLM.Close()

	model, err := agentexec.NewChatModel(mockLLM.URL, "k", "mock-coder")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	prevHook := reworkPipeTestHook
	t.Cleanup(func() { reworkPipeTestHook = prevHook })
	reworkPipeTestHook = func(_ context.Context, _, _ string, _ domain.UnitKind, files map[string]string, _ *domain.ExecutionPlan) (wf.TestOut, error) {
		if strings.TrimSpace(files["backend/pom.xml"]) == "" || strings.TrimSpace(files["pbc.yaml"]) == "" {
			t.Fatalf("空树默认 Java 整改应已自动播种 V5 骨架，实际文件：%v", files)
		}
		return wf.TestOut{Pass: 4, Total: 4, Sandbox: "jdk21-maven-offline"}, nil
	}

	prevPoll, prevWait := aiReworkPollInterval, aiReworkWaitTimeout
	aiReworkPollInterval, aiReworkWaitTimeout = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { aiReworkPollInterval, aiReworkWaitTimeout = prevPoll, prevWait })

	h.bff.runAutonomousAIReworkLoopWithOpts(unitID, "US-01", "DA", "补充业务说明", 1, false)

	afterFacts, err := h.st.Load(ctx, unitID)
	if err != nil {
		t.Fatal(err)
	}
	afterView, err := store.Project(unitID, afterFacts)
	if err != nil {
		t.Fatal(err)
	}
	codeVer, ok := domain.LatestVersion(afterView.Versions, domain.Code)
	if !ok {
		t.Fatalf("AI 自动整改应落盘 V5 Java 代码草稿，notes=%+v", afterView.Items["US-01"].Notes)
	}
	if strings.TrimSpace(codeVer.Files["pbc.yaml"]) == "" || strings.TrimSpace(codeVer.Files["backend/pom.xml"]) == "" {
		t.Fatalf("整改落盘代码应包含企业标准 V5 骨架文件")
	}
	if !strings.Contains(codeVer.Files["README.md"], "已按 US-01 补充业务说明") {
		t.Fatalf("整改补丁未生效：%s", codeVer.Files["README.md"])
	}
	if !sawV5PomInPrompt {
		t.Fatal("AI 编码上下文应包含自动播种的 V5 工程上下文")
	}
}

// TestBaselineStackDetectsJavaVueRepoOverFrontendPackageJSON 验证 #IL7NPK：
// 包含 backend/pom.xml 与 frontend/package.json 的 Java V5 + Vue 3 仓库，
// baselineStack 必须识别为 Java（附 Spring Boot / MyBatis-Plus / Flyway / Vue 3），不能误判成 Node。
func TestBaselineStackDetectsJavaVueRepoOverFrontendPackageJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.EscapedPath()
		switch {
		case strings.Contains(raw, "backend%2Fpom.xml") || strings.Contains(r.URL.Path, "backend/pom.xml"):
			_, _ = w.Write([]byte(`<project><dependencies>
				<dependency><artifactId>spring-boot-starter-web</artifactId></dependency>
				<dependency><artifactId>mybatis-plus-spring-boot3-starter</artifactId></dependency>
				<dependency><artifactId>flyway-core</artifactId></dependency>
			</dependencies></project>`))
		case strings.Contains(raw, "frontend%2Fpackage.json") || strings.Contains(r.URL.Path, "frontend/package.json"):
			_, _ = w.Write([]byte(`{"dependencies":{"vue":"3.5.13"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevClient := scmHTTPClient
	scmHTTPClient = srv.Client()
	t.Cleanup(func() { scmHTTPClient = prevClient })

	h := newHarness(t)
	ref := scm.Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "org/pbc-v5"}
	tree := scm.TreeResult{Paths: []string{
		"pbc.yaml",
		"backend/pom.xml",
		"backend/src/main/java/pbc/Application.java",
		"frontend/package.json",
		"frontend/src/App.vue",
	}}
	stack, testRes, err := h.bff.baselineStack(t.Context(), ref, "abc123", tree, true)
	if err != nil {
		t.Fatalf("baselineStack 失败：%v", err)
	}
	if stack.Language != "Java" {
		t.Fatalf("Java+Vue 仓库应识别为 Java 而非 %q", stack.Language)
	}
	for _, want := range []string{"Spring Boot", "MyBatis-Plus", "Flyway", "Vue 3"} {
		if !slices.Contains(stack.Frameworks, want) {
			t.Fatalf("Java+Vue 框架列表缺少 %q，实际：%v", want, stack.Frameworks)
		}
	}
	if testRes.Command != "mvn test" {
		t.Fatalf("Java Maven 仓库测试命令应为 mvn test，实际：%q", testRes.Command)
	}
}
