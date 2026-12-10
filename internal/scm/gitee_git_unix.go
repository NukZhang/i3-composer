//go:build linux || darwin

package scm

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func configureGiteeGitCommand(cmd *exec.Cmd) (func() error, error) {
	// Git 的 HTTPS helper 持有认证环境和标准流，取消时必须收回整组进程。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd.Cancel, nil
}
