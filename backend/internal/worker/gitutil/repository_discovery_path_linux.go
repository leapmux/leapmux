package gitutil

import (
	"errors"
	"os"
	"strconv"
	"strings"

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
	path, err := os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
	// Control holds the descriptor open. A missing entry means this
	// process cannot use the procfs route to query its descriptors.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ENOSYS) {
		return "", errors.Join(errNativePathUnavailable, err)
	}
	if err != nil {
		return "", err
	}
	// Procfs appends " (deleted)" after unlinking. A live directory can
	// literally end in that suffix, and a replacement can reuse that path.
	// Check the held descriptor for zero links only to resolve this ambiguity.
	if strings.HasSuffix(path, " (deleted)") {
		var stat unix.Stat_t
		if err := unix.Fstat(int(fd), &stat); err != nil {
			return "", err
		}
		if stat.Nlink == 0 {
			return "", errors.New("the open file was unlinked")
		}
	}
	return path, nil
}
