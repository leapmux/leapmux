//go:build darwin

package wakelock

import (
	"os"
	"strconv"
)

// newPlatformWakeLock prevents the idle sleep through caffeinate. -i leaves the
// display alone. -w ends caffeinate when this process ends, also after a
// SIGKILL. caffeinate has no option for a reason.
func newPlatformWakeLock(string) WakeLock {
	return &helperLock{name: "caffeinate", args: []string{"-i", "-w", strconv.Itoa(os.Getpid())}}
}
