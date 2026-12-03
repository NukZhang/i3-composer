package store

import (
	"encoding/json"
	"slices"
)

const FactBacklogRunStage = "backlog.run.stage.recorded"

type BacklogRunStageRecord struct {
	ID               string `json:"id"`
	Stage            string `json:"stage"`
	State            string `json:"state"`
	Evidence         string `json:"evidence,omitempty"`
	VersionGuarded   bool   `json:"versionGuarded,omitempty"`
	RuntimeAttemptID string `json:"runtimeAttemptId,omitempty"`
}

type BacklogRunTimeline struct {
	CurrentStep string                   `json:"currentStep,omitempty"`
	Steps       []BacklogRunTimelineStep `json:"steps"`
}

type BacklogRunTimelineStep struct {
	ID         string                       `json:"id"`
	State      string                       `json:"state"`
	Actor      string                       `json:"actor,omitempty"`
	Agent      string                       `json:"agent,omitempty"`
	StartedAt  string                       `json:"startedAt,omitempty"`
	FinishedAt string                       `json:"finishedAt,omitempty"`
	Evidence   []BacklogRunTimelineEvidence `json:"evidence,omitempty"`
	Error      *BacklogRunTimelineError     `json:"error,omitempty"`
}

type BacklogRunTimelineEvidence struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
}

type BacklogRunTimelineError struct {
	Code    string `json:"code"`
	Summary string `json:"summary"`
}

var backlogRunStages = [...]string{"request", "generate", "check", "tests", "commit", "recover", "build", "runtime"}

var backlogRunErrors = map[string]BacklogRunTimelineError{
	"generate": {"WORKSPACE_GENERATION_FAILED", "未能生成代码工作区"},
	"check":    {"SOURCE_CHECK_FAILED", "源码检查未通过"},
	"tests":    {"AUTOMATIC_TEST_FAILED", "自动验收未通过"},
	"commit":   {"COMMIT_FAILED", "未能提交代码"},
	"recover":  {"RUNTIME_RECOVERY_FAILED", "未能核对已有运行实例"},
	"build":    {"BUILD_FAILED", "未能构建运行制品"},
	"runtime":  {"RUNTIME_FAILED", "目标环境未通过运行检查"},
	"workflow": {"WORKFLOW_FAILED", "执行已结束，缺少可核对的节点结果"},
}

func (run *BacklogRun) applyStage(fact Fact) error {
	if run.Status != "running" && (run.Status != "queued" || run.RuntimeAttemptID == "") {
		return nil
	}
	var event BacklogRunStageRecord
	if err := json.Unmarshal(fact.Payload, &event); err != nil {
		return err
	}
	if event.RuntimeAttemptID != run.RuntimeAttemptID {
		return nil
	}
	if run.RuntimeAttemptID != "" {
		if run.Status == "queued" && event.Stage == "runtime" && event.State == "running" &&
			run.BuildEvidence != nil && run.CommitEvidence != nil && run.timelineSteps["runtime"].State == "" {
			run.Status = "running"
			run.recordStage(fact, "runtime", "running")
		}
		return nil
	}
	switch event.Stage {
	case "check":
		if run.Workspace == nil || run.SourceCheck != nil {
			return nil
		}
	case "tests":
		if run.SourceCheck == nil || !run.SourceCheck.Passed() || run.TestReport != nil {
			return nil
		}
	case "commit":
		if !run.backlogTestsPassed() {
			return nil
		}
	case "recover", "build", "runtime":
		if run.timelineSteps["commit"].State != "passed" {
			return nil
		}
	default:
		return nil
	}
	switch event.State {
	case "running":
		if run.timelineSteps[event.Stage].State == "" {
			run.recordStage(fact, event.Stage, event.State)
		}
	case "passed":
		if run.timelineSteps[event.Stage].State != "running" {
			return nil
		}
		if event.Stage == "recover" {
			run.recordStage(fact, event.Stage, event.State)
		}
		if (event.Stage == "commit" || event.Stage == "build") && event.Evidence != "" {
			run.recordStage(fact, event.Stage, event.State)
			step := run.timelineSteps[event.Stage]
			kind := "commit"
			if event.Stage == "build" {
				kind = "binary"
			} else {
				run.CommitSeq = fact.Seq
			}
			step.addEvidence(kind, event.Evidence)
			run.timelineSteps[event.Stage] = step
		}
	}
	return nil
}

func (run BacklogRun) backlogTestsPassed() bool {
	return run.TestReport != nil && run.AcceptsTestReport(*run.TestReport)
}

// AcceptsTestReport 区分独立的工程测试和与本轮 Backlog 绑定的验收项。
func (run BacklogRun) AcceptsTestReport(report BacklogTestReport) bool {
	if !report.Successful() {
		return false
	}
	accepted := make(map[string]bool, len(run.AutomaticTestIDs))
	for _, item := range report.Cases {
		if item.TestID == "" {
			continue
		}
		if item.Status != "passed" || accepted[item.TestID] {
			return false
		}
		accepted[item.TestID] = true
	}
	if len(accepted) != len(run.AutomaticTestIDs) {
		return false
	}
	for _, id := range run.AutomaticTestIDs {
		if !accepted[id] {
			return false
		}
	}
	return true
}

// StagePassed 只让已被本轮账本投影接受的节点阻止写入过期的失败。
func (run BacklogRun) StagePassed(stage string) bool {
	return run.timelineSteps[stage].State == "passed"
}

// StageEvidence 只返回本轮账本已接受的制品。
func (run BacklogRun) StageEvidence(stage string) string {
	step := run.timelineSteps[stage]
	if step.State != "passed" || len(step.Evidence) != 1 {
		return ""
	}
	return step.Evidence[0].Value
}

