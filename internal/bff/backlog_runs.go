package bff

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const backlogRunsPattern = "/api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/runs"

var backlogRunKey = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type backlogRunOpinion string

func (opinion *backlogRunOpinion) UnmarshalJSON(raw []byte) error {
	// 标准 JSON 解码会替换错误字节，意见必须在替换前核对原始编码。
	if !utf8.Valid(raw) {
		return errors.New("操作意见必须使用 UTF-8 编码")
	}
	return json.Unmarshal(raw, (*string)(opinion))
}

func (s *Server) registerBacklogRunRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/backlog-audit", s.wrap(s.listBacklogAuditRuns))
	m.HandleFunc("POST "+backlogRunsPattern, s.wrap(s.startBacklogRun))
	m.HandleFunc("GET "+backlogRunsPattern, s.wrap(s.listBacklogRuns))
	detail := backlogRunsPattern + "/{runID}"
	m.HandleFunc("GET "+detail, s.wrap(s.readBacklogRun))
	m.HandleFunc("GET "+detail+"/audit", s.wrap(s.readBacklogRunAudit))
	m.HandleFunc("GET "+detail+"/workspace", s.wrap(s.downloadBacklogWorkspace))
	m.HandleFunc("GET "+detail+"/test-log", s.wrap(s.downloadBacklogTestLog))
	m.HandleFunc("GET "+detail+"/build-log", s.wrap(s.downloadBacklogBuildLog))
	m.HandleFunc("POST "+detail+"/dispatch", s.wrap(s.retryBacklogRunDispatch))
	m.HandleFunc("POST "+detail+"/retry", s.wrap(s.retryBacklogRunStage))
	m.HandleFunc("POST "+detail+"/runtime-retry", s.wrap(s.retryBacklogRuntime))
	m.HandleFunc("POST "+detail+"/contract", s.wrap(s.confirmBacklogRunContract))
	m.HandleFunc("POST "+detail+"/manual", s.wrap(s.recordBacklogRunManual))
	m.HandleFunc("GET "+detail+"/comparison", s.wrap(s.readBacklogRunComparison))
	m.HandleFunc("GET "+detail+"/preview/status", s.wrap(s.readBacklogPreviewStatus))
	m.HandleFunc("GET "+detail+"/preview", s.wrap(s.previewBacklogRunService))
	m.HandleFunc("POST "+detail+"/preview", s.wrap(s.previewBacklogRunService))
}

type backlogRunStart struct {
	backlogRunSelection
	RequestID       string `json:"requestId"`
	ConfirmationSeq int    `json:"confirmationSeq"`
}

func (scope backlogScope) runs() ([]store.BacklogRun, error) {
	return store.ProjectBacklogRuns(scope.unit.Proj, scope.unit.ID, unitsLog, scope.registryFacts, scope.unitFacts)
}

