//go:build unix

package setupfs

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func OpenEntry(parent *os.File, name string, directory bool) (*os.File, error) {
	if !validName(name) {
		return nil, errors.New("invalid file name below the reviewed directory")
	}
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOCTTY
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(int(parent.Fd()), name, flags, 0)
	path := filepath.Join(parent.Name(), name)
	if err != nil {
		return nil, &os.PathError{Op: "inspect entry", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}
