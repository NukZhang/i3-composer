package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactDispatchRequested = "dispatch.requested"
	FactDispatchClaimed   = "dispatch.claimed"
	dispatchLedgerPrefix  = "@dispatch/"
)

var (
	ErrDispatchForbidden = errors.New("store: 无权操作此 Goal 的 Dispatch")
	ErrDispatchInvalid   = errors.New("store: Dispatch 输入无效")
	ErrDispatchConflict  = errors.New("store: Dispatch 状态或作业身份冲突")
	coordinatorSessionID = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
)

func DispatchLedger(goalID string) string { return dispatchLedgerPrefix + goalID }

func IsPrivateAgentLedger(name string) bool {
	return IsSessionLedger(name) || strings.HasPrefix(name, dispatchLedgerPrefix)
}

// DispatchScope 由已通过 ISS-02 项目和主体校验的服务端调用方装配。
type DispatchScope struct {
	ProjectID             string
	GoalID                string
	CoordinatorDispatchID string
	CoordinatorSessionID  string
	OwnerDigest           string
}

type DispatchClaimReceipt struct {
	Fact Fact
	// 只有推进领取事实的调用持有启动权，重放只返回事实。
	Acquired  bool
	authority *dispatchAuthority
}

type dispatchAuthority struct {
	scope        DispatchScope
	claimHash    string
	dispatchID   string
	ledgerPrefix string
}

type dispatchClaimed struct {
	domain.DispatchClaim
	SessionID string `json:"sessionId"`
}

type dispatchRecord struct {
	domain.Dispatch
	requestFact Fact
	claimFact   Fact
	updates     map[string]dispatchUpdateRecord
}

type dispatchProjection struct {
	records  []*dispatchRecord
	byID     map[string]*dispatchRecord
	sessions map[string]bool
	jobs     map[string]bool
	trees    map[string]bool
}

func projectDispatches(scope DispatchScope, facts []Fact) (*dispatchProjection, error) {
	view := &dispatchProjection{
		byID: make(map[string]*dispatchRecord), sessions: make(map[string]bool),
		jobs: make(map[string]bool), trees: make(map[string]bool),
	}
	for _, f := range facts {
		if err := view.apply(scope, f); err != nil {
			return nil, fmt.Errorf("Dispatch 事实无效，序号 %d: %w", f.Seq, err)
		}
	}
	return view, nil
}

func (v *dispatchProjection) apply(scope DispatchScope, f Fact) error {
	switch f.Type {
	case FactDispatchRequested:
		var request domain.DispatchRequest
		if json.Unmarshal(f.Payload, &request) != nil || f.Actor != scope.CoordinatorDispatchID {
			return ErrDispatchInvalid
		}
		if err := v.checkRequest(scope, request); err != nil {
			return err
		}
		record := &dispatchRecord{
			Dispatch:    domain.Dispatch{DispatchRequest: request, State: domain.DispatchQueued},
			requestFact: f,
			updates:     make(map[string]dispatchUpdateRecord),
		}
		v.records = append(v.records, record)
		v.byID[request.ID] = record
		v.sessions[request.SessionID] = true
	case FactDispatchClaimed:
		var claim dispatchClaimed
		if json.Unmarshal(f.Payload, &claim) != nil {
			return ErrDispatchInvalid
		}
		record, err := v.checkClaim(claim.DispatchClaim)
		if err != nil {
			return err
		}
		if record.SessionID != claim.SessionID || f.Actor != record.AgentID {
			return ErrDispatchInvalid
		}
		record.Claim = &claim.DispatchClaim
		record.State = domain.DispatchClaimed
		record.claimFact = f
		v.jobs[claim.JobID] = true
		v.trees[claim.WorktreeID] = true
	default:
		return v.applyUpdate(scope, f)
	}
	return nil
}

func (v *dispatchProjection) checkRequest(scope DispatchScope, request domain.DispatchRequest) error {
	if !request.Valid() || request.GoalID != scope.GoalID ||
		request.ID == scope.CoordinatorDispatchID || request.SessionID == scope.CoordinatorSessionID {
		return ErrDispatchInvalid
	}
	if v.byID[request.ID] != nil || v.sessions[request.SessionID] {
		return ErrDispatchConflict
	}
	seen := make(map[string]bool, len(request.DependsOn))
	for _, id := range request.DependsOn {
		if v.byID[id] == nil || seen[id] {
			return ErrDispatchInvalid
		}
		seen[id] = true
	}
	if request.AttemptOf != "" {
		old := v.byID[request.AttemptOf]
		if old == nil || !sameDispatchWork(old.DispatchRequest, request) ||
			(old.State != domain.DispatchCancelled && (old.State != domain.DispatchFailed || !old.Retryable)) {
			return ErrDispatchConflict
		}
		for _, record := range v.records {
			if record.AttemptOf == old.ID {
				return ErrDispatchConflict
			}
		}
	}
	return nil
}

func sameDispatchWork(a, b domain.DispatchRequest) bool {
	return a.GoalID == b.GoalID && a.UnitID == b.UnitID && a.Stage == b.Stage &&
		a.AgentID == b.AgentID && slices.Equal(a.DependsOn, b.DependsOn)
}

