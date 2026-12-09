package store

import (
	"maps"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type BacklogRunRetryRecord struct {
	ID                  string `json:"id"`
	ParentRunID         string `json:"parentRunId"`
	PreviousFinishedSeq int    `json:"previousFinishedSeq"`
	Stage               string `json:"stage"`
	UnavailableDigest   string `json:"unavailableDigest,omitempty"`
	Opinion             string `json:"opinion,omitempty"`
}

type BacklogRunRetryPlan struct {
	Stage    string   `json:"stage"`
	Retained []string `json:"retained"`
}

var backlogRetryPrefix = [...]string{"generate", "check", "tests", "commit"}

// RetryPlan 从第一个缺少可信证据的节点继续。当前输入是否仍可执行由写入门禁核对。
func (run BacklogRun) RetryPlan() *BacklogRunRetryPlan {
	result := run.Result
	if run.Status != "failed" || run.FinishedSeq < 1 || run.RetryRunID != "" || run.RuntimeAttemptID != "" ||
		run.Contract == nil || len(run.Gaps) != 0 || result == nil || result.PreviewReady ||
		run.PreviewTarget != "" || result.ImageDigest != "" || result.ContainerID != "" || run.BuildEvidence != nil ||
		len(run.TaskErrors()) != 0 {
		return nil
	}
	if result.Stage == "workflow" {
		if result.Error == "" {
			return nil
		}
	} else if result.Stage != "build" && !slices.Contains(backlogRetryPrefix[:], result.Stage) {
		return nil
	}

	// 旧版的二进制摘要不能代替已接受的镜像。重试子执行始终重新构建。
	plan := &BacklogRunRetryPlan{Stage: "build", Retained: []string{}}
	for _, stage := range backlogRetryPrefix {
		if !run.hasStageRetryEvidence(stage) {
			plan.Stage = stage
			return plan
		}
		plan.Retained = append(plan.Retained, stage)
	}
	return plan
}

func (run BacklogRun) retryPlanForRecord(retry BacklogRunRetryRecord) *BacklogRunRetryPlan {
	plan := run.RetryPlan()
	if plan == nil || retry.UnavailableDigest == "" {
		return plan
	}
	index := slices.Index(plan.Retained, retry.Stage)
	if index < 0 {
		return nil
	}
	var digest string
	switch retry.Stage {
	case "generate":
		digest = run.Workspace.Digest
	case "tests":
		digest = run.TestReport.LogDigest
	case "commit":
		digest = run.CommitEvidence.Artifact.BundleDigest
	default:
		return nil
	}
	// 只有原计划已接受且摘要吻合的制品可以触发回退，下游证据随之失效。
	if digest != retry.UnavailableDigest {
		return nil
	}
	return &BacklogRunRetryPlan{Stage: retry.Stage, Retained: plan.Retained[:index]}
}

func (run BacklogRun) hasStageRetryEvidence(stage string) bool {
	if !run.StagePassed(stage) {
		return false
	}
	switch stage {
	case "generate":
		return run.Workspace != nil && backlogCommitDigest.MatchString(run.Workspace.Digest) &&
			strings.TrimSpace(run.Workspace.Generator) != ""
	case "check":
		return run.SourceCheck != nil && run.SourceCheck.WorkspaceDigest == run.Workspace.Digest && run.SourceCheck.Passed()
	case "tests":
		return run.TestReport != nil && run.TestReport.WorkspaceDigest == run.Workspace.Digest &&
			run.TestReport.GenerationID == run.GenerationID && run.TestReport.ConfirmationSeq == run.ConfirmationSeq &&
			backlogCommitDigest.MatchString(run.TestReport.TestCodeDigest) && backlogCommitDigest.MatchString(run.TestReport.LogDigest) &&
			run.AcceptsTestReport(*run.TestReport)
	case "commit":
		commit := run.CommitEvidence
		return commit != nil && run.CommitSeq > 0 && backlogCommitDigest.MatchString(commit.Artifact.BundleDigest) &&
			run.StageEvidence("commit") == commit.Artifact.BundleDigest && run.Workspace.Digest == commit.WorkspaceDigest &&
			run.SnapshotSeq == commit.SnapshotSeq && run.SnapshotHash == commit.SnapshotHash &&
			run.ConfirmationSeq == commit.ConfirmationSeq &&
			(run.Result.Commit == "" || run.Result.Commit == commit.Artifact.BundleDigest)
	}
	return false
}

func (run BacklogRun) backlogRetrySlotAvailable(runs []BacklogRun) bool {
	return !slices.ContainsFunc(runs, func(other BacklogRun) bool {
		if other.Status == "running" {
			return true
		}
		// 已过期的旧排队预约不能执行，不占用当前确认版本的重试入口。
		return other.Status == "queued" && (other.RegistrySeq > run.RegistrySeq ||
			(other.RegistrySeq == run.RegistrySeq && other.ConfirmationSeq >= run.ConfirmationSeq))
	})
}

func (run BacklogRun) stageRetryChild(fact Fact, retry BacklogRunRetryRecord, plan BacklogRunRetryPlan) BacklogRun {
	request := run.BacklogRunRequest
	request.ID = retry.ID
	request.Inputs = slices.Clone(request.Inputs)
	request.IncludedStoryIDs = slices.Clone(request.IncludedStoryIDs)
	request.ExcludedStoryIDs = slices.Clone(request.ExcludedStoryIDs)
	request.AutomaticTestIDs = slices.Clone(request.AutomaticTestIDs)
	request.ManualTestIDs = slices.Clone(request.ManualTestIDs)
	task := *request.TaskContract
	task.SuccessCriteria = slices.Clone(task.SuccessCriteria)
	request.TaskContract = &task
	child := BacklogRun{
		BacklogRunRequest: request, Status: "queued", By: fact.Actor, At: fact.At,
		Contract: cloneBacklogRetryContract(*run.Contract), Manual: make(map[string]BacklogRunManual),
		RetryParentID: run.ID, RetryStage: plan.Stage, RetrySourceSeq: retry.PreviousFinishedSeq,
		DispatchSourceSeq: fact.Seq,
	}
	child.recordStage(fact, "request", "passed")
	for _, stage := range plan.Retained {
		step := run.timelineSteps[stage]
		step.Evidence = slices.Clone(step.Evidence)
		child.timelineSteps[stage] = step
		switch stage {
		case "generate":
			workspace := *run.Workspace
			child.Workspace = &workspace
		case "check":
			check := *run.SourceCheck
			check.Steps = slices.Clone(check.Steps)
			child.SourceCheck = &check
			child.checkInherited = true
		case "tests":
			report := *run.TestReport
			report.Cases = slices.Clone(report.Cases)
			child.TestReport = &report
			child.testsInherited = true
		case "commit":
			// 保留原事实的执行号、父树和序号，子执行只引用原提交。
			commit := *run.CommitEvidence
			// 子执行可引用原提交继续构建，原作业的命令和工作区不能算成子执行证据。
			commit.Artifact.Commands = nil
			commit.Artifact.WorktreeBaseSHA = ""
			commit.Inputs = slices.Clone(commit.Inputs)
			commit.Artifact.Files = slices.Clone(commit.Artifact.Files)
			commit.Changes = slices.Clone(commit.Changes)
			child.CommitEvidence, child.CommitSeq = &commit, run.CommitSeq
		}
	}
	return child
}

func cloneBacklogRetryContract(contract domain.BacklogRunContract) *domain.BacklogRunContract {
	contract.Stories = slices.Clone(contract.Stories)
	for i := range contract.Stories {
		contract.Stories[i].Actions = slices.Clone(contract.Stories[i].Actions)
	}
	contract.Spec.Fields = slices.Clone(contract.Spec.Fields)
	for i := range contract.Spec.Fields {
		field := &contract.Spec.Fields[i]
		field.Values = slices.Clone(field.Values)
		if field.Required != nil {
			required := *field.Required
			field.Required = &required
		}
	}
	contract.Spec.Scenarios = slices.Clone(contract.Spec.Scenarios)
	for i := range contract.Spec.Scenarios {
		scenario := &contract.Spec.Scenarios[i]
		scenario.Input = maps.Clone(scenario.Input)
		if scenario.LookupExisting != nil {
			existing := *scenario.LookupExisting
			scenario.LookupExisting = &existing
		}
	}
	return &contract
}
