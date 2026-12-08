package pipeline

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGitWorktreePilotRejectsInvalidInput(t *testing.T) {
	p := &Pipeline{}
	valid := GitWorktreePilotInput{Bundle: []byte("bundle"), BaseSHA: strings.Repeat("a", 40)}
	for _, test := range []struct {
		name  string
		input GitWorktreePilotInput
	}{
		{"empty bundle", GitWorktreePilotInput{BaseSHA: valid.BaseSHA}},
		{"oversized bundle", GitWorktreePilotInput{Bundle: make([]byte, 4<<20+1), BaseSHA: valid.BaseSHA}},
		{"symbolic revision", GitWorktreePilotInput{Bundle: valid.Bundle, BaseSHA: "main"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := p.RunGitWorktreePilot(t.Context(), "synthetic", test.input,
				func(context.Context, PreparedGitWorktree) error {
					t.Fatal("invalid input reached authorization")
					return nil
				}, io.Discard)
			if !errors.Is(err, ErrGitWorktreePilotInput) || result != (GitWorktreePilotResult{}) {
				t.Fatalf("invalid input returned %+v, %v", result, err)
			}
		})
	}
}

func TestGitWorktreePilotRealDocker(t *testing.T) {
	if os.Getenv("I3_GIT_WORKTREE_PILOT_TEST") != "1" {
		t.Skip("需要专用本机 Docker Engine 和已验证的 Git/Go 镜像")
	}
	engine, err := backlogDockerEngineForEnv(backlogTestDockerSocket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.client.CloseIdleConnections)
	p := &Pipeline{}
	inputA := gitWorktreeFixture(t, "a", "b", 6, false)
	inputB := gitWorktreeFixture(t, "b", "a", 28, false)
	inputFail := gitWorktreeFixture(t, "failure", "b", 0, true)

	t.Run("parallel releases and ownership", func(t *testing.T) {
		first := startGitWorktreeTest(t, p, inputA)
		second := startGitWorktreeTest(t, p, inputB)
		preparedA, preparedB := first.prepared(t), second.prepared(t)
		if preparedA.BaseSHA != inputA.BaseSHA || preparedB.BaseSHA != inputB.BaseSHA || preparedA.WorktreeID == preparedB.WorktreeID {
			t.Fatalf("parallel checkout receipts: %+v %+v", preparedA, preparedB)
		}
		assertGitWorktreeRunning(t, engine, preparedA.WorktreeID)
		assertGitWorktreeRunning(t, engine, preparedB.WorktreeID)
		first.release <- nil
		second.release <- nil
		a := first.finished(t)
		if a.err != nil || a.result.Prepared != preparedA || !a.result.Released || a.result.ExitCode != 0 || !strings.Contains(a.log, "marker=a") {
			t.Fatalf("first outcome: %+v, %v, output=%s", a.result, a.err, a.log)
		}
		assertDockerTestSandboxRemoved(t, first.runID)
		assertGitWorktreeRunning(t, engine, preparedB.WorktreeID)
		t.Logf("A 已独立回收，B 仍在运行，A=%+v B=%+v", preparedA, preparedB)
		b := second.finished(t)
		if b.err != nil || b.result.Prepared != preparedB || !b.result.Released || b.result.ExitCode != 0 || !strings.Contains(b.log, "marker=b") {
			t.Fatalf("second outcome: %+v, %v, output=%s", b.result, b.err, b.log)
		}
		aStart, aEnd := gitWorktreeTestInterval(t, a.log)
		bStart, bEnd := gitWorktreeTestInterval(t, b.log)
		if !aStart.Before(bEnd) || !bStart.Before(aEnd) {
			t.Fatalf("actual tests did not overlap: A=%v to %v, B=%v to %v", aStart, aEnd, bStart, bEnd)
		}
		t.Logf("实际测试重叠，A=%s–%s B=%s–%s", aStart, aEnd, bStart, bEnd)
		assertDockerTestSandboxRemoved(t, second.runID)
	})

	t.Run("rejected and cancelled jobs stay unrun", func(t *testing.T) {
		denied := errors.New("fixture did not acquire claim")
		first := startGitWorktreeTest(t, p, inputA)
		second := startGitWorktreeTest(t, p, inputB)
		first.prepared(t)
		preparedB := second.prepared(t)
		first.release <- denied
		a := first.finished(t)
		if !errors.Is(a.err, denied) || errors.Is(a.err, errBacklogSandboxCleanup) || a.result.Released || a.log != "" {
			t.Fatalf("authorization rejection: %+v, %v, output=%s", a.result, a.err, a.log)
		}
		assertDockerTestSandboxRemoved(t, first.runID)
		assertGitWorktreeRunning(t, engine, preparedB.WorktreeID)
		second.cancel()
		b := second.finished(t)
		if !errors.Is(b.err, context.Canceled) || errors.Is(b.err, errBacklogSandboxCleanup) || b.result.Released || b.log != "" {
			t.Fatalf("pending authorization cancellation: %+v, %v, output=%s", b.result, b.err, b.log)
		}
		assertDockerTestSandboxRemoved(t, second.runID)
		t.Log("拒绝和取消各自独立回收，均无测试输出")
	})

	t.Run("bad bundle and mismatched SHA never reach authorization", func(t *testing.T) {
		for _, invalid := range []GitWorktreePilotInput{
			{Bundle: []byte("synthetic invalid bundle"), BaseSHA: inputA.BaseSHA},
			{Bundle: inputA.Bundle, BaseSHA: inputB.BaseSHA},
		} {
			job := startGitWorktreeTest(t, p, invalid)
			out := job.finished(t)
			if !errors.Is(out.err, ErrGitWorktreePilotPrepare) || errors.Is(out.err, errBacklogSandboxCleanup) || out.result.Prepared != (PreparedGitWorktree{}) || out.result.Released || out.log != "" {
				t.Fatalf("invalid preparation: %+v, %v, output=%s", out.result, out.err, out.log)
			}
			assertDockerTestSandboxRemoved(t, job.runID)
		}
	})

	t.Run("failed execution is recycled while the other job waits", func(t *testing.T) {
		job := startGitWorktreeTest(t, p, inputFail)
		peer := startGitWorktreeTest(t, p, inputB)
		prepared := job.prepared(t)
		preparedPeer := peer.prepared(t)
		job.release <- nil
		out := job.finished(t)
		if out.err != nil || out.result.Prepared != prepared || !out.result.Released || out.result.ExitCode != 1 || !strings.Contains(out.log, "expected synthetic test failure") {
			t.Fatalf("failed execution: %+v, %v, output=%s", out.result, out.err, out.log)
		}
		assertDockerTestSandboxRemoved(t, job.runID)
		assertGitWorktreeRunning(t, engine, preparedPeer.WorktreeID)
		peer.cancel()
		remaining := peer.finished(t)
		if !errors.Is(remaining.err, context.Canceled) || errors.Is(remaining.err, errBacklogSandboxCleanup) || remaining.result.Released || remaining.log != "" {
			t.Fatalf("parallel job cancelled after the other failed: %+v, %v, output=%s", remaining.result, remaining.err, remaining.log)
		}
		assertDockerTestSandboxRemoved(t, peer.runID)
		t.Logf("测试实际失败并独立回收，exit=%d，SHA=%s，对端仍可独立取消", out.result.ExitCode, prepared.BaseSHA)
	})
}

