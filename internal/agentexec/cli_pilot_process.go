package agentexec

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cliWire struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cliRPCError    `json:"error,omitempty"`
}

type cliRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cliRPCError) Error() string { return fmt.Sprintf("Codex RPC (%d)", e.Code) }

type cliProcess struct {
	cmd    *exec.Cmd
	stdin  *os.File
	done   chan struct{}
	reaped chan struct{}

	mu      sync.Mutex
	writeMu sync.Mutex
	next    uint64
	waiting map[string]chan cliWire
}

func (s *CLISession) startProcess(ctx context.Context, relayAddress string) error {
	work := s.pilot.cfg.Workspace
	binary := s.pilot.cfg.BinaryPath
	home := filepath.Join(s.dir, "runtime")
	if err := cliPrivateDir(home); err != nil {
		return err
	}
	for _, path := range []string{filepath.Join(home, "codex"), filepath.Join(home, "tmp")} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := cliPrivateDir(path); err != nil {
			return err
		}
	}
	config := fmt.Sprintf(`model = %q
model_provider = "i3_synthetic"
approval_policy = "never"
sandbox_mode = "read-only"
web_search = "disabled"
[projects.%q]
trust_level = "untrusted"
[analytics]
enabled = false
[features]
shell_tool = false
shell_snapshot = false
untrusted_as_tool_output = false
[model_providers.i3_synthetic]
name = "i3 synthetic loopback"
base_url = %q
env_key = "I3_CLI_RELAY_KEY"
wire_api = "responses"
requires_openai_auth = false
request_max_retries = 0
stream_max_retries = 0
`, s.pilot.cfg.Model, work, "http://"+relayAddress+"/v1")
	if err := cliWriteFile(filepath.Join(home, "codex", "config.toml"), func(f *os.File) error {
		_, err := f.WriteString(config)
		return err
	}); err != nil {
		return err
	}
	profile := filepath.Join(home, "app-server.sb")
	if err := cliWriteFile(profile, func(f *os.File) error {
		_, err := f.WriteString(cliSandbox(binary, work, home, relayAddress))
		return err
	}); err != nil {
		return err
	}
	cmd := exec.Command("/usr/bin/sandbox-exec", "-f", profile, binary, "app-server", "--listen", "stdio://", "--strict-config")
	cmd.Dir = work
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=en_US.UTF-8", "HOME=" + home,
		"CODEX_HOME=" + filepath.Join(home, "codex"), "TMPDIR=" + filepath.Join(home, "tmp"), "I3_CLI_RELAY_KEY=" + s.relayToken}
	cliConfigureProcess(cmd)
	proc, err := startCLIProcess(cmd, s.handleWire, s.processLost)
	if err != nil {
		return fmt.Errorf("CLI 子进程启动失败: %w", err)
	}
	s.mu.Lock()
	s.proc = proc
	s.mu.Unlock()
	var init struct {
		UserAgent string `json:"userAgent"`
	}
	err = proc.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{"name": "i3-composer-cli-pilot", "version": "1"},
		// 该固定版本把同轮关联用的 additionalContext 列为实验协议字段。
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &init)
	if err != nil || !strings.Contains(init.UserAgent, "/"+CodexPilotVersion+" ") {
		return fmt.Errorf("%w: Codex 初始化或协议版本核对失败", ErrCLIUnavailable)
	}
	if err := proc.write(ctx, map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	params := map[string]any{"cwd": work, "model": s.pilot.cfg.Model, "modelProvider": "i3_synthetic",
		"sandbox": "read-only", "approvalPolicy": "never", "baseInstructions": cliInstruction}
	method := "thread/start"
	if s.identity.ThreadID != "" {
		params["threadId"] = s.identity.ThreadID
		params["excludeTurns"] = true
		method = "thread/resume"
	}
	var response struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Cwd            string `json:"cwd"`
		Model          string `json:"model"`
		ModelProvider  string `json:"modelProvider"`
		ApprovalPolicy string `json:"approvalPolicy"`
		Sandbox        struct {
			Type          string `json:"type"`
			NetworkAccess bool   `json:"networkAccess"`
		} `json:"sandbox"`
	}
	if err := proc.call(ctx, method, params, &response); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrCLIUnavailable, method, err)
	}
	if !cliID.MatchString(response.Thread.ID) || (s.identity.ThreadID != "" && response.Thread.ID != s.identity.ThreadID) ||
		response.Cwd != work || response.Model != s.pilot.cfg.Model || response.ModelProvider != "i3_synthetic" ||
		response.ApprovalPolicy != "never" || response.Sandbox.Type != "readOnly" || response.Sandbox.NetworkAccess {
		return fmt.Errorf("%w: Codex 线程返回的身份或权限配置不匹配", ErrCLIUnavailable)
	}
	s.mu.Lock()
	s.identity.ThreadID = response.Thread.ID
	s.mu.Unlock()
	return nil
}

