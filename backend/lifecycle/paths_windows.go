//go:build windows

package lifecycle

import (
	"os"

	"github.com/leapmux/leapmux/util/accountpaths"
)

// runtimeDir returns the account-owned directory for runtime scratch state:
// LEAPMUX_RUNTIME_DIR if absolute, else $XDG_RUNTIME_DIR\leapmux if absolute,
// else a per-account directory under the temporary directory. Mode bits alone
// do not restrict inherited access control lists on Windows, so the directory
// is created with the account-only SDDL and its ownership verified.
func runtimeDir() (string, error) {
	return accountpaths.RuntimeRoot(os.Getenv), nil
}

// controlURLFor derives the named-pipe control endpoint from the
// instance identity and the account. The account keeps two accounts'
// instances off one pipe name; the identity keeps two configurations of
// one account apart.
func controlURLFor(id InstanceID) string {
	return "npipe:leapmux-" + hashID(currentAccount()) + "-" + string(id)
}
