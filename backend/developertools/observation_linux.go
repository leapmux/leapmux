package developertools

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func inspectIdentity(f *os.File) (fileIdentity, error) {
	var stat unix.Statx_t
	const wanted = unix.STATX_BTIME | unix.STATX_INO | unix.STATX_NLINK
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, wanted, &stat); err != nil {
		return fileIdentity{}, err
	}
	if stat.Mask&wanted != wanted {
		return fileIdentity{}, errors.New("the volume does not provide a durable object identity")
	}
	return fileIdentity{object: fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev_major, stat.Dev_minor, stat.Ino, stat.Btime.Sec, stat.Btime.Nsec), links: uint64(stat.Nlink)}, nil
}

func linkIdentityAt(dir *os.File, name string) (fileIdentity, bool, error) {
	var stat unix.Statx_t
	const wanted = unix.STATX_BTIME | unix.STATX_INO | unix.STATX_NLINK | unix.STATX_TYPE
	if err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW, wanted, &stat); err != nil {
		return fileIdentity{}, false, err
	}
	if stat.Mask&wanted != wanted {
		return fileIdentity{}, false, errors.New("the volume does not provide a durable object identity")
	}
	return fileIdentity{object: fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev_major, stat.Dev_minor, stat.Ino, stat.Btime.Sec, stat.Btime.Nsec), links: uint64(stat.Nlink)}, stat.Mode&unix.S_IFMT == unix.S_IFLNK, nil
}
func localSkillVolume(dir *os.File) bool {
	var stat unix.Statfs_t
	if unix.Fstatfs(int(dir.Fd()), &stat) != nil {
		return false
	}
	switch stat.Type {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.TMPFS_MAGIC, unix.OVERLAYFS_SUPER_MAGIC, unix.F2FS_SUPER_MAGIC:
		return true
	}
	return false
}
func filesystemVolume(id string) string {
	p := strings.SplitN(id, "/", 3)
	if len(p) < 2 {
		return ""
	}
	return p[0] + "/" + p[1]
}
