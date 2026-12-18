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
	SessionPilotIndex  = "@session/pilot-index"
	FactSessionIndexed = "session.indexed"
	FactSessionBound   = "session.bound"
	// FactSessionRebound 是对话中途建好项目后的补绑（Gitee #IL31O0）。它与 session.bound
	// 只差一个事实类型：绑定形状与权限判定完全一致，但「不是创建时就有的」这件事要能
	// 从账本本身读出来——页面据此把绑定前的单轮转录与绑定后的事件流一起呈现。
	// 旧账本没有这条事实，重放结果与以前逐字节相同。
	FactSessionRebound          = "session.rebound"
	FactSessionMessagePosted    = "message.posted"
	FactSessionTurnStarted      = "session.turn.started"
	FactSessionTurnFailed       = "session.turn.failed"
	FactSessionEvidenceRecorded = "session.evidence.recorded"
	// FactSessionSystemPosted 是服务端产生的系统消息（Gitee #IL41ZH）：决策有了结论之后，
	// 把「结论 + 执行结果」作为一条排队消息告诉模型，让对话自己往下走，不必等人再催一句。
	// 单独一个事实类型而不复用 message.posted：人和系统「说过的话」在重放里必须一眼分得开，
	// 人的消息要求是真人 actor，系统消息的主体固定为 SessionSystemActor。
	// 旧账本没有这条事实，重放结果逐字节不变。
	FactSessionSystemPosted = "session.system.posted"
)

// SessionSystemActor 是系统消息唯一的落账主体。它不是工作台角色，投影按主体而不是按
// 正文内容判断「这条消息是不是人发的」：续跑轮里再提的决策卡据此停下，不再自动续。
const SessionSystemActor = "i3-system"

// 系统消息的三种出处（Gitee #IL41ZH）：两种人工结论与 L1 到期继续。
const (
	SessionSystemDecisionApproved = "decision.approved"
	SessionSystemDecisionRejected = "decision.rejected"
	SessionSystemDecisionExpired  = "decision.expired"
)

// sessionSystemKinds 是系统消息允许的出处：只认这三种，别处追加的 session.system.posted
// 在重放里按无效事实处理（判不了就说判不了）。
var sessionSystemKinds = map[string]bool{
	SessionSystemDecisionApproved: true,
	SessionSystemDecisionRejected: true,
	SessionSystemDecisionExpired:  true,
}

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
	// Kind 是这条消息的出处（Gitee #IL41ZH）。人发的消息为空；由决策结论生成的系统消息
	// 取值见 SessionSystemMessage。续跑判据只看这个字段，不看正文——改文案不会改变判定。
	Kind string
	// DecisionID 指向这条系统消息对应的决策；人发的消息为空。
	DecisionID string
	// DecisionIDs 只在一次到期处置合并多条 L1 时非空（见 SessionSystemMessage）。
	DecisionIDs []string
	// TurnRole 是这一轮以哪个角色执行：人发的消息为空（执行角色就是发信人 Actor）；
	// 系统续跑填结论的拍板角色或最近一次发言的角色，好让模型在续跑里仍持有同一套工具权限。
	TurnRole string
}

// IsSystem 表示这条消息不是人发的，而是决策结论（Gitee #IL41ZH）。
func (m SessionMessageRecord) IsSystem() bool { return m.Kind != "" }

// SessionSystemMessage 是「决策结论」在会话账本上的投稿（Gitee #IL41ZH）。
//
// 为什么它必须是一条排队消息而不是只发通知：会话队列只领「有在途轮次」或
// 「有 state=queued 消息」的会话。决策解析既不追加消息也不唤醒，队列就再也不会领这个会话，
// 于是人得再打一句话模型才动。落成消息 + wake() 才是「接着往下走」。
//
// 为什么单独一个事实类型：人发的话与系统说的话在重放里必须一眼分得开（Actor 固定为
// SessionSystemActor），续跑轮里再提的卡据此停下，不会自己喂自己。
type SessionSystemMessage struct {
	SessionMessage
	Kind string `json:"kind"` // 取值见 SessionSystemDecisionApproved / Rejected / Expired
	// DecisionID 是这条结论对应的决策；DecisionIDs 只在一次到期处置覆盖多条 L1 时非空，
	// 其余情况为空（单条结论）。两者都参与投影校验，读不出合法标识的事实一律按无效处理。
	DecisionID  string   `json:"decisionId"`
	DecisionIDs []string `json:"decisionIds,omitempty"`
	Level       string   `json:"level,omitempty"`
	ActionKind  string   `json:"actionKind,omitempty"`
	// By 是人工结论的落账角色（approved/rejected 必有；L1 到期没有，由时钟驱动）。
	By string `json:"by,omitempty"`
	// TurnRole 见 SessionMessageRecord.TurnRole。它只能是人工作台角色或空，
	// 不能让系统消息把自己的续跑变成 Agent 身份的执行。
	TurnRole string `json:"turnRole,omitempty"`
}

