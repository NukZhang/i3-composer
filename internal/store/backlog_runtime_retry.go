package store

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
)

type BacklogRuntimeRetryRecord struct {
	ID                  string `json:"id"`
	AttemptID           string `json:"attemptId"`
	PreviousFinishedSeq int    `json:"previousFinishedSeq"`
}

type BacklogRuntimeFailure struct {
	Seq    int    `json:"seq"`
	At     string `json:"at"`
	Reason string `json:"reason"`
}

const backlogRuntimeFailureLimit = 10

var backlogContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// RuntimeStarted 核对已接受的镜像和当前尝试的运行节点，用于补记启动阶段的超时。
func (run BacklogRun) RuntimeStarted() bool {
	return run.BuildEvidence != nil && run.timelineSteps["runtime"].State == "running"
}

// RuntimeRetryable 只允许恢复已接受镜像的启动阶段。版本和并发预约由写入门禁核对。
func (run BacklogRun) RuntimeRetryable() bool {
	result := run.Result
	return run.Status == "failed" && run.FinishedSeq > 0 && (run.Environment == "dev" || run.Environment == "test") &&
		result != nil && result.Stage == "runtime" && !result.PreviewReady && run.PreviewTarget == "" &&
		run.matchesRuntimeBuild(*result)
}

func (run BacklogRun) matchesRuntimeBuild(result BacklogRunExecution) bool {
	return run.BuildEvidence != nil && result.BuiltImage != "" &&
		result.BuiltImage == run.BuildEvidence.Artifact.ImageDigest &&
		result.BinaryDigest == run.BuildEvidence.Artifact.BinaryDigest &&
		(result.ImageDigest == "" || result.ImageDigest == result.BuiltImage)
}

func (run BacklogRun) canApplyRuntimeRetry(retry BacklogRuntimeRetryRecord, runs []BacklogRun) bool {
	if !run.RuntimeRetryable() || retry.PreviousFinishedSeq != run.FinishedSeq || strings.TrimSpace(retry.AttemptID) == "" {
		return false
	}
	return !slices.ContainsFunc(runs, func(other BacklogRun) bool {
		if other.Status == "running" {
			return true
		}
		// 已过期的旧排队预约不能执行，不占用当前确认版本的重试入口。
		return other.Status == "queued" && (other.RegistrySeq > run.RegistrySeq ||
			(other.RegistrySeq == run.RegistrySeq && other.ConfirmationSeq >= run.ConfirmationSeq))
	})
}

func (run *BacklogRun) queueRuntimeRetry(retry BacklogRuntimeRetryRecord) {
	if len(run.RuntimeFailures) == backlogRuntimeFailureLimit {
		run.RuntimeFailures = slices.Delete(run.RuntimeFailures, 0, 1)
	}
	run.RuntimeFailures = append(run.RuntimeFailures, BacklogRuntimeFailure{
		Seq: run.FinishedSeq, At: run.FinishedAt, Reason: run.Result.Error,
	})
	run.RuntimeAttemptID, run.RuntimeRetryFromSeq = retry.AttemptID, retry.PreviousFinishedSeq
	run.Status, run.Result, run.PreviewTarget = "queued", nil, ""
	run.FinishedAt, run.FinishedSeq, run.finishedBy = "", 0, ""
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
