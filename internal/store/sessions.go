package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactSessionCreated  = "session.created"
	FactSessionAppended = "session.appended"
	sessionLedgerPrefix = "@session/"
)

func SessionLedger(id string) string { return sessionLedgerPrefix + id }

func IsSessionLedger(name string) bool { return strings.HasPrefix(name, sessionLedgerPrefix) }

type SessionCreated struct {
	ID           string `json:"id"`
	AgentID      string `json:"agentId"`
	DraftVersion string `json:"draftVersion"`
	OwnerDigest  string `json:"ownerDigest"`
	Title        string `json:"title,omitempty"`
}

type SessionTranscriptRef struct {
	Digest string `json:"digest"`
	Bytes  int64  `json:"bytes"`
}

type SessionTurn struct {
	ID       string               `json:"turnId"`
	Kind     string               `json:"kind"`
	Status   string               `json:"status"`
	Ref      SessionTranscriptRef `json:"ref"`
	Model    string               `json:"model,omitempty"`
	Revision string               `json:"revision,omitempty"`
	// RequestedModel 是这一轮请求覆盖的模型（Gitee #IL2D3K），空表示用部署默认模型。
	// 与 Model（实际使用的模型）分开记：覆盖请求被拒或执行器回退时两者会不同。
	RequestedModel string `json:"requestedModel,omitempty"`
}

type SessionTurnRecord struct {
	SessionTurn
	Seq int    `json:"seq"`
	At  string `json:"at"`
}

type SessionView struct {
	Session     domain.Session
	OwnerDigest string
	CreatedBy   string
	LastActor   string
	Seq         int
	Turns       []SessionTurnRecord
	Messages    []SessionMessageRecord
	Active      string
	ExecutionID string
	ThreadID    string
	Runtime     domain.SessionRuntimeBinding
	Steers      []SessionSteerRecord
	// Decisions 是拍板（ISS-10）。它与消息、插话共处一条链：结论的 by 只能来自
	// 服务端会话，所以它与「谁在这个会话里说过什么」是同一种审计对象。
	Decisions []domain.DecisionRecord
	Events    []SessionEventRecord
}

// ProjectSession 只读事实，不必打开制品就能重放会话摘要和轮次索引。
func ProjectSession(id string, facts []Fact) (SessionView, error) {
	var view SessionView
	turnIDs := make(map[string]bool)
	for _, f := range facts {
		view.Seq = f.Seq
		switch f.Type {
		case FactSessionCreated:
			var p SessionCreated
			if json.Unmarshal(f.Payload, &p) != nil || p.ID != id || p.AgentID == "" ||
				!artifacts.ValidDigest(p.DraftVersion) || !artifacts.ValidDigest(p.OwnerDigest) ||
				view.Session.ID != "" || f.Seq != 1 {
				return SessionView{}, errors.New("会话创建事实无效")
			}
			view.OwnerDigest = p.OwnerDigest
			view.CreatedBy = f.Actor
			view.LastActor = f.Actor
			view.Session = domain.Session{
				ID: p.ID, AgentID: p.AgentID, DraftVersion: p.DraftVersion, Title: p.Title,
				CreatedAt: f.At, LastActiveAt: f.At,
			}
		case FactSessionAppended:
			var p SessionTurn
			if json.Unmarshal(f.Payload, &p) != nil || view.Session.ID == "" || p.ID == "" ||
				turnIDs[p.ID] || p.Kind != "text" || p.Status != "completed" ||
				!artifacts.ValidDigest(p.Ref.Digest) || p.Ref.Bytes <= 0 {
				return SessionView{}, fmt.Errorf("会话转录引用无效，序号 %d", f.Seq)
			}
			turnIDs[p.ID] = true
			// 只有「排队消息正在处理的那一轮」才用它收尾活动消息。自由会话的单轮转录
			// （绑定前后都可能追加，见 #IL31O0 的补绑）没有对应的 message.posted，
			// 不能拿它认领活动轮次；旧账本里绑定后不再有单轮转录，行为不变。
			if view.Active == p.ID {
				if err := view.finishSessionMessage(f, p.ID, p.Ref, "", false); err != nil {
					return SessionView{}, err
				}
			}
			if domain.HumanDecisionActor(f.Actor) {
				view.LastActor = f.Actor
			}
			view.Turns = append(view.Turns, SessionTurnRecord{SessionTurn: p, Seq: f.Seq, At: f.At})
			view.Session.LastActiveAt = f.At
		case FactSessionBound, FactSessionRebound, FactSessionMessagePosted, FactSessionSystemPosted, FactSessionTurnStarted, FactSessionTurnFailed, FactSessionEvidenceRecorded:
			if err := view.projectSessionMessage(f); err != nil {
				return SessionView{}, err
			}
		case FactSessionRuntimeBound, FactSessionSteerRequested, FactSessionSteerConsumed, FactSessionSteerUnknown:
			if err := view.projectSessionSteer(f); err != nil {
				return SessionView{}, err
			}
		// 拍板（ISS-10）：分级、证据与结论都只认账本事实，by 取事实的 actor。
		case FactDecisionRequested, FactDecisionResolved, FactDecisionExpired:
			if err := view.projectDecision(f); err != nil {
				return SessionView{}, err
			}
		}
	}
	view.Session.TurnCount = len(view.Turns)
	return view, nil
}