func (v *dispatchProjection) checkClaim(claim domain.DispatchClaim) (*dispatchRecord, error) {
	if !claim.Valid() {
		return nil, ErrDispatchInvalid
	}
	record := v.byID[claim.DispatchID]
	if record == nil || record.State != domain.DispatchQueued || v.jobs[claim.JobID] || v.trees[claim.WorktreeID] {
		return nil, ErrDispatchConflict
	}
	for _, id := range record.DependsOn {
		if v.byID[id].State != domain.DispatchSucceeded {
			return nil, ErrDispatchConflict
		}
	}
	return record, nil
}

func (s *Store) authorizeDispatch(ctx context.Context, scope DispatchScope) error {
	if !coordinatorSessionID.MatchString(scope.CoordinatorSessionID) || !artifacts.ValidDigest(scope.OwnerDigest) {
		return ErrDispatchForbidden
	}
	facts, err := s.Load(ctx, SessionLedger(scope.CoordinatorSessionID))
	if err != nil {
		return err
	}
	view, err := ProjectSession(scope.CoordinatorSessionID, facts)
	if err != nil {
		return err
	}
	binding := view.Session.Binding
	if binding == nil || view.Session.AgentID != domain.SuperAgentID || view.OwnerDigest != scope.OwnerDigest || binding.ProjectID != scope.ProjectID ||
		binding.GoalID != scope.GoalID || binding.DispatchID != scope.CoordinatorDispatchID {
		return ErrDispatchForbidden
	}
	return nil
}

func (s *Store) loadDispatches(ctx context.Context, scope DispatchScope) (*dispatchProjection, int, error) {
	facts, err := s.Load(ctx, DispatchLedger(scope.GoalID))
	if err != nil {
		return nil, 0, err
	}
	view, err := projectDispatches(scope, facts)
	return view, len(facts), err
}

func (s *Store) Dispatches(ctx context.Context, scope DispatchScope) ([]domain.Dispatch, error) {
	if err := s.authorizeDispatch(ctx, scope); err != nil {
		return nil, err
	}
	view, _, err := s.loadDispatches(ctx, scope)
	if err != nil {
		return nil, err
	}
	output := make([]domain.Dispatch, 0, len(view.records))
	for _, record := range view.records {
		output = append(output, record.Dispatch)
	}
	return output, nil
}

// RequestDispatch 由已授权的协调端排队。会话绑定是历史事实，无需迁移旧会话。
func (s *Store) RequestDispatch(ctx context.Context, scope DispatchScope, request domain.DispatchRequest) (Fact, error) {
	if err := s.authorizeDispatch(ctx, scope); err != nil {
		return Fact{}, err
	}
	for {
		view, seq, err := s.loadDispatches(ctx, scope)
		if err != nil {
			return Fact{}, err
		}
		if record := view.byID[request.ID]; record != nil {
			old := record.DispatchRequest
			if sameDispatchWork(old, request) && old.SessionID == request.SessionID && old.AttemptOf == request.AttemptOf {
				return record.requestFact, nil
			}
			return Fact{}, ErrDispatchConflict
		}
		if err := view.checkRequest(scope, request); err != nil {
			return Fact{}, err
		}
		fact, err := s.AppendOp(ctx, DispatchLedger(scope.GoalID), request.ID+"/request", FactDispatchRequested,
			scope.CoordinatorDispatchID, request, AppendCondition{AfterSeq: seq, requireNew: true})
		if !errors.Is(err, ErrSnapshotChanged) {
			return fact, err
		}
	}
}

// ClaimDispatch 由 ISS-05 在准备并核验私有 Git 工作区后调用。调用端仅在
// err == nil 且 Acquired 时启动作业。
func (s *Store) ClaimDispatch(ctx context.Context, scope DispatchScope, claim domain.DispatchClaim) (DispatchClaimReceipt, error) {
	if err := s.authorizeDispatch(ctx, scope); err != nil {
		return DispatchClaimReceipt{}, err
	}
	if !claim.Valid() {
		return DispatchClaimReceipt{}, ErrDispatchInvalid
	}
	for {
		view, seq, err := s.loadDispatches(ctx, scope)
		if err != nil {
			return DispatchClaimReceipt{}, err
		}
		if record := view.byID[claim.DispatchID]; record != nil && record.Claim != nil {
			if *record.Claim == claim {
				return DispatchClaimReceipt{Fact: record.claimFact}, nil
			}
			return DispatchClaimReceipt{}, ErrDispatchConflict
		}
		record, err := view.checkClaim(claim)
		if err != nil {
			return DispatchClaimReceipt{}, err
		}
		payload := dispatchClaimed{DispatchClaim: claim, SessionID: record.SessionID}
		fact, err := s.AppendOp(ctx, DispatchLedger(scope.GoalID), claim.DispatchID+"/claim", FactDispatchClaimed,
			record.AgentID, payload, AppendCondition{AfterSeq: seq, requireNew: true})
		if errors.Is(err, ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return DispatchClaimReceipt{}, err
		}
		if err := ctx.Err(); err != nil {
			return DispatchClaimReceipt{}, err
		}
		return DispatchClaimReceipt{Fact: fact, Acquired: true, authority: &dispatchAuthority{
			scope: scope, claimHash: fact.Hash, dispatchID: claim.DispatchID, ledgerPrefix: s.prefix,
		}}, nil
	}
}
