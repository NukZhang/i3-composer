//go:build !unix

package agentexec

import "os/exec"

func configureCLIModelProcess(*exec.Cmd) {}

func terminateCLIModelProcess(cmd *exec.Cmd, _ bool) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
