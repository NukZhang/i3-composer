package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestParseAIFilePatches(t *testing.T) {
	raw := "说明省略\n===FILE: backend/src/main/java/com/gzw/supervision/urge/UrgeController.java===\n```java\npackage com.gzw.supervision.urge;\npublic class UrgeController {}\n```\n===END_FILE===\n===FILE: backend/src/main/resources/db/migration/common/V002__urge.sql===\nCREATE TABLE invest_urge_log (id BIGINT PRIMARY KEY);\n===END_FILE===\n"
	got, err := parseAIFilePatches(raw)
	if err != nil {
		t.Fatalf("parseAIFilePatches failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 files, got %d: %+v", len(got), got)
	}
	if strings.Contains(got["backend/src/main/java/com/gzw/supervision/urge/UrgeController.java"], "```") {
		t.Fatalf("markdown fences should be stripped: %q", got["backend/src/main/java/com/gzw/supervision/urge/UrgeController.java"])
	}
	if _, err := parseAIFilePatches("===FILE: ../secret.txt===\nboom\n===END_FILE==="); err == nil {
		t.Fatal("expected path traversal rejection")
	}
}

func TestApplyAIReworkPatchesPreservesBaseline(t *testing.T) {
	const v001 = "backend/src/main/resources/db/migration/common/V001__init_schema.sql"
	base := map[string]string{
		"backend/pom.xml":     "<project>orig</project>",
		"frontend/index.html": "<html>proto</html>",
		v001:                  "CREATE TABLE IF NOT EXISTS sys_enterprise (id VARCHAR(64) PRIMARY KEY, code VARCHAR(64));\nCREATE TABLE IF NOT EXISTS sys_user (id VARCHAR(64) PRIMARY KEY);\n",
	}
	patches := map[string]string{
		"backend/pom.xml":     "<project>bad</project>",
		"frontend/index.html": "<html>clobbered</html>",
		v001:                  "CREATE TABLE IF NOT EXISTS sys_enterprise (id VARCHAR(64) PRIMARY KEY);\nCREATE TABLE IF NOT EXISTS invest_urge_log (id VARCHAR(64) PRIMARY KEY);\n",
		"backend/src/main/java/com/gzw/supervision/invest/UrgeController.java": "class UrgeController {}",
	}
	got, applied := applyAIReworkPatches(base, base, patches)
	if got["backend/pom.xml"] != base["backend/pom.xml"] {
		t.Fatalf("pom.xml should be protected, got %q", got["backend/pom.xml"])
	}
	if got["frontend/index.html"] != base["frontend/index.html"] {
		t.Fatalf("frontend/index.html should be protected, got %q", got["frontend/index.html"])
	}
	if got[v001] != base[v001] {
		t.Fatalf("V001__init_schema.sql should preserve the historical bytes, got:\n%s", got[v001])
	}
	if len(applied) != 1 {
		t.Fatalf("expected only the new controller, got %v", applied)
	}
}

// TestAutonomousAIReworkMultiRoundUntilPass 回归完整自治闭环（#IL1Y9D）：
// 触发一次 ai_rework 后：
//   - 第 1 轮 AI 改代码落草稿（SourceAIRework）→ 自动启动交付流水线 → 自动 AI 复审仍提示「需修改」；
//   - 系统不放行 STEP 5，自动进入第 2 轮 AI 改代码 → 重跑交付 → 自动 AI 复审返回「通过」；
//   - 评审通过后立即收敛结束，STEP 4=done、STEP 5=waiting（Kind=tag）。
func TestAutonomousAIReworkMultiRoundUntilPass(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
	})

	var (
		mu          sync.Mutex
		codingRound int
		reviewRound int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			}
		}
		var reply string
		mu.Lock()
		if strings.Contains(sys, "自动代码评审专家") {
			reviewRound++
			if reviewRound == 1 {
				reply = "## 1. 评审结论\n结论：需修改。催办接口缺少 24 小时幂等校验。\n## 2. 建议\n补充幂等判断与单测。"
			} else {
				reply = "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）。已补齐催办持久化与 24h 幂等校验。\n## 2. 核查结果\n全部通过。"
			}
		} else {
			codingRound++
			reply = fmt.Sprintf("===FILE: backend/src/main/java/com/gzw/supervision/urge/UrgeService.java===\npackage com.gzw.supervision.urge;\npublic class UrgeService { public int round() { return %d; } }\n===END_FILE===", codingRound)
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-auto-rework",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
			}},
			"usage": map[string]any{"total_tokens": 180},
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
		"id": "p-auto", "name": "AI 自治整改测试项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "pbc-auto", Name: "自治整改单元", Kind: "pbc", Proj: "p-auto",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc-auto", store.FactItemCreated, "BA", store.Item{
		ID: "US-10", Kind: "Story", Title: "异常预警与超时催办看板", PBC: "pbc-auto",
		Accept:   []string{"当点击催办时，则应落库并 24h 幂等返回"},
		Data:     []string{"invest_urge_log"},
		AcceptBy: "BA", ComplyBy: "SA",
		Steps: []store.Step{
			{K: "gen", N: "生成源码"}, {K: "conv", N: "收敛过期"}, {K: "commit", N: "原子提交"},
			{K: "test", N: "测试"}, {K: "build", N: "构建产物"}, {K: "tag", N: "打 tag 进池", Human: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc-auto", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-10 18:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc main() {}\n"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc-auto", store.FactItemBlocked, "BA", map[string]any{
		"id": "US-10", "reason": "初审不通过：需按 AD 整改", "by": "BA",
	}); err != nil {
		t.Fatal(err)
	}

	// 后台模拟 Dapr workflow 收到 item.run.started 后快速推进完成机器 5 步并落 item.waiting。
	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(15 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), "pbc-auto")
				if err != nil {
					continue
				}
				v, err := store.Project("pbc-auto", facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items["US-10"]; it != nil && it.Run == "running" {
					for step := 0; step < 5; step++ {
						_, _ = h.st.Append(context.Background(), "pbc-auto", store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": "US-10", "step": step, "at": "12-10 18:45",
						})
					}
					_, _ = h.st.Append(context.Background(), "pbc-auto", store.FactItemWaiting, "i3-pipeline", map[string]any{
						"id": "US-10",
					})
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(pbc, itemID, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	resp, out := h.do(t, http.MethodPost, "/api/items/US-10/assist?pbc=pbc-auto", map[string]any{
		"action": "ai_rework",
		"text":   "请按 AD 真实要求改代码直到评审通过",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_rework start failed: %d %+v", resp.StatusCode, out)
	}
	if started, _ := out["aiReworkStarted"].(bool); !started {
		t.Fatalf("expected aiReworkStarted=true, got %+v", out)
	}

	select {
	case res := <-doneCh:
		if res.err != nil {
			t.Fatalf("autonomous rework failed: %v", res.err)
		}
		if res.verdict != "pass" || res.rounds != 2 {
			t.Fatalf("expected pass in 2 rounds, got verdict=%q rounds=%d", res.verdict, res.rounds)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for autonomous AI rework loop")
	}

	// 核对最终账本：两轮均产出了 SourceAIRework 新代码版本，最终指导进入 tag 放行态
	facts, err := h.st.Load(t.Context(), "pbc-auto")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project("pbc-auto", facts)
	if err != nil {
		t.Fatal(err)
	}
	codes := v.Versions[domain.Code]
	if len(codes) < 3 {
		t.Fatalf("expected at least 3 code versions (initial + 2 AI rework rounds), got %d", len(codes))
	}
	latestCode := codes[len(codes)-1]
	if latestCode.Source != domain.SourceAIRework {
		t.Fatalf("expected latest code source=%q, got %q", domain.SourceAIRework, latestCode.Source)
	}
	if !strings.Contains(latestCode.Files["backend/src/main/java/com/gzw/supervision/urge/UrgeService.java"], "return 2;") {
		t.Fatalf("expected round 2 code patch in latest version, got %+v", latestCode.Files)
	}

	getResp, getRaw := h.do(t, http.MethodGet, "/api/items/US-10?pbc=pbc-auto", nil, RoleBA)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("get item failed: %d", getResp.StatusCode)
	}
	gb, _ := json.Marshal(getRaw["guidance"])
	var g domain.ItemGuidance
	if err := json.Unmarshal(gb, &g); err != nil {
		t.Fatal(err)
	}
	if g.ReworkRunning || g.ReviewVerdict != "pass" || g.PendingDecision == nil || g.PendingDecision.Kind != "tag" {
		t.Fatalf("expected final state passed & unlocked for tag, got %+v", g)
	}
}

func TestAIReworkInstructionDeclaresPrewarmedDriversAndDaprStateStore(t *testing.T) {
	javaInst := aiReworkCodingInstructionFor(unitStackJavaVue)
	for _, token := range []string{
		"/app/toolchains/m2",
		"mysql-connector-j",
		"postgresql",
		"sqlite-jdbc",
		"spring-boot-starter-data-redis",
		"Dapr State Store HTTP API",
		"/v1.0/state/",
	} {
		if !strings.Contains(javaInst, token) {
			t.Fatalf("Java+Vue aiReworkCodingInstructionFor 缺少预期声明 %q", token)
		}
	}

	goInst := aiReworkCodingInstructionFor(unitStackGo)
	tsInst := aiReworkCodingInstructionFor(unitStackTypeScript)
	for _, bad := range []string{"Spring Boot", "backend/pom.xml", "V001__init_schema.sql", "TransactionTemplate", "InvestController", "DM8"} {
		if strings.Contains(goInst, bad) {
			t.Fatalf("Go aiReworkCodingInstructionFor 不得包含 %q", bad)
		}
		if strings.Contains(tsInst, bad) {
			t.Fatalf("TypeScript aiReworkCodingInstructionFor 不得包含 %q", bad)
		}
	}
	for _, want := range []string{"go.mod", "internal/*", "go test"} {
		if !strings.Contains(goInst, want) {
			t.Fatalf("Go aiReworkCodingInstructionFor 缺少 %q", want)
		}
	}
	for _, want := range []string{"package.json", "tsconfig.json", "node --test"} {
		if !strings.Contains(tsInst, want) {
			t.Fatalf("TypeScript aiReworkCodingInstructionFor 缺少 %q", want)
		}
	}
}

func TestApplyAIReworkPatchesForStackGoAndTS(t *testing.T) {
	goBase := map[string]string{
		"go.mod":                    "module pbc02-project-review\n\ngo 1.24\n",
		"internal/server/server.go": "package server\n",
	}
	goPatches := map[string]string{
		"go.mod":                    "module tampered\nrequire evil.example/x v1.0.0\n",
		"internal/server/server.go": "package server\nfunc Filter() {}\n",
	}
	goGot, goApplied := applyAIReworkPatchesForStack(unitStackGo, goBase, goBase, goPatches)
	if goGot["go.mod"] != goBase["go.mod"] {
		t.Fatalf("Go 栈应保护 go.mod，实际：%q", goGot["go.mod"])
	}
	if !strings.Contains(goGot["internal/server/server.go"], "func Filter()") || len(goApplied) != 1 {
		t.Fatalf("Go 业务文件补丁应生效，got=%v applied=%v", goGot, goApplied)
	}

	tsBase := map[string]string{
		"package.json":  `{"type":"module"}`,
		"tsconfig.json": `{"compilerOptions":{}}`,
		"src/main.ts":   "export const ok = true;\n",
	}
	tsPatches := map[string]string{
		"package.json":  `{"dependencies":{"left-pad":"1.0.0"}}`,
		"tsconfig.json": `{"bad":true}`,
		"src/main.ts":   "export const ok = 2;\n",
	}
	tsGot, tsApplied := applyAIReworkPatchesForStack(unitStackTypeScript, tsBase, tsBase, tsPatches)
	if tsGot["package.json"] != tsBase["package.json"] || tsGot["tsconfig.json"] != tsBase["tsconfig.json"] {
		t.Fatalf("TypeScript 栈应保护 package.json 与 tsconfig.json，实际：%v", tsGot)
	}
	if !strings.Contains(tsGot["src/main.ts"], "ok = 2") || len(tsApplied) != 1 {
		t.Fatalf("TypeScript 业务补丁应生效，got=%v applied=%v", tsGot, tsApplied)
	}
}

func TestBuildAIReworkCodingPromptGoIncludesLongInternalFiles(t *testing.T) {
	h := newHarness(t)
	it := &store.Item{
		ID: "US-07", PBC: "pbc02-project-review", Title: "评审列表三态筛选", Kind: "Story",
		Accept: []string{"按 reviewStatus 参数筛选 pending/approved/rejected"},
	}
	pad := strings.Repeat("// filler\nfunc padFn() {}\n", 180)
	baseFiles := map[string]string{
		"go.mod":                    "module pbc02-project-review\n\ngo 1.24\n",
		"go.sum":                    strings.Repeat("x v1.0.0 h1:abc=\n", 80),
		"main.go":                   "package main\nfunc main() {}\n",
		"internal/server/server.go": "package server\n" + pad + "\nfunc filterReviewStatus() string { return \"reviewStatus\" }\n",
		"internal/store/store.go":   "package store\n" + pad + "\nfunc queryByReviewStatus() string { return \"pending\" }\n",
	}
	ledger := &itemStatusLedger{
		view: &store.View{
			Items: map[string]*store.Item{"US-07": it},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{T: domain.AD, V: "1.0.0", MD: "# AD\nGo 1.24 单模块服务 + Dapr State Store"}},
			},
		},
	}
	prompt := h.bff.buildAIReworkCodingPrompt(ledger, it, baseFiles, "", "")
	for _, want := range []string{
		"识别工程技术栈：go",
		"--- 现有文件：go.mod ---",
		"--- 现有文件：internal/server/server.go ---",
		"--- 现有文件：internal/store/store.go ---",
		"filterReviewStatus",
		"queryByReviewStatus",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("Go 自动整改提示词缺少 %q", want)
		}
	}
	if strings.Contains(prompt, "--- 现有文件：go.sum ---") {
		t.Fatalf("Go 自动整改提示词应跳过锁文件 go.sum")
	}
}

