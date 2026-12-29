package gitutil

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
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
	// A case-only rename can also trigger a removal notification on
	// macOS. Check the OS spelling independently of the guard verdict.
	after, err := DirectoryFilePath(g.handle.File())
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
	_, err = g.handle.CurrentPath()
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

func TestDirectoryGuardRejectsRecreatedDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, os.Mkdir(dir, 0700))
	guard, err := OpenDirectoryGuard(dir)
	require.NoError(t, err)
	defer func() { _ = guard.Close() }()
	require.NoError(t, guard.Verify())
	require.NoError(t, os.Remove(dir))
	require.NoError(t, os.Mkdir(dir, 0700))
	require.Error(t, guard.Verify())
	fresh, err := OpenDirectoryGuard(dir)
	require.NoError(t, err)
	defer func() { _ = fresh.Close() }()
	require.Equal(t, guard.Path(), fresh.Path())
	require.NoError(t, fresh.Verify())
	require.Error(t, guard.Verify(), "a second verification must still reject the removed directory")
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
}

func TestProbeRepositoryRejectsRetargetingDuringNegativeScan(t *testing.T) {
	t.Parallel()
	first, second := t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(second, ".git"), 0700))
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(first, alias); err != nil {
		t.Skip(err)
	}
	retargeted := false
	probe, err := scanRepository(t.Context(), alias, func(dir string) (bool, error) {
		present, err := repositoryMarkerPresent(dir)
		if !retargeted {
			require.NoError(t, err)
			require.False(t, present)
			require.NoError(t, os.Remove(alias))
			require.NoError(t, os.Symlink(second, alias))
			retargeted = true
		}
		return present, err
	})
	require.True(t, retargeted)
	require.ErrorContains(t, err, "recheck Git working directory")
	require.False(t, probe.Absent)
	require.DirExists(t, first)
	fresh, err := ProbeRepository(t.Context(), alias)
	require.NoError(t, err)
	require.False(t, fresh.Absent)
}

func TestDirectoryFilePathLookupErrors(t *testing.T) {
	t.Parallel()
	for _, err := range []error{os.ErrPermission, os.ErrNotExist, syscall.EIO} {
		t.Run(err.Error(), func(t *testing.T) {
			_, got := checkedDirectoryFilePath("", err)
			require.ErrorIs(t, got, err)
			require.NotErrorIs(t, got, errNativePathUnavailable)
		})
	}
	_, err := checkedDirectoryFilePath("", errNativePathUnavailable)
	require.ErrorIs(t, err, errNativePathUnavailable)
	_, err = checkedDirectoryFilePath("relative", nil)
	require.Error(t, err)
	require.NotErrorIs(t, err, errNativePathUnavailable)
}

func TestSameRepositoryDirectoryPathsRejectsRetargetedSecondInput(t *testing.T) {
	t.Parallel()
	first, other := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(first, alias); err != nil {
		t.Skip(err)
	}
	same, err := sameRepositoryDirectory(t.Context(), first, alias, func(path string) (*DirectoryGuard, error) {
		guard, err := OpenDirectoryGuard(path)
		if err != nil || path != alias {
			return guard, err
		}
		if err = os.Remove(alias); err == nil {
			err = os.Symlink(other, alias)
		}
		if err != nil {
			_ = guard.Close()
			return nil, err
		}
		return guard, nil
	})
	require.ErrorContains(t, err, "directory changed")
	require.False(t, same)
	require.DirExists(t, first)
	require.DirExists(t, other)
	same, err = SameRepositoryDirectory(t.Context(), other, alias)
	require.NoError(t, err)
	require.True(t, same)
}
