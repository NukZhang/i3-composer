package bff

import (
	"context"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type backlogRunRecovery struct {
	Status string `json:"status"`
	Step   string `json:"step"`
	Reason string `json:"reason"`
}

const backlogRecoveryUnavailable = "unavailable"

func (s *Server) reconcileBacklogRun(ctx context.Context, scope backlogScope, run *store.BacklogRun) (reason string, reload bool) {
	if run.Status != "queued" && run.Status != "running" {
		return "", false
	}
	if s.Dapr == nil {
		return backlogRecoveryUnavailable, false
	}
	in := wf.BacklogRunInput{ID: run.ID, RuntimeAttemptID: run.RuntimeAttemptID}
	workflowID := in.WorkflowID()
	statusCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	state, err := s.Dapr.GetWorkflow(statusCtx, s.Comp, workflowID)
	cancel()
	if err != nil {
		return backlogRecoveryUnavailable, false
	}
	// 空状态表示 Dapr 已确认该实例不存在。
	if state == nil {
		if run.Status == "queued" {
			return "dispatch-missing", false
		}
		return "started-missing", false
	}
	if state.InstanceID != "" && state.InstanceID != workflowID {
		return backlogRecoveryUnavailable, false
	}
	switch strings.ToUpper(strings.TrimSpace(state.RuntimeStatus)) {
	case "PENDING", "RUNNING":
		return "", false
	case "COMPLETED", "FAILED", "TERMINATED", "CANCELED", "CANCELLED":
	default:
		return backlogRecoveryUnavailable, false
	}

	evidence := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{
		ID: run.ID, Stage: "workflow", Error: "判不了：工作流已结束，账本缺少可核对的终态",
	}}
	if run.RuntimeAttemptID != "" || run.BuildEvidence != nil {
		if run.BuildEvidence == nil {
			return backlogRecoveryUnavailable, false
		}
		evidence = wf.BacklogRuntimeResult(*run)
		evidence.Error = "隔离实例启动工作流已结束，未取得可核对的健康结果，可以重试启动"
	}
	// 追加失败也回读，避免并发活动已登记终态时继续展示过期的活跃状态。
	// 若最新版仍在执行，保留原投影，由下次详情检查重新核对。
	_, _ = s.Log.AppendOp(ctx, run.UnitID, workflowID+"/finish", store.FactBacklogRunFinished, "DA", evidence,
		store.AppendCondition{AfterSeq: len(scope.unitFacts)})
	return backlogRecoveryUnavailable, true
}
