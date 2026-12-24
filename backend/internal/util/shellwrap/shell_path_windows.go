//go:build windows

package shellwrap

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

// processWindowsPath is the single process-wide Windows account PATH refresh
// tracker shared by all shell invocations and probes.
var processWindowsPath = newWindowsPathRefresh(readWindowsAccountPath)

func readWindowsAccountPath() ([]string, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token); err != nil {
		return nil, fmt.Errorf("open the process account token: %w", err)
	}
	// The token is read-only here, and a failed close leaves nothing to undo.
	defer func() { _ = token.Close() }()

	// Windows merges and expands the User and System values for this account.
	env, err := token.Environ(false)
	if err != nil {
		return nil, fmt.Errorf("read the process account environment: %w", err)
	}
	path, _ := windowsEnvironmentPath(env)
	return filepath.SplitList(path), nil
}

// RefreshCommandPath updates this child process from the saved Windows PATH.
func RefreshCommandPath(cmd *exec.Cmd) error {
	return processWindowsPath.apply(cmd)
}

// OverrideWindowsPathReaderForTest replaces the process-wide Windows account
// PATH reader and returns a function that restores the previous state.
func OverrideWindowsPathReaderForTest(read func() ([]string, error)) func() {
	previous := processWindowsPath
	processWindowsPath = newWindowsPathRefresh(read)
	return func() { processWindowsPath = previous }
}

func (r *windowsPathRefresh) apply(cmd *exec.Cmd) error {
	env := cmd.Environ()
	path, present := windowsEnvironmentPath(env)
	if !present && cmd.Env != nil {
		return nil
	}
	inherited := filepath.SplitList(path)
	current, err := r.directories(inherited)
	if slices.Equal(current, inherited) {
		return err
	}
	for index, directory := range current {
		if strings.Contains(directory, ";") {
			current[index] = "\"" + directory + "\""
		}
	}
	cmd.Env = append(slices.Clone(env), "Path="+strings.Join(current, ";"))
	return err
}

// ResolvePreparedShell resolves a bare shell executable name against cmd.Env's
// PATH on Windows so newly added shells on a refreshed PATH are found.
func ResolvePreparedShell(cmd *exec.Cmd, shell string) (string, error) {
	if cmd.Env == nil || strings.ContainsAny(shell, "/\\") || filepath.VolumeName(shell) != "" {
		return shell, nil
	}
	path, present := windowsEnvironmentPath(cmd.Env)
	if !present {
		return shell, nil
	}
	for _, directory := range filepath.SplitList(path) {
		if !filepath.IsAbs(directory) {
			continue
		}
		if executable, err := exec.LookPath(filepath.Join(directory, shell)); err == nil {
			return executable, nil
		}
	}
	return shell, &exec.Error{Name: shell, Err: exec.ErrNotFound}
}
