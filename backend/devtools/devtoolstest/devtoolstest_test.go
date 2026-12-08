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
	// The variable of the machine does not move the data root of a fixture.
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := WithDefaultDataRoot(devtools.Account{ID: "id", Home: home, InstallationID: "installation", LocalData: filepath.Join(home, "localdata")})
	want := filepath.Join(home, ".local", "share", "leapmux")
	if runtime.GOOS == "windows" {
		want = filepath.Join(home, "localdata", "LeapMux")
	}
	assert.Equal(t, want, a.DataRoot)
	assert.Equal(t, home, a.Home, "the other fields stay as given")
}
