package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

const gitWorktreePilotImage = "I3_GIT_WORKTREE_PILOT_IMAGE"

var (
	ErrGitWorktreePilotInput   = errors.New("Git 工作区试点需要作业 ID、限定大小的合成 bundle、完整提交 SHA 和可信放行回调")
	ErrGitWorktreePilotPrepare = errors.New("Git 工作区试点未能核对实际检出的提交")
	gitWorktreeCommitSHA       = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type GitWorktreePilotInput struct {
	Bundle  []byte // 仅接受可信调用方准备的本机合成 Git bundle。
	BaseSHA string // 预期的完整 Git SHA-1 提交对象 ID。
}

type PreparedGitWorktree struct {
	WorktreeID string // 不透明的单次作业工作区标识。
	BaseSHA    string // 容器内从已检出的 HEAD 回读的提交对象 ID。
}

type GitWorktreePilotResult struct {
	Prepared  PreparedGitWorktree
	Released  bool // 已向容器写入放行指令，即使此后的传输、执行确认或回收失败。
	ExitCode  int  // 仅在 error 为 nil 时表示 Docker 确认的退出状态。
	execution backlogTestExecution
}

// RunGitWorktreePilot 在本机专用测试引擎上执行合成 Go 作业。可信调用方在 authorize
// 返回 nil 前须已确认本次领取事实。回调应遵守上下文，拒绝或出错均不得放行。
// 本方法收尾时回收工作区，业务事实由调用方负责。
func (p *Pipeline) RunGitWorktreePilot(ctx context.Context, runID string, input GitWorktreePilotInput,
	authorize func(context.Context, PreparedGitWorktree) error, output io.Writer) (result GitWorktreePilotResult, err error) {
	if strings.TrimSpace(runID) == "" || len(input.Bundle) == 0 || len(input.Bundle) > maxBacklogWorkspace ||
		!gitWorktreeCommitSHA.MatchString(input.BaseSHA) || authorize == nil {
		return result, ErrGitWorktreePilotInput
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !backlogSHA256.MatchString(os.Getenv(gitWorktreePilotImage)) {
		return result, errors.New("Git 工作区试点需在 " + gitWorktreePilotImage + " 配置预装本机镜像的完整 ID")
	}
	if output == nil {
		output = io.Discard
	}
	env := append(slices.Clone(backlogGoSandboxEnv),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=",
		"GIT_WORKTREE_BASE="+input.BaseSHA)
	config := dockerTestSandboxConfig{
		imageEnv: gitWorktreePilotImage, socketEnv: backlogTestDockerSocket, env: env,
		command:         fmt.Sprintf(gitWorktreePilotSetup, len(input.Bundle)) + backlogTestSandboxCommand + "\n",
		evidenceCommand: backlogTestSandboxCommand,
	}
	execution, err := runDockerSandbox(ctx, runID, config, func() (sandboxTransfer, error) {
		return func(ctx context.Context, id string, stream backlogTestAttachConn, reader io.Reader) error {
			return streamGitWorktreePilot(ctx, id, input, authorize, output, &result, stream, reader)
		}, nil
	})
	if result.Released {
		result.execution = execution
	}
	if err != nil {
		return result, errors.Join(err, ctx.Err())
	}
	result.ExitCode = execution.exitCode
	return result, nil
}

// 准备脚本的 stdout 在放行前仅发送一行实际 HEAD。bundle 按长度读取，不能把尾部数据
// 解释为放行指令。关闭日志并禁用 Git 配置、模板与 hook，确保准备阶段不运行源码。
const gitWorktreePilotSetup = `umask 077
mkdir -p /work/home /work/tmp /work/cache /work/modcache
head -c %d > /work/source.bundle
{
  git init --bare --object-format=sha1 --template= /work/repo
  git -C /work/repo bundle unbundle /work/source.bundle
  rm /work/source.bundle
  git -C /work/repo -c core.hooksPath=/dev/null worktree add --detach -- /work/source "$GIT_WORKTREE_BASE"
  cd /work/source
  actual=$(git rev-parse --verify 'HEAD^{commit}')
} </dev/null >/dev/null 2>&1
printf '%%s\n' "$actual"
IFS= read -r permit && test "$permit" = release || exit 125
exec </dev/null || exit 125
`

func streamGitWorktreePilot(ctx context.Context, id string, input GitWorktreePilotInput,
	authorize func(context.Context, PreparedGitWorktree) error, output io.Writer, result *GitWorktreePilotResult,
	stream backlogTestAttachConn, reader io.Reader) error {
	wrote := make(chan struct{})
	var writeErr error
	go func() {
		_, writeErr = io.Copy(stream, bytes.NewReader(input.Bundle))
		close(wrote)
	}()
	transfer := gitWorktreeOutput{output: output, prepare: func(actual string) error {
		if actual != input.BaseSHA {
			return ErrGitWorktreePilotPrepare
		}
		result.Prepared = PreparedGitWorktree{WorktreeID: id, BaseSHA: actual}
		// 已核对 HEAD，说明容器已消费 bundle。仍等待发送方结束后才发送放行行。
		<-wrote
		if writeErr != nil {
			return ErrGitWorktreePilotPrepare
		}
		if err := authorizeGitWorktree(ctx, authorize, result.Prepared); err != nil {
			return err
		}
		if _, err := io.WriteString(stream, "release\n"); err != nil {
			return errors.New("Git 工作区试点放行指令发送失败")
		}
		result.Released = true
		if err := stream.CloseWrite(); err != nil {
			return errors.New("Git 工作区试点输入流关闭失败")
		}
		return nil
	}}
	stderr := gitWorktreeStderr{output: output, released: &result.Released}
	readErr := readBacklogSandboxOutput(&transfer, stderr, reader)
	if readErr != nil || !result.Released {
		_ = stream.Close()
	}
	// 关闭输入连接后，准备失败时阻塞的发送也会退出。
	<-wrote
	if readErr != nil {
		return readErr
	}
	if writeErr != nil || !result.Released {
		return ErrGitWorktreePilotPrepare
	}
	return nil
}

func authorizeGitWorktree(ctx context.Context, authorize func(context.Context, PreparedGitWorktree) error, prepared PreparedGitWorktree) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	authorized := make(chan error, 1)
	go func() { authorized <- authorize(ctx, prepared) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-authorized:
		if err != nil {
			return err
		}
		return ctx.Err()
	}
}

type gitWorktreeOutput struct {
	output  io.Writer
	prepare func(string) error
	head    []byte
}

func (w *gitWorktreeOutput) Write(data []byte) (int, error) {
	if w.prepare == nil {
		return w.output.Write(data)
	}
	head, tail, complete := bytes.Cut(data, []byte{'\n'})
	if len(w.head)+len(head) > 40 || len(tail) != 0 {
		return 0, ErrGitWorktreePilotPrepare
	}
	w.head = append(w.head, head...)
	if complete {
		if err := w.prepare(string(w.head)); err != nil {
			return 0, err
		}
		w.prepare = nil
	}
	return len(data), nil
}

type gitWorktreeStderr struct {
	output   io.Writer
	released *bool
}

func (w gitWorktreeStderr) Write(data []byte) (int, error) {
	if !*w.released {
		return len(data), nil
	}
	return w.output.Write(data)
}
