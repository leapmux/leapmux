// Package crossworker provides the worker-side client for talking to
// sibling workers. It pools E2EE channels and handles TOFU key pinning
// + delegation-token bookkeeping.
package crossworker

import (
	"errors"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// NewPinStore opens (or creates) the on-disk pin file in the Worker's state
// directory (XDG_STATE_HOME) derived from dataDir.
func NewPinStore(dataDir string) (*tofupins.Store, error) {
	if dataDir == "" {
		return nil, errors.New("crossworker: data dir required")
	}
	stateDir, err := accountpaths.StateDirForDataDir(dataDir)
	if err != nil {
		return nil, err
	}
	// Create the instance state directory with account-only permissions before
	// tofupins.Open calls os.MkdirAll, which leaves inherited Windows ACLs that
	// lifecycle.AcquireDirectory later rejects.
	if err := atomicfile.MkdirAllPrivate(stateDir); err != nil {
		return nil, err
	}
	return tofupins.Open(tofupins.Options{
		Path:             filepath.Join(stateDir, "cross-worker-pins.json"),
		DirMode:          0o700,
		FileMode:         0o600,
		MismatchHintTmpl: "the target Worker keeps its keys while it stays registered. Verify that the presented fingerprint matches the one the target Worker logs at startup, then clear the pin with `leapmux daemon worker cross-worker-pins remove %s`",
	})
}
