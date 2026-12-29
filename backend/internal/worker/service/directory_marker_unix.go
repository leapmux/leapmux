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
	fd, err := unix.Openat(int(d.handle.File().Fd()), name, flags, 0)
	if err != nil {
		if !directory && (errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENXIO)) {
			return nil, errInvalidMarker
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(d.path, name)), nil
}

func (d *markerDirectory) createChild(name string) (*markerDirectory, error) {
	// Keep the private directory open across publication so a later
	// replacement of the destination cannot become the directory we created.
	stage := ".pending-" + id.Generate()
	parent := int(d.handle.File().Fd())
	if err := unix.Mkdirat(parent, stage, 0700); err != nil {
		return nil, err
	}
	child, err := d.openChild(stage)
	if err != nil {
		return nil, err
	}
	if err := renameMarkerEntryNoReplace(parent, stage, name); err != nil {
		defer child.close()
		if verifyErr := child.verify(); verifyErr != nil {
			return nil, fmt.Errorf("cannot verify the private marker directory after a failed move (%w): %w", err, verifyErr)
		}
		if cleanupErr := d.unlinkDirectory(stage); cleanupErr != nil {
			return nil, fmt.Errorf("cannot remove the private marker directory after a failed move (%w): %w", err, cleanupErr)
		}
		return nil, err
	}
	child.path = filepath.Join(d.path, name)
	if err := d.before("handoff child", name); err != nil {
		child.close()
		return nil, err
	}
	if err := child.verify(); err != nil {
		child.close()
		return nil, err
	}
	return child, nil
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

func (d *markerDirectory) syncMarkerFile(file *os.File, name string) error {
	if err := d.before("sync file", name); err != nil {
		return err
	}
	return file.Sync()
}

func (d *markerDirectory) publish(name, token string, mode markerPublication) (result error) {
	// Scratch has one writer and never adopts an existing folder marker.
	// Git registrations can race, so expose only a completely synced file.
	private := mode == stagedMarker
	entry := name
	if private {
		entry = ".pending-" + id.Generate()
	}
	parent := int(d.handle.File().Fd())
	fd, err := unix.Openat(parent, entry, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(d.path, entry))
	defer func() { result = errors.Join(result, f.Close()) }()
	if private {
		// Check the staging entry against the original open file before
		// removing it. A substitute can contain the same token.
		defer func() {
			if result == nil {
				// The rename already removed the staging name. Another writer
				// can now use it.
				return
			}
			cleanup := d.before("remove marker", entry)
			if cleanup == nil {
				cleanup = d.verifyPrivateMarkerEntry(f, entry)
			}
			if cleanup == nil {
				cleanup = unix.Unlinkat(parent, entry, 0)
			}
			if cleanup != nil {
				result = errors.Join(result, fmt.Errorf("clean up the private marker: %w", cleanup))
			}
		}()
	}
	if err = d.before("write marker", entry); err == nil {
		_, err = f.WriteString(token)
	}
	if err == nil {
		err = d.syncMarkerFile(f, name)
	}
	if err != nil || !private {
		return err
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
	if err := d.verifyPrivateMarkerEntry(f, entry); err != nil {
		return err
	}
	return renameMarkerEntryNoReplace(parent, entry, name)
}

func (d *markerDirectory) verifyPrivateMarkerEntry(file *os.File, name string) error {
	entry, err := d.openEntry(name, false)
	if err != nil {
		return err
	}
	defer func() { _ = entry.Close() }()
	original, err := file.Stat()
	if err != nil {
		return err
	}
	current, err := entry.Stat()
	if err != nil {
		return err
	}
	// Check ownership of the private regular file before renaming or
	// unlinking it. A replacement can have identical contents.
	if !os.SameFile(original, current) {
		return errInvalidMarker
	}
	return d.verify()
}

func (d *markerDirectory) unlinkMarker(name, token string) error {
	actual, err := readDirectoryMarker(d, name)
	if err != nil {
		return err
	}
	if actual != token {
		return errInvalidMarker
	}
	return unix.Unlinkat(int(d.handle.File().Fd()), name, 0)
}

func (d *markerDirectory) unlinkDirectory(name string) error {
	return unix.Unlinkat(int(d.handle.File().Fd()), name, unix.AT_REMOVEDIR)
}
