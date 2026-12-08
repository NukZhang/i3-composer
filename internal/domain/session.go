package domain

// Session 锚定同一个对话执行者与执行版本。转录引用由会话账本重放。
type Session struct {
	ID           string `json:"id"`
	AgentID      string `json:"agentId"`
	DraftVersion string `json:"draftVersion"`
	CreatedAt    string `json:"createdAt"`
	LastActiveAt string `json:"lastActiveAt"`
	TurnCount    int    `json:"turnCount"`
}

// SessionTranscript 把一问一答放在同一个不可变制品中，一轮只提交一次引用。
type SessionTranscript struct {
	Version int    `json:"version"`
	Input   string `json:"input"`
	Reply   string `json:"reply"`
}
