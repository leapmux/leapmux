//go:build darwin || linux

package developertools

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func createRegularEntry(dir *os.File, leaf string, mode os.FileMode) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), leaf, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, uint32(mode.Perm()))
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), leaf)), nil
}

func createDirectoryEntry(dir *os.File, leaf string) error {
	return unix.Mkdirat(int(dir.Fd()), leaf, 0o700)
}

func stageCommandLink(dir *os.File, leaf, source string) error {
	return unix.Symlinkat(source, int(dir.Fd()), leaf)
}

func captureEntry(src *os.File, leaf string, recovery *os.File, slot, _ string) error {
	return unix.Renameat(int(src.Fd()), leaf, int(recovery.Fd()), slot)
}

func createPrivateDirectory(dir *os.File, leaf string) error { return createDirectoryEntry(dir, leaf) }
func syncDirectoryHandle(dir *os.File) error                 { return dir.Sync() }

func removePrivateEntry(dir *os.File, name string) error {
	return unix.Unlinkat(int(dir.Fd()), name, 0)
}
