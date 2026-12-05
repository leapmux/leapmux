package developertools

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func checkDirectoryWrite(dir *os.File) (bool, bool, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &stat); err != nil {
		return false, false, err
	}
	if stat.Flags&unix.MNT_RDONLY != 0 {
		return false, true, nil
	}
	err := unix.Faccessat(int(dir.Fd()), ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS)
	if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
		return false, false, nil
	}
	return err == nil, false, err
}
