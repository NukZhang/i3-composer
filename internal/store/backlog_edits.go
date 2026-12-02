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
	ID   string                  `json:"id"`
	Edit domain.BacklogDraftEdit `json:"edit"`
}

type backlogGenerationConfirmRecord struct {
	ID       string                          `json:"id"`
	Snapshot domain.BacklogConfirmedSnapshot `json:"snapshot"`
}

// EditBacklogGeneration 追加一条修订。调用方先算好修订后的草稿与核对结果；
// 这里只负责在游标没变时落账，回来的是叠上新修订之后的生成记录。
func (s *Store) EditBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest,
	edit domain.BacklogDraftEdit, actor string, isRole func(string) bool) (BacklogGeneration, error) {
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
		// 先在本进程内叠一次：修订挂到不存在的对象上时，不能等重放才发现。
		if _, err := domain.ApplyBacklogDraftEdit(job.Current, edit, isRole); err != nil {
			return job, fmt.Errorf("%w：%v", ErrEditInvalid, err)
		}
		fact, err := s.Append(ctx, request.UnitID, FactBacklogGenerationEdited, actor,
			backlogGenerationEditRecord{ID: request.ID, Edit: edit},
			AppendCondition{AfterSeq: cursor, Guard: &AppendGuard{Ledger: registryLog, AfterSeq: len(registry), ProofType: FactBacklogGenerationGuard}})
		if errors.Is(err, ErrSnapshotChanged) || errors.Is(err, ErrGuardCommitUnknown) {
			// 账本或凭据变了：重读后再判一次，修订表本身是确定的。
			continue
		}
		if err != nil {
			return BacklogGeneration{}, err
		}
		current, err := domain.ApplyBacklogDraftEdit(job.Current, edit, isRole)
		if err != nil {
			return BacklogGeneration{}, err
		}
		job.Current, job.Revision = current, fact.Seq
		return job, nil
	}
	return BacklogGeneration{}, ErrAppendBusy
}

// ConfirmBacklogGeneration 确认当前版本：锁住草稿与输入快照。
// 确认也要 CAS：确认的必须是读取时看到的那一版草稿，期间有人保存了修订就得重新确认。
func (s *Store) ConfirmBacklogGeneration(ctx context.Context, registryLog string, request BacklogGenerationRequest,
	snapshot domain.BacklogConfirmedSnapshot, actor string) (BacklogGeneration, error) {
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
			return job, fmt.Errorf("%w：这次生成还没有可确认的草稿", ErrEditNotReady)
		}
		fact, err := s.Append(ctx, request.UnitID, FactBacklogGenerationConfirmed, actor,
			backlogGenerationConfirmRecord{ID: request.ID, Snapshot: snapshot},
			AppendCondition{AfterSeq: cursor, Guard: &AppendGuard{Ledger: registryLog, AfterSeq: len(registry), ProofType: FactBacklogGenerationGuard}})
		if errors.Is(err, ErrSnapshotChanged) || errors.Is(err, ErrGuardCommitUnknown) {
			continue
		}
		if err != nil {
			return BacklogGeneration{}, err
		}
		draft := job.Current
		job.Confirmed, job.ConfirmedDraft = fact.Seq, &draft
		job.ConfirmedBy, job.ConfirmedAt = fact.Actor, fact.At
		job.ConfirmedSnapshot = &snapshot
		return job, nil
	}
	return BacklogGeneration{}, ErrAppendBusy
}

// ErrEditNotReady 表示生成记录还没有草稿或已经失败：修订与确认都无从谈起。
var ErrEditNotReady = errors.New("生成记录没有可操作的草稿")

// ErrEditInvalid 表示修订表里有找不到的对象。
var ErrEditInvalid = errors.New("修订表无效")
