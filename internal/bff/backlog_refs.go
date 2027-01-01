package bff

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	// backlogRefLineLimit 是一次能定位的行数。依据是段落，整份原文走制品读取接口。
	backlogRefLineLimit = 2000
)

// backlogRefLocation 是工作项到输入原件的定位参数（#158）。
// 以生成时的锁定快照为坐标，不读「当前最新」：生成时看的哪一版，
// 页面就回到哪一版，换版后行号与片段的对应才不会被悄悄改写。
type backlogRefLocation struct {
	generation  string
	snapshotSeq int
	kind        string
	version     string
	digest      string
	startLine   int
	endLine     int
}

// backlogRefView 是页面可直接展示的依据：锁定版本是否仍与原件一致、
// 原文段落，以及这一段能否在草稿自己的引用里找到。
type backlogRefView struct {
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	// Text 在引用失效时为空：不拿「现在的正文」冒充生成时的依据。
	Text    string `json:"text"`
	Stale   bool   `json:"stale"`
	Reason  string `json:"reason"`
	InDraft bool   `json:"inDraft"`
}

func (s *Server) backlogRef(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	loc, err := parseBacklogRef(r)
	if err != nil {
		return err
	}
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == loc.generation })
	if i < 0 {
		return fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	job := jobs[i]
	if job.SnapshotSeq != loc.snapshotSeq {
		return fmt.Errorf("%w：该生成任务用的不是快照 %d", errBadRequest, loc.snapshotSeq)
	}
	// 按生成任务锁定时的快照回读原件，即使制品后来换版。
	sources, err := s.BacklogGenerationSources(r.Context(), s.Log, job.BacklogGenerationRequest)
	if err != nil {
		return err
	}
	j := slices.IndexFunc(sources, func(source domain.BacklogSource) bool { return source.Kind == loc.kind })
	if j < 0 {
		return fmt.Errorf("%w：锁定快照没有 %s 输入", errNotFound, strings.ToUpper(loc.kind))
	}
	source := sources[j]

	view := backlogRefView{Kind: loc.kind, Version: loc.version, Digest: loc.digest,
		StartLine: loc.startLine, EndLine: loc.endLine}
	lines := strings.Split(source.Text, "\n")
	// 版本或摘要对不上就是失效引用：旧正文不能证明生成时看到的依据，
	// 拿「现在的最新版本」顶上等于伪造证据（宪法：缺少比对证据时输出 Unknown）。
	switch {
	case source.Version != loc.version || source.Digest != loc.digest:
		view.Stale = true
		view.Reason = fmt.Sprintf("来源引用失效：锁定快照里的 %s 是 %s（%s），与引用的 %s（%s）不一致；请重新生成草稿",
			strings.ToUpper(loc.kind), source.Version, source.Digest, loc.version, loc.digest)
	case loc.endLine > len(lines):
		view.Stale = true
		view.Reason = fmt.Sprintf("来源引用失效：第 %d 行超出锁定 %s 正文（共 %d 行）；请重新生成草稿",
			loc.endLine, strings.ToUpper(loc.kind), len(lines))
	default:
		view.Text = strings.Join(lines[loc.startLine-1:loc.endLine], "\n")
	}
	writeJSON(w, http.StatusOK, view)
	return nil
}

// parseBacklogRef 负责参数边界：缺项、越界的行号、末行早于首行、
// 或者一次要整份制品，都回 400，而不是在页面里装作读到了。
func parseBacklogRef(r *http.Request) (backlogRefLocation, error) {
	q := r.URL.Query()
	loc := backlogRefLocation{
		generation: strings.TrimSpace(q.Get("generation")),
		kind:       strings.TrimSpace(q.Get("kind")),
		version:    strings.TrimSpace(q.Get("v")),
		digest:     strings.TrimSpace(q.Get("digest")),
	}
	var err error
	if loc.generation == "" {
		return loc, fmt.Errorf("%w：需要生成任务（generation）", errBadRequest)
	}
	if loc.snapshotSeq, err = strconv.Atoi(q.Get("snapshotSeq")); err != nil || loc.snapshotSeq < 1 {
		return loc, fmt.Errorf("%w：需要锁定快照序号（snapshotSeq）", errBadRequest)
	}
	if !slices.Contains(backlogInputKinds, loc.kind) {
		return loc, fmt.Errorf("%w：输入类别只能是 %s 之一", errBadRequest, strings.Join(backlogInputKinds, "、"))
	}
	if loc.version == "" || loc.digest == "" {
		return loc, fmt.Errorf("%w：需要来源版本（v）与内容摘要（digest）", errBadRequest)
	}
	if loc.startLine, err = strconv.Atoi(q.Get("startLine")); err != nil || loc.startLine < 1 {
		return loc, fmt.Errorf("%w：行号从 1 开始（startLine）", errBadRequest)
	}
	if loc.endLine, err = strconv.Atoi(q.Get("endLine")); err != nil || loc.endLine < loc.startLine {
		return loc, fmt.Errorf("%w：末行不能早于首行（endLine）", errBadRequest)
	}
	if loc.endLine-loc.startLine+1 > backlogRefLineLimit {
		return loc, fmt.Errorf("%w：一次最多定位 %d 行", errBadRequest, backlogRefLineLimit)
	}
	return loc, nil
}

