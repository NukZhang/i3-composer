package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	defaultStoryDAGMaxParallel = 3
	maxStoryDAGParallelLimit   = 16

	BatchStatusIdle      = "idle"
	BatchStatusRunning   = "running"
	BatchStatusCompleted = "completed"
	BatchStatusBlocked   = "blocked"
)

// StoryDAGBatch 表示一个交付单元当前活跃（或最近一次）的 Story DAG 批量并行调度状态。
type StoryDAGBatch struct {
	BatchID      string   `json:"batchId"`
	Status       string   `json:"status"` // idle | running | completed | blocked
	StoryIDs     []string `json:"storyIds"`
	StartedIDs   []string `json:"startedIds"`
	QueuedIDs    []string `json:"queuedIds"`
	CompletedIDs []string `json:"completedIds"`
	BlockedIDs   []string `json:"blockedIds,omitempty"`
	MaxParallel  int      `json:"maxParallel"`
	MergeMode    string   `json:"mergeMode"`
	AutoRework   bool     `json:"autoRework"`
	UpdatedAt    string   `json:"updatedAt"`
}

func cloneStoryDAGBatch(b StoryDAGBatch) StoryDAGBatch {
	cp := b
	cp.StoryIDs = nonNilStrings(b.StoryIDs)
	cp.StartedIDs = nonNilStrings(b.StartedIDs)
	cp.QueuedIDs = nonNilStrings(b.QueuedIDs)
	cp.CompletedIDs = nonNilStrings(b.CompletedIDs)
	if len(b.BlockedIDs) > 0 {
		cp.BlockedIDs = append([]string(nil), b.BlockedIDs...)
	} else {
		cp.BlockedIDs = nil
	}
	return cp
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return append([]string(nil), in...)
}

// StoryStartRequest 描述调度器启动单个 Story 交付时的隔离执行上下文。
type StoryStartRequest struct {
	UnitID         string
	StoryID        string
	Title          string
	BatchID        string
	Role           Role
	Branch         string
	WorktreePath   string
	RepoBound      bool
	FallbackReason string
}

// storyDAGScheduler 维护各交付单元的批量 DAG 调度状态与并发启动钩子。
type storyDAGScheduler struct {
	mu              sync.Mutex
	batches         map[string]*unitDAGBatchState
	reconcileLocks  map[string]*sync.Mutex
	reconciling     map[string]bool
	reconcileQueued map[string]bool
	storyStart      func(ctx context.Context, req StoryStartRequest) error
	now             func() time.Time
}

type unitDAGBatchState struct {
	batch         StoryDAGBatch
	role          Role
	worktrees     map[string]gitwt.WorktreeInfo // storyID -> 隔离 worktree 信息
	fallbacks     map[string]string             // storyID -> 未绑定仓库时的降级说明
	requestedPlan domain.StoryDAGPlan
}

func newStoryDAGScheduler(starter func(ctx context.Context, req StoryStartRequest) error) *storyDAGScheduler {
	return &storyDAGScheduler{
		batches:         map[string]*unitDAGBatchState{},
		reconcileLocks:  map[string]*sync.Mutex{},
		reconciling:     map[string]bool{},
		reconcileQueued: map[string]bool{},
		storyStart:      starter,
		now:             func() time.Time { return time.Now().UTC() },
	}
}

func (d *storyDAGScheduler) lockUnitReconcile(unitID string) func() {
	d.mu.Lock()
	if d.reconcileLocks == nil {
		d.reconcileLocks = map[string]*sync.Mutex{}
	}
	lk, ok := d.reconcileLocks[unitID]
	if !ok {
		lk = &sync.Mutex{}
		d.reconcileLocks[unitID] = lk
	}
	d.mu.Unlock()
	lk.Lock()
	return lk.Unlock
}

// CancelUnit 清空指定单元在内存中的 DAG 批量调度状态，供彻底删除单元前停用并发调度（#IL7NK9）。
func (d *storyDAGScheduler) CancelUnit(unitID string) bool {
	if d == nil || strings.TrimSpace(unitID) == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, had := d.batches[unitID]
	delete(d.batches, unitID)
	delete(d.reconciling, unitID)
	delete(d.reconcileQueued, unitID)
	return had
}

// HasActiveBatch 判定指定单元是否存在进行中的 Story DAG 批量调度。
func (d *storyDAGScheduler) HasActiveBatch(unitID string) bool {
	if d == nil || strings.TrimSpace(unitID) == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.batches[unitID]
	return st != nil && st.batch.Status == BatchStatusRunning
}

func (s *Server) ensureStoryDAG() (*storyDAGScheduler, *StoryMergeQueue) {
	s.storyDAGMu.Lock()
	defer s.storyDAGMu.Unlock()
	if s.storyDAG == nil {
		s.storyDAG = newStoryDAGScheduler(s.defaultStartStoryForBatch)
	}
	if s.mergeQueue == nil {
		s.mergeQueue = NewStoryMergeQueue(MergeQueueDeps{
			DependencyLog:    s.Log,
			Worktree:         gitwt.NewManager(defaultGitWTBaseDir()),
			SCM:              defaultStorySCMClient{},
			ResolveRepo:      s.resolveUnitGitTarget,
			ConflictResolver: s.resolveMergeConflictWithAI,
			SyncMainToLedger: s.syncMergedMainToLedger,
			OnMerged:         s.onStoryMerged,
			BeginOpsRun: func(ctx context.Context, unitID, storyID, stage, detail string) (func(bool, int), error) {
				_, finish, err := s.prepareWorkerRun(ctx, "x-ops", unitID, storyID, stage, detail)
				return finish, err
			},
			OnStateChanged: func(unitID, eventType string, payload map[string]any) {
				s.publish(unitID, eventType, payload)
			},
		})
	}
	return s.storyDAG, s.mergeQueue
}

func (s *Server) ensureMergeQueue() *StoryMergeQueue {
	_, mq := s.ensureStoryDAG()
	return mq
}

// ConfigureStoryDAGHooks 允许测试与运行时装配注入自定义 MergeQueue / StoryStarter，
// 同时自动把 OnMerged 与 OnStateChanged 回调回接到当前 Server。
func (s *Server) ConfigureStoryDAGHooks(mq *StoryMergeQueue, starter func(ctx context.Context, req StoryStartRequest) error) {
	s.storyDAGMu.Lock()
	defer s.storyDAGMu.Unlock()
	if s.storyDAG == nil {
		s.storyDAG = newStoryDAGScheduler(s.defaultStartStoryForBatch)
	}
	if starter != nil {
		s.storyDAG.storyStart = starter
	}
	if mq != nil {
		if mq.deps.OnMerged == nil {
			mq.deps.OnMerged = s.onStoryMerged
		}
		if mq.deps.OnStateChanged == nil {
			mq.deps.OnStateChanged = func(unitID, eventType string, payload map[string]any) {
				s.publish(unitID, eventType, payload)
			}
		}
		if mq.deps.BeginOpsRun == nil {
			mq.deps.BeginOpsRun = func(ctx context.Context, unitID, storyID, stage, detail string) (func(bool, int), error) {
				_, finish, err := s.prepareWorkerRun(ctx, "x-ops", unitID, storyID, stage, detail)
				return finish, err
			}
		}
		s.mergeQueue = mq
	}
}

// storyItemIsDone 判断工作项是否已经完成交付流水线（含待打 tag 的 waiting、已验证 verified、已打 tag、已发布，以及非阻塞/非运行态下的 st=done）。
func storyItemIsDone(it *store.Item) bool {
	if it == nil {
		return false
	}
	if strings.TrimSpace(it.Tag) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(it.Run)) {
	case "waiting", "verified", "tagged", "published":
		return true
	case "", "idea":
		return strings.EqualFold(strings.TrimSpace(it.St), "done")
	default:
		return false
	}
}

// storyItemIsRunning 仅在工作项确实处于 running（执行中）时返回 true；
// waiting 表示机器流水线早已跑完在等人工验收/打 tag，绝对不占用并发执行槽位。
func storyItemIsRunning(it *store.Item) bool {
	if it == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(it.Run), "running")
}

func storyItemIsBlockedOrFailed(it *store.Item) bool {
	if it == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(it.Run)) {
	case "blocked", "failed":
		return true
	default:
		return false
	}
}

func storyItemIsTerminal(it *store.Item) bool {
	if it == nil {
		return false
	}
	if storyItemIsDone(it) || storyItemIsBlockedOrFailed(it) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(it.Run), "waiting")
}

