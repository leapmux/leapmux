//go:build !windows

package sshworker

import (
	"os/exec"
	"syscall"
)

func configureSSHCommand(cmd *exec.Cmd) {
	// Setsid creates a new session and dedicated process group (pgid == pid)
	// AND detaches any controlling /dev/tty so ProxyJump child `ssh -W`
	// processes (which do not inherit `-o BatchMode=yes`) fail immediately
	// instead of blocking on a TTY prompt. ProcessOwner owns cancellation and
	// verified process-tree teardown.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = sshCommandWaitDelay
}
