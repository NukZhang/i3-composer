package store

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

var sessionEvidenceKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

const (
	SessionPilotIndex           = "@session/pilot-index"
	FactSessionIndexed          = "session.indexed"
	FactSessionBound            = "session.bound"
	// FactSessionRebound 是对话中途建好项目后的补绑（Gitee #IL31O0）。它与 session.bound
	// 只差一个事实类型：绑定形状与权限判定完全一致，但「不是创建时就有的」这件事要能
	// 从账本本身读出来——页面据此把绑定前的单轮转录与绑定后的事件流一起呈现。
	// 旧账本没有这条事实，重放结果与以前逐字节相同。
	FactSessionRebound = "session.rebound"
	FactSessionMessagePosted    = "message.posted"
	FactSessionTurnStarted      = "session.turn.started"
	FactSessionTurnFailed       = "session.turn.failed"
	FactSessionEvidenceRecorded = "session.evidence.recorded"
)

type SessionIndexed struct {
	SessionID string `json:"sessionId"`
}

// SessionAttachmentRef 是随消息提交的一份文本附件在私有转录目录里的引用（Gitee #IL2D3O）。
// 账本只存元数据与 digest，正文另存私有内容寻址目录，与消息正文同一套归属与校验。
// Kind 用 markdown / text / json 三档表述，前端据此显示类型标签。
type SessionAttachmentRef struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Digest string `json:"digest"`
	Bytes  int64  `json:"bytes"`
}

type SessionMessage struct {
	ID          string                     `json:"messageId"`
	Mode        string                     `json:"mode"`
	Ref         SessionTranscriptRef       `json:"ref"`
	PageContext *domain.SessionPageContext `json:"pageContext,omitempty"`
	// Attachments 是可选字段：旧账本里没有它的事实照常投影为空列表（向后兼容）。
	Attachments []SessionAttachmentRef `json:"attachments,omitempty"`
	// Model 是本轮请求的模型名（Gitee #IL2D3K），空表示用部署默认模型。
	// 它只是这一轮的参数，不进 DraftVersion。
	Model string `json:"model,omitempty"`
}

type SessionMessageRecord struct {
	SessionMessage
	Actor string
	State string
	Code  string
}

type SessionTurnFailure struct {
	MessageID string `json:"messageId"`
	Code      string `json:"code"`
	Unknown   bool   `json:"unknown,omitempty"`
}

type SessionTurnStarted struct {
	MessageID   string `json:"messageId"`
	ExecutionID string `json:"executionId,omitempty"`
}

