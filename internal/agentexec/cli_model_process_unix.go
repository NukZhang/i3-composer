//go:build unix

package agentexec

import (
	"os/exec"
	"syscall"
)

func configureCLIModelProcess(cmd *exec.Cmd) {
	// 独立进程组：取消/超时时连同 claude 派生的子进程一起回收，避免孤儿进程。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateCLIModelProcess(cmd *exec.Cmd, force bool) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
		_ = cmd.Process.Signal(sig)
	}
}