func (s *Server) startBacklogRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in backlogRunStart
	if err := decodeBacklogRunJSON(w, r, &in, 64<<10); err != nil {
		return err
	}
	if in.ConfirmationSeq < 1 || !backlogRunKey.MatchString(in.RequestID) {
		return fmt.Errorf("%w：请先核对执行范围，再发起执行", errBadRequest)
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(scope.unit.Proj + "\x00" + scope.unit.ID + "\x00" + in.RequestID))
	id := s.instanceID(fmt.Sprintf("backlog_run_%x", key[:16]))
	runs, err := scope.runs()
	if err != nil {
		return err
	}
	excluded := slices.Clone(in.ExcludedStoryIDs)
	slices.Sort(excluded)
	knownRun := func(runs []store.BacklogRun) (bool, error) {
		for _, run := range runs {
			if run.ID != id {
				continue
			}
			if run.GenerationID != r.PathValue("generationID") || run.ConfirmationSeq != in.ConfirmationSeq ||
				run.Environment != in.Environment || !slices.Equal(run.ExcludedStoryIDs, excluded) {
				return true, backlogRunConflict(w, "执行请求标识已用于其他范围，请重新核对")
			}
			return true, s.dispatchBacklogRun(w, r, run)
		}
		return false, nil
	}
	if found, err := knownRun(runs); found {
		return err
	}
	scope, job, plan, err := s.prepareBacklogRun(w, r, in.backlogRunSelection)
	if err != nil || plan == nil {
		return err
	}
	if plan.ConfirmationSeq != in.ConfirmationSeq {
		return backlogRunConflict(w, "确认版本已变化，请重新核对执行范围")
	}
	runs, err = scope.runs()
	if err != nil {
		return err
	}
	checkReservation := func(runs []store.BacklogRun) (bool, error) {
		if found, err := knownRun(runs); found {
			return true, err
		}
		if active := s.backlogRunEvidence(scope, runs).blockingRun(job.ID, plan.ConfirmationSeq); active != nil {
			return true, backlogRunAlreadyActive(w, *active)
		}
		return false, nil
	}
	if handled, err := checkReservation(runs); handled {
		return err
	}
	request := store.BacklogRunRequest{
		ID: id, GenerationID: job.ID, ProjectID: scope.unit.Proj, UnitID: scope.unit.ID, RegistrySeq: scope.unit.RegistrySeq,
		ConfirmationSeq: plan.ConfirmationSeq, SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash,
		Inputs: plan.Inputs, Environment: plan.Environment, ExcludedStoryIDs: excluded,
		AutomaticTestIDs: plan.AutomaticTestIDs, ManualTestIDs: plan.ManualTestIDs,
	}
	for _, story := range plan.Stories {
		if story.Included {
			request.IncludedStoryIDs = append(request.IncludedStoryIDs, story.ID)
		}
	}
	request.TaskContract = store.NewBacklogCodeTask(plan.SuccessCriteria)
	request.TaskContractVersion = store.BacklogTaskContractV1
	issues, err := request.TaskEvidence(scope.registryLedger, scope.registryFacts, scope.unitFacts)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		return writeBacklogTaskErrors(w, issues)
	}
	sources, err := s.BacklogGenerationSources(r.Context(), s.Log, job.BacklogGenerationRequest)
	if err != nil {
		return err
	}
	var design string
	for _, source := range sources {
		if source.Kind == string(domain.AD) {
			design = source.Text
			break
		}
	}
	contract, gaps := domain.ResolveBacklogRunContract(*job.ConfirmedDraft, request.IncludedStoryIDs, design, nil)
	reserve := store.BacklogRunReservation{BacklogRunRequest: request, Gaps: gaps}
	if len(gaps) == 0 {
		reserve.Contract = &contract
	}
	cond := store.AppendCondition{
		AfterSeq: len(scope.unitFacts),
		Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogRunGuard},
	}
	fact, err := s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogRunRequested, c.Role.String(), reserve, cond)
	if err != nil {
		// 并发请求或丢失的回执可能已完成预约。只回读经过登记账本确认的结果。
		if errors.Is(err, store.ErrSnapshotChanged) || errors.Is(err, store.ErrAppendBusy) || errors.Is(err, store.ErrGuardCommitUnknown) {
			recent, loadErr := s.backlogRunsForRequest(r)
			if loadErr != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{
					"error": "暂时无法核对执行预约，请使用原请求标识重试", "retryable": true,
				})
				return nil
			}
			if handled, replayErr := checkReservation(recent); handled {
				return replayErr
			}
		}
		return writeBacklogRunWriteError(w, err)
	}
	status := "clarification"
	if reserve.Contract != nil {
		status = "queued"
	}
	return s.dispatchBacklogRun(w, r, store.BacklogRun{
		BacklogRunRequest: request, Status: status, Gaps: gaps, At: fact.At, By: fact.Actor,
		Manual: map[string]store.BacklogRunManual{}, DispatchSourceSeq: fact.Seq,
	})
}

// 同一 PBC 的排队和执行跨确认版本互斥。待澄清尚未占用执行器，只防止同一确认版本重复预约。
func (e backlogRunEvidence) blockingRun(generationID string, confirmationSeq int) *store.BacklogRun {
	var clarification *store.BacklogRun
	for i := range e.runs {
		run := &e.runs[i]
		switch run.Status {
		case "running":
			return run
		case "queued":
			// 暂时无法启动的旧预约不阻止有完整证据的新版本。实际启动仍需双账本凭据。
			if e.validity(run).Status == store.BacklogInputsCurrent {
				return run
			}
		case "clarification":
			if clarification == nil && generationID != "" && run.GenerationID == generationID && run.ConfirmationSeq == confirmationSeq {
				clarification = run
			}
		}
	}
	return clarification
}

