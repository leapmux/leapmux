//go:build darwin || linux

package developertools

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func observeCommand(ctx context.Context, path string) (observedFile, error) {
	dir, err := inspectParent(path)
	if err != nil {
		return observedFile{}, err
	}
	defer dir.close()
	if len(dir.remaining) == 1 {
		entry, ok, err := readLinkAt(dir.dir, dir.remaining[0])
		if ok && err == nil {
			entry.ancestor = dir.ancestry
			return entry, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return observedFile{}, err
		}
	}
	return observeRegular(ctx, path, false)
}

func readLinkAt(dir *os.File, name string) (observedFile, bool, error) {
	id, link, err := linkIdentityAt(dir, name)
	if err != nil || !link {
		return observedFile{}, false, err
	}
	buf := make([]byte, unix.PathMax+1)
	n, err := unix.Readlinkat(int(dir.Fd()), name, buf)
	if err != nil {
		return observedFile{}, false, err
	}
	next, ok, err := linkIdentityAt(dir, name)
	if err != nil {
		return observedFile{}, false, err
	}
	if n == len(buf) || !ok || next != id {
		return observedFile{}, false, ErrReviewChanged
	}
	target := string(buf[:n])
	return observedFile{identity: id, link: target, digest: blockDigest(target), mode: os.ModeSymlink}, true, nil
}

func canWriteProfileEntry(parent *os.File, leaf string) bool {
	return unix.Faccessat(int(parent.Fd()), leaf, unix.W_OK, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW) == nil
}
