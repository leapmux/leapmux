//go:build !windows

package shellwrap

import "os/exec"

// RefreshCommandPath is a no-op on platforms where a shell reads its profile
// to update PATH.
func RefreshCommandPath(*exec.Cmd) error { return nil }

// ResolvePreparedShell returns shell unchanged on non-Windows platforms.
func ResolvePreparedShell(_ *exec.Cmd, shell string) (string, error) { return shell, nil }
