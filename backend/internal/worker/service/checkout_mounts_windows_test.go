package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestContainmentMountBoundary(t *testing.T) {
	t.Parallel()
	const attrs = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DIRECTORY
	require.NoError(t, checkReparseDirectory(attrs, windows.IO_REPARSE_TAG_SYMLINK))
	require.Error(t, checkReparseDirectory(attrs, 0))
	require.Error(t, checkReparseDirectory(attrs, windows.IO_REPARSE_TAG_MOUNT_POINT))
	top, other := t.TempDir(), t.TempDir()
	if err := os.Symlink(other, filepath.Join(top, "symlink")); err == nil {
		safe, err := observeWorktreeContainment(t.Context(), top, nil, []string{})
		require.NoError(t, err)
		require.NoError(t, safe.blocked)
	}
	junction := filepath.Join(top, "junction")
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", junction, other).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	require.NoError(t, os.Mkdir(filepath.Join(other, ".git"), 0700))
	observation, err := observeWorktreeContainment(t.Context(), top, nil, []string{})
	require.NoError(t, err)
	require.Error(t, observation.blocked)
	require.Empty(t, observation.nestedGitPaths)
	require.DirExists(t, other)
}
