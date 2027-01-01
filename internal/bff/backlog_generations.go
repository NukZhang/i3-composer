package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type backlogGenerationSummary struct {
	ID           string `json:"id"`
	RootID       string `json:"rootId"`
	Attempt      int    `json:"attempt"`
	RetryOf      string `json:"retryOf,omitempty"`
	CanRetry     bool   `json:"canRetry"`
	StartedAt    string `json:"startedAt,omitempty"`
	SnapshotSeq  int    `json:"snapshotSeq"`
	SnapshotHash string `json:"snapshotHash"`
	Status       string `json:"status"`
	By           string `json:"by"`
	At           string `json:"at"`
	StoryCount   int    `json:"storyCount"`
	TaskCount    int    `json:"taskCount"`
	TestCount    int    `json:"testCount"`
	Error        string `json:"error,omitempty"`
}

func summarizeBacklogGeneration(job store.BacklogGeneration) backlogGenerationSummary {
	summary := backlogGenerationSummary{
		ID: job.ID, SnapshotSeq: job.SnapshotSeq, SnapshotHash: job.SnapshotHash, Status: job.Status,
		By: job.By, At: job.At, Error: job.Error, StartedAt: job.StartedAt,
		RootID: job.RootID, Attempt: job.Attempt, RetryOf: job.RetryOf,
		CanRetry: job.Status == store.BacklogGenerationFailed && !job.Retried,
	}
	if draft := draftForRead(job); draft != nil {
		summary.StoryCount, summary.TaskCount, summary.TestCount = len(draft.Stories), len(draft.Tasks), len(draft.Tests)
	}
	return summary
}

func (scope backlogScope) generations() ([]store.BacklogGeneration, error) {
	return store.ProjectBacklogGenerations(scope.unit.Proj, scope.unit.ID, scope.registryLedger, scope.registryFacts, scope.unitFacts)
}

func (s *Server) backlogGenerations(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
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
	out := make([]backlogGenerationSummary, 0, len(jobs))
	statusReads, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	for _, job := range jobs {
		out = append(out, summarizeBacklogGeneration(s.reconcileBacklogGeneration(r.Context(), statusReads, job)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"generations": out})
	return nil
}

func (s *Server) backlogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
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
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == r.PathValue("generationID") })
	if i < 0 {
		return fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	job := s.reconcileBacklogGeneration(r.Context(), r.Context(), jobs[i])
	var failure *backlogGenerationFailure
	if job.Status == store.BacklogGenerationFailed {
		stage, reason := job.Stage, job.Error
		if stage == "" {
			stage = "unknown"
		}
		if reason == "" {
			reason = "生成结束时没有可核对的草稿结果"
		}
		failure = &backlogGenerationFailure{Stage: stage, Reason: reason, ExecutionID: job.ID}
	}
	// 草稿在详情里按锁定输入重算引用状态：失效引用不能以「看起来生成的草稿」原样给出，
	// 页面与 Test List、确认口看到的是同一份投影（#158）。
	view, err := s.backlogViewDraft(r, job)
	if err != nil {
		return err
	}
	var draft any
	if view != nil {
		draft = view
		if view.Rejection != nil {
			w.Header().Set("Cache-Control", "no-store")
		}
	}
	// 当前版本、第几版与「这一版能不能执行」只从服务端投影算：明细页顶部那句
	// 「你正在看哪一版、是不是当前版本」与执行拦截用的是同一处判据（Gitee #IL2RJ9）。
	current := backlogCurrentStatusOf(scope.unitFacts, jobs)
	edition := store.EditionOf(jobs, i)
	row := backlogGenerationRow{
		backlogGenerationSummary: summarizeBacklogGeneration(job),
		Edition:                  edition, HasDraft: job.Draft != nil,
		Confirmed:        job.Confirmed != 0,
		ConfirmedCurrent: domain.ConfirmedEdition(job.Revision, job.Confirmed),
		ConfirmedBy:      job.ConfirmedBy, ConfirmedAt: job.ConfirmedAt, ConfirmationSeq: job.Confirmed,
	}
	row.Current = current != nil && current.GenerationID == job.ID
	row.Historical = current != nil && !row.Current && edition < current.Edition
	row.NotExecutableReason = backlogNotExecutableReason(row)
	row.Executable = row.NotExecutableReason == ""
	writeJSON(w, http.StatusOK, struct {
		backlogGenerationSummary
		ProjectID    string                           `json:"projectId"`
		UnitID       string                           `json:"unitId"`
		RegistrySeq  int                              `json:"registrySeq"`
		TaskContract *store.BacklogTaskContract       `json:"taskContract,omitempty"`
		Draft        any                              `json:"draft,omitempty"`
		Workers      []string                         `json:"workers,omitempty"`
		Progress     *store.BacklogGenerationProgress `json:"progress,omitempty"`
		Failure      *backlogGenerationFailure        `json:"failure,omitempty"`
		// 清单 → 明细的上下文（Gitee #IL2RJ9）：quad 内容由上面这组字段承载。
		Edition             int                   `json:"edition"`
		Current             bool                  `json:"current"`
		CurrentVersion      *backlogCurrentStatus `json:"currentVersion,omitempty"`
		Historical          bool                  `json:"historical"`
		CanExecute          bool                  `json:"canExecute"`
		NotExecutableReason string                `json:"notExecutableReason,omitempty"`
		// Confirmed / ConfirmedCurrent / ConfirmationSeq 在明细里也要有：明细头回答
		// 「这一版定稿了吗」，与清单同一组字段。草稿里也带（backlogViewDraft），
		// 但草稿缺失（生成失败）时页面仍要靠这几个字段说话，不能回落到「未确认」。
		Confirmed        bool `json:"confirmed"`
		ConfirmedCurrent bool `json:"confirmedCurrent"`
		ConfirmationSeq  int  `json:"confirmationSeq,omitempty"`
	}{
		backlogGenerationSummary: summarizeBacklogGeneration(job), ProjectID: job.ProjectID, UnitID: job.UnitID,
		RegistrySeq: job.RegistrySeq, TaskContract: job.TaskContract, Draft: draft, Workers: job.Workers, Progress: job.Progress, Failure: failure,
		Edition: edition, Current: row.Current, CurrentVersion: current, Historical: row.Historical,
		CanExecute: row.Executable, NotExecutableReason: row.NotExecutableReason,
		Confirmed: row.Confirmed, ConfirmedCurrent: row.ConfirmedCurrent, ConfirmationSeq: row.ConfirmationSeq,
	})
	return nil
}

