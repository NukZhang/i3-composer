package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 团队工作空间成员类型、Agent 归属范围与权限级别（Gitee #IL2RJE）。
const (
	MemberKindHuman = "human"
	MemberKindAgent = "agent"

	AgentScopePlatform = "platform"
	AgentScopeDelivery = "delivery"

	// WorkspaceAccess 只用于限定工作空间内的权限上限，实际写操作始终同时受会话 Act 约束，不越权。
	WorkspaceAccessAdmin  = "admin"
	WorkspaceAccessMember = "member"
	WorkspaceAccessViewer = "viewer"
)

// WorkspaceMember 表示工作空间中的一名成员（真人角色或 Agent）。
type WorkspaceMember struct {
	Kind       string `json:"kind"`                 // human | agent
	ID         string `json:"id"`                   // human: BA/PA/DA/SA；agent: agentId
	Name       string `json:"name,omitempty"`       // 展示名
	Role       string `json:"role,omitempty"`       // human: 角色标识；agent: 岗位/职责
	Access     string `json:"access,omitempty"`     // human: admin | member | viewer
	AgentScope string `json:"agentScope,omitempty"` // agent: platform | delivery
	AddedBy    string `json:"addedBy,omitempty"`
	AddedAt    string `json:"addedAt,omitempty"`
	Seq        int    `json:"seq,omitempty"`
}

// WorkspaceMemberEvent 表示工作空间成员或可见性的一次账本变更事实（只追加，可追溯）。
type WorkspaceMemberEvent struct {
	Seq        int    `json:"seq"`
	At         string `json:"at"`
	Action     string `json:"action"` // added | removed | visibility
	Actor      string `json:"actor"`
	Kind       string `json:"kind,omitempty"`
	MemberID   string `json:"memberId,omitempty"`
	MemberName string `json:"memberName,omitempty"`
	Role       string `json:"role,omitempty"`
	Access     string `json:"access,omitempty"`
	AgentScope string `json:"agentScope,omitempty"`
	Private    *bool  `json:"private,omitempty"`
	Note       string `json:"note,omitempty"`
}

// WorkspaceMemberPayload 是 workspace.member.added / workspace.member.removed 的落账载荷。
type WorkspaceMemberPayload struct {
	Ws         string `json:"ws"`
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Role       string `json:"role,omitempty"`
	Access     string `json:"access,omitempty"`
	AgentScope string `json:"agentScope,omitempty"`
	By         string `json:"by,omitempty"`
	At         string `json:"at,omitempty"`
	Note       string `json:"note,omitempty"`
}

// WorkspaceVisibilityPayload 是 workspace.visibility.updated 的落账载荷。
type WorkspaceVisibilityPayload struct {
	Ws      string `json:"ws"`
	Private bool   `json:"private"`
	By      string `json:"by,omitempty"`
	At      string `json:"at,omitempty"`
	Note    string `json:"note,omitempty"`
}

// HumanMember 按工作台角色查找该工作空间内的人类成员。
func (w Workspace) HumanMember(role string) (WorkspaceMember, bool) {
	want := strings.ToUpper(strings.TrimSpace(role))
	if want == "" {
		return WorkspaceMember{}, false
	}
	for _, m := range w.Members {
		if m.Kind != MemberKindHuman {
			continue
		}
		if strings.ToUpper(strings.TrimSpace(m.ID)) == want || strings.ToUpper(strings.TrimSpace(m.Role)) == want {
			return m, true
		}
	}
	return WorkspaceMember{}, false
}

// HasMember 判定指定 (kind, id) 是否已是该工作空间的成员。
func (w Workspace) HasMember(kind, id string) bool {
	for _, m := range w.Members {
		if m.Kind == kind && sameMemberID(kind, m.ID, id) {
			return true
		}
	}
	return false
}

// HumanCount 返回该工作空间当前的人类成员数量。
func (w Workspace) HumanCount() int {
	n := 0
	for _, m := range w.Members {
		if m.Kind == MemberKindHuman {
			n++
		}
	}
	return n
}

