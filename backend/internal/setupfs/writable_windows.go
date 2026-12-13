//go:build windows

package setupfs

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// DirWritable reports whether existing directory dir is a real (non-reparse)
// directory that allows creating and listing entries.
func DirWritable(dir string) (bool, error) {
	utf16Path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false, err
	}
	// On Windows directories, FILE_WRITE_DATA is FILE_ADD_FILE (0x0002) and
	// FILE_READ_DATA is FILE_LIST_DIRECTORY (0x0001).
	const access = windows.FILE_WRITE_DATA | windows.FILE_READ_DATA | windows.FILE_READ_ATTRIBUTES
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	handle, err := windows.CreateFile(utf16Path, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
			errors.Is(err, windows.ERROR_WRITE_PROTECT) ||
			errors.Is(err, os.ErrPermission) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &fi); err != nil {
		return false, err
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, nil
	}
	return true, nil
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
			writable, wErr := DirWritable(cur)
			return cur, writable, wErr
		}
		if !errors.Is(err, os.ErrNotExist) {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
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
