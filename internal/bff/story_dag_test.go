package bff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func setupDAGUnit(t *testing.T, unitID string) *harness {
	t.Helper()
	h := newHarness(t)
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": unitID, "name": "DAG 调度测试单元", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建测试单元 %s 失败：%d %v", unitID, resp.StatusCode, out)
	}
	return h
}

func appendDAGStory(t *testing.T, h *harness, unitID, id, title string, dependsOn, data []string) {
	t.Helper()
	appendTestItem(t, h, unitID, store.Item{
		ID: id, Title: title, PT: 3, St: "todo", Owner: "—", Kind: "Story",
		PBC: unitID, Type: "feature", Mode: "fast", Env: "test", Run: "idea",
		DependsOn: dependsOn,
		Data:      data,
		Accept:    []string{"当触发交付时，则输出可验证结果"},
		AcceptBy:  "BA 业务",
		ComplyBy:  "SA 系统",
	})
}

func TestStoryDAGAPIAnalyzeBatchAndParallelLaunch(t *testing.T) {
	h := setupDAGUnit(t, "dag")
	appendDAGStory(t, h, "dag", "US-14", "基础账单模型", nil, []string{"orders"})
	appendDAGStory(t, h, "dag", "US-15", "通知模板管理", nil, []string{"orders"})
	appendDAGStory(t, h, "dag", "US-16", "账单核销接口", []string{"US-14"}, []string{"settlements"})

	var (
		mu      sync.Mutex
		started []StoryStartRequest
	)
	h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
		mu.Lock()
		started = append(started, req)
		mu.Unlock()
		return nil
	})

	// 订阅 SSE 通道验证广播。
	sseCh := make(chan string, 32)
	h.bff.mu.Lock()
	h.bff.subs[sseCh] = struct{}{}
	h.bff.mu.Unlock()
	t.Cleanup(func() {
		h.bff.mu.Lock()
		delete(h.bff.subs, sseCh)
		h.bff.mu.Unlock()
	})

	// 1. GET /api/units/dag/story-dag 初始状态应为 idle、mergeMode=auto、maxParallel=3。
	getResp, getOut := h.do(t, http.MethodGet, "/api/units/dag/story-dag", nil, RoleBA)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /story-dag 期望 200，实际 %d %v", getResp.StatusCode, getOut)
	}
	if getOut["unit"] != "dag" || getOut["mergeMode"] != "auto" || getOut["maxParallel"].(float64) != 3 {
		t.Fatalf("GET /story-dag 顶层字段不符：%v", getOut)
	}
	batchMap := getOut["batch"].(map[string]any)
	if batchMap["status"] != "idle" {
		t.Fatalf("初始批次应为 idle，实际 %v", batchMap)
	}
	if _, ok := getOut["mergeQueue"].([]any); !ok {
		t.Fatalf("mergeQueue 应为 JSON 数组：%v", getOut["mergeQueue"])
	}

	// 2. POST /api/units/dag/story-dag/analyze（空 storyIds 自动分析全部未完成 Story）。
	anaResp, anaOut := h.do(t, http.MethodPost, "/api/units/dag/story-dag/analyze", map[string]any{}, RoleBA)
	if anaResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /story-dag/analyze 期望 200，实际 %d %v", anaResp.StatusCode, anaOut)
	}
	if anaOut["mergeMode"] != "auto" {
		t.Fatalf("analyze mergeMode=%v，期望 auto", anaOut["mergeMode"])
	}
	readyRaw := anaOut["readyIds"].([]any)
	if len(readyRaw) != 2 || readyRaw[0] != "US-14" || readyRaw[1] != "US-15" {
		t.Fatalf("analyze readyIds 不符：%v", readyRaw)
	}
	planMap := anaOut["plan"].(map[string]any)
	softRaw := planMap["softConflicts"].([]any)
	if len(softRaw) != 1 {
		t.Fatalf("US-14 与 US-15 共享 orders 应识别 1 条 softConflict，实际 %v", softRaw)
	}

	// 3. POST /api/units/dag/story-dag/batch 并行启动无依赖 Story，未绑定 Git 仓库时优雅降级。
	batchResp, batchOut := h.do(t, http.MethodPost, "/api/units/dag/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-14", "US-15", "US-16"},
		"maxParallel": 3,
		"mergeMode":   "auto",
	}, RoleDA)
	if batchResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /story-dag/batch 期望 200，实际 %d %v", batchResp.StatusCode, batchOut)
	}
	batchID, _ := batchOut["batchId"].(string)
	if !strings.HasPrefix(batchID, "BATCH-") {
		t.Fatalf("batchId 不合法：%v", batchOut)
	}
	startedRaw := batchOut["startedIds"].([]any)
	queuedRaw := batchOut["queuedIds"].([]any)
	if len(startedRaw) != 2 || startedRaw[0] != "US-14" || startedRaw[1] != "US-15" {
		t.Fatalf("batch startedIds 不符：%v", startedRaw)
	}
	if len(queuedRaw) != 1 || queuedRaw[0] != "US-16" {
		t.Fatalf("batch queuedIds 不符：%v", queuedRaw)
	}

	mu.Lock()
	if len(started) != 2 || started[0].RepoBound || started[0].FallbackReason == "" {
		t.Fatalf("未绑定仓库应记录优雅降级原因：%+v", started)
	}
	mu.Unlock()

	// 核对 SSE 收到 story.dag.updated 广播。
	sawDAGEvent := false
	for {
		select {
		case msg := <-sseCh:
			if strings.Contains(msg, `"type":"story.dag.updated"`) && strings.Contains(msg, batchID) {
				sawDAGEvent = true
			}
		default:
			goto checkedSSE
		}
	}
checkedSSE:
	if !sawDAGEvent {
		t.Fatal("启动批次后应广播 story.dag.updated SSE 事件")
	}
}

func TestStoryDAGBatchValidationRejectsCycleAndMissingDeps(t *testing.T) {
	h := setupDAGUnit(t, "dagerr")
	appendDAGStory(t, h, "dagerr", "US-A", "环A", []string{"US-B"}, nil)
	appendDAGStory(t, h, "dagerr", "US-B", "环B", []string{"US-A"}, nil)
	appendDAGStory(t, h, "dagerr", "US-C", "缺依赖", []string{"US-99"}, nil)

	// 1. 环依赖返回 400 + cyclePath。
	r1, out1 := h.do(t, http.MethodPost, "/api/units/dagerr/story-dag/batch", map[string]any{
		"storyIds": []string{"US-A", "US-B"},
	}, RoleDA)
	if r1.StatusCode != http.StatusBadRequest {
		t.Fatalf("环依赖批次期望 400，实际 %d %v", r1.StatusCode, out1)
	}
	if cp, ok := out1["cyclePath"].([]any); !ok || len(cp) < 3 {
		t.Fatalf("环依赖 400 应携带 cyclePath：%v", out1)
	}

	// 2. 缺失前置依赖返回 400 + missingDeps。
	r2, out2 := h.do(t, http.MethodPost, "/api/units/dagerr/story-dag/batch", map[string]any{
		"storyIds": []string{"US-C"},
	}, RoleDA)
	if r2.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺失前置依赖批次期望 400，实际 %d %v", r2.StatusCode, out2)
	}
	md, ok := out2["missingDeps"].(map[string]any)
	if !ok || md["US-C"] == nil {
		t.Fatalf("缺失依赖 400 应携带 missingDeps：%v", out2)
	}

	// 3. 非法 mergeMode 返回 400，不存在单元返回 404。
	if r3, _ := h.do(t, http.MethodPatch, "/api/units/dagerr/merge-mode", map[string]any{"mergeMode": "turbo"}, RoleDA); r3.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 mergeMode 期望 400，实际 %d", r3.StatusCode)
	}
	if r4, _ := h.do(t, http.MethodGet, "/api/units/nope/story-dag", nil, RoleBA); r4.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在单元期望 404，实际 %d", r4.StatusCode)
	}
}

