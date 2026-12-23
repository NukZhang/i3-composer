package bff

import (
	"cmp"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 ISS-07 的只读「在跑」投影（GET /api/live）。
//
// 它回答一件事：现在哪些作业在跑、跑到哪一步、是谁在干、已经跑了多久、在等谁。
// 数据全部来自账本投影，不查询 Dapr 的实时状态，也不追加任何事实。
//
// 为什么不复用运行详情的读接口：那边为了不把已终态的执行显示成在跑，会在
// Dapr 终态时补落一条失败事实（reconcileBacklogRun / reconcileBacklogGeneration）。
// 这条接口是只读的，顺手写账本就不再是只读投影（宪法 I）。所以这里只用账本
// 已经记下的东西；账本还没记的部分如实留空，下一页刷新再读。
//
// 执行者（executor）来自 run.stage 事实的 executor 字段（见 store.BacklogRunStageRecord）。
// 旧账本没有这一项，投影为空；这里标 executorKnown=false，页面显示「判不了」，
// 不拿发起角色 actor 冒充执行者（宪法 II）。

const (
	liveKindBacklogRun        = "backlog_run"
	liveKindBacklogGeneration = "backlog_generation"
)

// liveWaiting 是「在等谁」。Human 为真表示等的是人，页面要单独标色（界面微调清单 A-1）。
type liveWaiting struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	Human bool   `json:"human,omitempty"`
}

// liveJob 是一条在跑作业。字段只给页面判断与跳转所需，不打包整份投影：
// 运行详情有它自己的接口，这里重复一份就成了两份真相。
type liveJob struct {
	Kind             string       `json:"kind"`
	ProjectID        string       `json:"projectId"`
	ProjectName      string       `json:"projectName,omitempty"`
	UnitID           string       `json:"unitId"`
	UnitName         string       `json:"unitName,omitempty"`
	ID               string       `json:"id"`
	Status           string       `json:"status"`
	Stage            string       `json:"stage,omitempty"`
	StageLabel       string       `json:"stageLabel,omitempty"`
	Executor         string       `json:"executor,omitempty"`
	ExecutorKnown    bool         `json:"executorKnown"`
	StartedAt        string       `json:"startedAt,omitempty"`
	ElapsedMS        *int64       `json:"elapsedMs,omitempty"`
	Waiting          *liveWaiting `json:"waiting,omitempty"`
	Href             string       `json:"href,omitempty"`
	ConversationHref string       `json:"conversationHref,omitempty"`
}

type liveView struct {
	// At 是这次读取的时刻，只用于算「已耗时」；它不是事实，不进账本。
	At   string    `json:"at"`
	Jobs []liveJob `json:"jobs"`
}

// liveStageLabels 与 backlogFailureStage 用同一套说法，另外补上它还缺的两个节点，
// 免得同一阶段在运行详情与在跑面板叫两个名字。
var liveStageLabels = map[string]string{
	"request":  "发起执行",
	"generate": "生成代码工作区",
	"check":    "源码检查",
	"tests":    "自动测试",
	"commit":   "提交制品",
	"recover":  "核对已有实例",
	"build":    "构建服务",
	"runtime":  "启动与健康检查",
}

// liveGenerationStageLabels 是 Backlog 生成的两个阶段，与交付指标同一套说法。
var liveGenerationStageLabels = map[string]string{
	store.BacklogStagePlan:   "生成 Story 与 Task",
	store.BacklogStageChecks: "生成验收用例",
}

