package service

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// errNotRegularFile is the refusal of openRegularFile for a FIFO, a socket, a
// device, or another special file.
var errNotRegularFile = errors.New("path is not a regular file")

// openRegularFile opens path for reading, and refuses everything that is not a
// regular file. A read of a FIFO or a terminal can wait for ever, and a read of a
// device such as /dev/zero never ends.
//
// It never waits, and it checks the descriptor, so a file that something replaces
// between a check and the open is refused too. A directory passes as the FileInfo
// with a nil file and a nil error, because the callers answer it differently.
func openRegularFile(path string) (*os.File, fs.FileInfo, error) {
	file, err := os.OpenFile(path, regularFileReadFlags, 0)
	if err != nil {
		// Some platforms refuse to open a socket, before the check of the descriptor.
		if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			if info, statErr := os.Stat(path); statErr == nil && !info.Mode().IsRegular() && !info.IsDir() {
				return nil, nil, errNotRegularFile
			}
		}
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() && !info.IsDir() {
		err = errNotRegularFile
	}
	if err != nil || info.IsDir() {
		_ = file.Close()
		return nil, info, err
	}
	return file, info, nil
}
