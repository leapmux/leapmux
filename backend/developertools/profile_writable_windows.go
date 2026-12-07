//go:build windows

package developertools

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/setupfs"
	"golang.org/x/sys/windows"
)

// checkProfileWritable verifies without following reparse points that path is a
// writable regular file (FILE_WRITE_DATA granted and FILE_ATTRIBUTE_READONLY
// clear). For non-existent files it verifies the nearest existing ancestor
// directory exists and is writable.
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
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		if errors.Is(err, os.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return 0, false, nil
		}
		return 0, false, err
	}
	defer func() { _ = parent.Close() }()

	const options = windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_NON_DIRECTORY_FILE
	f, err := setupfs.NativeEntry(parent, filepath.Base(path), windows.FILE_WRITE_DATA|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, options, windows.FILE_OPEN)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, os.ErrPermission) {
			return 0, false, nil
		}
		return 0, false, nil
	}
	defer func() { _ = f.Close() }()

	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &fi); err != nil {
		return 0, false, err
	}
	if fi.FileAttributes&(windows.FILE_ATTRIBUTE_READONLY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return 0, false, nil
	}
	return 0o644, true, nil
}

func nearestExistingDirWritable(dir string) (bool, error) {
	cur := filepath.Clean(dir)
	for {
		info, err := os.Stat(cur)
		if err == nil {
			return info.IsDir(), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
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