func backlogRunAlreadyActive(w http.ResponseWriter, run store.BacklogRun) error {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": "此 PBC 已有未结束的执行 " + run.ID + "，请查看原执行详情",
		"runId": run.ID, "generationId": run.GenerationID, "confirmationSeq": run.ConfirmationSeq,
	})
	return nil
}

func (s *Server) dispatchBacklogRun(w http.ResponseWriter, r *http.Request, run store.BacklogRun) error {
	if run.RuntimeAttemptID != "" && (run.Status == "queued" || run.Status == "running") {
		return s.dispatchBacklogRuntimeRetry(w, r, run)
	}
	if run.Status == "queued" {
		scope, err := s.loadBacklogScope(r)
		if err != nil {
			return err
		}
		if ok, err := s.checkBacklogDispatch(w, scope, &run); !ok {
			return err
		}
		in := wf.BacklogRunInput{Ledger: s.Log.Prefix(), ProjectID: run.ProjectID, UnitID: run.UnitID, ID: run.ID}
		name := wf.BacklogRunWorkflowName(s.wfName())
		if run.RetryParentID != "" {
			// 子执行的请求可重放，尝试完成后也不能用相同实例号覆盖工作流历史。
			if s.StartBacklogRuntimeRetry == nil {
				return errors.New("失败重试工作流暂时不可用")
			}
			err = s.StartBacklogRuntimeRetry(r.Context(), name, in)
		} else {
			err = s.Dapr.StartWorkflow(r.Context(), s.Comp, name, run.ID, in)
		}
		if err != nil && !errors.Is(err, dapr.ErrConflict) {
			return err
		}
	}
	writeJSON(w, http.StatusAccepted, backlogRunForView(run))
	return nil
}

func (s *Server) checkBacklogDispatch(w http.ResponseWriter, scope backlogScope, run *store.BacklogRun) (bool, error) {
	if run.RuntimeAttemptID == "" && run.TaskContractRequired() {
		issues, err := run.TaskEvidence(scope.registryLedger, scope.registryFacts, scope.unitFacts)
		if err != nil {
			return false, err
		}
		if len(issues) > 0 {
			return false, writeBacklogTaskErrors(w, issues)
		}
	}
	if state := s.backlogRunEvidence(scope, nil).validity(run); state.Status != store.BacklogInputsCurrent {
		return false, backlogRunConflict(w, state.Reason)
	}
	return true, nil
}

func (s *Server) retryBacklogRunDispatch(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var input struct {
		Opinion           *backlogRunOpinion `json:"opinion"`
		ExpectedSourceSeq int                `json:"expectedSourceSeq"`
	}
	if r.Body != nil && r.Body != http.NoBody {
		if err := decodeBacklogRunJSON(w, r, &input, 16<<10); err != nil {
			return err
		}
	}
	opinion, err := normalizeBacklogOpinion((*string)(input.Opinion))
	if err != nil {
		return err
	}
	if opinion != "" && input.ExpectedSourceSeq <= 0 {
		return fmt.Errorf("%w：请指定调度对应的预约版本", errBadRequest)
	}
	for attempt := 0; ; attempt++ {
		scope, run, err := s.loadBacklogRun(r)
		if err != nil {
			return err
		}
		if opinion != "" && run.DispatchSourceSeq != input.ExpectedSourceSeq {
			return backlogRunConflict(w, "调度对应的预约已变化，请刷新运行详情")
		}
		if run.Status == "clarification" || run.Status == "failed" {
			return backlogRunConflict(w, "当前执行无法重试发起，请查看详情")
		}
		if opinion == "" || run.Status != "queued" || run.DispatchRetrySeq != 0 {
			return s.dispatchBacklogRun(w, r, *run)
		}
		if attempt == 4 {
			return backlogRunConflict(w, "账本正在更新，请刷新运行详情后重试")
		}
		if ok, err := s.checkBacklogDispatch(w, scope, run); !ok {
			return err
		}
		// 请求和凭据共用双账本 CAS。同一排队来源只接受首份意见，派发结果由工作流自行举证。
		_, err = s.Log.Append(r.Context(), run.UnitID, store.FactBacklogRunDispatchRetry, c.Role.String(),
			store.BacklogRunDispatchRetryRecord{ID: run.ID, SourceSeq: input.ExpectedSourceSeq,
				RuntimeAttemptID: run.RuntimeAttemptID, Opinion: opinion},
			store.AppendCondition{AfterSeq: len(scope.unitFacts),
				Guard: &store.AppendGuard{Ledger: scope.registryLedger, AfterSeq: len(scope.registryFacts),
					ProofType: store.FactBacklogRunVersionGuard}})
		if err != nil && !errors.Is(err, store.ErrSnapshotChanged) {
			return writeBacklogRunWriteError(w, err)
		}
	}
}

