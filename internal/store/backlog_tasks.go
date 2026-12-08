package store

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactBacklogTaskCompleted = "backlog.task.completed"
	FactBacklogTaskGuard     = "backlog.task.completion.guard"
)

type BacklogTaskCompletionRecord struct {
	ProjectID       string `json:"projectId"`
	UnitID          string `json:"unitId"`
	RegistrySeq     int    `json:"registrySeq"`
	GenerationID    string `json:"generationId"`
	TaskID          string `json:"taskId"`
	Evidence        string `json:"evidence"`
	ResponsibleRole string `json:"responsibleRole,omitempty"`
}

type BacklogTaskCompletion struct {
	TaskID   string `json:"taskId"`
	Evidence string `json:"evidence"`
	Actor    string `json:"actor"`
	At       string `json:"at"`
	Seq      int    `json:"seq"`
}

func TaskCompletionFromFact(fact Fact, record BacklogTaskCompletionRecord) BacklogTaskCompletion {
	return BacklogTaskCompletion{
		TaskID: record.TaskID, Evidence: record.Evidence, Actor: fact.Actor, At: fact.At, Seq: fact.Seq,
	}
}

func ProjectBacklogTaskCompletions(job BacklogGeneration, plan domain.BacklogTaskPlan, registryLog string, registryFacts, unitFacts []Fact) (map[string]BacklogTaskCompletion, error) {
	guards, err := backlogAppendProofs(job.UnitID, registryLog, FactBacklogTaskGuard, registryFacts, unitFacts)
	if err != nil {
		return nil, err
	}
	completions := map[string]BacklogTaskCompletion{}
	hasCompletion := func(id string) bool {
		_, exists := completions[id]
		return exists
	}
	for _, fact := range unitFacts {
		if fact.Type != FactBacklogTaskCompleted ||
			(registryLog != job.UnitID && !hasBacklogGuard(guards, fact)) {
			continue
		}
		var record BacklogTaskCompletionRecord
		if err := json.Unmarshal(fact.Payload, &record); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
		if record.ProjectID != job.ProjectID || record.UnitID != job.UnitID || record.RegistrySeq != job.RegistrySeq ||
			record.GenerationID != job.ID || strings.TrimSpace(record.Evidence) == "" {
			continue
		}
		task, unique := plan.Find(record.TaskID)
		if !unique || !plan.CanRecordCompletion(task, fact.Actor) {
			continue
		}
		// 旧记录依靠执行人匹配分工。新记录同时写入分工，保留实际提交人供核对。
		assigned := plan.AssignedRole(task)
		if (record.ResponsibleRole == "" && assigned != fact.Actor) ||
			(record.ResponsibleRole != "" && assigned != record.ResponsibleRole) {
			continue
		}
		// 只认当时已满足依赖的首条证据。后续事实不能倒过来给提前录入的证据补授权。
		if status, _ := plan.Readiness(task, hasCompletion); status == domain.BacklogTaskReady {
			completions[task.ID] = TaskCompletionFromFact(fact, record)
		}
	}
	return completions, nil
}
