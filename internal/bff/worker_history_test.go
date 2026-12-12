package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func doServerJSON(t *testing.T, srv *Server, method, path string, role Role) (*http.Response, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if role != "" {
		cookieRec := httptest.NewRecorder()
		srv.Sess.Issue(cookieRec, role)
		for _, ck := range cookieRec.Result().Cookies() {
			req.AddCookie(ck)
		}
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestWorkerRunPersistedAndSurvivesServerRestart(t *testing.T) {
	h := newHarness(t)
	for _, id := range domain.PlatformWorkerIDs {
		a := goodAgent()
		a.ID = id
		a.Name = platformWorkerDisplayName(id)
		a.Spe = "平台员工-" + id
		seedAgent(t, h.st, a, 0, 0)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "fee", Name: "收费服务", Kind: "pbc", Proj: store.DefaultProject,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 在旧 Server 实例上执行任务并完成。
	endBA1 := h.bff.BeginWorkerTask("x-ba", "fee", "US-01", "Specify 规格生成", "生成收费规则规格", "deepseek-v3")
	time.Sleep(15 * time.Millisecond)
	endBA1(true, 320)

	endBA2 := h.bff.BeginWorkerTask("x-ba", "fee", "US-02", "Specify 规格生成", "模型超时失败", "deepseek-v3")
	endBA2(false, 80)

	endFE := h.bff.BeginWorkerTask("x-fe", "fee", "US-01", "Plan 方案规划", "输出收费实施方案", "qwen-coder")
	endFE(true, 510)

	// 等待后台异步落账协程将 FactWorkerRunRecorded 写入 agents 账本。
	h.bff.waitWorkerHistoryPersisted()

	facts, err := h.st.Load(t.Context(), agentsLog)
	if err != nil {
		t.Fatal(err)
	}
	recordedCount := 0
	for _, f := range facts {
		if f.Type == store.FactWorkerRunRecorded {
			recordedCount++
		}
	}
	if recordedCount != 3 {
		t.Fatalf("agents 账本应落盘 3 条 worker.run.recorded 事实，实际 %d", recordedCount)
	}

	// 2. 新建全新 Server（模拟 app 容器重启，进程内 tracker 与缓存全部为空）。
	restarted := NewServer(h.st, h.bff.Dapr, h.bff.Sess, h.bff.Comp)
	restarted.WorkerModel = h.bff.WorkerModel

	// 3. 验证重启后 GET /api/workers/activity 统计不归零。
	respAct, actOut := doServerJSON(t, restarted, http.MethodGet, "/api/workers/activity", RoleDA)
	if respAct.StatusCode != http.StatusOK {
		t.Fatalf("重启后 GET /api/workers/activity HTTP %d: %v", respAct.StatusCode, actOut)
	}
	actItems, _ := actOut["items"].([]any)
	byID := map[string]map[string]any{}
	for _, raw := range actItems {
		m, _ := raw.(map[string]any)
		byID[m["agentId"].(string)] = m
	}
	baStats, _ := byID["x-ba"]["stats"].(map[string]any)
	if baStats["totalRuns"] != float64(2) || baStats["successRuns"] != float64(1) ||
		baStats["failedRuns"] != float64(1) || baStats["totalTokens"] != float64(400) ||
		baStats["lastRunAt"] == "" {
		t.Fatalf("重启后 x-ba 统计异常：%v", baStats)
	}
	feStats, _ := byID["x-fe"]["stats"].(map[string]any)
	if feStats["totalRuns"] != float64(1) || feStats["successRuns"] != float64(1) ||
		feStats["failedRuns"] != float64(0) || feStats["totalTokens"] != float64(510) {
		t.Fatalf("重启后 x-fe 统计异常：%v", feStats)
	}

	// 4. 验证重启后 GET /api/workers/x-ba/history 返回完整明细与单元名。
	respHist, histOut := doServerJSON(t, restarted, http.MethodGet, "/api/workers/x-ba/history", RoleDA)
	if respHist.StatusCode != http.StatusOK {
		t.Fatalf("重启后 GET /api/workers/x-ba/history HTTP %d: %v", respHist.StatusCode, histOut)
	}
	if histOut["agentId"] != "x-ba" || histOut["total"] != float64(2) {
		t.Fatalf("history 顶层字段不对：%v", histOut)
	}
	histItems, _ := histOut["items"].([]any)
	if len(histItems) != 2 {
		t.Fatalf("期望返回 2 条 x-ba 历史记录，实际 %d: %v", len(histItems), histOut)
	}
	for _, raw := range histItems {
		rec, _ := raw.(map[string]any)
		if rec["unit"] != "fee" || rec["unitName"] != "收费服务" || rec["source"] != domain.WorkerRunSourceLedger {
			t.Fatalf("历史记录元信息不对：%v", rec)
		}
		if rec["startedAt"] == "" || rec["finishedAt"] == "" {
			t.Fatalf("历史记录缺少起止时间：%v", rec)
		}
	}
}

func TestWorkerHistoryBackfillFromUnitLedgers(t *testing.T) {
	h := newHarness(t)
	for _, id := range domain.PlatformWorkerIDs {
		a := goodAgent()
		a.ID = id
		a.Name = platformWorkerDisplayName(id)
		seedAgent(t, h.st, a, 0, 0)
	}
	const unitID = "order-svc"
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: "订单服务", Kind: "pbc", Proj: store.DefaultProject,
	}); err != nil {
		t.Fatal(err)
	}

	// 写入升级前既有单元账本的各类历史事实（无任何 worker.run.recorded 事实）。
	appendUnit := func(typ, actor string, payload any) {
		t.Helper()
		if _, err := h.st.Append(t.Context(), unitID, typ, actor, payload); err != nil {
			t.Fatal(err)
		}
	}
	// 应被排除的噪音：用户触发消息、by=system 无模型纯提示、seed 演示基线。
	appendUnit(store.FactItemNote, "BA", store.ItemNote{
		ID: "US-01", Kind: "user", Action: "ai_specify", Stage: "specify", Text: "请生成规格", By: "BA",
	})
	appendUnit(store.FactItemNote, "system", store.ItemNote{
		ID: "US-01", Kind: "system", Stage: "specify", Text: "系统纯提示：请补充验收标准", By: "system",
	})
	appendUnit(store.FactBuildSucceeded, "seed", map[string]any{
		"id": "US-00", "commit": "1.0.0", "digest": "sha256:seedbaseline",
	})

	// 真实历史执行事实：覆盖全部 5 个流水线员工角色映射。
	appendUnit(store.FactItemNote, "ai:deepseek-v3", store.ItemNote{
		ID: "US-01", Kind: "ai", Action: "ai_specify", Stage: "specify",
		Model: "deepseek-v3", Tokens: 420, Ms: 1200, Text: "## 1. 业务目标\n支持按状态筛选订单", By: "deepseek-v3",
	})
	appendUnit(store.FactItemNote, "i3-pipeline", store.ItemNote{
		ID: "US-01", Kind: "system", Action: "clarify_auto_resolved", Stage: "clarify",
		Text: "1. 默认按创建时间倒序展示。", By: "i3-pipeline",
	})
	appendUnit(store.FactItemNote, "ai:deepseek-v3", store.ItemNote{
		ID: "US-01", Kind: "ai", Action: "ai_plan", Stage: "plan",
		Model: "deepseek-v3", Tokens: 380, Ms: 900, Text: "## 实施方案\n新增查询接口与单测", By: "deepseek-v3",
	})
	appendUnit(store.FactItemNote, "ai:deepseek-v3", store.ItemNote{
		ID: "US-02", Kind: "system", Action: "ai_rework_patched", Stage: "implement",
		Model: "deepseek-v3", Tokens: 650, Text: "第 1 轮 AI 自动修复完成", By: "x-fe",
	})
	appendUnit(store.FactItemNote, "ai:deepseek-r1", store.ItemNote{
		ID: "US-02", Kind: "ai", Action: "ai_review", Stage: "review",
		Model: "deepseek-r1", Tokens: 290, Ms: 750, Text: "## 评审结论\n结论：通过。", By: "deepseek-r1",
	})
	appendUnit(store.FactTestRun, "x-qa", store.TestResult{
		ItemID: "US-02", Commit: "1.0.2", Pass: 10, Total: 10, By: "x-qa",
	})
	appendUnit(store.FactTestRun, "x-qa", store.TestResult{
		ItemID: "US-03", Commit: "1.0.3", Pass: 8, Total: 10, Failures: []string{"TestOrderA", "TestOrderB"}, By: "x-qa",
	})
	appendUnit(store.FactCheckAIReviewed, "PA", store.CheckAIReviewBatch{
		Commit: "1.0.2", Model: "qa-v1", Reviews: []domain.CheckAIReview{{ID: "AT-01", Verdict: "pass"}},
	})
	appendUnit(store.FactBuildSucceeded, "x-ops", map[string]any{
		"id": "US-02", "commit": "1.0.2", "digest": "sha256:1234567890abcdef1234",
	})
	appendUnit(store.FactDeploySucceeded, "i3-ssh-sit", store.Deploy{
		ID: "release", Tag: "v1.0.2", Commit: "1.0.2", Env: "SIT", URL: "http://sit.example/order", Status: "success",
	})

	checkAgent := func(agentID string, wantTotal, wantSuccess, wantFailed, wantTokens int, wantStages ...string) {
		t.Helper()
		resp, out := h.do(t, http.MethodGet, "/api/workers/"+agentID+"/history", nil, RoleDA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s history HTTP %d: %v", agentID, resp.StatusCode, out)
		}
		if out["total"] != float64(wantTotal) {
			t.Fatalf("%s total = %v, want %d (out=%v)", agentID, out["total"], wantTotal, out)
		}
		st, _ := out["stats"].(map[string]any)
		if st["totalRuns"] != float64(wantTotal) || st["successRuns"] != float64(wantSuccess) ||
			st["failedRuns"] != float64(wantFailed) || st["totalTokens"] != float64(wantTokens) {
			t.Fatalf("%s stats 不符：got=%v want=(total=%d ok=%d fail=%d tok=%d)",
				agentID, st, wantTotal, wantSuccess, wantFailed, wantTokens)
		}
		items, _ := out["items"].([]any)
		gotStages := map[string]bool{}
		for _, raw := range items {
			rec, _ := raw.(map[string]any)
			if rec["unit"] != unitID || rec["unitName"] != "订单服务" || rec["source"] != domain.WorkerRunSourceBackfill {
				t.Fatalf("%s 回溯记录元信息不对：%v", agentID, rec)
			}
			gotStages[rec["stage"].(string)] = true
		}
		for _, ws := range wantStages {
			if !gotStages[ws] {
				t.Fatalf("%s 缺少期望阶段 %q，实际阶段：%v", agentID, ws, gotStages)
			}
		}
	}

	checkAgent("x-ba", 2, 2, 0, 420, "Specify 规格生成", "Clarify 澄清收敛")
	checkAgent("x-fe", 2, 2, 0, 1030, "Plan 方案规划", "AI 自动修复")
	checkAgent("x-reviewer", 1, 1, 0, 290, "AI 代码评审")
	checkAgent("x-qa", 3, 2, 1, 0, "测试执行", "验证页 AI 预审")
	checkAgent("x-ops", 2, 2, 0, 0, "构建产物", "SIT 部署")

	// 同时核对 GET /api/workers/activity 自动聚合了回溯统计。
	respAct, actOut := h.do(t, http.MethodGet, "/api/workers/activity", nil, RoleDA)
	if respAct.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workers/activity HTTP %d: %v", respAct.StatusCode, actOut)
	}
	actItems, _ := actOut["items"].([]any)
	for _, raw := range actItems {
		m, _ := raw.(map[string]any)
		st, _ := m["stats"].(map[string]any)
		switch m["agentId"] {
		case "x-ba":
			if st["totalRuns"] != float64(2) || st["totalTokens"] != float64(420) {
				t.Fatalf("activity 中 x-ba 回溯统计不对：%v", st)
			}
		case "x-qa":
			if st["totalRuns"] != float64(3) || st["failedRuns"] != float64(1) {
				t.Fatalf("activity 中 x-qa 回溯统计不对：%v", st)
			}
		case "x-ops":
			if st["totalRuns"] != float64(2) {
				t.Fatalf("activity 中 x-ops 回溯统计不对：%v", st)
			}
		}
	}
}

