package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestWorkerActivityTrackerConcurrentTasksAndIdempotentFinish(t *testing.T) {
	var eventsMu sync.Mutex
	var events []string
	tracker := NewWorkerActivityTracker(func(eventType string, payload map[string]any) {
		eventsMu.Lock()
		events = append(events, eventType)
		eventsMu.Unlock()
	})

	const workers = 12
	var wg sync.WaitGroup
	finishes := make([]func(bool, int), workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			finishes[idx] = tracker.BeginTask("x-fe", "fee", "US-01", "implement", "并发生成代码", "deepseek-v3")
		}(i)
	}
	wg.Wait()

	tasks, _ := tracker.Snapshot("x-fe")
	if len(tasks) != workers {
		t.Fatalf("期望 %d 个并发活跃任务，实际 %d", workers, len(tasks))
	}

	// 每个 finish 连续调用两次，验证幂等防重复记账。
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ok := idx%3 != 0
			finishes[idx](ok, 100)
			finishes[idx](ok, 100)
		}(i)
	}
	wg.Wait()

	tasks, stats := tracker.Snapshot("x-fe")
	if len(tasks) != 0 {
		t.Fatalf("任务全部结束后活跃数应为 0，实际 %d", len(tasks))
	}
	if stats.TotalRuns != workers || stats.SuccessRuns != 8 || stats.FailedRuns != 4 || stats.TotalTokens != workers*100 || stats.LastRunAt == "" {
		t.Fatalf("统计结果不符（幂等防重失败）：%+v", stats)
	}
	eventsMu.Lock()
	eventCount := len(events)
	eventsMu.Unlock()
	if eventCount != workers*2 {
		t.Fatalf("期望广播 %d 次 worker.activity（开始+结束），实际 %d", workers*2, eventCount)
	}
}

func TestWorkerActivityTrackerDynamicConcurrencySemaphore(t *testing.T) {
	tracker := NewWorkerActivityTracker(nil)

	// 1. 严格限制并发不超过 limit=2。
	var current, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := tracker.AcquireSlot(t.Context(), "x-reviewer", 2)
			if err != nil {
				t.Errorf("AcquireSlot 失败：%v", err)
				return
			}
			// 双重调用 release 验证幂等性。
			defer func() {
				rel()
				rel()
			}()
			c := current.Add(1)
			for {
				p := peak.Load()
				if c <= p || peak.CompareAndSwap(p, c) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			current.Add(-1)
		}()
	}
	wg.Wait()
	if peak.Load() > 2 {
		t.Fatalf("并发峰值 %d 超过上限 2", peak.Load())
	}

	// 2. 验证 ctx 取消立即返回且不阻塞后续等待者。
	rel1, err := tracker.AcquireSlot(t.Context(), "x-qa", 1)
	if err != nil {
		t.Fatalf("首次获取槽位失败：%v", err)
	}
	cancelCtx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, err := tracker.AcquireSlot(cancelCtx, "x-qa", 1); err == nil {
		t.Fatal("槽位满且 ctx 超时时应返回错误")
	}

	// 3. 验证运行期调高上限平滑唤醒阻塞协程。
	acquired := make(chan func(), 1)
	go func() {
		rel2, err := tracker.AcquireSlot(t.Context(), "x-qa", 1)
		if err == nil {
			acquired <- rel2
		}
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-acquired:
		t.Fatal("上限为 1 时第二个协程不应提前拿到槽位")
	default:
	}
	tracker.UpdateConcurrencyLimit("x-qa", 2)
	select {
	case rel2 := <-acquired:
		rel2()
	case <-time.After(500 * time.Millisecond):
		t.Fatal("调高上限到 2 后等待协程未被唤醒")
	}
	rel1()
}

