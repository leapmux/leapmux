//go:build !windows

package procutil

import (
	"os"
	"runtime"
	"syscall"
)

// raiseHangUp delivers SIGHUP on the calling thread. A process-directed kill
// can return before another thread handles the signal, so main can call
// os.Exit before the hang-up takes effect.
func raiseHangUp() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if raiseHangUpOnCurrentThread() {
		return
	}
	// Preserve delivery on systems without a thread-directed sender.
	_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
}
