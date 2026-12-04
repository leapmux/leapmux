//go:build !windows

package procutil

import (
	"os"
	"os/signal"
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
// that a process sends to itself to another of its threads, after kill
// returns. So raiseHangUp then waits: its caller, the last release, holds the
// exit holds, so neither that caller nor SealExit -- and the os.Exit with the
// status of the command that follows it -- runs before the signal ends the
// process. If the signal never ends it, raiseHangUp exits with 128+SIGHUP, the
// status that a shell reports for a process that SIGHUP ended.
func raiseHangUp() {
	signal.Reset(syscall.SIGHUP)
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err == nil {
		time.Sleep(hangUpGrace)
	}
	os.Exit(128 + int(syscall.SIGHUP))
}
