package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type deliveryMetricSample struct {
	ProjectID    string `json:"projectId"`
	ProjectName  string `json:"projectName"`
	UnitID       string `json:"unitId,omitempty"`
	GenerationID string `json:"generationId,omitempty"`
	RunID        string `json:"runId,omitempty"`
	Status       string `json:"status,omitempty"`
	At           string `json:"at,omitempty"`
	Seq          int    `json:"seq,omitempty"`
	ElapsedMS    *int64 `json:"elapsedMs,omitempty"`
	Ready        *int   `json:"ready,omitempty"`
	Total        int    `json:"total,omitempty"`
	Href         string `json:"href"`
}

type deliveryMetricCount struct {
	Count   int                    `json:"count"`
	Samples []deliveryMetricSample `json:"samples"`
}

type deliveryReadinessMetrics struct {
	Ready   int                    `json:"ready"`
	Total   int                    `json:"total"`
	Samples []deliveryMetricSample `json:"samples"`
}

type deliveryDurationMetrics struct {
	Count     int    `json:"count"`
	AverageMS *int64 `json:"averageMs,omitempty"`
	sum       int64
}

type deliveryAttemptMetrics struct {
	Passed   int                     `json:"passed"`
	Total    int                     `json:"total"`
	Duration deliveryDurationMetrics `json:"duration"`
	Samples  []deliveryMetricSample  `json:"samples"`
}

type deliveryFailureMetrics struct {
	Kind  string `json:"kind"`
	Stage string `json:"stage"`
	Label string `json:"label"`
	deliveryMetricCount
}

type deliveryManualMetrics struct {
	Completed int                    `json:"completed"`
	Passed    int                    `json:"passed"`
	Total     int                    `json:"total"`
	Samples   []deliveryMetricSample `json:"samples"`
}

type deliveryMetricsView struct {
	ProjectCreated deliveryMetricCount      `json:"projectCreated"`
	Inputs         deliveryReadinessMetrics `json:"inputs"`
	Generation     deliveryAttemptMetrics   `json:"generation"`
	Confirmations  deliveryMetricCount      `json:"confirmations"`
	Automatic      deliveryAttemptMetrics   `json:"automatic"`
	Failures       []deliveryFailureMetrics `json:"failures"`
	Manual         deliveryManualMetrics    `json:"manual"`
}

// deliveryMetrics 统计已登记 PBC 的可核对记录。启动时点和终态来自同一次执行的账本，
// 历史自动结果不会因当前容器退出、输入换版或待人工验证而改写。
func (s *Server) deliveryMetrics(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	ctx := r.Context()
	projectFilter := r.URL.Query().Get("project")
	projectFacts, err := s.Log.Load(ctx, projectsLog)
	if err != nil {
		return err
	}
	projectView, err := store.ProjectProjects(projectFacts)
	if err != nil {
		return err
	}
	projects := make(map[string]store.ProjectRow, len(projectView.Projects))
	for _, row := range projectView.Projects {
		projects[row.ID] = row
	}
	if projectFilter != "" {
		if _, ok := projects[projectFilter]; !ok {
			return fmt.Errorf("%w：无法找到该项目", errNotFound)
		}
	}
	registry, ledger, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return err
	}
	var view deliveryMetricsView
	if err := view.countProjectCreations(projectFacts, projects, projectFilter); err != nil {
		return err
	}
	failures := make(map[string]*deliveryFailureMetrics)
	for _, unit := range units.Units {
		project, exists := projects[unit.Proj]
		if !exists || !deliveryProjectMatches(projectFilter, unit.Proj) || unit.Kind != domain.KindPBC.String() {
			continue
		}
		if err := s.countDeliveryUnit(ctx, &view, failures, project, unit, registry, ledger); err != nil {
			return err
		}
	}
	view.limitSamples(failures)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
	return nil
}

// deliveryConfirmationEvidence 回读样本绑定的确认事实，不跟随后来的草稿修订。
func (s *Server) deliveryConfirmationEvidence(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil || seq <= 0 {
		return fmt.Errorf("%w：确认序号无效", errBadRequest)
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.ID != r.PathValue("generationID") || job.RegistrySeq < scope.unit.ScopeStartSeq {
			continue
		}
		for _, entry := range job.Confirmations {
			if entry.Seq == seq {
				writeJSON(w, http.StatusOK, map[string]any{
					"projectId": job.ProjectID, "unitId": job.UnitID, "generationId": job.ID,
					"seq": entry.Seq, "at": entry.At, "by": entry.By, "snapshot": entry.Snapshot,
				})
				return nil
			}
		}
	}
	return fmt.Errorf("%w：该生成任务没有此确认记录", errNotFound)
}

func deliveryProjectMatches(filter, id string) bool { return filter == "" || filter == id }

