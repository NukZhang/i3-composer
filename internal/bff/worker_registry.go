package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/store"
)

// WorkerActiveTask 描述某平台员工当前正在执行的单个并发任务。
type WorkerActiveTask struct {
	TaskID    string `json:"taskId"`
	AgentID   string `json:"agentId"`
	Unit      string `json:"unit,omitempty"`
	StoryID   string `json:"storyId,omitempty"`
	Stage     string `json:"stage,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Model     string `json:"model,omitempty"`
	StartedAt string `json:"startedAt"`
}

// WorkerStats 汇总某平台员工的累计运行统计（聚合 agents 账本持久化记录、历史单元回溯与进程内实时状态）。
type WorkerStats struct {
	TotalRuns   int    `json:"totalRuns"`
	SuccessRuns int    `json:"successRuns"`
	FailedRuns  int    `json:"failedRuns"`
	TotalTokens int    `json:"totalTokens"`
	LastRunAt   string `json:"lastRunAt,omitempty"`
}

// WorkerRuntime 是某平台员工按最新账本配置解析出的运行时上下文。
// Enabled 为 false 时不直接报错，由调用方按业务语义决定降级或拦截。
type WorkerRuntime struct {
	Config            domain.WorkerConfig  `json:"config"`
	DefaultModel      string               `json:"defaultModel,omitempty"`
	EffectiveModel    string               `json:"effectiveModel,omitempty"`
	Model             *agentexec.ChatModel `json:"-"`
	SystemPromptExtra string               `json:"systemPromptExtra,omitempty"`
	Enabled           bool                 `json:"enabled"`
}

// WorkerCurrentTask 是「这一位现在在哪个单元·工作项·阶段」的成文结论（Gitee #IL2RJ3）。
//
// 为什么放在 activity 里而不是让页面自己拼：页面拿到的 activity 只有「正在执行的并发任务」，
// 空闲时这一位在账本里最后做过什么并不在里面；而 history 是按卡片展开才读的。当前任务要
// 一进页面就看得见，就只能由已经读过一次账本的 handler 一并算出，避免 N 次全量扫描。
//
// Running=false 表示「最近一次」（已结束），页面要照实标注；一个字段都没有时 Unknown=true，
// 页面显示「判不了」——不拿空字符串冒充「没有任务」。
type WorkerCurrentTask struct {
	Running    bool   `json:"running"`
	TaskID     string `json:"taskId,omitempty"`
	Unit       string `json:"unit,omitempty"`
	UnitName   string `json:"unitName,omitempty"`
	StoryID    string `json:"storyId,omitempty"`
	Stage      string `json:"stage,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Model      string `json:"model,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	Source     string `json:"source,omitempty"`
	// Unknown 为真时 Reason 说明为什么判不了（账本里没有记录、单元名读不到等）。
	Unknown bool   `json:"unknown,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// currentTaskOfWorker 在「进程内正在执行的任务」与「账本里最近一条执行记录」之间选一个入口：
// 有在途任务时它是当前任务；没有时退回最近一条记录并标成「最近一次」。
// 两条路都空时如实给判不了，不拿空值顶替。
func currentTaskOfWorker(tasks []WorkerActiveTask, records []domain.WorkerRunRecord, unitNames map[string]string) WorkerCurrentTask {
	if len(tasks) > 0 {
		// 追踪器按开始顺序追加，最后一条就是最晚开始的那个。不能按 StartedAt 字符串比：
		// RFC3339 只到秒，同一秒内起的两个任务会相等，取第一条就会把先起的报成当前任务。
		latest := tasks[len(tasks)-1]
		task := WorkerCurrentTask{
			Running: true, TaskID: latest.TaskID, Unit: latest.Unit,
			StoryID: latest.StoryID, Stage: latest.Stage,
			Detail: latest.Detail, Model: latest.Model, StartedAt: latest.StartedAt,
			Source: domain.WorkerRunSourceLedger,
		}
		task.UnitName = unitNames[latest.Unit]
		if task.UnitName == "" && latest.Unit != "" {
			// 单元名读不到不影响「在哪个单元」，但页面要知道名字这一格判不了，不显示成空。
			task.Reason = "单元名称读不到"
		}
		return task
	}
	if len(records) > 0 {
		rec := records[0]
		for _, r := range records[1:] {
			if r.FinishedAt > rec.FinishedAt {
				rec = r
			}
		}
		task := WorkerCurrentTask{
			Unit: rec.Unit, UnitName: rec.UnitName, StoryID: rec.StoryID, Stage: rec.Stage,
			Detail: rec.Detail, Model: rec.Model, StartedAt: rec.StartedAt,
			FinishedAt: rec.FinishedAt, Source: rec.Source,
		}
		if task.UnitName == "" && rec.Unit != "" {
			task.UnitName = unitNames[rec.Unit]
		}
		if task.UnitName == "" && rec.Unit != "" {
			task.Reason = "单元名称读不到"
		}
		return task
	}
	return WorkerCurrentTask{Unknown: true, Reason: "账本里还没有这一位的执行记录"}
}

// WorkerActivityItem 是 GET /api/workers/activity 单名平台员工的实时运行态视图。
type WorkerActivityItem struct {
	AgentID        string              `json:"agentId"`
	Name           string              `json:"name,omitempty"`
	Spe            string              `json:"spe,omitempty"`
	Role           string              `json:"role,omitempty"`
	Prompt         string              `json:"prompt,omitempty"`
	EffectiveModel string              `json:"effectiveModel,omitempty"`
	CanRun         bool                `json:"canRun"`
	Running        bool                `json:"running"`
	ActiveCount    int                 `json:"activeCount"`
	ActiveTasks    []WorkerActiveTask  `json:"activeTasks"`
	Stats          WorkerStats         `json:"stats"`
	Config         domain.WorkerConfig `json:"config"`
	// CurrentTask 是「现在在哪个单元·工作项·阶段」（Gitee #IL2RJ3）：进程内有在途任务就报在途，
	// 否则报账本里最近一次；两者都没有时 unknown=true，页面显示「判不了」。
	CurrentTask WorkerCurrentTask `json:"currentTask"`
}

// defaultPlatformWorkerMeta 缓存内置 7 名平台员工的缺省展示元数据与基础职责提示词，
// 用于无演示种子数据（SEED_DEMO=0）的洁净环境回退，不改动 GET /api/agents 账本语义。
type defaultPlatformWorkerMeta struct {
	Name   string
	Spe    string
	Role   string
	Prompt string
}

var (
	defaultPlatformWorkersOnce sync.Once
	defaultPlatformWorkersMap  map[string]defaultPlatformWorkerMeta
)

func loadDefaultPlatformWorkers() map[string]defaultPlatformWorkerMeta {
	defaultPlatformWorkersOnce.Do(func() {
		m := make(map[string]defaultPlatformWorkerMeta, len(domain.PlatformWorkerIDs))
		if agents, err := seed.Agents(); err == nil {
			for _, a := range agents {
				if !a.Product && domain.IsPlatformWorker(a.ID) {
					m[a.ID] = defaultPlatformWorkerMeta{
						Name:   strings.TrimSpace(a.Name),
						Spe:    strings.TrimSpace(a.Spe),
						Role:   strings.TrimSpace(a.Role),
						Prompt: strings.TrimSpace(a.Prompt),
					}
				}
			}
		}
		// 兜底保障：若种子定义缺失任意内置员工的元数据，按内置岗位表与内嵌系统提示词补齐。
		fallbackMeta := map[string]struct{ name, spe, role string }{
			"x-ba":        {"X-业务分析工程师", "BRD 续写 / backlog 拆解建议", "业务_worker"},
			"x-ui":        {"X-原型工程师", "原型生成 / 按批注重生成", "原型_worker"},
			"x-architect": {"X-系统架构师", "PBC / DDD 架构设计 · AD 契约推导", "架构_worker"},
			"x-fe":        {"X-全栈工程师", "代码生成 / 修 bug / 单元测试", "开发_worker"},
			"x-reviewer":  {"X-代码评审官", "独立审码、架构合规与数据持久化红线把关", "评审_worker"},
			"x-qa":        {"X-测试工程师", "BDD 验收 / 测试报告 / 还原对比", "测试_worker"},
			"x-ops":       {"X-运维工程师", "镜像构建 / 部署 / 健康检查", "交付_worker"},
		}
		for _, id := range domain.PlatformWorkerIDs {
			cur := m[id]
			fb := fallbackMeta[id]
			if cur.Name == "" {
				cur.Name = fb.name
			}
			if cur.Spe == "" {
				cur.Spe = fb.spe
			}
			if cur.Role == "" {
				cur.Role = fb.role
			}
			if cur.Prompt == "" {
				if job, ok := workerJobs[id]; ok {
					cur.Prompt = strings.TrimSpace(job.Instruction)
				}
			}
			m[id] = cur
		}
		defaultPlatformWorkersMap = m
	})
	return defaultPlatformWorkersMap
}

func defaultPlatformWorkerOf(id string) defaultPlatformWorkerMeta {
	return loadDefaultPlatformWorkers()[id]
}

type slotWaiter struct {
	ch    chan struct{}
	limit int
}

// workerSlotPool 是按员工隔离的动态上限并发信号量：
// 运行期调高上限时立即唤醒等待协程；调低上限时不打断已在跑任务，仅约束后续获取。
type workerSlotPool struct {
	mu              sync.Mutex
	inUse           int
	configuredLimit int
	waiters         []*slotWaiter
}

func (p *workerSlotPool) removeWaiterLocked(target *slotWaiter) bool {
	for i, w := range p.waiters {
		if w == target {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			return true
		}
	}
	return false
}

func (p *workerSlotPool) wakeOneLocked() {
	for i, w := range p.waiters {
		if p.inUse < w.limit {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			select {
			case w.ch <- struct{}{}:
			default:
			}
			return
		}
	}
}

func (p *workerSlotPool) updateLimit(limit int) {
	if limit <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.configuredLimit = limit
	for _, w := range p.waiters {
		w.limit = limit
	}
	// 上限调大时按可用余量唤醒队头等待者，让新配额立即生效。
	canWake := limit - p.inUse
	for canWake > 0 && len(p.waiters) > 0 {
		w := p.waiters[0]
		p.waiters = p.waiters[1:]
		select {
		case w.ch <- struct{}{}:
		default:
		}
		canWake--
	}
}

func (p *workerSlotPool) acquire(ctx context.Context, limit int) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	effectiveLimit := limit
	if effectiveLimit <= 0 {
		effectiveLimit = p.configuredLimit
	}
	if effectiveLimit <= 0 {
		effectiveLimit = domain.DefaultWorkerMaxConcurrency
	}
	makeRelease := func() func() {
		var once sync.Once
		return func() {
			once.Do(func() {
				p.mu.Lock()
				if p.inUse > 0 {
					p.inUse--
				}
				p.wakeOneLocked()
				p.mu.Unlock()
			})
		}
	}
	if p.inUse < effectiveLimit {
		p.inUse++
		p.mu.Unlock()
		return makeRelease(), nil
	}
	w := &slotWaiter{ch: make(chan struct{}, 1), limit: effectiveLimit}
	p.waiters = append(p.waiters, w)
	p.mu.Unlock()

	for {
		select {
		case <-ctx.Done():
			p.mu.Lock()
			removed := p.removeWaiterLocked(w)
			if !removed {
				// 已被 release/updateLimit 弹出但本协程选择退出，顺延唤醒下一位避免信号丢失。
				p.wakeOneLocked()
			}
			p.mu.Unlock()
			return nil, ctx.Err()
		case <-w.ch:
			p.mu.Lock()
			if err := ctx.Err(); err != nil {
				p.wakeOneLocked()
				p.mu.Unlock()
				return nil, err
			}
			if p.inUse < w.limit {
				p.inUse++
				p.mu.Unlock()
				return makeRelease(), nil
			}
			// 唤醒期间上限被调低或槽位被并发抢占，放回队头继续等待。
			p.waiters = append([]*slotWaiter{w}, p.waiters...)
			p.mu.Unlock()
		}
	}
}

// WorkerActivityTracker 负责平台员工实时活跃任务登记、统计累计、近期完成记录缓存、SSE 广播与并发信号量控制。
type WorkerActivityTracker struct {
	mu       sync.Mutex
	seq      atomic.Uint64
	active   map[string][]WorkerActiveTask
	stats    map[string]WorkerStats
	recent   map[string][]domain.WorkerRunRecord
	pools    map[string]*workerSlotPool
	onEvent  func(eventType string, payload map[string]any)
	onFinish func(rec domain.WorkerRunRecord)
}

// NewWorkerActivityTracker 创建平台员工运行态追踪器。
func NewWorkerActivityTracker(onEvent func(eventType string, payload map[string]any)) *WorkerActivityTracker {
	return &WorkerActivityTracker{
		active:  map[string][]WorkerActiveTask{},
		stats:   map[string]WorkerStats{},
		recent:  map[string][]domain.WorkerRunRecord{},
		pools:   map[string]*workerSlotPool{},
		onEvent: onEvent,
	}
}

func (t *WorkerActivityTracker) poolFor(agentID string) *workerSlotPool {
	t.mu.Lock()
	defer t.mu.Unlock()
	pool, ok := t.pools[agentID]
	if !ok {
		pool = &workerSlotPool{}
		t.pools[agentID] = pool
	}
	return pool
}

// UpdateConcurrencyLimit 通知指定员工的动态并发上限发生变更。
func (t *WorkerActivityTracker) UpdateConcurrencyLimit(agentID string, limit int) {
	t.poolFor(agentID).updateLimit(limit)
}

// AcquireSlot 为指定平台员工申请一个受并发上限约束的执行槽位。
func (t *WorkerActivityTracker) AcquireSlot(ctx context.Context, agentID string, limit int) (func(), error) {
	return t.poolFor(agentID).acquire(ctx, limit)
}

// BeginTask 登记一项正在执行的任务并广播 worker.activity；
// 返回的 finish 具备幂等保护，多次调用仅记账、广播与触发持久化回调一次。
func (t *WorkerActivityTracker) BeginTask(agentID, unit, storyID, stage, detail, model string) func(success bool, tokens int) {
	startedTime := time.Now().UTC()
	startedAt := startedTime.Format(time.RFC3339)
	taskID := fmt.Sprintf("wt-%d-%d", startedTime.UnixMilli(), t.seq.Add(1))
	task := WorkerActiveTask{
		TaskID:    taskID,
		AgentID:   agentID,
		Unit:      strings.TrimSpace(unit),
		StoryID:   strings.TrimSpace(storyID),
		Stage:     strings.TrimSpace(stage),
		Detail:    strings.TrimSpace(detail),
		Model:     strings.TrimSpace(model),
		StartedAt: startedAt,
	}

	t.mu.Lock()
	t.active[agentID] = append(t.active[agentID], task)
	activeCount := len(t.active[agentID])
	cb := t.onEvent
	t.mu.Unlock()

	if cb != nil {
		cb("worker.activity", map[string]any{
			"event":       "started",
			"agentId":     agentID,
			"taskId":      taskID,
			"activeCount": activeCount,
			"task":        task,
		})
	}

	var once sync.Once
	return func(success bool, tokens int) {
		once.Do(func() {
			finishedTime := time.Now().UTC()
			finishedAt := finishedTime.Format(time.RFC3339)
			durationMs := finishedTime.Sub(startedTime).Milliseconds()
			if durationMs < 0 {
				durationMs = 0
			}
			cleanTokens := tokens
			if cleanTokens < 0 {
				cleanTokens = 0
			}
			rec := domain.WorkerRunRecord{
				RunID:      taskID,
				AgentID:    agentID,
				Unit:       task.Unit,
				StoryID:    task.StoryID,
				Stage:      task.Stage,
				Detail:     task.Detail,
				Model:      task.Model,
				Success:    success,
				Tokens:     cleanTokens,
				DurationMs: durationMs,
				StartedAt:  startedAt,
				FinishedAt: finishedAt,
				Source:     domain.WorkerRunSourceLedger,
			}

			t.mu.Lock()
			list := t.active[agentID]
			for i := range list {
				if list[i].TaskID == taskID {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
			if len(list) == 0 {
				delete(t.active, agentID)
			} else {
				t.active[agentID] = list
			}
			activeCount := len(list)

			st := t.stats[agentID]
			st.TotalRuns++
			if success {
				st.SuccessRuns++
			} else {
				st.FailedRuns++
			}
			if cleanTokens > 0 {
				st.TotalTokens += cleanTokens
			}
			st.LastRunAt = finishedAt
			t.stats[agentID] = st

			recent := append([]domain.WorkerRunRecord{rec}, t.recent[agentID]...)
			if len(recent) > store.WorkerRunHistoryLimit {
				recent = recent[:store.WorkerRunHistoryLimit]
			}
			t.recent[agentID] = recent

			cb := t.onEvent
			onFinish := t.onFinish
			t.mu.Unlock()

			if cb != nil {
				cb("worker.activity", map[string]any{
					"event":       "finished",
					"agentId":     agentID,
					"taskId":      taskID,
					"success":     success,
					"tokens":      cleanTokens,
					"activeCount": activeCount,
					"stats":       st,
				})
			}
			// 持久化回调严格放在锁外执行，避免落账 I/O 阻塞追踪器或与外层锁形成死锁。
			if onFinish != nil {
				onFinish(rec)
			}
		})
	}
}

// Snapshot 返回指定平台员工当前的活跃任务列表拷贝与进程内累计统计。
func (t *WorkerActivityTracker) Snapshot(agentID string) ([]WorkerActiveTask, WorkerStats) {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := t.active[agentID]
	tasks := make([]WorkerActiveTask, len(list))
	copy(tasks, list)
	return tasks, t.stats[agentID]
}

// RecentRuns 返回指定平台员工在本进程内近期已完成的工作记录拷贝（按完成时间倒序），
// 用于覆盖异步落盘前的短时间窗口，避免任务刚完成时列表或统计出现闪烁。
func (t *WorkerActivityTracker) RecentRuns(agentID string) []domain.WorkerRunRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := t.recent[agentID]
	if len(list) == 0 {
		return nil
	}
	out := make([]domain.WorkerRunRecord, len(list))
	copy(out, list)
	return out
}

// ---------- Server 懒初始化与运行时入口 ----------

func (s *Server) workerTrackerInit() *WorkerActivityTracker {
	s.workerTrackerMu.Lock()
	defer s.workerTrackerMu.Unlock()
	if s.workerTracker == nil {
		tr := NewWorkerActivityTracker(func(eventType string, payload map[string]any) {
			s.publish("", eventType, payload)
		})
		tr.onFinish = s.persistWorkerRunAsync
		s.workerTracker = tr
	}
	return s.workerTracker
}

// persistWorkerRunAsync 将完成的平台员工执行记录以独立短超时协程幂等写入 agents 账本。
// 写入失败仅记录警告，绝不阻断或拖慢业务主流程，也不会与追踪器锁产生死锁。
func (s *Server) persistWorkerRunAsync(rec domain.WorkerRunRecord) {
	if s == nil || s.Log == nil || !domain.IsPlatformWorker(rec.AgentID) {
		return
	}
	s.invalidateWorkerHistoryCache()
	s.workerPersistWG.Add(1)
	go func() {
		defer s.workerPersistWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		opID := "worker-run/" + rec.RunID
		if _, err := s.Log.AppendOp(ctx, agentsLog, opID, store.FactWorkerRunRecorded, rec.AgentID, rec); err != nil {
			slog.Warn("持久化平台员工执行记录失败", "agentId", rec.AgentID, "runId", rec.RunID, "err", err)
			return
		}
		s.invalidateWorkerHistoryCache()
	}()
}

// waitWorkerHistoryPersisted 等待当前进程内所有异步落账协程结束（供单元测试模拟重启前同步落盘）。
func (s *Server) waitWorkerHistoryPersisted() {
	if s == nil {
		return
	}
	s.workerPersistWG.Wait()
}

// BeginWorkerTask 在 Server 级追踪器中登记平台员工活跃任务，并广播 worker.activity SSE。
func (s *Server) BeginWorkerTask(agentID, unit, storyID, stage, detail, model string) func(success bool, tokens int) {
	return s.workerTrackerInit().BeginTask(agentID, unit, storyID, stage, detail, model)
}

// AcquireWorkerSlot 按平台员工的 MaxConcurrency 申请并发槽位，尊重 ctx 取消与运行期上限调整。
func (s *Server) AcquireWorkerSlot(ctx context.Context, agentID string, limit int) (func(), error) {
	return s.workerTrackerInit().AcquireSlot(ctx, agentID, limit)
}

func (s *Server) defaultWorkerModelName() string {
	if s.WorkerModel == nil {
		return ""
	}
	return s.WorkerModel.Name()
}

// ResolveWorkerRuntime 从事件账本读取平台员工最新配置（缺省回落默认值），
// 返回生效模型实例（使用 WithModel 轻量浅拷贝，不污染全局 WorkerModel）与启停状态。
func (s *Server) ResolveWorkerRuntime(ctx context.Context, agentID string) (WorkerRuntime, error) {
	agentID = strings.TrimSpace(agentID)
	if !domain.IsPlatformWorker(agentID) {
		return WorkerRuntime{}, fmt.Errorf("%w：平台员工 %s", errNotFound, agentID)
	}
	cfg := domain.DefaultWorkerConfig(agentID)
	if s.Log != nil {
		av, err := s.loadAgents(ctx)
		if err != nil {
			return WorkerRuntime{}, err
		}
		cfg = av.WorkerConfigOf(agentID)
	}
	defaultModel := s.defaultWorkerModelName()
	effectiveModel := defaultModel
	model := s.WorkerModel
	if cfg.ModelOverride != "" {
		effectiveModel = cfg.ModelOverride
		if model != nil {
			model = model.WithModel(cfg.ModelOverride)
		}
	}
	return WorkerRuntime{
		Config:            cfg,
		DefaultModel:      defaultModel,
		EffectiveModel:    effectiveModel,
		Model:             model,
		SystemPromptExtra: cfg.SystemPromptExtra,
		Enabled:           cfg.Enabled,
	}, nil
}

// ---------- REST API：配置与实时运行态 ----------

func (s *Server) registerWorkerConfigRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/workers/config", s.wrap(s.getWorkersConfig))
	m.HandleFunc("PATCH /api/workers/{id}/config", s.wrap(s.patchWorkerConfig))
	m.HandleFunc("GET /api/workers/activity", s.wrap(s.getWorkersActivity))
	m.HandleFunc("GET /api/workers/{id}/history", s.wrap(s.getWorkerHistory))
}

func (s *Server) getWorkersConfig(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	workers := make(map[string]domain.WorkerConfig, len(domain.PlatformWorkerIDs))
	for _, id := range domain.PlatformWorkerIDs {
		workers[id] = av.WorkerConfigOf(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"defaultModel": s.defaultWorkerModelName(),
		"workers":      workers,
	})
	return nil
}

func (s *Server) patchWorkerConfig(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActConfig); err != nil {
		return err
	}
	id := strings.TrimSpace(c.ItemID)
	if !domain.IsPlatformWorker(id) {
		return fmt.Errorf("%w：平台员工 %s", errNotFound, id)
	}
	var in struct {
		ModelOverride     *string `json:"modelOverride"`
		SystemPromptExtra *string `json:"systemPromptExtra"`
		MaxConcurrency    *int    `json:"maxConcurrency"`
		Enabled           *bool   `json:"enabled"`
		MaxReworkRounds   *int    `json:"maxReworkRounds"`
		ReviewStrictness  *string `json:"reviewStrictness"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：无法解析平台员工配置：%v", errBadRequest, err)
	}
	if in.MaxReworkRounds != nil && (*in.MaxReworkRounds < domain.MinWorkerMaxReworkRounds || *in.MaxReworkRounds > domain.MaxWorkerMaxReworkRounds) {
		return fmt.Errorf("%w：自动修复轮次上限必须在 %d 到 %d 之间", errBadRequest, domain.MinWorkerMaxReworkRounds, domain.MaxWorkerMaxReworkRounds)
	}

	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	cur := av.WorkerConfigOf(id)
	if in.ModelOverride != nil {
		cur.ModelOverride = *in.ModelOverride
	}
	if in.SystemPromptExtra != nil {
		cur.SystemPromptExtra = *in.SystemPromptExtra
	}
	if in.MaxConcurrency != nil {
		cur.MaxConcurrency = *in.MaxConcurrency
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.MaxReworkRounds != nil {
		cur.MaxReworkRounds = *in.MaxReworkRounds
	}
	if in.ReviewStrictness != nil {
		cur.ReviewStrictness = *in.ReviewStrictness
	}
	cur.AgentID = id
	cur.UpdatedBy = c.Role.String()
	cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	norm, err := domain.ValidateAndNormalizeWorkerConfig(cur)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if _, err := s.Log.Append(r.Context(), agentsLog, store.FactWorkerConfigUpdated, c.Role.String(), norm); err != nil {
		return err
	}
	s.workerTrackerInit().UpdateConcurrencyLimit(id, norm.MaxConcurrency)

	effectiveModel := s.defaultWorkerModelName()
	if norm.ModelOverride != "" {
		effectiveModel = norm.ModelOverride
	}
	s.publish(agentsLog, "worker.config.updated", map[string]any{
		"agentId":        id,
		"worker":         norm,
		"effectiveModel": effectiveModel,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"worker":         norm,
		"effectiveModel": effectiveModel,
	})
	return nil
}