func TestExtractBuildErrorLinesGoCompilerAndTestFailures(t *testing.T) {
	raw := strings.Join([]string{
		"=== RUN   TestHealth",
		"--- PASS: TestHealth (0.00s)",
		"ok\tpbc/internal/health\t0.002s",
		"FAIL\tpbc/cmd/service [build failed]",
		"FAIL\tpbc/internal/api [build failed]",
		"FAIL\tpbc/internal/handler [build failed]",
		"FAIL\tpbc/internal/router [build failed]",
		"FAIL\tpbc/internal/worker [build failed]",
		"FAIL\tpbc/internal/job [build failed]",
		"FAIL\tpbc/internal/report [build failed]",
		"FAIL\tpbc/internal/export [build failed]",
		"# pbc/internal/auth",
		"internal/auth/auth.go:42:12: undefined: Foo",
		"--- FAIL: TestAuthFilter (0.01s)",
		"    auth_test.go:28: expected status 200, got 401",
		"panic: nil pointer dereference",
	}, "\n")

	got := extractBuildErrorLines(raw)
	idxPkg := strings.Index(got, "# pbc/internal/auth")
	idxCompile := strings.Index(got, "internal/auth/auth.go:42:12: undefined: Foo")
	idxFail := strings.Index(got, "--- FAIL: TestAuthFilter")
	idxAssert := strings.Index(got, "auth_test.go:28: expected status 200, got 401")
	idxPanic := strings.Index(got, "panic: nil pointer dereference")
	idxBuildFailed := strings.Index(got, "FAIL\tpbc/cmd/service [build failed]")
	if idxPkg < 0 || idxCompile < 0 || idxFail < 0 || idxAssert < 0 || idxPanic < 0 || idxBuildFailed < 0 {
		t.Fatalf("缺少关键诊断行，实际输出：\n%s", got)
	}
	if !(idxCompile < idxFail && idxFail < idxBuildFailed) {
		t.Fatalf("优先级排序错误：编译错误应置顶，单测断言次之，[build failed] 折叠放末尾：\n%s", got)
	}
	if !strings.Contains(got, "另有 3 个下游包因依赖编译失败跳过") {
		t.Fatalf("期望折叠多余 [build failed] 下游包，实际输出：\n%s", got)
	}
	if strings.Contains(got, "FAIL\tpbc/internal/export [build failed]") {
		t.Fatalf("超过 5 条的 [build failed] 不应展开：\n%s", got)
	}

	// 验证 TypeScript 与 Java 编译/断言提取优先级。
	tsRaw := "npm run build\nsrc/service.ts(18,5): error TS2322: Type 'string' is not assignable to type 'number'.\nnot ok 1 - should filter items"
	tsGot := extractBuildErrorLines(tsRaw)
	if strings.Index(tsGot, "src/service.ts(18,5): error TS2322") < 0 || strings.Index(tsGot, "not ok 1") < 0 ||
		strings.Index(tsGot, "src/service.ts(18,5): error TS2322") > strings.Index(tsGot, "not ok 1") {
		t.Fatalf("TypeScript 报错优先级不正确：\n%s", tsGot)
	}

	javaRaw := strings.Join([]string{
		"[INFO] Running com.example.DemoTest",
		"[ERROR]   DemoTest.testCreate:45 Status expected:<200> but was:<404>",
		"[ERROR] COMPILATION ERROR :",
		"[ERROR] /work/src/main/java/Foo.java:[15,20] cannot find symbol",
		"  symbol:   variable bar",
		"Caused by: org.h2.jdbc.JdbcSQLSyntaxErrorException: Column \"X\" not found",
		"[ERROR] -> [Help 1]",
	}, "\n")
	javaGot := extractBuildErrorLines(javaRaw)
	if strings.Contains(javaGot, "[Help 1]") || strings.Contains(javaGot, "[INFO]") {
		t.Fatalf("Java 报错应过滤 [INFO] 与 Maven Help 噪声：\n%s", javaGot)
	}
	if strings.Index(javaGot, "Foo.java:[15,20]") > strings.Index(javaGot, "Status expected:<200>") {
		t.Fatalf("Java 编译错误应排在断言失败前：\n%s", javaGot)
	}
}

