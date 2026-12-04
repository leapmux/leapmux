package terminal

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
)

// resolveShells is swapped out by tests to invalidate the cache between
// cases that mutate environment variables.
var resolveShells = newShellsResolver()

func newShellsResolver() func() (shells []string, defaultShell string) {
	return sync.OnceValues(computeShells)
}

// shellsEnv lists the shells that the Worker offers, in place of the PATH
// scan of computeShells.
const shellsEnv = "LEAPMUX_SHELLS"

func computeShells() (shells []string, defaultShell string) {
	defaultShell = resolveDefaultShellOnce()
	// Place the default shell first so it appears at the top of
	// the UI dropdown.
	if defaultShell != "" {
		shells = append(shells, defaultShell)
	}

	if configured := os.Getenv(shellsEnv); configured != "" {
		shells = appendConfiguredShells(shells, configured)
		slog.Info("available shells from "+shellsEnv, "shells", shells, "default", defaultShell)
		return shells, defaultShell
	}

	knownShells := []string{"sh", "bash", "zsh", "fish", nushellExecutable, "elvish", "pwsh", "powershell"}
	defaultBase := ShellBaseName(defaultShell)
	for _, name := range knownShells {
		if name == defaultBase {
			continue
		}
		path, err := exec.LookPath(name)
		if err != nil && name == nushellExecutable {
			path, err = exec.LookPath(nushellExecutableAlias)
		}
		if err != nil {
			continue
		}
		shells = append(shells, path)
	}

	slog.Info("available shells resolved", "shells", shells, "default", defaultShell)
	return shells, defaultShell
}

// appendConfiguredShells appends the shells of LEAPMUX_SHELLS to shells, in
// their order. The value separates its entries as PATH does: with ":" on Unix
// and ";" on Windows. An entry is an absolute path, which the Worker offers as
// it is, as it does for LEAPMUX_DEFAULT_SHELL, or a command name, which it
// resolves through PATH and leaves out when PATH has no such command. An empty
// entry, and a shell that shells already holds, are left out.
func appendConfiguredShells(shells []string, configured string) []string {
	for _, entry := range filepath.SplitList(configured) {
		path := entry
		if entry != "" && !filepath.IsAbs(entry) {
			resolved, err := exec.LookPath(entry)
			if err != nil {
				slog.Info("a shell of "+shellsEnv+" is not on PATH", "shell", entry, "error", err)
				continue
			}
			path = resolved
		}
		if path == "" || slices.Contains(shells, path) {
			continue
		}
		shells = append(shells, path)
	}
	return shells
}

// ResolveDefaultShell returns the user's default shell.  It checks the
// LEAPMUX_DEFAULT_SHELL environment variable first (accepting either a bare
// command name like "zsh" or an absolute path like "/bin/zsh"), then the SHELL
// environment variable, and finally falls back to platform-specific detection
// (e.g. dscl on macOS, /etc/passwd on Linux).
func ResolveDefaultShell() string {
	_, def := resolveShells()
	return def
}

func resolveDefaultShellOnce() string {
	if shell := resolveShellEnv("LEAPMUX_DEFAULT_SHELL"); shell != "" {
		slog.Info("default shell from LEAPMUX_DEFAULT_SHELL", "shell", shell)
		return shell
	}
	if shell := os.Getenv("SHELL"); shell != "" {
		slog.Info("default shell from $SHELL", "shell", shell)
		return shell
	}
	shell := detectDefaultShell()
	slog.Info("default shell from platform detection", "shell", shell)
	return shell
}

// resolveShellEnv reads the named environment variable and, if it contains a
// bare command name (no path separator), resolves it to an absolute path via
// exec.LookPath.  Returns "" when the variable is unset/empty or lookup fails.
func resolveShellEnv(name string) string {
	val := os.Getenv(name)
	if val == "" {
		return ""
	}
	if filepath.IsAbs(val) {
		return val
	}
	// Bare command name – resolve via PATH.
	abs, err := exec.LookPath(val)
	if err != nil {
		slog.Info("failed to resolve shell env via LookPath", "env", name, "value", val, "error", err)
		return ""
	}
	return abs
}

// ListAvailableShells returns the shells available on the system and the
// default shell.  Results are cached after the first call.
//
// Each well-known shell name is resolved via exec.LookPath, which searches PATH.
// Shells with different invocation modes get separate entries even when they
// share a binary. For example, invoking Bash as sh activates POSIX mode.
// LEAPMUX_SHELLS replaces that search with the shells that it lists (see
// appendConfiguredShells); the default shell still comes first.
func ListAvailableShells() (shells []string, defaultShell string) {
	return resolveShells()
}