// collectWorkersActivity 汇总全部平台员工的实时活跃态、账本执行记录与统计。
// GET /api/workers/activity 与团队工作空间首页（GET /api/workspaces/{id}/home）共用同一份口径。
func (s *Server) collectWorkersActivity(ctx context.Context, c reqCtx) ([]WorkerActivityItem, string, error) {
	av, err := s.loadAgents(ctx)
	if err != nil {
		return nil, "", err
	}
	defaultModel := s.defaultWorkerModelName()
	tracker := s.workerTrackerInit()
	backfill, unitNames := s.loadWorkerBackfill(ctx, true)

	s.mu.Lock()
	legacyActive := make(map[string]bool, len(s.activeWorkers))
	for k, v := range s.activeWorkers {
		legacyActive[k] = v
	}
	s.mu.Unlock()

	items := make([]WorkerActivityItem, 0, len(domain.PlatformWorkerIDs))
	for _, id := range domain.PlatformWorkerIDs {
		cfg := av.WorkerConfigOf(id)
		tasks, _ := tracker.Snapshot(id)
		recent := tracker.RecentRuns(id)
		records, stats := mergeWorkerAgentHistory(id, av, recent, backfill[id], unitNames)
		effectiveModel := defaultModel
		if cfg.ModelOverride != "" {
			effectiveModel = cfg.ModelOverride
		}
		def := defaultPlatformWorkerOf(id)
		canRun := false
		if job, ok := workerJobs[id]; ok {
			canRun = c.can(job.Act)
		}
		item := WorkerActivityItem{
			AgentID:        id,
			Name:           def.Name,
			Spe:            def.Spe,
			Role:           def.Role,
			Prompt:         def.Prompt,
			EffectiveModel: effectiveModel,
			CanRun:         canRun,
			Running:        len(tasks) > 0 || legacyActive[id],
			ActiveCount:    len(tasks),
			ActiveTasks:    tasks,
			Stats:          stats,
			Config:         cfg,
			CurrentTask:    currentTaskOfWorker(tasks, records, unitNames),
		}
		if a := av.Agents[id]; a != nil {
			if strings.TrimSpace(a.Name) != "" {
				item.Name = a.Name
			}
			if strings.TrimSpace(a.Spe) != "" {
				item.Spe = a.Spe
			}
			if strings.TrimSpace(a.Role) != "" {
				item.Role = a.Role
			}
			if strings.TrimSpace(a.Prompt) != "" {
				item.Prompt = a.Prompt
			}
		}
		items = append(items, item)
	}
	return items, defaultModel, nil
}

func (s *Server) getWorkersActivity(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	items, defaultModel, err := s.collectWorkersActivity(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"defaultModel": defaultModel,
		"items":        items,
	})
	return nil
}

func truncateWorkerDetail(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	rs := []rune(s)
	if len(rs) > 120 {
		return string(rs[:120]) + "…"
	}
	return s
}
