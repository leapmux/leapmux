package procutil

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var peekPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// PipeReadState has no concurrent reads on this handle. PeekNamedPipe can
// block on a synchronous pipe with another read in progress.
func PipeReadState(reader *os.File) (int, bool, error) {
	conn, err := reader.SyscallConn()
	if err != nil {
		return 0, false, err
	}
	var count uint32
	var peekErr error
	if err := conn.Control(func(handle uintptr) {
		ok, _, err := peekPipe.Call(handle, 0, 0, 0, uintptr(unsafe.Pointer(&count)), 0)
		if ok == 0 {
			peekErr = err
		}
	}); err != nil {
		return 0, false, err
	}
	if errors.Is(peekErr, windows.ERROR_BROKEN_PIPE) || errors.Is(peekErr, windows.ERROR_PIPE_NOT_CONNECTED) {
		return 0, true, nil
	}
	return int(count), false, peekErr
}