func TestStoryDAGBatchWithWorktreeAndUpstreamMergeAutoWakeup(t *testing.T) {
	h := setupDAGUnit(t, "dagwt")
	// 依赖拓扑：US-14 / US-15 无依赖；US-16 依赖 US-14；US-17 依赖 US-15 与 US-16。
	appendDAGStory(t, h, "dagwt", "US-14", "模型基础", nil, nil)
	appendDAGStory(t, h, "dagwt", "US-15", "权限规则", nil, nil)
	appendDAGStory(t, h, "dagwt", "US-16", "账单计算", []string{"US-14"}, nil)
	appendDAGStory(t, h, "dagwt", "US-17", "对账报表", []string{"US-15", "US-16"}, nil)

	remoteBare, seedDir := setupLocalBareOriginRepo(t)
	wtMgr := gitwt.NewManager(t.TempDir())
	mockSCM := newFakeStorySCM()
	mockSCM.mergeFn = func(_ context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
		runGitTestCmd(t, seedDir, "fetch", "origin")
		var headBranch string
		for _, rv := range mockSCM.reviewsByKey {
			if rv.Number == req.Ref.Number {
				headBranch = rv.Head
				break
			}
		}
		runGitTestCmd(t, seedDir, "checkout", "main")
		runGitTestCmd(t, seedDir, "reset", "--hard", "origin/main")
		runGitTestCmd(t, seedDir, "merge", "--squash", "origin/"+headBranch)
		runGitTestCmd(t, seedDir, "commit", "-m", req.CommitTitle)
		sha := runGitTestCmd(t, seedDir, "rev-parse", "HEAD")
		runGitTestCmd(t, seedDir, "push", "origin", "main")
		return scm.MergeResult{Merged: true, MergeCommitSHA: sha}, nil
	}

	repoCfg := gitwt.RepoConfig{
		UnitID:      "dagwt",
		RemoteURL:   remoteBare,
		BaseBranch:  "main",
		AuthorName:  "i3 Composer",
		AuthorEmail: "i3-composer@localhost",
	}

	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wtMgr,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, _ string) (unitGitTarget, bool, error) {
			return unitGitTarget{
				RepoConfig: repoCfg,
				SCMRef:     scm.Ref{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repo: "i3/dagwt"},
				BaseBranch: "main",
			}, true, nil
		},
		SyncMainToLedger: h.bff.syncMergedMainToLedger,
	})

	var (
		mu          sync.Mutex
		startedReqs = map[string]StoryStartRequest{}
	)
	h.bff.ConfigureStoryDAGHooks(mq, func(_ context.Context, req StoryStartRequest) error {
		mu.Lock()
		startedReqs[req.StoryID] = req
		mu.Unlock()
		return nil
	})

	// 1. 启动批次（maxParallel=3，auto 模式）：US-14 & US-15 获得隔离 worktree 并行启动，US-16 & US-17 排队。
	resp, out := h.do(t, http.MethodPost, "/api/units/dagwt/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-14", "US-15", "US-16", "US-17"},
		"maxParallel": 3,
		"mergeMode":   "auto",
	}, RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启动批次失败：%d %v", resp.StatusCode, out)
	}

	mu.Lock()
	req14, ok14 := startedReqs["US-14"]
	req15, ok15 := startedReqs["US-15"]
	mu.Unlock()
	if !ok14 || !ok15 || !req14.RepoBound || !req15.RepoBound {
		t.Fatalf("US-14 与 US-15 应均绑定仓库并启动：req14=%+v req15=%+v", req14, req15)
	}
	if req14.Branch != "i3/story/US-14" || req15.Branch != "i3/story/US-15" || req14.WorktreePath == req15.WorktreePath {
		t.Fatalf("US-14 与 US-15 应拥有独立分支与隔离 worktree：req14=%+v req15=%+v", req14, req15)
	}

	// 2. US-14 在其独立 worktree 写文件并入队自动合入 main -> 自动唤醒 US-16！
	if err := os.WriteFile(filepath.Join(req14.WorktreePath, "us14.txt"), []byte("done-14\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e14, woke14, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID: "dagwt", StoryID: "US-14", Title: "模型基础", WorktreePath: req14.WorktreePath,
	})
	if err != nil || e14.Status != MergeStatusMerged {
		t.Fatalf("US-14 自动合入失败：entry=%+v err=%v", e14, err)
	}
	if !slices.Equal(woke14, []string{"US-16"}) {
		t.Fatalf("US-14 合入后应自动唤醒 US-16，实际 %v", woke14)
	}
	// 验证账本已回流 FactRepoCommitted 与 FactItemVerified。
	facts, _ := h.st.Load(context.Background(), "dagwt")
	v, _ := store.Project("dagwt", facts)
	if v.LastRepoSync == nil || v.LastRepoSync.RepoCommit != e14.MergeCommitSHA {
		t.Fatalf("账本未同步最新 main 提交回执：%+v", v.LastRepoSync)
	}
	if !storyItemIsDone(v.Items["US-14"]) {
		t.Fatalf("US-14 合入后在账本中应为已完成态：%+v", v.Items["US-14"])
	}

	// 验证自动唤醒的 US-16 已基于包含 us14.txt 的最新 main 开了新 worktree！
	mu.Lock()
	req16, ok16 := startedReqs["US-16"]
	mu.Unlock()
	if !ok16 || req16.Branch != "i3/story/US-16" {
		t.Fatalf("US-16 应已自动唤醒并准备独立分支：%+v", req16)
	}
	if _, err := os.Stat(filepath.Join(req16.WorktreePath, "us14.txt")); err != nil {
		t.Fatalf("US-16 的 worktree 应基于 US-14 合入后的最新 main（包含 us14.txt）：%v", err)
	}

	// 3. 切换单元合入模式为 manual，验证 US-15 停在 awaiting_approval，人工调 POST /merge 后合入。
	modeResp, modeOut := h.do(t, http.MethodPatch, "/api/units/dagwt/merge-mode", map[string]any{"mergeMode": "manual"}, RoleDA)
	if modeResp.StatusCode != http.StatusOK || modeOut["mergeMode"] != "manual" {
		t.Fatalf("切换 manual 模式失败：%d %v", modeResp.StatusCode, modeOut)
	}
	if err := os.WriteFile(filepath.Join(req15.WorktreePath, "us15.txt"), []byte("done-15\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e15Wait, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID: "dagwt", StoryID: "US-15", Title: "权限规则", WorktreePath: req15.WorktreePath,
	})
	if err != nil || e15Wait.Status != MergeStatusAwaitingApproval {
		t.Fatalf("manual 模式下 US-15 应停在 awaiting_approval，实际 entry=%+v err=%v", e15Wait, err)
	}
	manualResp, manualOut := h.do(t, http.MethodPost, "/api/units/dagwt/merge-queue/US-15/merge", nil, RoleDA)
	if manualResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /merge-queue/US-15/merge 失败：%d %v", manualResp.StatusCode, manualOut)
	}
	// 此时 US-16 尚未合入，因此 US-17 仍需等待，unblockedIds 为空。
	if rawWoke, ok := manualOut["unblockedIds"].([]any); !ok || len(rawWoke) != 0 {
		t.Fatalf("US-16 未完成前 US-17 不应提前唤醒，实际 %v", manualOut["unblockedIds"])
	}

	// 4. US-16 合入（通过 /merge 接口触发）-> US-15 与 US-16 均已合入 -> 唤醒 US-17！
	if err := os.WriteFile(filepath.Join(req16.WorktreePath, "us16.txt"), []byte("done-16\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID: "dagwt", StoryID: "US-16", Title: "账单计算", WorktreePath: req16.WorktreePath,
	}); err != nil {
		t.Fatalf("US-16 入队失败：%v", err)
	}
	m16Resp, m16Out := h.do(t, http.MethodPost, "/api/units/dagwt/merge-queue/US-16/merge", nil, RoleDA)
	if m16Resp.StatusCode != http.StatusOK {
		t.Fatalf("US-16 人工合入失败：%d %v", m16Resp.StatusCode, m16Out)
	}
	woke16, _ := m16Out["unblockedIds"].([]any)
	if len(woke16) != 1 || woke16[0] != "US-17" {
		t.Fatalf("US-16 合入后应唤醒 US-17，实际 %v", m16Out["unblockedIds"])
	}

	// 5. 切回 auto 模式并合入 US-17 -> 整个批次进入 completed 状态。
	if r, _ := h.do(t, http.MethodPatch, "/api/units/dagwt/merge-mode", map[string]any{"mergeMode": "auto"}, RoleDA); r.StatusCode != http.StatusOK {
		t.Fatalf("切回 auto 模式失败：%d", r.StatusCode)
	}
	mu.Lock()
	req17 := startedReqs["US-17"]
	mu.Unlock()
	if err := os.WriteFile(filepath.Join(req17.WorktreePath, "us17.txt"), []byte("done-17\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID: "dagwt", StoryID: "US-17", Title: "对账报表", WorktreePath: req17.WorktreePath,
	}); err != nil {
		t.Fatalf("US-17 自动合入失败：%v", err)
	}

	finalResp, finalOut := h.do(t, http.MethodGet, "/api/units/dagwt/story-dag", nil, RoleBA)
	if finalResp.StatusCode != http.StatusOK {
		t.Fatalf("最终 GET /story-dag 失败：%d %v", finalResp.StatusCode, finalOut)
	}
	finalBatch := finalOut["batch"].(map[string]any)
	if finalBatch["status"] != BatchStatusCompleted {
		t.Fatalf("全部 Story 合入后 batch.status 应为 completed，实际 %v", finalBatch)
	}
	if len(finalBatch["completedIds"].([]any)) != 4 || len(finalBatch["queuedIds"].([]any)) != 0 {
		t.Fatalf("最终 completedIds/queuedIds 不符：%v", finalBatch)
	}
}

