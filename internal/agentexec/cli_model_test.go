package agentexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// CLI 模型后端的单元测试用临时可执行 shell 脚本伪造 claude，不调用真实模型。
// 脚本把收到的 argv / stdin / cwd 落盘，并按 FAKE_CLI_MODE 模拟成功、错误、截断与卡死。

const fakeCLIScript = `#!/bin/sh
if [ -n "$FAKE_CLI_CAPTURE" ]; then
  mkdir -p "$FAKE_CLI_CAPTURE"
  {
    printf 'CWD=%s\n' "$PWD"
    printf 'ARGC=%s\n' "$#"
    for a in "$@"; do printf 'ARG=%s\n' "$a"; done
  } > "$FAKE_CLI_CAPTURE/argv"
  cat > "$FAKE_CLI_CAPTURE/stdin"
fi
mode="${FAKE_CLI_MODE:-success}"
case "$mode" in
success)
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"你好，设计完成","stop_reason":"end_turn","session_id":"sess-123","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":2,"cache_read_input_tokens":3},"modelUsage":{"claude-sonnet-test":{"inputTokens":10}}}'
  ;;
is_error)
  printf '%s\n' '{"type":"result","subtype":"error_max_turns","is_error":true,"result":"权限被拒绝","stop_reason":null,"session_id":"s-err","usage":{}}'
  printf 'stderr detail line\n' >&2
  ;;
badjson)
  printf 'not json at all\n'
  ;;
exitfail)
  printf 'fatal: upstream auth failed\n' >&2
  exit 3
  ;;
bigstderr)
  i=0
  while [ "$i" -lt 300 ]; do
    printf 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n' >&2
    i=$((i+1))
  done
  printf 'TAIL_MARKER\n' >&2
  exit 1
  ;;
truncated)
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"partial output","stop_reason":"max_tokens","session_id":"s-trunc","usage":{"input_tokens":1,"output_tokens":2}}'
  ;;
empty)
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"   ","stop_reason":"end_turn","session_id":"s-empty","usage":{}}'
  ;;
sleep)
  sleep 30 &
  child=$!
  printf '%s %s\n' "$$" "$child" > "$FAKE_CLI_CAPTURE/pid"
  wait
  ;;
esac
`

func fakeCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "claude")
	if err := os.WriteFile(path, []byte(fakeCLIScript), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func setCapture(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FAKE_CLI_CAPTURE", dir)
	t.Setenv("FAKE_CLI_MODE", mode)
	return dir
}

func readCapture(t *testing.T, dir string) (args []string, stdin, cwd string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "argv"))
	if err != nil {
		t.Fatalf("脚本未记录 argv：%v", err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "CWD="):
			cwd = strings.TrimPrefix(line, "CWD=")
		case strings.HasPrefix(line, "ARG="):
			args = append(args, strings.TrimPrefix(line, "ARG="))
		}
	}
	in, err := os.ReadFile(filepath.Join(dir, "stdin"))
	if err != nil {
		t.Fatalf("脚本未记录 stdin：%v", err)
	}
	return args, string(in), cwd
}

func newFakeCLIModel(t *testing.T, model string, timeout time.Duration) *ChatModel {
	t.Helper()
	m, err := NewCLIChatModel(fakeCLI(t), model, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("子进程 %d 仍在运行（孤儿进程未回收）", pid)
}

func TestCLIModelArgumentContractAndParsing(t *testing.T) {
	repoDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	model := newFakeCLIModel(t, "", time.Minute)
	if model.Name() != "claude-code" || model.Backend() != "cli" {
		t.Fatalf("默认 Name/Backend 不符：%q %q", model.Name(), model.Backend())
	}
	capture := setCapture(t, "success")
	comp, err := model.Complete(t.Context(), "系统提示", "用户任务")
	if err != nil {
		t.Fatalf("Complete 失败：%v", err)
	}
	args, stdin, cwd := readCapture(t, capture)
	wantArgs := []string{
		"-p", "--output-format", "json", "--no-session-persistence",
		"--tools", "", "--system-prompt", "系统提示",
	}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("argv 不符：\n got %q\nwant %q", args, wantArgs)
	}
	if stdin != "用户任务" {
		t.Fatalf("stdin 应为用户任务，实际 %q", stdin)
	}
	if cwd == repoDir || !strings.HasPrefix(filepath.Base(cwd), "i3-cli-model-") {
		t.Fatalf("cwd 应为独立临时目录，不能是仓库目录：%q（仓库 %q）", cwd, repoDir)
	}
	if _, err := os.Stat(cwd); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("临时工作目录应在调用后删除：%v", err)
	}
	if comp.Text != "你好，设计完成" {
		t.Fatalf("Text=%q", comp.Text)
	}
	if comp.Model != "claude-sonnet-test" {
		t.Fatalf("Model 应取 modelUsage 第一个 key，实际 %q", comp.Model)
	}
	if comp.Tokens != 20 {
		t.Fatalf("Tokens 应为 usage 合计 10+5+2+3=20，实际 %d", comp.Tokens)
	}
	if comp.RequestID != "sess-123" {
		t.Fatalf("RequestID 应为 session_id，实际 %q", comp.RequestID)
	}
	if comp.Ms < 0 {
		t.Fatalf("Ms 实测不应为负：%d", comp.Ms)
	}
}