func TestAIReworkToolLoopEditAndSelfHeal(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	prevTestHook := reworkPipeTestHook
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
		reworkPipeTestHook = prevTestHook
	})

	var (
		mu              sync.Mutex
		toolStep        int
		pipeTestCalls   int
		observedToolRes []string
		reviewCalled    int
	)

	// 模拟真实沙箱：第 1 次含语法/未定义符号返回多包 [build failed] + 精确 file.go:line:col，修复后绿灯通过。
	reworkPipeTestHook = func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error) {
		mu.Lock()
		pipeTestCalls++
		mu.Unlock()
		authSrc := files["internal/auth/auth.go"]
		if strings.Contains(authSrc, "undefinedSymbol()") {
			out := strings.Join([]string{
				"FAIL\tpbc-tool/cmd/app [build failed]",
				"FAIL\tpbc-tool/internal/api [build failed]",
				"# pbc-tool/internal/auth",
				"internal/auth/auth.go:4:9: undefined: undefinedSymbol",
			}, "\n")
			return wf.TestOut{Pass: 0, Total: 0, Output: out}, fmt.Errorf("go test 失败：%s", out)
		}
		if strings.Contains(authSrc, `return "approved"`) {
			return wf.TestOut{Pass: 3, Total: 3, Passed: []string{"TestAuth", "TestFilter", "TestHealth"}}, nil
		}
		return wf.TestOut{Pass: 1, Total: 2, Failures: []string{"TestAuth"}, Output: "--- FAIL: TestAuth (0.00s)\n    auth_test.go:10: expected approved, got pending"}, fmt.Errorf("go test 失败")
	}

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role       string `json:"role"`
				Content    string `json:"content"`
				ToolCallID string `json:"tool_call_id"`
			} `json:"messages"`
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			}
		}

		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(sys, "自动代码评审专家") {
			mu.Lock()
			reviewCalled++
			mu.Unlock()
			reply := "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag）。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"已修复状态返回并通过全部单测\"} -->"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chatcmpl-review", "model": "deepseek-v4.1-flash",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": reply},
				}},
				"usage": map[string]any{"total_tokens": 120},
			})
			return
		}

		mu.Lock()
		toolStep++
		step := toolStep
		if len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "tool" {
			observedToolRes = append(observedToolRes, req.Messages[len(req.Messages)-1].Content)
		}
		mu.Unlock()

		var choice map[string]any
		switch step {
		case 1:
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "call_1", "type": "function",
						"function": map[string]any{
							"name":      "read_file_lines",
							"arguments": `{"path":"internal/auth/auth.go","start_line":1,"end_line":50}`,
						},
					}},
				},
			}
		case 2:
			// 第 1 次故意引入未定义符号编译错误。
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "call_2", "type": "function",
						"function": map[string]any{
							"name":      "edit_file",
							"arguments": `{"path":"internal/auth/auth.go","old_string":"return \"pending\"","new_string":"return undefinedSymbol()"}`,
						},
					}},
				},
			}
		case 3:
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "call_3", "type": "function",
						"function": map[string]any{
							"name":      "run_tests",
							"arguments": `{}`,
						},
					}},
				},
			}
		case 4:
			// 看到真实 file.go:line:col 报错后精准修复。
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "call_4", "type": "function",
						"function": map[string]any{
							"name":      "edit_file",
							"arguments": `{"path":"internal/auth/auth.go","old_string":"return undefinedSymbol()","new_string":"return \"approved\""}`,
						},
					}},
				},
			}
		case 5:
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "call_5", "type": "function",
						"function": map[string]any{
							"name":      "run_tests",
							"arguments": `{}`,
						},
					}},
				},
			}
		default:
			choice = map[string]any{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "已局部修复 internal/auth/auth.go 并通过 3/3 沙箱测试。",
				},
			}
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      fmt.Sprintf("chatcmpl-tool-%d", step),
			"model":   "deepseek-v4.1-flash",
			"choices": []map[string]any{choice},
			"usage":   map[string]any{"total_tokens": 90},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{"id": "p-tool", "name": "Tool自愈测试"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{ID: "pbc-tool", Name: "Tool单元", Kind: "pbc", Proj: "p-tool"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc-tool", store.FactItemCreated, "BA", store.Item{
		ID: "US-20", Kind: "Story", Title: "审批状态修复", PBC: "pbc-tool",
		Accept: []string{"审批通过时应返回 approved"}, AcceptBy: "BA", ComplyBy: "SA",
		Steps: []store.Step{
			{K: "gen", N: "生成源码"}, {K: "conv", N: "收敛过期"}, {K: "commit", N: "原子提交"},
			{K: "test", N: "测试"}, {K: "build", N: "构建产物"}, {K: "tag", N: "打 tag 进池", Human: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc-tool", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-11 10:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{
			"go.mod":                "module pbc-tool\n\ngo 1.24\n",
			"main.go":               "package main\nfunc main() {}\n",
			"internal/auth/auth.go": "package auth\n\nfunc Status() string {\n\treturn \"pending\"\n}\n",
		},
	}); err != nil {
		t.Fatal(err)
	}
	// 写入结构化 AI 评审阻塞项
	if _, err := h.st.Append(t.Context(), "pbc-tool", store.FactItemNote, "ai:deepseek", store.ItemNote{
		ID: "US-20", Kind: "ai", Action: "ai_review", Stage: "review",
		Text: "## 1. 评审结论\n结论：需修改。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"Status 返回值未更新为 approved\",\"blockers\":[{\"id\":\"B1\",\"file\":\"internal/auth/auth.go\",\"symbol\":\"Status\",\"lines\":\"3-5\",\"fix\":\"将返回值改为 approved\",\"verify\":\"go test ./...\"}]} -->",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "pbc-tool", store.FactItemBlocked, "BA", map[string]any{"id": "US-20", "reason": "需修复 Status", "by": "BA"}); err != nil {
		t.Fatal(err)
	}

	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(15 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), "pbc-tool")
				if err != nil {
					continue
				}
				v, err := store.Project("pbc-tool", facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items["US-20"]; it != nil && it.Run == "running" {
					for step := 0; step < 5; step++ {
						_, _ = h.st.Append(context.Background(), "pbc-tool", store.FactItemStepDone, "i3-pipeline", map[string]any{"id": "US-20", "step": step, "at": "12-11 10:05"})
					}
					_, _ = h.st.Append(context.Background(), "pbc-tool", store.FactItemWaiting, "i3-pipeline", map[string]any{"id": "US-20"})
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(pbc, itemID, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	resp, _ := h.do(t, http.MethodPost, "/api/items/US-20/assist?pbc=pbc-tool", map[string]any{"action": "ai_rework"}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启动 ai_rework 失败: %d", resp.StatusCode)
	}

	select {
	case res := <-doneCh:
		if res.err != nil {
			t.Fatalf("Tool Calling 自愈失败: %v", res.err)
		}
		if res.verdict != "pass" || res.rounds != 1 {
			t.Fatalf("期望 1 轮闭环通过，实际 verdict=%q rounds=%d", res.verdict, res.rounds)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待 Tool Calling 自愈闭环超时")
	}

	mu.Lock()
	defer mu.Unlock()
	if pipeTestCalls != 2 {
		t.Fatalf("期望执行 2 次真实沙箱测试（1 次红灯自愈 + 1 次绿灯验证），实际 %d 次", pipeTestCalls)
	}
	if len(observedToolRes) < 5 {
		t.Fatalf("期望至少收到 5 次工具执行结果，实际 %d", len(observedToolRes))
	}
	if !strings.Contains(observedToolRes[0], "L0001: package auth") {
		t.Fatalf("read_file_lines 应带 L0001 行号前缀，实际：%s", observedToolRes[0])
	}
	if !strings.Contains(observedToolRes[2], "internal/auth/auth.go:4:9: undefined: undefinedSymbol") || !strings.Contains(observedToolRes[2], `"ok":false`) {
		t.Fatalf("首次 run_tests 应返回真实 file:line:col 报错 JSON，实际：%s", observedToolRes[2])
	}
	if !strings.Contains(observedToolRes[4], `"ok":true`) || !strings.Contains(observedToolRes[4], `"pass":3`) {
		t.Fatalf("第二次 run_tests 应返回绿灯 JSON，实际：%s", observedToolRes[4])
	}

	facts, err := h.st.Load(t.Context(), "pbc-tool")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project("pbc-tool", facts)
	if err != nil {
		t.Fatal(err)
	}
	codes := v.Versions[domain.Code]
	if len(codes) != 2 {
		t.Fatalf("期望仅落账 1 个新草稿版本（共 2 个版本），实际 %d", len(codes))
	}
	latest := codes[len(codes)-1]
	if latest.Source != domain.SourceAIRework {
		t.Fatalf("期望 SourceAIRework，实际 %q", latest.Source)
	}
	if !strings.Contains(latest.Files["internal/auth/auth.go"], `return "approved"`) {
		t.Fatalf("最终落账代码未包含修复内容：%q", latest.Files["internal/auth/auth.go"])
	}
	if latest.Files["go.mod"] != "module pbc-tool\n\ngo 1.24\n" || latest.Files["main.go"] != "package main\nfunc main() {}\n" {
		t.Fatalf("未修改文件应完整保留：%+v", latest.Files)
	}
}

func TestAIReworkPatchSearchReplaceAndShrinkGuard(t *testing.T) {
	prevTestHook := reworkPipeTestHook
	t.Cleanup(func() { reworkPipeTestHook = prevTestHook })

	// 构造一个 100 行的大文件以验证防缩水护栏与 ===PATCH=== 局部替换。
	var lines []string
	lines = append(lines, "package svc")
	for i := 1; i <= 95; i++ {
		lines = append(lines, fmt.Sprintf("// helper line %03d", i))
	}
	lines = append(lines, "func Status() string {", "\treturn \"pending\"", "}")
	bigOrig := strings.Join(lines, "\n") + "\n"

	baseFiles := map[string]string{
		"go.mod":              "module pbc-patch\n\ngo 1.24\n",
		"internal/svc/svc.go": bigOrig,
	}

	// 1) 直接验证 ===PATCH=== 局部替换生效且完整保留其余 95+ 行。
	patchRaw := "===PATCH: internal/svc/svc.go===\n<<<SEARCH\nfunc Status() string {\n\treturn \"pending\"\n}\n===\nfunc Status() string {\n\treturn \"approved\"\n}\n>>>REPLACE\n===END_PATCH===\n"
	parsed, err := reworkParseDualPatches(patchRaw)
	if err != nil {
		t.Fatalf("reworkParseDualPatches 失败: %v", err)
	}
	appliedMap, appliedPaths, err := reworkApplyPatchBlocks(unitStackGo, baseFiles, baseFiles, parsed)
	if err != nil {
		t.Fatalf("reworkApplyPatchBlocks 失败: %v", err)
	}
	if len(appliedPaths) != 1 || appliedPaths[0] != "internal/svc/svc.go" {
		t.Fatalf("期望仅修改 internal/svc/svc.go，实际 %v", appliedPaths)
	}
	if !strings.Contains(appliedMap["internal/svc/svc.go"], `return "approved"`) || reworkCountLines(appliedMap["internal/svc/svc.go"]) != reworkCountLines(bigOrig) {
		t.Fatalf("局部补丁应精确替换且保留所有未改动行")
	}

	// 2) 验证大文件全量覆写行数骤降 >40% 被防缩水护栏拒绝。
	shrinkRaw := "===FILE: internal/svc/svc.go===\npackage svc\nfunc Status() string { return \"approved\" }\n===END_FILE===\n"
	shrinkSet, err := reworkParseDualPatches(shrinkRaw)
	if err != nil {
		t.Fatalf("解析全文件补丁失败: %v", err)
	}
	if _, _, err := reworkApplyPatchBlocks(unitStackGo, baseFiles, baseFiles, shrinkSet); err == nil || !strings.Contains(err.Error(), "防缩水护栏拦截") {
		t.Fatalf("期望大文件骤降被防缩水护栏拦截，实际 err=%v", err)
	}

	// 3) 验证降级 4-trial 循环：
	//    Trial 1 遭遇 ErrOutputTruncated -> Trial 2 自动收窄范围并触发缩水拦截（不毒化 baseFiles）->
	//    Trial 3 使用 ===PATCH=== 仅局部替换并绿灯通过。
	var (
		mu             sync.Mutex
		trialCalls     int
		prompts        []string
		testedContents []string
	)
	reworkPipeTestHook = func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error) {
		mu.Lock()
		testedContents = append(testedContents, files["internal/svc/svc.go"])
		mu.Unlock()
		if strings.Contains(files["internal/svc/svc.go"], `return "approved"`) && reworkCountLines(files["internal/svc/svc.go"]) > 80 {
			return wf.TestOut{Pass: 2, Total: 2}, nil
		}
		return wf.TestOut{Output: "internal/svc/svc.go:97:1: test failed"}, fmt.Errorf("test failed")
	}

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		trialCalls++
		call := trialCalls
		for _, m := range req.Messages {
			if m.Role == "user" {
				prompts = append(prompts, m.Content)
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			// 模拟 max_tokens 截断（finish_reason == "length"）
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chatcmpl-trunc", "model": "deepseek-v4.1-flash",
				"choices": []map[string]any{{
					"finish_reason": "length",
					"message":       map[string]any{"role": "assistant", "content": "===FILE: internal/svc/svc.go===\npackage svc\n// truncated"},
				}},
				"usage": map[string]any{"total_tokens": 12288},
			})
		case 2:
			// 试图用缩水大文件覆写 -> 被护栏拦截
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chatcmpl-shrink", "model": "deepseek-v4.1-flash",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": shrinkRaw},
				}},
				"usage": map[string]any{"total_tokens": 120},
			})
		default:
			// 使用 ===PATCH=== 精准替换成功
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chatcmpl-patch-ok", "model": "deepseek-v4.1-flash",
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": patchRaw},
				}},
				"usage": map[string]any{"total_tokens": 150},
			})
		}
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	it := &store.Item{
		ID: "US-21", PBC: "pbc-patch", Title: "防毒化与补丁协议测试", Kind: "Story",
		Notes: []store.ItemNote{{
			Kind: "ai", Action: "ai_review",
			Text: "结论：需修改\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"blockers\":[{\"id\":\"B1\",\"file\":\"internal/svc/svc.go\",\"symbol\":\"Status\",\"lines\":\"97-99\",\"fix\":\"返回 approved\"},{\"id\":\"B2\",\"file\":\"internal/other/other.go\",\"fix\":\"次要项\"}]} -->",
		}},
	}
	ledger := &itemStatusLedger{
		view: &store.View{Items: map[string]*store.Item{"US-21": it}},
	}
	unit := store.Unit{ID: "pbc-patch", Kind: "pbc"}

	fb := h.bff.reworkRunFallbackPatchLoop(t.Context(), ledger, unit, it, unitStackGo, 1, baseFiles, nil, "", "", "", 0, "")
	if fb.AcceptedFiles == nil {
		t.Fatalf("期望第 3 次尝试局部补丁通过，实际失败：%s", fb.LastTestErr)
	}
	if baseFiles["internal/svc/svc.go"] != bigOrig {
		t.Fatalf("只读 baseFiles 不得被任何 trial 毒化修改")
	}
	if !strings.Contains(fb.AcceptedFiles["internal/svc/svc.go"], `return "approved"`) || reworkCountLines(fb.AcceptedFiles["internal/svc/svc.go"]) != reworkCountLines(bigOrig) {
		t.Fatalf("最终接受文件应保留原始全部代码并仅做局部替换")
	}
	if len(prompts) < 3 {
		t.Fatalf("期望 3 次提示词调用，实际 %d", len(prompts))
	}
	if !strings.Contains(prompts[1], "自动收窄范围") || strings.Contains(prompts[1], "[B2]") {
		t.Fatalf("ErrOutputTruncated 后下一轮应自动收窄到仅第 1 个 blocker，实际提示词：\n%s", prompts[1])
	}
	if !strings.Contains(prompts[2], "防缩水护栏拦截") {
		t.Fatalf("缩水被拦截后应向下一轮反馈护栏原因，实际提示词：\n%s", prompts[2])
	}
}

