package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactBacklogGenerationRequested = "backlog.generation.requested"
	FactBacklogGenerationGuard     = "backlog.generation.guard"
	FactBacklogGenerationFinished  = "backlog.generation.finished"
	// 草稿修订与确认（#160）：修订叠在生成结果上得到当前版本，确认锁住版本与输入快照。
	FactBacklogGenerationEdited    = "backlog.generation.edited"
	FactBacklogGenerationConfirmed = "backlog.generation.confirmed"
	FactBacklogGenerationRejected  = "backlog.generation.rejected"

	BacklogGenerationQueued    = "queued"
	BacklogGenerationGenerated = "generated"
	BacklogGenerationFailed    = "failed"

	BacklogGenerationTrackedWorkflow = 2

	// UnitsLog 是单元登记所在那本账的名字。接口侧与服务主账本同层（空前缀），
	// 工作流活动里要按「登记那本账」去读凭据，不能拿自己那本隔离账冒充。
	UnitsLog = "units"
)

type BacklogGenerationRequest struct {
	Mode                string               `json:"mode,omitempty"`
	ID                  string               `json:"id"`
	ProjectID           string               `json:"projectId"`
	UnitID              string               `json:"unitId"`
	RegistrySeq         int                  `json:"registrySeq"`
	SnapshotSeq         int                  `json:"snapshotSeq"`
	SnapshotHash        string               `json:"snapshotHash"`
	WorkflowVersion     int                  `json:"workflowVersion,omitempty"`
	RetryOf             string               `json:"retryOf,omitempty"`
	TaskContract        *BacklogTaskContract `json:"taskContract,omitempty"`
	TaskContractVersion int                  `json:"taskContractVersion,omitempty"`
}

type BacklogGenerationReservationRecord struct {
	BacklogGenerationRequest
	Action BacklogDraftAction `json:"action,omitzero"`
}

// SameReservation 比较事实与 Dapr 输入中的契约正文，指针地址在反序列化后会变化。
func (request BacklogGenerationRequest) SameReservation(other BacklogGenerationRequest) bool {
	sameTask := request.TaskContract.equal(other.TaskContract)
	request.TaskContract, other.TaskContract = nil, nil
	return sameTask && request == other
}

type BacklogGenerationResult struct {
	ID      string               `json:"id"`
	Draft   *domain.BacklogDraft `json:"draft,omitempty"`
	Workers []string             `json:"workers,omitempty"`
	Error   string               `json:"error,omitempty"`
	Stage   string               `json:"stage,omitempty"`
}

type BacklogGeneration struct {
	BacklogGenerationRequest
	By            string
	At            string
	Status        string
	Draft         *domain.BacklogDraft
	Workers       []string
	Error         string
	Stage         string
	RootID        string
	Attempt       int
	Retried       bool
	StartedAt     string
	FinishedAt    string                     `json:"-"`
	FinishedSeq   int                        `json:"-"`
	Confirmations []BacklogConfirmationEvent `json:"-"`
	HumanActions  []BacklogHumanAction       `json:"-"`
	Rejection     *BacklogDraftRejection     `json:"-"`
	Progress      *BacklogGenerationProgress

	// Current 是生成结果叠上全部修订之后的草稿；Revision 是最后一次修订的序号。
	// Confirmed 是确认事实的序号（0 = 没确认），ConfirmedDraft 是确认时锁住的那一版。
	Current           domain.BacklogDraft
	Revision          int
	Confirmed         int
	ConfirmedDraft    *domain.BacklogDraft
	ConfirmedBy       string
	ConfirmedAt       string
	ConfirmedSnapshot *domain.BacklogConfirmedSnapshot

	progressOrder int
}

type BacklogConfirmationEvent struct {
	Seq      int
	At       string
	By       string
	Snapshot domain.BacklogConfirmedSnapshot
}

