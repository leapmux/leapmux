package developertools

import (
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

func entryNamesCaseSensitive(_ *os.File) bool { return true }
