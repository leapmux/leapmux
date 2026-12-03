//go:build windows

package shellwrap

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsShellPathReadsAccount(t *testing.T) {
	t.Parallel()
	_, err := readWindowsAccountPath()
	require.NoError(t, err)
}

func TestWindowsShellPathPreservesTheRestOfTheEnvironment(t *testing.T) {
	t.Parallel()
	saved := []string{"C:\\Old"}
	refresher := newWindowsPathRefresh(func() ([]string, error) { return saved, nil })
	saved = []string{"C:\\New;Tools"}
	original := []string{"USERPROFILE=C:\\Test", "PaTh=C:\\Launcher;C:\\Old"}
	cmd := exec.CommandContext(t.Context(), "unused")
	cmd.Env = original
	require.NoError(t, refresher.apply(cmd))

	path, present := windowsEnvironmentPath(cmd.Environ())
	require.True(t, present)
	assert.Equal(t, "C:\\Launcher;\"C:\\New;Tools\"", path)
	assert.Contains(t, cmd.Environ(), "USERPROFILE=C:\\Test")
	assert.Equal(t, []string{"USERPROFILE=C:\\Test", "PaTh=C:\\Launcher;C:\\Old"}, original)
}

func TestWindowsShellPathKeepsExplicitEnvironmentWithoutPath(t *testing.T) {
	t.Parallel()
	saved := []string{"C:\\Old"}
	refresher := newWindowsPathRefresh(func() ([]string, error) { return saved, nil })
	saved = []string{"C:\\New"}
	cmd := exec.CommandContext(t.Context(), "unused")
	cmd.Env = []string{}
	require.NoError(t, refresher.apply(cmd))
	_, present := windowsEnvironmentPath(cmd.Env)
	assert.False(t, present)
}

func TestPreparedWindowsShellResolvesTheRefreshedPath(t *testing.T) {
	oldDir, newDir := t.TempDir(), t.TempDir()
	const name = "leapmux-test-shell.exe"
	testutil.WriteExecutable(t, filepath.Join(oldDir, name), "old")
	testutil.WriteExecutable(t, filepath.Join(newDir, name), "new")
	t.Setenv("PATH", oldDir+";"+os.Getenv("PATH"))
	cmd := &exec.Cmd{Env: []string{"Path=" + newDir}}

	path, err := ResolvePreparedShell(cmd, name)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(newDir, name), path)

	cmd.Env = []string{"Path=" + t.TempDir()}
	_, err = ResolvePreparedShell(cmd, name)
	require.ErrorIs(t, err, exec.ErrNotFound)
}
