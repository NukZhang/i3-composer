//go:build !linux && !darwin

package scm

import (
	"errors"
	"os/exec"
)

func configureGiteeGitCommand(*exec.Cmd) (func() error, error) {
	return nil, errors.New("Gitee Git HTTPS 提交需要支持进程组回收的 Linux 或 macOS 运行环境")
}
