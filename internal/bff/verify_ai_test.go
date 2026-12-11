package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestParseCheckAIReviewsJSON(t *testing.T) {
	expected := []domain.Check{
		{ID: "AT-AUTH-01", N: "登录"},
		{ID: "AT-AUTH-02", N: "无证据pass降级"},
		{ID: "AT-INV-01", N: "缺少接口"},
		{ID: "AT-INV-02", N: "遗漏条目"},
	}
	raw := "```json\n" + `[
		{"id":"AT-AUTH-01","verdict":"pass","reason":"已实现登录","evidence":"AuthController.java /api/v1/auth/login"},
		{"id":"AT-AUTH-02","verdict":"pass","reason":"看着像过","evidence":""},
		{"id":"AT-INV-01","verdict":"fail","reason":"缺少催办接口","evidence":"未见 POST /api/v1/invest/urges","bugTitle":"缺少投资催办接口","bugSteps":"后端未实现 POST /api/v1/invest/urges"}
	]` + "\n```"

	got, err := parseCheckAIReviewsJSON(raw, expected, "test-model")
	if err != nil {
		t.Fatalf("parseCheckAIReviewsJSON failed: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 items, got %d", len(got))
	}
	if got[0].Verdict != domain.CheckAIVerdictPass || !strings.Contains(got[0].Evidence, "AuthController") {
		t.Fatalf("AT-AUTH-01 should pass with evidence, got %+v", got[0])
	}
	// 无具体证据的 pass 必须强制降级为 unknown（判不了）
	if got[1].Verdict != domain.CheckAIVerdictUnknown {
		t.Fatalf("AT-AUTH-02 without evidence must downgrade to unknown, got %+v", got[1])
	}
	if got[2].Verdict != domain.CheckAIVerdictFail || got[2].BugTitle != "缺少投资催办接口" {
		t.Fatalf("AT-INV-01 should be fail with bugTitle, got %+v", got[2])
	}
	// 模型漏返回的条目必须补齐为 unknown（判不了）
	if got[3].Verdict != domain.CheckAIVerdictUnknown {
		t.Fatalf("missing AT-INV-02 must default to unknown, got %+v", got[3])
	}
}

