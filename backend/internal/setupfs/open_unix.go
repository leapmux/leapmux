//go:build unix

package setupfs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

func OpenEntry(parent *os.File, name string, directory bool) (*os.File, error) {
	if !validName(name) {
		return nil, errors.New("invalid file name below the reviewed directory")
	}
	file, err := openAt(int(parent.Fd()), name, filepath.Join(parent.Name(), name), directory)
	runtime.KeepAlive(parent)
	return file, err
}

func openFileNoFollow(path string) (*os.File, error) {
	return openAt(unix.AT_FDCWD, path, path, false)
}

func openAt(parentFD int, name, path string, directory bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOCTTY
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(parentFD, name, flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "inspect entry", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}
