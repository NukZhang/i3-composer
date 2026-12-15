package bff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type backlogRunSelection struct {
	Environment      string   `json:"environment"`
	ExcludedStoryIDs []string `json:"excludedStoryIds"`
}

type backlogRunStory struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Included bool   `json:"included"`
}

type backlogRunPlan struct {
	GenerationID     string                  `json:"generationId"`
	ConfirmationSeq  int                     `json:"confirmationSeq"`
	SnapshotSeq      int                     `json:"snapshotSeq"`
	SnapshotHash     string                  `json:"snapshotHash"`
	Inputs           []store.BacklogInputPin `json:"inputs"`
	Environment      string                  `json:"environment"`
	Stories          []backlogRunStory       `json:"stories"`
	AutomaticTestIDs []string                `json:"automaticTestIds"`
	ManualTestIDs    []string                `json:"manualTestIds"`
	SuccessCriteria  []string                `json:"successCriteria"`
	Boundary         string                  `json:"boundary"`
}

// 预览只读取确认版本。使用 POST 是为了传递完整的显式排除列表，预览本身不留执行事实。
func (s *Server) previewBacklogRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	var selection backlogRunSelection
	if err := decodeBacklogRunJSON(w, r, &selection, 64<<10); err != nil {
		return err
	}
	_, _, plan, err := s.prepareBacklogRun(w, r, selection)
	if err != nil || plan == nil {
		return err
	}
	writeJSON(w, http.StatusOK, plan)
	return nil
}

func decodeBacklogRunJSON(w http.ResponseWriter, r *http.Request, out any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w：请求只能包含一个 JSON 值", errBadRequest)
	}
	return nil
}

func (s *Server) prepareBacklogRun(w http.ResponseWriter, r *http.Request, selection backlogRunSelection) (backlogScope, *store.BacklogGeneration, *backlogRunPlan, error) {
	if selection.Environment != "dev" && selection.Environment != "test" {
		return backlogScope{}, nil, nil, fmt.Errorf("%w：目标环境只能选择开发或测试，本流程不支持部署到生产环境", errBadRequest)
	}
	scope, job, err := s.loadRunnableBacklog(r, w)
	if err != nil || job == nil {
		return scope, nil, nil, err
	}
	// 只有当前版本能作为执行依据（Gitee #IL2RJ9）：页面在非当前版本上禁用执行按钮并写明原因，
	// 接口这边用同一句话拒绝——两处口径都取自 store.CurrentBacklogGeneration，
	// 不按「最新」再判一次。
	//
	// 这一步在「已确认」之前：先把「你看的不是当前版本」说清楚，再谈确认，
	// 否则人会在旧版本上反复点击确认，却始终发不起执行。
	if jobs, err := scope.generations(); err == nil {
		if current := store.BacklogCurrentViewOf(jobs, store.ProjectBacklogCurrent(scope.unitFacts)); current != nil && current.GenerationID != job.ID {
			return scope, nil, nil, backlogRunConflict(w,
				"这一版不是当前版本；执行按当前版本校验，先「设为当前版本」再发起")
		}
	}
	if !domain.ConfirmedEdition(job.Revision, job.Confirmed) || job.ConfirmedDraft == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这一版 Backlog 还没有确认"})
		return scope, nil, nil, nil
	}
	snapshot, inputIssue, err := s.backlogGenerationInput(scope, *job)
	if err != nil {
		return scope, nil, nil, err
	}
	if inputIssue != "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": inputIssue})
		return scope, nil, nil, nil
	}
	if job.ConfirmedSnapshot == nil || job.ConfirmedSnapshot.Seq != snapshot.Seq || job.ConfirmedSnapshot.Hash != snapshot.Hash {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "判不了：确认记录与锁定快照不一致"})
		return scope, nil, nil, nil
	}
	answers, err := backlogAnswersIn(scope.unitFacts)
	if err != nil {
		return scope, nil, nil, err
	}
	draft := *job.ConfirmedDraft
	draft.BacklogChecks = s.backlogChecksWithManualReasons(r, *job, draft.BacklogChecks)
	check := domain.CheckBacklogConfirmation(draft, func(role string) bool { return Role(role).Valid() }, nil, answers)
	if !check.Eligible {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "确认版本仍有未通过的核对项", "check": check})
		return scope, nil, nil, nil
	}
	plan, err := planBacklogRun(draft, *job, snapshot, selection)
	if err != nil {
		return scope, nil, nil, err
	}
	return scope, job, &plan, nil
}

func planBacklogRun(draft domain.BacklogDraft, job store.BacklogGeneration, snapshot store.BacklogSnapshot, selection backlogRunSelection) (backlogRunPlan, error) {
	plan := backlogRunPlan{
		GenerationID: job.ID, ConfirmationSeq: job.Confirmed, SnapshotSeq: snapshot.Seq, SnapshotHash: snapshot.Hash,
		Inputs: snapshot.Pins, Environment: selection.Environment, Stories: make([]backlogRunStory, 0, len(draft.Stories)),
		Boundary: "本次执行不会发布生产",
		SuccessCriteria: []string{
			"将本轮全部 Story 纳入同一个工程",
			"通过静态检查、依赖解析、编译和本轮全部自动测试",
			"生成提交和镜像，在目标环境启动，并通过健康及预览检查",
		},
	}
	scope, err := domain.ResolveBacklogExecutionScope(draft, selection.ExcludedStoryIDs)
	if err != nil {
		return backlogRunPlan{}, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	for _, story := range draft.Stories {
		plan.Stories = append(plan.Stories, backlogRunStory{
			ID: story.ID, Title: story.Title, Included: slices.Contains(scope.IncludedStoryIDs, story.ID),
		})
	}
	plan.AutomaticTestIDs, plan.ManualTestIDs = scope.AutomaticTestIDs, scope.ManualTestIDs
	return plan, nil
}
