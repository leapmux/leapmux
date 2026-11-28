//go:build darwin || linux

package procutil

import (
	"os"

	"golang.org/x/sys/unix"
)

func duplicateFileDescriptor(file *os.File) (uintptr, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return 0, err
	}
	var duplicate int
	var duplicateErr error
	if err := conn.Control(func(descriptor uintptr) {
		duplicate, duplicateErr = unix.FcntlInt(descriptor, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil {
		return 0, err
	}
	return uintptr(duplicate), duplicateErr
}
