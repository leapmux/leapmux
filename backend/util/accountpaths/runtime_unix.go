//go:build unix

package accountpaths

import (
	"fmt"
	"os"
	"path/filepath"
)

// defaultRuntimeRoot returns a short, per-account directory under /tmp when
// neither LEAPMUX_RUNTIME_DIR nor XDG_RUNTIME_DIR is set. Using /tmp rather
// than $TMPDIR keeps the path identical across GUI sessions, launchd/systemd,
// and SSH logins on macOS, and stays well below sockaddr_un's 104-byte limit.
func defaultRuntimeRoot() string {
	return filepath.Join("/tmp", fmt.Sprintf("leapmux-%d", os.Getuid()))
}

func shortRuntimeRoot() string {
	return defaultRuntimeRoot()
}
