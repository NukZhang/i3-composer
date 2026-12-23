package store

import (
	"encoding/json"
	"testing"
)

func TestProjectProjectsTracksWorkspaceMembersHistoryAndVisibility(t *testing.T) {
	facts := []Fact{
		{Seq: 1, At: "2026-12-23T01:00:00Z", Type: FactWorkspaceCreated, Actor: "PA",
			Payload: mustMarshal(t, map[string]any{"id": "w-team", "name": "核心团队", "use": "team", "private": true})},
		{Seq: 2, At: "2026-12-23T01:00:01Z", Type: FactWorkspaceMemberAdded, Actor: "PA",
			Payload: mustMarshal(t, WorkspaceMemberPayload{
				Ws: "w-team", Kind: MemberKindHuman, ID: "PA", Name: "PA 产品", Role: "PA", Access: WorkspaceAccessAdmin,
				By: "PA", At: "2026-12-23T01:00:01Z", Note: "创建自动加入",
			})},
		{Seq: 3, At: "2026-12-23T01:01:00Z", Type: FactWorkspaceMemberAdded, Actor: "PA",
			Payload: mustMarshal(t, WorkspaceMemberPayload{
				Ws: "w-team", Kind: MemberKindHuman, ID: "BA", Name: "BA 业务", Role: "BA", Access: WorkspaceAccessViewer,
				By: "PA", At: "2026-12-23T01:01:00Z",
			})},
		{Seq: 4, At: "2026-12-23T01:02:00Z", Type: FactWorkspaceMemberAdded, Actor: "PA",
			Payload: mustMarshal(t, WorkspaceMemberPayload{
				Ws: "w-team", Kind: MemberKindAgent, ID: "x-fe", Name: "X-全栈工程师", Role: "开发_worker",
				AgentScope: AgentScopePlatform, By: "PA", At: "2026-12-23T01:02:00Z",
			})},
		// 重复添加同一人类成员应更新权限而不产生重复条目。
		{Seq: 5, At: "2026-12-23T01:03:00Z", Type: FactWorkspaceMemberAdded, Actor: "PA",
			Payload: mustMarshal(t, WorkspaceMemberPayload{
				Ws: "w-team", Kind: MemberKindHuman, ID: "BA", Name: "BA 业务", Role: "BA", Access: WorkspaceAccessMember,
				By: "PA", At: "2026-12-23T01:03:00Z", Note: "升级为协作人",
			})},
		{Seq: 6, At: "2026-12-23T01:04:00Z", Type: FactWorkspaceMemberRemoved, Actor: "PA",
			Payload: mustMarshal(t, WorkspaceMemberPayload{
				Ws: "w-team", Kind: MemberKindAgent, ID: "x-fe", By: "PA", At: "2026-12-23T01:04:00Z", Note: "阶段完成",
			})},
		{Seq: 7, At: "2026-12-23T01:05:00Z", Type: FactWorkspaceVisibilityUpdated, Actor: "PA",
			Payload: mustMarshal(t, WorkspaceVisibilityPayload{
				Ws: "w-team", Private: false, By: "PA", At: "2026-12-23T01:05:00Z", Note: "阶段公开",
			})},
		// 后续 workspace.joined 不能把成员、历史或归档冲掉。
		{Seq: 8, At: "2026-12-23T01:06:00Z", Type: FactWorkspaceJoined, Actor: "PA",
			Payload: mustMarshal(t, map[string]any{"id": "w-team", "name": "核心团队", "use": "team", "shared": true})},
		// 私有项目标记在后续 project.joined 中也必须保留。
		{Seq: 9, At: "2026-12-23T01:07:00Z", Type: FactProjectCreated, Actor: "PA",
			Payload: mustMarshal(t, map[string]any{"id": "p-priv", "ws": "w-team", "name": "私有项目", "owner": "PA", "private": true})},
		{Seq: 10, At: "2026-12-23T01:08:00Z", Type: FactProjectJoined, Actor: "PA",
			Payload: mustMarshal(t, map[string]any{"id": "p-priv", "ws": "w-team", "name": "私有项目", "owner": "PA", "shared": true})},
	}

	v, err := ProjectProjects(facts)
	if err != nil {
		t.Fatal(err)
	}
	ws, ok := v.WorkspaceByID("w-team")
	if !ok {
		t.Fatalf("workspace w-team missing: %+v", v.Workspaces)
	}
	if ws.Private {
		t.Fatalf("expected visibility updated to false, got true")
	}
	if len(ws.Members) != 2 || ws.HumanCount() != 2 {
		t.Fatalf("expected 2 human members after removing x-fe and deduplicating BA, got %+v", ws.Members)
	}
	ba, ok := ws.HumanMember("BA")
	if !ok || ba.Access != WorkspaceAccessMember {
		t.Fatalf("expected BA upgraded to member, got %+v ok=%v", ba, ok)
	}
	if ws.HasMember(MemberKindAgent, "x-fe") {
		t.Fatal("removed agent x-fe must not remain in current members")
	}
	if len(ws.MemberHistory) != 6 {
		t.Fatalf("expected 6 history events, got %d: %+v", len(ws.MemberHistory), ws.MemberHistory)
	}
	if ws.MemberHistory[4].Action != "removed" || ws.MemberHistory[4].MemberName != "X-全栈工程师" {
		t.Fatalf("removed history event should retain member name: %+v", ws.MemberHistory[4])
	}
	if ws.MemberHistory[5].Action != "visibility" || ws.MemberHistory[5].Private == nil || *ws.MemberHistory[5].Private {
		t.Fatalf("visibility history event mismatch: %+v", ws.MemberHistory[5])
	}
	proj, ok := v.ProjectByID("p-priv")
	if !ok || !proj.Private {
		t.Fatalf("private flag must survive subsequent project.joined: %+v ok=%v", proj, ok)
	}
}

func TestProjectProjectsLegacyWorkspaceRemainsPublicAndEmptyMembers(t *testing.T) {
	facts := []Fact{
		fact("seed", FactWorkspaceCreated, map[string]any{"id": "w1", "name": "旧工作空间", "use": "org"}),
		fact("seed", FactProjectCreated, map[string]any{"id": "p1", "ws": "w1", "name": "旧项目"}),
	}
	v, err := ProjectProjects(facts)
	if err != nil {
		t.Fatal(err)
	}
	ws, ok := v.WorkspaceByID("w1")
	if !ok || ws.Private || len(ws.Members) != 0 || len(ws.MemberHistory) != 0 {
		t.Fatalf("legacy workspace mismatch: %+v", ws)
	}
	proj, ok := v.ProjectByID("p1")
	if !ok || proj.Private {
		t.Fatalf("legacy project mismatch: %+v", proj)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
