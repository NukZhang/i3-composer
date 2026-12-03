package store

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactBacklogRunRequested = "backlog.run.requested"
	FactBacklogRunGuard     = "backlog.run.guard"
	FactBacklogRunContract  = "backlog.run.contract.confirmed"
	FactBacklogRunStarted   = "backlog.run.started"
	FactBacklogRunWorkspace = "backlog.run.workspace.generated"
	FactBacklogSourceCheck  = "backlog.run.source.checked"
	FactBacklogRunFinished  = "backlog.run.finished"
	FactBacklogRunManual    = "backlog.run.manual.recorded"
)

type BacklogRunRequest struct {
	ID               string            `json:"id"`
	GenerationID     string            `json:"generationId"`
	ProjectID        string            `json:"projectId"`
	UnitID           string            `json:"unitId"`
	RegistrySeq      int               `json:"registrySeq"`
	ConfirmationSeq  int               `json:"confirmationSeq"`
	SnapshotSeq      int               `json:"snapshotSeq"`
	SnapshotHash     string            `json:"snapshotHash"`
	Inputs           []BacklogInputPin `json:"inputs"`
	Environment      string            `json:"environment"`
	IncludedStoryIDs []string          `json:"includedStoryIds"`
	ExcludedStoryIDs []string          `json:"excludedStoryIds"`
	AutomaticTestIDs []string          `json:"automaticTestIds"`
	ManualTestIDs    []string          `json:"manualTestIds"`
}

type BacklogRunReservation struct {
	BacklogRunRequest
	Contract *domain.BacklogRunContract     `json:"contract,omitempty"`
	Gaps     []domain.BacklogRunContractGap `json:"gaps,omitempty"`
}

type BacklogRunExecution struct {
	ID            string   `json:"id"`
	Stage         string   `json:"stage"`
	Error         string   `json:"error,omitempty"`
	Commit        string   `json:"commit,omitempty"`
	BinaryDigest  string   `json:"binaryDigest,omitempty"`
	PassedTestIDs []string `json:"passedTestIds,omitempty"`
	ImageDigest   string   `json:"imageDigest,omitempty"`
	ContainerID   string   `json:"containerId,omitempty"`
	PreviewReady  bool     `json:"previewReady"`
}

type BacklogRunManual struct {
	ID       string `json:"id"`
	TestID   string `json:"testId"`
	Passed   bool   `json:"passed"`
	Evidence string `json:"evidence"`
	By       string `json:"by,omitempty"`
	At       string `json:"at,omitempty"`
}

type BacklogRunWorkspace struct {
	Digest    string `json:"digest"`
	Generator string `json:"generator"`
}

type BacklogRunWorkspaceRecord struct {
	ID string `json:"id"`
	BacklogRunWorkspace
}

type BacklogSourceCheck struct {
	Command string `json:"command"`
	Error   string `json:"error,omitempty"`
}

type BacklogSourceReport struct {
	WorkspaceDigest string               `json:"workspaceDigest"`
	Steps           []BacklogSourceCheck `json:"steps"`
}

func (r BacklogSourceReport) Passed() bool {
	commands := [...]string{"list", "vet", "build"}
	if len(r.Steps) != len(commands) {
		return false
	}
	for i, step := range r.Steps {
		if step.Command != commands[i] || step.Error != "" {
			return false
		}
	}
	return true
}

type BacklogSourceReportRecord struct {
	ID string `json:"id"`
	BacklogSourceReport
}

type BacklogRun struct {
	BacklogRunRequest
	Status        string                         `json:"status"`
	By            string                         `json:"by"`
	At            string                         `json:"at"`
	Gaps          []domain.BacklogRunContractGap `json:"gaps,omitempty"`
	Workspace     *BacklogRunWorkspace           `json:"workspace,omitempty"`
	SourceCheck   *BacklogSourceReport           `json:"sourceCheck,omitempty"`
	Result        *BacklogRunExecution           `json:"result,omitempty"`
	Manual        map[string]BacklogRunManual    `json:"manual"`
	Contract      *domain.BacklogRunContract     `json:"-"`
	PreviewTarget string                         `json:"-"`
}

type BacklogRunContractRecord struct {
	ID       string                    `json:"id"`
	Contract domain.BacklogRunContract `json:"contract"`
}

