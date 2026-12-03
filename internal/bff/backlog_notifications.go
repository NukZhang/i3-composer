package bff

import (
	"net/url"
	"slices"

	"github.com/zhangkun/i3-composer/internal/store"
)

type backlogReceipt struct {
	RunID                    string               `json:"runId"`
	Status                   string               `json:"status"`
	GenerationID             string               `json:"generationId"`
	ConfirmationSeq          int                  `json:"confirmationSeq"`
	WorkspaceDigest          string               `json:"workspaceDigest,omitempty"`
	Commit                   string               `json:"commit,omitempty"`
	ImageDigest              string               `json:"imageDigest,omitempty"`
	Environment              string               `json:"environment"`
	ContainerID              string               `json:"containerId,omitempty"`
	PreviewURL               string               `json:"previewURL,omitempty"`
	RecordedAcceptancePassed int                  `json:"recordedAcceptancePassed,omitempty"`
	Tests                    *backlogReceiptTests `json:"tests,omitempty"`
	Manual                   backlogManualSummary `json:"manual"`
	FailureStage             string               `json:"failureStage,omitempty"`
	Validity                 backlogRunValidity   `json:"validity"`
}

type backlogReceiptTests struct {
	Passed     int `json:"passed"`
	Failed     int `json:"failed"`
	NotRun     int `json:"notRun"`
	Incomplete int `json:"incomplete"`
}

type backlogManualSummary struct {
	Total   int `json:"total"`
	Pending int `json:"pending"`
	Failed  int `json:"failed"`
}

func summarizeBacklogManual(run *store.BacklogRun) backlogManualSummary {
	summary := backlogManualSummary{Total: len(run.ManualTestIDs)}
	for _, id := range run.ManualTestIDs {
		result, exists := run.Manual[id]
		if !exists {
			summary.Pending++
		} else if !result.Passed {
			summary.Failed++
		}
	}
	return summary
}

type backlogReceiptProjection struct {
	scope    backlogScope
	runs     []store.BacklogRun
	evidence *backlogRunEvidence
}

func appendBacklogReceipts(out []notification, unit store.Unit, registry, facts []store.Fact) ([]notification, error) {
	if !slices.ContainsFunc(facts, func(f store.Fact) bool { return f.Type == store.FactBacklogRunFinished }) {
		return out, nil
	}
	runs, err := store.ProjectBacklogRuns(unit.Proj, unit.ID, unitsLog, registry, facts)
	if err != nil {
		return nil, err
	}
	projection := &backlogReceiptProjection{
		scope: backlogScope{unit: unit, registryFacts: registry, unitFacts: facts, registryLedger: unitsLog},
		runs:  runs,
	}
	for i := range runs {
		run := &runs[i]
		if run.Result == nil || run.RegistrySeq < unit.ScopeStartSeq {
			continue
		}
		out = append(out, notification{
			ID: "backlog/" + url.PathEscape(run.ProjectID) + "/" + url.PathEscape(run.UnitID) + "/" + url.PathEscape(run.ID),
			At: run.FinishedAt, Type: store.FactBacklogRunFinished, Unit: unit.ID, seq: run.FinishedSeq,
			backlogRun: run, backlogProjection: projection,
		})
	}
	return out, nil
}

func (s *Server) completeBacklogReceipt(note *notification) error {
	run, projection := note.backlogRun, note.backlogProjection
	if projection.evidence == nil {
		if err := projection.scope.useRegistration(projection.scope.unit); err != nil {
			return err
		}
		evidence := s.backlogRunEvidence(projection.scope, projection.runs)
		projection.evidence = &evidence
	}
	validity := projection.evidence.validity(run)
	receipt := &backlogReceipt{
		RunID: run.ID, Status: run.Status, GenerationID: run.GenerationID, ConfirmationSeq: run.ConfirmationSeq,
		Commit: run.Result.Commit, ImageDigest: run.Result.ImageDigest, Environment: run.Environment,
		ContainerID: run.Result.ContainerID, Manual: summarizeBacklogManual(run), Validity: validity,
	}
	if run.Workspace != nil {
		receipt.WorkspaceDigest = run.Workspace.Digest
	}
	if report := run.TestReport; report != nil && report.ExecutedAt != "" {
		receipt.Tests = &backlogReceiptTests{Passed: report.Passed, Failed: report.Failed, NotRun: report.NotRun, Incomplete: report.Incomplete}
	} else {
		// 早期执行只记录单条验收标识，不能从它推断整套测试的统计。
		for _, id := range run.AutomaticTestIDs {
			if slices.Contains(run.Result.PassedTestIDs, id) {
				receipt.RecordedAcceptancePassed++
			}
		}
	}
	label := "Backlog 自动执行通过"
	if validity.Status == store.BacklogInputsChanged {
		label = "Backlog 历史执行"
	} else if validity.Status == store.BacklogInputsUnknown {
		label = "Backlog 执行回执"
	}
	if run.Status == "failed" {
		receipt.FailureStage = backlogFailureStage(run.Result.Stage)
		label = "Backlog 自动执行失败"
	}
	if backlogPreviewReady(run) {
		receipt.PreviewURL = "/api/projects/" + url.PathEscape(run.ProjectID) + "/units/" + url.PathEscape(run.UnitID) +
			"/backlog-generations/" + url.PathEscape(run.GenerationID) + "/runs/" + url.PathEscape(run.ID) + "/preview"
	}
	note.Text = projection.scope.unit.Name + " · " + label
	note.Href = backlogRunVerificationURL(run)
	note.Receipt = receipt
	return nil
}

func backlogRunVerificationURL(run *store.BacklogRun) string {
	query := url.Values{
		"backlogProject": {run.ProjectID}, "backlogUnit": {run.UnitID},
		"backlogGeneration": {run.GenerationID}, "backlogRun": {run.ID},
	}
	return "/?" + query.Encode()
}

func backlogFailureStage(stage string) string {
	switch stage {
	case "generate":
		return "生成代码工作区"
	case "check":
		return "源码检查"
	case "tests":
		return "自动测试"
	case "commit":
		return "提交制品"
	case "build":
		return "构建服务"
	case "runtime":
		return "启动与健康检查"
	case "workflow":
		return "工作流执行"
	default:
		return "判不了"
	}
}
