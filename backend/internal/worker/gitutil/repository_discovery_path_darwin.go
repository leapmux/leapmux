package gitutil

import (
	"errors"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openDirectoryFile(dir string) (*os.File, error) {
	fd, err := unix.Open(dir, unix.O_SEARCH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open directory", Path: dir, Err: err}
	}
	return os.NewFile(uintptr(fd), dir), nil
}

// The descriptor returns the on-disk spelling of the directory, as getcwd
// does when Git enters it. EvalSymlinks alone preserves a case or Unicode alias.
func directoryFilePath(fd uintptr) (string, error) {
	var path [unix.PathMax]byte
	// F_GETPATH takes a buffer address through fcntl's integer argument.
	// Pin the buffer until libSystem finishes writing the path.
	var pin runtime.Pinner
	pin.Pin(&path[0])
	defer pin.Unpin()
	if _, err := unix.FcntlInt(fd, unix.F_GETPATH, int(uintptr(unsafe.Pointer(&path[0])))); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) {
			return "", errors.Join(errNativePathUnavailable, err)
		}
		return "", err
	}
	// F_GETPATH can still return the old path after removal. A new
	// directory there must not validate the unlinked descriptor.
	var stat unix.Stat_t
	if err := unix.Fstat(int(fd), &stat); err != nil {
		return "", err
	}
	if stat.Nlink == 0 {
		return "", errors.New("the open file was unlinked")
	}
	return unix.ByteSliceToString(path[:]), nil
}
