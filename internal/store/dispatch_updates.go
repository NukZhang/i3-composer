package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactDispatchProgressed = "dispatch.progressed"
	FactDispatchCompleted  = "dispatch.completed"
	FactDispatchFailed     = "dispatch.failed"
	FactDispatchCancelled  = "dispatch.cancelled"
)

type dispatchUpdate struct {
	domain.DispatchUpdate
	DispatchID string               `json:"id"`
	From       domain.DispatchState `json:"from"`
	ClaimHash  string               `json:"claimHash,omitempty"`
}

type dispatchUpdateRecord struct {
	update dispatchUpdate
	fact   Fact
}

func (u dispatchUpdate) factType() string {
	switch u.State {
	case domain.DispatchRunning, domain.DispatchWaitingInput:
		return FactDispatchProgressed
	case domain.DispatchSucceeded:
		return FactDispatchCompleted
	case domain.DispatchFailed:
		return FactDispatchFailed
	case domain.DispatchCancelled:
		return FactDispatchCancelled
	default:
		return ""
	}
}

func (u dispatchUpdate) matches(other dispatchUpdate) bool {
	return u.DispatchID == other.DispatchID && u.ClaimHash == other.ClaimHash &&
		u.OperationID == other.OperationID && u.State == other.State && u.Note == other.Note &&
		u.Retryable == other.Retryable && slices.Equal(u.Artifacts, other.Artifacts)
}

func (v *dispatchProjection) applyUpdate(scope DispatchScope, f Fact) error {
	var update dispatchUpdate
	if json.Unmarshal(f.Payload, &update) != nil || !update.Valid() || f.Type != update.factType() {
		return ErrDispatchInvalid
	}
	record := v.byID[update.DispatchID]
	if record == nil || update.From != record.State || !record.State.CanTransitionTo(update.State) {
		return ErrDispatchConflict
	}
	if _, exists := record.updates[update.OperationID]; exists {
		return ErrDispatchConflict
	}
	actor, err := record.updateActor(scope, update)
	if err != nil || actor != f.Actor {
		return ErrDispatchForbidden
	}
	record.State, record.Retryable, record.Artifacts = update.State, update.Retryable, update.Artifacts
	record.updates[update.OperationID] = dispatchUpdateRecord{update: update, fact: f}
	return nil
}

func (r *dispatchRecord) updateActor(scope DispatchScope, update dispatchUpdate) (string, error) {
	if update.ClaimHash == "" && update.State == domain.DispatchCancelled {
		return scope.CoordinatorDispatchID, nil
	}
	if r.Claim == nil || update.ClaimHash != r.claimFact.Hash {
		return "", ErrDispatchForbidden
	}
	return r.AgentID, nil
}

// UpdateDispatch 只接受本进程从新领取得到的完成授权。回放领取事实不恢复该授权。
func (s *Store) UpdateDispatch(ctx context.Context, receipt DispatchClaimReceipt, update domain.DispatchUpdate) (Fact, error) {
	authority := receipt.authority
	if !receipt.Acquired || authority == nil || authority.ledgerPrefix != s.prefix {
		return Fact{}, ErrDispatchForbidden
	}
	return s.appendDispatchUpdate(ctx, authority.scope, dispatchUpdate{
		DispatchUpdate: update, DispatchID: authority.dispatchID, ClaimHash: authority.claimHash,
	})
}

// CancelDispatch 允许协调端终结已失去完成授权的作业，再按需要建立新的尝试。
func (s *Store) CancelDispatch(ctx context.Context, scope DispatchScope, dispatchID, opID, reason string) (Fact, error) {
	if err := s.authorizeDispatch(ctx, scope); err != nil {
		return Fact{}, err
	}
	return s.appendDispatchUpdate(ctx, scope, dispatchUpdate{
		DispatchUpdate: domain.DispatchUpdate{OperationID: opID, State: domain.DispatchCancelled, Note: reason},
		DispatchID:     dispatchID,
	})
}

func (s *Store) appendDispatchUpdate(ctx context.Context, scope DispatchScope, update dispatchUpdate) (Fact, error) {
	if !update.Valid() {
		return Fact{}, ErrDispatchInvalid
	}
	for {
		view, seq, err := s.loadDispatches(ctx, scope)
		if err != nil {
			return Fact{}, err
		}
		record := view.byID[update.DispatchID]
		if record == nil {
			return Fact{}, ErrDispatchConflict
		}
		actor, err := record.updateActor(scope, update)
		if err != nil {
			return Fact{}, err
		}
		if previous, exists := record.updates[update.OperationID]; exists {
			if previous.update.matches(update) {
				return previous.fact, nil
			}
			return Fact{}, ErrDispatchConflict
		}
		if !record.State.CanTransitionTo(update.State) {
			return Fact{}, ErrDispatchConflict
		}
		update.From = record.State
		fact, err := s.AppendOp(ctx, DispatchLedger(scope.GoalID), update.DispatchID+"/update/"+update.OperationID,
			update.factType(), actor, update, AppendCondition{AfterSeq: seq, requireNew: true})
		if !errors.Is(err, ErrSnapshotChanged) {
			return fact, err
		}
	}
}
