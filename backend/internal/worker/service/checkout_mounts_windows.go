package service

import (
	"io/fs"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"golang.org/x/sys/windows"
)

func checkReparseDirectory(attrs uint32, tag uint32) error {
	const reparseDirectory = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DIRECTORY
	if attrs&reparseDirectory == reparseDirectory && tag != windows.IO_REPARSE_TAG_SYMLINK {
		return errCheckoutBoundary
	}
	return nil
}

func readCheckoutMounts(string) (checkoutMounts, error) {
	return checkoutMounts{checkDirectory: func(path string, entry fs.DirEntry) error {
		// Go reports a directory reparse point as a directory, symlink or irregular entry.
		if entry.Type().IsRegular() {
			return nil
		}
		name, err := windows.UTF16PtrFromString(gitutil.ExtendedDirectoryPath(path))
		if err != nil {
			return err
		}
		var info windows.Win32finddata
		h, err := windows.FindFirstFile(name, &info)
		if err != nil {
			return err
		}
		defer func() { _ = windows.FindClose(h) }()
		return checkReparseDirectory(info.FileAttributes, info.Reserved0)
	}}, nil
}
