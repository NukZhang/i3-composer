package store

import (
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactBacklogRunRequested     = "backlog.run.requested"
	FactBacklogRunGuard         = "backlog.run.guard"
	FactBacklogRunVersionGuard  = "backlog.run.version.guard"
	FactBacklogRunContract      = "backlog.run.contract.confirmed"
	FactBacklogRunAdmitted      = "backlog.run.contract.admitted"
	FactBacklogRunStarted       = "backlog.run.started"
	FactBacklogRunWorkspace     = "backlog.run.workspace.generated"
	FactBacklogSourceCheck      = "backlog.run.source.checked"
	FactBacklogTestReport       = "backlog.run.tests.completed"
	FactBacklogRunFinished      = "backlog.run.finished"
	FactBacklogRunRetry         = "backlog.run.retry.requested"
	FactBacklogRunRuntimeRetry  = "backlog.run.runtime.retry.requested"
	FactBacklogRunDispatchRetry = "backlog.run.dispatch.retry.requested"
	FactBacklogRunManual        = "backlog.run.manual.recorded"
)

type BacklogRunRequest struct {
	ID                  string               `json:"id"`
	GenerationID        string               `json:"generationId"`
	ProjectID           string               `json:"projectId"`
	UnitID              string               `json:"unitId"`
	RegistrySeq         int                  `json:"registrySeq"`
	ConfirmationSeq     int                  `json:"confirmationSeq"`
	SnapshotSeq         int                  `json:"snapshotSeq"`
	SnapshotHash        string               `json:"snapshotHash"`
	Inputs              []BacklogInputPin    `json:"inputs"`
	Environment         string               `json:"environment"`
	IncludedStoryIDs    []string             `json:"includedStoryIds"`
	ExcludedStoryIDs    []string             `json:"excludedStoryIds"`
	AutomaticTestIDs    []string             `json:"automaticTestIds"`
	ManualTestIDs       []string             `json:"manualTestIds"`
	TaskContract        *BacklogTaskContract `json:"taskContract,omitempty"`
	TaskContractVersion int                  `json:"taskContractVersion,omitempty"`
}

type BacklogRunReservation struct {
	BacklogRunRequest
	Contract *domain.BacklogRunContract     `json:"contract,omitempty"`
	Gaps     []domain.BacklogRunContractGap `json:"gaps,omitempty"`
}

type BacklogRunExecution struct {
	ID                  string   `json:"id"`
	Stage               string   `json:"stage"`
	Error               string   `json:"error,omitempty"`
	Commit              string   `json:"commit,omitempty"`
	AtomicCommit        string   `json:"atomicCommit,omitempty"`
	BuiltImage          string   `json:"builtImage,omitempty"`
	BinaryDigest        string   `json:"binaryDigest,omitempty"`
	PassedTestIDs       []string `json:"passedTestIds,omitempty"`
	ImageDigest         string   `json:"imageDigest,omitempty"`
	ContainerID         string   `json:"containerId,omitempty"`
	PreviewReady        bool     `json:"previewReady"`
	RuntimeHealthStatus int      `json:"runtimeHealthStatus,omitempty"`
}

type BacklogRunManual struct {
	ID       string `json:"id"`
	TestID   string `json:"testId"`
	Passed   bool   `json:"passed"`
	Evidence string `json:"evidence"`
	By       string `json:"by,omitempty"`
	At       string `json:"at,omitempty"`
	Seq      int    `json:"-"`
}

