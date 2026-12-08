package bff

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

type backlogRunAudit struct {
	RunID           string                    `json:"runId"`
	ProjectID       string                    `json:"projectId"`
	UnitID          string                    `json:"unitId"`
	GenerationID    string                    `json:"generationId"`
	Environment     string                    `json:"environment"`
	ConfirmationSeq int                       `json:"confirmationSeq,omitempty"`
	Snapshot        *store.BacklogSnapshot    `json:"snapshot,omitempty"`
	Timeline        store.BacklogRunTimeline  `json:"timeline"`
	SourceChecks    []backlogAuditSourceCheck `json:"sourceChecks,omitempty"`
	Tests           *backlogReceiptTests      `json:"tests,omitempty"`
	Commit          string                    `json:"commit,omitempty"`
	// EvidenceGates 是这次作业回传的四类证据各自的闸（ISS-06）。
	// 没有提交证据时为空：那时候连「判不了」都无从说起，页面显示「尚无证据」。
	EvidenceGates       []domain.Gate                `json:"evidenceGates,omitempty"`
	ImageDigest         string                       `json:"imageDigest,omitempty"`
	Instance            *backlogAuditRuntimeEvidence `json:"instance,omitempty"`
	HistoricalUnit      bool                         `json:"historicalUnit,omitempty"`
	Retry               *backlogAuditRetry           `json:"retry,omitempty"`
	RuntimeAttempt      string                       `json:"runtimeAttempt,omitempty"`
	RuntimeFailures     []backlogAuditFactRef        `json:"runtimeFailures,omitempty"`
	RuntimeFailureLimit int                          `json:"runtimeFailureLimit,omitempty"`
	Actions             []store.BacklogHumanAction   `json:"actions"`
	ProductionStatus    string                       `json:"productionStatus"`
}

type backlogAuditDraftRow struct {
	UnitID       string `json:"unitId"`
	UnitName     string `json:"unitName"`
	GenerationID string `json:"generationId"`
	LatestAt     string `json:"latestAt"`
}

type backlogDraftAudit struct {
	ProjectID    string                     `json:"projectId"`
	UnitID       string                     `json:"unitId"`
	GenerationID string                     `json:"generationId"`
	Actions      []store.BacklogHumanAction `json:"actions"`
}

type backlogAuditSourceCheck struct {
	Command string `json:"command"`
	Passed  bool   `json:"passed"`
}

type backlogAuditRetry struct {
	ParentRunID string `json:"parentRunId"`
	Stage       string `json:"stage"`
	FailedSeq   int    `json:"failedSeq"`
}

type backlogAuditFactRef struct {
	Seq int    `json:"seq"`
	At  string `json:"at"`
}

type backlogAuditRuntimeEvidence struct {
	ContainerID  string `json:"containerId"`
	HealthStatus int    `json:"healthStatus"`
	RecordedAt   string `json:"recordedAt"`
}

type backlogAuditRunRow struct {
	RunID        string `json:"runId"`
	UnitID       string `json:"unitId"`
	UnitName     string `json:"unitName"`
	GenerationID string `json:"generationId"`
	Environment  string `json:"environment"`
	RequestedAt  string `json:"requestedAt"`
}

func backlogAuditRegistrations(registrations map[int]store.Unit, projectID string) map[string]store.Unit {
	// 账本按单元 ID 保存，索引只需重放一次。输出逐条核对执行锁定时的登记。
	units := make(map[string]store.Unit)
	for _, unit := range registrations {
		if unit.Proj == projectID && unit.Kind == domain.KindPBC.String() && unit.RegistrySeq > units[unit.ID].RegistrySeq {
			units[unit.ID] = unit
		}
	}
	return units
}

func auditRegistration(registrations map[int]store.Unit, seq int, unitID, projectID string) (store.Unit, bool) {
	unit, ok := registrations[seq]
	return unit, ok && unit.ID == unitID && unit.Proj == projectID && unit.Kind == domain.KindPBC.String()
}

