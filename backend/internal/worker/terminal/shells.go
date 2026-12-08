package terminal

import (
	"sync"

	"github.com/leapmux/leapmux/internal/shelldiscovery"
)

// Tests replace the cached resolver when they change the shell environment.
var resolveShells = newShellsResolver()

func newShellsResolver() func() ([]string, string) {
	return sync.OnceValues(shelldiscovery.TerminalChoices)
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

// ListAvailableShells returns the shells available on the system and the
// default shell.  Results are cached after the first call.
//
// Each well-known shell name is resolved via exec.LookPath, which searches PATH.
// Shells with different invocation modes get separate entries even when they
// share a binary. For example, invoking Bash as sh activates POSIX mode.
// LEAPMUX_SHELLS supplies the list in place of the PATH search. The default
// shell still comes first.
func ListAvailableShells() (shells []string, defaultShell string) {
	return resolveShells()
}