// IsSystemSessionMessageKind 判这条消息的出处是不是决策结论。
func IsSystemSessionMessageKind(kind string) bool { return sessionSystemKinds[kind] }

// FindSystemMessageFor 找「已经为这条决策落过的系统消息」。到期处置与结论解析都会走这里：
// 同一条决策只播报一次，重复处置不会让模型把同一份结论读第二遍。
// 一次到期处置可能把多条 L1 合成一条消息（DecisionIDs），所以两者都要查。
func (v SessionView) FindSystemMessageFor(decisionID string) *SessionMessageRecord {
	for i := range v.Messages {
		message := &v.Messages[i]
		if !message.IsSystem() {
			continue
		}
		if message.DecisionID == decisionID {
			return message
		}
		for _, id := range message.DecisionIDs {
			if id == decisionID {
				return message
			}
		}
	}
	return nil
}

// ActiveMessageIsSystem 判「此刻正在执行的那一轮」是不是由决策结论派生的系统消息。
// 决策请求落链时用它把「续跑轮里提出来的卡」标记出来（domain.DecisionRecord.AutoContinue）。
func (v SessionView) ActiveMessageIsSystem() bool {
	if v.Active == "" {
		return false
	}
	message := v.FindMessage(v.Active)
	return message != nil && message.IsSystem()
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
	case FactSessionSystemPosted:
		var message SessionSystemMessage
		// 系统消息的出处只能是决策结论（Gitee #IL41ZH）：Kind 必须在白名单里、落账主体固定，
		// 且必须对得上一份已经落了结论的决策。对不上就按无效事实处理，不读成一条「人说的话」。
		if err := json.Unmarshal(f.Payload, &message); err != nil || message.ID == "" || message.Mode != "queue" ||
			v.FindMessage(message.ID) != nil || v.FindSteer(message.ID) != nil ||
			!artifacts.ValidDigest(message.Ref.Digest) || message.Ref.Bytes <= 0 ||
			!validSessionAttachments(message.Attachments) || f.Actor != SessionSystemActor ||
			!v.systemMessageAnswersDecision(message) {
			return sessionMessageError(f)
		}
		v.Messages = append(v.Messages, SessionMessageRecord{
			SessionMessage: message.SessionMessage, Actor: f.Actor, State: "queued",
			Kind: message.Kind, DecisionID: message.DecisionID, DecisionIDs: message.DecisionIDs,
			TurnRole: message.TurnRole,
		})
		e := v.event(f, "text", message.ID)
		// speaker 与人的消息分开（human / superagent / system）：页面按这个值选样式，
		// 续跑判据按 Kind 判断，两者都不看正文。
		e.State, e.Speaker, e.Ref = "queued", "system", message.Ref
		v.Events = append(v.Events, e)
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

// systemMessageAnswersDecision 判这条系统消息是不是「一份已经落了结论的决策」的如实转述。
//
// 为什么投影还要再判一次：账本可被外部工具追加，续跑又是「自动再做一轮」的入口，
// 读进来一条来路不明的系统消息就等于让任何人能替模型伪造一句「人已经批准了」。
// 判据只认已重放出来的决策：结论方向、决策编号与拍板人都要对得上。
func (v *SessionView) systemMessageAnswersDecision(message SessionSystemMessage) bool {
	if !sessionSystemKinds[message.Kind] || message.DecisionID == "" || !sessionEvidenceKey.MatchString(message.DecisionID) {
		return false
	}
	for _, id := range message.DecisionIDs {
		if !sessionEvidenceKey.MatchString(id) {
			return false
		}
	}
	// 续跑的执行角色只能是人工作台角色：系统消息不得把自己升级成 Agent 身份去调工具。
	if message.TurnRole != "" && !domain.HumanDecisionActor(message.TurnRole) {
		return false
	}
	record := v.FindDecision(message.DecisionID)
	if record == nil {
		return false
	}
	switch message.Kind {
	case SessionSystemDecisionApproved:
		return record.State == domain.DecisionResolved && record.Resolution == domain.DecisionApproved &&
			record.By != "" && record.By == message.By
	case SessionSystemDecisionRejected:
		return record.State == domain.DecisionResolved && record.Resolution == domain.DecisionRejected &&
			record.By != "" && record.By == message.By
	case SessionSystemDecisionExpired:
		return record.State == domain.DecisionExpired && record.Resolution == domain.DecisionResolutionContinued && message.By == ""
	}
	return false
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
