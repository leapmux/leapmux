package locallisten

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/accountpaths"
)

func TestDefaultHubSocketPath(t *testing.T) {
	runRoot := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runRoot)
	t.Setenv(accountpaths.RuntimeDirEnv, "")

	assert.Equal(t, "hub.sock", HubSocketName)
	assert.Equal(t, "hub.sock", DefaultHubSocketPath(""))
	dataDir := filepath.Join(t.TempDir(), "hub")
	want := filepath.Join(accountpaths.RuntimeDirForDataDir(dataDir), "hub.sock")
	assert.Equal(t, want, DefaultHubSocketPath(dataDir))
	assert.Equal(t, filepath.Join(runRoot, "leapmux"), filepath.Dir(filepath.Dir(want)))
}

func TestDefaultHubAddress(t *testing.T) {
	if runtime.GOOS == "windows" {
		u, err := user.Current()
		require.NoError(t, err)
		require.NotEmpty(t, u.Uid)

		expected := "npipe:leapmux-hub-" + u.Uid

		addr, err := DefaultHubAddress("")
		require.NoError(t, err)
		assert.Equal(t, expected, addr)
		assert.True(t, IsLocal(addr))

		scheme, target, err := Parse(addr)
		require.NoError(t, err)
		assert.Equal(t, SchemeNpipe, scheme)
		assert.Equal(t, "leapmux-hub-"+u.Uid, target)

		addrWithDir, err := DefaultHubAddress(t.TempDir())
		require.NoError(t, err)
		assert.Equal(t, expected, addrWithDir)
		return
	}

	runRoot := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runRoot)
	t.Setenv(accountpaths.RuntimeDirEnv, "")

	t.Run("valid data directory", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "hub")
		addr, err := DefaultHubAddress(dataDir)
		require.NoError(t, err)
		want := DefaultHubSocketPath(dataDir)
		assert.Equal(t, "unix:"+want, addr)
		assert.True(t, IsLocal(addr))

		scheme, target, err := Parse(addr)
		require.NoError(t, err)
		assert.Equal(t, SchemeUnix, scheme)
		assert.Equal(t, want, target)
	})

	t.Run("trailing separator is normalized", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "hub")
		addr, err := DefaultHubAddress(dataDir + string(filepath.Separator))
		require.NoError(t, err)
		assert.Equal(t, "unix:"+DefaultHubSocketPath(dataDir), addr)
	})

	t.Run("parent segments are cleaned", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "sub"), 0o700))
		unclean := root + string(filepath.Separator) + "sub" + string(filepath.Separator) + ".." + string(filepath.Separator) + "hub"
		addr, err := DefaultHubAddress(unclean)
		require.NoError(t, err)
		assert.Equal(t, "unix:"+DefaultHubSocketPath(filepath.Join(root, "hub")), addr)
	})

	t.Run("empty data directory returns error", func(t *testing.T) {
		addr, err := DefaultHubAddress("")
		require.Error(t, err)
		assert.ErrorContains(t, err, "data directory is required")
		assert.Empty(t, addr)
	})
}