type backlogGenerationFailure struct {
	Stage       string `json:"stage"`
	Reason      string `json:"reason"`
	ExecutionID string `json:"executionId"`
}

func (s *Server) startBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in struct {
		Mode         string `json:"mode,omitempty"`
		SnapshotSeq  int    `json:"snapshotSeq"`
		SnapshotHash string `json:"snapshotHash"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.Mode == "auto" {
		in.Mode = ""
	}
	if in.Mode != "" && in.Mode != domain.BacklogGenModeDeterministic {
		return fmt.Errorf("%w：不支持的生成模式", errBadRequest)
	}
	if in.SnapshotSeq < 1 || !backlogDigestPattern.MatchString(in.SnapshotHash) {
		return fmt.Errorf("%w：需要锁定快照的序号和哈希", errBadRequest)
	}

	for range 6 {
		scope, err := s.loadBacklogScope(r)
		if err != nil {
			return err
		}
		jobs, err := scope.generations()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool {
			return job.RetryOf == "" && job.SnapshotSeq == in.SnapshotSeq && job.SnapshotHash == in.SnapshotHash
		})
		if i >= 0 {
			if jobs[i].Mode != in.Mode {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "该快照已按其他模式预约生成"})
				return nil
			}
			// 恢复已写入的预约沿用旧快照，新版本只影响下一次创建。
			return s.dispatchBacklogGeneration(w, r, scope, s.reconcileBacklogGeneration(r.Context(), r.Context(), jobs[i]))
		}
		preflight, _, err := s.evaluateBacklogInputs(scope)
		if err != nil {
			return err
		}
		if !preflight.Ready || len(preflight.Snapshots) == 0 {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "五类输入就绪并锁定后才能生成 Backlog"})
			return nil
		}
		snapshot := preflight.Snapshots[0]
		if snapshot.Seq != in.SnapshotSeq || snapshot.Hash != in.SnapshotHash || snapshot.Freshness != store.BacklogInputsCurrent {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "输入快照已变化，请重新核对并锁定"})
			return nil
		}
		// 账本前缀参与摘要，避免不同隔离环境的前缀规范化后发生实例号碰撞。
		key := artifacts.DigestOf([]byte(s.Log.Prefix() + "\x00" + snapshot.Hash))
		id := "backlog_" + strings.ReplaceAll(scope.unit.ID, "-", "_") + "_" + strconv.Itoa(snapshot.Seq) + "_" + key[7:31]
		request := store.BacklogGenerationRequest{
			Mode: in.Mode, ID: id, ProjectID: snapshot.ProjectID, UnitID: snapshot.UnitID, RegistrySeq: snapshot.RegistrySeq,
			SnapshotSeq: snapshot.Seq, SnapshotHash: snapshot.Hash,
			WorkflowVersion: store.BacklogGenerationTrackedWorkflow,
		}
		err = s.reserveBacklogGeneration(w, r, c, scope, request, id, 1, "")
		if errors.Is(err, store.ErrAppendBusy) {
			return errAppendBusy
		}
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
	return store.ErrAppendBusy
}

func (s *Server) retryBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in struct {
		Opinion *string `json:"opinion"`
	}
	if err := decodeOptionalBacklogActionJSON(w, r, &in); err != nil {
		return err
	}
	opinion, err := normalizeBacklogOpinion(in.Opinion)
	if err != nil {
		return err
	}
	id := r.PathValue("generationID")
	for range 6 {
		scope, err := s.loadBacklogScope(r)
		if err != nil {
			return err
		}
		jobs, err := scope.generations()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == id })
		if i < 0 {
			return fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
		}
		if child := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.RetryOf == id }); child >= 0 {
			return s.dispatchBacklogGeneration(w, r, scope, s.reconcileBacklogGeneration(r.Context(), r.Context(), jobs[child]))
		}
		parent := s.reconcileBacklogGeneration(r.Context(), r.Context(), jobs[i])
		if parent.Status != store.BacklogGenerationFailed {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "仅失败的生成尝试可以重试"})
			return nil
		}
		attempt := parent.Attempt + 1
		// 同一个父尝试只派生这个实例号。用原锁定凭据创建预约，当前版输入仍需单独锁定。
		request := parent.BacklogGenerationRequest
		request.ID = parent.RootID + "_a" + strconv.Itoa(attempt)
		request.RetryOf = id
		request.WorkflowVersion = store.BacklogGenerationTrackedWorkflow
		err = s.reserveBacklogGeneration(w, r, c, scope, request, parent.RootID, attempt, opinion)
		if errors.Is(err, store.ErrAppendBusy) {
			return errAppendBusy
		}
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
	return store.ErrAppendBusy
}

func (s *Server) reserveBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx, scope backlogScope, request store.BacklogGenerationRequest, rootID string, attempt int, opinion string) error {
	if !request.TaskContractRequired() {
		request.TaskContract = store.NewBacklogGenerationTask()
	}
	if request.TaskContractVersion == 0 {
		request.TaskContractVersion = store.BacklogTaskContractV1
	}
	snapshot, err := scope.generationTaskSnapshot(request)
	if err != nil {
		return err
	}
	if issues := request.TaskErrors(snapshot); len(issues) > 0 {
		return writeBacklogTaskErrors(w, issues)
	}
	if s.StartBacklog == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Backlog 生成服务尚未连接"})
		return nil
	}
	fact, err := s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogGenerationRequested, c.Role.String(),
		store.BacklogGenerationReservationRecord{BacklogGenerationRequest: request, Action: store.BacklogDraftAction{Opinion: opinion}},
		store.AppendCondition{
			AfterSeq: len(scope.unitFacts),
			Guard:    &store.AppendGuard{Ledger: scope.registryGuardLedger(s), AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogGenerationGuard},
		})
	if errors.Is(err, store.ErrGuardCommitUnknown) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "暂时无法确认生成任务是否已预约，请刷新后重试", "retryable": true,
		})
		return nil
	}
	if err != nil {
		return err
	}
	return s.dispatchBacklogGeneration(w, r, scope, store.BacklogGeneration{
		BacklogGenerationRequest: request,
		By:                       fact.Actor, At: fact.At, Status: store.BacklogGenerationQueued, RootID: rootID, Attempt: attempt,
	})
}

func (s *Server) dispatchBacklogGeneration(w http.ResponseWriter, r *http.Request, scope backlogScope, job store.BacklogGeneration) error {
	if job.Status != store.BacklogGenerationQueued {
		writeJSON(w, http.StatusOK, summarizeBacklogGeneration(job))
		return nil
	}
	if job.StartedAt != "" {
		writeJSON(w, http.StatusAccepted, summarizeBacklogGeneration(job))
		return nil
	}
	// 旧版已预约任务没有任务契约；新版重发只校验原快照，不能替换到当前输入。
	if job.TaskContractRequired() {
		snapshot, err := scope.generationTaskSnapshot(job.BacklogGenerationRequest)
		if err != nil {
			return err
		}
		if issues := job.TaskErrors(snapshot); len(issues) > 0 {
			return writeBacklogTaskErrors(w, issues)
		}
	}
	if s.StartBacklog == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Backlog 生成服务尚未连接"})
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	input := wf.BacklogGenerationInput{Request: job.BacklogGenerationRequest, Ledger: s.Log.Prefix()}
	name := wf.BacklogGenerationWorkflowName(s.wfName())
	if job.WorkflowVersion != store.BacklogGenerationTrackedWorkflow {
		name = wf.LegacyBacklogGenerationWorkflowName(s.wfName())
	}
	err := s.StartBacklog(ctx, name, input)
	if err != nil && !errors.Is(err, dapr.ErrConflict) {
		// 核对与预约已落账，重发继续使用同一实例号。
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "任务已预约，暂时无法确认生成服务接单，请重发预约", "id": job.ID,
		})
		return nil
	}
	writeJSON(w, http.StatusAccepted, summarizeBacklogGeneration(job))
	return nil
}

func (s *Server) reconcileBacklogGeneration(ctx, statusReads context.Context, job store.BacklogGeneration) store.BacklogGeneration {
	if job.Status != store.BacklogGenerationQueued || s.Dapr == nil || statusReads.Err() != nil {
		return job
	}
	statusCtx, cancel := context.WithTimeout(statusReads, 2*time.Second)
	state, err := s.Dapr.GetWorkflow(statusCtx, s.Comp, job.ID)
	cancel()
	if err != nil {
		return job
	}
	var reason string
	if state == nil {
		// Dapr 已确认该实例不存在。未执行的预约仍可沿用原实例号。
		if job.StartedAt == "" {
			return job
		}
		reason = "找不到已开始的生成实例，可重试生成"
	} else {
		switch strings.ToUpper(state.RuntimeStatus) {
		case "COMPLETED", "FAILED", "TERMINATED", "CANCELED", "CANCELLED":
			reason = "生成实例已结束，未能核对草稿结果"
		default:
			return job
		}
	}
	// 已落账的进度无法证明失败阶段。用请求上下文对账，不占状态查询的时限。
	reconciled, err := s.Log.FinishBacklogGeneration(ctx, unitsLog, job.BacklogGenerationRequest,
		store.BacklogGenerationResult{Error: reason})
	if err != nil {
		return job
	}
	return reconciled
}

// BacklogGenerationSources 由两个活动独立回读预约和快照。使用锁定时的登记，
// 让已接单的生成继续按原文工作，即使当前制品后来换版。
func (s *Server) BacklogGenerationSources(ctx context.Context, log *store.Store, request store.BacklogGenerationRequest) ([]domain.BacklogSource, error) {
	// 活动拿到的 log 是工作项那本隔离账：单元登记在服务主账本上，用这本账去读只能读到
	// 一本空账，锁定时的登记也就查不到（#161 验收在隔离实例上遇过）。
	// 登记具体落在哪本账、凭据上该写哪个名字，交给 RegistryFacts 统一判断：
	// 读到的账和凭据名字必须一致，否则预约会被当成「没预约过」。
	registry, ledger, err := log.RegistryFacts(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	// 工作项自己的事实、锁定快照、凭据都在这本账上。
	facts := registry
	if request.UnitID != unitsLog {
		facts, err = log.Load(ctx, request.UnitID)
		if err != nil {
			return nil, err
		}
	}
	units, err := store.ProjectUnits(store.UpTo(registry, request.RegistrySeq))
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(units.Units, func(unit store.Unit) bool {
		return unit.ID == request.UnitID && unit.Proj == request.ProjectID && unit.RegistrySeq == request.RegistrySeq
	})
	if i < 0 {
		return nil, fmt.Errorf("%w：生成任务缺少锁定时的 PBC 登记", errNotFound)
	}
	scope := backlogScope{registryFacts: registry, unitFacts: facts, registryLedger: ledger}
	if err := scope.useRegistration(units.Units[i]); err != nil {
		return nil, err
	}
	jobs, err := scope.generations()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(jobs, func(job store.BacklogGeneration) bool { return job.BacklogGenerationRequest.SameReservation(request) }) {
		return nil, fmt.Errorf("%w：关联生成任务未预约成功", errNotFound)
	}

	snapshot, err := scope.generationTaskSnapshot(request)
	if err != nil {
		return nil, err
	}
	if snapshot.Seq == 0 {
		return nil, fmt.Errorf("%w：生成任务缺少完整的锁定快照", errNotFound)
	}
	if request.TaskContractRequired() {
		if issues := request.TaskErrors(snapshot); len(issues) > 0 {
			return nil, issues[0]
		}
	}
	pins := snapshot.Pins
	sources := make([]domain.BacklogSource, 0, len(backlogInputKinds))
	for _, kind := range backlogInputKinds {
		i := slices.IndexFunc(pins, func(pin store.BacklogInputPin) bool { return pin.Kind == kind })
		if i < 0 {
			return nil, fmt.Errorf("%w：锁定快照缺少 %s", errNotFound, kind)
		}
		pin := pins[i]
		source, err := s.backlogGenerationSource(scope, pin)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	return sources, nil
}

func (scope backlogScope) generationTaskSnapshot(request store.BacklogGenerationRequest) (store.BacklogSnapshot, error) {
	history, err := scope.snapshots()
	if err != nil {
		return store.BacklogSnapshot{}, err
	}
	for _, snapshot := range history {
		if snapshot.RegistrySeq == request.RegistrySeq && snapshot.Seq == request.SnapshotSeq && snapshot.Hash == request.SnapshotHash {
			return snapshot, nil
		}
	}
	return store.BacklogSnapshot{}, nil
}