// live 是只读在跑投影。鉴权沿用仓库既有读取口径：角色来自服务端会话，
// 并且会话必须是服务端真签出来的；没有会话或签名不符一律 403，账本不留事实。
func (s *Server) live(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActView); err != nil {
		return err
	}
	ctx := r.Context()
	now := time.Now().UTC()
	projectRows, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	projects := make(map[string]store.ProjectRow, len(projectRows.Projects))
	for _, row := range projectRows.Projects {
		projects[row.ID] = row
	}
	registry, ledger, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return err
	}
	view := liveView{At: now.Format(time.RFC3339), Jobs: []liveJob{}}
	// 单元 id 在根账本上可以重名（每轮验收都叫同一个名字，各在一本隔离账上）。
	// 只认每个 id 最后一次登记，否则同一份在跑作业会在面板上出现两行。
	latest := make(map[string]store.Unit, len(units.Units))
	for _, unit := range units.Units {
		if unit.ID == "" {
			continue
		}
		if last, exists := latest[unit.ID]; !exists || unit.RegistrySeq >= last.RegistrySeq {
			latest[unit.ID] = unit
		}
	}
	for _, unit := range units.Units {
		last := latest[unit.ID]
		if unit.Kind != domain.KindPBC.String() || unit.ID == "" || last.RegistrySeq != unit.RegistrySeq || last.Proj != unit.Proj {
			continue
		}
		// 已归档的项目不显示在跑作业：归档之后侧栏与列表都不再展示它（#231），
		// 在跑面板跟同一条口径。项目行缺席时不隐藏——老账本与隔离实例的注册表
		// 里可能只有单元、没有项目行，缺一行项目不能就把正在跑的作业藏起来。
		if project, known := projects[unit.Proj]; known && project.Archived {
			continue
		}
		if checkProjectAccess(projectRows, unit.Proj, c, false) != nil {
			continue
		}
		facts := registry
		if unit.ID != unitsLog {
			facts, err = s.Log.Load(ctx, unit.ID)
			if err != nil {
				return err
			}
		}
		// 先按事实类型筛一遍：绝大多数单元账本里没有任何 Backlog 作业，
		// 没必要为它们各重投影一遍运行与生成记录。
		if !hasLiveCandidates(facts) {
			continue
		}
		scope := backlogScope{registryFacts: registry, unitFacts: facts, registryLedger: ledger}
		if err := scope.useRegistration(unit); err != nil {
			return err
		}
		project := projects[unit.Proj]
		if err := appendLiveJobs(&view, project, unit, scope, now); err != nil {
			return err
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if scope := r.URL.Query()["project"]; len(scope) == 1 {
		project, known := projects[scope[0]]
		if known && !project.Archived {
			jobs, err := s.liveDispatchJobs(w, r, c, project, latest)
			if err != nil {
				// 私有账本读失败时，公共 Backlog 核验仍可用。错误只留在服务端。
				slog.Warn("在跑作业的协调会话暂不可核对", "err", err)
			} else {
				view.Jobs = append(view.Jobs, jobs...)
			}
		}
	}
	sortLiveJobs(view.Jobs)
	writeJSON(w, http.StatusOK, view)
	return nil
}

func hasLiveCandidates(facts []store.Fact) bool {
	for _, fact := range facts {
		// 包含 run.requested：排队与澄清阶段的执行还没有 started 事实，
		// 但它们正是「在跑面板」要提醒人接手的那一类。
		if fact.Type == store.FactBacklogRunRequested || fact.Type == store.FactBacklogRunStarted ||
			fact.Type == store.FactBacklogRunStage || fact.Type == store.FactBacklogGenerationRequested {
			return true
		}
	}
	return false
}

func appendLiveJobs(view *liveView, project store.ProjectRow, unit store.Unit, scope backlogScope, now time.Time) error {
	runs, err := scope.runs()
	if err != nil {
		return err
	}
	for i := range runs {
		run := &runs[i]
		// 单元重新登记过时，旧登记的执行属于历史，不再算「在跑」。
		if run.RegistrySeq < unit.ScopeStartSeq {
			continue
		}
		if job, ok := liveJobForRun(project, unit, run, now); ok {
			view.Jobs = append(view.Jobs, job)
		}
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	for i := range jobs {
		job := &jobs[i]
		if job.RegistrySeq < unit.ScopeStartSeq || job.Status != store.BacklogGenerationQueued {
			continue
		}
		view.Jobs = append(view.Jobs, liveJobForGeneration(project, unit, job, now))
	}
	return nil
}

// liveJobForRun 只把还在推进或等人接手的执行算作活跃作业。
//
// 终态（failed / 已验收完的 passed）是历史，运行详情里有记录；把它们塞进「在跑」
// 会让人反复看到已经结束的作业，也就看不出谁在干。
func liveJobForRun(project store.ProjectRow, unit store.Unit, run *store.BacklogRun, now time.Time) (liveJob, bool) {
	inFlight := run.Status == "clarification" || run.Status == "queued" || run.Status == "running"
	awaitingManual := run.Status == "passed" && summarizeBacklogManual(run).Pending > 0
	if !inFlight && !awaitingManual {
		return liveJob{}, false
	}
	job := liveJob{
		Kind: liveKindBacklogRun, ProjectID: run.ProjectID, ProjectName: project.Name,
		UnitID: unit.ID, UnitName: unit.Name, ID: run.ID, Status: run.Status,
		Href: backlogRunVerificationURL(run),
	}
	job.Stage, job.Executor = liveRunProgress(run)
	if job.Stage != "" {
		job.StageLabel = liveStageLabels[job.Stage]
	}
	job.ExecutorKnown = job.Executor != ""
	// 排队的执行还没有 StartedAt：用发起时间当计时起点，已耗时就是「已经等/跑了多久」。
	job.StartedAt = cmp.Or(run.StartedAt, run.At)
	job.ElapsedMS = liveElapsed(job.StartedAt, run.FinishedAt, now)

	switch {
	case run.Status == "clarification":
		job.Waiting = &liveWaiting{Code: "contract", Label: "等待补交执行契约"}
	case run.Status == "queued":
		job.Waiting = &liveWaiting{Code: "dispatch", Label: "等待启动执行"}
	case awaitingManual:
		job.Waiting = &liveWaiting{Code: "manual", Label: "等待人工验收", Human: true}
	}
	return job, true
}

// liveRunProgress 给出「当前阶段」与「谁在干」。
//
// 只有真在跑的节点才当作当前阶段：节点之间、尚未启动、已等人验收时阶段留空，
// 不能拿上一个节点的名字冒充现在。执行者在没有正在跑的节点时取最近一个留下
// 记录的节点，回答「这一步是谁干完的」；一个都没有就留空，由读取端标「判不了」。
func liveRunProgress(run *store.BacklogRun) (stage, executor string) {
	timeline := run.Timeline()
	if step, ok := liveTimelineStep(timeline, timeline.CurrentStep); ok && step.State == "running" {
		return step.ID, step.Executor
	}
	for i := len(timeline.Steps) - 1; i >= 0; i-- {
		if timeline.Steps[i].Executor != "" {
			return "", timeline.Steps[i].Executor
		}
	}
	return "", ""
}

func liveTimelineStep(timeline store.BacklogRunTimeline, id string) (store.BacklogRunTimelineStep, bool) {
	for _, step := range timeline.Steps {
		if step.ID == id && id != "" {
			return step, true
		}
	}
	return store.BacklogRunTimelineStep{}, false
}

// liveJobForGeneration 投影正在生成的 Backlog 作业。
//
// 生成阶段的「谁在干」是 store 已经记下的阶段 Agent（Progress.Agent，PA / DA），
// 不是新造的概念：生成的两步本来就是由 PA、DA 两个 Agent 分别产出 Story/Task 与 Test List。
func liveJobForGeneration(project store.ProjectRow, unit store.Unit, job *store.BacklogGeneration, now time.Time) liveJob {
	entry := liveJob{
		Kind: liveKindBacklogGeneration, ProjectID: job.ProjectID, ProjectName: project.Name,
		UnitID: unit.ID, UnitName: unit.Name, ID: job.ID, Status: job.Status,
		Href: liveGenerationHref(job),
	}
	if job.Progress != nil {
		entry.Stage, entry.Executor = job.Progress.Stage, job.Progress.Agent
		entry.StageLabel = liveGenerationStageLabels[job.Progress.Stage]
	}
	entry.ExecutorKnown = entry.Executor != ""
	entry.StartedAt = cmp.Or(job.StartedAt, job.At)
	entry.ElapsedMS = liveElapsed(entry.StartedAt, "", now)
	if job.Progress == nil {
		// 预约已落账、进度还没写：工作流还没接到这一单。
		entry.Waiting = &liveWaiting{Code: "dispatch", Label: "等待启动生成"}
	}
	return entry
}

func liveGenerationHref(job *store.BacklogGeneration) string {
	query := url.Values{
		"backlogProject": {job.ProjectID}, "backlogUnit": {job.UnitID}, "backlogGeneration": {job.ID},
	}
	return "/?" + query.Encode()
}

// liveElapsed 算已耗时。起点或终点解析不了（旧账本时间格式不同、缺开始时间）时
// 返回 nil，页面按「判不了」处理，不拿 0 毫秒冒充「刚开始」。
func liveElapsed(started, finished string, now time.Time) *int64 {
	start, err := time.Parse(time.RFC3339, started)
	if err != nil || started == "" {
		return nil
	}
	end := now
	if finished != "" {
		parsed, err := time.Parse(time.RFC3339, finished)
		if err != nil {
			return nil
		}
		end = parsed
	}
	if end.Before(start) {
		return nil
	}
	elapsed := end.Sub(start).Milliseconds()
	return &elapsed
}

// sortLiveJobs 按开始时间从新到旧排，时间判不了或相同的按作业标识排：
// 同一份账本每次读出来顺序一致，页面不会因刷新而跳行。
func sortLiveJobs(jobs []liveJob) {
	sort.SliceStable(jobs, func(i, j int) bool {
		left, right := jobs[i], jobs[j]
		if left.StartedAt != right.StartedAt {
			if left.StartedAt == "" {
				return false
			}
			if right.StartedAt == "" {
				return true
			}
			return left.StartedAt > right.StartedAt
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		return left.ID < right.ID
	})
}
