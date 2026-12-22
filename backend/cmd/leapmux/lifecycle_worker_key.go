package main

import (
	"fmt"
	"path/filepath"

	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/lifecycle"
)

// workerDataDirectory returns the data directory of the Worker that this
// instance runs: its own for a Worker, and the component directory for solo and
// dev, which run a Worker beside their Hub. It is empty for a Hub alone.
func (c *lifecycleConfiguration) workerDataDirectory() string {
	switch c.role {
	case lifecycle.RoleWorker:
		return c.dataDirectory
	case lifecycle.RoleSolo, lifecycle.RoleDev:
		return filepath.Join(c.dataDirectory, lifecycle.RoleWorker.String())
	default:
		return ""
	}
}

// savedWorkerKeyDigest returns the SHA-256 digest of the public key of the
// Worker whose data directory this is, in the form that the app shows when a
// key changed: 64 lowercase hexadecimal digits. It returns nil for a Worker
// without a saved key.
//
// The saved credentials are the identity of the Worker, so the digest is also
// correct while the Worker is stopped. The file holds the private halves alone
// (see workerconfig.KeyMaterial), so this derives the public ones, and nothing
// private leaves this function.
func savedWorkerKeyDigest(directory string) (*string, error) {
	state, err := (&workerconfig.Config{DataDir: directory}).LoadState()
	if err != nil {
		return nil, fmt.Errorf("read the Worker credentials: %w", err)
	}
	if state == nil || !state.HasKeypair() {
		return nil, nil
	}
	keypair, err := state.CompositeKeypair()
	if err != nil {
		return nil, fmt.Errorf("restore the Worker key: %w", err)
	}
	keys, err := workerkeys.Of(keypair)
	if err != nil {
		return nil, fmt.Errorf("derive the public key of the Worker: %w", err)
	}
	return new(workerkeys.Fingerprint(keys)), nil
}
