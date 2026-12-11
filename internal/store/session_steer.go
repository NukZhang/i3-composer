package store

import (
	"encoding/json"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactSessionRuntimeBound   = "session.turn.runtime_bound"
	FactSessionSteerRequested = "session.steer.requested"
	FactSessionSteerConsumed  = "session.steer.consumed"
	FactSessionSteerUnknown   = "session.steer.unknown"
)

type SessionRuntimeBound struct {
	TurnID  string                       `json:"turnId"`
	Runtime domain.SessionRuntimeBinding `json:"runtime"`
}

type SessionSteerIntent struct {
	MessageID string                       `json:"messageId"`
	TurnID    string                       `json:"turnId"`
	Ref       SessionTranscriptRef         `json:"ref"`
	Runtime   domain.SessionRuntimeBinding `json:"runtime"`
}

type SessionSteerRecord struct {
	SessionSteerIntent
	State string
}

func (v *SessionView) FindSteer(id string) *SessionSteerRecord {
	for i := range v.Steers {
		if v.Steers[i].MessageID == id {
			return &v.Steers[i]
		}
	}
	return nil
}

func (b SessionRuntimeBound) ValidFor(v SessionView) bool {
	return v.Active != "" && b.TurnID == v.Active && v.ExecutionID != "" && b.Runtime.ExecutionID == v.ExecutionID &&
		sessionEvidenceKey.MatchString(b.Runtime.ThreadID) && sessionEvidenceKey.MatchString(b.Runtime.TurnID) &&
		(v.ThreadID == "" || v.ThreadID == b.Runtime.ThreadID)
}

func (i SessionSteerIntent) Confirms(e domain.ProjectSessionConsumption) bool {
	return i.MessageID == e.MessageID && i.Ref.Digest == e.InputDigest && i.Runtime == e.Runtime && artifacts.ValidDigest(e.EvidenceDigest)
}

func (v *SessionView) projectSessionSteer(f Fact) error {
	if v.Session.Binding == nil {
		return sessionMessageError(f)
	}
	switch f.Type {
	case FactSessionRuntimeBound:
		var b SessionRuntimeBound
		if json.Unmarshal(f.Payload, &b) != nil || !b.ValidFor(*v) || v.Runtime.TurnID != "" {
			return sessionMessageError(f)
		}
		v.Runtime, v.ThreadID = b.Runtime, b.Runtime.ThreadID
	case FactSessionSteerRequested:
		var i SessionSteerIntent
		if json.Unmarshal(f.Payload, &i) != nil || i.MessageID == "" || i.TurnID == "" || i.TurnID != v.Active ||
			i.Runtime.TurnID == "" || i.Runtime != v.Runtime || v.FindSteer(i.MessageID) != nil || v.FindMessage(i.MessageID) != nil ||
			!artifacts.ValidDigest(i.Ref.Digest) || i.Ref.Bytes <= 0 || !domain.HumanDecisionActor(f.Actor) {
			return sessionMessageError(f)
		}
		v.LastActor = f.Actor
		v.Steers = append(v.Steers, SessionSteerRecord{SessionSteerIntent: i, State: "pending"})
	case FactSessionSteerConsumed:
		var e domain.ProjectSessionConsumption
		if json.Unmarshal(f.Payload, &e) != nil {
			return sessionMessageError(f)
		}
		steer := v.FindSteer(e.MessageID)
		if steer == nil || steer.State != "pending" || !steer.Confirms(e) {
			return sessionMessageError(f)
		}
		steer.State = "steered"
		event := v.event(f, "text", steer.MessageID)
		event.State, event.Speaker, event.Ref, event.TurnID = "steered", "human", steer.Ref, steer.TurnID
		v.Events = append(v.Events, event)
	case FactSessionSteerUnknown:
		var resolution struct {
			MessageID string `json:"messageId"`
		}
		if json.Unmarshal(f.Payload, &resolution) != nil {
			return sessionMessageError(f)
		}
		steer := v.FindSteer(resolution.MessageID)
		if steer == nil || steer.State != "pending" {
			return sessionMessageError(f)
		}
		steer.State = "unknown"
		event := v.event(f, "error", steer.MessageID)
		event.Code, event.Unknown, event.TurnID = "SESSION_STEER_UNKNOWN", true, steer.TurnID
		v.Events = append(v.Events, event)
	}
	return nil
}
