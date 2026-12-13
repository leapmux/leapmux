package skills

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplaceAndRestoreObstructionPhases(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"mkdir", "collision", "open", "write", "link"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			leaf := filepath.Join(dir, "leapmux")
			backup := filepath.Join(t.TempDir(), "backup")
			target := filepath.Join(t.TempDir(), "missing")
			if phase == "link" {
				require.NoError(t, os.Mkdir(target, 0o700))
				if err := os.Symlink(target, leaf); err != nil && runtime.GOOS == "windows" {
					t.Skipf("directory symlink unavailable: %v", err)
				} else {
					require.NoError(t, err)
				}
				require.NoError(t, os.Remove(target))
				require.NoError(t, os.WriteFile(backup, []byte(target+"\n"), 0o600))
			} else {
				require.NoError(t, os.WriteFile(leaf, []byte("original"), 0o600))
				require.NoError(t, os.WriteFile(backup, []byte("original"), 0o600))
			}

			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			obstructed, info, err := CheckObstructionAtRoot(root, dir, "leapmux", true)
			require.NoError(t, root.Close())
			require.NoError(t, err)
			require.True(t, obstructed)
			require.NotNil(t, info)

			var files []ChangedFile
			opts := Options{Strict: true, SkipProtected: true, ChangedFiles: &files}
			mkdir := func(r *os.Root, name string, mode os.FileMode) error {
				if phase == "mkdir" {
					return os.ErrPermission
				}
				if phase == "collision" {
					require.NoError(t, r.Mkdir(name, mode))
				}
				return r.Mkdir(name, mode)
			}
			install := func(d string, names []string, o Options) ([]InstallOutcome, error) {
				if phase == "write" || phase == "link" {
					_, iErr := Install(d, names, o)
					require.NoError(t, iErr)
				} else if phase != "open" {
					require.Failf(t, "unexpected install", "unexpected install in %s", phase)
				}
				return nil, os.ErrPermission
			}

			removed, err := replaceObstructionWith(dir, "leapmux", opts, mkdir, install)
			require.Error(t, err)
			assert.True(t, removed)

			restoreErr := RestoreObstruction(dir, "leapmux", backup, info, files)
			if phase == "collision" {
				require.ErrorIs(t, restoreErr, os.ErrExist)
				entries, readErr := os.ReadDir(leaf)
				require.NoError(t, readErr)
				assert.Empty(t, entries)
				return
			}
			require.NoError(t, restoreErr)
			if phase == "link" {
				actual, readErr := os.Readlink(leaf)
				require.NoError(t, readErr)
				assert.Equal(t, target, actual)
				restoredInfo, statErr := os.Lstat(leaf)
				require.NoError(t, statErr)
				assert.True(t, setupfs.SupportedSymlink(leaf, restoredInfo))
				return
			}
			raw, readErr := os.ReadFile(leaf)
			require.NoError(t, readErr)
			assert.Equal(t, "original", string(raw))
		})
	}
}

func TestCheckReplaceRestoreObstructionEdgeCases(t *testing.T) {
	t.Parallel()

	obstructed, info, err := CheckObstructionAtRoot(nil, t.TempDir(), "leapmux", true)
	require.NoError(t, err)
	assert.False(t, obstructed)
	assert.Nil(t, info)

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })

	// Absent entry is not obstructed.
	obstructed, info, err = CheckObstructionAtRoot(root, dir, "leapmux", true)
	require.NoError(t, err)
	assert.False(t, obstructed)
	assert.Nil(t, info)

	// Directory entry is not obstructed, and ReplaceObstruction rejects it.
	leaf := filepath.Join(dir, "leapmux")
	require.NoError(t, os.Mkdir(leaf, 0o755))
	obstructed, info, err = CheckObstructionAtRoot(root, dir, "leapmux", true)
	require.NoError(t, err)
	assert.False(t, obstructed)
	require.NotNil(t, info)

	removed, err := ReplaceObstruction(dir, "leapmux", Options{})
	assert.False(t, removed)
	assert.ErrorIs(t, err, ErrSkillUnmanaged)

	// Unknown skill name is rejected before touching disk.
	removed, err = ReplaceObstruction(dir, "not-a-bundled-skill", Options{})
	assert.False(t, removed)
	assert.ErrorIs(t, err, ErrUnknownSkill)

	// DryRun verifies an obstruction without removing it.
	require.NoError(t, os.Remove(leaf))
	require.NoError(t, os.WriteFile(leaf, []byte("keep-dry-run"), 0o600))
	removed, err = ReplaceObstruction(dir, "leapmux", Options{DryRun: true})
	require.NoError(t, err)
	assert.False(t, removed)
	raw, err := os.ReadFile(leaf)
	require.NoError(t, err)
	assert.Equal(t, "keep-dry-run", string(raw))

	// Unreadable obstructing file fails verify=true but succeeds with verify=false.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(leaf, 0))
		t.Cleanup(func() { _ = os.Chmod(leaf, 0o600) })

		obstructed, info, err = CheckObstructionAtRoot(root, dir, "leapmux", false)
		require.NoError(t, err)
		assert.True(t, obstructed)
		assert.NotNil(t, info)

		obstructed, _, err = CheckObstructionAtRoot(root, dir, "leapmux", true)
		assert.True(t, obstructed)
		assert.ErrorIs(t, err, os.ErrPermission)
		require.NoError(t, os.Chmod(leaf, 0o600))
	}

	// RestoreObstruction rejects nil metadata, invalid names, and missing backups.
	fileInfo, err := os.Lstat(leaf)
	require.NoError(t, err)
	assert.Error(t, RestoreObstruction(dir, "leapmux", filepath.Join(dir, "missing"), nil, nil))
	for _, badName := range []string{"", ".", "..", "a/b", `a\b`} {
		assert.Error(t, RestoreObstruction(dir, badName, leaf, fileInfo, nil), badName)
	}
	assert.ErrorIs(t, RestoreObstruction(dir, "leapmux", filepath.Join(dir, "missing-backup"), fileInfo, nil), os.ErrNotExist)

	// RestoreObstruction refuses to overwrite a colliding regular file and leaves it untouched.
	backup := filepath.Join(t.TempDir(), "backup")
	require.NoError(t, os.WriteFile(backup, []byte("from-backup"), 0o600))
	assert.ErrorIs(t, RestoreObstruction(dir, "leapmux", backup, fileInfo, nil), os.ErrExist)
	raw, err = os.ReadFile(leaf)
	require.NoError(t, err)
	assert.Equal(t, "keep-dry-run", string(raw))
}