type gitWorktreeTestJob struct {
	runID   string
	cancel  context.CancelFunc
	ready   chan PreparedGitWorktree
	release chan error
	done    chan gitWorktreeTestOutcome
}

type gitWorktreeTestOutcome struct {
	result GitWorktreePilotResult
	log    string
	err    error
}

func startGitWorktreeTest(t *testing.T, p *Pipeline, input GitWorktreePilotInput) gitWorktreeTestJob {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	job := gitWorktreeTestJob{
		runID: "il1byf-" + rand.Text(), cancel: cancel, ready: make(chan PreparedGitWorktree),
		release: make(chan error, 1), done: make(chan gitWorktreeTestOutcome, 1),
	}
	go func() {
		var log bytes.Buffer
		result, err := p.RunGitWorktreePilot(ctx, job.runID, input, func(ctx context.Context, prepared PreparedGitWorktree) error {
			select {
			case job.ready <- prepared:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-job.release:
				return err
			case <-ctx.Done():
				// 即使调用方恰好在取消时返回成功，已取消的作业也不得放行。
				return nil
			}
		}, &log)
		job.done <- gitWorktreeTestOutcome{result, log.String(), err}
	}()
	return job
}

func (j gitWorktreeTestJob) prepared(t *testing.T) PreparedGitWorktree {
	t.Helper()
	select {
	case receipt := <-j.ready:
		return receipt
	case out := <-j.done:
		t.Fatalf("job %s finished before it was prepared: %+v, %v, output=%s", j.runID, out.result, out.err, out.log)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	return PreparedGitWorktree{}
}

func (j gitWorktreeTestJob) finished(t *testing.T) gitWorktreeTestOutcome {
	t.Helper()
	select {
	case out := <-j.done:
		return out
	case unexpected := <-j.ready:
		t.Fatalf("job %s reached an unexpected authorization: %+v", j.runID, unexpected)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	return gitWorktreeTestOutcome{}
}

func assertGitWorktreeRunning(t *testing.T, engine backlogEngine, id string) {
	t.Helper()
	var inspect struct {
		State      struct{ Running bool }
		Config     struct{ User string }
		HostConfig struct {
			NetworkMode    string
			ReadonlyRootfs bool
			Privileged     bool
			Binds          []string
			Tmpfs          map[string]string
		}
		Mounts []struct{ Type string }
	}
	if err := engine.json(t.Context(), http.MethodGet, "/containers/"+id+"/json", nil, &inspect); err != nil || !inspect.State.Running {
		t.Fatalf("expected live job container %s, got %+v, %v", id, inspect, err)
	}
	if inspect.Config.User != "65532:65532" || inspect.HostConfig.NetworkMode != "none" || !inspect.HostConfig.ReadonlyRootfs ||
		inspect.HostConfig.Privileged || len(inspect.HostConfig.Binds) != 0 || inspect.HostConfig.Tmpfs["/work"] == "" {
		t.Fatalf("job container %s broke workspace isolation: %+v", id, inspect)
	}
	for _, mount := range inspect.Mounts {
		if mount.Type != "tmpfs" {
			t.Fatalf("job container %s has a non-private mount: %+v", id, mount)
		}
	}
}

func gitWorktreeTestInterval(t *testing.T, output string) (started, ended time.Time) {
	t.Helper()
	for line := range strings.SplitSeq(output, "\n") {
		var event struct {
			Action, Test string
			Time         time.Time
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Test != "TestWorktree" {
			continue
		}
		switch event.Action {
		case "run":
			started = event.Time
		case "pass":
			ended = event.Time
		}
	}
	if started.IsZero() || ended.IsZero() {
		t.Fatalf("missing real Go test events: %s", output)
	}
	return started, ended
}

func gitWorktreeFixture(t *testing.T, own, peer string, seconds int, fail bool) GitWorktreePilotInput {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir,
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@local",
			"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@local"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("synthetic git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--object-format=sha1", "--template=", "-b", "fixture")
	for file, data := range map[string]string{
		"go.mod":          "module fixture.local/worktree\n\ngo 1.26\n",
		"marker.txt":      own,
		own + "-only.txt": own,
		"worktree_test.go": fmt.Sprintf(`package worktree
import ("os"; "strings"; "testing"; "time")
func TestWorktree(t *testing.T) {
    const own, peer = %q, %q
    for check := range 2 {
        marker, err := os.ReadFile("marker.txt")
        if err != nil || string(marker) != own { t.Fatalf("workspace marker: %%q, %%v", marker, err) }
        if _, err := os.Stat(own+"-only.txt"); err != nil { t.Fatal(err) }
        for _, path := range []string{peer+"-only.txt", "/var/run/docker.sock", "/sandbox/docker.sock"} {
            if _, err := os.Stat(path); !os.IsNotExist(err) { t.Fatalf("unexpected %%s: %%v", path, err) }
        }
        git, err := os.ReadFile(".git")
        if err != nil || !strings.HasPrefix(string(git), "gitdir: /work/") { t.Fatalf("not a private linked worktree: %%v", err) }
        t.Logf("marker=%%s", own)
        if check == 0 { time.Sleep(%d * time.Second) }
    }
    if %t { t.Fatal("expected synthetic test failure") }
}
`, own, peer, seconds, fail),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-m", "synthetic source")
	base := git("rev-parse", "HEAD")
	bundlePath := filepath.Join(t.TempDir(), "source.bundle")
	git("bundle", "create", bundlePath, "fixture")
	bundle, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	return GitWorktreePilotInput{Bundle: bundle, BaseSHA: base}
}