// SessionNavTarget 为证据与工具卡片预留前端页面跳转定位契约（对话 → 页面协作）。
type SessionNavTarget struct {
	View      string `json:"view,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	UnitID    string `json:"unitId,omitempty"`
	ItemID    string `json:"itemId,omitempty"`
	Artifact  string `json:"artifact,omitempty"`
	Label     string `json:"label,omitempty"`
	Href      string `json:"href,omitempty"`
}

// SessionEvidence 由服务端可信生产者在校验来源后落链。
type SessionEvidence struct {
	Kind      string            `json:"kind"` // tool | artifact | decision | navigation | decision_result
	ID        string            `json:"id"`
	State     string            `json:"state,omitempty"`
	Name      string            `json:"name,omitempty"`
	ToolName  string            `json:"toolName,omitempty"`
	Status    string            `json:"status,omitempty"` // ok | error
	Digest    string            `json:"digest,omitempty"`
	Level     string            `json:"level,omitempty"`
	Summary   string            `json:"summary,omitempty"`
	NavTarget *SessionNavTarget `json:"navTarget,omitempty"`
}

type SessionEventRecord struct {
	Seq           int
	At            string
	Kind          string
	MessageID     string
	TurnID        string
	State         string
	Speaker       string
	Code          string
	Unknown       bool
	Ref           SessionTranscriptRef
	Attachments   []SessionAttachmentRef
	Evidence      SessionEvidence
	ActionKind    string
	ActionPayload json.RawMessage
	Meta          map[string]any
}

func (v *SessionView) FindMessage(id string) *SessionMessageRecord {
	for i := range v.Messages {
		if v.Messages[i].ID == id {
			return &v.Messages[i]
		}
	}
	return nil
}

func sessionMessageError(f Fact) error {
	return fmt.Errorf("会话消息事实无效，序号 %d", f.Seq)
}

func (v *SessionView) event(f Fact, kind, messageID string) SessionEventRecord {
	v.Session.LastActiveAt = f.At
	return SessionEventRecord{Seq: f.Seq, At: f.At, Kind: kind, MessageID: messageID}
}

func (v *SessionView) projectSessionMessage(f Fact) error {
	if f.Type == FactSessionBound || f.Type == FactSessionRebound {
		// session.bound 只出现一次，且必须是第二条（创建即绑定）。补绑用 session.rebound
		// 单独表达（Gitee #IL31O0）：它允许出现在任意后续序号上——前面可能已有自由会话的
		// 单轮转录；同样只允许一次，绑定形状与权限判定和 session.bound 完全一致。
		var binding domain.SessionBinding
		if err := json.Unmarshal(f.Payload, &binding); err != nil || v.Session.ID == "" || v.Session.Binding != nil ||
			binding.ProjectID == "" || binding != domain.CoordinatorSessionBinding(binding.ProjectID, v.Session.ID) ||
			(f.Type == FactSessionBound && f.Seq != 2) {
			return sessionMessageError(f)
		}
		v.Session.Binding = &binding
		v.Session.Rebound = f.Type == FactSessionRebound
		return nil
	}
	if v.Session.ID == "" {
		return sessionMessageError(f)
	}
	switch f.Type {
	case FactSessionMessagePosted:
		var message SessionMessage
		if err := json.Unmarshal(f.Payload, &message); err != nil || message.ID == "" || message.Mode != "queue" ||
			v.FindMessage(message.ID) != nil || v.FindSteer(message.ID) != nil || !artifacts.ValidDigest(message.Ref.Digest) || message.Ref.Bytes <= 0 ||
			!domain.HumanDecisionActor(f.Actor) || !validSessionAttachments(message.Attachments) {
			return sessionMessageError(f)
		}
		v.LastActor = f.Actor
		v.Messages = append(v.Messages, SessionMessageRecord{SessionMessage: message, Actor: f.Actor, State: "queued"})
		e := v.event(f, "text", message.ID)
		e.State, e.Speaker, e.Ref, e.Attachments = "queued", "human", message.Ref, message.Attachments
		v.Events = append(v.Events, e)
	case FactSessionTurnStarted:
		var started SessionTurnStarted
		if err := json.Unmarshal(f.Payload, &started); err != nil || v.Active != "" ||
			(started.ExecutionID != "" && !sessionEvidenceKey.MatchString(started.ExecutionID)) {
			return sessionMessageError(f)
		}
		for i := range v.Messages {
			if message := &v.Messages[i]; message.State == "queued" {
				if message.ID != started.MessageID {
					return sessionMessageError(f)
				}
				message.State, v.Active = "running", message.ID
				v.ExecutionID = started.ExecutionID
				e := v.event(f, "progress", message.ID)
				e.State = "claimed"
				v.Events = append(v.Events, e)
				return nil
			}
		}
		return sessionMessageError(f)
	case FactSessionTurnFailed:
		var failed SessionTurnFailure
		if err := json.Unmarshal(f.Payload, &failed); err != nil || !sessionEvidenceKey.MatchString(failed.Code) {
			return sessionMessageError(f)
		}
		return v.finishSessionMessage(f, failed.MessageID, SessionTranscriptRef{}, failed.Code, failed.Unknown)
	case FactSessionEvidenceRecorded:
		var evidence SessionEvidence
		if err := json.Unmarshal(f.Payload, &evidence); err != nil || !sessionEvidenceKey.MatchString(evidence.ID) || !evidence.valid() {
			return sessionMessageError(f)
		}
		e := v.event(f, evidence.Kind, "")
		e.Evidence = evidence
		v.Events = append(v.Events, e)
	}
	return nil
}

func (v *SessionView) finishSessionMessage(f Fact, id string, ref SessionTranscriptRef, code string, unknown bool) error {
	if id == "" || v.Active != id {
		return sessionMessageError(f)
	}
	v.Active = ""
	v.ExecutionID = ""
	v.Runtime = domain.SessionRuntimeBinding{}
	message := v.FindMessage(id)
	if message == nil {
		return sessionMessageError(f)
	}
	if code != "" {
		message.State = "failed"
		message.Code = code
		e := v.event(f, "error", id)
		e.Code, e.Unknown = code, unknown
		v.Events = append(v.Events, e)
		return nil
	}
	message.State = "completed"
	e := v.event(f, "text", id)
	e.State, e.Speaker, e.Ref = "completed", "superagent", ref
	v.Events = append(v.Events, e)
	return nil
}

// validSessionAttachments 校验账本里附件引用的形状：旧事实没有该字段（nil）照常通过，
// 有值时每条都必须带合法文件名、文本类 Kind、有效 digest 与正字节数。上限在 BFF 入队时已校验，
// 投影只挡形状错误，避免损坏的引用把整条会话读成不可用。
func validSessionAttachments(list []SessionAttachmentRef) bool {
	if len(list) == 0 {
		return true
	}
	if len(list) > 8 {
		return false
	}
	for _, att := range list {
		if att.Name == "" || len(att.Name) > 255 || att.Kind != "markdown" && att.Kind != "text" && att.Kind != "json" ||
			!artifacts.ValidDigest(att.Digest) || att.Bytes <= 0 || att.Bytes > 512<<10 {
			return false
		}
	}
	return true
}

func (e SessionEvidence) valid() bool {
	switch e.Kind {
	case "tool":
		return sessionEvidenceKey.MatchString(e.Name) && (e.State == "completed" || e.State == "failed")
	case "artifact":
		return sessionEvidenceKey.MatchString(e.Name) && artifacts.ValidDigest(e.Digest)
	case "decision":
		return (e.Level == "L0" || e.Level == "L1" || e.Level == "L2") && (e.State == "requested" || e.State == "resolved")
	case "navigation":
		return e.NavTarget != nil && (e.NavTarget.View != "" || e.NavTarget.Href != "")
	case "decision_result":
		return sessionEvidenceKey.MatchString(e.Name) && (e.Status == "ok" || e.Status == "error" || e.State == "completed" || e.State == "failed")
	}
	return false
}
