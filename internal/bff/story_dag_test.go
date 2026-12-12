package bff

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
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
