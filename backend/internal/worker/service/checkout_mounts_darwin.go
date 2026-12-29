package service

import (
	"io/fs"

	"golang.org/x/sys/unix"
)

func mountPointForPath(path string) (string, error) {
	var info unix.Statfs_t
	if err := unix.Statfs(path, &info); err != nil {
		return "", err
	}
	return unix.ByteSliceToString(info.Mntonname[:]), nil
}

func checkMountPoint(expected, current string) error {
	if expected == "" || current != expected {
		return errCheckoutBoundary
	}
	return nil
}

func readCheckoutMounts(top string) (checkoutMounts, error) {
	root, err := mountPointForPath(top)
	if err != nil {
		return checkoutMounts{}, err
	}
	return checkoutMounts{checkDirectory: func(path string, entry fs.DirEntry) error {
		if path == root {
			return errCheckoutBoundary
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		point, err := mountPointForPath(path)
		if err != nil {
			return err
		}
		return checkMountPoint(root, point)
	}}, nil
}
