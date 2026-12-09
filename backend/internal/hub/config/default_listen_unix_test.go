//go:build unix

package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// A runtime directory whose default Hub socket passes the limit of the platform
// fails early with the ways out, instead of at the bind, while a deep data
// directory still gets a short socket path under the runtime root.
func TestDefaultLocalListenExplainsASocketPathThatIsTooLong(t *testing.T) {
	limit := locallisten.MaxUnixSocketPathBytes()
	dataDir := "/" + strings.Repeat("d", limit+32)

	// Under a short runtime root, even a very deep data_dir fits easily.
	t.Setenv(accountpaths.RuntimeDirEnv, "/tmp/lmx")
	t.Setenv("XDG_RUNTIME_DIR", "")
	entries, err := (&Config{DataDir: dataDir}).ListenEntries()
	require.NoError(t, err)
	assert.Contains(t, entries, "unix:"+locallisten.DefaultHubSocketPath(dataDir))

	// The longest runtime directory whose socket fits, and one byte more.
	// Socket path is <LEAPMUX_RUNTIME_DIR>/<16hex>/hub.sock.
	suffixLen := len("/" + accountpaths.InstanceHash(dataDir) + "/hub.sock")
	fits := "/" + strings.Repeat("r", limit-suffixLen-1)
	t.Setenv(accountpaths.RuntimeDirEnv, fits)
	require.Len(t, locallisten.DefaultHubSocketPath(dataDir), limit)

	entries, err = (&Config{DataDir: dataDir}).ListenEntries()
	require.NoError(t, err)
	assert.Contains(t, entries, "unix:"+locallisten.DefaultHubSocketPath(dataDir))

	tooLong := fits + "r"
	t.Setenv(accountpaths.RuntimeDirEnv, tooLong)
	_, err = (&Config{DataDir: dataDir}).ListenEntries()
	require.ErrorIs(t, err, locallisten.ErrSocketPathTooLong)
	assert.ErrorContains(t, err, "XDG_RUNTIME_DIR")
	assert.ErrorContains(t, err, "a listen entry with a shorter unix: path")

	// A listen entry that gives a local socket needs no default socket.
	_, err = (&Config{DataDir: dataDir, Listen: []string{"unix:/tmp/hub.sock"}}).ListenEntries()
	assert.NoError(t, err)
}