func (run *BacklogRun) recordStage(fact Fact, id, state string) {
	if run.timelineSteps == nil {
		run.timelineSteps = make(map[string]BacklogRunTimelineStep)
	}
	step := run.timelineSteps[id]
	step.ID, step.State, step.Actor = id, state, fact.Actor
	if state == "running" {
		step.StartedAt = fact.At
	} else {
		step.FinishedAt = fact.At
	}
	run.timelineSteps[id] = step
}

func (step *BacklogRunTimelineStep) addEvidence(kind, value string) {
	entry := BacklogRunTimelineEvidence{Kind: kind, Value: value}
	if !slices.Contains(step.Evidence, entry) {
		step.Evidence = append(step.Evidence, entry)
	}
}

// Timeline 只读取本轮接受的账本事实。旧账本没有部分节点的时间，不能用终态时间填补。
func (run BacklogRun) Timeline() BacklogRunTimeline {
	view := BacklogRunTimeline{Steps: make([]BacklogRunTimelineStep, len(backlogRunStages))}
	for i, id := range backlogRunStages {
		step := run.timelineSteps[id]
		step.ID, step.Evidence = id, slices.Clone(step.Evidence)
		if step.State == "" {
			step.State = "waiting"
		}
		view.Steps[i] = step
	}
	request, generate, check, tests := &view.Steps[0], &view.Steps[1], &view.Steps[2], &view.Steps[3]
	request.StartedAt = run.At
	if request.Actor == "" {
		request.Actor = run.By
	}
	if len(run.Inputs) > 0 {
		request.addEvidence("inputs", "")
	}
	switch run.Status {
	case "clarification":
		request.State, view.CurrentStep = "clarification", "request"
	case "queued":
		view.CurrentStep = "request"
		if run.RuntimeAttemptID != "" {
			view.CurrentStep = "runtime"
		}
	}
	if run.Workspace != nil {
		generate.Agent = run.Workspace.Generator
		generate.addEvidence("workspace", run.Workspace.Digest)
	}
	if run.SourceCheck != nil {
		check.addEvidence("source-check", "")
	}
	if run.TestReport != nil {
		tests.addEvidence("test-report", "")
		if run.TestReport.LogDigest != "" {
			tests.addEvidence("test-log", run.TestReport.LogDigest)
		}
	}
	if run.BuildEvidence != nil {
		build := &view.Steps[6]
		build.addEvidence("image-build", run.BuildEvidence.Artifact.ImageDigest)
		build.addEvidence("build-log", run.BuildEvidence.Artifact.LogDigest)
	}
	if run.Status == "running" {
		for i := range view.Steps {
			if view.Steps[i].State == "running" || view.Steps[i].State == "failed" {
				view.CurrentStep = view.Steps[i].ID
			}
		}
	}
	if run.Result != nil {
		run.finishTimeline(&view)
	}
	if view.Steps[5].State == "waiting" {
		view.Steps = slices.Delete(view.Steps, 5, 6)
	}
	for i := range view.Steps {
		step := &view.Steps[i]
		if step.State == "failed" && step.Error == nil {
			reason := backlogRunErrors[step.ID]
			step.Error = &reason
		}
	}
	return view
}

func (run BacklogRun) finishTimeline(view *BacklogRunTimeline) {
	result := run.Result
	commit, recover, build, runtime := &view.Steps[4], &view.Steps[5], &view.Steps[6], &view.Steps[7]
	recovering := recover.State == "running"
	if result.Commit != "" {
		commit.State = "passed"
		commit.addEvidence("commit", result.Commit)
	}
	if result.BinaryDigest != "" {
		// 恢复现有容器也能回读二进制，二进制存在不足以证明本轮执行过编译。
		if build.State != "passed" {
			build.State = "unknown"
			build.addEvidence("binary", result.BinaryDigest)
		} else if !slices.Contains(build.Evidence, BacklogRunTimelineEvidence{Kind: "binary", Value: result.BinaryDigest}) {
			runtime.addEvidence("binary", result.BinaryDigest)
		}
	}
	if result.ImageDigest != "" {
		runtime.addEvidence("image", result.ImageDigest)
	}
	if run.Status == "passed" && result.PreviewReady {
		runtime.State, runtime.FinishedAt = "passed", run.FinishedAt
		if runtime.Actor == "" {
			runtime.Actor = run.finishedBy
		}
		runtime.addEvidence("preview", "")
	}
	// 终态后，只有终态明确归因的节点可标失败。其他未完成的活跃节点缺少结果。
	for i := range view.Steps {
		if view.Steps[i].State == "running" {
			view.Steps[i].State = "unknown"
		}
	}
	if run.Status != "failed" {
		return
	}
	stage := result.Stage
	if stage == "runtime" && recovering {
		stage = "recover"
	}
	index := slices.Index(backlogRunStages[:], stage)
	// 保留先前已核验的节点。旧执行器会把已保存工作区的回读错误归到生成，
	// 也曾把测试通过后的运行器缺失归到测试。这些诊断仍可在工作流节点查到。
	if index < 0 || stage == "request" || view.Steps[index].State == "passed" {
		stage = "workflow"
		index = len(view.Steps)
		view.Steps = append(view.Steps, BacklogRunTimelineStep{ID: stage})
	}
	step := &view.Steps[index]
	step.State, view.CurrentStep = "failed", stage
	if step.FinishedAt == "" {
		step.FinishedAt = run.FinishedAt
	}
	if step.Actor == "" {
		step.Actor = run.finishedBy
	}
	reason := backlogRunErrors[stage]
	if result.Error != "" {
		reason.Summary = result.Error
	}
	step.Error = &reason
}
