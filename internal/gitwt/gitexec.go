// Package gitwt 管理基于持久 Bare 仓库的按 Story 隔离 Git Worktree 生命周期。
package gitwt

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/logsafe"
)

const (
	defaultBaseBranch  = "main"
	defaultAuthorName  = "i3 Composer"
	defaultAuthorEmail = "i3-composer@localhost"
	defaultGitTimeout  = 2 * time.Minute
	redactedMask       = "[REDACTED]"
)

var safeIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// validateSafeID 校验 unitID / storyID，拒绝路径穿越、目录分隔符、Git 标志注入与 .lock 后缀。
func validateSafeID(field, raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%s 不能为空", field)
	}
	if raw != strings.TrimSpace(raw) {
		return "", fmt.Errorf("%s 不能包含首尾空白字符", field)
	}
	if strings.Contains(raw, "..") || strings.ContainsAny(raw, `/\`) || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%s 包含非法路径穿越字符: %q", field, raw)
	}
	if strings.HasSuffix(strings.ToLower(raw), ".lock") {
		return "", fmt.Errorf("%s 不能以 .lock 结尾", field)
	}
	if !safeIDPattern.MatchString(raw) {
		return "", fmt.Errorf("%s 包含非法字符（仅允许字母、数字及 . _ - 且不能以符号开头）: %q", field, raw)
	}
	return raw, nil
}

// validateBranchName 校验 Git 分支名合法性，避免标志注入或非法引用。
func validateBranchName(branch string) (string, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return "", errors.New("分支名不能为空")
	}
	if strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return "", fmt.Errorf("非法分支名: %q", branch)
	}
	if strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
		strings.Contains(branch, "//") || strings.ContainsAny(branch, " \t\r\n\\~^:?*[\x00") {
		return "", fmt.Errorf("非法分支名: %q", branch)
	}
	for _, seg := range strings.Split(branch, "/") {
		if seg == "" || seg == "." || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".") ||
			strings.HasSuffix(strings.ToLower(seg), ".lock") {
			return "", fmt.Errorf("非法分支名: %q", branch)
		}
	}
	return branch, nil
}

// StoryBranch 规范生成 Story 特性分支名 i3/story/<safe-id>，自动剥离任何路径穿越与非法引用字符。
func StoryBranch(storyID string) string {
	s := strings.TrimSpace(storyID)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	lastDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	clean := b.String()
	for strings.Contains(clean, "..") {
		clean = strings.ReplaceAll(clean, "..", "-")
	}
	clean = strings.Trim(clean, ".-_")
	for strings.HasSuffix(strings.ToLower(clean), ".lock") {
		clean = strings.TrimRight(clean[:len(clean)-len(".lock")], ".-_")
	}
	if clean == "" {
		return ""
	}
	return "i3/story/" + clean
}

// resolvedRemote 保存剥离明文凭据后的远端地址与运行时认证上下文。
// 明文凭据绝不写入 .git/config，仅通过临时 GIT_CONFIG_COUNT 环境变量注入网络操作。
type resolvedRemote struct {
	cleanURL   string
	authScope  string   // http(s)://<host> 前缀，避免凭据跨主机泄露
	authHeader string   // Authorization: Basic <b64>
	secrets    []string // 需在报错日志中强制脱敏的敏感片段
}

func resolveRemote(cfg RepoConfig) (resolvedRemote, error) {
	raw := strings.TrimSpace(cfg.RemoteURL)
	res := resolvedRemote{}
	token := cfg.Token
	username := strings.TrimSpace(cfg.Username)

	if token != "" {
		res.secrets = append(res.secrets, token)
	}

	if raw == "" {
		return res, nil
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return resolvedRemote{}, errors.New("RemoteURL 包含非法控制字符")
	}

	// 检测是否为 HTTP/HTTPS URL；若 URL 内嵌了 userinfo，剥离后转入临时认证头并加入脱敏列表。
	if strings.HasPrefix(strings.ToLower(raw), "http://") || strings.HasPrefix(strings.ToLower(raw), "https://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return resolvedRemote{}, errors.New("RemoteURL 不是有效的 HTTP(S) Git 地址")
		}
		if u.User != nil {
			if pwd, ok := u.User.Password(); ok && pwd != "" {
				res.secrets = append(res.secrets, pwd)
				if token == "" {
					token = pwd
				}
			}
			if u.User.Username() != "" && username == "" {
				username = u.User.Username()
			}
			u.User = nil
		}
		res.cleanURL = u.String()
		if token != "" {
			if username == "" {
				username = "oauth2"
			}
			basic := base64.StdEncoding.EncodeToString([]byte(username + ":" + token))
			res.authScope = u.Scheme + "://" + u.Host
			res.authHeader = "Authorization: Basic " + basic
			res.secrets = append(res.secrets, basic, username+":"+token)
		}
		return res, nil
	}

	// 本地路径、file:// 或 ssh 地址：禁止前导 '-' 防止 git 参数注入。
	if strings.HasPrefix(raw, "-") {
		return resolvedRemote{}, errors.New("RemoteURL 不能以 '-' 开头")
	}
	res.cleanURL = raw
	if token != "" && username != "" {
		basic := base64.StdEncoding.EncodeToString([]byte(username + ":" + token))
		res.secrets = append(res.secrets, basic, username+":"+token)
	}
	return res, nil
}

// redactText 彻底脱敏任意报错或命令输出中的 Token、Basic 凭据与常见敏感信息。
func redactText(text string, secrets ...string) string {
	if text == "" {
		return ""
	}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		text = strings.ReplaceAll(text, s, redactedMask)
		if escaped := url.QueryEscape(s); escaped != "" && escaped != s {
			text = strings.ReplaceAll(text, escaped, redactedMask)
		}
		if escaped := url.PathEscape(s); escaped != "" && escaped != s {
			text = strings.ReplaceAll(text, escaped, redactedMask)
		}
	}
	return logsafe.Text(text)
}

type gitExecOptions struct {
	dir         string
	remote      resolvedRemote
	withAuth    bool
	withAuthor  bool
	authorName  string
	authorEmail string
	extraEnv    []string
}

func (m *Manager) gitBinary() (string, error) {
	if strings.TrimSpace(m.GitBin) != "" {
		return m.GitBin, nil
	}
	bin, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("未找到 git 可执行文件: %w", err)
	}
	return bin, nil
}

// runGit 执行单条 git 命令；所有网络认证仅通过临时 GIT_CONFIG_COUNT 环境变量传入，
// 绝不写入 .git/config 或命令行参数，且 stderr/stdout 在报错时全部脱敏。
func (m *Manager) runGit(ctx context.Context, opts gitExecOptions, args ...string) (string, error) {
	bin, err := m.gitBinary()
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultGitTimeout)
		defer cancel()
	}

	fullArgs := make([]string, 0, len(args)+10)
	fullArgs = append(fullArgs,
		"-c", "credential.helper=",
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "core.protectHFS=true",
		"-c", "core.protectNTFS=true",
	)
	if opts.withAuthor {
		name := strings.TrimSpace(opts.authorName)
		if name == "" {
			name = defaultAuthorName
		}
		email := strings.TrimSpace(opts.authorEmail)
		if email == "" {
			email = defaultAuthorEmail
		}
		fullArgs = append(fullArgs, "-c", "user.name="+name, "-c", "user.email="+email)
	}
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, bin, fullArgs...)
	if opts.dir != "" {
		cmd.Dir = opts.dir
	}

	// 构造干净的最小 Git 环境，屏蔽宿主机全局配置、交互提示与危险协议（如 ext::）。
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=file:http:https:ssh",
	}
	// 透传代理设置（若环境有配置），避免企业内网访问远端仓库失败。
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if opts.withAuth && opts.remote.authScope != "" && opts.remote.authHeader != "" {
		env = append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http."+opts.remote.authScope+".extraHeader",
			"GIT_CONFIG_VALUE_0="+opts.remote.authHeader,
		)
	}
	if len(opts.extraEnv) > 0 {
		env = append(env, opts.extraEnv...)
	}
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		combined := strings.TrimSpace(stderr.String())
		if combined == "" {
			combined = strings.TrimSpace(stdout.String())
		}
		subcmd := "git"
		if len(args) > 0 {
			subcmd = "git " + args[0]
		}
		safeMsg := redactText(combined, opts.remote.secrets...)
		if safeMsg == "" {
			safeMsg = redactText(err.Error(), opts.remote.secrets...)
		}
		return stdout.String(), &gitCommandError{
			subcmd:  subcmd,
			message: safeMsg,
			cause:   err,
		}
	}
	return stdout.String(), nil
}

type gitCommandError struct {
	subcmd  string
	message string
	cause   error
}

func (e *gitCommandError) Error() string {
	return fmt.Sprintf("%s 失败: %s", e.subcmd, e.message)
}

func (e *gitCommandError) Unwrap() error {
	return e.cause
}

// evalPathBestEffort 尽量解析路径中的符号链接（如 macOS 的 /var -> /private/var），
// 使返回路径与 git worktree list 输出保持一致。
func evalPathBestEffort(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	// 路径尚未创建时，向上解析最长已存在祖先目录。
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...)
		}
	}
}