func TestCLIModelErrorParsing(t *testing.T) {
	model := newFakeCLIModel(t, "", time.Minute)
	cases := []struct {
		mode string
		want []string
	}{
		{"is_error", []string{"is_error=true", "error_max_turns", "权限被拒绝", "stderr detail line"}},
		{"badjson", []string{"不是合法 JSON"}},
		{"exitfail", []string{"退出失败", "upstream auth failed"}},
		{"empty", []string{"未返回完整产出"}},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			setCapture(t, tc.mode)
			_, err := model.Complete(t.Context(), "sys", "task")
			if err == nil {
				t.Fatal("应返回错误")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("错误应包含 %q，实际 %v", w, err)
				}
			}
		})
	}
	t.Run("truncated", func(t *testing.T) {
		setCapture(t, "truncated")
		_, err := model.Complete(t.Context(), "sys", "task")
		if !errors.Is(err, ErrOutputTruncated) {
			t.Fatalf("stop_reason=max_tokens 应包 ErrOutputTruncated，实际 %v", err)
		}
	})
	t.Run("bigstderr_truncated", func(t *testing.T) {
		setCapture(t, "bigstderr")
		_, err := model.Complete(t.Context(), "sys", "task")
		if err == nil {
			t.Fatal("非零退出应报错")
		}
		if !strings.Contains(err.Error(), "TAIL_MARKER") {
			t.Fatalf("错误应保留 stderr 尾部：%v", err)
		}
		if len(err.Error()) > 4096 {
			t.Fatalf("错误不得塞入整段 stderr，实际长度 %d", len(err.Error()))
		}
	})
}

func TestCLIModelWithModelAndCompleteVariants(t *testing.T) {
	model := newFakeCLIModel(t, "", time.Minute)
	override := model.WithModel("  claude-opus  ")
	if override == model {
		t.Fatal("不同模型名 WithModel 应返回浅拷贝")
	}
	if override.Name() != "claude-opus" || model.Name() != "claude-code" {
		t.Fatalf("WithModel 污染原实例：base=%q override=%q", model.Name(), override.Name())
	}
	capture := setCapture(t, "success")
	if _, err := override.CompleteWithMaxTokens(t.Context(), "sys", "task", 123); err != nil {
		t.Fatal(err)
	}
	args, _, _ := readCapture(t, capture)
	if !slices.Contains(args, "--model") {
		t.Fatalf("WithModel 覆盖后应传 --model：%q", args)
	}
	idx := slices.Index(args, "--model")
	if idx+1 >= len(args) || args[idx+1] != "claude-opus" {
		t.Fatalf("--model 值应为覆盖模型名：%q", args)
	}

	// 原始实例不传 --model，沿用本机默认模型。
	capture = setCapture(t, "success")
	comp, err := model.CompleteRequest(t.Context(), Request{Instruction: "sys", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	args, _, _ = readCapture(t, capture)
	if slices.Contains(args, "--model") {
		t.Fatalf("未显式指定模型时不应传 --model：%q", args)
	}
	if comp.Text == "" {
		t.Fatal("CompleteRequest 应走 CLI 返回正文")
	}

	// 构造时显式指定模型：Name 用该模型名，并传 --model。
	explicit := newFakeCLIModel(t, "my-model", time.Minute)
	if explicit.Name() != "my-model" {
		t.Fatalf("显式模型名应作为 Name，实际 %q", explicit.Name())
	}
	capture = setCapture(t, "success")
	if _, err := explicit.CompleteRequest(t.Context(), Request{Instruction: "sys", Task: "task", Model: "req-model"}); err != nil {
		t.Fatal(err)
	}
	args, _, _ = readCapture(t, capture)
	idx = slices.Index(args, "--model")
	if idx < 0 || idx+1 >= len(args) || args[idx+1] != "req-model" {
		t.Fatalf("CompleteRequest 单次覆盖模型应传 --model req-model：%q", args)
	}
	if explicit.Name() != "my-model" {
		t.Fatalf("CompleteRequest 不得污染原实例：%q", explicit.Name())
	}
}

func TestCLIModelCancellationKillsProcessGroup(t *testing.T) {
	model := newFakeCLIModel(t, "", 10*time.Minute)
	capture := setCapture(t, "sleep")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := model.Complete(ctx, "sys", "task")
		errCh <- err
	}()
	pidFile := filepath.Join(capture, "pid")
	var pids []int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			for _, f := range strings.Fields(string(b)) {
				if pid, convErr := strconv.Atoi(f); convErr == nil {
					pids = append(pids, pid)
				}
			}
			if len(pids) == 2 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pids) != 2 {
		t.Fatalf("未等到 fake claude 记录进程号：%v", pids)
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ctx 取消应返回 context.Canceled，实际 %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 CLI 调用未及时返回")
	}
	for _, pid := range pids {
		waitProcessGone(t, pid)
	}
}