type BacklogRunManualRecord struct {
	BacklogRunManual
	Opinion string `json:"opinion,omitempty"`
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
	// 一个步骤可以启动多条命令。源码检查通过仍由步骤结论决定，旧事实的空清单保持为空。
	Commands []BacklogCommand `json:"commands,omitempty"`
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

type BacklogTestCase struct {
	Package      string `json:"package,omitempty"`
	Name         string `json:"name"`
	TestID       string `json:"testId,omitempty"`
	Status       string `json:"status"`
	ExpectedHTTP int    `json:"expectedHttp,omitempty"`
	Actual       string `json:"actual,omitempty"`
	LogLine      int    `json:"logLine,omitempty"`
}

type BacklogTestReport struct {
	WorkspaceDigest string `json:"workspaceDigest"`
	GenerationID    string `json:"generationId"`
	ConfirmationSeq int    `json:"confirmationSeq"`
	TestCodeDigest  string `json:"testCodeDigest,omitempty"`
	ExecutedAt      string `json:"executedAt,omitempty"`
	// TestCommand 是这次测试真正执行的命令串（沙箱内）或本机夹具的命令行。
	//
	// 为什么要记：ISS-06 要求「跑了哪些命令」可查，而测试阶段恰恰是最需要
	// 核对的那一步——只看「通过 2 条」回答不了跑的是 go test 还是别的东西。
	// 旧账本没有这一项，解码为空；缺就是缺，读取端标判不了，不回填（宪法 II）。
	TestCommand        string            `json:"testCommand,omitempty"`
	TestCommandOutcome string            `json:"testCommandOutcome,omitempty"`
	LogDigest          string            `json:"logDigest,omitempty"`
	LogTruncated       bool              `json:"logTruncated,omitempty"`
	Error              string            `json:"error,omitempty"`
	Passed             int               `json:"passed"`
	Failed             int               `json:"failed"`
	NotRun             int               `json:"notRun"`
	Incomplete         int               `json:"incomplete,omitempty"`
	Manual             int               `json:"manual"`
	Cases              []BacklogTestCase `json:"cases,omitempty"`
}

func (r BacklogTestReport) Successful() bool {
	return r.Error == "" && r.ExecutedAt != "" && r.TestCodeDigest != "" && r.LogDigest != "" &&
		r.Passed > 0 && r.Passed == len(r.Cases) && r.Failed == 0 && r.NotRun == 0 && r.Incomplete == 0
}

type BacklogTestReportRecord struct {
	ID string `json:"id"`
	BacklogTestReport
	Worktree *backlogWorktreeEvidence `json:"worktree,omitempty"`
}

type BacklogRun struct {
	BacklogRunRequest
	Status              string                         `json:"status"`
	By                  string                         `json:"by"`
	At                  string                         `json:"at"`
	Gaps                []domain.BacklogRunContractGap `json:"gaps,omitempty"`
	Workspace           *BacklogRunWorkspace           `json:"workspace,omitempty"`
	SourceCheck         *BacklogSourceReport           `json:"sourceCheck,omitempty"`
	TestReport          *BacklogTestReport             `json:"testReport,omitempty"`
	Result              *BacklogRunExecution           `json:"result,omitempty"`
	Manual              map[string]BacklogRunManual    `json:"manual"`
	Contract            *domain.BacklogRunContract     `json:"-"`
	PreviewTarget       string                         `json:"-"`
	StartedAt           string                         `json:"-"`
	FinishedAt          string                         `json:"-"`
	FinishedSeq         int                            `json:"-"`
	RetryParentID       string                         `json:"-"`
	RetryStage          string                         `json:"-"`
	RetryRunID          string                         `json:"-"`
	RetrySourceSeq      int                            `json:"-"`
	RuntimeAttemptID    string                         `json:"-"`
	RuntimeRetryFromSeq int                            `json:"-"`
	RuntimeFailures     []BacklogRuntimeFailure        `json:"-"`
	BuildEvidence       *BacklogRunBuild               `json:"-"`
	CommitEvidence      *BacklogRunCommit              `json:"-"`
	CommitSeq           int                            `json:"-"`
	HumanActions        []BacklogHumanAction           `json:"-"`
	DispatchSourceSeq   int                            `json:"dispatchSourceSeq,omitempty"`
	DispatchRetrySeq    int                            `json:"-"`

	finishedBy                string
	finishedWithPreviewTarget bool
	timelineSteps             map[string]BacklogRunTimelineStep
	worktreeEvidence          *backlogWorktreeEvidence
	checkInherited            bool
	testsInherited            bool
}

type BacklogRunContractRecord struct {
	ID       string                    `json:"id"`
	Contract domain.BacklogRunContract `json:"contract"`
	Opinion  string                    `json:"opinion,omitempty"`
}

type BacklogRunDispatchRetryRecord struct {
	ID               string `json:"id"`
	SourceSeq        int    `json:"sourceSeq"`
	RuntimeAttemptID string `json:"runtimeAttemptId,omitempty"`
	Opinion          string `json:"opinion"`
}

type BacklogRunResultRecord struct {
	BacklogRunExecution
	PreviewTarget    string `json:"previewTarget,omitempty"`
	RuntimeAttemptID string `json:"runtimeAttemptId,omitempty"`
}

// ProjectBacklogRuns 只投影两本账都已接受的执行预约。后续改版不影响已预约的版本。
func ProjectBacklogRuns(project, unit, registryLog string, registryFacts, facts []Fact) ([]BacklogRun, error) {
	guards, err := backlogAppendProofs(unit, registryLog, FactBacklogRunGuard, registryFacts, facts)
	if err != nil {
		return nil, err
	}
	versionProofs, err := backlogAppendProofs(unit, registryLog, FactBacklogRunVersionGuard, registryFacts, facts)
	if err != nil {
		return nil, err
	}
	runs := []BacklogRun{}
	index := make(map[string]int)
	commitBases := make(map[int]BacklogCommitBaseline)
	type retryKey struct{ runID, attemptID string }
	retries := make(map[retryKey]bool)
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
				DispatchSourceSeq: fact.Seq,
			})
			if status == "queued" {
				runs[len(runs)-1].recordStage(fact, "request", "passed")
			}
			continue
		}
		switch fact.Type {
		case FactBacklogRunRetry:
			if !hasBacklogGuard(versionProofs, fact) {
				continue
			}
			var retry BacklogRunRetryRecord
			if err := json.Unmarshal(fact.Payload, &retry); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			parentIndex, found := index[retry.ParentRunID]
			if _, used := index[retry.ID]; !found || used || retry.ID == "" {
				continue
			}
			parent := &runs[parentIndex]
			plan := parent.retryPlanForRecord(retry)
			if plan == nil || retry.Stage != plan.Stage || retry.PreviousFinishedSeq != parent.FinishedSeq ||
				!parent.backlogRetrySlotAvailable(runs) {
				continue
			}
			child := parent.stageRetryChild(fact, retry, *plan)
			action := NewBacklogHumanAction(fact, "run.retried", retry.Opinion,
				parent.ID+" "+BacklogVersionSeq(retry.PreviousFinishedSeq), child.ID, retry.Stage)
			parent.HumanActions = append(parent.HumanActions, action)
			child.HumanActions = append(child.HumanActions, action)
			parent.RetryRunID = child.ID
			index[child.ID] = len(runs)
			runs = append(runs, child)
			continue
		case FactBacklogRunAdmitted:
			// 新的契约确认也参与跨账本 CAS。任何半提交都不能占用执行器。
			if !hasBacklogGuard(guards, fact) {
				continue
			}
		case FactBacklogRunContract, FactBacklogRunStarted, FactBacklogRunWorkspace, FactBacklogSourceCheck, FactBacklogTestReport, FactBacklogRunFinished, FactBacklogRunManual, FactBacklogRunStage, FactBacklogRunCommitted, FactBacklogRunImageBuilt, FactBacklogRunRuntimeRetry, FactBacklogRunDispatchRetry:
		default:
			continue
		}
		var key struct {
			ID               string `json:"id"`
			VersionGuarded   bool   `json:"versionGuarded"`
			RuntimeAttemptID string `json:"runtimeAttemptId"`
		}
		if err := json.Unmarshal(fact.Payload, &key); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
		if (key.VersionGuarded || fact.Type == FactBacklogRunCommitted || fact.Type == FactBacklogRunImageBuilt ||
			fact.Type == FactBacklogRunRuntimeRetry || fact.Type == FactBacklogRunDispatchRetry ||
			(fact.Type == FactBacklogRunStage && key.RuntimeAttemptID != "")) &&
			!hasBacklogGuard(versionProofs, fact) {
			continue
		}
		i, exists := index[key.ID]
		if !exists {
			continue
		}
		run := &runs[i]
		switch fact.Type {
		case FactBacklogRunCommitted:
			if err := run.applyCommit(fact, commitBases[run.RegistrySeq]); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
		case FactBacklogRunRuntimeRetry:
			var retry BacklogRuntimeRetryRecord
			if err := json.Unmarshal(fact.Payload, &retry); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			attempt := retryKey{run.ID, retry.AttemptID}
			if retries[attempt] || !run.canApplyRuntimeRetry(retry, runs) {
				continue
			}
			run.queueRuntimeRetry(fact, retry)
			retries[attempt] = true
		default:
			if err := run.apply(fact); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
		}
		if run.CommitSeq == fact.Seq {
			commitBases[run.RegistrySeq] = run.commitBaseline()
		}
	}
	slices.Reverse(runs)
	return runs, nil
}

