package procutil

import (
	"os"

	"golang.org/x/sys/windows"
)

func duplicateFileDescriptor(file *os.File) (uintptr, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return 0, err
	}
	var duplicate windows.Handle
	var duplicateErr error
	if err := conn.Control(func(handle uintptr) {
		process := windows.CurrentProcess()
		duplicateErr = windows.DuplicateHandle(process, windows.Handle(handle), process, &duplicate, 0, false, windows.DUPLICATE_SAME_ACCESS)
	}); err != nil {
		return 0, err
	}
	return uintptr(duplicate), duplicateErr
}