// collectUnitStoryState 聚合单元账本、活跃批次与合入队列中的完成态和运行态，
// 保证 DAG 规划、ReadyStories 计算与下游自动唤醒使用同一份真实状态口径。
func (s *Server) collectUnitStoryState(unitID string, v *store.View) (completed map[string]bool, running map[string]bool) {
	completed = make(map[string]bool)
	running = make(map[string]bool)
	if v != nil {
		for _, it := range v.Items {
			if it == nil || !strings.EqualFold(strings.TrimSpace(it.Kind), "Story") {
				continue
			}
			if storyItemIsDone(it) {
				completed[it.ID] = true
			} else if storyItemIsRunning(it) {
				running[it.ID] = true
			}
		}
	}

	dag, mq := s.ensureStoryDAG()
	pendingMerge := make(map[string]bool)
	for _, entry := range mq.ListEntries(unitID) {
		switch entry.Status {
		case MergeStatusMerged:
			if !mq.IsCompleting(unitID, entry.StoryID) {
				completed[entry.StoryID] = true
				delete(running, entry.StoryID)
			} else {
				pendingMerge[entry.StoryID] = true
			}
		case MergeStatusReworking, MergeStatusQueued, MergeStatusRebasing, MergeStatusTesting,
			MergeStatusAwaitingApproval, MergeStatusMerging, MergeStatusConflict:
			// 已进入自动修复或 Merge Queue 但尚未合入 main：前置代码尚未落入主干，不能提前释放下游硬依赖。
			pendingMerge[entry.StoryID] = true
			if entry.Status == MergeStatusReworking {
				running[entry.StoryID] = true
			}
		}
	}

	dag.mu.Lock()
	var startedIDsCopy []string
	if st := dag.batches[unitID]; st != nil {
		for _, id := range st.batch.CompletedIDs {
			completed[id] = true
			delete(running, id)
		}
		for _, id := range st.batch.BlockedIDs {
			delete(running, id)
			// 仅当账本中仍未完成或 Merge Queue 中存在待合入/冲突 PR 时才压制 completed，
			// 避免曾受阻后单独重跑通过的上游 Story 在批次尚未对账前被误判为未完成。
			var it *store.Item
			if v != nil {
				it = v.Items[id]
			}
			mqEntry, hasMQEntry := mq.GetEntry(unitID, id)
			if !storyItemIsDone(it) || hasPendingMergePR(mqEntry, hasMQEntry) {
				delete(completed, id)
			}
		}
		startedIDsCopy = append([]string(nil), st.batch.StartedIDs...)
		for _, id := range st.batch.StartedIDs {
			// 若该 Story 拥有隔离 worktree 且尚未合入 main，则即使账本已记为 verified，
			// 在 Merge Queue 合入 main 前也不能提前把下游硬依赖视为已满足。
			if wt, hasWT := st.worktrees[id]; hasWT && strings.TrimSpace(wt.WorktreePath) != "" && !slices.Contains(st.batch.CompletedIDs, id) {
				if entry, ok := mq.GetEntry(unitID, id); !ok || entry.Status != MergeStatusMerged || mq.IsCompleting(unitID, id) {
					pendingMerge[id] = true
				}
			}
		}
	}
	dag.mu.Unlock()

	for _, id := range startedIDsCopy {
		// 若该 Story 正处于无人干预 AI 自动修复闭环，即使账本暂时是 blocked 也必须继续占用并发槽位与 worktree（#IL2AG0）。
		reworkRunning, _ := s.getReworkState(unitID, id)
		if entry, ok := mq.GetEntry(unitID, id); ok && entry.Status == MergeStatusReworking {
			reworkRunning = true
		}
		if reworkRunning {
			if !completed[id] {
				running[id] = true
				pendingMerge[id] = true
			}
			continue
		}
		// 必须先以账本最新状态 v.Items[id] 为准：若账本中该项已是终态（verified/tagged/published/blocked/failed/waiting 或 done），
		// 不得再把它塞进 running 集合占用并发槽位。
		var it *store.Item
		if v != nil {
			it = v.Items[id]
		}
		if it != nil && storyItemIsTerminal(it) {
			delete(running, id)
			continue
		}
		if !completed[id] {
			running[id] = true
		}
	}

	for id := range pendingMerge {
		delete(completed, id)
	}
	return completed, running
}

// buildUnitStoryDAGPlan 根据指定 storyIds（或为空时按 includeDone 选择单元内 Story）构造确定性 DAG 计划，
// 并剔除在单元内已经完成的前置依赖，避免子集分析/启动时把已完成的上游误报为 missingDeps。
func buildUnitStoryDAGPlan(
	v *store.View,
	requestedIDs []string,
	includeDoneWhenEmpty bool,
	completed map[string]bool,
	running map[string]bool,
) (domain.StoryDAGPlan, []string, error) {
	if v == nil {
		return domain.BuildStoryDAG(nil), []string{}, nil
	}
	storyByUpper := make(map[string]*store.Item)
	allStories := make([]*store.Item, 0, len(v.Items))
	for _, it := range v.Items {
		if it == nil || !strings.EqualFold(strings.TrimSpace(it.Kind), "Story") {
			continue
		}
		storyByUpper[strings.ToUpper(strings.TrimSpace(it.ID))] = it
		allStories = append(allStories, it)
	}

	selected := make([]*store.Item, 0, len(allStories))
	selectedIDs := make([]string, 0, len(allStories))
	if len(requestedIDs) > 0 {
		seen := make(map[string]struct{}, len(requestedIDs))
		for _, rawID := range requestedIDs {
			trimmed := strings.TrimSpace(rawID)
			if trimmed == "" {
				continue
			}
			upper := strings.ToUpper(trimmed)
			if _, dup := seen[upper]; dup {
				continue
			}
			seen[upper] = struct{}{}
			it, ok := storyByUpper[upper]
			if !ok {
				return domain.StoryDAGPlan{}, nil, fmt.Errorf("%w：单元中不存在 Story 工作项 %s", errBadRequest, trimmed)
			}
			selected = append(selected, it)
			selectedIDs = append(selectedIDs, it.ID)
		}
	} else {
		for _, it := range allStories {
			if !includeDoneWhenEmpty && (storyItemIsDone(it) || completed[it.ID]) {
				continue
			}
			selected = append(selected, it)
			selectedIDs = append(selectedIDs, it.ID)
		}
	}

	nodes := make([]domain.StoryNode, 0, len(selected))
	for _, it := range selected {
		var done bool
		if completed != nil {
			done = completed[it.ID]
		} else {
			done = storyItemIsDone(it)
		}
		var isRun bool
		if !done {
			if running != nil {
				isRun = running[it.ID]
			} else {
				isRun = storyItemIsRunning(it)
			}
		}
		nodes = append(nodes, domain.StoryNode{
			ID:        it.ID,
			Title:     it.Title,
			DependsOn: it.DependsOn,
			Data:      it.Data,
			Status:    it.St,
			Done:      done,
			Running:   isRun,
		})
	}

	plan := domain.BuildStoryDAG(nodes)
	if len(plan.MissingDeps) > 0 {
		// 过滤已在单元账本或合入队列中完成的前置依赖（属于已满足的外部前置，而非缺失依赖）；
		// 仅当依赖在账本中不存在，或存在但尚未完成且未被纳入本次选中集合时才记为 MissingDeps。
		completedUpper := make(map[string]bool, len(completed))
		for id, ok := range completed {
			if ok {
				completedUpper[strings.ToUpper(strings.TrimSpace(id))] = true
			}
		}
		filtered := make(map[string][]string, len(plan.MissingDeps))
		for storyID, deps := range plan.MissingDeps {
			var unresolved []string
			for _, dep := range deps {
				depUpper := strings.ToUpper(strings.TrimSpace(dep))
				if completedUpper[depUpper] {
					continue
				}
				if depItem, exists := storyByUpper[depUpper]; exists && storyItemIsDone(depItem) {
					continue
				}
				unresolved = append(unresolved, dep)
			}
			if len(unresolved) > 0 {
				filtered[storyID] = unresolved
			}
		}
		if len(filtered) > 0 {
			plan.MissingDeps = filtered
		} else {
			plan.MissingDeps = nil
		}
	}
	return plan, selectedIDs, nil
}

// ---------- HTTP Handlers ----------

// getUnitStoryDAG 处理 GET /api/units/{id}/story-dag：
// 返回当前单元完整的 Story DAG 规划、可并行启动集合、活跃批次与串行合入队列状态。
func (s *Server) getUnitStoryDAG(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	unitID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.registeredUnit(r.Context(), unitID); err != nil {
		return err
	}
	v, err := s.loadState(r, unitID)
	if err != nil {
		return err
	}

	// 读取路径同步对账一次活跃批次：兜底任何丢失事件，确保刷新页面即刻收敛终态、自动入队 Merge Queue 并唤醒排队项。
	if _, _, recErr := s.reconcileUnitStoryBatch(r.Context(), unitID, v); recErr != nil {
		slog.Warn("story-dag 读取路径对账批次状态失败", "unit", unitID, "err", recErr)
	}

	dag, mq := s.ensureStoryDAG()
	mode := mq.GetMergeMode(unitID)
	unitAutoRework := s.getUnitAutoRework(unitID)
	completed, running := s.collectUnitStoryState(unitID, v)
	plan, _, err := buildUnitStoryDAGPlan(v, nil, true, completed, running)
	if err != nil {
		return err
	}

	maxParallel := defaultStoryDAGMaxParallel
	var batch StoryDAGBatch
	dag.mu.Lock()
	if st := dag.batches[unitID]; st != nil {
		batch = cloneStoryDAGBatch(st.batch)
		if batch.MaxParallel > 0 {
			maxParallel = batch.MaxParallel
		}
		batch.MergeMode = mode
	} else {
		batch = StoryDAGBatch{
			Status:       BatchStatusIdle,
			StoryIDs:     []string{},
			StartedIDs:   []string{},
			QueuedIDs:    []string{},
			CompletedIDs: []string{},
			MaxParallel:  maxParallel,
			MergeMode:    mode,
			AutoRework:   unitAutoRework,
		}
	}
	dag.mu.Unlock()

	readyIDs := domain.ReadyStories(plan, completed, running, maxParallel)
	if readyIDs == nil {
		readyIDs = []string{}
	}
	queue := mq.ListEntries(unitID)
	if queue == nil {
		queue = []MergeQueueEntry{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"unit":        unitID,
		"mergeMode":   mode,
		"autoRework":  unitAutoRework,
		"maxParallel": maxParallel,
		"plan":        plan,
		"readyIds":    readyIDs,
		"batch":       batch,
		"mergeQueue":  queue,
	})
	return nil
}

