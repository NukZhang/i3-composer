package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 草稿修订与确认（US-018，issue #160）。
//
// 修订与确认各自是一条事实，都挂在生成记录下：修订表落原文，重放时逐条叠到生成结果上；
// 确认落「哪一版草稿、哪一个输入快照」，于是「已确认的是不是当前版本」只需比较序号。
// 两边都用生成记录所在账本的下一条序号做 CAS：两个人同时保存时，后来的那一位
// 在旧修订之上重算，而不是把它覆盖掉。

type backlogGenerationEditRecord struct {
	ID     string                  `json:"id"`
	Edit   domain.BacklogDraftEdit `json:"edit"`
	Action BacklogDraftAction      `json:"action,omitzero"`
}

type backlogGenerationConfirmRecord struct {
	ID       string                          `json:"id"`
	Snapshot domain.BacklogConfirmedSnapshot `json:"snapshot"`
	Action   BacklogDraftAction              `json:"action,omitzero"`
}

type BacklogDraftAction struct {
	Opinion          string `json:"opinion,omitempty"`
	ExpectedRevision *int   `json:"expectedRevision,omitempty"`
}

type backlogGenerationRejectRecord struct {
	ID     string             `json:"id"`
	Action BacklogDraftAction `json:"action"`
}

type BacklogDraftRejection struct {
	Seq      int    `json:"seq"`
	At       string `json:"at"`
	Role     string `json:"role"`
	Opinion  string `json:"opinion,omitempty"`
	Revision int    `json:"revision"`
}

func (a BacklogDraftAction) matches(revision int) bool {
	if a.ExpectedRevision == nil {
		return a.Opinion == ""
	}
	return *a.ExpectedRevision == revision
}

func (job *BacklogGeneration) draftVersion() string {
	if job.Revision > 0 {
		return BacklogVersionSeq(job.Revision)
	}
	return BacklogVersionSeq(job.FinishedSeq)
}

func (job *BacklogGeneration) acceptDraftEdit(fact Fact, current domain.BacklogDraft, opinion string) {
	before := job.draftVersion()
	job.Current, job.Revision, job.Rejection = current, fact.Seq, nil
	job.HumanActions = append(job.HumanActions, NewBacklogHumanAction(fact, "draft.edited", opinion, before, job.draftVersion(), job.ID))
}

func (job *BacklogGeneration) acceptDraftConfirmation(fact Fact, snapshot domain.BacklogConfirmedSnapshot, opinion string) {
	draft := job.Current
	job.Confirmed, job.ConfirmedDraft = fact.Seq, &draft
	job.ConfirmedBy, job.ConfirmedAt, job.ConfirmedSnapshot = fact.Actor, fact.At, &snapshot
	job.Confirmations = append(job.Confirmations, BacklogConfirmationEvent{Seq: fact.Seq, At: fact.At, By: fact.Actor, Snapshot: snapshot})
	version := job.draftVersion()
	job.HumanActions = append(job.HumanActions, NewBacklogHumanAction(fact, "draft.confirmed", opinion, version, version, job.ID))
}

func (job *BacklogGeneration) pendingDraft() bool {
	return job.Status == BacklogGenerationGenerated && job.Draft != nil && job.Rejection == nil &&
		!domain.ConfirmedEdition(job.Revision, job.Confirmed)
}

func (job *BacklogGeneration) acceptDraftRejection(fact Fact, opinion string) {
	job.Rejection = &BacklogDraftRejection{Seq: fact.Seq, At: fact.At, Role: fact.Actor, Opinion: opinion, Revision: job.Revision}
	version := job.draftVersion()
	job.HumanActions = append(job.HumanActions, NewBacklogHumanAction(fact, "draft.rejected", opinion, version, version, job.ID))
}

