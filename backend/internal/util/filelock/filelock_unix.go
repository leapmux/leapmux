//go:build unix

// Package filelock provides the platform-native advisory lock every
// LeapMux directory ownership scheme builds on: one open file
// description, one exclusive lock, no inheritance across exec.
package filelock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Open opens the lock file at path for reading and writing, and creates
// it when it does not exist. exclusive fails with fs.ErrExist when it
// exists. Go opens every file close-on-exec, so no process that a
// holder starts inherits the descriptor, and with it the lock.
// O_NOFOLLOW refuses a link in place of the lock file.
//
// Open itself rejects a symlink or non-regular file at path before the
// caller can lock or modify the target: a lock is an ownership claim on
// one regular file, and a caller that had to re-check that after every
// open would eventually skip it.
func Open(path string, exclusive bool) (*os.File, error) {
	flags := os.O_RDWR | os.O_CREATE | unix.O_NOFOLLOW
	if exclusive {
		flags |= os.O_EXCL
	}
	return openRegular(path, flags)
}

// OpenExisting opens a regular lock file without creating a missing path.
func OpenExisting(path string) (*os.File, error) {
	return openRegular(path, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK)
}

func openRegular(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		// O_NOFOLLOW reports ELOOP for a link. Preserve the native cause.
		return nil, err
	}
	if err := requireRegular(f, path); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// requireRegular rejects everything but a regular file on the handle.
func requireRegular(f *os.File, path string) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("filelock: %s is not a regular file", path)
	}
	return nil
}

// TryLock takes an exclusive flock on file without waiting. It reports
// false when another open file holds an exclusive or shared lock.
func TryLock(file *os.File) (bool, error) {
	return tryFlock(file, unix.LOCK_EX|unix.LOCK_NB)
}

// TryLockShared takes a shared flock on file without waiting. Multiple
// handles can hold a shared lock at once, while an exclusive lock blocks it.
func TryLockShared(file *os.File) (bool, error) {
	return tryFlock(file, unix.LOCK_SH|unix.LOCK_NB)
}

func tryFlock(file *os.File, how int) (bool, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return false, err
	}
	var lockErr error
	if err := raw.Control(func(fd uintptr) {
		for {
			lockErr = unix.Flock(int(fd), how)
			if !errors.Is(lockErr, unix.EINTR) {
				return
			}
		}
	}); err != nil {
		return false, err
	}
	if errors.Is(lockErr, unix.EWOULDBLOCK) {
		return false, nil
	}
	return lockErr == nil, lockErr
}

// Unlock releases the flock on file. Close releases it too; the explicit
// release keeps a remover's order the same on each platform.
func Unlock(file *os.File) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var unlockErr error
	if err := raw.Control(func(fd uintptr) {
		unlockErr = unix.Flock(int(fd), unix.LOCK_UN)
	}); err != nil {
		return err
	}
	return unlockErr
}