// analyzeUnitStoryDAG 处理 POST /api/units/{id}/story-dag/analyze：
// 按指定 storyIds（为空时自动选取单元全部未完成 Story）返回依赖图、环检测、隐式资源冲突与当前可并行启动集合。
func (s *Server) analyzeUnitStoryDAG(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	unitID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.registeredUnit(r.Context(), unitID); err != nil {
		return err
	}

	var in struct {
		StoryIDs    []string `json:"storyIds"`
		MaxParallel int      `json:"maxParallel"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
	}

	v, err := s.loadState(r, unitID)
	if err != nil {
		return err
	}
	if _, _, recErr := s.reconcileUnitStoryBatch(r.Context(), unitID, v); recErr != nil {
		slog.Warn("story-dag 分析前对账批次状态失败", "unit", unitID, "err", recErr)
	}
	_, mq := s.ensureStoryDAG()
	mode := mq.GetMergeMode(unitID)
	completed, running := s.collectUnitStoryState(unitID, v)
	plan, _, err := buildUnitStoryDAGPlan(v, in.StoryIDs, false, completed, running)
	if err != nil {
		return err
	}

	maxParallel := in.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultStoryDAGMaxParallel
	}
	if maxParallel > maxStoryDAGParallelLimit {
		maxParallel = maxStoryDAGParallelLimit
	}
	readyIDs := domain.ReadyStories(plan, completed, running, maxParallel)
	if readyIDs == nil {
		readyIDs = []string{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"unit":      unitID,
		"mergeMode": mode,
		"plan":      plan,
		"readyIds":  readyIDs,
	})
	return nil
}

// startUnitStoryDAGBatch 处理 POST /api/units/{id}/story-dag/batch：
// 校验无环且前置依赖齐备后，按 maxParallel（默认 3）并行启动入度为 0 的 Story（绑定仓库时自动准备独立 gitwt worktree），
// 其余依赖未满足或超并发槽位的 Story 记入等待队列，上游合入 main 后自动唤醒。
func (s *Server) startUnitStoryDAGBatch(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBuild); err != nil {
		return err
	}
	unitID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.registeredUnit(r.Context(), unitID); err != nil {
		return err
	}

	var in struct {
		StoryIDs    []string `json:"storyIds"`
		MaxParallel int      `json:"maxParallel"`
		MergeMode   string   `json:"mergeMode"`
		AutoRework  *bool    `json:"autoRework"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
	}

	dag, mq := s.ensureStoryDAG()
	mode := mq.GetMergeMode(unitID)
	if strings.TrimSpace(in.MergeMode) != "" {
		norm, ok := normalizeMergeMode(in.MergeMode)
		if !ok {
			return fmt.Errorf("%w：mergeMode 仅支持 auto 或 manual，收到 %q", errBadRequest, in.MergeMode)
		}
		if _, err := mq.SetMergeMode(unitID, norm); err != nil {
			return err
		}
		mode = norm
	}
	autoRework := s.getUnitAutoRework(unitID)
	if in.AutoRework != nil {
		autoRework = s.setUnitAutoRework(unitID, *in.AutoRework)
	}

	maxParallel := in.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultStoryDAGMaxParallel
	}
	if maxParallel > maxStoryDAGParallelLimit {
		maxParallel = maxStoryDAGParallelLimit
	}

	v, err := s.loadState(r, unitID)
	if err != nil {
		return err
	}
	if _, _, recErr := s.reconcileUnitStoryBatch(r.Context(), unitID, v); recErr != nil {
		slog.Warn("story-dag 启动前对账批次状态失败", "unit", unitID, "err", recErr)
	}
	completed, running := s.collectUnitStoryState(unitID, v)
	plan, selectedIDs, err := buildUnitStoryDAGPlan(v, in.StoryIDs, false, completed, running)
	if err != nil {
		return err
	}
	if len(selectedIDs) == 0 {
		return fmt.Errorf("%w：当前没有可调度的未完成 Story", errBadRequest)
	}

	// 严格拦截环依赖与缺失前置依赖。
	if plan.HasCycle {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":     fmt.Sprintf("存在环依赖，无法启动批量并行交付：%s", strings.Join(plan.CyclePath, " -> ")),
			"cyclePath": plan.CyclePath,
			"plan":      plan,
		})
		return nil
	}
	if len(plan.MissingDeps) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":       "存在缺失的前置依赖，无法启动批量并行交付",
			"missingDeps": plan.MissingDeps,
			"plan":        plan,
		})
		return nil
	}

	readyIDs := domain.ReadyStories(plan, completed, running, maxParallel)
	batchID := "BATCH-" + strings.ToUpper(rand.Text()[:8])

	// 先确定本批次全部 Story 的有序列表（优先按拓扑波次展开，确保排队顺序确定）。
	orderedBatchIDs := flattenPlanStoryIDs(plan, selectedIDs)
	completedIDs := make([]string, 0)
	for _, sid := range orderedBatchIDs {
		if completed[sid] {
			completedIDs = append(completedIDs, sid)
		}
	}

	// 启动所有当前就绪的 Story（绑定 Git 仓库时为每个 Story 准备独立 gitwt worktree 分支 i3/story/<US-ID>）。
	startedIDs := make([]string, 0, len(readyIDs))
	worktrees := make(map[string]gitwt.WorktreeInfo, len(readyIDs))
	fallbacks := make(map[string]string)
	var startErrors []string

	for _, sid := range readyIDs {
		title := ""
		if it := v.Items[sid]; it != nil {
			title = it.Title
		}
		wtInfo, fallbackReason, startErr := s.prepareAndStartStory(r.Context(), c.Role, unitID, batchID, sid, title)
		if startErr != nil {
			startErrors = append(startErrors, fmt.Sprintf("%s: %v", sid, startErr))
			continue
		}
		startedIDs = append(startedIDs, sid)
		if wtInfo != nil {
			worktrees[sid] = *wtInfo
		}
		if fallbackReason != "" {
			fallbacks[sid] = fallbackReason
		}
	}

	if len(readyIDs) > 0 && len(startedIDs) == 0 {
		return fmt.Errorf("%w：批量启动 Story 失败：%s", errBadRequest, strings.Join(startErrors, "；"))
	}

	startedSet := make(map[string]bool, len(startedIDs))
	for _, sid := range startedIDs {
		startedSet[sid] = true
	}
	completedSet := make(map[string]bool, len(completedIDs))
	for _, sid := range completedIDs {
		completedSet[sid] = true
	}
	queuedIDs := make([]string, 0, len(orderedBatchIDs))
	for _, sid := range orderedBatchIDs {
		if completedSet[sid] || startedSet[sid] {
			continue
		}
		queuedIDs = append(queuedIDs, sid)
	}

	batchStatus := computeBatchStatus(orderedBatchIDs, startedIDs, queuedIDs)
	now := dag.now().UTC().Format(time.RFC3339)
	batch := StoryDAGBatch{
		BatchID:      batchID,
		Status:       batchStatus,
		StoryIDs:     orderedBatchIDs,
		StartedIDs:   startedIDs,
		QueuedIDs:    queuedIDs,
		CompletedIDs: completedIDs,
		MaxParallel:  maxParallel,
		MergeMode:    mode,
		AutoRework:   autoRework,
		UpdatedAt:    now,
	}

	dag.mu.Lock()
	dag.batches[unitID] = &unitDAGBatchState{
		batch:         cloneStoryDAGBatch(batch),
		role:          c.Role,
		worktrees:     worktrees,
		fallbacks:     fallbacks,
		requestedPlan: plan,
	}
	dag.mu.Unlock()

	s.publish(unitID, "story.dag.updated", map[string]any{
		"unit":       unitID,
		"batchId":    batchID,
		"status":     batch.Status,
		"startedIds": startedIDs,
		"queuedIds":  queuedIDs,
		"mergeMode":  mode,
		"autoRework": autoRework,
	})

	resp := map[string]any{
		"batchId":    batchID,
		"startedIds": startedIDs,
		"queuedIds":  queuedIDs,
		"plan":       plan,
		"mergeMode":  mode,
		"autoRework": autoRework,
	}
	if len(startErrors) > 0 {
		resp["warnings"] = startErrors
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// setUnitMergeMode 处理 PATCH /api/units/{id}/merge-mode：
// 切换单元合入策略（auto / manual）并广播 SSE 通知。
func (s *Server) setUnitMergeMode(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBuild); err != nil {
		return err
	}
	unitID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.registeredUnit(r.Context(), unitID); err != nil {
		return err
	}
	var in struct {
		MergeMode string `json:"mergeMode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	dag, mq := s.ensureStoryDAG()
	mode, err := mq.SetMergeMode(unitID, in.MergeMode)
	if err != nil {
		return err
	}

	dag.mu.Lock()
	if st := dag.batches[unitID]; st != nil {
		st.batch.MergeMode = mode
		st.batch.UpdatedAt = dag.now().UTC().Format(time.RFC3339)
	}
	dag.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"unit":      unitID,
		"mergeMode": mode,
	})
	return nil
}

// setUnitAutoReworkHandler 处理 PATCH /api/units/{id}/auto-rework：
// 切换单元级无人干预 AI 自动修复开关（默认 true）并同步活跃批次与广播 SSE 通知（#IL2AG0）。
func (s *Server) setUnitAutoReworkHandler(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBuild); err != nil {
		return err
	}
	unitID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.registeredUnit(r.Context(), unitID); err != nil {
		return err
	}
	var in struct {
		AutoRework *bool `json:"autoRework"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.AutoRework == nil {
		return fmt.Errorf("%w：缺少布尔字段 autoRework", errBadRequest)
	}
	enabled := s.setUnitAutoRework(unitID, *in.AutoRework)

	dag, _ := s.ensureStoryDAG()
	dag.mu.Lock()
	if st := dag.batches[unitID]; st != nil {
		st.batch.AutoRework = enabled
		st.batch.UpdatedAt = dag.now().UTC().Format(time.RFC3339)
	}
	dag.mu.Unlock()

	s.publish(unitID, "story.dag.updated", map[string]any{
		"unit":       unitID,
		"autoRework": enabled,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"unit":       unitID,
		"autoRework": enabled,
	})
	return nil
}

// mergeUnitStoryQueueEntry 处理 POST /api/units/{id}/merge-queue/{storyId}/merge：
// 支持 manual 审批模式一键触发合入，或冲突手动修复后重新触发 Rebase -> MergeReview -> DeleteBranch -> Cleanup -> SyncMain -> 唤醒下游。
func (s *Server) mergeUnitStoryQueueEntry(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBuild); err != nil {
		return err
	}
	unitID := strings.TrimSpace(r.PathValue("id"))
	storyID := strings.TrimSpace(r.PathValue("storyId"))
	if _, err := s.registeredUnit(r.Context(), unitID); err != nil {
		return err
	}
	if storyID == "" {
		return fmt.Errorf("%w：缺少 storyId", errBadRequest)
	}

	mq := s.ensureMergeQueue()
	entry, unblockedIDs, err := mq.ManualMerge(r.Context(), unitID, storyID)
	if unblockedIDs == nil {
		unblockedIDs = []string{}
	}
	if err != nil {
		if errors.Is(err, errNotFound) || errors.Is(err, ErrWorkerDisabled) {
			return err
		}
		if errors.Is(err, ErrMergeQueueConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":        err.Error(),
				"unit":         unitID,
				"entry":        entry,
				"unblockedIds": unblockedIDs,
			})
			return nil
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":        err.Error(),
			"unit":         unitID,
			"entry":        entry,
			"unblockedIds": unblockedIDs,
		})
		return nil
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"unit":         unitID,
		"entry":        entry,
		"unblockedIds": unblockedIDs,
	})
	return nil
}