func (view *deliveryMetricsView) countProjectCreations(facts []store.Fact, projects map[string]store.ProjectRow, filter string) error {
	seen := make(map[string]bool)
	for _, fact := range facts {
		if fact.Type != store.FactProjectCreated || fact.Actor == "seed" {
			continue
		}
		var creation struct{ ID string }
		if err := json.Unmarshal(fact.Payload, &creation); err != nil {
			return err
		}
		project, exists := projects[creation.ID]
		if !exists || seen[creation.ID] || !deliveryProjectMatches(filter, creation.ID) {
			continue
		}
		seen[creation.ID] = true
		view.ProjectCreated.add(deliveryMetricSample{
			ProjectID: project.ID, ProjectName: project.Name, At: fact.At, Seq: fact.Seq,
			Href: "/api/projects/" + url.PathEscape(project.ID) + "/overview",
		})
	}
	return nil
}

func (s *Server) countDeliveryUnit(ctx context.Context, view *deliveryMetricsView, failures map[string]*deliveryFailureMetrics,
	project store.ProjectRow, unit store.Unit, registry []store.Fact, ledger string) error {
	facts := registry
	if unit.ID != unitsLog {
		var err error
		facts, err = s.Log.Load(ctx, unit.ID)
		if err != nil {
			return err
		}
	}
	scope := backlogScope{registryFacts: registry, unitFacts: facts, registryLedger: ledger}
	if err := scope.useRegistration(unit); err != nil {
		return err
	}
	base := deliveryMetricSample{ProjectID: project.ID, ProjectName: project.Name, UnitID: unit.ID}
	unitPath := "/api/projects/" + url.PathEscape(project.ID) + "/units/" + url.PathEscape(unit.ID)
	preflight, _, err := s.evaluateBacklogInputs(scope)
	if err != nil {
		return err
	}
	inputSample := base
	inputSample.Href, inputSample.Total = unitPath+"/backlog-inputs", len(preflight.Inputs)
	var ready int
	for _, input := range preflight.Inputs {
		if input.Status == store.BacklogInputReady {
			ready++
		}
	}
	inputSample.Ready, inputSample.Status = &ready, "incomplete"
	if preflight.Ready {
		inputSample.Status = "ready"
	}
	view.Inputs.Ready += ready
	view.Inputs.Total += inputSample.Total
	view.Inputs.Samples = append(view.Inputs.Samples, inputSample)

	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.RegistrySeq < unit.ScopeStartSeq || job.By == "seed" {
			continue
		}
		sample := base
		sample.GenerationID, sample.At, sample.Status = job.ID, job.At, job.Status
		if job.FinishedSeq > 0 {
			sample.At, sample.Seq = job.FinishedAt, job.FinishedSeq
		}
		sample.Href = unitPath + "/backlog-generations/" + url.PathEscape(job.ID)
		passed := job.Status == store.BacklogGenerationGenerated && job.Draft != nil && len(job.Draft.Stories) > 0
		if job.Status == store.BacklogGenerationGenerated && !passed {
			sample.Status = "empty"
		}
		// 对账补记可能晚于工作流退出。退出时间不明时保留失败计数，耗时不参加平均。
		if job.Status != store.BacklogGenerationFailed || (job.Stage != "" && job.Stage != "workflow") {
			sample.ElapsedMS = view.Generation.Duration.record(job.StartedAt, job.FinishedAt)
		}
		view.Generation.add(sample, passed)
		for _, event := range job.Confirmations {
			confirmation := sample
			confirmation.At, confirmation.Seq, confirmation.Status, confirmation.ElapsedMS = event.At, event.Seq, "confirmed", nil
			confirmation.Href = sample.Href + "/confirmations/" + strconv.Itoa(event.Seq)
			view.Confirmations.add(confirmation)
		}
		if job.Status == store.BacklogGenerationFailed {
			recordDeliveryFailure(failures, "generation", job.Stage, sample)
		}
	}

	runs, err := scope.runs()
	if err != nil {
		return err
	}
	for i := range runs {
		run := &runs[i]
		if run.RegistrySeq >= unit.ScopeStartSeq && run.By != "seed" && run.Status != "clarification" {
			view.countDeliveryRun(failures, base, run)
		}
	}
	return nil
}