// inputCites 问锁定快照记的那个版本还在不在：版本号与内容摘要都要对上。
// 摘要对上才算「同一份原文」，只对版本号会在同名版本被重写时骗过核对。
func inputCites(sources []domain.BacklogSource, loc backlogRefLocation) (domain.BacklogSource, bool) {
	i := slices.IndexFunc(sources, func(source domain.BacklogSource) bool { return source.Kind == loc.kind })
	if i < 0 {
		return domain.BacklogSource{}, false
	}
	source := sources[i]
	return source, source.Version == loc.version && source.Digest == loc.digest
}

// backlogViewDraft 是草稿在页面上的样子：失效引用不进正列。
// 判据是「在当前锁定输入上重算，这一条还出不出来」，与生成 Agent 用的是同一个
// 确定性函数；不拿「页面能打开」「引用字段非空」充当引用有效。
//   - 失效 Story 仍在 stories 里（带 stale 与原因），但不计入 confirmable；
//   - 失效故事下的 Task 移出正列、列进 staleTasks，草稿确认与页面同一口径，不出现两处不一致。
type backlogViewDraft struct {
	coverage domain.BacklogCoverageReport
	domain.BacklogDraft
	StaleStories []string `json:"staleStories"`
	StaleTasks   []string `json:"staleTasks"`
	// Confirmable 只有草稿里所有引用都能在锁定输入上重新算出时才为真。
	Confirmable bool `json:"confirmable"`
	// 修订与确认（#160）：页面上「未保存/已保存」「已确认版本是不是这一版」都看这几项。
	// 未保存指编辑框里有还没保存的改动，只在保存请求里判。
	Revision          int                              `json:"revision"`
	Saved             bool                             `json:"saved"`
	Confirmed         bool                             `json:"confirmed"`
	ConfirmationSeq   int                              `json:"confirmationSeq,omitempty"`
	ConfirmedCurrent  bool                             `json:"confirmedCurrent"`
	ConfirmedAt       string                           `json:"confirmedAt,omitempty"`
	ConfirmedBy       string                           `json:"confirmedBy,omitempty"`
	ConfirmedSnapshot *domain.BacklogConfirmedSnapshot `json:"confirmedSnapshot,omitempty"`
	Rejection         *store.BacklogDraftRejection     `json:"rejection,omitempty"`
	// Check 是确认前逐项核对的当前结果：编辑过程中就能看到还差什么。
	Check domain.BacklogConfirmCheck `json:"check"`
	// StoryIssues 是每条 Story 指回仓库 issue 的出处（005）：按 Story 编号索引。
	//
	// 只读、不写生成产物：匹配在读取时按「标题逐字相等」做，有则给链接，没有就明确为空值，
	// 页面据此显示「无出处」而不是疑似缺失。
	StoryIssues map[string]*backlogStoryIssue `json:"storyIssues,omitempty"`
}

// backlogStoryIssue 是一条 Story 的来源 issue 摘要。
type backlogStoryIssue struct {
	ID     string `json:"id,omitempty"`     // 需求池里那一项（US-xx）
	Number string `json:"number,omitempty"` // 仓库 issue 编号
	URL    string `json:"url,omitempty"`
	State  string `json:"state,omitempty"`
	Title  string `json:"title,omitempty"`
}

