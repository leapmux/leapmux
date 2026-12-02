//go:build !windows

package sshworker

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureSSHCommand(cmd *exec.Cmd) {
	// Setsid creates a new session and dedicated process group (pgid == pid)
	// AND detaches any controlling /dev/tty so ProxyJump child `ssh -W`
	// processes (which do not inherit `-o BatchMode=yes`) fail immediately
	// instead of blocking on a TTY prompt.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		return killSSHProcessGroup(cmd)
	}
	cmd.WaitDelay = sshCommandWaitDelay
}

func killSSHProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return cmd.Process.Kill()
	}
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return cmd.Process.Kill()
}