// ---------- Worktree 隔离准备、工作流启动与上游合入自动唤醒 ----------

func (s *Server) prepareAndStartStory(
	ctx context.Context,
	role Role,
	unitID, batchID, storyID, title string,
) (*gitwt.WorktreeInfo, string, error) {
	dag, mq := s.ensureStoryDAG()
	branch := gitwt.StoryBranch(storyID)
	var (
		wtInfo         *gitwt.WorktreeInfo
		worktreePath   string
		repoBound      bool
		fallbackReason string
	)

	if mq.deps.ResolveRepo != nil {
		target, bound, err := mq.deps.ResolveRepo(ctx, unitID)
		if err != nil {
			fallbackReason = fmt.Sprintf("读取单元 Git 仓库配置失败，降级走常规工作流：%v", err)
			slog.Warn("story-dag 仓库解析失败，降级常规工作流", "unit", unitID, "story", storyID, "err", err)
		} else if bound && mq.deps.Worktree != nil {
			repoBound = true
			info, wtErr := mq.deps.Worktree.PrepareStoryWorktree(ctx, target.RepoConfig, storyID)
			if wtErr != nil {
				fallbackReason = fmt.Sprintf("准备 Story worktree 失败，降级走常规工作流：%v", wtErr)
				slog.Warn("story-dag 准备隔离 worktree 失败，降级常规工作流", "unit", unitID, "story", storyID, "err", wtErr)
				repoBound = false
			} else {
				wtInfo = &info
				worktreePath = info.WorktreePath
				branch = info.Branch
			}
		} else {
			fallbackReason = "单元未绑定 Git 仓库，降级走常规交付工作流"
			slog.Info("story-dag 单元未绑定 Git 仓库，降级常规工作流", "unit", unitID, "story", storyID)
		}
	} else {
		fallbackReason = "未配置 Git 仓库解析器，降级走常规交付工作流"
	}

	req := StoryStartRequest{
		UnitID:         unitID,
		StoryID:        storyID,
		Title:          title,
		BatchID:        batchID,
		Role:           role,
		Branch:         branch,
		WorktreePath:   worktreePath,
		RepoBound:      repoBound,
		FallbackReason: fallbackReason,
	}
	starter := dag.storyStart
	if starter == nil {
		starter = s.defaultStartStoryForBatch
	}
	if err := starter(ctx, req); err != nil {
		return nil, fallbackReason, err
	}
	// 启动成功后立即登记 running 追踪条目，使前端实时可见分支与降级说明。
	mqBranch := ""
	if wtInfo != nil {
		mqBranch = wtInfo.Branch
	}
	mq.TrackRunning(MergeTrackRequest{
		UnitID:       unitID,
		StoryID:      storyID,
		Title:        title,
		Branch:       mqBranch,
		WorktreePath: worktreePath,
		Error:        fallbackReason,
	})
	return wtInfo, fallbackReason, nil
}

type dagWorktreeRunCtxKey struct{}

func withDAGWorktreeRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, dagWorktreeRunCtxKey{}, true)
}

func isDAGWorktreeRun(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(dagWorktreeRunCtxKey{}).(bool)
	return v
}

// defaultStartStoryForBatch 复用现有 POST /api/items/{id}/run?pbc={unit} 发起 Story 交付工作流，
// 保持账本准入校验、Dapr 实例防重与事件通知口径完全一致。
func (s *Server) defaultStartStoryForBatch(ctx context.Context, req StoryStartRequest) error {
	role := req.Role
	if !role.Valid() {
		role = RoleDA
	}
	runCtx := ctx
	if strings.TrimSpace(req.WorktreePath) != "" || req.RepoBound {
		runCtx = withDAGWorktreeRun(runCtx)
	}
	code, body, err := s.invokeAsRole(runCtx, role, http.MethodPost,
		"/api/items/"+url.PathEscape(req.StoryID)+"/run?pbc="+url.QueryEscape(req.UnitID), nil)
	if err != nil {
		return err
	}
	if code != http.StatusAccepted && code != http.StatusOK {
		return extractAPIError(code, body)
	}
	if req.FallbackReason != "" {
		_ = s.appendItemNote(ctx, req.UnitID, role.String(), store.ItemNote{
			ID:     req.StoryID,
			Kind:   "system",
			Action: "dag_batch",
			Text:   fmt.Sprintf("【DAG 批量调度 %s】%s", req.BatchID, req.FallbackReason),
			By:     "story-dag",
		})
	} else if req.WorktreePath != "" {
		_ = s.appendItemNote(ctx, req.UnitID, role.String(), store.ItemNote{
			ID:     req.StoryID,
			Kind:   "system",
			Action: "dag_batch",
			Text:   fmt.Sprintf("【DAG 批量调度 %s】已在隔离 worktree 准备分支 %s（%s）", req.BatchID, req.Branch, req.WorktreePath),
			By:     "story-dag",
		})
	}
	return nil
}

// isStoryDAGReconcileEvent 判断 SSE/账本事件是否可能带来 Story 终态变更，从而需要触发批次对账。
func isStoryDAGReconcileEvent(eventType string) bool {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "item.verified", "item.tagged", "tag.created", "item.published",
		"item.blocked", "item.failed", "item.run.failed",
		"item.waiting", "item.step.done", "item.run.finished",
		"item.changed", "fact.appended", "event.received":
		return true
	default:
		return false
	}
}

func (s *Server) hasActiveStoryDAGBatchLocked(dag *storyDAGScheduler, unitID string) bool {
	if dag == nil || unitID == "" {
		return false
	}
	st := dag.batches[unitID]
	if st == nil || len(st.batch.StoryIDs) == 0 {
		return false
	}
	return st.batch.Status == BatchStatusRunning || len(st.batch.StartedIDs) > 0 || len(st.batch.QueuedIDs) > 0
}

// hasReconcilableStoryDAGBatchLocked 判断单元批次是否需要响应工作项终态事件触发对账：
// 除运行中或排队中的批次外，仍含 BlockedIDs 的批次也必须参与对账，以便曾受阻 Story 单独重跑通过后自动收敛。
func (s *Server) hasReconcilableStoryDAGBatchLocked(dag *storyDAGScheduler, unitID string) bool {
	if s.hasActiveStoryDAGBatchLocked(dag, unitID) {
		return true
	}
	if dag == nil || unitID == "" {
		return false
	}
	st := dag.batches[unitID]
	return st != nil && len(st.batch.StoryIDs) > 0 && len(st.batch.BlockedIDs) > 0
}

// StoryHasActiveWorktreeBatch 是 storyHasActiveWorktreeBatch 的导出包装，供 cmd 装配层注入 wf.Deps。
func (s *Server) StoryHasActiveWorktreeBatch(unitID, storyID string) bool {
	return s.storyHasActiveWorktreeBatch(unitID, storyID)
}

// UnitHasActiveWorktreeBatch 是 unitHasActiveWorktreeBatch 的导出包装，供 cmd 装配层注入 wf.Deps。
func (s *Server) UnitHasActiveWorktreeBatch(unitID string) bool {
	return s.unitHasActiveWorktreeBatch(unitID)
}

