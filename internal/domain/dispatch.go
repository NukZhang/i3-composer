package domain

import (
	"regexp"
	"strings"
)

type DispatchState string

const (
	DispatchQueued       DispatchState = "queued"
	DispatchClaimed      DispatchState = "claimed"
	DispatchRunning      DispatchState = "running"
	DispatchWaitingInput DispatchState = "waiting_input"
	DispatchSucceeded    DispatchState = "succeeded"
	DispatchFailed       DispatchState = "failed"
	DispatchCancelled    DispatchState = "cancelled"
)

var (
	dispatchID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)
	gitCommit  = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
)

type DispatchRequest struct {
	ID        string   `json:"id"`
	GoalID    string   `json:"goalId"`
	UnitID    string   `json:"unitId,omitempty"`
	Stage     string   `json:"stage"`
	AgentID   string   `json:"agentId"`
	SessionID string   `json:"sessionId"`
	DependsOn []string `json:"dependsOn,omitempty"`
	AttemptOf string   `json:"attemptOf,omitempty"`
}

func (r DispatchRequest) Valid() bool {
	return dispatchID.MatchString(r.ID) && dispatchID.MatchString(r.GoalID) &&
		(r.UnitID == "" || dispatchID.MatchString(r.UnitID)) && dispatchID.MatchString(r.Stage) &&
		dispatchID.MatchString(r.AgentID) && dispatchID.MatchString(r.SessionID) &&
		(r.AttemptOf == "" || dispatchID.MatchString(r.AttemptOf))
}

// DispatchClaim 只接受可信作业回调提供的身份、私有工作区代号与 Git 核验结果。
type DispatchClaim struct {
	DispatchID string `json:"id"`
	JobID      string `json:"jobId"`
	WorktreeID string `json:"worktree"`
	BaseSHA    string `json:"baseSHA"`
}

func (c DispatchClaim) Valid() bool {
	return dispatchID.MatchString(c.DispatchID) && dispatchID.MatchString(c.JobID) &&
		dispatchID.MatchString(c.WorktreeID) && gitCommit.MatchString(c.BaseSHA) &&
		strings.Trim(c.BaseSHA, "0") != ""
}

type Dispatch struct {
	DispatchRequest
	State     DispatchState  `json:"state"`
	Claim     *DispatchClaim `json:"claim,omitempty"`
	Retryable bool           `json:"retryable,omitempty"`
	Artifacts []string       `json:"artifacts,omitempty"`
}

type DispatchUpdate struct {
	OperationID string        `json:"operationId"`
	State       DispatchState `json:"state"`
	Note        string        `json:"note,omitempty"`
	Artifacts   []string      `json:"artifacts,omitempty"`
	Retryable   bool          `json:"retryable,omitempty"`
}

func (u DispatchUpdate) Valid() bool {
	if !dispatchID.MatchString(u.OperationID) || len(u.Note) > 1024 || len(u.Artifacts) > 64 ||
		(u.State != DispatchFailed && u.Retryable) || (u.State != DispatchSucceeded && len(u.Artifacts) != 0) {
		return false
	}
	switch u.State {
	case DispatchSucceeded:
		if len(u.Artifacts) == 0 {
			return false
		}
		for _, id := range u.Artifacts {
			if !dispatchID.MatchString(id) {
				return false
			}
		}
	case DispatchFailed, DispatchCancelled:
		return strings.TrimSpace(u.Note) != ""
	case DispatchRunning, DispatchWaitingInput:
	default:
		return false
	}
	return true
}

func (s DispatchState) CanTransitionTo(next DispatchState) bool {
	switch s {
	case DispatchQueued:
		return next == DispatchCancelled
	case DispatchClaimed:
		// 启动失败时可能从未进入 running，仍须保留已领取记录。
		return next == DispatchRunning || next == DispatchFailed || next == DispatchCancelled
	case DispatchRunning:
		return next == DispatchWaitingInput || next == DispatchSucceeded || next == DispatchFailed || next == DispatchCancelled
	case DispatchWaitingInput:
		return next == DispatchRunning || next == DispatchFailed || next == DispatchCancelled
	default:
		return false
	}
}
