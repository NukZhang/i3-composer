package domain

// SessionRuntimeBinding 标识同一执行代次里的原生线程与轮次。
type SessionRuntimeBinding struct {
	ThreadID    string `json:"threadId"`
	TurnID      string `json:"turnId"`
	ExecutionID string `json:"executionId"`
}

type ProjectSessionRun struct {
	SessionID   string
	ProjectID   string
	Role        string
	TurnID      string
	ExecutionID string
	ThreadID    string
	History     []SessionTranscript
	Input       string
	// PageContext 透传用户发消息时所在的页面上下文，便于执行器（P0-2）注入系统提示词。
	PageContext *SessionPageContext
	// Rules 是本轮生效规则的 prompt 区（ISS-16）。由 BFF 按项目规则投影拼好传进来：
	// 执行器只负责把它拼进系统提示词，规则「当时是哪几版」另由 rule.applied 事实记录。
	Rules string
}

// TurnRequest 是 ProjectSessionRun 的语义别名，供下游 Super Agent 执行器对接。
type TurnRequest = ProjectSessionRun

type ProjectSessionSteer struct {
	SessionID   string
	MessageID   string
	Input       string
	InputDigest string
	Runtime     SessionRuntimeBinding
}

// ProjectSessionConsumption 由执行器在观察到模型实际消费输入后提供。
type ProjectSessionConsumption struct {
	MessageID      string                `json:"messageId"`
	InputDigest    string                `json:"inputDigest"`
	EvidenceDigest string                `json:"evidenceDigest"`
	Runtime        SessionRuntimeBinding `json:"runtime"`
}