func (s *Server) backlogRunsForRequest(r *http.Request) ([]store.BacklogRun, error) {
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return nil, err
	}
	return scope.runs()
}

func (s *Server) listBacklogRuns(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	runs, err := scope.runs()
	if err != nil {
		return err
	}
	evidence := s.backlogRunEvidence(scope, runs)
	history := make([]backlogRunView, 0)
	for _, run := range runs {
		if run.GenerationID != r.PathValue("generationID") {
			continue
		}
		if report := run.TestReport; report != nil {
			summary := *report
			summary.Cases = nil
			run.TestReport = &summary
		}
		history = append(history, evidence.view(backlogRunForView(run)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": history})
	return nil
}

func (s *Server) loadBacklogRun(r *http.Request) (backlogScope, *store.BacklogRun, error) {
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return scope, nil, err
	}
	runs, err := scope.runs()
	if err != nil {
		return scope, nil, err
	}
	for _, run := range runs {
		if run.ID == r.PathValue("runID") && run.GenerationID == r.PathValue("generationID") {
			return scope, &run, nil
		}
	}
	return scope, nil, fmt.Errorf("%w：未找到该 Backlog 执行", errNotFound)
}

func pinnedRunDraft(scope backlogScope, run store.BacklogRun) (*domain.BacklogDraft, error) {
	draft, err := run.ConfirmedDraft(scope.registryLedger, scope.registryFacts, scope.unitFacts)
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return nil, fmt.Errorf("%w：判不了，缺少执行时固定的 Backlog 确认版本", errNotFound)
	}
	return draft, nil
}

func (s *Server) readBacklogRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	scope, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	recoveryReason, reload := s.reconcileBacklogRun(r.Context(), scope, run)
	if reload {
		// 并发活动可能先写终态。重放账本才能让状态、证据和节点时间来自同一份事实。
		attempt := run.RuntimeAttemptID
		scope, run, err = s.loadBacklogRun(r)
		if err != nil {
			return err
		}
		if run.RuntimeAttemptID != attempt {
			recoveryReason = ""
		}
	}
	draft, err := pinnedRunDraft(scope, *run)
	if err != nil {
		return err
	}
	checks := []domain.BacklogTest{}
	for _, test := range draft.Tests {
		if slices.Contains(run.AutomaticTestIDs, test.ID) || slices.Contains(run.ManualTestIDs, test.ID) {
			checks = append(checks, test)
		}
	}
	view := s.backlogRunEvidence(scope, nil).view(backlogRunForView(*run))
	timeline := view.Timeline()
	var recovery *backlogRunRecovery
	if recoveryReason != "" && (run.Status == "queued" || run.Status == "running") {
		step := timeline.CurrentStep
		if step == "" {
			step = "workflow"
		}
		recovery = &backlogRunRecovery{Status: "intervention", Step: step, Reason: recoveryReason}
	}
	var retryAfter int
	if run.RuntimeRetryable() {
		retryAfter = run.FinishedSeq
	}
	retryPending := run.RuntimeAttemptID != "" && run.Status == "queued"
	var stageRetryAfter int
	stagePlan, _, planErr := s.backlogStageRetryPlan(*run)
	var retryBlockedReason string
	if planErr != nil {
		retryBlockedReason = planErr.Error()
	}
	if stagePlan != nil && planErr == nil && run.RetryRunID == "" {
		stageRetryAfter = run.FinishedSeq
	}
	failures := slices.Clone(run.RuntimeFailures)
	for i := range failures {
		failures[i].Reason = logsafe.Text(failures[i].Reason)
	}
	writeJSON(w, http.StatusOK, struct {
		backlogRunView
		Checks         []domain.BacklogTest     `json:"checks"`
		Timeline       store.BacklogRunTimeline `json:"timeline"`
		Recovery       *backlogRunRecovery      `json:"recovery,omitempty"`
		CommitEvidence *store.BacklogRunCommit  `json:"commitEvidence,omitempty"`
		// EvidenceGates 是四类证据各自的闸（ISS-06）。空值表示这一轮还没有提交证据，
		// 页面不能据此判绿：没有证据就没有闸，而不是「四闸已过」。
		EvidenceGates        []domain.Gate                 `json:"evidenceGates"`
		BuildEvidence        *store.BacklogRunBuild        `json:"buildEvidence,omitempty"`
		RuntimeRetryAfterSeq int                           `json:"runtimeRetryAfterSeq,omitempty"`
		RuntimeRetryFromSeq  int                           `json:"runtimeRetryFromSeq,omitempty"`
		RuntimeRetryPending  bool                          `json:"runtimeRetryPending,omitempty"`
		RuntimeFailures      []store.BacklogRuntimeFailure `json:"runtimeFailures,omitempty"`
		RetryPlan            *store.BacklogRunRetryPlan    `json:"retryPlan,omitempty"`
		RetryAfterSeq        int                           `json:"retryAfterSeq,omitempty"`
		RetryRunID           string                        `json:"retryRunId,omitempty"`
		RetryParentID        string                        `json:"retryParentId,omitempty"`
		RetryStage           string                        `json:"retryStage,omitempty"`
		RetryBlockedReason   string                        `json:"retryBlockedReason,omitempty"`
	}{
		backlogRunView: view, Checks: checks, Timeline: timeline, Recovery: recovery,
		CommitEvidence: view.CommitEvidence, BuildEvidence: view.BuildEvidence,
		EvidenceGates:        backlogEvidenceGates(view.CommitEvidence),
		RuntimeRetryAfterSeq: retryAfter, RuntimeRetryFromSeq: run.RuntimeRetryFromSeq, RuntimeRetryPending: retryPending,
		RuntimeFailures: failures, RetryPlan: stagePlan, RetryAfterSeq: stageRetryAfter, RetryRunID: run.RetryRunID,
		RetryParentID: run.RetryParentID, RetryStage: run.RetryStage, RetryBlockedReason: retryBlockedReason,
	})
	return nil
}