func TestStoryDAGMaxParallelSlotControlAndMergeConflictHTTP(t *testing.T) {
	h := setupDAGUnit(t, "dagslot")
	for _, id := range []string{"US-01", "US-02", "US-03", "US-04"} {
		appendDAGStory(t, h, "dagslot", id, "独立需求 "+id, nil, nil)
	}

	wt := &fakeStoryWorktree{}
	mockSCM := newFakeStorySCM()
	wt.rebaseFn = func(_ context.Context, _ gitwt.RepoConfig, wtPath string) (gitwt.RebaseResult, error) {
		if strings.HasSuffix(wtPath, "US-02") {
			return gitwt.RebaseResult{
				HasConflicts: true,
				Conflicts:    []gitwt.ConflictFile{{Path: "conflict.go", Content: "<<<<<<< HEAD"}},
			}, nil
		}
		return gitwt.RebaseResult{Rebased: true, BaseSHA: "m1", HeadSHA: "h1"}, nil
	}

	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wt,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
			return testUnitGitTarget(unitID), true, nil
		},
	})
	h.bff.ConfigureStoryDAGHooks(mq, func(_ context.Context, _ StoryStartRequest) error { return nil })

	// maxParallel=2 时，4 个无依赖 Story 应启动 2 个、排队 2 个。
	r, out := h.do(t, http.MethodPost, "/api/units/dagslot/story-dag/batch", map[string]any{
		"maxParallel": 2,
	}, RoleDA)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("启动受限并行批次失败：%d %v", r.StatusCode, out)
	}
	if len(out["startedIds"].([]any)) != 2 || len(out["queuedIds"].([]any)) != 2 {
		t.Fatalf("maxParallel=2 期望启动 2 排队 2，实际 started=%v queued=%v", out["startedIds"], out["queuedIds"])
	}

	// US-01 合入后应自动补位唤醒 1 个排队 Story（保持不超过 maxParallel=2）。
	_, woke, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID: "dagslot", StoryID: "US-01", WorktreePath: "/fake/wt/dagslot/US-01",
	})
	if err != nil || !slices.Equal(woke, []string{"US-03"}) {
		t.Fatalf("US-01 合入后应唤醒 US-03，实际 woke=%v err=%v", woke, err)
	}

	// US-02 冲突入队后，通过 HTTP POST /merge-queue/US-02/merge 仍未修复时返回 409 Conflict 并保留 conflicts 与 prUrl。
	if _, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID: "dagslot", StoryID: "US-02", WorktreePath: "/fake/wt/dagslot/US-02",
	}); !errors.Is(err, ErrMergeQueueConflict) {
		t.Fatalf("US-02 期望冲突，实际 err=%v", err)
	}
	cResp, cOut := h.do(t, http.MethodPost, "/api/units/dagslot/merge-queue/US-02/merge", nil, RoleDA)
	if cResp.StatusCode != http.StatusConflict {
		t.Fatalf("持续冲突的手动合入期望 409，实际 %d %v", cResp.StatusCode, cOut)
	}
	entryMap := cOut["entry"].(map[string]any)
	if entryMap["status"] != MergeStatusConflict || entryMap["prUrl"] == "" {
		t.Fatalf("409 响应应保留 conflict 状态与 prUrl：%v", entryMap)
	}

	// 不存在的队列条目返回 404。
	if nfResp, _ := h.do(t, http.MethodPost, "/api/units/dagslot/merge-queue/US-NOPE/merge", nil, RoleDA); nfResp.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的队列条目期望 404，实际 %d", nfResp.StatusCode)
	}
}