func TestAIReworkPassesExecutionPlanForTypeScript(t *testing.T) {
	prevTestHook := reworkPipeTestHook
	t.Cleanup(func() { reworkPipeTestHook = prevTestHook })

	wantPlan := domain.NodeExecutionPlan()
	var (
		mu            sync.Mutex
		capturedPlans []*domain.ExecutionPlan
	)
	reworkPipeTestHook = func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error) {
		mu.Lock()
		capturedPlans = append(capturedPlans, execPlan)
		mu.Unlock()
		if execPlan == nil {
			return wf.TestOut{}, fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
		}
		return wf.TestOut{Pass: 2, Total: 2}, nil
	}

	var callNum int
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callNum++
		w.Header().Set("Content-Type", "application/json")
		var choice map[string]any
		switch callNum {
		case 1:
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "ts_1", "type": "function",
						"function": map[string]any{
							"name":      "edit_file",
							"arguments": `{"path":"src/main.ts","old_string":"export const ready = false;","new_string":"export const ready = true;"}`,
						},
					}},
				},
			}
		case 2:
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "ts_2", "type": "function",
						"function": map[string]any{
							"name":      "run_tests",
							"arguments": `{}`,
						},
					}},
				},
			}
		default:
			choice = map[string]any{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "TS 修复并通过 node --test。",
				},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": fmt.Sprintf("chatcmpl-ts-%d", callNum), "model": "deepseek-v4.1-flash",
			"choices": []map[string]any{choice},
			"usage":   map[string]any{"total_tokens": 80},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	it := &store.Item{
		ID: "US-TS-1", PBC: "pbc-ts", Title: "TS 执行计划透传", Kind: "Story",
		SpecDelivery: &domain.SpecDelivery{Execution: &wantPlan},
	}
	ledger := &itemStatusLedger{
		view: &store.View{Items: map[string]*store.Item{"US-TS-1": it}},
	}
	baseFiles := map[string]string{
		"package.json":  `{"type":"module"}`,
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022"}}`,
		"src/main.ts":   "export const ready = false;\n",
	}
	unit := store.Unit{ID: "pbc-ts", Kind: "pbc"}
	execPlan := itemExecutionPlan(ledger.view, it)
	if execPlan == nil || *execPlan != wantPlan {
		t.Fatalf("itemExecutionPlan 未提取到 TS ExecutionPlan: %+v", execPlan)
	}

	res := h.bff.reworkRunAgentRound(t.Context(), ledger, unit, it, unitStackTypeScript, 1, baseFiles, execPlan, "")
	if res.AcceptedFiles == nil {
		t.Fatalf("TS Tool Calling 自愈应通过，实际失败：%s", res.LastTestErr)
	}
	if len(capturedPlans) == 0 || capturedPlans[0] == nil || *capturedPlans[0] != wantPlan {
		t.Fatalf("期望向 Pipe.Test 透传 NodeExecutionPlan，实际捕获：%+v", capturedPlans)
	}
}

