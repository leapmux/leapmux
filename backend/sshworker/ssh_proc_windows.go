//go:build windows

package sshworker

import (
	"os/exec"

	"github.com/leapmux/leapmux/util/procutil"
)

func configureSSHCommand(cmd *exec.Cmd) {
	procutil.HideConsoleWindow(cmd)
	cmd.WaitDelay = sshCommandWaitDelay
}
