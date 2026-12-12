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
	MaxParallel  int      `json:"maxParallel"`
	MergeMode    string   `json:"mergeMode"`
	UpdatedAt    string   `json:"updatedAt"`
}

func cloneStoryDAGBatch(b StoryDAGBatch) StoryDAGBatch {
	cp := b
	cp.StoryIDs = nonNilStrings(b.StoryIDs)
	cp.StartedIDs = nonNilStrings(b.StartedIDs)
	cp.QueuedIDs = nonNilStrings(b.QueuedIDs)
	cp.CompletedIDs = nonNilStrings(b.CompletedIDs)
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
	mu          sync.Mutex
	batches     map[string]*unitDAGBatchState
	storyStart  func(ctx context.Context, req StoryStartRequest) error
	now         func() time.Time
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
		batches:    map[string]*unitDAGBatchState{},
		storyStart: starter,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

func (s *Server) ensureStoryDAG() (*storyDAGScheduler, *StoryMergeQueue) {
	s.storyDAGMu.Lock()
	defer s.storyDAGMu.Unlock()
	if s.storyDAG == nil {
		s.storyDAG = newStoryDAGScheduler(s.defaultStartStoryForBatch)
	}
	if s.mergeQueue == nil {
		s.mergeQueue = NewStoryMergeQueue(MergeQueueDeps{
			Worktree:         gitwt.NewManager(defaultGitWTBaseDir()),
			SCM:              defaultStorySCMClient{},
			ResolveRepo:      s.resolveUnitGitTarget,
			SyncMainToLedger: s.syncMergedMainToLedger,
			OnMerged:         s.onStoryMerged,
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
		s.mergeQueue = mq
	}
}

func storyItemIsDone(it *store.Item) bool {
	if it == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(it.Run)) {
	case "verified", "tagged", "published":
		return true
	case "", "idea":
		return strings.EqualFold(strings.TrimSpace(it.St), "done")
	default:
		return false
	}
}

func storyItemIsRunning(it *store.Item) bool {
	if it == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(it.Run)) {
	case "running", "waiting":
		return true
	default:
		return false
	}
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
	for _, entry := range mq.ListEntries(unitID) {
		if entry.Status == MergeStatusMerged {
			completed[entry.StoryID] = true
			delete(running, entry.StoryID)
		}
	}

	dag.mu.Lock()
	if st := dag.batches[unitID]; st != nil {
		for _, id := range st.batch.CompletedIDs {
			completed[id] = true
			delete(running, id)
		}
		for _, id := range st.batch.StartedIDs {
			if !completed[id] {
				running[id] = true
			}
		}
	}
	dag.mu.Unlock()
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
		done := storyItemIsDone(it) || completed[it.ID]
		isRun := !done && (storyItemIsRunning(it) || running[it.ID])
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
		// 过滤已在单元账本或合入队列中完成的前置依赖（属于已满足的外部前置，而非缺失依赖）。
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
				if completedUpper[strings.ToUpper(strings.TrimSpace(dep))] {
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

	dag, mq := s.ensureStoryDAG()
	mode := mq.GetMergeMode(unitID)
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
	})

	resp := map[string]any{
		"batchId":    batchID,
		"startedIds": startedIDs,
		"queuedIds":  queuedIDs,
		"plan":       plan,
		"mergeMode":  mode,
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
		if errors.Is(err, errNotFound) {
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
	return wtInfo, fallbackReason, nil
}

// defaultStartStoryForBatch 复用现有 POST /api/items/{id}/run?pbc={unit} 发起 Story 交付工作流，
// 保持账本准入校验、Dapr 实例防重与事件通知口径完全一致。
func (s *Server) defaultStartStoryForBatch(ctx context.Context, req StoryStartRequest) error {
	role := req.Role
	if !role.Valid() {
		role = RoleDA
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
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

// onStoryMerged 在 Merge Queue 成功将上游 Story 合入 main 并回流账本后调用：
// 将该 Story 记入批次完成集合，重新按 DAG 与剩余并发槽位计算可解锁的下游 Story，
// 为其基于最新 main 准备隔离 worktree 并自动启动执行，返回本次唤醒的下游 ID 列表。
func (s *Server) onStoryMerged(ctx context.Context, unitID, storyID string, _ MergeQueueEntry) ([]string, error) {
	dag, mq := s.ensureStoryDAG()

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
	st.batch.Status = computeBatchStatus(st.batch.StoryIDs, st.batch.StartedIDs, st.batch.QueuedIDs)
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
	completed, running := s.collectUnitStoryState(unitID, v)
	completed[storyID] = true
	delete(running, storyID)

	plan, _, err := buildUnitStoryDAGPlan(v, batchStoryIDs, true, completed, running)
	if err != nil {
		return []string{}, err
	}

	readyIDs := domain.ReadyStories(plan, completed, running, maxParallel)
	queuedSet := make(map[string]bool, len(queuedSnapshot))
	for _, qid := range queuedSnapshot {
		queuedSet[qid] = true
	}

	unblocked := make([]string, 0, len(readyIDs))
	newWorktrees := make(map[string]gitwt.WorktreeInfo)
	newFallbacks := make(map[string]string)
	for _, sid := range readyIDs {
		if !queuedSet[sid] {
			continue
		}
		title := ""
		if it := v.Items[sid]; it != nil {
			title = it.Title
		}
		wtInfo, fallbackReason, startErr := s.prepareAndStartStory(ctx, role, unitID, batchID, sid, title)
		if startErr != nil {
			slog.Warn("story-dag 唤醒下游 Story 失败", "unit", unitID, "story", sid, "err", startErr)
			continue
		}
		unblocked = append(unblocked, sid)
		if wtInfo != nil {
			newWorktrees[sid] = *wtInfo
		}
		if fallbackReason != "" {
			newFallbacks[sid] = fallbackReason
		}
	}

	dag.mu.Lock()
	if cur := dag.batches[unitID]; cur != nil && cur.batch.BatchID == batchID {
		for _, sid := range unblocked {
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
		cur.batch.MergeMode = mq.GetMergeMode(unitID)
		cur.batch.Status = computeBatchStatus(cur.batch.StoryIDs, cur.batch.StartedIDs, cur.batch.QueuedIDs)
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
	if len(storyIDs) == 0 {
		return BatchStatusIdle
	}
	if len(startedIDs) > 0 {
		return BatchStatusRunning
	}
	if len(queuedIDs) == 0 {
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
