//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

// onlyAccountChanges reports whether only this account or root can change
// where the link path leads. A boot service follows the link at each start of
// the computer. Without this check, a service of root that started through a
// link of another account would run what that account puts there later.
//
// The link and each directory above it must belong to this account or to root.
// A directory must not be writable for everybody, unless only the owner of a
// file can replace it there, as in /tmp. A directory that its group can write
// is accepted, because Homebrew shares its directories with the group of the
// administrators.
func onlyAccountChanges(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !ownedByAccount(info) {
		return false
	}
	for directory := filepath.Dir(path); ; directory = filepath.Dir(directory) {
		info, err := os.Stat(directory)
		if err != nil || !ownedByAccount(info) {
			return false
		}
		if info.Mode().Perm()&0o002 != 0 && info.Mode()&os.ModeSticky == 0 {
			return false
		}
		if directory == filepath.Dir(directory) {
			return true
		}
	}
}

func ownedByAccount(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == 0 || int(stat.Uid) == os.Geteuid())
}
