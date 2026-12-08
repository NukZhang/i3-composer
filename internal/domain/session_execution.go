package domain

// SessionRuntimeBinding 标识同一执行代次里的原生线程与轮次。
type SessionRuntimeBinding struct {
	ThreadID    string `json:"threadId"`
	TurnID      string `json:"turnId"`
	ExecutionID string `json:"executionId"`
}

type ProjectSessionRun struct {
	SessionID   string
	TurnID      string
	ExecutionID string
	ThreadID    string
	History     []SessionTranscript
	Input       string
}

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
