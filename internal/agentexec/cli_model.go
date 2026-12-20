package agentexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// CLI 模型后端（Gitee #IL48ZS 模型 CLI）：
//
// 没有配置 I3_AGENT_API_KEY_FILE 时，用本机已认证的 claude CLI 做纯文本补全。
// 这里只封装 headless 单次调用契约：
//
//	claude -p --output-format json --no-session-persistence --tools '' \
//	  --system-prompt '<system>' [--model <model>]
//
// 用户任务从 stdin 写入，输出单行 JSON。凭据由子进程继承的进程环境提供，
// 本包不读取、不落盘、不打印任何密钥。
//
// 已知边界：CLI 后端不支持多轮工具调用（CompleteWithTools 明确拒绝），
// 也不用 HTTP 客户端的 150 秒超时——单阶段设计输出可能很慢，默认给 10 分钟。

const (
	cliDefaultModelName = "claude-code"
	cliEndpoint         = "cli:claude"
	defaultCLITimeout   = 10 * time.Minute
	cliStderrTailBytes  = 1024
	cliResultTailBytes  = 400
)

// ErrCLIToolsUnsupported 表示当前模型后端是 CLI，不支持工具调用循环。
var ErrCLIToolsUnsupported = errors.New("当前模型后端（CLI）不支持工具调用循环")

// CLIOutputTruncatedError 是 CLI 后端因 stop_reason=max_tokens 提前截断时的错误。
// 它包住 ErrOutputTruncated（errors.Is 行为不变），并保留本次已消耗的 usage 合计
// 与模型名，供上层累计 tokens 与诊断使用；不把半截 result 当成功。
type CLIOutputTruncatedError struct {
	Tokens int
	Model  string
}

func (e *CLIOutputTruncatedError) Error() string {
	if e == nil {
		return ErrOutputTruncated.Error()
	}
	return fmt.Sprintf("%v（CLI stop_reason=max_tokens, tokens=%d）：模型未返回完整产出，请缩小任务范围后重试",
		ErrOutputTruncated, e.Tokens)
}

func (e *CLIOutputTruncatedError) Unwrap() error { return ErrOutputTruncated }

func (m *ChatModel) isCLI() bool {
	return m != nil && m.cliBinary != ""
}

// NewCLIChatModel 构造 CLI 模型后端。binary 必须是存在且可执行的本地命令（或绝对路径）。
// model 为空表示不传 --model，沿用本机 claude 的默认模型（例如 ANTHROPIC_MODEL）。
func NewCLIChatModel(binary, model string, timeout time.Duration) (*ChatModel, error) {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return nil, errors.New("CLI 模型后端需要可执行文件路径")
	}
	info, err := os.Stat(binary)
	if err != nil {
		return nil, fmt.Errorf("找不到 CLI 可执行文件 %q：%w", binary, err)
	}
	if info.IsDir() || info.Mode().Perm()&0111 == 0 {
		return nil, fmt.Errorf("CLI 路径不可执行：%q", binary)
	}
	if timeout <= 0 {
		timeout = defaultCLITimeout
	}
	model = strings.TrimSpace(model)
	name := model
	if name == "" {
		name = cliDefaultModelName
	}
	return &ChatModel{
		endpoint:   cliEndpoint,
		name:       name,
		cliBinary:  binary,
		cliModel:   model,
		cliTimeout: timeout,
	}, nil
}

// Backend 返回实际使用的模型后端名称（http / cli），供启动日志使用，不含任何密钥。
func (m *ChatModel) Backend() string {
	if m == nil {
		return ""
	}
	if m.isCLI() {
		return "cli"
	}
	return "http"
}