func TestVerifyAIReviewAndBatchDecideFlow(t *testing.T) {
	prevHook := onCheckAIReviewDone
	doneCh := make(chan error, 1)
	onCheckAIReviewDone = func(pbc, commit string, done, total int, err error) {
		doneCh <- err
	}
	t.Cleanup(func() { onCheckAIReviewDone = prevHook })

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userMsg := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		var reply string
		if strings.Contains(userMsg, "AT-AUTH-01") {
			reply = `[
				{"id":"AT-AUTH-01","verdict":"pass","reason":"已实现登录","evidence":"AuthController.java /api/v1/auth/login"},
				{"id":"AT-AUTH-02","verdict":"unknown","reason":"外部 OIDC 需实景验证","evidence":"离线沙箱无外部 IdP"}
			]`
		} else {
			reply = `[
				{"id":"AT-INV-01","verdict":"pass","reason":"已落库并通过单测","evidence":"InvestWarningControllerTest.urgePersistedAfterRefresh"},
				{"id":"AT-INV-02","verdict":"fail","reason":"缺少导出接口","evidence":"未见 /api/v1/invest/export","bugTitle":"缺少投资预警导出接口","bugSteps":"需补齐导出接口与单测"}
			]`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-verify-ai",
			"model": "mock-verify-model",
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}},
			},
			"usage": map[string]any{"total_tokens": 120},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "mock-verify-model")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	ctx := context.Background()
	const pbc = "verify-ai-demo"
	_, err = h.st.Append(ctx, unitsLog, store.FactUnitCreated, "BA", store.Unit{
		ID: pbc, Name: "AI预审演示单元", Kind: string(domain.KindPBC),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.st.Append(ctx, pbc, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.Code, V: "1.0.1", Source: "手工",
		Files: map[string]string{
			"backend/src/main/java/com/gzw/AuthController.java": "class AuthController {}",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	checks := []domain.Check{
		{ID: "AT-AUTH-01", N: "登录分流", G: "未登录", W: "登录", T: "跳转门户", ST: domain.CheckTodo, Commit: "1.0.1"},
		{ID: "AT-AUTH-02", N: "外部 OIDC", G: "配置 OIDC", W: "回调", T: "换取令牌", ST: domain.CheckTodo, Commit: "1.0.1"},
		{ID: "AT-INV-01", N: "预警催办", G: "超期", W: "催办", T: "落库", ST: domain.CheckTodo, Commit: "1.0.1"},
		{ID: "AT-INV-02", N: "导出台账", G: "列表页", W: "点导出", T: "下载 xlsx", ST: domain.CheckTodo, Commit: "1.0.1"},
	}
	_, err = h.st.Append(ctx, pbc, store.FactCommitCreated, "X", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:demo"},
		Checks: checks,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) 启动 AI 协助预审
	resp, body := h.do(t, http.MethodPost, "/api/checks/ai-review?pbc="+pbc, map[string]any{
		"commit": "1.0.1", "group": "all", "onlyTodo": true,
	}, RoleBA)
	if resp.StatusCode != http.StatusAccepted || body["started"] != true {
		t.Fatalf("expected 202 started=true, got %d %v", resp.StatusCode, body)
	}

	select {
	case runErr := <-doneCh:
		if runErr != nil {
			t.Fatalf("AI pre-review failed: %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for AI pre-review")
	}

	// 2) 检查 /api/state 投影包含 4 条三态预审结果
	resp, st := h.do(t, http.MethodGet, "/api/state?pbc="+pbc, nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state failed: %d", resp.StatusCode)
	}
	revs, _ := st["checkAiReviews"].(map[string]any)
	if len(revs) != 4 {
		t.Fatalf("expected 4 checkAiReviews, got %d: %v", len(revs), revs)
	}
	if revs["AT-AUTH-01"].(map[string]any)["verdict"] != "pass" ||
		revs["AT-AUTH-02"].(map[string]any)["verdict"] != "unknown" ||
		revs["AT-INV-01"].(map[string]any)["verdict"] != "pass" ||
		revs["AT-INV-02"].(map[string]any)["verdict"] != "fail" {
		t.Fatalf("unexpected verdicts: %v", revs)
	}

	// 3) 一键批量采纳 2 条 AI 建议通过的条目
	resp, batchRes := h.do(t, http.MethodPost, "/api/checks/batch-decide?pbc="+pbc, map[string]any{
		"commit": "1.0.1",
		"ids":    []string{"AT-AUTH-01", "AT-INV-01"},
		"st":     "pass",
		"source": "ai_assist",
	}, RoleBA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("batch-decide failed: %d %v", resp.StatusCode, batchRes)
	}
	passedIDs, _ := batchRes["passed"].([]any)
	if len(passedIDs) != 2 {
		t.Fatalf("expected 2 passed ids, got %v", batchRes)
	}

	// 4) 核对账本投影：2 条已变 pass，其余 2 条仍为 todo
	facts, err := h.st.Load(ctx, pbc)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]string{}
	for _, ck := range view.Checks {
		byID[ck.ID] = ck.ST
	}
	if byID["AT-AUTH-01"] != domain.CheckPass || byID["AT-INV-01"] != domain.CheckPass ||
		byID["AT-AUTH-02"] != domain.CheckTodo || byID["AT-INV-02"] != domain.CheckTodo {
		t.Fatalf("unexpected check statuses after batch-decide: %v", byID)
	}

	// 5) 拒绝非 pass 的批量判定与错提交号
	if resp, _ := h.do(t, http.MethodPost, "/api/checks/batch-decide?pbc="+pbc, map[string]any{
		"commit": "1.0.1", "ids": []string{"AT-INV-02"}, "st": "fail",
	}, RoleBA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for batch fail, got %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/checks/batch-decide?pbc="+pbc, map[string]any{
		"commit": "1.0.99", "ids": []string{"AT-AUTH-02"}, "st": "pass",
	}, RoleBA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for stale commit, got %d", resp.StatusCode)
	}
}

func TestBuildVerifyAIEvidencePackIncludesOutlineAndTailMatch(t *testing.T) {
	longJS := buildLongWebAppJSFixture()
	v := &store.View{
		PBC:  "pbc02-project-review",
		Name: "项目评审服务",
		Kind: string(domain.KindPBC),
		Commits: []domain.Commit{{
			No:     "1.0.3",
			Tree:   domain.Tree{domain.Code: "1.0.3"},
			Digest: "sha256:verifytail",
		}},
		Versions: map[domain.Artifact][]domain.Version{
			domain.Code: {{
				T: domain.Code, V: "1.0.3", Source: domain.SourceManual,
				Files: map[string]string{
					"go.mod":     "module pbc02\n\ngo 1.24\n",
					"web/app.js": longJS,
				},
			}},
		},
	}
	checks := []domain.Check{{
		ID: "AT-EMPTY-01",
		N:  "空态区分全库为空与筛选无结果",
		G:  "用户进入评审列表",
		W:  "筛选结果为空触发 renderEmpty",
		T:  "展示 libraryTotal 空态文案与重置筛选按钮",
	}}
	pack := buildVerifyAIEvidencePack(v, "1.0.3", checks...)
	for _, want := range []string{
		"【代码符号大纲（按行号索引）】",
		"L518 function renderEmpty()",
		"function renderEmpty(libraryTotal",
	} {
		if !strings.Contains(pack, want) {
			t.Fatalf("buildVerifyAIEvidencePack 缺少 %q，实际：\n%s", want, pack)
		}
	}
}