// backlogEvidenceGates 把提交证据投影成四条闸（ISS-06）。
//
// 没有提交事实时返回空切片而不是四条假闸：连证据都没有的时候，
// 页面该显示「还没有可核对的提交证据」，不该显示四条「判不了」装作查过。
func backlogEvidenceGates(commit *store.BacklogRunCommit) []domain.Gate {
	if commit == nil {
		return nil
	}
	return domain.EvidenceGates(commit.Evidence())
}

func (s *Server) downloadBacklogWorkspace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	_, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if run.Workspace == nil {
		return fmt.Errorf("%w：判不了，缺少此执行的代码工作区", errNotFound)
	}
	data, err := s.Pipe.ReadBacklogWorkspace(run.Workspace.Digest)
	if err != nil {
		return fmt.Errorf("%w：判不了，代码工作区无法回读", errNotFound)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "backlog-workspace.zip"}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err = w.Write(data)
	return err
}

func (s *Server) downloadBacklogTestLog(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	_, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if run.TestReport == nil || run.TestReport.LogDigest == "" {
		return fmt.Errorf("%w：本轮没有测试日志", errNotFound)
	}
	data, err := s.Pipe.ReadBacklogTestLog(run.TestReport.LogDigest)
	if err != nil {
		return fmt.Errorf("%w：测试日志无法回读", errNotFound)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "backlog-test.log"}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 旧日志内容寻址，保留原账本与摘要，下载时返回脱敏后的同一份诊断。
	_, err = w.Write([]byte(logsafe.TestLog(string(data))))
	return err
}

