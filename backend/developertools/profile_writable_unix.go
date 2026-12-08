//go:build unix

package developertools

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// checkProfileWritable verifies without following symlinks that path is safe to
// write and returns the file mode to preserve. On existing files it refuses
// non-regular files, symlinks, and read-only mode bits (Perm()&0o222 == 0, even
// under UID 0), and probes write access with O_WRONLY|O_NOFOLLOW|O_NONBLOCK|
// O_CLOEXEC|O_NOCTTY so FIFOs never block.
func checkProfileWritable(path string) (os.FileMode, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		writable, aErr := nearestExistingDirWritable(filepath.Dir(path))
		return 0o644, writable, aErr
	}
	if err != nil {
		return 0, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return 0, false, nil
	}
	if info.Mode().Perm()&0o222 == 0 {
		return 0, false, nil
	}
	dir := filepath.Dir(path)
	dirInfo, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if !dirInfo.IsDir() || dirInfo.Mode().Perm()&0o222 == 0 || unix.Access(dir, unix.W_OK|unix.X_OK) != nil {
		return 0, false, nil
	}
	parent, err := os.Open(dir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return 0, false, nil
		}
		return 0, false, err
	}
	defer func() { _ = parent.Close() }()
	fd, err := unix.Openat(int(parent.Fd()), filepath.Base(path), unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		switch {
		case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM), errors.Is(err, unix.EROFS), errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENXIO), errors.Is(err, unix.EISDIR):
			return 0, false, nil
		default:
			return 0, false, err
		}
	}
	defer func() { _ = unix.Close(fd) }()
	if dirInfo.Mode()&os.ModeSticky != 0 && os.Geteuid() != 0 {
		var dirSt, fileSt unix.Stat_t
		if err := unix.Fstat(int(parent.Fd()), &dirSt); err != nil {
			return 0, false, err
		}
		if err := unix.Fstat(fd, &fileSt); err != nil {
			return 0, false, err
		}
		euid := uint32(os.Geteuid())
		if fileSt.Uid != euid && dirSt.Uid != euid {
			return 0, false, nil
		}
	}
	return info.Mode().Perm(), true, nil
}

func nearestExistingDirWritable(dir string) (bool, error) {
	cur := filepath.Clean(dir)
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return false, nil
			}
			if info.Mode().Perm()&0o222 == 0 {
				return false, nil
			}
			return unix.Access(cur, unix.W_OK|unix.X_OK) == nil, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			if errors.Is(err, os.ErrPermission) {
				return false, nil
			}
			return false, err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false, nil
		}
		cur = parent
	}
}
