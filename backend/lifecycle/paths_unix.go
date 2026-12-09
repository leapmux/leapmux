//go:build unix

package lifecycle

import (
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/util/accountpaths"
)

// runtimeDir returns the short, account-owned directory Unix sockets live in:
// LEAPMUX_RUNTIME_DIR if absolute, else $XDG_RUNTIME_DIR/leapmux if absolute,
// else /tmp/leapmux-<uid>.
func runtimeDir() (string, error) {
	return accountpaths.RuntimeRoot(os.Getenv), nil
}

// controlURLFor derives the control endpoint URL from the instance
// identity alone.
func controlURLFor(id InstanceID) string {
	dir, _ := runtimeDir()
	return "unix:" + filepath.Join(dir, string(id)+".sock")
}