func (s *Server) backlogViewDraft(r *http.Request, job store.BacklogGeneration) (*backlogViewDraft, error) {
	if job.Draft == nil {
		return nil, nil
	}
	sources, err := s.BacklogGenerationSources(r.Context(), s.Log, job.BacklogGenerationRequest)
	if err != nil {
		return nil, err
	}
	answers, err := s.backlogAnswers(r, job)
	if err != nil {
		return nil, err
	}
	view, err := projectBacklogView(sources, draftForRead(job), answers)
	if err != nil {
		return nil, err
	}
	// 来源 issue 只在读取时按标题逐字匹配，不写进草稿：生成产物一旦变，
	// 历史版本的 Story ↔ issue 对照就会跟着漂。
	view.StoryIssues = s.backlogStoryIssues(r, job, view)
	view.Revision, view.Saved = job.Revision, job.Revision != 0
	view.Confirmed, view.ConfirmedAt, view.ConfirmedBy = job.Confirmed != 0, job.ConfirmedAt, job.ConfirmedBy
	view.ConfirmationSeq = job.Confirmed
	view.ConfirmedCurrent = domain.ConfirmedEdition(job.Revision, job.Confirmed)
	if job.ConfirmedSnapshot != nil {
		view.ConfirmedSnapshot = job.ConfirmedSnapshot
	}
	for i := range sources {
		sources[i].UnitID = job.UnitID
	}
	view.coverage = domain.EvaluateBacklogCoverage(sources, *draftForRead(job))
	view.Check = checkBacklogView(view, answers)
	if job.Rejection != nil {
		rejection := *job.Rejection
		if _, signed := s.Sess.read(r); !signed {
			rejection.Opinion = ""
		} else {
			rejection.Opinion = logsafe.Text(rejection.Opinion)
		}
		view.Rejection = &rejection
		view.Check.Eligible = false
		view.Check.Issues = append(view.Check.Issues, domain.BacklogEditIssue{
			Category: "decision", ID: job.ID, Reason: store.ErrDraftDecisionClosed.Error(),
		})
	}
	return view, nil
}

// projectBacklogView 把草稿投影成页面的样子。
//
// 待确认项不在页面上现算：账本里生成时已经算过并落账，这里只把答复叠上去。
// 现算会让「换版本之后页面上的冲突点变了、但草稿还是旧的那份」，
// 人答复的和 Agent 用的是两套问题（#159）。
// draftForRead 是草稿在页面上该看的那一版：有修订看修订后的当前版本，
// 历史生成记录没有修订时就是生成结果本身。账本里的生成结果不改写（#160）。
func draftForRead(job store.BacklogGeneration) *domain.BacklogDraft {
	if job.Draft == nil {
		return nil
	}
	if job.Revision == 0 {
		return job.Draft
	}
	current := job.Current
	return &current
}

func (s *Server) backlogChecksWithManualReasons(r *http.Request, job store.BacklogGeneration, checks domain.BacklogChecks) domain.BacklogChecks {
	if checks.HasMissingManualReasons() {
		if sources, err := s.BacklogGenerationSources(r.Context(), s.Log, job.BacklogGenerationRequest); err == nil {
			return checks.RecoverBacklogManualReasons(sources)
		}
	}
	return checks
}