// storyHasActiveWorktreeBatch 判断指定 Story 当前是否处于活跃的 DAG Worktree 批次中
// （已分配隔离 worktree 且尚未经由 PR/Merge Queue 合入 main）。
// 当返回 true 时，交付与 Spec/AI 修复过程中的自动直推 main 钩子必须跳过，确保特性分支携带真实非空 diff（#IL2BP8）。
func (s *Server) storyHasActiveWorktreeBatch(unitID, storyID string) bool {
	if s == nil {
		return false
	}
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	if unitID == "" {
		return false
	}
	s.storyDAGMu.Lock()
	dag := s.storyDAG
	mq := s.mergeQueue
	s.storyDAGMu.Unlock()

	if mq != nil && storyID != "" {
		if entry, ok := mq.GetEntry(unitID, storyID); ok && strings.TrimSpace(entry.WorktreePath) != "" {
			if entry.Status != MergeStatusMerged && entry.Status != MergeStatusFailed {
				return true
			}
		}
	}

	if dag == nil {
		return false
	}
	dag.mu.Lock()
	defer dag.mu.Unlock()
	st := dag.batches[unitID]
	if st == nil || !s.hasActiveStoryDAGBatchLocked(dag, unitID) {
		return false
	}
	if storyID == "" {
		return s.unitBatchHasActiveWorktreeLocked(st)
	}
	if slices.Contains(st.batch.CompletedIDs, storyID) || slices.Contains(st.batch.BlockedIDs, storyID) {
		return false
	}
	if wt, ok := st.worktrees[storyID]; ok && strings.TrimSpace(wt.WorktreePath) != "" {
		return true
	}
	return false
}

// unitHasActiveWorktreeBatch 判断指定单元当前是否存在活跃的 DAG Worktree 批次
// （至少有一个未合入且绑定隔离 worktree 的 Story 正在执行或排队合入），用于阻止同单元异步自动同步把在研代码提前直推 main。
func (s *Server) unitHasActiveWorktreeBatch(unitID string) bool {
	if s == nil {
		return false
	}
	unitID = strings.TrimSpace(unitID)
	if unitID == "" {
		return false
	}
	s.storyDAGMu.Lock()
	dag := s.storyDAG
	mq := s.mergeQueue
	s.storyDAGMu.Unlock()

	if mq != nil {
		for _, entry := range mq.ListEntries(unitID) {
			if strings.TrimSpace(entry.WorktreePath) != "" &&
				entry.Status != MergeStatusMerged && entry.Status != MergeStatusFailed {
				return true
			}
		}
	}
	if dag == nil {
		return false
	}
	dag.mu.Lock()
	defer dag.mu.Unlock()
	st := dag.batches[unitID]
	if st == nil || !s.hasActiveStoryDAGBatchLocked(dag, unitID) {
		return false
	}
	return s.unitBatchHasActiveWorktreeLocked(st)
}

func (s *Server) unitBatchHasActiveWorktreeLocked(st *unitDAGBatchState) bool {
	if st == nil {
		return false
	}
	for sid, wt := range st.worktrees {
		if strings.TrimSpace(wt.WorktreePath) == "" {
			continue
		}
		if slices.Contains(st.batch.CompletedIDs, sid) || slices.Contains(st.batch.BlockedIDs, sid) {
			continue
		}
		return true
	}
	return false
}

// onPublishedForStoryDAG 在工作项终态或账本落链事件广播后，按单元防重入异步触发批次对账。
func (s *Server) onPublishedForStoryDAG(unitID, eventType string) {
	unitID = strings.TrimSpace(unitID)
	if s == nil || s.Log == nil || unitID == "" || !isStoryDAGReconcileEvent(eventType) {
		return
	}
	s.storyDAGMu.Lock()
	dag := s.storyDAG
	s.storyDAGMu.Unlock()
	if dag == nil {
		return
	}
	s.scheduleStoryBatchReconcile(unitID)
}

// scheduleStoryBatchReconcile 为指定单元合并去重地调度一次异步批次对账，
// 同一单元同一时刻最多运行一个对账协程，高频事件自动合并为最多一次尾随复检。
func (s *Server) scheduleStoryBatchReconcile(unitID string) {
	unitID = strings.TrimSpace(unitID)
	if s == nil || s.Log == nil || unitID == "" {
		return
	}
	s.storyDAGMu.Lock()
	dag := s.storyDAG
	s.storyDAGMu.Unlock()
	if dag == nil {
		return
	}

	dag.mu.Lock()
	if !s.hasReconcilableStoryDAGBatchLocked(dag, unitID) {
		dag.mu.Unlock()
		return
	}
	if dag.reconciling == nil {
		dag.reconciling = map[string]bool{}
	}
	if dag.reconcileQueued == nil {
		dag.reconcileQueued = map[string]bool{}
	}
	if dag.reconciling[unitID] {
		dag.reconcileQueued[unitID] = true
		dag.mu.Unlock()
		return
	}
	dag.reconciling[unitID] = true
	dag.mu.Unlock()

	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			if _, _, err := s.reconcileUnitStoryBatch(ctx, unitID, nil); err != nil {
				slog.Warn("story-dag 异步对账批次失败", "unit", unitID, "err", err)
			}
			cancel()

			dag.mu.Lock()
			if dag.reconcileQueued[unitID] && s.hasReconcilableStoryDAGBatchLocked(dag, unitID) {
				dag.reconcileQueued[unitID] = false
				dag.mu.Unlock()
				continue
			}
			delete(dag.reconciling, unitID)
			delete(dag.reconcileQueued, unitID)
			dag.mu.Unlock()
			return
		}
	}()
}

