package locallisten

import (
	"path/filepath"

	"github.com/leapmux/leapmux/util/accountpaths"
)

// HubSocketName is the Unix domain socket file name inside a Hub runtime
// directory.
const HubSocketName = "hub.sock"

// DefaultHubSocketPath returns the default Unix domain socket path for a Hub
// serving dataDir: <RuntimeDirFor(dataDir)>/hub.sock under XDG_RUNTIME_DIR
// (or the private runtime fallback). Returning a short hash-keyed path beneath
// RuntimeRoot keeps sockets out of XDG_DATA_HOME and unaffected by deep
// data directories.
func DefaultHubSocketPath(dataDir string) string {
	if dataDir == "" {
		return HubSocketName
	}
	return filepath.Join(accountpaths.RuntimeDirForDataDir(dataDir), HubSocketName)
}