func projectBacklogView(sources []domain.BacklogSource, draft *domain.BacklogDraft, answers map[string]domain.BacklogAnswer) (*backlogViewDraft, error) {
	view := backlogViewDraft{BacklogDraft: *draft, StaleStories: []string{}, StaleTasks: []string{}, Confirmable: true,
		StoryIssues: map[string]*backlogStoryIssue{}}
	view.Stories = slices.Clone(draft.Stories)
	view.BacklogChecks = view.BacklogChecks.RecoverBacklogManualReasons(sources)
	current := map[string]map[string]bool{}
	if draft.GenerationMode != domain.BacklogGenModeLLM {
		if plan, err := domain.GenerateBacklogPlan(sources); err == nil {
			// 测试步骤来自 AT，缺 AT 时只核对 Story 与 Task。
			checks, _ := domain.GenerateBacklogChecks(sources, plan)
			for _, story := range domain.AssembleBacklogDraft(plan, checks).Stories {
				marks := map[string]bool{}
				for _, ref := range story.Sources {
					marks[refKey(ref)] = true
				}
				current[story.ID] = marks
			}
		}
	}
	validStories := map[string]bool{}
	for i, story := range draft.Stories {
		marks, rederived := current[story.ID]
		stale := !rederived
		for _, ref := range story.Sources {
			if !stale && !marks[refKey(ref)] {
				stale = true
			}
		}
		// 按编号重算出的引用只是「编号撞上了」，内容与片段也要逐条对上，
		// 否则旧版 Agent 的过期引用会被当成有效依据。
		if story.GenerationMode == domain.BacklogGenModeLLM || draft.GenerationMode == domain.BacklogGenModeLLM {
			stale = domain.ValidateBacklogStoryEvidence(sources, story) != nil
		}
		if stale || !sourceRefsMatch(sources, story.Sources) {
			view.StaleStories = append(view.StaleStories, story.ID)
			view.Confirmable = false
			view.Stories[i].Status = domain.StaleBacklogStory
			view.Stories[i].StaleReason = "来源引用失效：当前锁定输入无法重新算出这条 Story，请修复引用或重新生成草稿"
		} else {
			validStories[story.ID] = true
		}
	}
	// 失效 Task 仍留在列里（已落账的完成依据不能因为展示口径消失），只是列进 staleTasks；
	// 提交口另由 backlogTasksView 按「Story 仍有效」关掉，两处读同一份判定。
	tasks := make([]domain.BacklogTask, 0, len(draft.Tasks))
	for _, task := range draft.Tasks {
		if validStories[task.StoryID] {
			tasks = append(tasks, task)
		} else {
			view.StaleTasks = append(view.StaleTasks, task.ID)
		}
	}
	view.Tasks = tasks
	gaps := make([]domain.BacklogGap, 0, len(draft.Gaps))
	for _, gap := range draft.Gaps {
		if !gapDeferred(gap, view.StaleStories) {
			gaps = append(gaps, gap)
		}
	}
	view.Gaps = gaps
	tests := make([]domain.BacklogTest, 0, len(draft.Tests))
	for _, test := range view.Tests {
		ids := make([]string, 0, len(test.StoryIDs))
		for _, id := range test.StoryIDs {
			if validStories[id] {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 || len(test.StoryIDs) == 0 {
			test.StoryIDs = ids
			tests = append(tests, test)
		}
	}
	view.Tests = tests
	view.Conflicts = domain.ApplyBacklogAnswers(draft.Conflicts, answers)
	return &view, nil
}

// checkBacklogView 按页面上看到的那份投影逐项核对：#160 要求确认前列出
// 结构错误、失效引用、阻塞待确认项与无验收 Story，编辑过程中也要看得到还差什么。
func checkBacklogView(view *backlogViewDraft, answers map[string]domain.BacklogAnswer) domain.BacklogConfirmCheck {
	check := domain.CheckBacklogConfirmation(view.BacklogDraft, func(role string) bool { return Role(role).Valid() },
		view.StaleStories, answers)
	// 覆盖缺口只供确认人核对，不改变既有准入判定。
	check.UncoveredClauses = view.coverage.Clauses.Uncovered
	check.UncoveredPages = view.coverage.ProtoPages.Uncovered
	return check
}

// gapDeferred 判断一条缺口是否只属于已标失效的 Story：失效 Story 已经带着原因
// 出现在 staleStories 里，缺口不再重复列一遍，避免同一条问题在页面上出现两次。
func gapDeferred(gap domain.BacklogGap, staleStories []string) bool {
	if gap.TestID != "" || gap.StoryID == "" {
		return false
	}
	return slices.Contains(staleStories, gap.StoryID)
}

// sourceRefsMatch 核对引用所指的片段是否仍是锁定快照里那一段：
// 版本、摘要与行号都要对上。只比编号会让「换了正文但编号没变」的引用蒙混过关。
func sourceRefsMatch(sources []domain.BacklogSource, refs []domain.BacklogSourceRef) bool {
	for _, ref := range refs {
		loc := backlogRefLocation{kind: ref.Kind, version: ref.Version, digest: ref.Digest, startLine: ref.StartLine, endLine: ref.EndLine}
		source, ok := inputCites(sources, loc)
		if !ok {
			return false
		}
		lines := strings.Split(source.Text, "\n")
		if ref.EndLine > len(lines) {
			return false
		}
	}
	return true
}

func refKey(ref domain.BacklogSourceRef) string {
	return fmt.Sprintf("%s %s %d-%d", ref.Kind, ref.Version, ref.StartLine, ref.EndLine)
}

// backlogDraftRef 是生成任务自己的草稿投影：草稿来自账本里的生成结果，
// 没有引用状态可判时输出 Unknown（status 保持原值，不回填「可用」）。
func (s *Server) backlogDraftRef(w http.ResponseWriter, r *http.Request, c reqCtx) (store.BacklogGeneration, *backlogViewDraft, error) {
	if err := c.require(ActView); err != nil {
		return store.BacklogGeneration{}, nil, err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return store.BacklogGeneration{}, nil, err
	}
	jobs, err := scope.generations()
	if err != nil {
		return store.BacklogGeneration{}, nil, err
	}
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == r.PathValue("generationID") })
	if i < 0 {
		return store.BacklogGeneration{}, nil, fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	view, err := s.backlogViewDraft(r, jobs[i])
	if err != nil {
		return store.BacklogGeneration{}, nil, err
	}
	return jobs[i], view, nil
}

// backlogTests 返回 Test List（#157）：每条用例带测试 ID、关联 Story、
// 依据的 AT/PRD 引用和 Given/When/Then，以及引用是否还能在锁定输入上重新算出。
// 人工标记和原因也从锁定 AT 读取。缺 Given/When/Then 的用例作为缺口展示。
func (s *Server) backlogTests(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	_, view, err := s.backlogDraftRef(w, r, c)
	if err != nil {
		return err
	}
	if view == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这次生成尚无可核对的草稿"})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tests": view.Tests, "gaps": view.Gaps, "staleStories": view.StaleStories, "confirmable": view.Confirmable,
	})
	return nil
}
