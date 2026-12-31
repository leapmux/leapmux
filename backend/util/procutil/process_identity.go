package procutil

import (
	"errors"
	"math"
	"os"

	"github.com/shirou/gopsutil/v4/process"
)

// init keeps every start time that this process reads on one boot time.
//
// By default the process library reads the boot time again for each start time.
// Inside a Docker container it calculates that value as the current time minus
// the uptime, cut to whole seconds, and a delay between the two reads moves the
// result. Two reads for one process can then differ by a second, and Runs
// reports a live process as ended.
func init() {
	process.EnableBootTimeCache(true)
}

// ProcessIdentity identifies one process: its pid and the time when it
// started. The system gives a pid to a new process after the first one ends,
// so a pid alone can point at a process that the worker never saw. The start
// time tells the two apart.
//
// The zero value identifies no process: Runs reports false for it, and Kill
// kills nothing.
//
// On Linux the system states the start time relative to the boot time. This
// process reads the boot time once (see init), so a StartTime that it reads
// stays the same for the life of this process.
//
// Another process can read another boot time: an administrator can set the wall
// clock, and inside a Docker container each process calculates the boot time
// again. An identity that such a process recorded then does not match. Runs
// reports false for the process that still runs, and Kill kills nothing. That
// is the safe direction: the worker then stops to wait for the process, and it
// never kills a process that it did not identify.
type ProcessIdentity struct {
	PID int
	// StartTime is when the process started, in milliseconds since the Unix
	// epoch, as the system reports it.
	StartTime int64
}

// IdentifyProcess returns the identity of the process that has pid now. It
// reports false when no process has pid, or when the system states no start
// time for it.
//
// The result identifies the process that the caller means only when the caller
// knows that this process held pid when IdentifyProcess ran. A caller learns
// that, for example, from an authenticated answer of the process that states
// pid and arrives after IdentifyProcess returned.
func IdentifyProcess(pid int) (ProcessIdentity, bool) {
	if pid <= 0 || pid > math.MaxInt32 || !ProcessRuns(pid) {
		return ProcessIdentity{}, false
	}
	start, err := (&process.Process{Pid: int32(pid)}).CreateTime()
	if err != nil || start <= 0 {
		return ProcessIdentity{}, false
	}
	return ProcessIdentity{PID: pid, StartTime: start}, true
}

// IsZero reports whether p identifies no process.
func (p ProcessIdentity) IsZero() bool {
	return p.PID <= 0
}

// Runs reports whether the process still runs: its pid belongs to a process
// with the same start time.
func (p ProcessIdentity) Runs() bool {
	if p.IsZero() {
		return false
	}
	current, ok := IdentifyProcess(p.PID)
	return ok && current == p
}

// couldBeChildOf reports whether p can be a child of parent: both start times
// are known, and p started no earlier than parent. The start time has
// millisecond precision, so a child can share its parent's.
//
// A recorded parent PID alone does not prove the relation on Windows. Windows
// keeps the parent PID of a process whose parent ended, and it gives that PID
// to a new process. csrss.exe and winlogon.exe record smss.exe instances that
// ended at boot, so a process that takes such a PID appears to be their parent.
// Unix reparents orphans instead. A non-atomic snapshot can still mix
// identities after PID reuse, so the creation-order check applies there too.
func (p ProcessIdentity) couldBeChildOf(parent ProcessIdentity) bool {
	return p.StartTime > 0 && parent.StartTime > 0 && p.StartTime >= parent.StartTime
}

// Kill kills the process when it still runs. It reports true when it sent the
// kill. It kills nothing and reports false when the pid now belongs to another
// process or to none, or when the process already ends by itself. It never
// kills the worker's own process.
//
// On Linux and Windows the check and the kill reach one process:
// os.FindProcess holds a pidfd or a process handle, and the system gives the
// pid to no other process while that is open. On macOS and the BSDs,
// os.FindProcess holds nothing. A process that ends, and whose pid a new
// process takes, between the check and the kill would get the kill. That
// window lasts two system calls.
func (p ProcessIdentity) Kill() (bool, error) {
	return p.signal(nil)
}

// Signal reaches only the same verified process. A nil signal requests Kill.
func (p ProcessIdentity) Signal(signal os.Signal) (bool, error) {
	return p.signal(signal)
}

func (p ProcessIdentity) signal(signal os.Signal) (bool, error) {
	if p.IsZero() || p.PID == os.Getpid() {
		return false, nil
	}
	proc, err := os.FindProcess(p.PID)
	if err != nil {
		return false, nil
	}
	defer func() { _ = proc.Release() }()
	if !p.Runs() {
		return false, nil
	}
	var signalErr error
	if signal == nil {
		signalErr = proc.Kill()
	} else {
		signalErr = proc.Signal(signal)
	}
	if signalErr != nil {
		if errors.Is(signalErr, os.ErrProcessDone) || killFoundEndingProcess(signalErr) {
			return false, nil
		}
		return false, signalErr
	}
	return true, nil
}
