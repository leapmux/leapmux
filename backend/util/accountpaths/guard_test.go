package accountpaths

import (
	"os/user"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInTestBinary(t *testing.T) {
	t.Parallel()
	assert.True(t, InTestBinary())
}

func TestAccountStateRoot(t *testing.T) {
	t.Parallel()
	assert.Equal(t, filepath.Join("/home/u", ".local", "state", "leapmux"), accountStateRoot("linux", "/home/u"))
	assert.Equal(t, `C:\Users\u\AppData\Local\leapmux\state`, accountStateRoot("windows", `C:\Users\u`))
}

// useAccountState gives the test the environment of a login of the OS account.
func useAccountState(t *testing.T) {
	t.Helper()
	account, err := user.Current()
	require.NoError(t, err)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", account.HomeDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", account.HomeDir)
		t.Setenv("LOCALAPPDATA", filepath.Join(account.HomeDir, "AppData", "Local"))
	}
}

func TestATestCannotUseTheStateOfTheAccount(t *testing.T) {
	useAccountState(t)
	require.True(t, UsesAccountState())
	dataDir := t.TempDir()
	assert.Panics(t, func() { _, _ = StateDirForDataDir(dataDir) })
}

func TestATestCanUseAStateRootOfItsOwn(t *testing.T) {
	useAccountState(t)
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	assert.False(t, UsesAccountState())
	dir, err := StateDirForDataDir(t.TempDir())
	require.NoError(t, err)
	assert.True(t, pathInside(state, dir), "%s must be inside %s", dir, state)
}

func TestATestCanUseAHomeOfItsOwn(t *testing.T) {
	useAccountState(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	}
	assert.False(t, UsesAccountState())
	dir, err := StateDirForDataDir(t.TempDir())
	require.NoError(t, err)
	assert.True(t, pathInside(home, dir), "%s must be inside %s", dir, home)
}

func pathInside(base, target string) bool {
	_, ok := strictRelativeSubpath(base, target)
	return ok
}
