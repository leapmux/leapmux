package developertools

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func inspectIdentity(f *os.File) (fileIdentity, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return fileIdentity{}, err
	}
	if stat.Gen == 0 && stat.Btim.Sec == 0 && stat.Btim.Nsec == 0 {
		return fileIdentity{}, errors.New("the volume does not provide a durable object identity")
	}
	return fileIdentity{object: fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev, stat.Ino, stat.Gen, stat.Btim.Sec, stat.Btim.Nsec), links: uint64(stat.Nlink)}, nil
}

func linkIdentityAt(dir *os.File, name string) (fileIdentity, bool, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileIdentity{}, false, err
	}
	return fileIdentity{object: fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev, stat.Ino, stat.Gen, stat.Btim.Sec, stat.Btim.Nsec), links: uint64(stat.Nlink)}, stat.Mode&unix.S_IFMT == unix.S_IFLNK, nil
}
func localSkillVolume(dir *os.File) bool {
	var stat unix.Statfs_t
	return unix.Fstatfs(int(dir.Fd()), &stat) == nil && stat.Flags&unix.MNT_LOCAL != 0
}
func filesystemVolume(id string) string { v, _, _ := strings.Cut(id, "/"); return v }
