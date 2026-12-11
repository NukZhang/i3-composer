package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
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
	if !strings.Contains(got[v001], "code VARCHAR(64)") || !strings.Contains(got[v001], "sys_user") || !strings.Contains(got[v001], "invest_urge_log") {
		t.Fatalf("V001__init_schema.sql should preserve all baseline tables and append incremental DDL, got:\n%s", got[v001])
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 applied paths (v001 + UrgeController), got %v", applied)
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
			{K: "gen", N: "生成制品"}, {K: "conv", N: "收敛过期"}, {K: "commit", N: "原子提交"},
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
