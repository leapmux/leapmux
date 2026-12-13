//go:build !unix && !windows

package setupfs

import "path/filepath"

// DirWritable reports false on platforms without directory write probes.
func DirWritable(string) (bool, error) {
	return false, nil
}

// NearestExistingDirWritable reports false on platforms without directory write probes.
func NearestExistingDirWritable(dir string) (string, bool, error) {
	return filepath.Clean(dir), false, nil
}
