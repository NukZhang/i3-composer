//go:build !darwin

package agentexec

import (
	"os"
	"os/exec"
)

func cliPrivateDir(string) error          { return ErrCLIUnavailable }
func cliLock(string) (*os.File, error)    { return nil, ErrCLIUnavailable }
func cliConfigureProcess(*exec.Cmd)       {}
func cliTerminateProcess(*exec.Cmd, bool) {}
