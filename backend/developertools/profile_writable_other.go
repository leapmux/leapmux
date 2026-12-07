//go:build !unix && !windows

package developertools

import (
	"errors"
	"os"
)

func checkProfileWritable(path string) (os.FileMode, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0o644, true, nil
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
	return info.Mode().Perm(), true, nil
}