func TestWorkerHistoryStrictDedupWithin15SecondsWindow(t *testing.T) {
	unitNames := map[string]string{"fee": "收费服务"}
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	av, err := store.ProjectAgents([]store.Fact{
		{
			Seq: 1, At: base.Add(5 * time.Second).Format(time.RFC3339), Type: store.FactWorkerRunRecorded, Actor: "x-ba",
			Payload: mustJSONBytes(t, domain.WorkerRunRecord{
				RunID:      "wt-ba-1",
				AgentID:    "x-ba",
				Unit:       "fee",
				StoryID:    "US-01",
				Stage:      "Specify 规格生成",
				Model:      "deepseek-v3",
				Success:    true,
				Tokens:     500,
				DurationMs: 1800,
				StartedAt:  base.Add(3 * time.Second).Format(time.RFC3339),
				FinishedAt: base.Add(5 * time.Second).Format(time.RFC3339),
				Source:     domain.WorkerRunSourceLedger,
			}),
		},
		{
			Seq: 2, At: base.Add(15 * time.Second).Format(time.RFC3339), Type: store.FactWorkerRunRecorded, Actor: "x-ba",
			Payload: mustJSONBytes(t, domain.WorkerRunRecord{
				RunID:      "wt-ba-clarify",
				AgentID:    "x-ba",
				Unit:       "fee",
				StoryID:    "US-01",
				Stage:      "Clarify 澄清核查",
				Success:    true,
				FinishedAt: base.Add(15 * time.Second).Format(time.RFC3339),
				Source:     domain.WorkerRunSourceLedger,
			}),
		},
		{
			Seq: 3, At: base.Add(30 * time.Second).Format(time.RFC3339), Type: store.FactWorkerRunRecorded, Actor: "x-ops",
			Payload: mustJSONBytes(t, domain.WorkerRunRecord{
				RunID:      "wt-ops-sit",
				AgentID:    "x-ops",
				Unit:       "fee",
				StoryID:    "",
				Stage:      "SIT 发布",
				Success:    true,
				FinishedAt: base.Add(30 * time.Second).Format(time.RFC3339),
				Source:     domain.WorkerRunSourceLedger,
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	baBackfill := []domain.WorkerRunRecord{
		// 相差 5 秒（<= 15s）-> 应被严格去重丢弃，保留 ledger 记录。
		{
			RunID: "backfill-fee-10", AgentID: "x-ba", Unit: "fee", StoryID: "US-01",
			Stage: "Specify 规格生成", Success: true, Tokens: 500,
			FinishedAt: base.Format(time.RFC3339), Source: domain.WorkerRunSourceBackfill,
		},
		// 刚好相差 15 秒（边界 == 15s）且 Clarify 同义阶段 -> 应去重丢弃。
		{
			RunID: "backfill-fee-11", AgentID: "x-ba", Unit: "fee", StoryID: "US-01",
			Stage: "Clarify 澄清收敛", Success: true,
			FinishedAt: base.Format(time.RFC3339), Source: domain.WorkerRunSourceBackfill,
		},
		// 相差 20 秒（> 15s）-> 属于更早一次真实执行，必须保留。
		{
			RunID: "backfill-fee-09", AgentID: "x-ba", Unit: "fee", StoryID: "US-01",
			Stage: "Specify 规格生成", Success: true, Tokens: 300,
			FinishedAt: base.Add(-15 * time.Second).Format(time.RFC3339), Source: domain.WorkerRunSourceBackfill,
		},
		// 同一时刻但不同 StoryID（US-02）-> 不得误去重，必须保留。
		{
			RunID: "backfill-fee-12", AgentID: "x-ba", Unit: "fee", StoryID: "US-02",
			Stage: "Specify 规格生成", Success: true, Tokens: 200,
			FinishedAt: base.Add(5 * time.Second).Format(time.RFC3339), Source: domain.WorkerRunSourceBackfill,
		},
	}
	// 同时传入一条与 ledger 重复的进程内 recent 记录（相同 runId），验证不会双计。
	baRecent := []domain.WorkerRunRecord{
		{
			RunID: "wt-ba-1", AgentID: "x-ba", Unit: "fee", StoryID: "US-01",
			Stage: "Specify 规格生成", Success: true, Tokens: 500,
			FinishedAt: base.Add(5 * time.Second).Format(time.RFC3339), Source: domain.WorkerRunSourceLedger,
		},
	}

	baRecords, baStats := mergeWorkerAgentHistory("x-ba", av, baRecent, baBackfill, unitNames)
	// 期望保留：wt-ba-1 + wt-ba-clarify + backfill-fee-09 + backfill-fee-12 = 4 条，总 token = 500 + 0 + 300 + 200 = 1000。
	if len(baRecords) != 4 || baStats.TotalRuns != 4 || baStats.SuccessRuns != 4 || baStats.TotalTokens != 1000 {
		t.Fatalf("x-ba 去重聚合结果不对：len=%d stats=%+v records=%+v", len(baRecords), baStats, baRecords)
	}
	for _, r := range baRecords {
		if r.RunID == "backfill-fee-10" || r.RunID == "backfill-fee-11" {
			t.Fatalf("15 秒窗口内重复 backfill 不应保留：%s", r.RunID)
		}
	}

	// 验证 x-ops 的 SIT 发布（ledger）与 SIT 部署（backfill）在 15 秒内严格去重。
	opsBackfill := []domain.WorkerRunRecord{
		{
			RunID: "backfill-fee-20", AgentID: "x-ops", Unit: "fee", StoryID: "",
			Stage: "SIT 部署", Success: true,
			FinishedAt: base.Add(28 * time.Second).Format(time.RFC3339), Source: domain.WorkerRunSourceBackfill,
		},
	}
	opsRecords, opsStats := mergeWorkerAgentHistory("x-ops", av, nil, opsBackfill, unitNames)
	if len(opsRecords) != 1 || opsStats.TotalRuns != 1 || opsRecords[0].Source != domain.WorkerRunSourceLedger {
		t.Fatalf("x-ops 同次发布去重失败：len=%d stats=%+v records=%+v", len(opsRecords), opsStats, opsRecords)
	}
}

func TestWorkerHistoryFiltersLimitAndInvalidParams(t *testing.T) {
	h := newHarness(t)
	for _, id := range domain.PlatformWorkerIDs {
		a := goodAgent()
		a.ID = id
		a.Name = platformWorkerDisplayName(id)
		seedAgent(t, h.st, a, 0, 0)
	}

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	runs := []domain.WorkerRunRecord{
		{RunID: "r1", AgentID: "x-fe", Unit: "fee", StoryID: "US-01", Stage: "Plan 方案规划", Success: true, Tokens: 100, FinishedAt: base.Add(1 * time.Minute).Format(time.RFC3339)},
		{RunID: "r2", AgentID: "x-fe", Unit: "fee", StoryID: "US-02", Stage: "AI 自动修复", Success: false, Tokens: 50, FinishedAt: base.Add(2 * time.Minute).Format(time.RFC3339)},
		{RunID: "r3", AgentID: "x-fe", Unit: "fee", StoryID: "US-03", Stage: "Plan 方案规划", Success: true, Tokens: 200, FinishedAt: base.Add(3 * time.Minute).Format(time.RFC3339)},
		{RunID: "r4", AgentID: "x-fe", Unit: "fee", StoryID: "US-04", Stage: "AI 自动修复", Success: false, Tokens: 70, FinishedAt: base.Add(4 * time.Minute).Format(time.RFC3339)},
		{RunID: "r5", AgentID: "x-fe", Unit: "fee", StoryID: "US-05", Stage: "AI 冲突修复", Success: true, Tokens: 300, FinishedAt: base.Add(5 * time.Minute).Format(time.RFC3339)},
	}
	for _, rec := range runs {
		if _, err := h.st.Append(t.Context(), agentsLog, store.FactWorkerRunRecorded, rec.AgentID, rec); err != nil {
			t.Fatal(err)
		}
	}

	// 1. status=success
	rOk, outOk := h.do(t, http.MethodGet, "/api/workers/x-fe/history?status=success", nil, RoleDA)
	if rOk.StatusCode != http.StatusOK {
		t.Fatalf("status=success HTTP %d: %v", rOk.StatusCode, outOk)
	}
	if outOk["total"] != float64(3) {
		t.Fatalf("status=success total = %v, want 3", outOk["total"])
	}
	itemsOk, _ := outOk["items"].([]any)
	if len(itemsOk) != 3 {
		t.Fatalf("status=success items 数量 = %d, want 3", len(itemsOk))
	}
	for _, raw := range itemsOk {
		if raw.(map[string]any)["success"] != true {
			t.Fatalf("status=success 返回了失败记录：%v", raw)
		}
	}
	// stats 仍应反映全量 5 条记录（3 成功 + 2 失败）。
	stOk, _ := outOk["stats"].(map[string]any)
	if stOk["totalRuns"] != float64(5) || stOk["successRuns"] != float64(3) || stOk["failedRuns"] != float64(2) || stOk["totalTokens"] != float64(720) {
		t.Fatalf("status=success 下 stats 应保留全量统计：%v", stOk)
	}

	// 2. status=failed
	rFail, outFail := h.do(t, http.MethodGet, "/api/workers/x-fe/history?status=failed", nil, RoleDA)
	if rFail.StatusCode != http.StatusOK || outFail["total"] != float64(2) {
		t.Fatalf("status=failed 失败：HTTP %d out=%v", rFail.StatusCode, outFail)
	}
	itemsFail, _ := outFail["items"].([]any)
	if len(itemsFail) != 2 || itemsFail[0].(map[string]any)["runId"] != "r4" || itemsFail[1].(map[string]any)["runId"] != "r2" {
		t.Fatalf("status=failed 排序或内容不对：%v", itemsFail)
	}

	// 3. limit 切片与倒序排列
	rLim, outLim := h.do(t, http.MethodGet, "/api/workers/x-fe/history?status=all&limit=2", nil, RoleDA)
	if rLim.StatusCode != http.StatusOK || outLim["total"] != float64(5) {
		t.Fatalf("limit=2 失败：HTTP %d out=%v", rLim.StatusCode, outLim)
	}
	itemsLim, _ := outLim["items"].([]any)
	if len(itemsLim) != 2 || itemsLim[0].(map[string]any)["runId"] != "r5" || itemsLim[1].(map[string]any)["runId"] != "r4" {
		t.Fatalf("limit=2 应按 finishedAt 倒序返回最新 2 条：%v", itemsLim)
	}

	// 4. 空历史员工返回空数组而非 null
	rEmpty, outEmpty := h.do(t, http.MethodGet, "/api/workers/x-ui/history", nil, RoleDA)
	if rEmpty.StatusCode != http.StatusOK || outEmpty["total"] != float64(0) {
		t.Fatalf("x-ui 空历史失败：HTTP %d out=%v", rEmpty.StatusCode, outEmpty)
	}
	if _, ok := outEmpty["items"].([]any); !ok {
		t.Fatalf("空历史 items 应为空数组而非 null：%v", outEmpty)
	}

	// 5. 非法员工 ID 返回 404，非法查询参数返回 400
	for _, badID := range []string{"qa-agent", "dun-agent", "unknown-worker"} {
		r404, _ := h.do(t, http.MethodGet, "/api/workers/"+badID+"/history", nil, RoleDA)
		if r404.StatusCode != http.StatusNotFound {
			t.Fatalf("非法员工 ID %q 应返回 404，实际 %d", badID, r404.StatusCode)
		}
	}
	if rBadSt, _ := h.do(t, http.MethodGet, "/api/workers/x-fe/history?status=pending", nil, RoleDA); rBadSt.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 status 应返回 400，实际 %d", rBadSt.StatusCode)
	}
	if rBadLim, _ := h.do(t, http.MethodGet, "/api/workers/x-fe/history?limit=0", nil, RoleDA); rBadLim.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 limit 应返回 400，实际 %d", rBadLim.StatusCode)
	}
}

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
