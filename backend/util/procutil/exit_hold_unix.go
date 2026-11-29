//go:build !windows

package procutil

import (
	"os"
	"syscall"
)

// raiseHangUp sends one SIGHUP to this process.
func raiseHangUp() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
}
