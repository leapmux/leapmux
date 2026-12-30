//go:build darwin

package procutil

import (
	"errors"
	"math"
	"syscall"

	"golang.org/x/sys/unix"
)

// Process state and exit flag from Darwin's <sys/proc.h>.
const (
	darwinSZOMB  = 5
	darwinPWEXIT = 0x00002000
)

// InspectLiveProcess excludes exiting processes and zombies and extracts an opaque
// start token in a single kern.proc.pid sysctl call.
func InspectLiveProcess(pid int) LiveProcessInfo {
	if pid <= 0 || pid > math.MaxInt32 {
		return LiveProcessInfo{}
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return LiveProcessInfo{}
		}
		// SysctlKinfoProc returns EIO when a vanished PID yields an empty record.
		if errors.Is(err, syscall.EIO) {
			killErr := syscall.Kill(pid, 0)
			return LiveProcessInfo{Alive: killErr == nil || errors.Is(killErr, syscall.EPERM)}
		}
		return LiveProcessInfo{Alive: true}
	}
	return darwinLiveProcess(&kp.Proc)
}

func darwinLiveProcess(proc *unix.ExternProc) LiveProcessInfo {
	// Darwin can deliver NOTE_EXIT while the process table still reports
	// SRUN with P_WEXIT set, before the process reaches SZOMB.
	if proc.P_stat == darwinSZOMB || proc.P_flag&darwinPWEXIT != 0 {
		return LiveProcessInfo{}
	}
	start := int64(proc.P_starttime.Sec)*1_000_000 + int64(proc.P_starttime.Usec)
	if start > 0 {
		return LiveProcessInfo{Alive: true, StartToken: start}
	}
	return LiveProcessInfo{Alive: true}
}