func (s *Server) loadBacklogAuditScope(ctx context.Context, unit store.Unit, registry []store.Fact, ledger string) (backlogScope, error) {
	facts := registry
	if unit.ID != unitsLog {
		var err error
		facts, err = s.Log.Load(ctx, unit.ID)
		if err != nil {
			return backlogScope{}, err
		}
	}
	return backlogScope{unit: unit, registryFacts: registry, unitFacts: facts, registryLedger: ledger}, nil
}

func (s *Server) listBacklogAuditRuns(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	ctx := r.Context()
	projectID, runID := r.PathValue("id"), r.URL.Query().Get("runId")
	projects, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(projects.Projects, func(project store.ProjectRow) bool { return project.ID == projectID }) {
		return fmt.Errorf("%w：无法找到该项目", errNotFound)
	}
	registry, ledger, err := s.Log.RegistryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	_, registrations, err := store.ProjectUnitRegistrations(registry)
	if err != nil {
		return err
	}

	rows := []backlogAuditRunRow{}
	drafts := []backlogAuditDraftRow{}
	for _, unit := range backlogAuditRegistrations(registrations, projectID) {
		scope, err := s.loadBacklogAuditScope(ctx, unit, registry, ledger)
		if err != nil {
			return err
		}
		runs, err := scope.runs()
		if err != nil {
			return err
		}
		for i := range runs {
			run := &runs[i]
			registration, ok := auditRegistration(registrations, run.RegistrySeq, run.UnitID, run.ProjectID)
			if !ok || (runID != "" && run.ID != runID) {
				continue
			}
			rows = append(rows, backlogAuditRunRow{run.ID, registration.ID, registration.Name, run.GenerationID, run.Environment, run.At})
		}
		if runID != "" {
			continue
		}
		jobs, err := scope.generations()
		if err != nil {
			return err
		}
		for _, job := range jobs {
			registration, ok := auditRegistration(registrations, job.RegistrySeq, job.UnitID, job.ProjectID)
			if !ok || len(job.HumanActions) == 0 {
				continue
			}
			latest := job.HumanActions[len(job.HumanActions)-1]
			drafts = append(drafts, backlogAuditDraftRow{registration.ID, registration.Name, job.ID, latest.At})
		}
	}
	if runID != "" && len(rows) == 0 {
		return fmt.Errorf("%w：该项目下没有此执行", errNotFound)
	}
	slices.SortFunc(rows, func(a, b backlogAuditRunRow) int {
		return cmp.Or(cmp.Compare(b.RequestedAt, a.RequestedAt), cmp.Compare(a.UnitID, b.UnitID), cmp.Compare(a.RunID, b.RunID))
	})
	slices.SortFunc(drafts, func(a, b backlogAuditDraftRow) int {
		return cmp.Or(cmp.Compare(b.LatestAt, a.LatestAt), cmp.Compare(a.UnitID, b.UnitID), cmp.Compare(a.GenerationID, b.GenerationID))
	})
	const recentLimit = 100
	more := runID == "" && len(rows) > recentLimit
	draftsMore := len(drafts) > recentLimit
	if draftsMore {
		drafts = drafts[:recentLimit]
	}
	if more {
		rows = rows[:recentLimit]
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Runs       []backlogAuditRunRow   `json:"runs"`
		More       bool                   `json:"more"`
		Drafts     []backlogAuditDraftRow `json:"drafts"`
		DraftsMore bool                   `json:"draftsMore"`
	}{rows, more, drafts, draftsMore})
	return nil
}