func TestAIReworkStopsImmediatelyOnNeedsVerification(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	prevTestHook := reworkPipeTestHook
	aiReworkPollInterval = 10 * time.Millisecond
	reworkPipeTestHook = nil
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
		reworkPipeTestHook = prevTestHook
	})

	var (
		mu          sync.Mutex
		codingCalls int
		reviewCalls int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			}
		}
		mu.Lock()
		var reply string
		if strings.Contains(sys, "自动代码评审专家") {
			reviewCalls++
			reply = "## 1. 评审结论\n结论：判不了。\n<!-- i3-review-json {\"verdict\":\"needs_verification\",\"summary\":\"缺少外部依赖运行时凭证，需人工核查\"} -->"
		} else {
			codingCalls++
			reply = "===FILE: main.go===\npackage main\nfunc main() { _ = 1 }\n===END_FILE==="
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-nv", "model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
			}},
			"usage": map[string]any{"total_tokens": 100},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	_, _ = h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{"id": "p-nv", "name": "收敛测试"})
	_, _ = h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{ID: "pbc-nv", Name: "收敛单元", Kind: "pbc", Proj: "p-nv"})
	_, _ = h.st.Append(t.Context(), "pbc-nv", store.FactItemCreated, "BA", store.Item{
		ID: "US-30", Kind: "Story", Title: "待人工复核立即收敛", PBC: "pbc-nv",
		Accept: []string{"验证外部回调"}, AcceptBy: "BA", ComplyBy: "SA",
		Steps: []store.Step{
			{K: "gen", N: "生成源码"}, {K: "conv", N: "收敛过期"}, {K: "commit", N: "原子提交"},
			{K: "test", N: "测试"}, {K: "build", N: "构建产物"}, {K: "tag", N: "打 tag 进池", Human: true},
		},
	})
	_, _ = h.st.Append(t.Context(), "pbc-nv", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-11 10:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc main() {}\n"},
	})
	_, _ = h.st.Append(t.Context(), "pbc-nv", store.FactItemBlocked, "BA", map[string]any{"id": "US-30", "reason": "初审打回", "by": "BA"})

	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(15 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), "pbc-nv")
				if err != nil {
					continue
				}
				v, err := store.Project("pbc-nv", facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items["US-30"]; it != nil && it.Run == "running" {
					for step := 0; step < 5; step++ {
						_, _ = h.st.Append(context.Background(), "pbc-nv", store.FactItemStepDone, "i3-pipeline", map[string]any{"id": "US-30", "step": step, "at": "12-11 10:05"})
					}
					_, _ = h.st.Append(context.Background(), "pbc-nv", store.FactItemWaiting, "i3-pipeline", map[string]any{"id": "US-30"})
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(pbc, itemID, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	resp, _ := h.do(t, http.MethodPost, "/api/items/US-30/assist?pbc=pbc-nv", map[string]any{"action": "ai_rework"}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启动 ai_rework 失败: %d", resp.StatusCode)
	}

	select {
	case res := <-doneCh:
		if res.err != nil {
			t.Fatalf("unexpected err: %v", res.err)
		}
		if res.verdict != "needs_verification" || res.rounds != 1 {
			t.Fatalf("needs_verification 应在 1 轮后立即停止，实际 verdict=%q rounds=%d", res.verdict, res.rounds)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("超时未收敛")
	}

	facts, _ := h.st.Load(t.Context(), "pbc-nv")
	v, _ := store.Project("pbc-nv", facts)
	it := v.Items["US-30"]
	foundStopNote := false
	for _, n := range it.Notes {
		if n.Action == "ai_rework_limit" && strings.Contains(n.Text, "人工复核") {
			foundStopNote = true
		}
	}
	if !foundStopNote {
		t.Fatalf("缺少交由人工复核的说明 note，实际 notes=%+v", it.Notes)
	}
}

func TestAIReworkServerVerifyRejectsUnverifiedClaimAndNoMisleadingErrorText(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	prevTestHook := reworkPipeTestHook
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
		reworkPipeTestHook = prevTestHook
	})

	var serverVerifyCalls int
	reworkPipeTestHook = func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error) {
		serverVerifyCalls++
		return wf.TestOut{Output: "# pbc-unv\nmain.go:3:1: syntax error"}, fmt.Errorf("go test 失败")
	}

	var calls int
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		var choice map[string]any
		switch calls {
		case 1:
			// 模型只调 edit_file 却跳过 run_tests，企图口头声称通过！
			choice = map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id": "u_1", "type": "function",
						"function": map[string]any{
							"name":      "edit_file",
							"arguments": `{"path":"main.go","old_string":"func main() {}","new_string":"func main() { broken("}`,
						},
					}},
				},
			}
		case 2:
			choice = map[string]any{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "已全部修复并通过测试。"},
			}
		default:
			choice = map[string]any{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "===FILE: main.go===\npackage main\nfunc main() { stillBroken(\n===END_FILE==="},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": fmt.Sprintf("chatcmpl-unv-%d", calls), "model": "deepseek-v4.1-flash",
			"choices": []map[string]any{choice},
			"usage":   map[string]any{"total_tokens": 50},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	_, _ = h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{"id": "p-unv", "name": "复核拦截测试"})
	_, _ = h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{ID: "pbc-unv", Name: "复核单元", Kind: "pbc", Proj: "p-unv"})
	_, _ = h.st.Append(t.Context(), "pbc-unv", store.FactItemCreated, "BA", store.Item{
		ID: "US-40", Kind: "Story", Title: "服务端复测兜底", PBC: "pbc-unv",
		Accept: []string{"编译通过"}, AcceptBy: "BA", ComplyBy: "SA",
	})
	_, _ = h.st.Append(t.Context(), "pbc-unv", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-11 10:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"go.mod": "module pbc-unv\n\ngo 1.24\n", "main.go": "package main\nfunc main() {}\n"},
	})

	doneCh := make(chan error, 1)
	onAIReworkDone = func(pbc, itemID, finalVerdict string, rounds int, err error) {
		doneCh <- err
	}

	resp, _ := h.do(t, http.MethodPost, "/api/items/US-40/assist?pbc=pbc-unv", map[string]any{"action": "ai_rework"}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启动 ai_rework 失败: %d", resp.StatusCode)
	}
	select {
	case err := <-doneCh:
		if err == nil {
			t.Fatal("期望编译失败时拒绝落草稿")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待超时")
	}

	if serverVerifyCalls == 0 {
		t.Fatal("服务端必须亲自复测未调用 run_tests 的模型产出")
	}
	facts, _ := h.st.Load(t.Context(), "pbc-unv")
	v, _ := store.Project("pbc-unv", facts)
	if len(v.Versions[domain.Code]) != 1 {
		t.Fatalf("未通过测试时不得写入新草稿，实际版本数=%d", len(v.Versions[domain.Code]))
	}
	var errNote string
	for _, n := range v.Items["US-40"].Notes {
		if n.Action == "ai_rework_error" {
			errNote = n.Text
		}
	}
	if !strings.Contains(errNote, "未写入新草稿，原提交代码保持完好不受影响") || strings.Contains(errNote, "已保留现场") {
		t.Fatalf("失败文案应明确提示未写入新草稿且原代码完好，并去除误导性的「已保留现场」，实际：%q", errNote)
	}
}

func TestAIReworkWorkspaceToolsAndRollbackGuards(t *testing.T) {
	var bigLines []string
	bigLines = append(bigLines, "package svc")
	for i := 1; i <= 85; i++ {
		bigLines = append(bigLines, fmt.Sprintf("var line%03d = %d", i, i))
	}
	bigLines = append(bigLines, "func Dup() { _ = 1 }", "func Dup2() { _ = 1 }")
	bigSrc := strings.Join(bigLines, "\n") + "\n"

	base := map[string]string{
		"go.mod":              "module demo\n\ngo 1.24\n",
		"internal/svc/svc.go": bigSrc,
	}
	ws := reworkNewWorkspace(nil, "pbc-ws", "US-99", domain.KindPBC, unitStackGo, 1, base, nil)

	// 1) list_files + prefix
	listOut, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{Name: "list_files", Arguments: `{"prefix":"internal/"}`})
	if err != nil || !strings.Contains(listOut, `"internal/svc/svc.go"`) || strings.Contains(listOut, `"go.mod"`) {
		t.Fatalf("list_files 前缀过滤异常: err=%v out=%s", err, listOut)
	}

	// 2) search_code 大小写不敏感
	searchOut, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{Name: "search_code", Arguments: `{"query":"dup","path_prefix":"internal/"}`})
	if err != nil || !strings.Contains(searchOut, "internal/svc/svc.go:87:") {
		t.Fatalf("search_code 未命中预期行: err=%v out=%s", err, searchOut)
	}

	// 3) edit_file：受保护文件拦截、0 次匹配附近行提示、多次匹配行号提示
	if _, err := ws.toolEditFile("go.mod", "module demo", "module evil"); err == nil || !strings.Contains(err.Error(), "受保护") {
		t.Fatalf("期望保护 go.mod，实际 err=%v", err)
	}
	if _, err := ws.toolEditFile("internal/svc/svc.go", "func Dup() { _ = 999 }", "func Dup() {}"); err == nil || !strings.Contains(err.Error(), "出现 0 次") {
		t.Fatalf("期望 0 次匹配错误提示，实际 err=%v", err)
	}
	if _, err := ws.toolEditFile("internal/svc/svc.go", "_ = 1", "_ = 2"); err == nil || !strings.Contains(err.Error(), "匹配到 2 处") {
		t.Fatalf("期望多次匹配错误提示，实际 err=%v", err)
	}

	// 4) write_file：大文件防缩水护栏 + 新建文件 + revert_file 回滚与删除
	if _, err := ws.toolWriteFile("internal/svc/svc.go", "package svc\nfunc Short() {}\n"); err == nil || !strings.Contains(err.Error(), "防缩水护栏拦截") {
		t.Fatalf("write_file 覆写大文件缩水应被拦截，实际 err=%v", err)
	}
	if _, err := ws.toolWriteFile("internal/svc/new_helper.go", "package svc\nfunc NewHelper() {}\n"); err != nil {
		t.Fatalf("write_file 创建新文件失败: %v", err)
	}
	if _, err := ws.toolEditFile("internal/svc/svc.go", "func Dup() { _ = 1 }", "func Dup() { _ = 42 }"); err != nil {
		t.Fatalf("edit_file 局部修改失败: %v", err)
	}
	if _, err := ws.toolRevertFile("internal/svc/svc.go"); err != nil {
		t.Fatalf("revert_file 恢复原文件失败: %v", err)
	}
	if ws.workingFiles["internal/svc/svc.go"] != bigSrc {
		t.Fatal("revert_file 后文件内容应与 baseFiles 一致")
	}
	if _, err := ws.toolRevertFile("internal/svc/new_helper.go"); err != nil {
		t.Fatalf("revert_file 删除新建文件失败: %v", err)
	}
	if _, exists := ws.workingFiles["internal/svc/new_helper.go"]; exists {
		t.Fatal("revert_file 应删除本轮新建文件")
	}
}

