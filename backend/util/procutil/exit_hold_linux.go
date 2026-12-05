package procutil

import (
	"os"

	"golang.org/x/sys/unix"
)

func raiseHangUpOnCurrentThread() bool {
	return unix.Tgkill(os.Getpid(), unix.Gettid(), unix.SIGHUP) == nil
}
