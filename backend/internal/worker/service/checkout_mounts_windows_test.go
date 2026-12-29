package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"google.golang.org/grpc/codes"
)

func TestWindowsReparseDirectory(t *testing.T) {
	t.Parallel()
	const attrs = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DIRECTORY
	const ioReparseTagDedup = 0x80000013
	require.NoError(t, checkReparseDirectory(attrs, windows.IO_REPARSE_TAG_SYMLINK))
	require.ErrorIs(t, checkReparseDirectory(attrs, 0), errCheckoutBoundary)
	require.ErrorIs(t, checkReparseDirectory(attrs, windows.IO_REPARSE_TAG_MOUNT_POINT), errCheckoutBoundary)
	require.NoError(t, checkReparseDirectory(windows.FILE_ATTRIBUTE_REPARSE_POINT, ioReparseTagDedup))
	root := t.TempDir()
	path := filepath.Join(root, "regular")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	mounts, err := readCheckoutMounts(root)
	require.NoError(t, err)
	require.NoError(t, mounts.checkDirectory(path, entries[0]), "regular files need no second lookup")
}

func TestContainmentMountBoundary(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	top := addLinkedWorktree(t, repo, "topic")
	svc.GitRepos.Stop()
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(top, "symlink")); err == nil {
		safe, err := observeWorktreeContainment(t.Context(), top, nil, []string{})
		require.NoError(t, err)
		require.NoError(t, safe.blocked)
	}
	junction := filepath.Join(top, "junction")
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", junction, other).CombinedOutput(); err != nil {
		t.Skipf("cannot create a directory junction: %v: %s", err, out)
	}
	require.NoError(t, os.Mkdir(filepath.Join(other, ".git"), 0700))
	sentinel := filepath.Join(other, "keep")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0600))
	observation, err := observeWorktreeContainment(t.Context(), top, nil, []string{})
	require.NoError(t, err)
	require.ErrorIs(t, observation.blocked, errCheckoutBoundary)
	require.Empty(t, observation.nestedGitPaths)

	w := dispatchRemoveGitWorktree(dispatcher, &leapmuxv1.RemoveGitWorktreeRequest{Path: top, Force: true})
	require.Len(t, w.errors, 1)
	require.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	require.Contains(t, w.errors[0].message, errCheckoutBoundary.Error())
	require.Empty(t, w.responses)
	require.DirExists(t, top)
	require.True(t, localBranchExists(t, repo, "topic"))
	contents, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	require.Equal(t, "keep", string(contents))
}