// reconcileUnitStoryBatch 对照最新单元账本与 Merge Queue 收敛活跃批次状态：
//  1. 检查 batch.StartedIDs 中每项最新状态：
//     - blocked / failed：移入 BlockedIDs 释放并发槽位，并将 running 队列条目更新为 failed；
//     - verified / tagged / published / done：若拥有 worktree（或单元已绑定 Git 仓库）且尚未进入合入流程，
//     原子入队并异步同步代码快照、提交推分支、建 PR、Rebase 并按 mergeMode 自动合入或停在 awaiting_approval；
//     若已降级无 worktree 或已合入，则立即移入 CompletedIDs 释放并发槽位；
//  2. 若仍有 queuedIds 且当前实际运行数 < maxParallel，按 DAG 拓扑立即启动就绪排队项；
//  3. 按最新运行/完成/受阻/队列状态重算 batch.Status，有变化时广播 story.dag.updated。
func (s *Server) reconcileUnitStoryBatch(ctx context.Context, unitID string, v *store.View) (StoryDAGBatch, []string, error) {
	unitID = strings.TrimSpace(unitID)
	if unitID == "" {
		return StoryDAGBatch{Status: BatchStatusIdle}, []string{}, nil
	}
	dag, mq := s.ensureStoryDAG()
	unlock := dag.lockUnitReconcile(unitID)
	defer unlock()

	dag.mu.Lock()
	st := dag.batches[unitID]
	if st == nil || len(st.batch.StoryIDs) == 0 {
		dag.mu.Unlock()
		// 即使当前没有活跃批次，若 Merge Queue 残留旧批次的无 PR 过期 failed 条目且账本中已重跑通过，也顺手清理。
		if hasClearableStaleFailedEntry(mq.ListEntries(unitID)) {
			if v == nil && s.Log != nil {
				if loadedFacts, lerr := s.Log.Load(ctx, unitID); lerr == nil {
					if projected, perr := store.Project(unitID, loadedFacts); perr == nil {
						v = projected
					}
				}
			}
			if v != nil {
				for _, entry := range mq.ListEntries(unitID) {
					if isClearableStaleFailedEntry(entry) && storyItemIsDone(v.Items[entry.StoryID]) {
						mq.RemoveStaleFailed(unitID, entry.StoryID)
					}
				}
			}
		}
		return StoryDAGBatch{
			Status:       BatchStatusIdle,
			StoryIDs:     []string{},
			StartedIDs:   []string{},
			QueuedIDs:    []string{},
			CompletedIDs: []string{},
			MaxParallel:  defaultStoryDAGMaxParallel,
			MergeMode:    mq.GetMergeMode(unitID),
		}, []string{}, nil
	}
	batchID := st.batch.BatchID
	batchStoryIDs := append([]string(nil), st.batch.StoryIDs...)
	startedSnapshot := append([]string(nil), st.batch.StartedIDs...)
	queuedSnapshot := append([]string(nil), st.batch.QueuedIDs...)
	blockedSnapshot := append([]string(nil), st.batch.BlockedIDs...)
	maxParallel := st.batch.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultStoryDAGMaxParallel
	}
	role := st.role
	if !role.Valid() {
		role = RoleDA
	}
	wtCopy := make(map[string]gitwt.WorktreeInfo, len(st.worktrees))
	for k, info := range st.worktrees {
		wtCopy[k] = info
	}
	fbCopy := make(map[string]string, len(st.fallbacks))
	for k, reason := range st.fallbacks {
		fbCopy[k] = reason
	}
	prevStatus := st.batch.Status
	dag.mu.Unlock()

	if len(startedSnapshot) == 0 && len(queuedSnapshot) == 0 && len(blockedSnapshot) == 0 && !hasClearableStaleFailedEntry(mq.ListEntries(unitID)) {
		dag.mu.Lock()
		var out StoryDAGBatch
		if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
			cur.batch.MergeMode = mq.GetMergeMode(unitID)
			cur.batch.Status = computeBatchStatusWithQueue(cur.batch, mq.ListEntries(unitID))
			out = cloneStoryDAGBatch(cur.batch)
		}
		dag.mu.Unlock()
		return out, []string{}, nil
	}

	var facts []store.Fact
	if v == nil {
		if s.Log == nil {
			return StoryDAGBatch{}, []string{}, nil
		}
		loadedFacts, err := s.Log.Load(ctx, unitID)
		if err != nil {
			return StoryDAGBatch{}, []string{}, err
		}
		facts = loadedFacts
		v, err = store.Project(unitID, facts)
		if err != nil {
			return StoryDAGBatch{}, []string{}, err
		}
	}

	changed := false
	repoBoundChecked := false
	repoBoundVal := false
	checkRepoBound := func() bool {
		if repoBoundChecked {
			return repoBoundVal
		}
		repoBoundChecked = true
		if mq.deps.ResolveRepo == nil {
			return false
		}
		_, bound, err := mq.deps.ResolveRepo(ctx, unitID)
		if err == nil && bound {
			repoBoundVal = true
		}
		return repoBoundVal
	}

	type pendingMergeLaunch struct {
		storyID      string
		title        string
		worktreePath string
		codeFiles    map[string]string
	}
	var launches []pendingMergeLaunch

	// 1. 遍历 StartedIDs，对照最新账本收敛完成态、受阻/失败态与自动 Merge Queue 入队。
	for _, sid := range startedSnapshot {
		var it *store.Item
		if v != nil {
			it = v.Items[sid]
		}
		mqEntry, hasMQEntry := mq.GetEntry(unitID, sid)

		// 若 Merge Queue 已合入且不在 OnMerged 临界窗口内，直接收口到 CompletedIDs。
		if hasMQEntry && mqEntry.Status == MergeStatusMerged && !mq.IsCompleting(unitID, sid) {
			dag.mu.Lock()
			if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
				cur.batch.StartedIDs = removeString(cur.batch.StartedIDs, sid)
				cur.batch.QueuedIDs = removeString(cur.batch.QueuedIDs, sid)
				cur.batch.BlockedIDs = removeString(cur.batch.BlockedIDs, sid)
				if !slices.Contains(cur.batch.CompletedIDs, sid) {
					cur.batch.CompletedIDs = append(cur.batch.CompletedIDs, sid)
				}
				changed = true
			}
			dag.mu.Unlock()
			continue
		}

		if it == nil {
			continue
		}

		if storyItemIsBlockedOrFailed(it) {
			// #IL2AG0：若因 AI 代码评审未通过进入 blocked，先检查/自动拉起无人干预 AI 修复闭环；
			// 修复运行中或刚刚被自动触发时，绝不提前移入 blockedIds，保留槽位与 worktree，并将 mergeQueue 更新为 reworking。
			reworkRunning, reworkStage := s.getReworkState(unitID, sid)
			reworkActive := reworkRunning
			if !reworkActive && s.canRunAutoRework() {
				// 始终基于最新账本重判，防止在 rework 刚结束并写入 verified 的临界窗口用旧快照误判受阻或重复拉起。
				if freshFacts, lerr := s.Log.Load(ctx, unitID); lerr == nil {
					if freshView, perr := store.Project(unitID, freshFacts); perr == nil {
						facts = freshFacts
						v = freshView
						if freshIt := freshView.Items[sid]; freshIt != nil {
							it = freshIt
						}
					}
				}
				if storyItemIsBlockedOrFailed(it) {
					_, active, autoStage := s.tryAutoTriggerAIRework(ctx, unitID, sid, v, facts)
					reworkActive = active
					if active && reworkStage == "" {
						reworkStage = autoStage
					}
				}
			}
			if reworkActive {
				note := formatReworkingQueueHint(it, facts, reworkStage, s.resolveWorkerMaxReworkRounds(ctx))
				if _, updated := mq.MarkReworking(unitID, sid, note); updated || mqEntry.Status != MergeStatusReworking {
					changed = true
				}
				continue
			}

			if storyItemIsBlockedOrFailed(it) {
				reason := strings.TrimSpace(it.Blocked)
				if reason == "" {
					reason = strings.TrimSpace(it.Failed)
				}
				if reason == "" {
					reason = fmt.Sprintf("工作项交付未通过（run=%s）", strings.TrimSpace(it.Run))
				}
				dag.mu.Lock()
				if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
					cur.batch.StartedIDs = removeString(cur.batch.StartedIDs, sid)
					cur.batch.QueuedIDs = removeString(cur.batch.QueuedIDs, sid)
					if !slices.Contains(cur.batch.BlockedIDs, sid) {
						cur.batch.BlockedIDs = append(cur.batch.BlockedIDs, sid)
					}
					changed = true
				}
				dag.mu.Unlock()
				mq.MarkRunningFailed(unitID, sid, reason)
				continue
			}
		}

		if storyItemIsDone(it) {
			if hasMQEntry && mq.IsCompleting(unitID, sid) {
				// 正在执行 OnMerged，由 onStoryMerged 同步收口并唤醒下游。
				continue
			}
			// 若自动修复仍在收尾且当前尚未落 verified（例如旧流水线 waiting 态正在跑额外复审），等待复审结束再推进合入。
			if reworkRunning, _ := s.getReworkState(unitID, sid); reworkRunning && !strings.EqualFold(strings.TrimSpace(it.Run), "verified") {
				continue
			}
			wtPath := strings.TrimSpace(wtCopy[sid].WorktreePath)
			branch := strings.TrimSpace(wtCopy[sid].Branch)
			if wtPath == "" && hasMQEntry {
				wtPath = strings.TrimSpace(mqEntry.WorktreePath)
			}
			if branch == "" && hasMQEntry {
				branch = strings.TrimSpace(mqEntry.Branch)
			}
			fbReason := strings.TrimSpace(fbCopy[sid])

			shouldMerge := wtPath != ""
			if !shouldMerge && fbReason == "" && checkRepoBound() {
				shouldMerge = true
			}

			if shouldMerge {
				if !hasMQEntry || mqEntry.Status == MergeStatusRunning || mqEntry.Status == MergeStatusReworking {
					_, claimed, claimErr := mq.TryClaimAutoEnqueue(MergeEnqueueRequest{
						UnitID:       unitID,
						StoryID:      sid,
						Title:        it.Title,
						Branch:       branch,
						WorktreePath: wtPath,
					})
					if claimErr != nil {
						slog.Warn("story-dag 自动入队 Merge Queue 失败", "unit", unitID, "story", sid, "err", claimErr)
					} else if claimed {
						launches = append(launches, pendingMergeLaunch{
							storyID:      sid,
							title:        it.Title,
							worktreePath: wtPath,
							codeFiles:    extractLedgerCodeFiles(v, it),
						})
						changed = true
					}
				}
				continue
			}

			// 已降级无 worktree 且未绑定 Git 仓库：立即释放并发槽位并移入 CompletedIDs。
			dag.mu.Lock()
			if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
				cur.batch.StartedIDs = removeString(cur.batch.StartedIDs, sid)
				cur.batch.QueuedIDs = removeString(cur.batch.QueuedIDs, sid)
				cur.batch.BlockedIDs = removeString(cur.batch.BlockedIDs, sid)
				if !slices.Contains(cur.batch.CompletedIDs, sid) {
					cur.batch.CompletedIDs = append(cur.batch.CompletedIDs, sid)
				}
				changed = true
			}
			dag.mu.Unlock()
			if hasMQEntry && (mqEntry.Status == MergeStatusRunning || mqEntry.Status == MergeStatusReworking) {
				if isWorktreeDegradeError(fbReason) {
					mq.MarkRunningFailed(unitID, sid, "Story 已完成交付，但因 Worktree 降级未自动推 PR："+fbReason)
				} else {
					mq.RemoveRunning(unitID, sid)
				}
			}
		}
	}

	// 1b. 对账 BlockedIDs：若曾阻断的 Story 经单条重跑在最新账本中已达到完成态，
	// 且 Merge Queue 中没有待人工审批/待合入/冲突的有效 PR，自动将其从 BlockedIDs 移入 CompletedIDs，
	// 并清理过期的无 PR failed 记录（#IL2D9H）。
	for _, sid := range blockedSnapshot {
		var it *store.Item
		if v != nil {
			it = v.Items[sid]
		}
		if !storyItemIsDone(it) {
			continue
		}
		mqEntry, hasMQEntry := mq.GetEntry(unitID, sid)
		if hasPendingMergePR(mqEntry, hasMQEntry) {
			continue
		}
		dag.mu.Lock()
		if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
			cur.batch.BlockedIDs = removeString(cur.batch.BlockedIDs, sid)
			cur.batch.StartedIDs = removeString(cur.batch.StartedIDs, sid)
			cur.batch.QueuedIDs = removeString(cur.batch.QueuedIDs, sid)
			if !slices.Contains(cur.batch.CompletedIDs, sid) {
				cur.batch.CompletedIDs = append(cur.batch.CompletedIDs, sid)
			}
			changed = true
		}
		dag.mu.Unlock()
		if hasMQEntry {
			if isStaleNonPRFailedEntry(mqEntry) {
				mq.RemoveStaleFailed(unitID, sid)
			} else if mqEntry.Status == MergeStatusRunning || mqEntry.Status == MergeStatusReworking {
				mq.RemoveRunning(unitID, sid)
			}
		}
	}

	// 1c. 兜底清理 Merge Queue 中残留的无 PR 过期 failed 记录（如旧批次阻断项在后续单条重跑通过）。
	if v != nil {
		for _, entry := range mq.ListEntries(unitID) {
			if isClearableStaleFailedEntry(entry) && storyItemIsDone(v.Items[entry.StoryID]) {
				if mq.RemoveStaleFailed(unitID, entry.StoryID) {
					changed = true
				}
			}
		}
	}

	// 启动已认领的异步 Merge Queue 合入协程。
	for _, job := range launches {
		j := job
		go s.runAutoStoryMerge(unitID, batchID, j.storyID, j.title, j.worktreePath, j.codeFiles)
	}

	// 2. 对账完已占用槽位后，若仍有排队项且存在空闲并发槽位，立即按 DAG 拓扑唤醒就绪 Story。
	wokenIDs, wakeErr := s.wakeQueuedStoriesLocked(ctx, unitID, batchID, role, maxParallel, batchStoryIDs, v, "")
	if wakeErr != nil {
		slog.Warn("story-dag 对账唤醒排队 Story 失败", "unit", unitID, "err", wakeErr)
	}
	if len(wokenIDs) > 0 {
		changed = true
	}

	// 3. 重新计算 batch.Status，有变化时广播 story.dag.updated。
	var finalBatch StoryDAGBatch
	dag.mu.Lock()
	if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
		cur.batch.MergeMode = mq.GetMergeMode(unitID)
		cur.batch.Status = computeBatchStatusWithQueue(cur.batch, mq.ListEntries(unitID))
		if cur.batch.Status != prevStatus {
			changed = true
		}
		if changed {
			cur.batch.UpdatedAt = dag.now().UTC().Format(time.RFC3339)
		}
		finalBatch = cloneStoryDAGBatch(cur.batch)
	}
	dag.mu.Unlock()

	if changed && finalBatch.BatchID != "" {
		s.publish(unitID, "story.dag.updated", map[string]any{
			"unit":         unitID,
			"batchId":      finalBatch.BatchID,
			"status":       finalBatch.Status,
			"startedIds":   finalBatch.StartedIDs,
			"queuedIds":    finalBatch.QueuedIDs,
			"completedIds": finalBatch.CompletedIDs,
			"blockedIds":   finalBatch.BlockedIDs,
			"unblockedIds": wokenIDs,
			"mergeMode":    finalBatch.MergeMode,
			"autoRework":   finalBatch.AutoRework,
		})
	}
	return finalBatch, wokenIDs, nil
}

