package gitutil

import (
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

func nativeRepositoryDirectory(dir string) string {
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = unix.Close(fd) }()
	path, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	return path
}