func TestAIReworkPreloadsBlockerCodeWindowsInInitialPrompt(t *testing.T) {
	var jsLines []string
	for i := 1; i <= 400; i++ {
		switch i {
		case 196:
			jsLines = append(jsLines, "function loadReviews() { // target-196")
		case 226:
			jsLines = append(jsLines, "  return renderEmpty(state.items, state.libraryTotal); // target-226")
		case 281:
			jsLines = append(jsLines, "function renderEmpty(items, libraryTotal) { // target-281")
		case 285:
			jsLines = append(jsLines, "  if (items.length === 0) { return 'empty'; }")
		case 292:
			jsLines = append(jsLines, "} // target-292")
		default:
			jsLines = append(jsLines, fmt.Sprintf("// app line %03d", i))
		}
	}
	appJS := strings.Join(jsLines, "\n") + "\n"

	h := newHarness(t)
	it := &store.Item{
		ID: "US-09", PBC: "pbc-us09", Title: "列表空态区分全库为空与筛选无结果", Kind: "Story",
		Notes: []store.ItemNote{{
			Kind: "ai", Action: "ai_review",
			Text: "结论：需修改\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"web/app.js 空态分支缺失\",\"blockers\":[{\"id\":\"B1\",\"file\":\"web/app.js\",\"symbol\":\"loadReviews\",\"lines\":\"L196-L226\",\"fix\":\"传入 libraryTotal\"},{\"id\":\"B2\",\"file\":\"web/app.js\",\"symbol\":\"renderEmpty\",\"lines\":\"L281-L292\",\"fix\":\"区分全库为空与筛选无结果\"}]} -->",
		}},
	}
	ledger := &itemStatusLedger{
		view: &store.View{
			Items: map[string]*store.Item{"US-09": it},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{T: domain.AD, V: "1.0.0", MD: "# AD\nGo 1.24 + web/app.js"}},
			},
		},
	}
	base := map[string]string{
		"go.mod":     "module pbc-us09\n\ngo 1.24\n",
		"main.go":    "package main\nfunc main() {}\n",
		"web/app.js": appJS,
	}
	ws := reworkNewWorkspace(h.bff, "pbc-us09", "US-09", domain.KindPBC, unitStackGo, 1, base, nil)
	prompt := h.bff.reworkBuildToolUserPrompt(ledger, it, ws, "")

	for _, want := range []string{
		"【当前工作区文件索引",
		"- web/app.js (400 行)",
		"【已预加载的阻塞项目标源码（可直接据此调用 edit_file）】",
		"L0136: // app line 136",
		"L0196: function loadReviews() { // target-196",
		"L0226:   return renderEmpty(state.items, state.libraryTotal); // target-226",
		"L0281: function renderEmpty(items, libraryTotal) { // target-281",
		"L0292: } // target-292",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("初始整改提示词缺少预加载内容 %q，实际输出：\n%s", want, prompt)
		}
	}
	// 重叠窗口（L136-L286 与 L221-L352）合并后，L0226 不应重复出现。
	if strings.Count(prompt, "L0226: ") != 1 {
		t.Fatalf("重叠行窗应合并去重，但 L0226 出现 %d 次", strings.Count(prompt, "L0226: "))
	}
	if reworkToolMaxSteps != 32 || reworkMaxReadLines != 400 {
		t.Fatalf("期望 MaxSteps=32、MaxReadLines=400，实际 %d / %d", reworkToolMaxSteps, reworkMaxReadLines)
	}
	sys := reworkToolSystemInstruction(unitStackGo)
	if !strings.Contains(sys, "最多用 2~4 步补充读文件") || !strings.Contains(sys, "并行发出多个") {
		t.Fatalf("系统提示词缺少快读速改与并行工具引导：%s", sys)
	}
}

func TestAIReworkPatchSeparatorSevenEqualsWithJSTripleEquals(t *testing.T) {
	origJS := `function renderEmpty(items, libraryTotal) {
  if (items.length === 0) {
    return '<div>暂无数据</div>';
  }
  if (
    libraryTotal
    ===
    0
  ) {
    return '<div>空库</div>';
  }
  return '';
}
`
	baseFiles := map[string]string{
		"go.mod":     "module pbc-js\n\ngo 1.24\n",
		"web/app.js": origJS,
	}

	// 1) 首选 7 个等号 ======= 分隔符：SEARCH 块内既含 `items.length === 0` 又含独立行 `===`，均不得误切！
	patchSeven := `===PATCH: web/app.js===
<<<SEARCH
  if (items.length === 0) {
    return '<div>暂无数据</div>';
  }
  if (
    libraryTotal
    ===
    0
  ) {
    return '<div>空库</div>';
  }
=======
  if (libraryTotal === 0) {
    return '<div>全库为空</div>';
  }
  if (items.length === 0) {
    return '<div>筛选无结果</div>';
  }
>>>REPLACE
===END_PATCH===
`
	parsed, err := reworkParseDualPatches(patchSeven)
	if err != nil {
		t.Fatalf("含 JS === 与 7 等号分隔符的 PATCH 解析失败：%v", err)
	}
	applied, paths, err := reworkApplyPatchBlocks(unitStackGo, baseFiles, baseFiles, parsed)
	if err != nil {
		t.Fatalf("应用 7 等号 PATCH 失败：%v", err)
	}
	if len(paths) != 1 || paths[0] != "web/app.js" {
		t.Fatalf("期望修改 web/app.js，实际 %v", paths)
	}
	if !strings.Contains(applied["web/app.js"], "全库为空") || !strings.Contains(applied["web/app.js"], "筛选无结果") {
		t.Fatalf("替换后 web/app.js 内容不符合预期：\n%s", applied["web/app.js"])
	}

	// 2) 兼容旧格式独立行 === 分隔符：块内含行内 `items.length === 0` 同样不得误切！
	patchLegacy := `===PATCH: web/app.js===
<<<SEARCH
  if (items.length === 0) {
    return '<div>暂无数据</div>';
  }
===
  if (items.length === 0) {
    return '<div>筛选无结果</div>';
  }
>>>REPLACE
===END_PATCH===
`
	parsedLegacy, err := reworkParseDualPatches(patchLegacy)
	if err != nil {
		t.Fatalf("含行内 JS === 的旧格式 PATCH 解析失败：%v", err)
	}
	appliedLegacy, _, err := reworkApplyPatchBlocks(unitStackGo, baseFiles, baseFiles, parsedLegacy)
	if err != nil {
		t.Fatalf("应用旧格式 PATCH 失败：%v", err)
	}
	if !strings.Contains(appliedLegacy["web/app.js"], "筛选无结果") {
		t.Fatalf("旧格式 PATCH 未生效：\n%s", appliedLegacy["web/app.js"])
	}
}

func TestAIReworkStepHintWhenReadOnlyTooLongOrNearLimit(t *testing.T) {
	prevTestHook := reworkPipeTestHook
	t.Cleanup(func() { reworkPipeTestHook = prevTestHook })
	reworkPipeTestHook = func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execPlan *domain.ExecutionPlan) (wf.TestOut, error) {
		return wf.TestOut{Pass: 1, Total: 1}, nil
	}

	base := map[string]string{
		"go.mod":     "module pbc-hint\n\ngo 1.24\n",
		"web/app.js": "function renderEmpty() {\n  return 'old';\n}\n",
	}
	ws := reworkNewWorkspace(nil, "pbc-hint", "US-09", domain.KindPBC, unitStackGo, 1, base, nil)

	// 第 5 步尚未达到提醒阈值：无 hint
	ws.currentStep = 5
	out5, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{Name: "read_file_lines", Arguments: `{"path":"web/app.js","start_line":1,"end_line":10}`})
	if err != nil || strings.Contains(out5, `"hint"`) {
		t.Fatalf("第 5 步不应附带 hint：err=%v out=%s", err, out5)
	}

	// 第 6 步且仍未修改任何文件：必须附带只读空转提醒 hint
	ws.currentStep = 6
	out6, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{Name: "read_file_lines", Arguments: `{"path":"web/app.js","start_line":1,"end_line":10}`})
	if err != nil || !strings.Contains(out6, "尚未修改任何文件，请立即调用 edit_file 修复 blocker") {
		t.Fatalf("第 6 步未编辑时应附带步数提醒 hint：err=%v out=%s", err, out6)
	}

	// 执行一次 edit_file 后不再出现只读提醒
	ws.currentStep = 7
	out7, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{
		Name:      "edit_file",
		Arguments: `{"path":"web/app.js","old_string":"return 'old';","new_string":"return 'new';"}`,
	})
	if err != nil || strings.Contains(out7, `"hint"`) {
		t.Fatalf("已修改文件后第 7 步不应出现 hint：err=%v out=%s", err, out7)
	}

	// 第 24 步仍未通过测试：提示尽快调用 run_tests
	ws.currentStep = 24
	out24, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{Name: "read_file_lines", Arguments: `{"path":"web/app.js","start_line":1,"end_line":10}`})
	if err != nil || !strings.Contains(out24, "剩余步数不多，请尽快调用 run_tests 验证当前修改") {
		t.Fatalf("第 24 步未测通过时应附带 run_tests 提醒 hint：err=%v out=%s", err, out24)
	}

	// 调用 run_tests 绿灯后，第 25 步不再提醒
	ws.currentStep = 25
	out25, err := ws.dispatchTool(t.Context(), agentexec.ToolCall{Name: "run_tests", Arguments: `{}`})
	if err != nil || strings.Contains(out25, `"hint"`) {
		t.Fatalf("测试通过后不应再附带 hint：err=%v out=%s", err, out25)
	}
}

