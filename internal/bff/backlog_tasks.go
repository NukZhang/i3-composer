package bff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type backlogTaskView struct {
	domain.BacklogTask
	ResponsibleRole string                       `json:"responsibleRole,omitempty"`
	Status          string                       `json:"status"`
	WaitingOn       []string                     `json:"waitingOn"`
	CanSubmit       bool                         `json:"canSubmit"`
	Completion      *store.BacklogTaskCompletion `json:"completion,omitempty"`
}

func backlogTaskPlan(draft *domain.BacklogDraft) domain.BacklogTaskPlan {
	return domain.NewBacklogTaskPlan(draft.Tasks, func(role string) bool { return Role(role).Valid() })
}

func (s *Server) loadBacklogTaskDraft(r *http.Request) (backlogScope, store.BacklogGeneration, bool, error) {
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return backlogScope{}, store.BacklogGeneration{}, false, err
	}
	jobs, err := scope.generations()
	if err != nil {
		return backlogScope{}, store.BacklogGeneration{}, false, err
	}
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == r.PathValue("generationID") })
	if i < 0 {
		return backlogScope{}, store.BacklogGeneration{}, false, fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	job := jobs[i]
	// 生成预约已切换代际，排队或失败的新一轮也不能让旧草稿重新可写。
	return scope, job, i == 0 && job.RegistrySeq == scope.unit.RegistrySeq, nil
}

func (s *Server) backlogTasks(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	scope, job, latest, err := s.loadBacklogTaskDraft(r)
	if err != nil {
		return err
	}
	if job.Draft == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这次生成尚无可校验的草稿"})
		return nil
	}
	plan := backlogTaskPlan(job.Draft)
	completions, err := store.ProjectBacklogTaskCompletions(job, plan, unitsLog, scope.registryFacts, scope.unitFacts)
	if err != nil {
		return err
	}
	signed := s.requireSignedRole(r, c.Role, ActView) == nil
	tasks := make([]backlogTaskView, 0, len(job.Draft.Tasks))
	for _, task := range job.Draft.Tasks {
		status, waiting := plan.Readiness(task, func(id string) bool {
			_, done := completions[id]
			return done
		})
		row := backlogTaskView{BacklogTask: task, Status: status, WaitingOn: waiting, ResponsibleRole: plan.AssignedRole(task)}
		row.CanSubmit = latest && signed && status == domain.BacklogTaskReady && row.ResponsibleRole == c.Role.String()
		if completed, ok := completions[task.ID]; ok {
			row.Completion = &completed
		}
		tasks = append(tasks, row)
	}
	// 验收映射确认：有 Story 完全没有可断言的验收用例就不许确认，
	// 点名缺哪几条，别让人对着「页面能打开」放行（#157）。
	checks := job.Draft.BacklogChecks
	if checks.HasMissingManualReasons() {
		if sources, err := s.BacklogGenerationSources(r.Context(), s.Log, job.BacklogGenerationRequest); err == nil {
			checks = checks.RecoverBacklogManualReasons(sources)
		}
	}
	unmapped := checks.UnmappedStories()
	acceptance := struct {
		Eligible bool     `json:"eligible"`
		Unmapped []string `json:"unmapped"`
	}{len(unmapped) == 0, unmapped}
	writeJSON(w, http.StatusOK, struct {
		Latest       bool                           `json:"latest"`
		Confirmation domain.BacklogTaskConfirmation `json:"confirmation"`
		Acceptance   any                            `json:"acceptance"`
		Tasks        []backlogTaskView              `json:"tasks"`
	}{latest, plan.ValidateConfirmation(), acceptance, tasks})
	return nil
}

func (s *Server) completeBacklogTask(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireSignedRole(r, c.Role, ActView); err != nil {
		return err
	}
	var evidence string

	taskID, actor := r.PathValue("taskID"), c.Role.String()
	for range 6 {
		scope, job, latest, err := s.loadBacklogTaskDraft(r)
		if err != nil {
			return err
		}
		if job.Draft == nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "这次生成尚无可提交证据的草稿"})
			return nil
		}
		plan := backlogTaskPlan(job.Draft)
		task, unique := plan.Find(taskID)
		if !unique {
			if !slices.ContainsFunc(job.Draft.Tasks, func(task domain.BacklogTask) bool { return task.ID == taskID }) {
				return fmt.Errorf("%w：草稿中没有 Task %s", errNotFound, taskID)
			}
			writeJSON(w, http.StatusConflict, map[string]string{"error": "任务编号不唯一，请修正 PRD 并重新生成草稿"})
			return nil
		}
		if plan.AssignedRole(task) != actor {
			return ErrForbidden
		}
		if evidence == "" {
			// 只在明确由当前会话负责后读取请求体。CAS 重试时沿用已验证的原文。
			evidence, err = readBacklogTaskEvidence(w, r)
			if err != nil {
				return err
			}
		}
		if !latest {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "历史草稿只读，请切换到最新生成记录"})
			return nil
		}
		completions, err := store.ProjectBacklogTaskCompletions(job, plan, unitsLog, scope.registryFacts, scope.unitFacts)
		if err != nil {
			return err
		}
		if previous, done := completions[taskID]; done {
			if previous.Evidence != evidence {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "此任务已有完成证据"})
			} else {
				writeJSON(w, http.StatusOK, previous)
			}
			return nil
		}
		status, waiting := plan.Readiness(task, func(id string) bool {
			_, done := completions[id]
			return done
		})
		if status != domain.BacklogTaskReady {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "依赖未完成，暂不能提交完成证据", "waitingOn": waiting})
			return nil
		}

		record := store.BacklogTaskCompletionRecord{
			ProjectID: job.ProjectID, UnitID: job.UnitID, RegistrySeq: job.RegistrySeq,
			GenerationID: job.ID, TaskID: task.ID, Evidence: evidence,
		}
		// 两边都要保持读取时的游标。只核对单元账本会漏掉同时发生的注销或迁移。
		fact, err := s.Log.Append(r.Context(), job.UnitID, store.FactBacklogTaskCompleted, actor, record, store.AppendCondition{
			AfterSeq: len(scope.unitFacts),
			Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogTaskGuard},
		})
		switch {
		case errors.Is(err, store.ErrSnapshotChanged):
			continue
		case errors.Is(err, store.ErrGuardCommitUnknown):
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "暂时无法确认完成证据是否已登记，请刷新后重试", "retryable": true,
			})
			return nil
		case err != nil:
			return err
		}
		writeJSON(w, http.StatusCreated, store.TaskCompletionFromFact(fact, record))
		return nil
	}
	return store.ErrAppendBusy
}

func readBacklogTaskEvidence(w http.ResponseWriter, r *http.Request) (string, error) {
	var in struct {
		Evidence string `json:"evidence"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if err != nil {
		return "", fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("%w：%v", errBadRequest, err)
	}
	evidence := strings.TrimSpace(in.Evidence)
	if evidence == "" || len(evidence) > 4096 {
		return "", fmt.Errorf("%w：完成证据须为 1 至 4096 字节的文字或链接", errBadRequest)
	}

	return evidence, nil
}
