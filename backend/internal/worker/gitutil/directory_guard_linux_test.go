package gitutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDirectoryGuardWithLiteralDeletedSuffix(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	moved := filepath.Join(root, "work")
	path := moved + " (deleted)"
	require.NoError(t, os.Mkdir(path, 0700))

	held, err := OpenDirectoryGuard(path)
	require.NoError(t, err)
	defer func() { _ = held.Close() }()
	require.Equal(t, filepath.Base(path), filepath.Base(held.Path()))
	require.NoError(t, held.Verify())

	require.NoError(t, os.Rename(path, moved))
	require.NoError(t, os.Remove(moved))
	require.NoError(t, os.Mkdir(path, 0700))
	require.Error(t, held.Verify())

	fresh, err := OpenDirectoryGuard(path)
	require.NoError(t, err)
	defer func() { _ = fresh.Close() }()
	require.Equal(t, held.Path(), fresh.Path())
	require.NoError(t, fresh.Verify())
}