func TestWorkerConfigAPIsPersistenceValidationAndActivity(t *testing.T) {
	h := newHarness(t)
	// 种入全部 7 名平台员工（含 x-reviewer、x-architect）。
	for _, id := range domain.PlatformWorkerIDs {
		a := goodAgent()
		a.ID = id
		a.Name = "员工-" + id
		a.Spe = "职责-" + id
		seedAgent(t, h.st, a, 0, 0)
	}

	var seenModel string
	var seenSystem string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string                           `json:"model"`
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		seenModel = in.Model
		if len(in.Messages) > 0 {
			seenSystem = in.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"req-rev","model":"` + in.Model + `","choices":[{"finish_reason":"stop","message":{"content":"## 评审结论\n通过"}}],"usage":{"total_tokens":88}}`))
	}))
	t.Cleanup(upstream.Close)
	prepareWorkerHarness(t, h, upstream.URL)

	// 1. GET /api/workers/config 默认返回全部 7 名员工。
	resp, cfgOut := h.do(t, http.MethodGet, "/api/workers/config", nil, RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workers/config HTTP %d: %v", resp.StatusCode, cfgOut)
	}
	if cfgOut["defaultModel"] != "test-model" {
		t.Fatalf("defaultModel = %v, want test-model", cfgOut["defaultModel"])
	}
	workersMap, _ := cfgOut["workers"].(map[string]any)
	if len(workersMap) != len(domain.PlatformWorkerIDs) {
		t.Fatalf("应返回 %d 名平台员工配置，实际 %d", len(domain.PlatformWorkerIDs), len(workersMap))
	}

	// 2. 权限与参数校验：访客 403、未知员工 404、非法参数 400。
	reqGuest := httptest.NewRequest(http.MethodPatch, "/api/workers/x-reviewer/config", strings.NewReader(`{"maxConcurrency":5}`))
	recGuest := httptest.NewRecorder()
	h.bff.Handler().ServeHTTP(recGuest, reqGuest)
	if recGuest.Code != http.StatusForbidden {
		t.Fatalf("未签名访客修改配置应返回 403，实际 %d", recGuest.Code)
	}
	respNotFound, _ := h.do(t, http.MethodPatch, "/api/workers/qa-agent/config", map[string]any{"maxConcurrency": 2}, RoleSA)
	if respNotFound.StatusCode != http.StatusNotFound {
		t.Fatalf("非平台员工应返回 404，实际 %d", respNotFound.StatusCode)
	}
	for _, bad := range []map[string]any{
		{"maxConcurrency": 0},
		{"maxConcurrency": 11},
		{"maxReworkRounds": 0},
		{"maxReworkRounds": 6},
		{"reviewStrictness": "ultra"},
		{"modelOverride": "bad\nmodel"},
	} {
		rBad, _ := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", bad, RoleSA)
		if rBad.StatusCode != http.StatusBadRequest {
			t.Fatalf("非法参数 %v 应返回 400，实际 %d", bad, rBad.StatusCode)
		}
	}

	// 3. 合法 PATCH 持久化到 agents 账本并广播 SSE。
	sseCh := make(chan string, 16)
	h.bff.mu.Lock()
	h.bff.subs[sseCh] = struct{}{}
	h.bff.mu.Unlock()
	t.Cleanup(func() {
		h.bff.mu.Lock()
		delete(h.bff.subs, sseCh)
		h.bff.mu.Unlock()
	})

	respPatch, patchOut := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
		"modelOverride":     "deepseek-r1-reviewer",
		"systemPromptExtra": "必须逐行核查 SQL 迁移与事务边界",
		"maxConcurrency":    4,
		"reviewStrictness":  "strict",
	}, RoleSA)
	if respPatch.StatusCode != http.StatusOK {
		t.Fatalf("PATCH 失败 HTTP %d: %v", respPatch.StatusCode, patchOut)
	}
	if patchOut["effectiveModel"] != "deepseek-r1-reviewer" {
		t.Fatalf("effectiveModel = %v, want deepseek-r1-reviewer", patchOut["effectiveModel"])
	}

	// 核对账本中已真实落盘 FactWorkerConfigUpdated。
	facts, err := h.st.Load(t.Context(), agentsLog)
	if err != nil {
		t.Fatal(err)
	}
	hasConfigFact := false
	for _, f := range facts {
		if f.Type == store.FactWorkerConfigUpdated {
			hasConfigFact = true
		}
	}
	if !hasConfigFact {
		t.Fatal("agents 账本未落盘 worker.config.updated 事实")
	}

	// 核对 SSE 收到 worker.config.updated。
	sawConfigSSE := false
	for i := 0; i < 4; i++ {
		select {
		case msg := <-sseCh:
			if strings.Contains(msg, "worker.config.updated") {
				sawConfigSSE = true
			}
		default:
		}
	}
	if !sawConfigSSE {
		t.Fatal("PATCH 配置后应广播 worker.config.updated SSE 事件")
	}

	// 4. 手动派发 x-reviewer 任务应命中覆盖模型、追加补充提示词、不污染全局默认模型，并记录运行统计。
	respWork, workOut := h.do(t, http.MethodPost, "/api/agents/x-reviewer/work", map[string]any{
		"task": "请评审新增的仓储层实现",
	}, RoleDA)
	if respWork.StatusCode != http.StatusOK {
		t.Fatalf("x-reviewer 手动派发失败 HTTP %d: %v", respWork.StatusCode, workOut)
	}
	if seenModel != "deepseek-r1-reviewer" {
		t.Fatalf("上游应收到覆盖模型 deepseek-r1-reviewer，实际 %q", seenModel)
	}
	if !strings.Contains(seenSystem, "必须逐行核查 SQL 迁移与事务边界") {
		t.Fatalf("系统提示词应注入补充提示词，实际 %q", seenSystem)
	}
	if h.bff.WorkerModel.Name() != "test-model" {
		t.Fatalf("全局 WorkerModel 不得被单次覆盖污染，实际 %q", h.bff.WorkerModel.Name())
	}

	// 5. 核对 GET /api/agents/{id} 的 worker 字段完整对齐前后端契约。
	respAg, agOut := h.do(t, http.MethodGet, "/api/agents/x-reviewer", nil, RoleDA)
	if respAg.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/agents/x-reviewer HTTP %d", respAg.StatusCode)
	}
	wView, _ := agOut["worker"].(map[string]any)
	if wView["model"] != "deepseek-r1-reviewer" || wView["defaultModel"] != "test-model" ||
		wView["modelOverride"] != "deepseek-r1-reviewer" || wView["reviewStrictness"] != "strict" ||
		wView["maxConcurrency"] != float64(4) || wView["enabled"] != true ||
		wView["running"] != false || wView["activeCount"] != float64(0) || wView["canRun"] != true {
		t.Fatalf("workerStatus 字段不符：%v", wView)
	}
	statsView, _ := wView["stats"].(map[string]any)
	if statsView["totalRuns"] != float64(1) || statsView["successRuns"] != float64(1) || statsView["totalTokens"] != float64(88) {
		t.Fatalf("workerStatus.stats 不符：%v", statsView)
	}

	// 6. 核对 GET /api/workers/activity 返回全部 7 名员工的实时运行态。
	finishLive := h.bff.BeginWorkerTask("x-fe", "fee", "US-02", "rework", "自动修复第 1 轮", "test-model")
	defer finishLive(true, 15)

	respAct, actOut := h.do(t, http.MethodGet, "/api/workers/activity", nil, RoleDA)
	if respAct.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workers/activity HTTP %d: %v", respAct.StatusCode, actOut)
	}
	items, _ := actOut["items"].([]any)
	if len(items) != len(domain.PlatformWorkerIDs) {
		t.Fatalf("activity 应返回 %d 名平台员工，实际 %d", len(domain.PlatformWorkerIDs), len(items))
	}
	foundFE := false
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		if it["agentId"] == "x-fe" {
			foundFE = true
			if it["running"] != true || it["activeCount"] != float64(1) {
				t.Fatalf("x-fe 活跃运行态不对：%v", it)
			}
		}
	}
	if !foundFE {
		t.Fatal("activity 列表中未找到 x-fe")
	}

	// 7. 停用员工后，ResolveWorkerRuntime 返回 Enabled=false 且手动派发被拦截（409），且不覆盖未传字段。
	respDisable, _ := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
		"enabled": false,
	}, RoleSA)
	if respDisable.StatusCode != http.StatusOK {
		t.Fatalf("停用员工失败 HTTP %d", respDisable.StatusCode)
	}
	rt, err := h.bff.ResolveWorkerRuntime(t.Context(), "x-reviewer")
	if err != nil {
		t.Fatalf("ResolveWorkerRuntime 失败：%v", err)
	}
	if rt.Enabled || rt.Config.ModelOverride != "deepseek-r1-reviewer" || rt.Config.MaxConcurrency != 4 {
		t.Fatalf("部分更新应保留既有配置并正确返回 Enabled=false：%+v", rt)
	}
	respBlocked, _ := h.do(t, http.MethodPost, "/api/agents/x-reviewer/work", map[string]any{
		"task": "停用后不应执行",
	}, RoleDA)
	if respBlocked.StatusCode != http.StatusConflict {
		t.Fatalf("停用员工手动派发应返回 409，实际 %d", respBlocked.StatusCode)
	}
}

func TestGetWorkersActivityCleanEnvFallbackAndLedgerOverride(t *testing.T) {
	h := newHarness(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	prepareWorkerHarness(t, h, upstream.URL)

	// 1. 洁净环境（未灌入演示种子数据）下 GET /api/agents 保持返回空数组，不改动原有接口契约。
	respAgents, agentsOut := h.do(t, http.MethodGet, "/api/agents", nil, RoleDA)
	if respAgents.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/agents HTTP %d: %v", respAgents.StatusCode, agentsOut)
	}
	if list, _ := agentsOut["agents"].([]any); len(list) != 0 {
		t.Fatalf("空账本下 GET /api/agents 应返回空数组，实际 %d 条", len(list))
	}

	// 2. 空账本下 GET /api/workers/activity 仍返回全部 7 名平台员工，且每名均携带非空 prompt/name/spe/role/canRun。
	respAct, actOut := h.do(t, http.MethodGet, "/api/workers/activity", nil, RoleDA)
	if respAct.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workers/activity HTTP %d: %v", respAct.StatusCode, actOut)
	}
	if actOut["defaultModel"] != "test-model" {
		t.Fatalf("defaultModel = %v, want test-model", actOut["defaultModel"])
	}
	items, _ := actOut["items"].([]any)
	if len(items) != len(domain.PlatformWorkerIDs) {
		t.Fatalf("空账本下 activity 应返回 %d 名平台员工，实际 %d", len(domain.PlatformWorkerIDs), len(items))
	}
	for i, wantID := range domain.PlatformWorkerIDs {
		it, _ := items[i].(map[string]any)
		if it["agentId"] != wantID {
			t.Fatalf("items[%d].agentId = %v, want %q", i, it["agentId"], wantID)
		}
		prompt, _ := it["prompt"].(string)
		name, _ := it["name"].(string)
		spe, _ := it["spe"].(string)
		role, _ := it["role"].(string)
		if strings.TrimSpace(prompt) == "" {
			t.Fatalf("空账本下平台员工 %s 缺少基础职责提示词 prompt：%v", wantID, it)
		}
		if strings.TrimSpace(name) == "" || strings.TrimSpace(spe) == "" || strings.TrimSpace(role) == "" {
			t.Fatalf("空账本下平台员工 %s 缺少展示元数据：%v", wantID, it)
		}
		if it["effectiveModel"] != "test-model" {
			t.Fatalf("平台员工 %s effectiveModel = %v, want test-model", wantID, it["effectiveModel"])
		}
		if it["canRun"] != true {
			t.Fatalf("平台员工 %s canRun 应为 true，实际 %v", wantID, it["canRun"])
		}
		cfg, _ := it["config"].(map[string]any)
		if cfg["enabled"] != true || cfg["maxConcurrency"] != float64(domain.DefaultWorkerMaxConcurrency) {
			t.Fatalf("平台员工 %s 默认 config 不符：%v", wantID, cfg)
		}
	}

	// 3. 若账本中存在某员工自定义 prompt，优先返回账本 prompt，其余未登记员工仍回退内置默认 prompt。
	customBA := goodAgent()
	customBA.ID = "x-ba"
	customBA.Name = "账本定制业务分析"
	customBA.Prompt = "账本自定义基础职责提示词"
	seedAgent(t, h.st, customBA, 0, 0)

	respAct2, actOut2 := h.do(t, http.MethodGet, "/api/workers/activity", nil, RoleDA)
	if respAct2.StatusCode != http.StatusOK {
		t.Fatalf("第二次 GET /api/workers/activity HTTP %d: %v", respAct2.StatusCode, actOut2)
	}
	items2, _ := actOut2["items"].([]any)
	if len(items2) != len(domain.PlatformWorkerIDs) {
		t.Fatalf("期望 %d 名平台员工，实际 %d", len(domain.PlatformWorkerIDs), len(items2))
	}
	// 顺序以 domain.PlatformWorkerIDs 为准，下标不能写死：新增员工会整体后移。
	itemsByID := map[string]map[string]any{}
	for _, raw := range items2 {
		m, _ := raw.(map[string]any)
		if id, ok := m["agentId"].(string); ok {
			itemsByID[id] = m
		}
	}
	baItem, _ := itemsByID["x-ba"]
	if baItem["name"] != "账本定制业务分析" || baItem["prompt"] != "账本自定义基础职责提示词" {
		t.Fatalf("应优先取账本中 x-ba 的 name/prompt：%v", baItem)
	}
	feItem, _ := itemsByID["x-fe"]
	if prompt, _ := feItem["prompt"].(string); strings.TrimSpace(prompt) == "" {
		t.Fatalf("未登记在账本的 x-fe 仍应回退默认 prompt：%v", feItem)
	}
}