func (run *BacklogRun) applyCommit(fact Fact, base BacklogCommitBaseline) error {
	if run.CommitEvidence != nil || run.StagePassed("commit") {
		return nil
	}
	var recorded BacklogRunCommit
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return err
	}
	if recorded.EvidenceVersion != 0 && recorded.EvidenceVersion != backlogCommitEvidenceVersion {
		return nil
	}
	expected, err := newBacklogRunCommit(*run, base, recorded.Artifact, recorded.EvidenceVersion)
	expected.VersionGuarded = recorded.VersionGuarded
	if err != nil || !reflect.DeepEqual(recorded, expected) {
		return nil
	}
	if recorded.EvidenceVersion == 0 {
		// 旧提交仍保留树、测试与序号。未经领取的 SHA 或与报告不一致的命令不进入投影。
		recorded.Artifact.WorktreeBaseSHA = ""
		if !slices.Equal(recorded.Artifact.Commands, run.commitCommands(true)) {
			recorded.Artifact.Commands = nil
		}
	}
	run.CommitEvidence, run.CommitSeq = &recorded, fact.Seq
	run.recordStage(fact, "commit", "passed")
	step := run.timelineSteps["commit"]
	step.addEvidence("commit", recorded.Artifact.BundleDigest)
	run.timelineSteps["commit"] = step
	return nil
}

