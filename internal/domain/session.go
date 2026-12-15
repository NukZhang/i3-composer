package domain

const SuperAgentID = "superagent"

// Session 锚定同一个对话执行者与执行版本。转录引用由会话账本重放。
type Session struct {
	ID           string          `json:"id"`
	AgentID      string          `json:"agentId"`
	DraftVersion string          `json:"draftVersion"`
	Title        string          `json:"title,omitempty"`
	CreatedAt    string          `json:"createdAt"`
	LastActiveAt string          `json:"lastActiveAt"`
	TurnCount    int             `json:"turnCount"`
	Binding      *SessionBinding `json:"binding,omitempty"`
	// Rebound 表示这条绑定不是创建时就有的，而是对话中途建好项目后补绑的（Gitee #IL31O0）。
	// 只有它为真时，会话账本里才可能既有「自由会话」的单轮转录（Turns），
	// 又有绑定之后的排队消息与工具证据（Events），页面据此把两段历史一起呈现。
	Rebound bool `json:"rebound,omitempty"`
}

// SessionBinding 给协调会话分配独立的 Goal 与 Dispatch 身份。
type SessionBinding struct {
	ProjectID  string `json:"projectId"`
	GoalID     string `json:"goalId"`
	DispatchID string `json:"dispatchId"`
	Purpose    string `json:"purpose"`
}

// SessionPageContext 捕获用户在交付工作台发消息时的当前页面位置与选中对象，
// 供 Super Agent 执行器注入系统提示词，支撑「页面操作 ↔ 对话」双向协作。
type SessionPageContext struct {
	View      string `json:"view,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	UnitID    string `json:"unitId,omitempty"`
	ItemID    string `json:"itemId,omitempty"`
	Artifact  string `json:"artifact,omitempty"`
	URL       string `json:"url,omitempty"`
}

func CoordinatorSessionBinding(projectID, sessionID string) SessionBinding {
	// 双向定位用同一个服务端 ID 派生。访问权限仍来自绑定事实和调用者。
	return SessionBinding{ProjectID: projectID, GoalID: "goal-" + sessionID, DispatchID: "super-" + sessionID, Purpose: "coordinator"}
}

// SessionTranscript 把一问一答放在同一个不可变制品中，一轮只提交一次引用。
type SessionTranscript struct {
	Version     int                 `json:"version"`
	Input       string              `json:"input"`
	Reply       string              `json:"reply"`
	Model       string              `json:"model,omitempty"`
	Revision    string              `json:"revision,omitempty"`
	PageContext *SessionPageContext `json:"pageContext,omitempty"`
}
