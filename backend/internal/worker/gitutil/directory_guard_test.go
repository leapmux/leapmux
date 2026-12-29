package gitutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirectoryGuard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "Repo with spaces")
	require.NoError(t, os.Mkdir(dir, 0700))
	g, err := OpenDirectoryGuard(dir)
	require.NoError(t, err)
	defer func() { _ = g.Close() }()
	require.NoError(t, g.Verify())
	native := g.Path()
	moved := filepath.Join(root, "repo with spaces")
	require.NoError(t, os.Rename(dir, moved))
	after, err := DirectoryFilePath(g.file)
	require.NoError(t, err)
	assert.NotEqual(t, native, after)
	require.Error(t, g.Verify())
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		require.NoError(t, os.CopyFS(dir, os.DirFS(moved)))
		require.Error(t, g.Verify())
		fresh, err := OpenDirectoryGuard(dir)
		require.NoError(t, err)
		require.NoError(t, fresh.Verify())
		require.NoError(t, os.Remove(dir))
		require.Error(t, fresh.Verify())
		require.NoError(t, fresh.Close())
	} else if runtime.GOOS == "windows" {
		t.Run("case-sensitive parent", func(t *testing.T) { t.Skip("directory ignores case") })
	}
	require.NoError(t, g.Close())
	_, err = DirectoryFilePath(g.file)
	require.Error(t, err)
	require.Error(t, g.Verify())
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	_, err = OpenDirectoryGuard(file)
	require.Error(t, err)
	_, err = OpenDirectoryGuard("relative")
	require.Error(t, err)
	t.Run("concurrent close", func(t *testing.T) {
		t.Parallel()
		guard, err := OpenDirectoryGuard(t.TempDir())
		require.NoError(t, err)
		started, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			close(started)
			for guard.Verify() == nil {
				runtime.Gosched()
			}
		}()
		<-started
		require.NoError(t, guard.Close())
		<-done
		require.Error(t, guard.Verify())
	})
}

func TestSameRepositoryDirectoryPaths(t *testing.T) {
	t.Parallel()
	first := t.TempDir()
	second := t.TempDir()
	ctx := t.Context()
	same, err := SameRepositoryDirectory(ctx, first, second)
	require.NoError(t, err)
	require.False(t, same)
	_, err = SameRepositoryDirectory(ctx, first, filepath.Join(second, "absent"))
	require.Error(t, err)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(first, alias); err != nil {
		t.Skip(err)
	}
	same, err = SameRepositoryDirectory(ctx, first, alias)
	require.NoError(t, err)
	require.True(t, same)
	guard, err := OpenDirectoryGuard(alias)
	require.NoError(t, err)
	defer func() { _ = guard.Close() }()
	require.NoError(t, os.Remove(alias))
	require.NoError(t, os.Symlink(second, alias))
	require.NoError(t, os.Mkdir(filepath.Join(second, ".git"), 0700))
	require.Error(t, guard.Verify())
	probe, err := ProbeRepository(ctx, alias)
	require.NoError(t, err)
	require.False(t, probe.Absent)
}
