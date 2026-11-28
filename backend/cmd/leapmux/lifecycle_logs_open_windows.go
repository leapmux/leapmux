package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func openLifecycleLog(path string) (*os.File, error) {
	name, err := lifecycleLogWindowsPath(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	// A follower keeps the previous handle while the log rotates.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func lifecycleLogWindowsPath(path string) (*uint16, error) {
	// Use the extended form for long paths, as os.Open does. CreateFile
	// accepts drive and UNC paths with different extended prefixes.
	if len(path) >= 248 && !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if unc, ok := strings.CutPrefix(absolute, `\\`); ok {
			path = `\\?\UNC\` + unc
		} else {
			path = `\\?\` + absolute
		}
	}
	return windows.UTF16PtrFromString(path)
}