func startCLIProcess(cmd *exec.Cmd, notify func(cliWire), onExit func()) (*cliProcess, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	// 诊断可能携带私有正文。默认由 os/exec 将 stderr 接至空设备。
	cmd.Stdout = write
	if err := cmd.Start(); err != nil {
		stdin.Close()
		read.Close()
		write.Close()
		return nil, err
	}
	write.Close()
	p := &cliProcess{cmd: cmd, stdin: stdin.(*os.File), done: make(chan struct{}), reaped: make(chan struct{}),
		waiting: make(map[string]chan cliWire)}
	go func() {
		_ = cmd.Wait()
		close(p.reaped)
	}()
	go func() {
		defer read.Close()
		defer close(p.done)
		defer onExit()
		scanner := bufio.NewScanner(read)
		scanner.Buffer(make([]byte, 16<<10), cliLineLimit)
		for scanner.Scan() {
			var m cliWire
			if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
				break
			}
			if m.Method != "" {
				notify(m)
				continue
			}
			p.mu.Lock()
			if answer := p.waiting[string(m.ID)]; answer != nil {
				select {
				case answer <- m:
				default:
				}
			}
			p.mu.Unlock()
		}
	}()
	return p, nil
}

func (p *cliProcess) call(ctx context.Context, method string, params any, result any) error {
	ctx, cancel := context.WithTimeout(ctx, cliRPCTimeout)
	defer cancel()
	p.mu.Lock()
	p.next++
	id := strconv.FormatUint(p.next, 10)
	answer := make(chan cliWire, 1)
	p.waiting[id] = answer
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiting, id)
		p.mu.Unlock()
	}()
	if err := p.write(ctx, map[string]any{"id": json.RawMessage(id), "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case response := <-answer:
		if response.Error != nil {
			return response.Error
		}
		if len(response.Result) == 0 || json.Unmarshal(response.Result, result) != nil {
			return ErrCLIUnknown
		}
		return nil
	case <-p.done:
		return ErrCLIUnknown
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *cliProcess) write(ctx context.Context, message any) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(cliRPCTimeout)
	}
	if err := p.stdin.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err = p.stdin.Write(append(payload, '\n'))
	return err
}

func (p *cliProcess) close() {
	_ = p.stdin.Close()
	select {
	case <-p.reaped:
	case <-time.After(2 * time.Second):
		cliTerminateProcess(p.cmd, false)
		select {
		case <-p.reaped:
		case <-time.After(2 * time.Second):
			cliTerminateProcess(p.cmd, true)
			<-p.reaped
		}
	}
	// 同组后代不能因关闭 stdio 而继续占用会话目录。
	cliTerminateProcess(p.cmd, true)
	<-p.done
}

func (s *CLISession) processLost() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lost = true
	s.signalChange()
}

func cliSandbox(binary, work, home, relayAddress string) string {
	port := strings.TrimPrefix(relayAddress, "127.0.0.1:")
	return fmt.Sprintf(`(version 1)
(deny default)
(import "dyld-support.sb")
(allow sysctl-read)
(allow process-fork)
(allow mach-lookup (global-name "com.apple.cfprefsd.agent") (global-name "com.apple.cfprefsd.daemon") (local-name "com.apple.cfprefsd.agent") (global-name "com.apple.system.notification_center"))
(allow user-preference-read (preference-domain "com.openai.codex"))
(allow ipc-posix-shm-read* (ipc-posix-name "apple.shm.notification_center") (ipc-posix-name-prefix "apple.cfprefs."))
(allow file-read-metadata (literal "/etc") (literal "/private/etc") (literal "/dev") (path-ancestors %q) (path-ancestors %q) (path-ancestors %q))
(allow file-read* (subpath "/System/Library") (subpath "/usr/lib") (literal "/dev/null") (literal "/dev/urandom") (literal "/dev/random")
  (literal "/private/etc/codex/requirements.toml") (literal "/private/etc/codex/config.toml") (literal "/etc/codex/requirements.toml") (literal "/etc/codex/config.toml")
  (subpath %q) (subpath %q) (literal %q))
(allow file-map-executable (subpath "/System/Library") (subpath "/usr/lib") (literal %q))
(allow file-write* (subpath %q) (literal "/dev/null"))
(allow process-exec (literal %q))
(allow network-outbound (remote tcp "localhost:%s"))
`, binary, work, home, work, home, binary, binary, home, binary, port)
}
