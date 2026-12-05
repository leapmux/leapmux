//go:build !darwin && !linux

package gitutil

import (
	"path/filepath"
	"runtime"
)

func nativeRepositoryDirectory(dir string) string {
	if runtime.GOOS == "windows" {
		// EvalSymlinks also normalizes path component spelling on Windows.
		path, _ := filepath.EvalSymlinks(dir)
		return path
	}
	return ""
}