type BacklogRunResultRecord struct {
	BacklogRunExecution
	PreviewTarget string `json:"previewTarget,omitempty"`
}

// ProjectBacklogRuns 只投影两本账都已接受的执行预约。后续改版不影响已预约的版本。
func ProjectBacklogRuns(project, unit, registryLog string, registryFacts, facts []Fact) ([]BacklogRun, error) {
	guards, err := backlogAppendProofs(unit, registryLog, FactBacklogRunGuard, registryFacts, facts)
	if err != nil {
		return nil, err
	}
	runs := []BacklogRun{}
	index := make(map[string]int)
	for _, fact := range facts {
		if fact.Type == FactBacklogRunRequested {
			// 凭据表按 {Seq, Hash} 建键（#161 起不再把 Ledger 放进键里）：序号会跨账本重复，
			// 但内容哈希不会，Seq+Hash 足以唯一确定一条凭据，与 inputs/generations/tasks 同一把钥匙。
			if unit != registryLog && !guards[AppendProof{Seq: fact.Seq, Hash: fact.Hash}] {
				continue
			}
			var in BacklogRunReservation
			if err := json.Unmarshal(fact.Payload, &in); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			if _, exists := index[in.ID]; exists || in.ID == "" || in.ProjectID != project || in.UnitID != unit {
				continue
			}
			status := "clarification"
			if in.Contract != nil && len(in.Gaps) == 0 {
				status = "queued"
			}
			index[in.ID] = len(runs)
			runs = append(runs, BacklogRun{
				BacklogRunRequest: in.BacklogRunRequest, Status: status, By: fact.Actor, At: fact.At,
				Contract: in.Contract, Gaps: in.Gaps, Manual: make(map[string]BacklogRunManual),
			})
			continue
		}
		switch fact.Type {
		case FactBacklogRunContract, FactBacklogRunStarted, FactBacklogRunWorkspace, FactBacklogSourceCheck, FactBacklogRunFinished, FactBacklogRunManual:
		default:
			continue
		}
		var key struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(fact.Payload, &key); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
		i, exists := index[key.ID]
		if !exists {
			continue
		}
		if err := runs[i].apply(fact); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
	}
	slices.Reverse(runs)
	return runs, nil
}

func (run *BacklogRun) apply(fact Fact) error {
	switch fact.Type {
	case FactBacklogRunContract:
		if run.Status != "clarification" {
			return nil
		}
		var event BacklogRunContractRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		run.Contract, run.Gaps, run.Status = &event.Contract, nil, "queued"
	case FactBacklogRunStarted:
		if run.Status == "queued" {
			run.Status = "running"
		}
	case FactBacklogRunWorkspace:
		if run.Status != "running" || run.Workspace != nil {
			return nil
		}
		var event BacklogRunWorkspaceRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		if event.Digest != "" && event.Generator != "" {
			run.Workspace = &event.BacklogRunWorkspace
		}
	case FactBacklogSourceCheck:
		if run.Status != "running" || run.Workspace == nil || run.SourceCheck != nil {
			return nil
		}
		var event BacklogSourceReportRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		if event.WorkspaceDigest == run.Workspace.Digest {
			run.SourceCheck = &event.BacklogSourceReport
		}
	case FactBacklogRunFinished:
		if run.Status != "running" && run.Status != "queued" {
			return nil
		}
		var result BacklogRunResultRecord
		if err := json.Unmarshal(fact.Payload, &result); err != nil {
			return err
		}
		if run.Status == "queued" && result.Stage != "workflow" {
			return nil
		}
		run.Result = &result.BacklogRunExecution
		run.Status = "failed"
		if result.Error == "" && result.PreviewReady && result.PreviewTarget != "" && result.ImageDigest != "" {
			run.Status, run.PreviewTarget = "passed", result.PreviewTarget
		}
	case FactBacklogRunManual:
		if run.Status != "passed" {
			return nil
		}
		var result BacklogRunManual
		if err := json.Unmarshal(fact.Payload, &result); err != nil {
			return err
		}
		if slices.Contains(run.ManualTestIDs, result.TestID) {
			result.At, result.By = fact.At, fact.Actor
			run.Manual[result.TestID] = result
		}
	}
	return nil
}
