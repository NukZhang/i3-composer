package bff

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 「当前任务」与「判不了」（Gitee #IL2RJ3）。
//
// 工厂卡片要能一进页面就答「这一位现在在哪个单元·工作项·阶段」。判据有两条边：
//   - 有在途任务时按在途任务报（running=true）；
//   - 空闲时退回账本里最近一条执行记录（running=false，页面标「最近一次」）；
//   - 两条都没有时 unknown=true —— 页面显示「判不了」，不能把「读不到」说成「没有任务」。

func activityItemsByAgent(t *testing.T, s *Server) map[string]map[string]any {
	t.Helper()
	resp, out := doServerJSON(t, s, http.MethodGet, "/api/workers/activity", RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workers/activity HTTP %d: %v", resp.StatusCode, out)
	}
	items, _ := out["items"].([]any)
	byID := map[string]map[string]any{}
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		if id, ok := m["agentId"].(string); ok {
			byID[id] = m
		}
	}
	return byID
}

func TestWorkersActivityReportsCurrentTask(t *testing.T) {
	h := newHarness(t)
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "fee", Name: "收费服务", Kind: "pbc", Proj: store.DefaultProject,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 没有任何执行记录时如实判不了，而不是伪造一个空任务。
	for _, id := range domain.PlatformWorkerIDs {
		task, ok := activityItemsByAgent(t, h.bff)[id]["currentTask"].(map[string]any)
		if !ok {
			t.Fatalf("%s 缺少 currentTask 字段", id)
		}
		if task["unknown"] != true || task["reason"] == "" {
			t.Fatalf("%s 无记录时应 unknown=true 并给出原因：%v", id, task)
		}
	}

	// 2. 在途任务就是当前任务：单元名、工作项、阶段、模型都要带出来。
	end := h.bff.BeginWorkerTask("x-qa", "fee", "US-07", "测试执行", "跑 BDD 验收", "deepseek-v3")
	live := activityItemsByAgent(t, h.bff)["x-qa"]["currentTask"].(map[string]any)
	if live["running"] != true || live["unit"] != "fee" || live["unitName"] != "收费服务" ||
		live["storyId"] != "US-07" || live["stage"] != "测试执行" {
		t.Fatalf("在途任务的当前任务字段不对：%v", live)
	}
	end(true, 120)
	h.bff.waitWorkerHistoryPersisted()

	// 3. 任务结束后退回「最近一次」，并把 running 标成 false，页面据此写「最近一次 · 已结束」。
	h.bff.invalidateWorkerHistoryCache()
	recent := activityItemsByAgent(t, h.bff)["x-qa"]["currentTask"].(map[string]any)
	if recent["running"] == true {
		t.Fatalf("已结束的任务不应标成 running：%v", recent)
	}
	if recent["unit"] != "fee" || recent["storyId"] != "US-07" || recent["finishedAt"] == "" {
		t.Fatalf("最近一次任务字段不对：%v", recent)
	}
	if recent["unknown"] == true {
		t.Fatalf("有账本记录时应可判，不该回 unknown：%v", recent)
	}
}

func TestWorkersActivityCurrentTaskPrefersLatestActive(t *testing.T) {
	h := newHarness(t)
	// 同一名员工并发两项任务：当前任务取开始时间最晚的那一条，而不是列表里的第一条。
	first := h.bff.BeginWorkerTask("x-fe", "fee", "US-01", "Plan 方案规划", "先起的任务", "deepseek-v3")
	time.Sleep(5 * time.Millisecond)
	second := h.bff.BeginWorkerTask("x-fe", "fee", "US-02", "编码实现", "后起的任务", "deepseek-v3")

	task := activityItemsByAgent(t, h.bff)["x-fe"]["currentTask"].(map[string]any)
	if task["storyId"] != "US-02" || task["stage"] != "编码实现" {
		t.Fatalf("并发任务下当前任务应取最晚开始的一条：%v", task)
	}
	first(true, 1)
	second(true, 1)
	h.bff.waitWorkerHistoryPersisted()
}

func TestWorkersActivityCurrentTaskSurvivesRestart(t *testing.T) {
	h := newHarness(t)
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "fee", Name: "收费服务", Kind: "pbc", Proj: store.DefaultProject,
	}); err != nil {
		t.Fatal(err)
	}
	end := h.bff.BeginWorkerTask("x-ops", "fee", "US-09", "构建产物", "打镜像", "deepseek-v3")
	end(true, 64)
	h.bff.waitWorkerHistoryPersisted()

	// 新进程（进程内 tracker 为空）：当前任务必须从账本读回，不能因为重启就判不了。
	restarted := NewServer(h.st, h.bff.Dapr, h.bff.Sess, h.bff.Comp)
	task := activityItemsByAgent(t, restarted)["x-ops"]["currentTask"].(map[string]any)
	if task["unknown"] == true || task["unit"] != "fee" || task["storyId"] != "US-09" {
		body, _ := json.Marshal(task)
		t.Fatalf("重启后当前任务判不了：%s", body)
	}
	if task["unitName"] != "收费服务" || task["source"] != domain.WorkerRunSourceLedger {
		t.Fatalf("重启后当前任务的单元名/来源不对：%v", task)
	}
}