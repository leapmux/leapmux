//go:build linux || darwin

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/util/id"
	"golang.org/x/sys/unix"
)

const markerDirectoryFlags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_DIRECTORY

func openMarkerRoot(path string) (*os.File, error) {
	fd, err := unix.Open(path, markerDirectoryFlags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func (d *markerDirectory) openEntry(name string, directory bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_NOCTTY
	if directory {
		flags = markerDirectoryFlags
	}
	fd, err := unix.Openat(int(d.file.Fd()), name, flags, 0)
	if err != nil {
		if !directory && (errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENXIO)) {
			return nil, errInvalidMarker
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(d.path, name)), nil
}

func (d *markerDirectory) createChild(name string) (*markerDirectory, error) {
	if err := unix.Mkdirat(int(d.file.Fd()), name, 0700); err != nil {
		return nil, err
	}
	return d.openChild(name)
}

func readDirectoryNames(file *os.File) ([]string, error) {
	fd, err := unix.Openat(int(file.Fd()), ".", markerDirectoryFlags, 0)
	if err != nil {
		return nil, err
	}
	reader := os.NewFile(uintptr(fd), file.Name())
	defer func() { _ = reader.Close() }()
	return reader.Readdirnames(-1)
}

func syncMarkerDirectory(file *os.File) error { return file.Sync() }

func (d *markerDirectory) publish(name, token string) (result error) {
	// Scratch has one writer and never adopts an existing folder marker.
	// Git registrations can race, so expose only a completely synced file.
	private := name != scratchBaseMarker && name != scratchFolderMarker
	entry := name
	if private {
		entry = ".pending-" + id.Generate()
	}
	parent := int(d.file.Fd())
	fd, err := unix.Openat(parent, entry, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	if private {
		// A pathname can be reused even while the original file is open.
		defer func() {
			if cleanup := d.unlinkMarker(entry, token); cleanup != nil {
				result = fmt.Errorf("clean up the private marker after publication (%v): %w", result, cleanup)
			}
		}()
	}
	f := os.NewFile(uintptr(fd), entry)
	_, err = f.WriteString(token)
	if err == nil {
		err = d.before("sync file", name)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if !private {
		return nil
	}
	if err := d.before("publish", name); err != nil {
		return err
	}
	if err := d.verify(); err != nil {
		return err
	}
	actual, err := readDirectoryMarker(d, entry)
	if err != nil || actual != token {
		return errors.Join(errInvalidMarker, err)
	}
	return unix.Linkat(parent, entry, parent, name, 0)
}

func (d *markerDirectory) unlinkMarker(name, token string) error {
	actual, err := readDirectoryMarker(d, name)
	if err != nil {
		return err
	}
	if actual != token {
		return errInvalidMarker
	}
	return unix.Unlinkat(int(d.file.Fd()), name, 0)
}

func (d *markerDirectory) unlinkDirectory(name string) error {
	return unix.Unlinkat(int(d.file.Fd()), name, unix.AT_REMOVEDIR)
}
