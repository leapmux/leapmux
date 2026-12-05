//go:build darwin || linux

package developertools

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func readMetadata(file *os.File) (backupMetadata, error) {
	info, err := file.Stat()
	if err != nil {
		return backupMetadata{}, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	meta := backupMetadata{Mode: uint32(info.Mode().Perm()), UID: int(stat.Uid), GID: int(stat.Gid), ModifiedNanos: info.ModTime().UnixNano()}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return meta, errors.New("special file permissions require manual review")
	}
	fd := int(file.Fd())
	attrs, err := unix.Flistxattr(fd, nil)
	if err != nil && !errors.Is(err, unix.ENOTSUP) {
		return meta, err
	}
	if attrs > maxSetupText {
		return meta, errors.New("the extended attribute list exceeds the backup limit")
	}
	if attrs > 0 {
		buf := make([]byte, attrs)
		n, err := unix.Flistxattr(fd, buf)
		if err != nil {
			return meta, err
		}
		meta.Attributes = make(map[string][]byte)
		total := 0
		for _, name := range bytes.Split(buf[:n], []byte{0}) {
			if len(name) == 0 {
				continue
			}
			attr := string(name)
			if attr == "security.capability" {
				return meta, errors.New("a file with executable capabilities needs manual review")
			}
			n, err := unix.Fgetxattr(fd, attr, nil)
			if err != nil {
				return meta, err
			}
			total += n
			if total > maxSetupText {
				return meta, errors.New("the extended attributes exceed the backup limit")
			}
			value := make([]byte, n)
			if n > 0 {
				got, err := unix.Fgetxattr(fd, attr, value)
				if err != nil {
					return meta, err
				}
				if got != n {
					return meta, ErrReviewChanged
				}
			}
			meta.Attributes[attr] = value
		}
	}
	meta.Security, err = nativeACL(file)
	return meta, err
}

func copyAccessMetadata(source, target *os.File, meta backupMetadata) error {
	info, err := target.Stat()
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if int(stat.Uid) != meta.UID || int(stat.Gid) != meta.GID {
		if err := target.Chown(meta.UID, meta.GID); err != nil {
			return err
		}
	}
	if err := target.Chmod(os.FileMode(meta.Mode)); err != nil {
		return err
	}
	for key, value := range meta.Attributes {
		if err := unix.Fsetxattr(int(target.Fd()), key, value, 0); err != nil {
			return err
		}
	}
	return copyNativeACL(source, target)
}

func checkProfileOwnership(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("cannot read ownership and permissions: %w", err)
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != uint32(os.Geteuid()) {
		return errors.New("setup could not verify ownership by the current account")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return errors.New("the permissions allow another account or group to write")
	}
	acl, err := nativeACL(file)
	if err != nil {
		return fmt.Errorf("cannot read access rules: %w", err)
	}
	if !safeProfileACL(acl) {
		return errors.New("setup cannot verify the access rules")
	}
	return nil
}