// wakeQueuedStoriesLocked 在持有 unitReconcileMu 的前提下，从当前批次的 queuedIds 中计算并启动就绪 Story。
// forceCompletedID 用于 onStoryMerged 显式确保刚合入的上游 Story 被视为已完成。
func (s *Server) wakeQueuedStoriesLocked(
	ctx context.Context,
	unitID, batchID string,
	role Role,
	maxParallel int,
	batchStoryIDs []string,
	v *store.View,
	forceCompletedID string,
) ([]string, error) {
	dag, _ := s.ensureStoryDAG()

	dag.mu.Lock()
	cur := dag.batches[unitID]
	if cur == nil || cur.batch.BatchID != batchID || len(cur.batch.QueuedIDs) == 0 {
		dag.mu.Unlock()
		return []string{}, nil
	}
	queuedSnapshot := append([]string(nil), cur.batch.QueuedIDs...)
	blockedSet := make(map[string]bool, len(cur.batch.BlockedIDs))
	for _, bid := range cur.batch.BlockedIDs {
		blockedSet[bid] = true
	}
	dag.mu.Unlock()

	completed, running := s.collectUnitStoryState(unitID, v)
	if forceCompletedID != "" {
		completed[forceCompletedID] = true
		delete(running, forceCompletedID)
	}
	for bid := range blockedSet {
		delete(completed, bid)
		delete(running, bid)
	}

	plan, _, err := buildUnitStoryDAGPlan(v, batchStoryIDs, true, completed, running)
	if err != nil {
		return []string{}, err
	}

	runningUpper := make(map[string]struct{}, len(running))
	for id, ok := range running {
		if ok && strings.TrimSpace(id) != "" {
			runningUpper[strings.ToUpper(strings.TrimSpace(id))] = struct{}{}
		}
	}
	availableSlots := maxParallel - len(runningUpper)
	if availableSlots <= 0 {
		return []string{}, nil
	}

	// 放宽 ReadyStories 的返回上限再按 queuedSet 过滤并截断至 availableSlots，
	// 防止已受阻/失败（不在 completed 也不在 running 中）的历史节点抢占槽位名额而把真正排队的独立 Story 挤掉。
	readyIDs := domain.ReadyStories(plan, completed, running, len(runningUpper)+len(plan.Nodes))
	queuedSet := make(map[string]bool, len(queuedSnapshot))
	for _, qid := range queuedSnapshot {
		queuedSet[qid] = true
	}

	woken := make([]string, 0, availableSlots)
	newWorktrees := make(map[string]gitwt.WorktreeInfo)
	newFallbacks := make(map[string]string)
	for _, sid := range readyIDs {
		if len(woken) >= availableSlots {
			break
		}
		if !queuedSet[sid] || blockedSet[sid] {
			continue
		}
		if v != nil && storyItemIsBlockedOrFailed(v.Items[sid]) {
			continue
		}
		title := ""
		if v != nil && v.Items[sid] != nil {
			title = v.Items[sid].Title
		}
		wtInfo, fallbackReason, startErr := s.prepareAndStartStory(ctx, role, unitID, batchID, sid, title)
		if startErr != nil {
			slog.Warn("story-dag 唤醒下游/排队 Story 失败", "unit", unitID, "story", sid, "err", startErr)
			continue
		}
		woken = append(woken, sid)
		if wtInfo != nil {
			newWorktrees[sid] = *wtInfo
		}
		if fallbackReason != "" {
			newFallbacks[sid] = fallbackReason
		}
	}

	if len(woken) > 0 {
		dag.mu.Lock()
		if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
			for _, sid := range woken {
				cur.batch.QueuedIDs = removeString(cur.batch.QueuedIDs, sid)
				if !slices.Contains(cur.batch.StartedIDs, sid) {
					cur.batch.StartedIDs = append(cur.batch.StartedIDs, sid)
				}
				if wt, ok := newWorktrees[sid]; ok {
					if cur.worktrees == nil {
						cur.worktrees = map[string]gitwt.WorktreeInfo{}
					}
					cur.worktrees[sid] = wt
				}
				if fb, ok := newFallbacks[sid]; ok {
					if cur.fallbacks == nil {
						cur.fallbacks = map[string]string{}
					}
					cur.fallbacks[sid] = fb
				}
			}
		}
		dag.mu.Unlock()
	}
	return woken, nil
}

// runAutoStoryMerge 异步将已通过交付流水线的 Story 最新账本代码快照同步到隔离 worktree，
// 再经单元串行 Merge Queue 完成 Commit -> Push -> CreateReview -> Rebase -> 按 mergeMode 合入或等待审批。
func (s *Server) runAutoStoryMerge(unitID, batchID, storyID, title, worktreePath string, codeFiles map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	dag, mq := s.ensureStoryDAG()
	defer s.scheduleStoryBatchReconcile(unitID)

	// 若启动时未预先准备 worktree 但单元已绑定 Git 仓库，在此补建 worktree。
	if strings.TrimSpace(worktreePath) == "" && mq.deps.ResolveRepo != nil && mq.deps.Worktree != nil {
		target, bound, err := mq.deps.ResolveRepo(ctx, unitID)
		if err != nil {
			mq.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusFailed
				cur.Error = fmt.Sprintf("解析单元仓库配置失败：%v", err)
			})
			return
		}
		if !bound {
			mq.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusFailed
				cur.Error = "单元尚未绑定 Git 仓库，无法执行自动 PR 合入"
			})
			return
		}
		wtInfo, wtErr := mq.deps.Worktree.PrepareStoryWorktree(ctx, target.RepoConfig, storyID)
		if wtErr != nil {
			mq.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusFailed
				cur.Error = fmt.Sprintf("准备 Story worktree 失败：%v", wtErr)
			})
			return
		}
		worktreePath = wtInfo.WorktreePath
		mq.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
			cur.WorktreePath = wtInfo.WorktreePath
			cur.Branch = wtInfo.Branch
		})
		dag.mu.Lock()
		if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
			if cur.worktrees == nil {
				cur.worktrees = map[string]gitwt.WorktreeInfo{}
			}
			cur.worktrees[storyID] = wtInfo
		}
		dag.mu.Unlock()
	}

	// 将最新账本代码快照合并同步到隔离 worktree（叠加在现有基线文件之上，不误删文档/非代码基线文件）。
	if strings.TrimSpace(worktreePath) != "" && mq.deps.Worktree != nil && len(codeFiles) > 0 {
		mergedFiles := make(map[string]string, len(codeFiles))
		existing, readErr := mq.deps.Worktree.ReadWorktreeFiles(worktreePath)
		if readErr == nil {
			readErr = guardStoryOverlay(existing, codeFiles)
		}
		if readErr != nil {
			mq.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) { cur.Status = MergeStatusFailed; cur.Error = readErr.Error() })
			return
		}
		for p, content := range existing {
			mergedFiles[p] = content
		}
		for rawPath, content := range codeFiles {
			if clean := normalizeRepoFilePath(rawPath); clean != "" {
				mergedFiles[clean] = content
			}
		}
		if syncErr := mq.deps.Worktree.SyncFilesToWorktree(worktreePath, mergedFiles); syncErr != nil {
			mq.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusFailed
				cur.Error = fmt.Sprintf("同步账本代码快照到 worktree 失败：%v", syncErr)
			})
			return
		}
	}

	if _, _, err := mq.ProcessStory(ctx, unitID, storyID); err != nil {
		slog.Warn("story-dag 自动 Merge Queue 合入未完成", "unit", unitID, "story", storyID, "title", title, "err", err)
	}
}

