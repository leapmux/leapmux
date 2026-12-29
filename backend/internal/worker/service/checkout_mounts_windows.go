package service

import (
	"io/fs"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"golang.org/x/sys/windows"
)

func checkReparseDirectory(attrs uint32, tag uint32) error {
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && tag != windows.IO_REPARSE_TAG_SYMLINK {
		return errCheckoutBoundary
	}
	return nil
}

func readCheckoutMounts(string) (checkoutMounts, error) {
	return checkoutMounts{checkDirectory: func(path string, _ fs.DirEntry) error {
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
