package gitutil

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func openDirectoryFile(dir string) (*os.File, error) {
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open directory", Path: dir, Err: err}
	}
	return os.NewFile(uintptr(fd), dir), nil
}

func directoryFilePath(fd uintptr) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
}