// TestAutonomousAIReworkReusesDeliverySpecReviewAndHandlesFailFastBlock 验证 #IL28MS 下：
//  1. 第 1 轮交付内置 SpecReview 拦截构建并标 run=blocked 时，AI 整改闭环直接复用该次最新评审结论，
//     不重复调 runAIReviewCtx，也不误判为 ai_rework_error，自动进入第 2 轮整改；
//  2. 第 2 轮交付内置 SpecReview 返回 pass 并完成 Build 进入 waiting 时，闭环直接复用该 pass 结论收敛，
//     全程零重复调用复审 LLM。
func TestAutonomousAIReworkReusesDeliverySpecReviewAndHandlesFailFastBlock(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
	})

	var (
		mu              sync.Mutex
		codingRound     int
		extraReviewCall int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			}
		}
		var reply string
		mu.Lock()
		if strings.Contains(sys, "自动代码评审专家") {
			extraReviewCall++
			reply = "## 1. 评审结论\n结论：通过。"
		} else {
			codingRound++
			reply = fmt.Sprintf("===FILE: main.go===\npackage main\nfunc round() int { return %d }\n===END_FILE===", codingRound)
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-dedup",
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

	const pbc, itemID = "pbc-dedup", "US-66"
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{"id": "p-dedup", "name": "复审复用测试"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{ID: pbc, Name: "复审复用单元", Kind: "pbc", Proj: "p-dedup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemCreated, "BA", store.Item{
		ID: itemID, Kind: "Story", Title: "评审拦截与复用", PBC: pbc,
		Accept: []string{"支持幂等校验"}, Data: []string{"item_log"}, AcceptBy: "BA", ComplyBy: "SA",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-11 18:00", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc round() int { return 0 }\n"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "初始评审拦截构建：需补充幂等判断", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}

	// 模拟带内置 SpecReview 的交付流水线：
	// 第 1 次 running：跑完 test → 内置 SpecReview 返回 changes_requested → Fail-Fast 拦截构建并落 blocked；
	// 第 2 次 running：跑完 test → 内置 SpecReview 返回 pass → 跑完 build → 落 waiting。
	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		simRound := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(15 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), pbc)
				if err != nil {
					continue
				}
				v, err := store.Project(pbc, facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items[itemID]; it != nil && it.Run == "running" {
					simRound++
					for i, k := range []string{"artifacts", "converge", "commit", "test"} {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": i, "k": k, "at": "12-11 18:10",
						})
					}
					if simRound == 1 {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
							ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "deepseek-v4.1-flash",
							Text: "## 1. 评审结论\n结论：需修改。仍缺边界检查。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"仍缺边界检查\"} -->",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": 4, "k": "review", "st": "blocked", "at": "12-11 18:11",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
							"id": itemID, "reason": "AI 代码评审未通过（需修改），已拦截构建产物：仍缺边界检查", "by": "ai-reviewer",
						})
					} else {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemNote, "ai:deepseek-v4.1-flash", store.ItemNote{
							ID: itemID, Kind: "ai", Action: "ai_review", Stage: "review", Model: "deepseek-v4.1-flash",
							Text: "## 1. 评审结论\n结论：通过（可进入构建产物与 AT 验收打 tag）。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"第2轮整改复审通过\"} -->",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": 4, "k": "review", "st": "done", "at": "12-11 18:12",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": 5, "k": "build", "at": "12-11 18:13",
						})
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemWaiting, "i3-pipeline", map[string]any{
							"id": itemID,
						})
					}
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(_, _, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	resp, _ := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "ai_rework",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_rework failed: %d", resp.StatusCode)
	}

	select {
	case res := <-doneCh:
		if res.err != nil || res.verdict != "pass" || res.rounds != 2 {
			t.Fatalf("期望 2 轮闭环通过且复用内置评审，实际 verdict=%q rounds=%d err=%v", res.verdict, res.rounds, res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待自治整改闭环超时")
	}

	mu.Lock()
	gotExtra := extraReviewCall
	gotCoding := codingRound
	mu.Unlock()
	if gotExtra != 0 {
		t.Fatalf("交付流水线已产出最新 SpecReview 时不应重复调用 runAIReviewCtx，实际额外调用 %d 次", gotExtra)
	}
	if gotCoding != 2 {
		t.Fatalf("应完成 2 轮代码整改，实际 %d 轮", gotCoding)
	}
}

func TestAIReworkMultiVersionMigrationCompatibility(t *testing.T) {
	const v001 = javaV001MigrationPath
	const v002 = "backend/src/main/resources/db/migration/common/V002__round.sql"
	const v003 = "backend/src/main/resources/db/migration/common/V003__fields.sql"
	legacy := map[string]string{
		"backend/pom.xml": "<project/>",
		v001:              "CREATE TABLE IF NOT EXISTS core_table (id VARCHAR(64) PRIMARY KEY);\n",
		javaSchemaMigrationRunnerPath: `package com.gzw.supervision.common;
 public class SchemaMigrationRunner { private static final String MIGRATION_PATH = "db/migration/common/V001__init_schema.sql"; }`,
	}
	patch := reworkPatchSet{Files: map[string]string{v002: "CREATE TABLE round_item (id VARCHAR(64));"}}
	if _, _, err := reworkApplyPatchBlocks(unitStackJavaVue, legacy, legacy, patch); err == nil {
		t.Fatal("旧单版本执行器不能静默吞掉增量迁移")
	}
	srv := &Server{}
	view := &store.View{Versions: map[domain.Artifact][]domain.Version{domain.Code: {{Files: legacy}}}}

	modern := maps.Clone(legacy)
	modern[javaSchemaMigrationRunnerPath] = codegen.JavaVueSchemaMigrationRunner()
	modern[v002] = patch.Files[v002]
	patch.Files[v001] = "DROP TABLE core_table;"
	patch.Files[v002] = "DELETE FROM round_item;"
	patch.Files[v003] = "ALTER TABLE round_item ADD COLUMN remark VARCHAR(64);"
	candidate, paths, err := reworkApplyPatchBlocks(unitStackJavaVue, modern, modern, patch)
	if err != nil || !slices.Equal(paths, []string{v003}) || candidate[v001] != modern[v001] || candidate[v002] != modern[v002] {
		t.Fatalf("应保留历史迁移并只追加 %s：%v %v", v003, paths, err)
	}
	prompt := srv.buildAIReworkCodingPrompt(&itemStatusLedger{view: view}, &store.Item{ID: "US-02", Title: "字段增强"}, modern, "补充字段", "")
	if !strings.Contains(prompt, v001) || !strings.Contains(prompt, v002) {
		t.Fatalf("补丁上下文需提供历史迁移以确定下一版：%s", prompt)
	}
}

func TestAIReworkInstructionsIncludeDataPersistenceRedlines(t *testing.T) {
	redlineTokens := []string{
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
		inst := aiReworkCodingInstructionFor(stack)
		for _, tok := range redlineTokens {
			if !strings.Contains(inst, tok) {
				t.Fatalf("技术栈 %s 的 aiReworkCodingInstructionFor 缺少数据保留红线关键词 %q", stack, tok)
			}
		}
	}
	if !strings.Contains(aiReworkCodingInstructionFor(unitStackJavaVue), "V00N__*.sql") {
		t.Fatal("Java+Vue aiReworkCodingInstructionFor 缺少 V00N__*.sql 增量迁移规范")
	}
}

func TestBuildAIReworkCodingPromptInjectsPersistenceRisks(t *testing.T) {
	srv := &Server{}
	view := &store.View{
		Versions: map[domain.Artifact][]domain.Version{
			domain.AD: {{MD: "Go 1.24 单模块服务 + Dapr State Store"}},
		},
	}
	baseFiles := map[string]string{
		"go.mod":                  "module demo\n\ngo 1.24\n",
		"internal/db/migrate.sql": "TRUNCATE TABLE orders;\n",
	}
	prompt := srv.buildAIReworkCodingPrompt(&itemStatusLedger{view: view}, &store.Item{ID: "US-09", Title: "修复持久化风险"}, baseFiles, "", "")
	for _, want := range []string{
		"【静态数据持久化风险扫描（高危阻断门禁，共 1 项）】",
		DataRiskDestructiveDDL,
		"internal/db/migrate.sql:L1",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildAIReworkCodingPrompt 缺少静态风险提示 %q，实际：\n%s", want, prompt)
		}
	}
}

