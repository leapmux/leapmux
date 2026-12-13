//go:build !windows

package setupfs

import "os"

// SupportedSymlink reports whether info describes a symbolic link that setup
// can back up and restore.
func SupportedSymlink(_ string, info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

// RestoreSymlink recreates a backed-up symbolic link at path pointing to target.
func RestoreSymlink(target, path string, _ os.FileInfo) error {
	return os.Symlink(target, path)
}
