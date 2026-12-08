package domain

const SuperAgentID = "superagent"

// Session 锚定同一个对话执行者与执行版本。转录引用由会话账本重放。
type Session struct {
	ID           string          `json:"id"`
	AgentID      string          `json:"agentId"`
	DraftVersion string          `json:"draftVersion"`
	CreatedAt    string          `json:"createdAt"`
	LastActiveAt string          `json:"lastActiveAt"`
	TurnCount    int             `json:"turnCount"`
	Binding      *SessionBinding `json:"binding,omitempty"`
}

// SessionBinding 给协调会话分配独立的 Goal 与 Dispatch 身份。
type SessionBinding struct {
	ProjectID  string `json:"projectId"`
	GoalID     string `json:"goalId"`
	DispatchID string `json:"dispatchId"`
	Purpose    string `json:"purpose"`
}

func CoordinatorSessionBinding(projectID, sessionID string) SessionBinding {
	// 双向定位用同一个服务端 ID 派生。访问权限仍来自绑定事实和调用者。
	return SessionBinding{ProjectID: projectID, GoalID: "goal-" + sessionID, DispatchID: "super-" + sessionID, Purpose: "coordinator"}
}

// SessionTranscript 把一问一答放在同一个不可变制品中，一轮只提交一次引用。
type SessionTranscript struct {
	Version int    `json:"version"`
	Input   string `json:"input"`
	Reply   string `json:"reply"`
}
