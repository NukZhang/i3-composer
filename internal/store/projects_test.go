package store

import (
	"encoding/json"
	"testing"
)

func fact(actor, typ string, payload any) Fact {
	raw, _ := json.Marshal(payload)
	return Fact{Type: typ, Actor: actor, Payload: raw}
}

// 归档是事实：投影要保留归档状态，且后续的 created/joined 不能把它冲掉（#231）。
func TestProjectProjectsTracksArchiveAndSeed(t *testing.T) {
	facts := []Fact{
		fact("seed", FactWorkspaceCreated, map[string]any{"id": "w1", "name": "演示空间"}),
		fact("seed", FactProjectCreated, map[string]any{"id": "p1", "ws": "w1", "name": "演示项目"}),
		fact("PA", FactProjectArchived, map[string]any{"id": "p1", "by": "PA", "at": "2026-12-02T00:00:00Z"}),
		// 归档之后再落一条同名登记（加入已有等），归档状态不能被冲掉。
		fact("PA", FactProjectJoined, map[string]any{"id": "p1", "ws": "w1", "name": "演示项目", "shared": true}),
		fact("PA", FactWorkspaceArchived, map[string]any{"id": "w1", "by": "PA", "at": "2026-12-02T00:00:01Z"}),
	}
	v, err := ProjectProjects(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Projects) != 1 || !v.Projects[0].Archived || !v.Projects[0].Seed || v.Projects[0].ArchivedBy != "PA" || v.Projects[0].ArchivedAt == "" {
		t.Fatalf("project = %+v", v.Projects)
	}
	if len(v.Workspaces) != 1 || !v.Workspaces[0].Archived || !v.Workspaces[0].Seed {
		t.Fatalf("workspace = %+v", v.Workspaces)
	}

	restored, err := ProjectProjects(append(facts, fact("PA", FactProjectRestored, map[string]any{"id": "p1", "by": "PA", "at": "2026-12-02T00:00:02Z"})))
	if err != nil {
		t.Fatal(err)
	}
	if restored.Projects[0].Archived || restored.Projects[0].ArchivedAt != "" || restored.Projects[0].ArchivedBy != "" {
		t.Fatalf("restored project = %+v", restored.Projects[0])
	}
	// 恢复不抹掉 seed 标记。
	if !restored.Projects[0].Seed {
		t.Fatal("seed flag should survive restore")
	}
}

// 投影不再内置演示候选：目录由调用方注入（#231）。
func TestProjectProjectsHasNoBuiltinCatalog(t *testing.T) {
	v, err := ProjectProjects(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Catalog.Projects) != 0 || len(v.Catalog.Spaces) != 0 {
		t.Fatalf("projection must not embed a demo catalog: %+v", v.Catalog)
	}
	c, err := ParseCatalog([]byte(`{"projects":[{"id":"a","name":"A","ws":"S","owner":"o","members":1,"note":"n"}],"spaces":[]}`))
	if err != nil || len(c.Projects) != 1 || c.Projects[0].Name != "A" {
		t.Fatalf("ParseCatalog = %+v %v", c, err)
	}
	if _, err := ParseCatalog([]byte("{bad")); err == nil {
		t.Fatal("ParseCatalog should reject invalid JSON")
	}
	if c, err := ParseCatalog(nil); err != nil || len(c.Projects) != 0 {
		t.Fatalf("empty catalog = %+v %v", c, err)
	}
}
