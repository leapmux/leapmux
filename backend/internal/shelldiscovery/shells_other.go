//go:build !darwin && !linux && !windows

package shelldiscovery

// detectDefaultShell returns /bin/sh on unsupported platforms.
func detectDefaultShell() string {
	return "/bin/sh"
}