func (s *Server) confirmBacklogRunContract(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var input struct {
		domain.BacklogRunContract
		Opinion *backlogRunOpinion `json:"opinion"`
	}
	if err := decodeBacklogRunJSON(w, r, &input, 128<<10); err != nil {
		return err
	}
	opinion, err := normalizeBacklogOpinion((*string)(input.Opinion))
	if err != nil {
		return err
	}
	scope, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if run.Status == "queued" {
		return s.dispatchBacklogRun(w, r, *run)
	}
	if run.Status != "clarification" {
		return backlogRunConflict(w, "当前执行的契约已经固定")
	}
	runs, err := scope.runs()
	if err != nil {
		return err
	}
	evidence := s.backlogRunEvidence(scope, runs)
	if state := evidence.validity(run); state.Status != store.BacklogInputsCurrent {
		return backlogRunConflict(w, state.Reason)
	}
	if active := evidence.blockingRun("", 0); active != nil {
		return backlogRunAlreadyActive(w, *active)
	}
	draft, err := pinnedRunDraft(scope, *run)
	if err != nil {
		return err
	}
	if run.TaskContractRequired() {
		issues, err := run.TaskEvidence(scope.registryLedger, scope.registryFacts, scope.unitFacts)
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			return writeBacklogTaskErrors(w, issues)
		}
	}
	contract, gaps := domain.ResolveBacklogRunContract(*draft, run.IncludedStoryIDs, "", &input.BacklogRunContract)
	if len(gaps) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "契约还有待补齐的字段", "gaps": gaps})
		return nil
	}
	// 新预约的凭据可能在两次读取之间落链。两本账的游标都一致才允许契约进入排队。
	fact, err := s.Log.Append(r.Context(), run.UnitID, store.FactBacklogRunAdmitted, c.Role.String(),
		store.BacklogRunContractRecord{ID: run.ID, Contract: contract, Opinion: opinion}, store.AppendCondition{
			AfterSeq: len(scope.unitFacts),
			Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogRunGuard},
		})
	if err != nil {
		return writeBacklogRunWriteError(w, err)
	}
	run.Status, run.Gaps, run.DispatchSourceSeq = "queued", nil, fact.Seq
	return s.dispatchBacklogRun(w, r, *run)
}

func (s *Server) recordBacklogRunManual(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in struct {
		TestID   string             `json:"testId"`
		Passed   *bool              `json:"passed"`
		Evidence string             `json:"evidence"`
		Opinion  *backlogRunOpinion `json:"opinion"`
	}
	if err := decodeBacklogRunJSON(w, r, &in, 16<<10); err != nil {
		return err
	}
	opinion, err := normalizeBacklogOpinion((*string)(in.Opinion))
	if err != nil {
		return err
	}
	scope, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if run.Status != "passed" {
		return backlogRunConflict(w, "目标环境通过运行检查后才能登记人工验证")
	}
	if state := s.backlogRunEvidence(scope, nil).validity(run); state.Status != store.BacklogInputsCurrent {
		return backlogRunConflict(w, state.Reason)
	}
	if !slices.Contains(run.ManualTestIDs, in.TestID) || in.Passed == nil || strings.TrimSpace(in.Evidence) == "" {
		return fmt.Errorf("%w：请选择本轮人工用例，并填写验证结论和证据", errBadRequest)
	}
	record := store.BacklogRunManual{ID: run.ID, TestID: in.TestID, Passed: *in.Passed, Evidence: strings.TrimSpace(in.Evidence)}
	payload := struct {
		store.BacklogRunManualRecord
		VersionGuarded bool `json:"versionGuarded"`
	}{store.BacklogRunManualRecord{BacklogRunManual: record, Opinion: opinion}, true}
	fact, err := s.Log.Append(r.Context(), run.UnitID, store.FactBacklogRunManual, c.Role.String(), payload,
		store.AppendCondition{AfterSeq: len(scope.unitFacts),
			Guard: &store.AppendGuard{Ledger: scope.registryLedger, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogRunVersionGuard}})
	if err != nil {
		return writeBacklogRunWriteError(w, err)
	}
	record.At, record.By = fact.At, fact.Actor
	run.Manual[in.TestID] = record
	writeJSON(w, http.StatusOK, backlogRunForView(*run))
	return nil
}

func backlogRunConflict(w http.ResponseWriter, reason string) error {
	writeJSON(w, http.StatusConflict, map[string]string{"error": reason})
	return nil
}

func writeBacklogRunWriteError(w http.ResponseWriter, err error) error {
	switch {
	case errors.Is(err, store.ErrSnapshotChanged):
		return backlogRunConflict(w, "输入或执行状态已变化，请刷新后重试")
	case errors.Is(err, store.ErrGuardCommitUnknown):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法核对执行预约，请使用原请求重试"})
		return nil
	default:
		return err
	}
}
