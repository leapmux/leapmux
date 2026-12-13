//go:build unix

package setupfs

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// DirWritable reports whether existing directory dir allows creating and
// removing entries.
func DirWritable(dir string) (bool, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return false, nil
		}
		return false, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o222 == 0 {
		return false, nil
	}
	return unix.Access(dir, unix.W_OK|unix.X_OK) == nil, nil
}

// NearestExistingDirWritable walks upward from dir until it finds an existing
// path and reports whether it is a writable directory.
func NearestExistingDirWritable(dir string) (string, bool, error) {
	cur := filepath.Clean(dir)
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return cur, false, nil
			}
			if info.Mode().Perm()&0o222 == 0 {
				return cur, false, nil
			}
			return cur, unix.Access(cur, unix.W_OK|unix.X_OK) == nil, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			if errors.Is(err, os.ErrPermission) {
				return cur, false, nil
			}
			return cur, false, err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur, false, nil
		}
		cur = parent
	}
}