func (view *deliveryMetricsView) countDeliveryRun(failures map[string]*deliveryFailureMetrics, sample deliveryMetricSample, run *store.BacklogRun) {
	sample.GenerationID, sample.RunID = run.GenerationID, run.ID
	sample.Status, sample.At = run.Status, run.At
	if run.FinishedSeq > 0 {
		sample.At, sample.Seq = run.FinishedAt, run.FinishedSeq
	}
	sample.Href = backlogRunVerificationURL(run)
	if run.Result != nil && run.Result.Stage != "workflow" {
		sample.ElapsedMS = view.Automatic.Duration.record(run.StartedAt, run.FinishedAt)
	}
	// US-201 的自动通过需要绑定实际提交、镜像及容器，并满足原运行的自动测试与预览判据。
	passed := backlogPreviewReady(run) && run.Result.Stage == "ready" &&
		run.Result.Commit != "" && run.Result.ContainerID != "" &&
		(run.TestReport != nil || len(run.Result.PassedTestIDs) > 0)
	if run.Status == "passed" && !passed {
		sample.Status = "unknown"
	}
	view.Automatic.add(sample, passed)
	if run.Status == "failed" && run.Result != nil {
		recordDeliveryFailure(failures, "automatic", run.Result.Stage, sample)
	}
	if !passed || len(run.ManualTestIDs) == 0 {
		return
	}
	view.Manual.Total++
	manual := summarizeBacklogManual(run)
	reviewed := manual.Total - manual.Pending
	sample.Ready, sample.Total, sample.ElapsedMS = &reviewed, manual.Total, nil
	sample.Status = "pending"
	for _, decision := range run.Manual {
		if decision.Seq > sample.Seq {
			sample.At, sample.Seq = decision.At, decision.Seq
		}
	}
	if manual.Pending == 0 {
		view.Manual.Completed++
		sample.Status = "reviewed-failed"
		if manual.Failed == 0 {
			view.Manual.Passed++
			sample.Status = "reviewed-passed"
		}
	}
	view.Manual.Samples = append(view.Manual.Samples, sample)
}

func recordDeliveryFailure(failures map[string]*deliveryFailureMetrics, kind, stage string, sample deliveryMetricSample) {
	if strings.TrimSpace(stage) == "" {
		stage = "unknown"
	}
	key := kind + "/" + stage
	bucket := failures[key]
	if bucket == nil {
		label := backlogFailureStage(stage)
		if kind == "generation" {
			switch stage {
			case store.BacklogStagePlan:
				label = "生成 Story 与 Task"
			case store.BacklogStageChecks:
				label = "生成验收用例"
			}
		}
		bucket = &deliveryFailureMetrics{Kind: kind, Stage: stage, Label: label}
		failures[key] = bucket
	}
	bucket.add(sample)
}

func (metric *deliveryMetricCount) add(sample deliveryMetricSample) {
	metric.Count++
	metric.Samples = append(metric.Samples, sample)
}

func (metric *deliveryAttemptMetrics) add(sample deliveryMetricSample, passed bool) {
	metric.Total++
	if passed {
		metric.Passed++
	}
	metric.Samples = append(metric.Samples, sample)
}

func (metric *deliveryDurationMetrics) record(started, finished string) *int64 {
	start, startErr := time.Parse(time.RFC3339Nano, started)
	end, endErr := time.Parse(time.RFC3339Nano, finished)
	if startErr != nil || endErr != nil || end.Before(start) {
		return nil
	}
	elapsed := end.Sub(start).Milliseconds()
	metric.Count++
	metric.sum += elapsed
	mean := metric.sum / int64(metric.Count)
	metric.AverageMS = &mean
	return &elapsed
}

func (view *deliveryMetricsView) limitSamples(failures map[string]*deliveryFailureMetrics) {
	view.ProjectCreated.Samples = latestDeliverySamples(view.ProjectCreated.Samples)
	view.Inputs.Samples = latestDeliverySamples(view.Inputs.Samples)
	view.Generation.Samples = latestDeliverySamples(view.Generation.Samples)
	view.Confirmations.Samples = latestDeliverySamples(view.Confirmations.Samples)
	view.Automatic.Samples = latestDeliverySamples(view.Automatic.Samples)
	view.Manual.Samples = latestDeliverySamples(view.Manual.Samples)
	view.Failures = make([]deliveryFailureMetrics, 0, len(failures))
	for _, bucket := range failures {
		bucket.Samples = latestDeliverySamples(bucket.Samples)
		view.Failures = append(view.Failures, *bucket)
	}
	slices.SortFunc(view.Failures, func(a, b deliveryFailureMetrics) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Stage, b.Stage)
	})
}

func latestDeliverySamples(samples []deliveryMetricSample) []deliveryMetricSample {
	const sampleLimit = 30
	if len(samples) == 0 {
		return []deliveryMetricSample{}
	}
	slices.SortFunc(samples, func(a, b deliveryMetricSample) int {
		if a.At != b.At {
			return strings.Compare(b.At, a.At)
		}
		if a.Href != b.Href {
			return strings.Compare(a.Href, b.Href)
		}
		return b.Seq - a.Seq
	})
	return samples[:min(len(samples), sampleLimit)]
}