// cliResult 是 claude -p --output-format json 的单行结果 JSON。
type cliResult struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	IsError    bool   `json:"is_error"`
	Result     string `json:"result"`
	StopReason string `json:"stop_reason"`
	SessionID  string `json:"session_id"`
	Usage      struct {
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	} `json:"usage"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
}

func (m *ChatModel) completeWithCLI(ctx context.Context, messages []chatMessage) (Completion, error) {
	systems := make([]string, 0, 2)
	rest := make([]chatMessage, 0, len(messages))
	for _, msg := range messages {
		if msg.Role == "system" {
			if strings.TrimSpace(msg.Content) != "" {
				systems = append(systems, msg.Content)
			}
			continue
		}
		rest = append(rest, msg)
	}
	systemPrompt := strings.Join(systems, "\n\n")
	userInput := renderCLIUserInput(rest)

	args := []string{
		"-p",
		"--output-format", "json",
		"--no-session-persistence",
		"--tools", "",
		"--system-prompt", systemPrompt,
	}
	if m.cliModel != "" {
		args = append(args, "--model", m.cliModel)
	}

	// 独立空目录作为 cwd：避免仓库里的 CLAUDE.md / 项目指令混入提示词。
	workDir, err := os.MkdirTemp("", "i3-cli-model-*")
	if err != nil {
		return Completion{}, fmt.Errorf("CLI 模型后端无法创建临时工作目录：%w", err)
	}
	defer os.RemoveAll(workDir)

	runCtx := ctx
	var cancel context.CancelFunc
	if m.cliTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, m.cliTimeout)
		defer cancel()
	}

	cmd := exec.Command(m.cliBinary, args...)
	cmd.Dir = workDir
	// 继承当前进程环境：本机已认证的 claude CLI 从环境变量读取模型网关配置。
	cmd.Env = os.Environ()
	cmd.Stdin = strings.NewReader(userInput)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	configureCLIModelProcess(cmd)

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Completion{}, fmt.Errorf("CLI 模型进程启动失败：%w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-runCtx.Done():
		terminateCLIModelProcess(cmd, false)
		select {
		case waitErr = <-done:
		case <-time.After(2 * time.Second):
			terminateCLIModelProcess(cmd, true)
			waitErr = <-done
		}
		if ctx.Err() != nil {
			return Completion{}, ctx.Err()
		}
		return Completion{}, fmt.Errorf("CLI 模型调用超时（%s）", m.cliTimeout)
	}
	elapsed := time.Since(start).Milliseconds()

	var parsed cliResult
	parseErr := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &parsed)
	if waitErr != nil {
		detail := cliFailureDetail(parsed, parseErr == nil, stderr.String())
		if detail != "" {
			return Completion{}, fmt.Errorf("CLI 模型进程退出失败（%v）：%s", waitErr, detail)
		}
		return Completion{}, fmt.Errorf("CLI 模型进程退出失败：%w", waitErr)
	}
	if parseErr != nil {
		detail := truncateCLITail(stderr.String(), cliStderrTailBytes)
		if detail != "" {
			return Completion{}, fmt.Errorf("CLI 模型输出不是合法 JSON：%v；stderr=%s", parseErr, detail)
		}
		return Completion{}, fmt.Errorf("CLI 模型输出不是合法 JSON：%v", parseErr)
	}
	if parsed.IsError || parsed.Subtype != "success" {
		detail := cliFailureDetail(parsed, true, stderr.String())
		return Completion{}, fmt.Errorf("CLI 模型返回错误（%s）", detail)
	}
	// usage 合计口径：输入 + 输出 + 缓存写入 + 缓存读取，与 HTTP 后端的 total_tokens
	// 相比，宁可多算上下文读取量也不漏记真实消耗；不同 CLI 版本缺字段按 0 计。
	tokens := parsed.Usage.InputTokens + parsed.Usage.OutputTokens +
		parsed.Usage.CacheCreationInputTokens + parsed.Usage.CacheReadInputTokens
	model := cliResultModel(parsed)
	if model == "" {
		model = m.cliModel
	}
	if model == "" {
		model = m.Name()
	}
	if model == "" {
		model = cliDefaultModelName
	}
	if parsed.StopReason == "max_tokens" {
		return Completion{}, &CLIOutputTruncatedError{Tokens: tokens, Model: model}
	}
	text := strings.TrimSpace(parsed.Result)
	if text == "" {
		return Completion{}, errors.New("CLI 模型未返回完整产出，请缩小任务范围后重试")
	}
	return Completion{
		Text:      text,
		Model:     model,
		RequestID: parsed.SessionID,
		Tokens:    tokens,
		Ms:        elapsed,
	}, nil
}

func renderCLIUserInput(messages []chatMessage) string {
	if len(messages) == 1 {
		return messages[0].Content
	}
	parts := make([]string, 0, len(messages))
	for _, msg := range messages {
		label := msg.Role
		if label == "" {
			label = "user"
		}
		parts = append(parts, "["+label+"]\n"+msg.Content)
	}
	return strings.Join(parts, "\n\n")
}

func cliResultModel(parsed cliResult) string {
	if len(parsed.ModelUsage) == 0 {
		return ""
	}
	// JSON 对象无序；排序取第一个 key，保证同一响应每次得到相同的模型名。
	keys := make([]string, 0, len(parsed.ModelUsage))
	for k := range parsed.ModelUsage {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.TrimSpace(keys[0])
}

func cliFailureDetail(parsed cliResult, hasParsed bool, stderr string) string {
	parts := make([]string, 0, 4)
	if hasParsed {
		if parsed.IsError {
			parts = append(parts, "is_error=true")
		}
		if parsed.Subtype != "" && parsed.Subtype != "success" {
			parts = append(parts, "subtype="+parsed.Subtype)
		}
		if r := strings.TrimSpace(parsed.Result); r != "" {
			parts = append(parts, "result="+truncateCLITail(r, cliResultTailBytes))
		}
	}
	if s := truncateCLITail(stderr, cliStderrTailBytes); s != "" {
		parts = append(parts, "stderr="+s)
	}
	return strings.Join(parts, "; ")
}

// truncateCLITail 保留尾部并在完整 UTF-8 边界截断，避免把整段日志写进错误或账本。
func truncateCLITail(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return "…" + s[start:]
}
