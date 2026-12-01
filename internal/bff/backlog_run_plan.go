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
	if err := Require(c.Role, ActView); err != nil {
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
		return backlogScope{}, nil, nil, fmt.Errorf("%w：目标环境只能选择开发或测试", errBadRequest)
	}
	scope, job, err := s.loadEditableBacklog(r, w)
	if err != nil || job == nil {
		return scope, nil, nil, err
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
		AutomaticTestIDs: []string{}, ManualTestIDs: []string{}, Boundary: "本次执行不会发布生产",
		SuccessCriteria: []string{
			"将本轮全部 Story 纳入同一个工程",
			"通过静态检查、依赖解析、编译和本轮全部自动测试",
			"生成提交和镜像，在目标环境启动，并通过健康及预览检查",
		},
	}
	included := make(map[string]bool, len(draft.Stories))
	for _, story := range draft.Stories {
		included[story.ID] = true
	}
	for _, id := range selection.ExcludedStoryIDs {
		if !included[id] {
			return backlogRunPlan{}, fmt.Errorf("%w：确认版本中没有可排除的 Story %s", errBadRequest, id)
		}
		included[id] = false
	}
	if len(included) == len(selection.ExcludedStoryIDs) {
		return backlogRunPlan{}, fmt.Errorf("%w：本轮至少需要包含一条 Story", errBadRequest)
	}
	for _, story := range draft.Stories {
		if included[story.ID] {
			for _, dependency := range story.DependsOn {
				if !included[dependency] {
					return backlogRunPlan{}, fmt.Errorf("%w：Story %s 依赖 %s，请将依赖一并纳入", errBadRequest, story.ID, dependency)
				}
			}
		}
		plan.Stories = append(plan.Stories, backlogRunStory{ID: story.ID, Title: story.Title, Included: included[story.ID]})
	}
	for _, test := range draft.Tests {
		if !slices.ContainsFunc(test.StoryIDs, func(id string) bool { return included[id] }) {
			continue
		}
		if test.Manual {
			plan.ManualTestIDs = append(plan.ManualTestIDs, test.ID)
		} else {
			plan.AutomaticTestIDs = append(plan.AutomaticTestIDs, test.ID)
		}
	}
	return plan, nil
}