// TestStoryDAGWaitingDoneHistoryDoesNotConsumeSlots 覆盖 #IL2AFA 根因 1：
// 单元存在历史 run="waiting", st="done" 待打 tag 项（如 US-01）时，绝不占用并发执行槽位，
// 勾选 2 条无依赖 Story 且 maxParallel=2 必须两条同时启动（startedIds=2, queuedIds=0）。
func TestStoryDAGWaitingDoneHistoryDoesNotConsumeSlots(t *testing.T) {
	// 1. 单元级语义单测：storyItemIsRunning / storyItemIsDone 状态口径校验。
	if storyItemIsRunning(&store.Item{Run: "waiting", St: "done", Step: 6}) {
		t.Fatal("run=waiting 的历史待打 tag 项不应被判定为 running 占用并发槽位")
	}
	if !storyItemIsDone(&store.Item{Run: "waiting", St: "done", Step: 6}) {
		t.Fatal("run=waiting 且 st=done 应判定为 done")
	}
	if !storyItemIsDone(&store.Item{Run: "idea", St: "todo", Tag: "v1.0.0"}) {
		t.Fatal("已打 tag（Tag 非空）应判定为 done")
	}
	if !storyItemIsRunning(&store.Item{Run: "running", St: "doing"}) {
		t.Fatal("run=running 应判定为 running")
	}
	if storyItemIsDone(&store.Item{Run: "failed", St: "done"}) || storyItemIsDone(&store.Item{Run: "blocked", St: "done"}) {
		t.Fatal("failed / blocked 不应判定为 done")
	}

	h := setupDAGUnit(t, "dagwait")
	// 历史早已跑完、停在待打 tag 态的 US-01（run="waiting", st="done", step=6）。
	appendTestItem(t, h, "dagwait", store.Item{
		ID: "US-01", Title: "历史已完成待打 tag 项", PT: 3, St: "done", Owner: "—", Kind: "Story",
		PBC: "dagwait", Type: "feature", Mode: "fast", Env: "test", Run: "waiting", Step: 6,
	})
	appendDAGStory(t, h, "dagwait", "US-14", "新需求 A", nil, nil)
	appendDAGStory(t, h, "dagwait", "US-15", "新需求 B", nil, nil)

	var (
		mu      sync.Mutex
		started []string
	)
	h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
		mu.Lock()
		started = append(started, req.StoryID)
		mu.Unlock()
		return nil
	})

	resp, out := h.do(t, http.MethodPost, "/api/units/dagwait/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-14", "US-15"},
		"maxParallel": 2,
		"mergeMode":   "auto",
	}, RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /story-dag/batch 期望 200，实际 %d %v", resp.StatusCode, out)
	}
	startedRaw := out["startedIds"].([]any)
	queuedRaw := out["queuedIds"].([]any)
	if len(startedRaw) != 2 || len(queuedRaw) != 0 {
		t.Fatalf("存在历史 waiting+done 项时 maxParallel=2 应同时启动 2 条且 queuedIds 为空，实际 started=%v queued=%v", startedRaw, queuedRaw)
	}
	mu.Lock()
	gotStarted := append([]string(nil), started...)
	mu.Unlock()
	if !slices.Equal(gotStarted, []string{"US-14", "US-15"}) {
		t.Fatalf("期望同时启动 [US-14 US-15]，实际 %v", gotStarted)
	}

	// 启动后立即登记 running 追踪条目，GET /story-dag 应立即可见 2 条 running 记录与降级说明。
	getResp, getOut := h.do(t, http.MethodGet, "/api/units/dagwait/story-dag", nil, RoleBA)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /story-dag 失败：%d %v", getResp.StatusCode, getOut)
	}
	mqRaw := getOut["mergeQueue"].([]any)
	if len(mqRaw) != 2 {
		t.Fatalf("启动 2 条后 mergeQueue 应立即包含 2 条 running 追踪记录，实际 %v", mqRaw)
	}
	for _, item := range mqRaw {
		m := item.(map[string]any)
		if m["status"] != MergeStatusRunning {
			t.Fatalf("新启动 Story 的追踪状态应为 running，实际 %v", m)
		}
		if strings.TrimSpace(m["error"].(string)) == "" {
			t.Fatalf("未绑定仓库降级时应清晰记录 fallbackReason，实际 %v", m)
		}
	}
}

// TestStoryDAGReconcileReleasesSlotsOnVerifiedAndBlocked 覆盖 #IL2AFA 根因 2：
// 勾选 3 条无依赖 Story 且 maxParallel=2 启动前 2 条、第 3 条排队；
// 当第 1 条变为 verified 或 blocked 后，reconcileUnitStoryBatch 自动释放并发槽位并立即唤醒启动第 3 条。
func TestStoryDAGReconcileReleasesSlotsOnVerifiedAndBlocked(t *testing.T) {
	t.Run("verified 释放槽位唤醒排队项", func(t *testing.T) {
		h := setupDAGUnit(t, "dagrecok")
		appendDAGStory(t, h, "dagrecok", "US-14", "任务 A", nil, nil)
		appendDAGStory(t, h, "dagrecok", "US-15", "任务 B", nil, nil)
		appendDAGStory(t, h, "dagrecok", "US-16", "任务 C", nil, nil)

		var (
			mu      sync.Mutex
			started []string
		)
		h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
			mu.Lock()
			started = append(started, req.StoryID)
			mu.Unlock()
			return nil
		})

		r, out := h.do(t, http.MethodPost, "/api/units/dagrecok/story-dag/batch", map[string]any{
			"storyIds":    []string{"US-14", "US-15", "US-16"},
			"maxParallel": 2,
		}, RoleDA)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("启动批次失败：%d %v", r.StatusCode, out)
		}
		if len(out["startedIds"].([]any)) != 2 || len(out["queuedIds"].([]any)) != 1 {
			t.Fatalf("期望启动 2 条排队 1 条，实际 %v", out)
		}

		// US-14 在账本中完成（item.verified），触发对账：应自动释放槽位并唤醒 US-16！
		if _, err := h.st.Append(context.Background(), "dagrecok", store.FactItemVerified, "i3-pipeline", map[string]any{
			"id": "US-14", "version": "1.0.1",
		}); err != nil {
			t.Fatal(err)
		}
		// 通过 GET /story-dag 同步触发对账兜底验证收敛结果。
		getResp, getOut := h.do(t, http.MethodGet, "/api/units/dagrecok/story-dag", nil, RoleBA)
		if getResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /story-dag 失败：%d %v", getResp.StatusCode, getOut)
		}
		batchMap := getOut["batch"].(map[string]any)
		if batchMap["status"] != BatchStatusRunning {
			t.Fatalf("US-15/US-16 运行中时批次应为 running，实际 %v", batchMap)
		}
		if len(batchMap["completedIds"].([]any)) != 1 || batchMap["completedIds"].([]any)[0] != "US-14" {
			t.Fatalf("US-14 应移入 completedIds，实际 %v", batchMap)
		}
		if len(batchMap["queuedIds"].([]any)) != 0 {
			t.Fatalf("US-16 应已从 queuedIds 唤醒，实际 %v", batchMap)
		}
		mu.Lock()
		gotStarted := append([]string(nil), started...)
		mu.Unlock()
		if !slices.Contains(gotStarted, "US-16") {
			t.Fatalf("US-14 完成后应立即唤醒 US-16，实际已启动=%v", gotStarted)
		}

		// 剩余 US-15、US-16 均完成后，批次应收口为 completed。
		for _, sid := range []string{"US-15", "US-16"} {
			if _, err := h.st.Append(context.Background(), "dagrecok", store.FactItemVerified, "i3-pipeline", map[string]any{
				"id": sid, "version": "1.0.2",
			}); err != nil {
				t.Fatal(err)
			}
		}
		_, finalOut := h.do(t, http.MethodGet, "/api/units/dagrecok/story-dag", nil, RoleBA)
		finalBatch := finalOut["batch"].(map[string]any)
		if finalBatch["status"] != BatchStatusCompleted || len(finalBatch["completedIds"].([]any)) != 3 {
			t.Fatalf("全部完成后批次应为 completed 且 completedIds=3，实际 %v", finalBatch)
		}
	})

	t.Run("blocked 释放槽位唤醒独立排队项并阻断依赖项", func(t *testing.T) {
		h := setupDAGUnit(t, "dagrecblk")
		appendDAGStory(t, h, "dagrecblk", "US-21", "任务 1", nil, nil)
		appendDAGStory(t, h, "dagrecblk", "US-22", "任务 2", nil, nil)
		appendDAGStory(t, h, "dagrecblk", "US-23", "独立任务 3", nil, nil)
		appendDAGStory(t, h, "dagrecblk", "US-24", "依赖任务 1 的下游", []string{"US-21"}, nil)

		var (
			mu      sync.Mutex
			started []string
		)
		h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
			mu.Lock()
			started = append(started, req.StoryID)
			mu.Unlock()
			return nil
		})

		r, out := h.do(t, http.MethodPost, "/api/units/dagrecblk/story-dag/batch", map[string]any{
			"storyIds":    []string{"US-21", "US-22", "US-23", "US-24"},
			"maxParallel": 2,
		}, RoleDA)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("启动批次失败：%d %v", r.StatusCode, out)
		}

		// US-21 受阻：应移入 blockedIds、mergeQueue 更新为 failed、释放槽位唤醒 US-23，但不唤醒依赖 US-21 的 US-24。
		if _, err := h.st.Append(context.Background(), "dagrecblk", store.FactItemBlocked, "ai-reviewer", map[string]any{
			"id": "US-21", "reason": "AI 评审未通过，需修复", "by": "ai-reviewer",
		}); err != nil {
			t.Fatal(err)
		}
		_, getOut := h.do(t, http.MethodGet, "/api/units/dagrecblk/story-dag", nil, RoleBA)
		batchMap := getOut["batch"].(map[string]any)
		blockedRaw, _ := batchMap["blockedIds"].([]any)
		if len(blockedRaw) != 1 || blockedRaw[0] != "US-21" {
			t.Fatalf("US-21 受阻后应记入 blockedIds，实际 %v", batchMap)
		}
		if batchMap["status"] != BatchStatusRunning {
			t.Fatalf("US-22 与 US-23 仍在运行时批次应为 running，实际 %v", batchMap)
		}
		mu.Lock()
		gotStarted := append([]string(nil), started...)
		mu.Unlock()
		if !slices.Contains(gotStarted, "US-23") {
			t.Fatalf("US-21 受阻释放槽位后应唤醒独立项 US-23，实际 %v", gotStarted)
		}
		if slices.Contains(gotStarted, "US-24") {
			t.Fatalf("依赖受阻项 US-21 的 US-24 不得被唤醒，实际 %v", gotStarted)
		}
		// 核对 mergeQueue 中 US-21 状态已从 running 更新为 failed 且携带受阻摘要。
		foundFailed21 := false
		for _, item := range getOut["mergeQueue"].([]any) {
			m := item.(map[string]any)
			if m["storyId"] == "US-21" && m["status"] == MergeStatusFailed && strings.Contains(m["error"].(string), "AI 评审未通过") {
				foundFailed21 = true
			}
		}
		if !foundFailed21 {
			t.Fatalf("US-21 受阻后 mergeQueue 条目应更新为 failed 并附原因，实际 %v", getOut["mergeQueue"])
		}

		// US-22 与 US-23 也完成后，无运行中且剩余 US-24 依赖受阻项 US-21 -> 批次应变为 blocked。
		for _, sid := range []string{"US-22", "US-23"} {
			if _, err := h.st.Append(context.Background(), "dagrecblk", store.FactItemVerified, "i3-pipeline", map[string]any{
				"id": sid, "version": "1.0.3",
			}); err != nil {
				t.Fatal(err)
			}
		}
		_, endOut := h.do(t, http.MethodGet, "/api/units/dagrecblk/story-dag", nil, RoleBA)
		endBatch := endOut["batch"].(map[string]any)
		if endBatch["status"] != BatchStatusBlocked {
			t.Fatalf("无运行中且存在受阻项时批次应为 blocked，实际 %v", endBatch)
		}
	})
}

