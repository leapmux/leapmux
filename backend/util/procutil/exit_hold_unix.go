//go:build !windows

package procutil

import (
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

// hangUpGrace limits how long raiseHangUp waits for the raised SIGHUP to end
// the process. The kernel delivers it in far less; the limit only keeps a
// process whose signal never arrives from waiting forever.
const hangUpGrace = 10 * time.Second

// raiseHangUp ends this process by SIGHUP, as a hang-up without a hold does,
// and never returns.
//
// It first restores the default action of SIGHUP, so no subscriber can take
// the signal and leave the process running. The kernel can deliver a signal
// after the send returns. Send to the calling thread when the platform
// supports it, then wait for delivery. The last release holds the mutex
// while raising SIGHUP, so SealExit cannot return and let main exit first.
// If delivery fails, exit with the status a shell reports for SIGHUP.
func raiseHangUp() {
	signal.Reset(syscall.SIGHUP)
	runtime.LockOSThread()
	sent := raiseHangUpOnCurrentThread()
	runtime.UnlockOSThread()
	if !sent {
		sent = syscall.Kill(os.Getpid(), syscall.SIGHUP) == nil
	}
	if sent {
		time.Sleep(hangUpGrace)
	}
	os.Exit(128 + int(syscall.SIGHUP))
}
