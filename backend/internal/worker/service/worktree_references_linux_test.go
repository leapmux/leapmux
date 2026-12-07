package service

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestWorktreeContainmentRejectsAnExternalBindMountAndMatchesItsOwnAliases(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	alias := t.TempDir()
	external := t.TempDir()
	mountPoint := filepath.Join(top, "nested-mount")
	require.NoError(t, os.Mkdir(mountPoint, 0o700))
	mount := func(source, target string) {
		t.Helper()
		err := unix.Mount(source, target, "", unix.MS_BIND, "")
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			t.Skip("the test process cannot create bind mounts")
		}
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, unix.Unmount(target, unix.MNT_DETACH)) })
	}
	mount(top, alias)
	matched, err := observeWorktreeContainment(t.Context(), top, []string{alias}, nil)
	require.NoError(t, err)
	require.NoError(t, matched.blocked)
	require.True(t, matched.matched[alias])

	mount(external, mountPoint)
	observation, err := observeWorktreeContainment(t.Context(), top, nil, []string{})
	require.NoError(t, err)
	require.ErrorContains(t, observation.blocked, "filesystem boundary")
}
