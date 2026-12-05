package gitutil

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The descriptor returns the on-disk spelling of the directory, as getcwd
// does when Git enters it. EvalSymlinks alone preserves a case or Unicode alias.
func nativeRepositoryDirectory(dir string) string {
	fd, err := unix.Open(dir, unix.O_SEARCH|unix.O_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = unix.Close(fd) }()
	var path [unix.PathMax]byte
	// F_GETPATH takes a buffer address through fcntl's integer argument.
	// Pin the buffer until libSystem finishes writing the path.
	var pin runtime.Pinner
	pin.Pin(&path[0])
	defer pin.Unpin()
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETPATH, int(uintptr(unsafe.Pointer(&path[0])))); err != nil {
		return ""
	}
	return unix.ByteSliceToString(path[:])
}