// TestAutonomousAIReworkInheritsContractRefAcrossRounds 验证连续多轮 AI 自动整改落新代码草稿时，
// 完整继承前版的 ContractRef（含 AD 版本、确认人、授权 GrantID、Digest、Scope），
// 避免基于已授权 ADContract 生成的代码在整改后被前端误标为「契约未使用」。
func TestAutonomousAIReworkInheritsContractRefAcrossRounds(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
	})

	var (
		mu          sync.Mutex
		codingRound int
		reviewRound int
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			}
		}
		var reply string
		mu.Lock()
		if strings.Contains(sys, "自动代码评审专家") {
			reviewRound++
			if reviewRound == 1 {
				reply = "## 1. 评审结论\n结论：需修改。仍缺碳因子版本校验。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"仍缺碳因子版本校验\"} -->"
			} else {
				reply = "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag）。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"第2轮整改通过\"} -->"
			}
		} else {
			codingRound++
			reply = fmt.Sprintf("===FILE: main.go===\npackage main\nfunc round() int { return %d }\nfunc main() {}\n===END_FILE===", codingRound)
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-contract-inherit",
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

	const pbc, itemID = "pbc-contract-inherit", "US-77"
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-contract", "name": "契约继承验证项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: pbc, Name: "能碳管理域", Kind: "pbc", Proj: "p-contract",
	}); err != nil {
		t.Fatal(err)
	}
	adMD := "# 能碳管理域 · AD\n\n## 接口\n\n| 方法 | 路径 | 说明 | 入参 | 出参 |\n|---|---|---|---|---|\n| GET | `/api/factors` | 查询碳因子 | code | items |\n"
	c, _ := domain.ExtractADStructure(adMD, "1.0.4")
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PA", "01-01 07:31"
	if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.AD, V: "1.0.4", At: "01-01 07:31", By: "PA", Source: domain.SourceManual,
		St: domain.StAccepted, MD: adMD, Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemCreated, "BA", store.Item{
		ID: itemID, Kind: "Story", Title: "发布碳因子版本", PBC: pbc,
		Accept: []string{"支持碳因子发布与查询"}, AcceptBy: "BA", ComplyBy: "SA",
	}); err != nil {
		t.Fatal(err)
	}
	wantContract := &domain.ContractRef{
		T:       domain.AD,
		V:       "1.0.4",
		Unit:    pbc,
		By:      "PA",
		At:      "01-01 07:31",
		GrantID: "ADG-" + pbc + "-2",
		Digest:  "sha256:ff551398147f316f6f069ae04a63e7ff6fa1cf9877012033c5e72506ce69b4ad",
		Scope:   []string{"api", "event"},
		Legacy:  false,
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.7", At: "01-01 08:00", By: "x-fe", Source: "生成", St: domain.StAccepted,
		Files:    map[string]string{"main.go": "package main\nfunc round() int { return 0 }\nfunc main() {}\n"},
		Contract: wantContract.Clone(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "需补充碳因子版本校验", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}

	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(15 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), pbc)
				if err != nil {
					continue
				}
				v, err := store.Project(pbc, facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items[itemID]; it != nil && it.Run == "running" {
					for step := 0; step < 5; step++ {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": step, "at": "01-01 08:10",
						})
					}
					_, _ = h.st.Append(context.Background(), pbc, store.FactItemWaiting, "i3-pipeline", map[string]any{
						"id": itemID,
					})
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(_, _, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	resp, _ := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "ai_rework",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_rework start failed: %d", resp.StatusCode)
	}
	select {
	case res := <-doneCh:
		if res.err != nil || res.verdict != "pass" || res.rounds != 2 {
			t.Fatalf("期望 2 轮连续整改通过，实际 verdict=%q rounds=%d err=%v", res.verdict, res.rounds, res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待连续整改超时")
	}

	facts, err := h.st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	codes := v.Versions[domain.Code]
	if len(codes) != 3 {
		t.Fatalf("期望产出 1.0.7 -> 1.0.8 -> 1.0.9 共 3 个代码版本，实际 %d", len(codes))
	}
	for _, idx := range []int{1, 2} {
		got := codes[idx]
		if got.Source != domain.SourceAIRework {
			t.Fatalf("CODE %s 来源应为 %q，实际 %q", got.V, domain.SourceAIRework, got.Source)
		}
		if got.Contract == nil {
			t.Fatalf("CODE %s 丢失了前版 ContractRef", got.V)
		}
		if got.Contract.T != wantContract.T ||
			got.Contract.V != wantContract.V ||
			got.Contract.Unit != wantContract.Unit ||
			got.Contract.By != wantContract.By ||
			got.Contract.At != wantContract.At ||
			got.Contract.GrantID != wantContract.GrantID ||
			got.Contract.Digest != wantContract.Digest ||
			got.Contract.Legacy != wantContract.Legacy ||
			!slices.Equal(got.Contract.Scope, wantContract.Scope) {
			t.Fatalf("CODE %s 继承的 ContractRef 不一致：got=%+v want=%+v", got.V, got.Contract, wantContract)
		}
	}
	// 验证 /api/state 与 /api/artifacts/ad-structure 读链路均正确带出继承后的契约引用。
	stateResp, stateOut := h.do(t, http.MethodGet, "/api/state?pbc="+pbc, nil, RolePA)
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state failed: %d", stateResp.StatusCode)
	}
	versMap, _ := stateOut["versions"].(map[string]any)
	codeList, _ := versMap["code"].([]any)
	latestCode, _ := codeList[len(codeList)-1].(map[string]any)
	latestContract, ok := latestCode["contract"].(map[string]any)
	if !ok || latestContract["v"] != "1.0.4" || latestContract["grantId"] != wantContract.GrantID || latestContract["digest"] != wantContract.Digest {
		t.Fatalf("/api/state 最新代码版本应带完整契约引用：%v", latestCode)
	}
	adResp, adOut := h.do(t, http.MethodGet, "/api/artifacts/ad-structure?pbc="+pbc, nil, RolePA)
	if adResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/artifacts/ad-structure failed: %d", adResp.StatusCode)
	}
	codeTrace, ok := adOut["codeContract"].(map[string]any)
	if !ok || codeTrace["v"] != "1.0.4" || codeTrace["code"] != "1.0.9" || codeTrace["by"] != "PA" {
		t.Fatalf("/api/artifacts/ad-structure 应返回最新整改版本的契约追溯：%v", adOut["codeContract"])
	}
}

// TestAutonomousAIReworkDoesNotFabricateContractWhenBaseHasNone 反向验证：
// 当基础代码草稿本身未绑定已确认契约（Contract == nil，即 contractUsed=false）时，
// 即使单元账本已有已确认 AD，AI 自动整改落新草稿后也必须保持 Contract == nil，不误标为已使用契约。
func TestAutonomousAIReworkDoesNotFabricateContractWhenBaseHasNone(t *testing.T) {
	prevPoll := aiReworkPollInterval
	prevHook := onAIReworkDone
	aiReworkPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		aiReworkPollInterval = prevPoll
		onAIReworkDone = prevHook
	})

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys = m.Content
			}
		}
		reply := "===FILE: main.go===\npackage main\nfunc round() int { return 1 }\nfunc main() {}\n===END_FILE==="
		if strings.Contains(sys, "自动代码评审专家") {
			reply = "## 1. 评审结论\n结论：通过。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"整改通过\"} -->"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-no-contract",
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": reply},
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

	const pbc, itemID = "pbc-no-contract", "US-78"
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-nocontract", "name": "无契约反向验证项目",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: pbc, Name: "无契约单元", Kind: "pbc", Proj: "p-nocontract",
	}); err != nil {
		t.Fatal(err)
	}
	adMD := "# 无契约单元 · AD\n\n## 接口\n\n| 方法 | 路径 | 说明 | 入参 | 出参 |\n|---|---|---|---|---|\n| GET | `/api/items` | 列表 | q | items |\n"
	c, _ := domain.ExtractADStructure(adMD, "1.0.2")
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PA", "01-01 07:31"
	if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.AD, V: "1.0.2", At: "01-01 07:31", By: "PA", Source: domain.SourceManual,
		St: domain.StAccepted, MD: adMD, Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemCreated, "BA", store.Item{
		ID: itemID, Kind: "Story", Title: "无契约基础代码整改", PBC: pbc,
		Accept: []string{"修复基础逻辑"}, AcceptBy: "BA", ComplyBy: "SA",
	}); err != nil {
		t.Fatal(err)
	}
	// 基础代码版本明确 Contract == nil（未基于已确认契约生成）。
	if _, err := h.st.Append(t.Context(), pbc, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "01-01 08:00", By: "x-fe", Source: "生成", St: domain.StAccepted,
		Files: map[string]string{"main.go": "package main\nfunc round() int { return 0 }\nfunc main() {}\n"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
		"id": itemID, "reason": "需要修复逻辑", "by": "ai-reviewer",
	}); err != nil {
		t.Fatal(err)
	}

	stopSim := make(chan struct{})
	go func() {
		lastSeq := 0
		for {
			select {
			case <-stopSim:
				return
			case <-time.After(15 * time.Millisecond):
				facts, err := h.st.Load(context.Background(), pbc)
				if err != nil {
					continue
				}
				v, err := store.Project(pbc, facts)
				if err != nil || v.Seq == lastSeq {
					continue
				}
				lastSeq = v.Seq
				if it := v.Items[itemID]; it != nil && it.Run == "running" {
					for step := 0; step < 5; step++ {
						_, _ = h.st.Append(context.Background(), pbc, store.FactItemStepDone, "i3-pipeline", map[string]any{
							"id": itemID, "step": step, "at": "01-01 08:10",
						})
					}
					_, _ = h.st.Append(context.Background(), pbc, store.FactItemWaiting, "i3-pipeline", map[string]any{
						"id": itemID,
					})
				}
			}
		}
	}()
	defer close(stopSim)

	doneCh := make(chan struct {
		verdict string
		rounds  int
		err     error
	}, 1)
	onAIReworkDone = func(_, _, finalVerdict string, rounds int, err error) {
		doneCh <- struct {
			verdict string
			rounds  int
			err     error
		}{finalVerdict, rounds, err}
	}

	resp, _ := h.do(t, http.MethodPost, "/api/items/"+itemID+"/assist?pbc="+pbc, map[string]any{
		"action": "ai_rework",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ai_rework start failed: %d", resp.StatusCode)
	}
	select {
	case res := <-doneCh:
		if res.err != nil || res.verdict != "pass" || res.rounds != 1 {
			t.Fatalf("期望 1 轮整改通过，实际 verdict=%q rounds=%d err=%v", res.verdict, res.rounds, res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待整改超时")
	}

	facts, err := h.st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	latest, ok := domain.LatestVersion(v.Versions, domain.Code)
	if !ok || latest.V != "1.0.2" || latest.Source != domain.SourceAIRework {
		t.Fatalf("期望最新代码为 1.0.2 SourceAIRework，实际 %+v", latest)
	}
	if latest.Contract != nil {
		t.Fatalf("前版 Contract 为 nil 时不应伪造契约引用：%+v", latest.Contract)
	}
	stateResp, stateOut := h.do(t, http.MethodGet, "/api/state?pbc="+pbc, nil, RolePA)
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state failed: %d", stateResp.StatusCode)
	}
	versMap, _ := stateOut["versions"].(map[string]any)
	codeList, _ := versMap["code"].([]any)
	latestCode, _ := codeList[len(codeList)-1].(map[string]any)
	if _, hasContract := latestCode["contract"]; hasContract {
		t.Fatalf("/api/state 不应为无契约整改草稿输出 contract 字段：%v", latestCode)
	}
	adResp, adOut := h.do(t, http.MethodGet, "/api/artifacts/ad-structure?pbc="+pbc, nil, RolePA)
	if adResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/artifacts/ad-structure failed: %d", adResp.StatusCode)
	}
	if _, hasTrace := adOut["codeContract"]; hasTrace {
		t.Fatalf("/api/artifacts/ad-structure 不应返回 codeContract：%v", adOut["codeContract"])
	}
}
