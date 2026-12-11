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
	for _, token := range []string{
		"/app/toolchains/m2",
		"mysql-connector-j",
		"postgresql",
		"sqlite-jdbc",
		"spring-boot-starter-data-redis",
		"Dapr State Store HTTP API",
		"/v1.0/state/",
	} {
		if !strings.Contains(aiReworkCodingInstruction, token) {
			t.Fatalf("aiReworkCodingInstruction 缺少预期声明 %q", token)
		}
	}
}
