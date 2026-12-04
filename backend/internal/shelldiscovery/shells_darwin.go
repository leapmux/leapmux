//go:build darwin

package shelldiscovery

import (
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// detectDefaultShell returns the current user's login shell by querying the
// macOS Directory Services (dscl).  Falls back to /bin/zsh (the macOS default
// since Catalina) if the lookup fails.
func detectDefaultShell() string {
	u, err := user.Current()
	if err != nil {
		return "/bin/zsh"
	}

	out, err := exec.Command("/usr/bin/dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
	if err != nil {
		return "/bin/zsh"
	}

	if path := parseDirectoryServicesShell(out); path != "" {
		return path
	}
	return "/bin/zsh"
}

func parseDirectoryServicesShell(out []byte) string {
	value, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "UserShell:")
	value = strings.TrimSpace(value)
	if !ok || !filepath.IsAbs(value) || strings.ContainsAny(value, "\r\n") {
		return ""
	}
	return value
}
