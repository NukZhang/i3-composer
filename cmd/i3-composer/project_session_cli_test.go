package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
)

func TestReadProjectSessionCLIPilotRequiresExplicitSyntheticProject(t *testing.T) {
	for _, tc := range []struct {
		name, json string
		valid      bool
	}{
		{"single project and unit", `{"enabled":true,"syntheticData":true,"projectId":"pilot","unitId":"unit-1"}`, true},
		{"disabled", `{"syntheticData":true,"projectId":"pilot","unitId":"unit-1"}`, false},
		{"unattested data", `{"enabled":true,"projectId":"pilot","unitId":"unit-1"}`, false},
		{"no project", `{"enabled":true,"syntheticData":true}`, false},
		{"multiple projects", `{"enabled":true,"syntheticData":true,"projectId":["pilot","other"]}`, false},
		{"unknown field", `{"enabled":true,"syntheticData":true,"projectId":"pilot","units":["unit-1"]}`, false},
		{"trailing document", `{"enabled":true,"syntheticData":true,"projectId":"pilot"}{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cli.json")
			if err := os.WriteFile(path, []byte(tc.json), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := readProjectSessionCLIPilot(path)
			if (err == nil) != tc.valid || (tc.valid && (cfg.ProjectID != "pilot" || cfg.UnitID != "unit-1")) {
				t.Fatalf("证据配置校验结果不符：%v", err)
			}
		})
	}
}

func TestProjectSessionCLIRootsRejectSharedDirectoriesThroughSymlinks(t *testing.T) {
	root := t.TempDir()
	work, state, public := filepath.Join(root, "work"), filepath.Join(root, "state"), filepath.Join(root, "public")
	for _, path := range []string{work, state, public} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(state, alias); err != nil {
		t.Fatal(err)
	}
	cfg := projectSessionCLIPilotConfig{CLIPilotConfig: agentexec.CLIPilotConfig{Workspace: work, StateRoot: state}}
	if err := isolateProjectSessionCLIRoots(cfg, []string{public, ""}); err != nil {
		t.Fatal(err)
	}
	for _, shared := range []string{root, work, alias, filepath.Join(alias, "not-created")} {
		if err := isolateProjectSessionCLIRoots(cfg, []string{shared}); err == nil {
			t.Fatalf("应拒绝共享路径 %s", shared)
		}
	}
}
