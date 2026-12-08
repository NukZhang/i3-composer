package store

// ItemCreated 保留旧版平铺字段。会话定位嵌在同一条创建事实里，通用事实摘要只读标量。
type ItemCreated struct {
	Item
	ConversationLink *ItemConversation `json:"conversation,omitempty"`
}

// ItemConversation 由服务端核对后写入。私有会话的绑定事实给出 Goal 与协调 Dispatch，
// 工作项账本只须保存定位以及建单时的项目、单元范围，无需在会话账本反写。
type ItemConversation struct {
	ProjectID string `json:"projectId"`
	SessionID string `json:"sessionId"`
	UnitScope int    `json:"unitScope"`
}
