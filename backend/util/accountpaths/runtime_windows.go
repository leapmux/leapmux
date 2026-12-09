//go:build windows

package accountpaths

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
)

func defaultRuntimeRoot() string {
	id := "unknown"
	if u, err := user.Current(); err == nil && u.Uid != "" {
		id = u.Uid
	}
	sum := sha256.Sum256([]byte(id + "\x00"))
	return filepath.Join(os.TempDir(), fmt.Sprintf("leapmux-%x", sum[:8]))
}

func shortRuntimeRoot() string {
	return defaultRuntimeRoot()
}
