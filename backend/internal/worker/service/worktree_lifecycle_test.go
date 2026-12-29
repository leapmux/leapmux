package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorktreeLifecycleAdmissionProtectsAncestorsAndAliases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	require.NoError(t, os.Mkdir(nested, 0o700))
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(nested, alias))
	var lifecycle WorktreeLifecycle
	release, err := lifecycle.admit(nested, alias)
	require.NoError(t, err)
	rootKey, rootEntry := lifecycle.retainDirectoryLock(pathutil.Canonicalize(root))
	if rootEntry.mu.TryLock() {
		rootEntry.mu.Unlock()
		lifecycle.releaseDirectoryLock(rootKey, rootEntry)
		t.Error("an admitted nested tab must prevent removal of its ancestor")
	}
	otherKey, otherEntry := lifecycle.retainDirectoryLock(pathutil.Canonicalize(t.TempDir()))
	require.True(t, otherEntry.mu.TryLock(), "an unrelated worktree must remain available")
	otherEntry.mu.Unlock()
	lifecycle.releaseDirectoryLock(otherKey, otherEntry)
	release()
	require.True(t, rootEntry.mu.TryLock(), "admission must release every duplicate ancestor lock")
	rootEntry.mu.Unlock()
	lifecycle.releaseDirectoryLock(rootKey, rootEntry)
	lifecycle.locksMu.Lock()
	assert.Empty(t, lifecycle.locks, "released directory locks must be evicted from the map")
	lifecycle.locksMu.Unlock()
}

func TestWorktreeLifecycleRefusesChangedDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "directory")
	require.NoError(t, os.Mkdir(dir, 0o700))
	var lifecycle WorktreeLifecycle
	lifecycle.beforeAdmissionFn = func() { require.NoError(t, os.Remove(dir)) }
	release, err := lifecycle.admit(dir)
	require.ErrorContains(t, err, "directory changed during admission")
	assert.Nil(t, release)
	key, entry := lifecycle.retainDirectoryLock(pathutil.CanonicalizeAbsent(dir))
	require.True(t, entry.mu.TryLock(), "refusal must release acquired locks")
	entry.mu.Unlock()
	lifecycle.releaseDirectoryLock(key, entry)
	lifecycle.locksMu.Lock()
	assert.Empty(t, lifecycle.locks, "refusal must evict all directory locks")
	lifecycle.locksMu.Unlock()
}

func TestWorktreeLifecycleRefusesRetargetedSymlinkAndReleasesAllLocks(t *testing.T) {
	t.Parallel()
	stable := t.TempDir()
	original := t.TempDir()
	replacement := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(original, alias))
	var lifecycle WorktreeLifecycle
	lifecycle.beforeAdmissionFn = func() {
		require.NoError(t, os.Remove(alias))
		require.NoError(t, os.Symlink(replacement, alias))
	}
	release, err := lifecycle.admit(stable, alias)
	require.ErrorContains(t, err, "directory changed during admission")
	assert.Nil(t, release)
	resolved, err := filepath.EvalSymlinks(alias)
	require.NoError(t, err, "the changed directory must still exist")
	assert.True(t, pathutil.SamePath(resolved, pathutil.Canonicalize(replacement)))
	for _, dir := range []string{stable, original} {
		for ancestor := pathutil.Canonicalize(dir); ; ancestor = filepath.Dir(ancestor) {
			key, entry := lifecycle.retainDirectoryLock(ancestor)
			require.True(t, entry.mu.TryLock(), "refusal must release every lock: %s", ancestor)
			entry.mu.Unlock()
			lifecycle.releaseDirectoryLock(key, entry)
			if filepath.Dir(ancestor) == ancestor {
				break
			}
		}
	}
	lifecycle.locksMu.Lock()
	assert.Empty(t, lifecycle.locks, "refusal must evict all ancestor locks")
	lifecycle.locksMu.Unlock()
}

func TestWorktreeLifecycleAllowsMissingMetadataPaths(t *testing.T) {
	t.Parallel()
	var lifecycle WorktreeLifecycle
	release, err := lifecycle.admit("", filepath.Join(t.TempDir(), "absent"))
	require.NoError(t, err)
	require.NotNil(t, release)
	release()
}

func TestWorktreeLifecycleMountAliases(t *testing.T) {
	t.Parallel()
	first, second := pathutil.Canonicalize(t.TempDir()), pathutil.Canonicalize(t.TempDir())
	coordinate := pathutil.Canonicalize(t.TempDir())
	var lifecycle WorktreeLifecycle
	lifecycle.mounts = func(string) (checkoutMounts, error) {
		route := coordinate
		return checkoutMounts{coordinate: func(path string) (string, string, error) {
			return path, route, nil
		}}, nil
	}
	release, err := lifecycle.admit(first)
	require.NoError(t, err)
	writeKeys := lifecycle.lifecycleDirectoryKeys([]string{second}, true)
	require.Len(t, writeKeys, 2)
	for _, key := range writeKeys {
		if key == normalizeLifecycleKey(second) {
			continue
		}
		k, entry := lifecycle.retainDirectoryLock(key)
		require.False(t, entry.mu.TryLock())
		lifecycle.releaseDirectoryLock(k, entry)
	}
	release()
	require.Empty(t, lifecycle.locks)
	lifecycle.beforeAdmissionFn = func() { coordinate = second }
	_, err = lifecycle.admit(first)
	require.Error(t, err)
	require.Empty(t, lifecycle.locks)
}
