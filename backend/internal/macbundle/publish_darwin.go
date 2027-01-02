// Package macbundle publishes complete, signed application bundles.
package macbundle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Publish replaces an app atomically. The caller holds the directory lease.
func Publish(source, dest string) error {
	info, err := os.Lstat(dest)
	present := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if present {
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", dest)
		}
		same, err := sameBundle(source, dest)
		if err != nil || same {
			return err
		}
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".leapmux-app-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	staged := filepath.Join(tmp, filepath.Base(dest))
	if err := copyBundle(source, staged, unix.Clonefile); err != nil {
		return err
	}
	if present {
		return unix.RenamexNp(staged, dest, unix.RENAME_SWAP)
	}
	return os.Rename(staged, dest)
}

// Compare all files. A new signature, icon or entitlement can accompany an
// unchanged version string. The companion bundle contains no symbolic links.
func sameBundle(source, dest string) (bool, error) {
	left, err := os.ReadDir(source)
	if err != nil {
		return false, err
	}
	right, err := os.ReadDir(dest)
	if err != nil {
		return false, err
	}
	if len(left) != len(right) {
		return false, nil
	}
	for i, entry := range left {
		other := right[i]
		if entry.Name() != other.Name() || entry.Type() != other.Type() {
			return false, nil
		}
		a, b := filepath.Join(source, entry.Name()), filepath.Join(dest, entry.Name())
		var same bool
		switch {
		case entry.IsDir():
			same, err = sameBundle(a, b)
		case entry.Type().IsRegular():
			same, err = sameBundleFile(a, b)
		default:
			return false, fmt.Errorf("unexpected file type in %s", a)
		}
		if err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

func sameBundleFile(a, b string) (bool, error) {
	left, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer func() { _ = left.Close() }()
	right, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer func() { _ = right.Close() }()
	src, err := left.Stat()
	if err != nil {
		return false, err
	}
	dst, err := right.Stat()
	if err != nil {
		return false, err
	}
	if src.Size() != dst.Size() || src.Mode()&0111 != dst.Mode()&0111 {
		return false, nil
	}
	var x, y [65536]byte
	for remaining := src.Size(); remaining > 0; {
		n := min(remaining, int64(len(x)))
		if _, err = io.ReadFull(left, x[:n]); err != nil {
			return false, err
		}
		if _, err = io.ReadFull(right, y[:n]); err != nil {
			return false, err
		}
		if !bytes.Equal(x[:n], y[:n]) {
			return false, nil
		}
		remaining -= n
	}
	return true, nil
}

// Clone each file on APFS. Copy the bytes on other volumes. Only the signed
// files belong to the app. In particular, do not propagate download quarantine.
func copyBundle(source, dest string, clone func(string, string, int) error) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, relative)
		if entry.IsDir() {
			return os.Mkdir(target, 0755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected file type in %s", path)
		}
		if err := clone(path, target, unix.CLONE_NOFOLLOW); err == nil {
			if err := unix.Removexattr(target, "com.apple.quarantine"); err != nil && !errors.Is(err, unix.ENOATTR) {
				return err
			}
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(out, file)
		return errors.Join(err, out.Close())
	})
}
