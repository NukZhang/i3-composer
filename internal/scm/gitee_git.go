package scm

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"
)

type giteeGitOpener func(context.Context, string, string, string) (giteeGit, func(), error)

type giteeGit struct {
	remote string
	run    func(context.Context, string, ...string) (string, error)
}

func openGiteeGit(ctx context.Context, remote, login, token string) (giteeGit, func(), error) {
	u, err := url.Parse(remote)
	if err != nil || u.Scheme != "https" || u.Host != "gitee.com" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(u.Path, "\r\n") {
		return giteeGit{}, nil, errors.New("Gitee Git HTTPS 地址无效")
	}
	basic := base64.StdEncoding.EncodeToString([]byte(login + ":" + token))
	return initGiteeGit(ctx, remote, []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http." + remote + ".extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic " + basic,
	})
}

func initGiteeGit(ctx context.Context, remote string, networkEnv []string) (giteeGit, func(), error) {
	executable, err := exec.LookPath("git")
	if err != nil {
		return giteeGit{}, nil, errors.New("Gitee 任务分支提交需要 Git HTTPS 客户端")
	}
	dir, err := os.MkdirTemp("", "i3-gitee-commit-")
	if err != nil {
		return giteeGit{}, nil, errors.New("无法创建 Gitee 提交临时目录")
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	git := giteeGit{remote: remote, run: func(ctx context.Context, input string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, append([]string{"--literal-pathspecs",
			"-c", "http.followRedirects=false", "-c", "http.sslVerify=true", "-c", "credential.helper=",
			"-c", "core.hooksPath=" + os.DevNull, "-c", "core.protectHFS=true", "-c", "core.protectNTFS=true"}, args...)...)
		stopGroup, err := configureGiteeGitCommand(cmd)
		if err != nil {
			return "", err
		}
		cmd.Dir = dir
		// 只传 Git 的必需环境，避免继承重定向、凭据助手、代理或 Git trace。
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https"}
		switch args[0] {
		case "fetch", "push", "ls-remote":
			cmd.Env = append(cmd.Env, networkEnv...)
		}
		cmd.Stdin = strings.NewReader(input)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			if errors.Is(err, exec.ErrWaitDelay) || ctx.Err() != nil {
				_ = stopGroup()
			}
			message := strings.ToLower(stderr.String() + stdout.String())
			switch {
			case strings.Contains(message, "authentication failed"), strings.Contains(message, "returned error: 401"),
				strings.Contains(message, "returned error: 403"), strings.Contains(message, "permission denied"),
				strings.Contains(message, "not allowed to push"), strings.Contains(message, "protected branch"):
				return "", ErrGiteeCommitPermission
			case ctx.Err() != nil:
				return "", ErrGiteeCommitUnknown
			default:
				return "", fmt.Errorf("Gitee Git %s 失败，请核对仓库权限、基线或网络", args[0])
			}
		}
		return stdout.String(), nil
	}}
	if _, err := git.run(ctx, "", "init", "--bare", "--template=", "--object-format=sha1"); err != nil {
		cleanup()
		return giteeGit{}, nil, err
	}
	return git, cleanup, nil
}

func (git giteeGit) candidate(ctx context.Context, req CommitRequest) (string, error) {
	if _, err := git.run(ctx, "", "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
		"--depth=1", "--", git.remote, req.BaseSHA); err != nil {
		return "", err
	}
	parent, err := git.run(ctx, "", "cat-file", "-t", req.BaseSHA)
	if err != nil || strings.TrimSpace(parent) != "commit" {
		return "", errors.New("Gitee 基线不是可核对的 Git 提交")
	}
	if _, err := git.run(ctx, "", "read-tree", req.BaseSHA); err != nil {
		return "", err
	}
	paths := sortedPaths(req.Files)
	for _, name := range paths {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, exists := req.Files[dir]; exists {
				return "", errors.New("Gitee 提交包含互相重叠的文件路径")
			}
		}
	}
	modes, err := git.fileModes(ctx, req.BaseSHA, paths)
	if err != nil {
		return "", err
	}
	var index strings.Builder
	for _, path := range paths {
		blob, err := git.run(ctx, req.Files[path], "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		mode := "100644"
		if modes[path] == "100755" {
			mode = "100755"
		}
		fmt.Fprintf(&index, "%s %s\t%s\x00", mode, strings.TrimSpace(blob), path)
	}
	if _, err := git.run(ctx, index.String(), "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	tree, err := git.run(ctx, "", "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	// Git 的 index-info 在写目录子项时可能移除同名的旧父路径。只允许改动请求的文件。
	delta, err := git.run(ctx, "", "diff-tree", "--no-commit-id", "--name-only", "--no-renames", "-r", "-z", req.BaseSHA, tree)
	if err != nil {
		return "", err
	}
	for name := range strings.SplitSeq(strings.TrimSuffix(delta, "\x00"), "\x00") {
		if _, selected := req.Files[name]; name != "" && !selected {
			return "", errors.New("Gitee 提交路径和基线中的文件或目录冲突")
		}
	}
	at, err := time.Parse(time.RFC3339, req.CommitDate)
	if err != nil {
		return "", err
	}
	// 时间来自不可变请求事实。直接写提交对象可保证任意进程重试都生成相同的 SHA。
	identity := "i3 Composer <i3-composer@localhost> " + strconv.FormatInt(at.Unix(), 10) + " +0000"
	var commit strings.Builder
	fmt.Fprintf(&commit, "tree %s\nparent %s\nauthor %s\ncommitter %s\n", tree, req.BaseSHA, identity, identity)
	if req.OperationID != "" {
		// 并发的不同意图即使父提交、文件与日期完全相同，也需要不同的对象证据。
		fmt.Fprintf(&commit, "i3-operation %s\n", req.OperationID)
	}
	commit.WriteByte('\n')
	io.WriteString(&commit, strings.TrimRight(req.Message, "\n")+"\n")
	sha, err := git.run(ctx, commit.String(), "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	sha = strings.TrimSpace(sha)
	if !giteeSHA1.MatchString(sha) {
		return "", ErrGiteeCommitUnknown
	}
	return sha, nil
}

func (git giteeGit) fileModes(ctx context.Context, base string, paths []string) (map[string]string, error) {
	// 逐批传参避免大量小文件触发系统 argv 长度限制，读取的仍是同一个不可变父提交。
	modes := make(map[string]string)
	for at := 0; at < len(paths); {
		end := min(at+64, len(paths))
		raw, err := git.run(ctx, "", append([]string{"ls-tree", "-z", "--full-tree", base, "--"}, paths[at:end]...)...)
		if err != nil {
			return nil, err
		}
		for entry := range strings.SplitSeq(raw, "\x00") {
			if entry == "" {
				continue
			}
			header, path, ok := strings.Cut(entry, "\t")
			mode, _, _ := strings.Cut(header, " ")
			if !ok || (mode != "100644" && mode != "100755") {
				return nil, errors.New("Gitee 提交只允许修改普通文件")
			}
			modes[path] = mode
		}
		at = end
	}
	return modes, nil
}
