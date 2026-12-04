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
	return unix.Fstatfs(int(dir.Fd()), &stat) == nil && stat.Flags&unix.MNT_LOCAL != 0
}
func filesystemVolume(id string) string { v, _, _ := strings.Cut(id, "/"); return v }

func startupEntryNameRule(dir *os.File) entryNameRule {
	// Darwin's pathconf(2) _PC_CASE_SENSITIVE selector applies to this volume.
	const caseSensitive = 11
	value, err := unix.Fpathconf(int(dir.Fd()), caseSensitive)
	if err != nil || value < 0 {
		return entryNamesUnverified
	}
	if value != 0 {
		return entryNamesExact
	}
	return entryNamesFolded
}
