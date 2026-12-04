package developertools

import (
	"errors"
	"os"
	"strings"

	"github.com/leapmux/leapmux/internal/setupfs"
	"golang.org/x/sys/unix"
)

func linkIdentityAt(dir *os.File, name string) (fileIdentity, bool, error) {
	identity, symlink, err := setupfs.InspectLinkIdentity(dir, name)
	return fileIdentity{object: identity.Object, links: identity.Links}, symlink, err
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

func startupEntryNameRule(dir *os.File) entryNameRule {
	const linuxCasefoldFlag = 0x40000000 // FS_CASEFOLD_FL
	fd := int(dir.Fd())
	var stat unix.Statfs_t
	if err := unix.Fstatfs(fd, &stat); err != nil {
		return entryNamesUnverified
	}
	if stat.Type == unix.XFS_SUPER_MAGIC {
		return xfsStartupEntryNameRule(fd)
	}
	flags, err := unix.IoctlGetInt(fd, unix.FS_IOC_GETFLAGS)
	if err == nil {
		if flags&linuxCasefoldFlag != 0 {
			return entryNamesLinuxUnicodeFolded
		}
		return entryNamesExact
	}
	// Earlier tmpfs kernels did not implement the flags ioctl. OverlayFS
	// forwards it to the real layer, which must support the casefold flag
	// to supply casefolded lookup.
	if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EOPNOTSUPP) {
		switch stat.Type {
		case unix.TMPFS_MAGIC, unix.OVERLAYFS_SUPER_MAGIC, unix.RAMFS_MAGIC:
			return entryNamesExact
		}
	}
	return entryNamesUnverified
}