// ProjectBacklogGenerations 仅投影同项目中两条账本都确认的预约。一次半提交
// 即使落在 PBC 账本，也不能驱动 Agent 或给前端报为已预约。
func ProjectBacklogGenerations(project, unit, registryLog string, registryFacts, unitFacts []Fact) ([]BacklogGeneration, error) {
	proofFacts := unitFacts
	if unit == registryLog && len(registryFacts) > len(unitFacts) {
		// 读历史草稿时单元链可能截在确认序号；同链凭据紧跟在确认之后。
		proofFacts = registryFacts
	}
	guards, err := backlogAppendProofs(unit, registryLog, FactBacklogGenerationGuard, registryFacts, proofFacts)
	if err != nil {
		return nil, err
	}
	var jobs []BacklogGeneration
	index := map[string]int{}
	for _, fact := range unitFacts {
		switch fact.Type {
		case FactBacklogGenerationRequested:
			if registryLog != unit && !hasBacklogGuard(guards, fact) {
				continue
			}
			var reservation BacklogGenerationReservationRecord
			if err := json.Unmarshal(fact.Payload, &reservation); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			request := reservation.BacklogGenerationRequest
			if reservation.Action.Opinion != "" && (request.RetryOf == "" || !hasBacklogGuard(guards, fact)) {
				continue
			}
			if _, exists := index[request.ID]; exists || request.ProjectID != project || request.UnitID != unit || request.ID == "" {
				continue
			}
			job := BacklogGeneration{
				BacklogGenerationRequest: request,
				By:                       fact.Actor, At: fact.At, Status: BacklogGenerationQueued,
				RootID: request.ID, Attempt: 1,
			}
			if request.RetryOf != "" {
				parentIndex, ok := index[request.RetryOf]
				if !ok || !validBacklogRetry(jobs[parentIndex], request) {
					continue
				}
				parent := &jobs[parentIndex]
				parent.Retried = true
				job.RootID, job.Attempt = parent.RootID, parent.Attempt+1
				job.HumanActions = append(job.HumanActions, NewBacklogHumanAction(fact, "generation.retried",
					reservation.Action.Opinion, parent.ID, job.ID, job.ID))
			}
			index[request.ID] = len(jobs)
			jobs = append(jobs, job)

		case FactBacklogGenerationProgressed:
			var event backlogGenerationProgressEvent
			if err := json.Unmarshal(fact.Payload, &event); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			if i, ok := index[event.ID]; ok {
				jobs[i].applyProgress(event, fact.At)
			}

		case FactBacklogGenerationFinished:
			var result BacklogGenerationResult
			if err := json.Unmarshal(fact.Payload, &result); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			i, ok := index[result.ID]
			if !ok || jobs[i].Status != BacklogGenerationQueued {
				continue
			}
			applyBacklogGenerationResult(&jobs[i], result)
			jobs[i].FinishedAt, jobs[i].FinishedSeq = fact.At, fact.Seq

		case FactBacklogGenerationEdited:
			// 旧记录可直接回放。已经标记为跨账本写入的事实必须有对应凭据。
			if strings.HasPrefix(fact.OpID, guardedAttemptPrefix) && !hasBacklogGuard(guards, fact) {
				continue
			}
			var edit backlogGenerationEditRecord
			if err := json.Unmarshal(fact.Payload, &edit); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			i, ok := index[edit.ID]
			if !ok || jobs[i].Draft == nil || fact.Seq <= jobs[i].Revision ||
				!edit.Action.matches(jobs[i].Revision) || (edit.Action.ExpectedRevision != nil && !hasBacklogGuard(guards, fact)) {
				continue
			}
			current, err := domain.ApplyBacklogDraftEdit(jobs[i].Current, edit.Edit, nil)
			if err != nil {
				return nil, fmt.Errorf("重放修订 %s 失败：%w", fact, err)
			}
			jobs[i].acceptDraftEdit(fact, current, edit.Action.Opinion)

		case FactBacklogGenerationConfirmed:
			// 旧记录可直接回放。已经标记为跨账本写入的事实必须有对应凭据。
			if strings.HasPrefix(fact.OpID, guardedAttemptPrefix) && !hasBacklogGuard(guards, fact) {
				continue
			}
			var confirmation backlogGenerationConfirmRecord
			if err := json.Unmarshal(fact.Payload, &confirmation); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			i, ok := index[confirmation.ID]
			if !ok || jobs[i].Draft == nil || fact.Seq <= jobs[i].Confirmed || jobs[i].Rejection != nil ||
				!confirmation.Action.matches(jobs[i].Revision) || (confirmation.Action.ExpectedRevision != nil && !hasBacklogGuard(guards, fact)) ||
				(confirmation.Action.Opinion != "" && !jobs[i].pendingDraft()) {
				continue
			}
			jobs[i].acceptDraftConfirmation(fact, confirmation.Snapshot, confirmation.Action.Opinion)

		case FactBacklogGenerationRejected:
			if !hasBacklogGuard(guards, fact) {
				continue
			}
			var rejection backlogGenerationRejectRecord
			if err := json.Unmarshal(fact.Payload, &rejection); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			i, ok := index[rejection.ID]
			if !ok || rejection.Action.Opinion == "" || rejection.Action.ExpectedRevision == nil ||
				!rejection.Action.matches(jobs[i].Revision) || !jobs[i].pendingDraft() {
				continue
			}
			jobs[i].acceptDraftRejection(fact, rejection.Action.Opinion)
		}
	}
	slices.Reverse(jobs)
	return jobs, nil
}

func validBacklogRetry(parent BacklogGeneration, request BacklogGenerationRequest) bool {
	// 一次失败只能派生一个子尝试。原登记和锁定凭据决定了可回读的输入。
	return parent.Status == BacklogGenerationFailed && !parent.Retried &&
		parent.RegistrySeq == request.RegistrySeq && parent.SnapshotSeq == request.SnapshotSeq &&
		parent.SnapshotHash == request.SnapshotHash &&
		(parent.TaskContract == nil || parent.TaskContract.equal(request.TaskContract))
}

