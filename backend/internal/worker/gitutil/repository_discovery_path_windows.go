package gitutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func openDirectoryFile(dir string) (*os.File, error) {
	resolved, err := filepath.EvalSymlinks(extendedWindowsPath(filepath.FromSlash(dir)))
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(ExtendedDirectoryPath(resolved))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open directory", Path: dir, Err: err}
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	if err != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
		_ = windows.CloseHandle(h)
		if err == nil {
			err = windows.ERROR_DIRECTORY
		}
		return nil, &os.PathError{Op: "open directory", Path: dir, Err: err}
	}
	return os.NewFile(uintptr(h), resolved), nil
}

// ExtendedDirectoryPath lets native calls open absolute paths longer than MAX_PATH.
func ExtendedDirectoryPath(path string) string {
	return extendedWindowsPath(filepath.Clean(path))
}

func extendedWindowsPath(path string) string {
	if strings.HasPrefix(path, "\\\\?\\") {
		return path
	}
	if strings.HasPrefix(path, "\\\\") {
		return "\\\\?\\UNC\\" + path[2:]
	}
	return "\\\\?\\" + path
}

// DirectoryGuard compares the paths that GetFinalPathNameByHandle reports
// for the original and freshly opened handles with the saved native path.
// On the Windows test volume, TestDirectoryGuardRejectsRecreatedDirectory
// confirms that the old guard fails and a new one at the same path succeeds.
func directoryFilePath(fd uintptr) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(fd), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
				errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED) {
				return "", errors.Join(errNativePathUnavailable, err)
			}
			return "", err
		}
		if int(n) >= len(buf) {
			buf = make([]uint16, int(n)+1)
			continue
		}
		path := windows.UTF16ToString(buf[:n])
		if unc, ok := strings.CutPrefix(path, "\\\\?\\UNC\\"); ok {
			return "\\\\" + unc, nil
		}
		path = strings.TrimPrefix(path, "\\\\?\\")
		if len(path) >= 2 && path[1] == ':' {
			path = strings.ToUpper(path[:1]) + path[1:]
		}
		return path, nil
	}
}
