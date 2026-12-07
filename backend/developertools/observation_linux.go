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
	return unix.Fstatfs(int(dir.Fd()), &stat) == nil
}
func filesystemVolume(id string) string {
	p := strings.SplitN(id, "/", 3)
	if len(p) < 2 {
		return ""
	}
	return p[0] + "/" + p[1]
}

func startupEntryNameRule(dir *os.File) entryNameRule {
	flags, err := unix.IoctlGetInt(int(dir.Fd()), unix.FS_IOC_GETFLAGS)
	return linuxEntryNameRule(flags, err)
}

func linuxEntryNameRule(flags int, err error) entryNameRule {
	const linuxCasefoldFlag = 0x40000000 // FS_CASEFOLD_FL
	if err == nil {
		if flags&linuxCasefoldFlag != 0 {
			return entryNamesLinuxUnicodeFolded
		}
		return entryNamesExact
	}
	// Filesystems that do not implement FS_IOC_GETFLAGS cannot expose
	// FS_CASEFOLD_FL; treat names as exact instead of assuming a specific
	// filesystem implementation.
	if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EOPNOTSUPP) {
		return entryNamesExact
	}
	return entryNamesUnverified
}