// EditBacklogGeneration 追加一条修订。调用方先算好修订后的草稿与核对结果；
// 这里只负责在游标没变时落账，回来的是叠上新修订之后的生成记录。
func (s *Store) EditBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest,
	edit domain.BacklogDraftEdit, actor string, isRole func(string) bool, action BacklogDraftAction, original *AppendCondition) (BacklogGeneration, error) {
	if edit.Empty() {
		return BacklogGeneration{}, errors.New("修订表是空的")
	}
	for range 6 {
		// registryLog 指的是单元登记所在的那本账（服务主账本）。本实例跑在隔离前缀上时，
		// 这本账不在 s 的前缀下：带前缀去读只会拿到空游标，凭据也就指错了链。
		registry, _, err := s.RegistryFacts(ctx, registryLog)
		if err != nil {
			return BacklogGeneration{}, err
		}
		job, cursor, err := s.loadBacklogGeneration(ctx, registryLog, request)
		if err != nil {
			return BacklogGeneration{}, err
		}
		if job.Status != BacklogGenerationGenerated {
			return job, fmt.Errorf("%w：这次生成还没有可修订的草稿", ErrEditNotReady)
		}
		if !action.matches(job.Revision) || (original != nil && cursor != original.AfterSeq) {
			return job, ErrSnapshotChanged
		}
		// 先在本进程内叠一次：修订挂到不存在的对象上时，不能等重放才发现。
		current, err := domain.ApplyBacklogDraftEdit(job.Current, edit, isRole)
		if err != nil {
			return job, fmt.Errorf("%w：%v", ErrEditInvalid, err)
		}
		condition := AppendCondition{AfterSeq: cursor, Guard: &AppendGuard{Ledger: registryLog, AfterSeq: len(registry), ProofType: FactBacklogGenerationGuard}}
		if original != nil {
			condition = *original
		}
		fact, err := s.Append(ctx, request.UnitID, FactBacklogGenerationEdited, actor,
			backlogGenerationEditRecord{ID: request.ID, Edit: edit, Action: action}, condition)
		if original == nil && (errors.Is(err, ErrSnapshotChanged) || errors.Is(err, ErrGuardCommitUnknown)) {
			// 账本或凭据变了：重读后再判一次，修订表本身是确定的。
			continue
		}
		if err != nil {
			return BacklogGeneration{}, err
		}
		job.acceptDraftEdit(fact, current, action.Opinion)
		return job, nil
	}
	return BacklogGeneration{}, ErrAppendBusy
}

// ConfirmBacklogGeneration 确认当前版本：锁住草稿与输入快照。
// 确认也要 CAS：确认的必须是读取时看到的那一版草稿，期间有人保存了修订就得重新确认。
func (s *Store) ConfirmBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest,
	snapshot domain.BacklogConfirmedSnapshot, actor string, condition AppendCondition, action BacklogDraftAction) (BacklogGeneration, error) {
	job, cursor, err := s.loadBacklogGeneration(ctx, registryLog, request)
	if err != nil {
		return BacklogGeneration{}, err
	}
	if cursor != condition.AfterSeq || !action.matches(job.Revision) {
		return BacklogGeneration{}, ErrSnapshotChanged
	}
	if job.Status != BacklogGenerationGenerated {
		return job, fmt.Errorf("%w：这次生成还没有可确认的草稿", ErrEditNotReady)
	}
	if job.Rejection != nil || (action.Opinion != "" && !job.pendingDraft()) {
		return job, ErrDraftDecisionClosed
	}
	fact, err := s.Append(ctx, request.UnitID, FactBacklogGenerationConfirmed, actor,
		backlogGenerationConfirmRecord{ID: request.ID, Snapshot: snapshot, Action: action}, condition)
	if err != nil {
		return BacklogGeneration{}, err
	}
	job.acceptDraftConfirmation(fact, snapshot, action.Opinion)
	return job, nil
}

func (s *Store) RejectBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest,
	actor string, condition AppendCondition, action BacklogDraftAction) (BacklogGeneration, error) {
	job, cursor, err := s.loadBacklogGeneration(ctx, registryLog, request)
	if err != nil {
		return job, err
	}
	if cursor != condition.AfterSeq || !action.matches(job.Revision) {
		return job, ErrSnapshotChanged
	}
	if action.Opinion == "" || action.ExpectedRevision == nil || condition.Guard == nil {
		return job, ErrEditInvalid
	}
	if !job.pendingDraft() {
		return job, ErrDraftDecisionClosed
	}
	fact, err := s.Append(ctx, request.UnitID, FactBacklogGenerationRejected, actor,
		backlogGenerationRejectRecord{ID: request.ID, Action: action}, condition)
	if err != nil {
		return job, err
	}
	job.acceptDraftRejection(fact, action.Opinion)
	return job, nil
}

var ErrDraftDecisionClosed = errors.New("当前草稿已作出决定，请先保存新的修订")

// ErrEditNotReady 表示生成记录还没有草稿或已经失败：修订与确认都无从谈起。
var ErrEditNotReady = errors.New("生成记录没有可操作的草稿")

// ErrEditInvalid 表示修订表里有找不到的对象。
var ErrEditInvalid = errors.New("修订表无效")
