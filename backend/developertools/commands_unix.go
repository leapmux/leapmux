//go:build darwin || linux

package developertools

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"golang.org/x/sys/unix"
)

func createRegularEntry(dir *os.File, leaf string, mode os.FileMode) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), leaf, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, uint32(mode.Perm()))
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), leaf)), nil
}

func publishNewDirectory(dir *os.File, leaf string, _ bool) (id string, err error) {
	// mkdirat returns no handle. Create the child inside a private staging
	// directory so its identity is known before publishing the live entry.
	stageName := ".directory-" + uuid.NewString()
	if err := unix.Mkdirat(int(dir.Fd()), stageName, 0o700); err != nil {
		return "", err
	}
	stage, err := setupfs.OpenEntry(dir, stageName, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = stage.Close() }()
	if err := useronly.VerifyOpen(stage); err != nil {
		return "", err
	}
	stageIdentity, err := inspectIdentity(stage)
	if err != nil {
		return "", err
	}
	const entry = "entry"
	if err := unix.Mkdirat(int(stage.Fd()), entry, 0o700); err != nil {
		return "", err
	}
	defer func() {
		removeChild := unix.Unlinkat(int(stage.Fd()), entry, unix.AT_REMOVEDIR)
		if removeChild != nil && !errors.Is(removeChild, os.ErrNotExist) {
			err = errors.Join(err, removeChild)
			return
		}
		live, lookup := childDirectoryIdentity(dir, stageName)
		if lookup != nil || live != stageIdentity.object {
			err = errors.Join(err, ErrReviewChanged, lookup)
			return
		}
		err = errors.Join(err, unix.Unlinkat(int(dir.Fd()), stageName, unix.AT_REMOVEDIR), syncDirectoryHandle(dir))
	}()
	id, err = childDirectoryIdentity(stage, entry)
	if err != nil {
		return "", err
	}
	if err := syncDirectoryHandle(stage); err != nil {
		return "", err
	}
	if err := publishExclusive(stage, entry, dir, leaf); err != nil {
		return "", err
	}
	return id, syncDirectoryHandle(stage)
}

func stageCommandLink(dir *os.File, leaf, source string) error {
	return unix.Symlinkat(source, int(dir.Fd()), leaf)
}

func captureEntry(src *os.File, leaf string, recovery *os.File, slot, _ string) error {
	return unix.Renameat(int(src.Fd()), leaf, int(recovery.Fd()), slot)
}

func canPublishEntry(parent *inspectedParent) (bool, error) {
	writable, _, err := checkDirectoryWrite(parent.dir)
	if err != nil || !writable || len(parent.remaining) > 1 || os.Geteuid() == 0 {
		return writable, err
	}
	var dir unix.Stat_t
	if err := unix.Fstat(int(parent.dir.Fd()), &dir); err != nil {
		return false, err
	}
	if dir.Mode&unix.S_ISVTX == 0 || dir.Uid == uint32(os.Geteuid()) {
		return true, nil
	}
	var leaf unix.Stat_t
	err = unix.Fstatat(int(parent.dir.Fd()), parent.remaining[0], &leaf, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return err == nil && leaf.Uid == uint32(os.Geteuid()), err
}

func syncDirectoryHandle(dir *os.File) error { return dir.Sync() }

func removePrivateEntry(dir *os.File, name string) error {
	return unix.Unlinkat(int(dir.Fd()), name, 0)
}

func recoverySlotIdentity(dir *os.File, leaf string) (fileIdentity, error) {
	id, _, err := linkIdentityAt(dir, leaf)
	return id, err
}

func isSetupSharingViolation(error) bool { return false }

func publishDirectoryExclusive(dir *os.File, from, to, _ string, _ func(*os.File) error) error {
	return publishExclusive(dir, from, dir, to)
}