func sameMemberID(kind, a, b string) bool {
	if kind == MemberKindHuman {
		return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

// WorkspaceByID 在投影中查找工作空间。
func (v *ProjectsView) WorkspaceByID(id string) (*Workspace, bool) {
	if v == nil || id == "" {
		return nil, false
	}
	for i := range v.Workspaces {
		if v.Workspaces[i].ID == id {
			return &v.Workspaces[i], true
		}
	}
	return nil, false
}

// ProjectByID 在投影中查找项目。
func (v *ProjectsView) ProjectByID(id string) (*ProjectRow, bool) {
	if v == nil || id == "" {
		return nil, false
	}
	for i := range v.Projects {
		if v.Projects[i].ID == id {
			return &v.Projects[i], true
		}
	}
	return nil, false
}

// applyWorkspaceMemberFact 将工作空间成员增删与可见性事实重放到 ProjectsView。
func applyWorkspaceMemberFact(v *ProjectsView, wsSeen map[string]int, f Fact) error {
	switch f.Type {
	case FactWorkspaceMemberAdded, FactWorkspaceMemberRemoved:
		var p WorkspaceMemberPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.Ws == "" || p.Kind == "" || p.ID == "" {
			return nil
		}
		idx, ok := wsSeen[p.Ws]
		if !ok {
			return nil
		}
		ws := &v.Workspaces[idx]
		at := p.At
		if at == "" {
			at = f.At
		}
		actor := p.By
		if actor == "" {
			actor = f.Actor
		}
		if f.Type == FactWorkspaceMemberAdded {
			member := WorkspaceMember{
				Kind:       p.Kind,
				ID:         p.ID,
				Name:       p.Name,
				Role:       p.Role,
				Access:     p.Access,
				AgentScope: p.AgentScope,
				AddedBy:    actor,
				AddedAt:    at,
				Seq:        f.Seq,
			}
			replaced := false
			for i := range ws.Members {
				if ws.Members[i].Kind == p.Kind && sameMemberID(p.Kind, ws.Members[i].ID, p.ID) {
					ws.Members[i] = member
					replaced = true
					break
				}
			}
			if !replaced {
				ws.Members = append(ws.Members, member)
			}
			ws.MemberHistory = append(ws.MemberHistory, WorkspaceMemberEvent{
				Seq: f.Seq, At: at, Action: "added", Actor: actor,
				Kind: p.Kind, MemberID: p.ID, MemberName: p.Name,
				Role: p.Role, Access: p.Access, AgentScope: p.AgentScope, Note: p.Note,
			})
			return nil
		}
		// FactWorkspaceMemberRemoved
		removedName := p.Name
		removedRole := p.Role
		removedScope := p.AgentScope
		for i := range ws.Members {
			if ws.Members[i].Kind == p.Kind && sameMemberID(p.Kind, ws.Members[i].ID, p.ID) {
				if removedName == "" {
					removedName = ws.Members[i].Name
				}
				if removedRole == "" {
					removedRole = ws.Members[i].Role
				}
				if removedScope == "" {
					removedScope = ws.Members[i].AgentScope
				}
				ws.Members = append(ws.Members[:i], ws.Members[i+1:]...)
				break
			}
		}
		ws.MemberHistory = append(ws.MemberHistory, WorkspaceMemberEvent{
			Seq: f.Seq, At: at, Action: "removed", Actor: actor,
			Kind: p.Kind, MemberID: p.ID, MemberName: removedName,
			Role: removedRole, AgentScope: removedScope, Note: p.Note,
		})
		return nil

	case FactWorkspaceVisibilityUpdated:
		var p WorkspaceVisibilityPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.Ws == "" {
			return nil
		}
		idx, ok := wsSeen[p.Ws]
		if !ok {
			return nil
		}
		ws := &v.Workspaces[idx]
		ws.Private = p.Private
		at := p.At
		if at == "" {
			at = f.At
		}
		actor := p.By
		if actor == "" {
			actor = f.Actor
		}
		priv := p.Private
		ws.MemberHistory = append(ws.MemberHistory, WorkspaceMemberEvent{
			Seq: f.Seq, At: at, Action: "visibility", Actor: actor,
			Private: &priv, Note: p.Note,
		})
		return nil
	}
	return nil
}
