package devtools

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resolvedAccount returns the account as h resolves it, with its data root.
func resolvedAccount(t *testing.T, h *Host) Account {
	t.Helper()
	a, err := h.resolveAccount(t.Context())
	require.NoError(t, err)
	return a
}

// The developer tools state, the shell init scripts, and the Windows command
// directory sit in the LeapMux data root of the account, which follows
// XDG_DATA_HOME as each mode does.
func TestResolveAccountFillsTheDataRoot(t *testing.T) {
	home := t.TempDir()
	account := Account{ID: "u", Name: "u", Home: home, InstallationID: "inst", LocalData: filepath.Join(home, "localdata")}
	source := func(context.Context) (Account, error) { return account, nil }

	t.Run("the default data root", func(t *testing.T) {
		a := resolvedAccount(t, New(Config{Account: source, Getenv: func(string) string { return "" }}))
		want := filepath.Join(home, ".local", "share", "leapmux")
		if runtime.GOOS == "windows" {
			want = filepath.Join(home, "localdata", "LeapMux")
		}
		assert.Equal(t, want, a.DataRoot)
		assert.Equal(t, filepath.Join(want, "devtools", "inst"), a.stateRoot())
		assert.Equal(t, filepath.Join(want, "shell"), managedShellDir(a))
	})
	t.Run("XDG_DATA_HOME", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows keeps LocalData for developer tools")
		}
		xdg := t.TempDir()
		getenv := func(name string) string {
			if name == "XDG_DATA_HOME" {
				return xdg
			}
			return ""
		}
		a := resolvedAccount(t, New(Config{Account: source, Getenv: getenv}))
		assert.Equal(t, filepath.Join(xdg, "leapmux"), a.DataRoot)
		assert.Equal(t, filepath.Join(xdg, "leapmux", "devtools", "inst"), a.stateRoot())
	})
	t.Run("a data root that the source gives", func(t *testing.T) {
		given := account
		given.DataRoot = filepath.Join(home, "given")
		a := resolvedAccount(t, New(Config{Account: func(context.Context) (Account, error) { return given, nil }, Getenv: func(string) string { return "" }}))
		assert.Equal(t, filepath.Join(home, "given"), a.DataRoot)
	})
	t.Run("a relative data root", func(t *testing.T) {
		given := account
		given.DataRoot = "relative"
		_, err := New(Config{Account: func(context.Context) (Account, error) { return given, nil }}).resolveAccount(t.Context())
		assert.ErrorIs(t, err, errInvalidAccount)
	})
}
