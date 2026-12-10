//go:build linux || darwin

package scm

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGiteeGitCancelReapsHelperWithOpenPipes(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `sleep 60 & printf '%s' "$!" > "$1"; wait`, "fixture", pidFile)
	cmd.Stdout, cmd.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
	stop, err := configureGiteeGitCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stop() })
	var pid int
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && pid == 0; {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(string(raw))
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("夹具 helper 未启动")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("取消后进程应结束并返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper 管道阻塞取消")
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		result, err := exec.Command("ps", "-o", "stat=", "-p", fmt.Sprint(pid)).Output()
		if err != nil || strings.HasPrefix(strings.TrimSpace(string(result)), "Z") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Git helper 在取消后仍然运行")
}
