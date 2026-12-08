//go:build unix

package config

import (
	"fmt"

	"github.com/leapmux/leapmux/locallisten"
)

// defaultLocalListen returns the default local-listen URL on Unix:
// "hub.sock" inside the configured data directory. A socket path longer than
// the limit of the platform fails here, with the two ways out, instead of at
// the bind.
func defaultLocalListen(dataDir string) (string, error) {
	path := locallisten.DefaultHubSocketPath(dataDir)
	if limit := locallisten.MaxUnixSocketPathBytes(); len(path) > limit {
		return "", fmt.Errorf("%w: the default local socket of the Hub, %q, is %d bytes, and the limit is %d. Set a shorter data_dir, or add a listen entry with a shorter unix: path", locallisten.ErrSocketPathTooLong, path, len(path), limit)
	}
	return locallisten.DefaultHubAddress(dataDir)
}
