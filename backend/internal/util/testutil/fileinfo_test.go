package testutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatByHandleKeepsTheOriginalIdentityAfterARename(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "profile")
	_, err := StatByHandle(path)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.WriteFile(path, []byte("same bytes"), 0o600))
	original, err := StatByHandle(path)
	require.NoError(t, err)
	moved := path + ".original"
	require.NoError(t, os.Rename(path, moved))
	require.NoError(t, os.WriteFile(path, []byte("same bytes"), 0o600))
	replacement, err := StatByHandle(path)
	require.NoError(t, err)
	retained, err := StatByHandle(moved)
	require.NoError(t, err)
	assert.False(t, os.SameFile(original, replacement))
	assert.True(t, os.SameFile(original, retained))
}