func TestCLIModelTimeoutKillsProcessGroup(t *testing.T) {
	model := newFakeCLIModel(t, "", 200*time.Millisecond)
	capture := setCapture(t, "sleep")
	start := time.Now()
	_, err := model.Complete(t.Context(), "sys", "task")
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("超时应返回可读错误，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("超时后应及时收尾，实际耗时 %s", elapsed)
	}
	b, readErr := os.ReadFile(filepath.Join(capture, "pid"))
	if readErr == nil {
		for _, f := range strings.Fields(string(b)) {
			if pid, convErr := strconv.Atoi(f); convErr == nil {
				waitProcessGone(t, pid)
			}
		}
	}
}

func TestCLIModelToolLoopRejected(t *testing.T) {
	model := newFakeCLIModel(t, "", time.Minute)
	_, err := model.CompleteWithTools(t.Context(), []ToolMessage{{Role: "user", Content: "hi"}}, nil, 100)
	if !errors.Is(err, ErrCLIToolsUnsupported) || !strings.Contains(err.Error(), "不支持工具调用循环") {
		t.Fatalf("CompleteWithTools 应明确拒绝：%v", err)
	}
	if _, _, err := model.doCompleteWithTools(t.Context(), nil, nil, 100); !errors.Is(err, ErrCLIToolsUnsupported) {
		t.Fatalf("doCompleteWithTools 应明确拒绝：%v", err)
	}
	if _, err := model.RunToolLoop(t.Context(), ToolLoopConfig{Input: "hi"}); !errors.Is(err, ErrCLIToolsUnsupported) {
		t.Fatalf("RunToolLoop 应明确拒绝：%v", err)
	}
	if _, err := model.RunToolLoopDetailed(t.Context(), ToolLoopConfig{Input: "hi"}); !errors.Is(err, ErrCLIToolsUnsupported) {
		t.Fatalf("RunToolLoopDetailed 应明确拒绝：%v", err)
	}
}

func TestCLIModelSessionDraftFields(t *testing.T) {
	model := newFakeCLIModel(t, "", time.Minute)
	if model.endpoint != "cli:claude" || model.name == "" {
		t.Fatalf("CLI 模式 endpoint/name 应有合理值：%q %q", model.endpoint, model.name)
	}
	draft, err := NewSessionDraft(model, "rev-1")
	if err != nil {
		t.Fatalf("NewSessionDraft 不应 panic/报错：%v", err)
	}
	if draft.Version() == "" || draft.ModelName() != "claude-code" {
		t.Fatalf("草图版本或模型名不符：%q %q", draft.Version(), draft.ModelName())
	}
}

func TestNewCLIChatModelRejectsInvalidBinary(t *testing.T) {
	if _, err := NewCLIChatModel(filepath.Join(t.TempDir(), "missing"), "", 0); err == nil {
		t.Fatal("不存在的二进制应报错")
	}
	if _, err := NewCLIChatModel(t.TempDir(), "", 0); err == nil {
		t.Fatal("目录不能作为 CLI 可执行文件")
	}
	file := filepath.Join(t.TempDir(), "not-exec")
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCLIChatModel(file, "", 0); err == nil {
		t.Fatal("不可执行文件应报错")
	}
	// 合理构造时超时缺省回落默认值，且不套用 HTTP 的 150s。
	m, err := NewCLIChatModel(fakeCLI(t), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if m.cliTimeout != defaultCLITimeout || m.cliTimeout <= 150*time.Second {
		t.Fatalf("默认超时应给足（10 分钟），实际 %s", m.cliTimeout)
	}
	if m.Name() != "claude-code" {
		t.Fatalf("默认 Name 应为 claude-code，实际 %q", m.Name())
	}
}
