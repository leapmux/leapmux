package devtoolstest

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/devtools"
)

func TestWithDefaultDataRoot(t *testing.T) {
	home := t.TempDir()
	// The variables of the machine do not move the roots of a fixture.
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	a := WithDefaultDataRoot(devtools.Account{ID: "id", Home: home, InstallationID: "installation", LocalData: filepath.Join(home, "localdata")})
	wantData := filepath.Join(home, ".local", "share", "leapmux")
	wantState := filepath.Join(home, ".local", "state", "leapmux")
	if runtime.GOOS == "windows" {
		wantData = filepath.Join(home, "localdata", "leapmux", "data")
		wantState = filepath.Join(home, "localdata", "leapmux", "state")
	}
	assert.Equal(t, wantData, a.DataRoot)
	assert.Equal(t, wantState, a.StateRoot)
	assert.Equal(t, home, a.Home, "the other fields stay as given")
}
