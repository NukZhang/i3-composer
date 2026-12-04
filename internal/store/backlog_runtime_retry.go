package store

import (
	"cmp"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

type BacklogRuntimeRetryRecord struct {
	ID                  string `json:"id"`
	AttemptID           string `json:"attemptId"`
	PreviousFinishedSeq int    `json:"previousFinishedSeq"`
	Opinion             string `json:"opinion,omitempty"`
}

type BacklogRuntimeFailure struct {
	Seq    int    `json:"seq"`
	At     string `json:"at"`
	Reason string `json:"reason"`
}

// BacklogRuntimeFailureLimit 是执行投影保留的最近启动失败条数。
const BacklogRuntimeFailureLimit = 10

var backlogContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// RuntimeStarted 核对已接受的镜像和当前尝试的运行节点，用于补记启动阶段的超时。
func (run BacklogRun) RuntimeStarted() bool {
	return run.BuildEvidence != nil && run.timelineSteps["runtime"].State == "running"
}

// RuntimeRetryable 只允许恢复已接受镜像的启动阶段。版本和并发预约由写入门禁核对。
func (run BacklogRun) RuntimeRetryable() bool {
	result := run.Result
	if run.Status != "failed" || run.FinishedSeq <= 0 || (run.Environment != "dev" && run.Environment != "test") ||
		result == nil || result.PreviewReady || run.PreviewTarget != "" {
		return false
	}
	switch result.Stage {
	case "runtime":
		return run.matchesRuntimeBuild(*result)
	case "workflow":
		// 旧工作流在镜像构建后结束时可能没有写入运行节点或镜像锁定字段。
		return run.BuildEvidence != nil && strings.TrimSpace(result.Error) != "" &&
			result.ImageDigest == "" && result.ContainerID == "" && !run.finishedWithPreviewTarget
	default:
		return false
	}
}

func (run BacklogRun) matchesRuntimeBuild(result BacklogRunExecution) bool {
	return run.BuildEvidence != nil && result.BuiltImage != "" &&
		result.BuiltImage == run.BuildEvidence.Artifact.ImageDigest &&
		result.BinaryDigest == run.BuildEvidence.Artifact.BinaryDigest &&
		(result.ImageDigest == "" || result.ImageDigest == result.BuiltImage)
}

func (run BacklogRun) canApplyRuntimeRetry(retry BacklogRuntimeRetryRecord, runs []BacklogRun) bool {
	return run.RuntimeRetryable() && retry.PreviousFinishedSeq == run.FinishedSeq &&
		strings.TrimSpace(retry.AttemptID) != "" && run.backlogRetrySlotAvailable(runs)
}

func (run *BacklogRun) queueRuntimeRetry(fact Fact, retry BacklogRuntimeRetryRecord) {
	if len(run.RuntimeFailures) == BacklogRuntimeFailureLimit {
		run.RuntimeFailures = slices.Delete(run.RuntimeFailures, 0, 1)
	}
	run.RuntimeFailures = append(run.RuntimeFailures, BacklogRuntimeFailure{
		Seq: run.FinishedSeq, At: run.FinishedAt, Reason: run.Result.Error,
	})
	run.HumanActions = append(run.HumanActions, NewBacklogHumanAction(fact, "runtime.retried", retry.Opinion,
		cmp.Or(run.RuntimeAttemptID, run.ID)+" "+BacklogVersionSeq(retry.PreviousFinishedSeq), retry.AttemptID, run.ID))
	run.RuntimeAttemptID, run.RuntimeRetryFromSeq = retry.AttemptID, retry.PreviousFinishedSeq
	run.DispatchSourceSeq, run.DispatchRetrySeq = fact.Seq, 0
	run.Status, run.Result, run.PreviewTarget = "queued", nil, ""
	run.FinishedAt, run.FinishedSeq, run.finishedBy = "", 0, ""
	run.finishedWithPreviewTarget = false
	delete(run.timelineSteps, "runtime")
}

func (run BacklogRun) acceptsRuntimeRetryTerminal(result BacklogRunResultRecord) bool {
	if !run.matchesRuntimeBuild(result.BacklogRunExecution) {
		return false
	}
	if result.Error != "" {
		return result.Stage == "runtime" && !result.PreviewReady && result.PreviewTarget == ""
	}
	return result.Stage == "ready" && result.PreviewReady && strings.TrimSpace(result.PreviewTarget) != "" &&
		result.RuntimeHealthStatus == http.StatusOK && result.ImageDigest == result.BuiltImage &&
		backlogContainerID.MatchString(result.ContainerID)
}
