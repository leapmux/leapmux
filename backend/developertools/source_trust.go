package developertools

import (
	"os"
	"path/filepath"
)

// systemSourceTrusted checks the source and every directory that could replace it.
// An unresolved link cannot establish the required trust for a system installation.
func systemSourceTrusted(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !systemObjectTrusted(path, info) {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}
