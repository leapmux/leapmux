package accountpathstest

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsePrivateStateMovesTheStateOfTheAccount(t *testing.T) {
	account, err := user.Current()
	require.NoError(t, err)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", account.HomeDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", account.HomeDir)
		t.Setenv("LOCALAPPDATA", filepath.Join(account.HomeDir, "AppData", "Local"))
	}

	restore, err := usePrivateState()
	require.NoError(t, err)
	root := os.Getenv("XDG_STATE_HOME")
	assert.DirExists(t, root)
	canonical, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	assert.Equal(t, canonical, root, "a test compares this path with the paths that LeapMux reports")
	assert.False(t, accountpaths.UsesAccountState())
	stateDir, err := accountpaths.StateDirForDataDir(t.TempDir())
	require.NoError(t, err)
	assert.Contains(t, stateDir, root)

	// A child process runs TestMain again, and must see the state of its parent.
	restoreAgain, err := usePrivateState()
	require.NoError(t, err)
	assert.Equal(t, root, os.Getenv("XDG_STATE_HOME"))
	restoreAgain()
	assert.DirExists(t, root)

	restore()
	assert.NoDirExists(t, root)
	assert.True(t, accountpaths.UsesAccountState())
}

func TestUsePrivateStateKeepsAHomeOfTheTest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	}
	restore, err := usePrivateState()
	require.NoError(t, err)
	defer restore()
	assert.Empty(t, os.Getenv("XDG_STATE_HOME"))
}
