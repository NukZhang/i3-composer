package dshrunner

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestFinishRequiresEachApprovedRead(t *testing.T) {
	root := filepath.Join(t.TempDir(), approvedDir)
	logFor := func(tasksPath string, late bool) []byte {
		var log bytes.Buffer
		write := json.NewEncoder(&log)
		for _, path := range []string{"spec.md", "plan.md", "data-model.md", "contracts/http.md", "tasks.md", "scenarios.json"} {
			name := filepath.Join(root, path)
			if path == "tasks.md" {
				name = tasksPath
			}
			_ = write.Encode(map[string]any{"type": "tool_call", "tool": "read", "callId": path, "input": map[string]string{"file_path": name}})
			if path != "tasks.md" || !late {
				_ = write.Encode(map[string]any{"type": "tool_result", "callId": path, "status": "completed"})
			}
		}
		_ = write.Encode(map[string]any{"type": "final", "sessionId": "session-1", "reason": map[string]string{"kind": "completed"}})
		if late {
			_ = write.Encode(map[string]any{"type": "tool_result", "callId": "tasks.md", "status": "completed"})
		}
		return log.Bytes()
	}
	for _, data := range [][]byte{logFor("tasks.md", false), logFor(filepath.Join(root, "tasks.md"), true)} {
		if _, err := completedSession(data, root); err == nil {
			t.Fatal("工作区同名文件和终态后的读取均不能提供批准证据")
		}
	}
	if session, err := completedSession(logFor(".i3-approved/tasks.md", false), root); err != nil || session != "session-1" {
		t.Fatalf("应读取全部批准材料后返回会话：%q %v", session, err)
	}
}

func TestRejectUnsafeSourcePaths(t *testing.T) {
	for _, name := range []string{"../outside.go", "/workspace/outside.go", "internal/../root.go", ".i3-approved/tasks.md", "win\\source.go"} {
		if err := validateFiles(map[string]string{name: "package test"}); err == nil {
			t.Fatalf("应拒绝输出路径 %q", name)
		}
	}
}
