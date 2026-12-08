package agentexec

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func cliPrivateDir(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0700 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return errors.New("CLI 私有目录须由执行用户拥有且权限为 0700")
	}
	return nil
}

func cliLock(dir string) (*os.File, error) {
	path := filepath.Join(dir, "session.lock")
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, ErrCLIConflict
	}
	return f, nil
}

func cliConfigureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func cliTerminateProcess(cmd *exec.Cmd, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-cmd.Process.Pid, sig)
}