func (s *Server) readBacklogDraftAudit(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	ctx := r.Context()
	registry, ledger, err := s.Log.RegistryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	_, registrations, err := store.ProjectUnitRegistrations(registry)
	if err != nil {
		return err
	}
	projectID, unitID := r.PathValue("id"), r.PathValue("unitID")
	unit, ok := backlogAuditRegistrations(registrations, projectID)[unitID]
	if !ok {
		return fmt.Errorf("%w：该项目下没有此登记", errNotFound)
	}
	scope, err := s.loadBacklogAuditScope(ctx, unit, registry, ledger)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.ID != r.PathValue("generationID") {
			continue
		}
		if _, ok := auditRegistration(registrations, job.RegistrySeq, job.UnitID, job.ProjectID); !ok {
			break
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, backlogDraftAudit{projectID, unitID, job.ID, auditActionsForView(job.HumanActions)})
		return nil
	}
	return fmt.Errorf("%w：该项目下没有此草稿", errNotFound)
}

func (s *Server) readBacklogRunAudit(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	ctx := r.Context()
	registry, ledger, err := s.Log.RegistryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	units, registrations, err := store.ProjectUnitRegistrations(registry)
	if err != nil {
		return err
	}
	unit, ok := backlogAuditRegistrations(registrations, r.PathValue("id"))[r.PathValue("unitID")]
	if !ok {
		return fmt.Errorf("%w：该项目下没有此登记", errNotFound)
	}
	scope, err := s.loadBacklogAuditScope(ctx, unit, registry, ledger)
	if err != nil {
		return err
	}
	runs, err := scope.runs()
	if err != nil {
		return err
	}
	for i := range runs {
		run := &runs[i]
		if run.ID != r.PathValue("runID") || run.GenerationID != r.PathValue("generationID") {
			continue
		}
		registration, ok := auditRegistration(registrations, run.RegistrySeq, run.UnitID, run.ProjectID)
		if !ok {
			break
		}
		scope.unit = registration
		audit, err := projectBacklogRunAudit(scope, run)
		if err != nil {
			return err
		}
		audit.HistoricalUnit = !slices.ContainsFunc(units.Units, func(current store.Unit) bool {
			return current.ID == registration.ID && current.Proj == registration.Proj &&
				current.Kind == registration.Kind && current.ScopeStartSeq <= registration.RegistrySeq
		})
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, audit)
		return nil
	}
	return fmt.Errorf("%w：该项目下没有此执行", errNotFound)
}

