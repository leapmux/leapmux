package devtools

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resolvedAccount returns the account as h resolves it, with its data and state roots.
func resolvedAccount(t *testing.T, h *Host) Account {
	t.Helper()
	a, err := h.resolveAccount(t.Context())
	require.NoError(t, err)
	return a
}

// The shell init scripts and Windows command directory sit in DataRoot
// (XDG_DATA_HOME), while the developer tools state, lock, and backups sit in
// StateRoot (XDG_STATE_HOME).
func TestResolveAccountFillsTheDataAndStateRoots(t *testing.T) {
	home := t.TempDir()
	account := Account{ID: "u", Name: "u", Home: home, InstallationID: "inst", LocalData: filepath.Join(home, "localdata")}
	source := func(context.Context) (Account, error) { return account, nil }

	t.Run("the default data and state roots", func(t *testing.T) {
		a := resolvedAccount(t, New(Config{Account: source, Getenv: func(string) string { return "" }}))
		wantData := filepath.Join(home, ".local", "share", "leapmux")
		wantState := filepath.Join(home, ".local", "state", "leapmux")
		if runtime.GOOS == "windows" {
			wantData = filepath.Join(home, "localdata", "leapmux", "data")
			wantState = filepath.Join(home, "localdata", "leapmux", "state")
		}
		assert.Equal(t, wantData, a.DataRoot)
		assert.Equal(t, wantState, a.StateRoot)
		assert.Equal(t, filepath.Join(wantState, "devtools", "inst"), a.stateRoot())
		assert.Equal(t, filepath.Join(wantData, "shell"), managedShellDir(a))
	})
	t.Run("XDG_DATA_HOME and XDG_STATE_HOME", func(t *testing.T) {
		xdgData := t.TempDir()
		xdgState := t.TempDir()
		getenv := func(name string) string {
			switch name {
			case "XDG_DATA_HOME":
				return xdgData
			case "XDG_STATE_HOME":
				return xdgState
			default:
				return ""
			}
		}
		a := resolvedAccount(t, New(Config{Account: source, Getenv: getenv}))
		assert.Equal(t, filepath.Join(xdgData, "leapmux"), a.DataRoot)
		assert.Equal(t, filepath.Join(xdgState, "leapmux"), a.StateRoot)
		assert.Equal(t, filepath.Join(xdgState, "leapmux", "devtools", "inst"), a.stateRoot())
		assert.Equal(t, filepath.Join(xdgData, "leapmux", "shell"), managedShellDir(a))
	})
	t.Run("a data and state root that the source gives", func(t *testing.T) {
		given := account
		given.DataRoot = filepath.Join(home, "given-data")
		given.StateRoot = filepath.Join(home, "given-state")
		a := resolvedAccount(t, New(Config{Account: func(context.Context) (Account, error) { return given, nil }, Getenv: func(string) string { return "" }}))
		assert.Equal(t, filepath.Join(home, "given-data"), a.DataRoot)
		assert.Equal(t, filepath.Join(home, "given-state"), a.StateRoot)
	})
	t.Run("a relative data root", func(t *testing.T) {
		given := account
		given.DataRoot = "relative"
		_, err := New(Config{Account: func(context.Context) (Account, error) { return given, nil }}).resolveAccount(t.Context())
		assert.ErrorIs(t, err, errInvalidAccount)
	})
	t.Run("a relative state root", func(t *testing.T) {
		given := account
		given.StateRoot = "relative"
		_, err := New(Config{Account: func(context.Context) (Account, error) { return given, nil }}).resolveAccount(t.Context())
		assert.ErrorIs(t, err, errInvalidAccount)
	})
}