// TestStoryDAGAutoEnqueueMergeQueueAndWakeDependentStory 覆盖 #IL2AFA 根因 2（完整端到端自动合入闭环）：
// US-16 依赖 US-15；US-15 未完成前 US-16 不启动；
// US-15 落账代码快照并触发 item.verified 后，无需手工调 MergeQueue，
// 调度器自动将代码快照 SyncFilesToWorktree -> Commit -> Push -> CreateReview -> Rebase -> Squash Merge -> 唤醒 US-16（基于最新 main）。
func TestStoryDAGAutoEnqueueMergeQueueAndWakeDependentStory(t *testing.T) {
	h := setupDAGUnit(t, "dagauto")
	appendDAGStory(t, h, "dagauto", "US-15", "核心领域接口", nil, nil)
	appendDAGStory(t, h, "dagauto", "US-16", "下游聚合消费", []string{"US-15"}, nil)

	remoteBare, seedDir := setupLocalBareOriginRepo(t)
	wtMgr := gitwt.NewManager(t.TempDir())
	mockSCM := newFakeStorySCM()
	mockSCM.mergeFn = func(_ context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
		runGitTestCmd(t, seedDir, "fetch", "origin")
		var headBranch string
		mockSCM.mu.Lock()
		for _, rv := range mockSCM.reviewsByKey {
			if rv.Number == req.Ref.Number {
				headBranch = rv.Head
				break
			}
		}
		mockSCM.mu.Unlock()
		runGitTestCmd(t, seedDir, "checkout", "main")
		runGitTestCmd(t, seedDir, "reset", "--hard", "origin/main")
		runGitTestCmd(t, seedDir, "merge", "--squash", "origin/"+headBranch)
		runGitTestCmd(t, seedDir, "commit", "-m", req.CommitTitle)
		sha := runGitTestCmd(t, seedDir, "rev-parse", "HEAD")
		runGitTestCmd(t, seedDir, "push", "origin", "main")
		return scm.MergeResult{Merged: true, MergeCommitSHA: sha}, nil
	}

	repoCfg := gitwt.RepoConfig{
		UnitID:      "dagauto",
		RemoteURL:   remoteBare,
		BaseBranch:  "main",
		AuthorName:  "i3 Composer",
		AuthorEmail: "i3-composer@localhost",
	}

	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wtMgr,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, _ string) (unitGitTarget, bool, error) {
			return unitGitTarget{
				RepoConfig: repoCfg,
				SCMRef:     scm.Ref{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repo: "i3/dagauto"},
				BaseBranch: "main",
			}, true, nil
		},
		SyncMainToLedger: h.bff.syncMergedMainToLedger,
	})

	var (
		mu          sync.Mutex
		startedReqs = map[string]StoryStartRequest{}
	)
	h.bff.ConfigureStoryDAGHooks(mq, func(_ context.Context, req StoryStartRequest) error {
		mu.Lock()
		startedReqs[req.StoryID] = req
		mu.Unlock()
		return nil
	})

	// 1. 启动批次：仅 US-15 启动，US-16 排队等待，mergeQueue 立即出现 US-15 running 记录。
	resp, out := h.do(t, http.MethodPost, "/api/units/dagauto/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-15", "US-16"},
		"maxParallel": 2,
		"mergeMode":   "auto",
	}, RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启动批次失败：%d %v", resp.StatusCode, out)
	}
	mu.Lock()
	_, ok15 := startedReqs["US-15"]
	_, ok16Early := startedReqs["US-16"]
	mu.Unlock()
	if !ok15 || ok16Early {
		t.Fatalf("US-15 未完成前仅应启动 US-15，不应提前启动 US-16：ok15=%v ok16=%v", ok15, ok16Early)
	}
	if entry15, ok := mq.GetEntry("dagauto", "US-15"); !ok || entry15.Status != MergeStatusRunning || entry15.Branch != "i3/story/US-15" {
		t.Fatalf("US-15 启动后应立即在 mergeQueue 登记 running 与分支，实际 ok=%v entry=%+v", ok, entry15)
	}

	// 2. 模拟工作流产出最新代码快照并落盘 item.verified（完全通过事件自动触发，不手工调 EnqueueAndProcess）。
	if _, err := h.st.Append(context.Background(), "dagauto", store.FactArtifactDrafted, "i3-pipeline", domain.Version{
		T:      domain.Code,
		V:      "1.0.1",
		St:     domain.StAccepted,
		Source: "生成",
		Files: map[string]string{
			"us15_auto.go": "package main\n\nfunc FromUS15() string { return \"ok\" }\n",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(context.Background(), "dagauto", store.FactItemVerified, "i3-pipeline", map[string]any{
		"id": "US-15", "version": "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}

	// 3. 等待异步自动合入完成并自动唤醒 US-16。
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e15, ok := mq.GetEntry("dagauto", "US-15")
		mu.Lock()
		_, has16 := startedReqs["US-16"]
		mu.Unlock()
		if ok && e15.Status == MergeStatusMerged && has16 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	e15, ok := mq.GetEntry("dagauto", "US-15")
	if !ok || e15.Status != MergeStatusMerged || e15.PRNumber == 0 || e15.MergeCommitSHA == "" {
		t.Fatalf("US-15 完成后应自动入队 Merge Queue 并 squash 合入 main，实际 ok=%v entry=%+v", ok, e15)
	}
	mu.Lock()
	req16, has16 := startedReqs["US-16"]
	mu.Unlock()
	if !has16 || req16.WorktreePath == "" {
		t.Fatalf("US-15 自动合入后应立即唤醒 US-16 并准备隔离 worktree，实际 has16=%v req16=%+v", has16, req16)
	}
	if data, err := os.ReadFile(filepath.Join(req16.WorktreePath, "us15_auto.go")); err != nil || !strings.Contains(string(data), "FromUS15") {
		t.Fatalf("US-16 的 worktree 应基于 US-15 自动合入后的最新 main（包含 us15_auto.go）：err=%v data=%q", err, string(data))
	}
	if e16, ok := mq.GetEntry("dagauto", "US-16"); !ok || e16.Status != MergeStatusRunning {
		t.Fatalf("被唤醒的 US-16 应立即在 mergeQueue 登记 running，实际 ok=%v entry=%+v", ok, e16)
	}
}

// 验证 DAG Worktree 批次中的 Story 自动跳过直推 main（保护特性分支携带真实非空 diff），
// 同时不影响手动「同步到 GitLab」接口与非 DAG 批次的普通直通流程（#IL2BP8）。
func TestStoryDAGWorktreeBatchSkipsAutoDirectMainSyncButPreservesManualAndNonDAGSync(t *testing.T) {
	h := setupDAGUnit(t, "dagskip")
	appendDAGStory(t, h, "dagskip", "US-15", "独立特性A", nil, []string{"dagskip.feature_a"})
	appendDAGStory(t, h, "dagskip", "US-17", "独立特性B", nil, []string{"dagskip.feature_b"})

	// 写入一份代码制品供手动/自动同步使用。
	if _, err := h.st.Append(context.Background(), "dagskip", store.FactArtifactDrafted, "i3-pipeline", domain.Version{
		T:      domain.Code,
		V:      "1.0.1",
		St:     domain.StAccepted,
		Source: "生成",
		Files:  map[string]string{"main.go": "package main\n"},
	}); err != nil {
		t.Fatal(err)
	}

	var gitlabCommits atomic.Int32
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/groups/i3-products":
			_, _ = w.Write([]byte(`{"id":7,"full_path":"i3-products"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fdagskip":
			_, _ = w.Write([]byte(`{"id":77,"path":"dagskip","path_with_namespace":"i3-products/dagskip","web_url":"http://gitlab.test:8929/i3-products/dagskip","default_branch":"main"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fdagskip/repository/tree":
			_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"}]`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects/i3-products%2Fdagskip/repository/commits":
			gitlabCommits.Add(1)
			_, _ = w.Write([]byte(`{"id":"sha-manual-sync"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	origClient := scmHTTPClient
	scmHTTPClient = gl.Client()
	t.Cleanup(func() { scmHTTPClient = origClient })

	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{
		BaseURL:    gl.URL,
		Group:      "i3-products",
		Token:      "gl-tok",
		Branch:     "main",
		Visibility: "private",
	})

	// 1. 非 DAG 批次状态：storyHasActiveWorktreeBatch / unitHasActiveWorktreeBatch 均为 false，自动 Spec 同步正常执行。
	if h.bff.storyHasActiveWorktreeBatch("dagskip", "US-15") || h.bff.unitHasActiveWorktreeBatch("dagskip") {
		t.Fatal("未启动 DAG Worktree 批次时不应判定为活跃 worktree 批次")
	}
	doneCh := make(chan bool, 4)
	origHook := onDefaultGitLabSpecSyncDone
	onDefaultGitLabSpecSyncDone = func(_, _, _ string, synced bool, _ error) {
		doneCh <- synced
	}
	t.Cleanup(func() { onDefaultGitLabSpecSyncDone = origHook })

	h.bff.triggerDefaultGitLabSpecSync("dagskip", "US-15", "DA", "non_dag_check")
	select {
	case synced := <-doneCh:
		if !synced || gitlabCommits.Load() != 1 {
			t.Fatalf("非 DAG 批次应正常自动同步到 GitLab：synced=%v commits=%d", synced, gitlabCommits.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待非 DAG 自动同步超时")
	}

	// 2. 启动带真实本地 gitwt worktree 的 DAG 批次（走默认 defaultStartStoryForBatch -> /api/items/{id}/run）。
	remoteBare, _ := setupLocalBareOriginRepo(t)
	wtMgr := gitwt.NewManager(t.TempDir())
	mockSCM := newFakeStorySCM()
	repoCfg := gitwt.RepoConfig{
		UnitID:      "dagskip",
		RemoteURL:   remoteBare,
		BaseBranch:  "main",
		AuthorName:  "i3 Composer",
		AuthorEmail: "i3-composer@localhost",
	}
	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wtMgr,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, _ string) (unitGitTarget, bool, error) {
			return unitGitTarget{
				RepoConfig: repoCfg,
				SCMRef:     scm.Ref{Provider: "gitlab", BaseURL: gl.URL, Repo: "i3-products/dagskip", Token: "gl-tok"},
				BaseBranch: "main",
				Managed:    true,
			}, true, nil
		},
	})
	h.bff.ConfigureStoryDAGHooks(mq, nil)

	resp, out := h.do(t, http.MethodPost, "/api/units/dagskip/story-dag/batch", map[string]any{
		"storyIds":    []string{"US-15", "US-17"},
		"maxParallel": 2,
		"mergeMode":   "auto",
	}, RoleDA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启动 DAG 批次失败：%d %v", resp.StatusCode, out)
	}

	// 核对通过 defaultStartStoryForBatch 启动的工作流输入携带 SkipDirectMainSync=true。
	h.fake.mu.Lock()
	startedCount := len(h.fake.wfInputs)
	var skippedFlags int
	for _, raw := range h.fake.wfInputs {
		var wfIn wf.Input
		if json.Unmarshal(raw, &wfIn) == nil && wfIn.SkipDirectMainSync {
			skippedFlags++
		}
	}
	h.fake.mu.Unlock()
	if startedCount != 2 || skippedFlags != 2 {
		t.Fatalf("DAG Worktree 批次启动的 2 个 Story 工作流均应带 SkipDirectMainSync=true，实际 started=%d skipped=%d", startedCount, skippedFlags)
	}

	if !h.bff.storyHasActiveWorktreeBatch("dagskip", "US-15") || !h.bff.unitHasActiveWorktreeBatch("dagskip") {
		t.Fatal("活跃 DAG Worktree 批次应被 storyHasActiveWorktreeBatch / unitHasActiveWorktreeBatch 准确识别")
	}

	// 3. 活跃 DAG Worktree 批次期间，自动 Spec/AI 修复同步必须跳过直推 main！
	commitsBefore := gitlabCommits.Load()
	h.bff.triggerDefaultGitLabSpecSync("dagskip", "US-15", "DA", "ai_rework_r1")
	select {
	case synced := <-doneCh:
		if synced {
			t.Fatal("DAG Worktree 批次期间 triggerDefaultGitLabSpecSync 必须跳过同步（synced=false）")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 DAG 跳过回调超时")
	}
	if gitlabCommits.Load() != commitsBefore {
		t.Fatalf("DAG 批次期间不应向 GitLab main 直推提交，commits=%d want %d", gitlabCommits.Load(), commitsBefore)
	}

	// 4. 手动点击「同步到 GitLab」（POST /api/units/{id}/repo/sync）不受影响，仍可显式同步。
	syncResp, syncOut := h.do(t, http.MethodPost, "/api/units/dagskip/repo/sync", map[string]any{"message": "手动同步"}, RolePA)
	if syncResp.StatusCode != http.StatusOK || syncOut["ok"] != true {
		t.Fatalf("手动同步到 GitLab 不应受 DAG 批次拦截：%d %v", syncResp.StatusCode, syncOut)
	}
	if gitlabCommits.Load() != commitsBefore+1 {
		t.Fatalf("手动同步应正常推送一次提交，commits=%d want %d", gitlabCommits.Load(), commitsBefore+1)
	}
}

// TestStoryDAGAnalyzeDoneUpstreamNotReportedAsMissingDep 覆盖 #IL2D9H 根因一：
// 上游前置依赖在单元最新账本中已是完成态（含 waiting / verified / tagged / published / st=done）时，
// 仅勾选下游 Story 调用 /story-dag/analyze 返回空 MissingDeps 且 Wave 1 直接放行；
// 仅当依赖在账本中不存在，或存在但尚未完成且未被纳入选中集合时才记为 MissingDeps。
func TestStoryDAGAnalyzeDoneUpstreamNotReportedAsMissingDep(t *testing.T) {
	// 1. 校验 storyItemIsDone 口径：run=waiting（即使 st=doing）、verified、tagged、published、st=done 均视为完成态；
	//    blocked / failed / running 不视为完成态。
	if !storyItemIsDone(&store.Item{Run: "waiting", St: "doing"}) {
		t.Fatal("run=waiting（待打 tag）应判定为完成态")
	}
	if !storyItemIsDone(&store.Item{Run: "verified", St: "done"}) ||
		!storyItemIsDone(&store.Item{Run: "tagged", St: "done"}) ||
		!storyItemIsDone(&store.Item{Run: "published", St: "done"}) ||
		!storyItemIsDone(&store.Item{Run: "idea", St: "done"}) {
		t.Fatal("verified / tagged / published / st=done 应判定为完成态")
	}
	if storyItemIsDone(&store.Item{Run: "blocked", St: "done"}) ||
		storyItemIsDone(&store.Item{Run: "failed", St: "done"}) ||
		storyItemIsDone(&store.Item{Run: "running", St: "doing"}) {
		t.Fatal("blocked / failed / running 不应判定为完成态")
	}

	h := setupDAGUnit(t, "dagdone")
	// US-01 已完成（模拟机器步骤完成停在待打 tag，run=waiting, st=doing）。
	appendTestItem(t, h, "dagdone", store.Item{
		ID: "US-01", Title: "已完成上游", PT: 3, St: "doing", Owner: "—", Kind: "Story",
		PBC: "dagdone", Type: "feature", Mode: "fast", Env: "test", Run: "waiting", Step: 6,
	})
	// US-02 尚未完成。
	appendDAGStory(t, h, "dagdone", "US-02", "未完成上游", nil, nil)
	// US-03 仅依赖已完成的 US-01。
	appendDAGStory(t, h, "dagdone", "US-03", "下游消费 Story", []string{"US-01"}, nil)
	// US-04 同时依赖已完成的 US-01 和未完成的 US-02。
	appendDAGStory(t, h, "dagdone", "US-04", "混合依赖 Story", []string{"US-01", "US-02"}, nil)
	// US-05 依赖账本中不存在的 US-99。
	appendDAGStory(t, h, "dagdone", "US-05", "缺失不存在依赖 Story", []string{"US-99"}, nil)

	// ① 仅选 US-03 调 /story-dag/analyze：应返回空 missingDeps，Wave 1 包含 US-03，且 readyIds 放行 US-03。
	anaResp, anaOut := h.do(t, http.MethodPost, "/api/units/dagdone/story-dag/analyze", map[string]any{
		"storyIds": []string{"US-03"},
	}, RoleBA)
	if anaResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /story-dag/analyze 期望 200，实际 %d %v", anaResp.StatusCode, anaOut)
	}
	planMap := anaOut["plan"].(map[string]any)
	if md, exists := planMap["missingDeps"]; exists && md != nil {
		t.Fatalf("上游 US-01 已完成，仅选 US-03 不应返回 missingDeps，实际 %v", md)
	}
	wavesRaw, _ := planMap["waves"].([]any)
	if len(wavesRaw) != 1 {
		t.Fatalf("仅选 US-03 应仅有 1 个波次（Wave 1），实际 %v", wavesRaw)
	}
	wave1, _ := wavesRaw[0].([]any)
	if len(wave1) != 1 || wave1[0] != "US-03" {
		t.Fatalf("Wave 1 应直接放行 US-03，实际 %v", wave1)
	}
	readyRaw, _ := anaOut["readyIds"].([]any)
	if len(readyRaw) != 1 || readyRaw[0] != "US-03" {
		t.Fatalf("readyIds 应包含 US-03，实际 %v", readyRaw)
	}

	// ② 仅选 US-04：已完成的 US-01 不得出现在 missingDeps 中，未完成的 US-02 仍必须正确记入 missingDeps。
	anaResp4, anaOut4 := h.do(t, http.MethodPost, "/api/units/dagdone/story-dag/analyze", map[string]any{
		"storyIds": []string{"US-04"},
	}, RoleBA)
	if anaResp4.StatusCode != http.StatusOK {
		t.Fatalf("POST /story-dag/analyze(US-04) 期望 200，实际 %d %v", anaResp4.StatusCode, anaOut4)
	}
	planMap4 := anaOut4["plan"].(map[string]any)
	md4, ok := planMap4["missingDeps"].(map[string]any)
	if !ok {
		t.Fatalf("未完成前置依赖 US-02 应返回 missingDeps，实际 plan=%v", planMap4)
	}
	deps4, _ := md4["US-04"].([]any)
	if len(deps4) != 1 || deps4[0] != "US-02" {
		t.Fatalf("US-04 的 missingDeps 应仅含未完成的 US-02（不含已完成的 US-01），实际 %v", deps4)
	}
	if ready4, _ := anaOut4["readyIds"].([]any); len(ready4) != 0 {
		t.Fatalf("US-04 存在未完成前置 US-02，不应放行 readyIds，实际 %v", ready4)
	}

	// ③ 仅选 US-05（依赖不存在的 US-99）：应正确返回 missingDeps。
	anaResp5, anaOut5 := h.do(t, http.MethodPost, "/api/units/dagdone/story-dag/analyze", map[string]any{
		"storyIds": []string{"US-05"},
	}, RoleBA)
	if anaResp5.StatusCode != http.StatusOK {
		t.Fatalf("POST /story-dag/analyze(US-05) 期望 200，实际 %d %v", anaResp5.StatusCode, anaOut5)
	}
	md5, ok := anaOut5["plan"].(map[string]any)["missingDeps"].(map[string]any)
	if !ok || len(md5["US-05"].([]any)) != 1 || md5["US-05"].([]any)[0] != "US-99" {
		t.Fatalf("不存在依赖 US-99 应正确记入 missingDeps，实际 %v", anaOut5["plan"])
	}

	// ④ 仅选 US-03 启动批次也应被放行并立即启动（不再被误判为 missingDeps 返回 400）。
	var launched []string
	h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
		launched = append(launched, req.StoryID)
		return nil
	})
	batchResp, batchOut := h.do(t, http.MethodPost, "/api/units/dagdone/story-dag/batch", map[string]any{
		"storyIds": []string{"US-03"},
	}, RoleDA)
	if batchResp.StatusCode != http.StatusOK {
		t.Fatalf("上游 US-01 已完成时仅选 US-03 启动批次期望 200，实际 %d %v", batchResp.StatusCode, batchOut)
	}
	if !slices.Equal(launched, []string{"US-03"}) {
		t.Fatalf("期望立即启动 [US-03]，实际 %v", launched)
	}
}

// TestStoryDAGReconcileBlockedStoryRerunSuccessClearsStaleFailedBadge 覆盖 #IL2D9H 根因二：
// 非 GitLab 批次中 US-01 先 blocked 产生 failed 记录，单独重跑发起时立即清理过期 failed 条目，
// 重跑成功后 reconcileUnitStoryBatch 自动将其从 BlockedIDs 移入 CompletedIDs、清除过期 failed 记录并收敛 batch.Status；
// 同时确认带有效 PR 的条目绝不被误清。
func TestStoryDAGReconcileBlockedStoryRerunSuccessClearsStaleFailedBadge(t *testing.T) {
	t.Run("reconcile 将阻断后重跑通过的 Story 移入 CompletedIDs 并清除过期 failed 记录", func(t *testing.T) {
		h := setupDAGUnit(t, "dagrerec")
		appendDAGStory(t, h, "dagrerec", "US-01", "先阻断后重跑通过", nil, nil)
		appendDAGStory(t, h, "dagrerec", "US-03", "依赖 US-01 的下游", []string{"US-01"}, nil)

		h.bff.ConfigureStoryDAGHooks(nil, func(_ context.Context, _ StoryStartRequest) error {
			return nil
		})

		// 1. 启动仅含 US-01 的非 GitLab 降级批次。
		r, out := h.do(t, http.MethodPost, "/api/units/dagrerec/story-dag/batch", map[string]any{
			"storyIds": []string{"US-01"},
		}, RoleDA)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("启动批次失败：%d %v", r.StatusCode, out)
		}

		// 2. US-01 在批次中受阻 -> 对账移入 blockedIds、batch=blocked、mergeQueue 产生无 PR failed 条目。
		if _, err := h.st.Append(context.Background(), "dagrerec", store.FactItemBlocked, "ai-reviewer", map[string]any{
			"id": "US-01", "reason": "单测未通过", "by": "ai-reviewer",
		}); err != nil {
			t.Fatal(err)
		}
		_, blkOut := h.do(t, http.MethodGet, "/api/units/dagrerec/story-dag", nil, RoleBA)
		blkBatch := blkOut["batch"].(map[string]any)
		if blkBatch["status"] != BatchStatusBlocked {
			t.Fatalf("受阻后 batch.status 期望 blocked，实际 %v", blkBatch)
		}
		if blkIDs, _ := blkBatch["blockedIds"].([]any); len(blkIDs) != 1 || blkIDs[0] != "US-01" {
			t.Fatalf("受阻后 blockedIds 期望 [US-01]，实际 %v", blkBatch)
		}
		mq := h.bff.ensureMergeQueue()
		if e01, ok := mq.GetEntry("dagrerec", "US-01"); !ok || e01.Status != MergeStatusFailed {
			t.Fatalf("受阻后 mergeQueue 应存在 failed 条目，实际 ok=%v entry=%+v", ok, e01)
		}

		// 3. 模拟 US-01 单独重跑通过（账本落盘 FactItemVerified），调用 reconcileUnitStoryBatch 对账：
		//    US-01 应自动从 BlockedIDs 移入 CompletedIDs，清除过期 failed 条目，batch.Status 收敛为 completed。
		if _, err := h.st.Append(context.Background(), "dagrerec", store.FactItemVerified, "i3-pipeline", map[string]any{
			"id": "US-01", "version": "1.0.2",
		}); err != nil {
			t.Fatal(err)
		}
		batchAfter, _, err := h.bff.reconcileUnitStoryBatch(context.Background(), "dagrerec", nil)
		if err != nil {
			t.Fatalf("reconcileUnitStoryBatch 失败：%v", err)
		}
		if batchAfter.Status != BatchStatusCompleted {
			t.Fatalf("重跑通过后 batch.Status 期望 completed，实际 %+v", batchAfter)
		}
		if len(batchAfter.BlockedIDs) != 0 {
			t.Fatalf("重跑通过后 BlockedIDs 应清空，实际 %v", batchAfter.BlockedIDs)
		}
		if !slices.Equal(batchAfter.CompletedIDs, []string{"US-01"}) {
			t.Fatalf("重跑通过后 CompletedIDs 期望 [US-01]，实际 %v", batchAfter.CompletedIDs)
		}
		if entry, exists := mq.GetEntry("dagrerec", "US-01"); exists {
			t.Fatalf("重跑通过后应清除无 PR 的过期 failed 条目，实际仍残留 %+v", entry)
		}

		// 4. 随后仅选 US-03 调 /story-dag/analyze，应无 missingDeps 且 Wave 1 直接放行 US-03。
		anaResp, anaOut := h.do(t, http.MethodPost, "/api/units/dagrerec/story-dag/analyze", map[string]any{
			"storyIds": []string{"US-03"},
		}, RoleBA)
		if anaResp.StatusCode != http.StatusOK {
			t.Fatalf("POST /story-dag/analyze 失败：%d %v", anaResp.StatusCode, anaOut)
		}
		if md, exists := anaOut["plan"].(map[string]any)["missingDeps"]; exists && md != nil {
			t.Fatalf("US-01 重跑通过后分析 US-03 不应报 missingDeps，实际 %v", md)
		}
		if ready, _ := anaOut["readyIds"].([]any); len(ready) != 1 || ready[0] != "US-03" {
			t.Fatalf("US-01 重跑通过后 US-03 应在 readyIds 中立即可跑，实际 %v", ready)
		}
	})

	t.Run("单 Story 重新发起交付 runItem 主动清理旧的非 PR failed 条目且不误删带 PR 条目", func(t *testing.T) {
		h := setupDAGUnit(t, "dagrerun")
		appendDAGStory(t, h, "dagrerun", "US-01", "单条重跑清理旧失败", nil, []string{"dagrerun.orders"})
		appendDAGStory(t, h, "dagrerun", "US-02", "带 PR 冲突不误清", nil, []string{"dagrerun.payments"})

		// 给两个 Story 先挂上 failed 条目：US-01 无 PR，US-02 有真实 PR。
		mq := h.bff.ensureMergeQueue()
		mq.TrackRunning(MergeTrackRequest{UnitID: "dagrerun", StoryID: "US-01", Title: "单条重跑清理旧失败"})
		mq.MarkRunningFailed("dagrerun", "US-01", "上一轮 AI 评审未通过")

		if _, err := mq.Enqueue(MergeEnqueueRequest{
			UnitID:   "dagrerun",
			StoryID:  "US-02",
			Title:    "带 PR 冲突不误清",
			PRNumber: 88,
			PRURL:    "https://gitlab.example.com/i3/dagrerun/-/merge_requests/88",
		}); err != nil {
			t.Fatal(err)
		}
		mq.updateEntry("dagrerun", "US-02", func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusFailed
			cur.Error = "PR #88 合并失败"
		})

		// 通过 POST /api/items/US-01/run 单独重跑 US-01 -> 应主动清理 US-01 的旧非 PR failed 条目。
		runResp, runOut := h.do(t, http.MethodPost, "/api/items/US-01/run?pbc=dagrerun", nil, RoleDA)
		if runResp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/items/US-01/run 期望 202，实际 %d %v", runResp.StatusCode, runOut)
		}
		if entry, exists := mq.GetEntry("dagrerun", "US-01"); exists {
			t.Fatalf("单 Story 重跑发起后应主动清理旧的无 PR failed 条目，实际仍残留 %+v", entry)
		}

		// 通过 POST /api/items/US-02/run 重跑 US-02 -> 因 US-02 存在有效 PR #88，不得误删。
		runResp2, runOut2 := h.do(t, http.MethodPost, "/api/items/US-02/run?pbc=dagrerun", nil, RoleDA)
		if runResp2.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/items/US-02/run 期望 202，实际 %d %v", runResp2.StatusCode, runOut2)
		}
		if entry2, exists := mq.GetEntry("dagrerun", "US-02"); !exists || entry2.PRNumber != 88 {
			t.Fatalf("携带有效 PR 的失败条目不应被 runItem 误删，实际 exists=%v entry=%+v", exists, entry2)
		}
	})
}
