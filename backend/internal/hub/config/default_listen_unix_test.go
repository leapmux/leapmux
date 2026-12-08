//go:build unix

package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/locallisten"
)

// A data directory whose default Hub socket passes the limit of the platform
// fails early with the two ways out, instead of at the bind.
func TestDefaultLocalListenExplainsASocketPathThatIsTooLong(t *testing.T) {
	limit := locallisten.MaxUnixSocketPathBytes()
	// The longest data directory whose socket fits, and one byte more.
	fits := "/" + strings.Repeat("d", limit-len("/hub.sock")-1)
	require.Len(t, filepath.Join(fits, "hub.sock"), limit)

	entries, err := (&Config{DataDir: fits}).ListenEntries()
	require.NoError(t, err)
	assert.Contains(t, entries, "unix:"+filepath.Join(fits, "hub.sock"))

	tooLong := fits + "d"
	_, err = (&Config{DataDir: tooLong}).ListenEntries()
	require.ErrorIs(t, err, locallisten.ErrSocketPathTooLong)
	assert.ErrorContains(t, err, "data_dir")
	assert.ErrorContains(t, err, "a listen entry with a shorter unix: path")

	// A listen entry that gives a local socket needs no default socket.
	_, err = (&Config{DataDir: tooLong, Listen: []string{"unix:/tmp/hub.sock"}}).ListenEntries()
	assert.NoError(t, err)
}