func auditActionsForView(actions []store.BacklogHumanAction) []store.BacklogHumanAction {
	out := append([]store.BacklogHumanAction{}, actions...)
	for i := range out {
		out[i].Opinion = logsafe.Text(out[i].Opinion)
	}
	slices.SortStableFunc(out, func(a, b store.BacklogHumanAction) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}

func projectBacklogRunAudit(scope backlogScope, run *store.BacklogRun) (backlogRunAudit, error) {
	audit := backlogRunAudit{
		RunID: run.ID, ProjectID: run.ProjectID, UnitID: run.UnitID, GenerationID: run.GenerationID,
		Environment: run.Environment, Timeline: run.Timeline(),
		// 执行账本与项目发布账本尚无制品关联凭据，不能从编号或摘要推断部署。
		ProductionStatus: "unknown",
	}
	actions := slices.Clone(run.HumanActions)
	jobs, err := scope.generations()
	if err != nil {
		return audit, err
	}
	for _, job := range jobs {
		if job.ID != run.GenerationID || job.RegistrySeq != run.RegistrySeq {
			continue
		}
		for _, action := range job.HumanActions {
			if action.Seq <= run.ConfirmationSeq {
				actions = append(actions, action)
			}
		}
		break
	}
	audit.Actions = auditActionsForView(actions)
	if run.RetryParentID != "" {
		audit.Retry = &backlogAuditRetry{run.RetryParentID, run.RetryStage, run.RetrySourceSeq}
	}
	audit.RuntimeAttempt = run.RuntimeAttemptID
	if audit.RuntimeAttempt != "" {
		audit.RuntimeFailureLimit = store.BacklogRuntimeFailureLimit
	}
	for _, failure := range run.RuntimeFailures {
		audit.RuntimeFailures = append(audit.RuntimeFailures, backlogAuditFactRef{failure.Seq, failure.At})
	}
	history, err := scope.snapshots()
	if err != nil {
		return audit, err
	}
	for _, snapshot := range history {
		if snapshot.Seq == run.SnapshotSeq && snapshot.Hash == run.SnapshotHash &&
			snapshot.RegistrySeq == run.RegistrySeq && slices.Equal(snapshot.Pins, run.Inputs) {
			audit.Snapshot = &snapshot
			break
		}
	}
	if draft, err := run.ConfirmedDraft(scope.registryLedger, scope.registryFacts, scope.unitFacts); err != nil {
		return audit, err
	} else if draft != nil {
		audit.ConfirmationSeq = run.ConfirmationSeq
	}

	if run.SourceCheck != nil {
		for _, step := range run.SourceCheck.Steps {
			audit.SourceChecks = append(audit.SourceChecks, backlogAuditSourceCheck{step.Command, step.Error == ""})
		}
	}
	if report := run.TestReport; report != nil && report.ExecutedAt != "" {
		audit.Tests = &backlogReceiptTests{
			Passed: report.Passed, Failed: report.Failed, NotRun: report.NotRun, Incomplete: report.Incomplete,
		}
	}
	if commit := run.CommitEvidence; commit != nil {
		audit.Commit = commit.Number
		// 四类证据各自的结论跟着同一份提交证据走（ISS-06）：审计页要能回答
		// 「这次交付到底回了哪些证据、哪一条判不了」。
		audit.EvidenceGates = domain.EvidenceGates(commit.Evidence())
	}
	if build := run.BuildEvidence; build != nil {
		audit.ImageDigest = build.Artifact.ImageDigest
	}
	if result := run.Result; run.Status == "passed" && result != nil && result.PreviewReady &&
		result.RuntimeHealthStatus == http.StatusOK && result.ContainerID != "" && run.FinishedAt != "" &&
		audit.ImageDigest != "" && result.ImageDigest == audit.ImageDigest {
		audit.Instance = &backlogAuditRuntimeEvidence{
			ContainerID: result.ContainerID, HealthStatus: result.RuntimeHealthStatus, RecordedAt: run.FinishedAt,
		}
	}

	for i := range audit.Timeline.Steps {
		step := &audit.Timeline.Steps[i]
		if step.Error != nil {
			// 运行失败可能包含私有网络地址和工具输出。审计只展示并关联类别。
			step.Error = &store.BacklogRunTimelineError{Code: step.Error.Code, Summary: "此节点未通过"}
		}
		// 运行详情兼容早期汇总回执。审计需要单独的节点凭据，历史汇总不足以确认完成。
		switch step.ID {
		case "request":
			step.Actor = run.By
			if audit.Snapshot == nil || audit.ConfirmationSeq == 0 {
				markBacklogAuditUnknown(step, "缺少本轮锁定快照或确认凭据")
			}
		case "commit":
			if audit.Commit != "" {
				step.Evidence = []store.BacklogRunTimelineEvidence{{Kind: "commit", Value: audit.Commit}}
			} else if step.State == "passed" {
				markBacklogAuditUnknown(step, "缺少同轮原子提交凭据")
			}
		case "build":
			if audit.ImageDigest == "" && (step.State == "passed" || step.State == "unknown") {
				markBacklogAuditUnknown(step, "缺少同一提交的镜像构建凭据")
			}
		case "runtime":
			if audit.Instance == nil && step.State == "passed" {
				markBacklogAuditUnknown(step, "缺少同一镜像的实例或健康记录")
			}
		}
	}
	return audit, nil
}

func markBacklogAuditUnknown(step *store.BacklogRunTimelineStep, reason string) {
	step.State = "unknown"
	step.Error = &store.BacklogRunTimelineError{Summary: reason}
	step.Evidence = nil
}