// extractLedgerCodeFiles 从单元投影中抽取最新一份账本代码文件快照（返回独立副本供异步合入使用）。
func extractLedgerCodeFiles(v *store.View, it *store.Item) map[string]string {
	if v == nil {
		return nil
	}
	var src map[string]string
	if it != nil && strings.TrimSpace(it.Version) != "" {
		for _, cm := range v.Commits {
			if cm.No == it.Version && cm.Tree[domain.Code] != "" {
				if ver, ok := domain.Find(v.Versions, domain.Code, cm.Tree[domain.Code]); ok && len(ver.Files) > 0 {
					src = ver.Files
					break
				}
			}
		}
	}
	if len(src) == 0 && len(v.Versions[domain.Code]) > 0 {
		src = v.Versions[domain.Code][len(v.Versions[domain.Code])-1].Files
	}
	if len(src) == 0 && len(v.Commits) > 0 {
		if cv := v.Commits[0].Tree[domain.Code]; cv != "" {
			if ver, ok := domain.Find(v.Versions, domain.Code, cv); ok && len(ver.Files) > 0 {
				src = ver.Files
			}
		}
	}
	if len(src) == 0 {
		return nil
	}
	cp := make(map[string]string, len(src))
	for k, val := range src {
		cp[k] = val
	}
	return cp
}

func isWorktreeDegradeError(reason string) bool {
	return strings.Contains(reason, "失败") || strings.Contains(reason, "错误")
}

// isClearableStaleFailedEntry 判断一条 Merge Queue failed 记录是否属于可随完成态自动收敛的过期残留；
// 明确保留 Worktree 降级未自动推 PR 的显式提醒与携带有效 PR/冲突现场的记录。
func isClearableStaleFailedEntry(e MergeQueueEntry) bool {
	return isStaleNonPRFailedEntry(e) && !strings.HasPrefix(e.Error, "Story 已完成交付，但因 Worktree 降级")
}

func hasClearableStaleFailedEntry(entries []MergeQueueEntry) bool {
	for _, e := range entries {
		if isClearableStaleFailedEntry(e) {
			return true
		}
	}
	return false
}

// onStoryMerged 在 Merge Queue 成功将上游 Story 合入 main 并回流账本后调用：
// 将该 Story 记入批次完成集合，重新按 DAG 与剩余并发槽位计算可解锁的下游 Story，
// 为其基于最新 main 准备隔离 worktree 并自动启动执行，返回本次唤醒的下游 ID 列表。
func (s *Server) onStoryMerged(ctx context.Context, unitID, storyID string, _ MergeQueueEntry) ([]string, error) {
	dag, mq := s.ensureStoryDAG()
	unlock := dag.lockUnitReconcile(unitID)
	defer unlock()

	dag.mu.Lock()
	st := dag.batches[unitID]
	if st == nil {
		dag.mu.Unlock()
		return []string{}, nil
	}
	if !slices.Contains(st.batch.CompletedIDs, storyID) {
		st.batch.CompletedIDs = append(st.batch.CompletedIDs, storyID)
	}
	st.batch.StartedIDs = removeString(st.batch.StartedIDs, storyID)
	st.batch.QueuedIDs = removeString(st.batch.QueuedIDs, storyID)
	st.batch.BlockedIDs = removeString(st.batch.BlockedIDs, storyID)

	batchID := st.batch.BatchID
	batchStoryIDs := append([]string(nil), st.batch.StoryIDs...)
	queuedSnapshot := append([]string(nil), st.batch.QueuedIDs...)
	maxParallel := st.batch.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultStoryDAGMaxParallel
	}
	role := st.role
	if !role.Valid() {
		role = RoleDA
	}
	st.batch.MergeMode = mq.GetMergeMode(unitID)
	st.batch.Status = computeBatchStatusWithQueue(st.batch, mq.ListEntries(unitID))
	st.batch.UpdatedAt = dag.now().UTC().Format(time.RFC3339)
	dag.mu.Unlock()

	if len(queuedSnapshot) == 0 {
		s.publish(unitID, "story.dag.updated", map[string]any{
			"unit": unitID, "batchId": batchID, "mergedStoryId": storyID, "unblockedIds": []string{},
		})
		return []string{}, nil
	}

	facts, err := s.Log.Load(ctx, unitID)
	if err != nil {
		return []string{}, err
	}
	v, err := store.Project(unitID, facts)
	if err != nil {
		return []string{}, err
	}

	unblocked, err := s.wakeQueuedStoriesLocked(ctx, unitID, batchID, role, maxParallel, batchStoryIDs, v, storyID)
	if err != nil {
		return []string{}, err
	}

	dag.mu.Lock()
	if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
		cur.batch.MergeMode = mq.GetMergeMode(unitID)
		cur.batch.Status = computeBatchStatusWithQueue(cur.batch, mq.ListEntries(unitID))
		cur.batch.UpdatedAt = dag.now().UTC().Format(time.RFC3339)
	}
	dag.mu.Unlock()

	s.publish(unitID, "story.dag.updated", map[string]any{
		"unit":          unitID,
		"batchId":       batchID,
		"mergedStoryId": storyID,
		"unblockedIds":  unblocked,
	})
	return unblocked, nil
}

func flattenPlanStoryIDs(plan domain.StoryDAGPlan, fallback []string) []string {
	seen := make(map[string]struct{}, len(plan.Nodes))
	out := make([]string, 0, len(plan.Nodes))
	for _, wave := range plan.Waves {
		for _, id := range wave {
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	for _, n := range plan.Nodes {
		if _, dup := seen[n.ID]; dup {
			continue
		}
		seen[n.ID] = struct{}{}
		out = append(out, n.ID)
	}
	if len(out) == 0 {
		return nonNilStrings(fallback)
	}
	return out
}

func computeBatchStatus(storyIDs, startedIDs, queuedIDs []string) string {
	return computeBatchStatusWithQueue(StoryDAGBatch{
		StoryIDs:   storyIDs,
		StartedIDs: startedIDs,
		QueuedIDs:  queuedIDs,
	}, nil)
}

func computeBatchStatusWithQueue(b StoryDAGBatch, queue []MergeQueueEntry) string {
	if len(b.StoryIDs) == 0 {
		return BatchStatusIdle
	}
	if len(b.StartedIDs) > 0 {
		// 若全部 StartedIDs 在 Merge Queue 中均已进入 conflict/failed 阻断态且无其他进行中项，批次标为 blocked。
		if len(queue) > 0 {
			statusByID := make(map[string]string, len(queue))
			for _, e := range queue {
				statusByID[e.StoryID] = e.Status
			}
			allStuck := true
			for _, sid := range b.StartedIDs {
				st := statusByID[sid]
				if st != MergeStatusConflict && st != MergeStatusFailed {
					allStuck = false
					break
				}
			}
			if allStuck {
				return BatchStatusBlocked
			}
		}
		return BatchStatusRunning
	}
	if len(b.QueuedIDs) == 0 && len(b.BlockedIDs) == 0 {
		return BatchStatusCompleted
	}
	return BatchStatusBlocked
}

func removeString(list []string, target string) []string {
	if len(list) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s == target {
			continue
		}
		out = append(out, s)
	}
	return out
}

func formatReworkingQueueHint(it *store.Item, facts []store.Fact, stage string, maxRoundsOpt ...int) string {
	maxRounds := maxAutoReworkRounds
	if len(maxRoundsOpt) > 0 && maxRoundsOpt[0] > 0 {
		maxRounds = maxRoundsOpt[0]
	}
	stage = strings.TrimSpace(stage)
	// 若 stage 已包含具体轮次（如「第 2/3 轮」或「第 1/2 轮」），提炼为紧凑可读的 Merge Queue 提示。
	for round := 1; round <= maxRounds; round++ {
		needle := fmt.Sprintf("第 %d/%d 轮", round, maxRounds)
		if strings.Contains(stage, needle) {
			return fmt.Sprintf("AI 自动修复第 %d/%d 轮中", round, maxRounds)
		}
	}
	if it != nil {
		rounds, _ := countCurrentCycleAutoReworkRounds(it.ID, facts, it.Notes)
		if rounds < 1 {
			rounds = 1
		}
		if rounds > maxRounds {
			rounds = maxRounds
		}
		return fmt.Sprintf("AI 自动修复第 %d/%d 轮中", rounds, maxRounds)
	}
	return fmt.Sprintf("AI 自动修复第 1/%d 轮中", maxRounds)
}

// 工作树由队列按单元和 Story 定位，路径不接受模型输入，也不写入冻结材料。
func (s *Server) checkStoryWorktree(unit, story string, base map[string]string) error {
	s.storyDAGMu.Lock()
	mq := s.mergeQueue
	s.storyDAGMu.Unlock()
	if mq == nil || mq.deps.Worktree == nil {
		return nil
	}
	entry, ok := mq.GetEntry(unit, story)
	if !ok || entry.WorktreePath == "" || entry.Status != MergeStatusRunning {
		return nil
	}
	files, err := mq.deps.Worktree.ReadWorktreeFiles(entry.WorktreePath)
	if err != nil {
		return err
	}
	return guardStoryOverlay(files, base)
}

func guardStoryOverlay(existing, next map[string]string) error {
	for p, b := range next {
		p = normalizeRepoFilePath(p)
		if old, ok := existing[p]; ok && old != b {
			if migrationDir.MatchString(p) {
				return fmt.Errorf("禁止覆盖历史迁移 %s", p)
			}
			if v := domain.VerifyCustomBlocksPreserved(old, b); len(v) > 0 {
				return fmt.Errorf("%s 人工块 %v", p, v)
			}
		}
	}
	return nil
}