func (run *BacklogRun) apply(fact Fact) error {
	switch fact.Type {
	case FactBacklogRunContract, FactBacklogRunAdmitted:
		if run.Status != "clarification" {
			return nil
		}
		var event BacklogRunContractRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		run.HumanActions = append(run.HumanActions, NewBacklogHumanAction(fact, "contract.confirmed", event.Opinion,
			BacklogVersionSeq(run.DispatchSourceSeq), BacklogVersionSeq(fact.Seq), run.ID))
		run.Contract, run.Gaps, run.Status = &event.Contract, nil, "queued"
		run.DispatchSourceSeq = fact.Seq
		run.recordStage(fact, "request", "passed")
	case FactBacklogRunDispatchRetry:
		if run.Status != "queued" || run.DispatchRetrySeq != 0 {
			return nil
		}
		var event BacklogRunDispatchRetryRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		if event.SourceSeq > 0 && event.SourceSeq == run.DispatchSourceSeq &&
			event.RuntimeAttemptID == run.RuntimeAttemptID && event.Opinion != "" {
			// 调度请求留痕，但不把调度或工作流启动标记为成功。
			run.DispatchRetrySeq = fact.Seq
			run.HumanActions = append(run.HumanActions, NewBacklogHumanAction(fact, "run.dispatch-retried", event.Opinion,
				BacklogVersionSeq(event.SourceSeq), BacklogVersionSeq(fact.Seq), cmp.Or(run.RuntimeAttemptID, run.ID)))
		}
	case FactBacklogRunStarted:
		if run.Status == "queued" && run.RuntimeAttemptID == "" {
			// 执行者是「谁在干」，与 actor（发起角色）分开记：旧账本没有这一项，
			// 解出来为空，节点继续保持空值标「判不了」。
			var started BacklogRunStartedRecord
			if err := json.Unmarshal(fact.Payload, &started); err != nil {
				return err
			}
			run.Status, run.StartedAt = "running", fact.At
			if !run.StagePassed("generate") {
				run.recordStageExecuted(fact, "generate", "running", started.Executor)
			}
		}
	case FactBacklogRunStage:
		return run.applyStage(fact)
	case FactBacklogRunImageBuilt:
		return run.applyImageBuild(fact)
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
			run.recordStage(fact, "generate", "passed")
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
			state := "failed"
			if run.SourceCheck.Passed() {
				state = "passed"
			}
			run.recordStage(fact, "check", state)
		}
	case FactBacklogTestReport:
		if run.Status != "running" || run.Workspace == nil || run.SourceCheck == nil || !run.SourceCheck.Passed() || run.TestReport != nil {
			return nil
		}
		var event BacklogTestReportRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		if event.WorkspaceDigest == run.Workspace.Digest && event.GenerationID == run.GenerationID && event.ConfirmationSeq == run.ConfirmationSeq {
			run.TestReport = &event.BacklogTestReport
			if event.Worktree != nil && event.Worktree.matches(*run) {
				run.worktreeEvidence = event.Worktree
			}
			state := "failed"
			if run.backlogTestsPassed() {
				state = "passed"
			}
			run.recordStage(fact, "tests", state)
		}
	case FactBacklogRunFinished:
		if run.Status != "running" && run.Status != "queued" {
			return nil
		}
		var result BacklogRunResultRecord
		if err := json.Unmarshal(fact.Payload, &result); err != nil {
			return err
		}
		if result.RuntimeAttemptID != run.RuntimeAttemptID ||
			(run.RuntimeAttemptID != "" && !run.acceptsRuntimeRetryTerminal(result)) {
			return nil
		}
		if run.Status == "queued" {
			stage := "workflow"
			if run.RuntimeAttemptID != "" {
				stage = "runtime"
			}
			if result.Stage != stage {
				return nil
			}
		}
		// 两本账可能读到不同游标。新终态只能与同一轮已接受的原子提交同时可见。
		if result.AtomicCommit != "" && (run.CommitEvidence == nil ||
			run.CommitEvidence.Number != result.AtomicCommit || run.CommitEvidence.Artifact.BundleDigest != result.Commit) {
			return nil
		}
		if result.BuiltImage != "" && !run.matchesRuntimeBuild(result.BacklogRunExecution) {
			return nil
		}
		run.Result = &result.BacklogRunExecution
		run.finishedWithPreviewTarget = result.PreviewTarget != ""
		if run.CommitSeq == 0 && result.Commit != "" {
			run.CommitSeq = fact.Seq
		}
		run.FinishedAt, run.FinishedSeq, run.finishedBy = fact.At, fact.Seq, fact.Actor
		run.Status = "failed"
		if result.Error == "" && result.PreviewReady && result.PreviewTarget != "" && result.ImageDigest != "" {
			run.Status, run.PreviewTarget = "passed", result.PreviewTarget
		}
	case FactBacklogRunManual:
		if run.Status != "passed" {
			return nil
		}
		var event BacklogRunManualRecord
		if err := json.Unmarshal(fact.Payload, &event); err != nil {
			return err
		}
		result := event.BacklogRunManual
		if slices.Contains(run.ManualTestIDs, result.TestID) {
			previous := cmp.Or(run.Manual[result.TestID].Seq, run.FinishedSeq)
			run.HumanActions = append(run.HumanActions, NewBacklogHumanAction(fact, "manual.recorded",
				event.Opinion, BacklogVersionSeq(previous), BacklogVersionSeq(fact.Seq), result.TestID))
			result.At, result.By, result.Seq = fact.At, fact.Actor, fact.Seq
			run.Manual[result.TestID] = result
		}
	}
	return nil
}
