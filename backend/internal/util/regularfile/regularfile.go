// Package regularfile reads and writes regular files at paths that the Worker
// does not control, such as a path that an agent states or a file of a
// repository.
//
// A FIFO makes a plain os.Open wait for a writer, which can be for ever, and a
// device such as /dev/zero makes os.ReadFile grow until the memory is gone. A
// clone can hold a symbolic link to such a device. This package never waits, it
// checks the open descriptor, and Read takes a size limit.
package regularfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// ErrNotRegular is the refusal of everything that is no regular file: a
// directory, a FIFO, a socket, a device, or another special file.
var ErrNotRegular = errors.New("path is not a regular file")

// ErrDirectory is the refusal of a directory. It wraps ErrNotRegular.
var ErrDirectory = fmt.Errorf("%w: it is a directory", ErrNotRegular)

// ErrTooLarge is the refusal of a file that is longer than the limit of its reader.
var ErrTooLarge = errors.New("file exceeds the size limit")

// ConfigLimit is the longest configuration file that LeapMux reads, in bytes. A
// configuration file is one that a person or the tool of a person writes, such
// as a settings.json.
const ConfigLimit = 4 << 20

// Open opens the regular file at path for reading. It follows a symbolic link.
// The FileInfo describes the open descriptor, so a file that something replaces
// between a check and the open is refused too.
func Open(path string) (*os.File, fs.FileInfo, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|noWait, 0)
	return checked(path, file, err, os.Stat)
}

// OpenIn is Open for a name below root.
func OpenIn(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|noWait, 0)
	return checked(name, file, err, root.Stat)
}

// Read returns the content of the regular file at path. A file of more than
// limit bytes gives ErrTooLarge, and never a shortened content.
func Read(path string, limit int64) ([]byte, error) {
	file, _, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := ReadAll(file, limit)
	if errors.Is(err, ErrTooLarge) {
		return nil, &fs.PathError{Op: "read", Path: path, Err: err}
	}
	return data, err
}

// ReadAll reads the rest of reader. More than limit bytes give ErrTooLarge.
func ReadAll(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w of %d bytes", ErrTooLarge, limit)
	}
	return data, nil
}

// Write replaces the content of the regular file at path. It creates an absent
// file with perm.
func Write(path string, data []byte, perm fs.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noWait, perm)
	file, _, err = checked(path, file, err, os.Stat)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

// checked returns the file of an open, or refuses what is no regular file.
func checked(path string, file *os.File, err error, stat func(string) (fs.FileInfo, error)) (*os.File, fs.FileInfo, error) {
	if err != nil {
		// Some systems refuse to open a socket, or a FIFO without a reader,
		// before the check of the descriptor.
		if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			if info, statErr := stat(path); statErr == nil && !info.Mode().IsRegular() {
				return nil, nil, refusal(path, info)
			}
		}
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = refusal(path, info)
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func refusal(path string, info fs.FileInfo) error {
	reason := ErrNotRegular
	if info.IsDir() {
		reason = ErrDirectory
	}
	return &fs.PathError{Op: "open", Path: path, Err: reason}
}