func applyBacklogGenerationResult(job *BacklogGeneration, result BacklogGenerationResult) {
	if result.Draft != nil && result.Error == "" {
		job.Status, job.Draft, job.Workers = BacklogGenerationGenerated, result.Draft, result.Workers
		job.Current = *result.Draft
	} else {
		job.Status, job.Error, job.Stage = BacklogGenerationFailed, result.Error, result.Stage
	}
}

// FinishBacklogGeneration 保留首个完成结果。Dapr 活动可能重放，账本已有终态时
// 直接复用，避免因超时重试覆盖原草稿或再写入一份结果。
func (s *Store) FinishBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest, result BacklogGenerationResult) (BacklogGeneration, error) {
	if _, _, err := s.RegistryFacts(ctx, registryLog); err != nil {
		return BacklogGeneration{}, err
	}
	for range 6 {
		job, seq, err := s.loadBacklogGeneration(ctx, registryLog, request)
		if err != nil {
			return BacklogGeneration{}, err
		}
		if job.Status != BacklogGenerationQueued {
			return job, nil
		}

		result.ID = request.ID
		fact, err := s.AppendOp(ctx, request.UnitID, request.ID+"/finish", FactBacklogGenerationFinished, "i3-backlog", result,
			AppendCondition{AfterSeq: seq})
		if errors.Is(err, ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return BacklogGeneration{}, err
		}
		var written BacklogGenerationResult
		if err := json.Unmarshal(fact.Payload, &written); err != nil {
			return BacklogGeneration{}, err
		}
		applyBacklogGenerationResult(&job, written)
		job.FinishedAt, job.FinishedSeq = fact.At, fact.Seq
		return job, nil
	}
	return BacklogGeneration{}, ErrAppendBusy
}

// RegistryFacts 读单元登记那本账，返回事实和凭据上写着的账本名。
//
// 隔离实例里单元登记落在主账本（空前缀）上：seed 与项目创建都经 Shared 写 units，
// 按设计「登记在服务主账本上，隔离前缀只管交付事实」。主账本上那本 units
// 因此会一直长（每套实例都往里加），但它是**唯一**的登记来源：以前这里先读本账，
// 本账里种子写下的 brd 事实一非空就去读主账本，结果种子与 BRD 当成了登记，
// 本实例刚登记的单元反而漏掉（#161 验收第 1 条）。
//
// 名字要与凭据一致：凭据落在登记那本账上（主账本），名字因此是不带前缀的 units。
func (s *Store) RegistryFacts(ctx context.Context, registryLog string) ([]Fact, string, error) {
	if s.prefix == "" {
		facts, err := s.Load(ctx, registryLog)
		return facts, registryLog, err
	}
	// 主账本上的登记用不带前缀的名字：本账解析出的 selftest/units 拿去主账本只会读到空账。
	rootName := strings.TrimPrefix(registryLog, s.prefix)
	facts, err := s.Shared().Load(ctx, rootName)
	return facts, rootName, err
}

func (s *Store) loadBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest) (BacklogGeneration, int, error) {
	return loadBacklogGenerationOn(ctx, s, s, registryLog, request)
}

// loadBacklogGenerationOn 用 s 读登记、判预约，用 units 读单元事实：
// 调用方可能是已经换到主账本的 Store（凭据、进度都在主账本上），
// 单元链这时要回到工作项自己那本账上去读，拿主账本读只能读到空账（#161 验收）。
func loadBacklogGenerationOn(ctx context.Context, s, units *Store, registryLog string, request BacklogGenerationRequest) (BacklogGeneration, int, error) {
	registry, name, err := s.RegistryFacts(ctx, registryLog)
	if err != nil {
		return BacklogGeneration{}, 0, err
	}
	// 单元事实一律读本账：隔离实例里工作流写的是本账，哪怕登记是在根账本上读到的。
	// 拿 registry 当事实源只在「本来就该读本账」时成立，填进来会把根账上的登记事实
	// 当成单元链重放，预约号对不上，收尾时报「找不到已预约的生成任务」。
	facts := registry
	if request.UnitID != registryLog {
		facts, err = units.Load(ctx, request.UnitID)
		if err != nil {
			return BacklogGeneration{}, 0, err
		}
	}
	jobs, err := ProjectBacklogGenerations(request.ProjectID, request.UnitID, name, registry, facts)
	if err != nil {
		return BacklogGeneration{}, 0, err
	}
	for _, job := range jobs {
		if job.BacklogGenerationRequest.SameReservation(request) {
			return job, len(facts), nil
		}
	}
	return BacklogGeneration{}, 0, errors.New("找不到已预约的 Backlog 生成任务")
}
