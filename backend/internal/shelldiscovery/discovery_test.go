package shelldiscovery

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestDetectDefaultShell(t *testing.T) {
	shell := detectDefaultShell()
	assert.NotEmpty(t, shell, "detectDefaultShell should return a non-empty string")
	assert.True(t, filepath.IsAbs(shell), "detectDefaultShell should return an absolute path, got %q", shell)
}

func TestResolveShellEnv_Empty(t *testing.T) {
	t.Setenv("TEST_SHELL_ENV", "")
	assert.Equal(t, "", resolveShellEnv("TEST_SHELL_ENV"))
}

func TestResolveShellEnv_BareNameNotFound(t *testing.T) {
	t.Setenv("TEST_SHELL_ENV", "nonexistent-shell-xyz")
	assert.Equal(t, "", resolveShellEnv("TEST_SHELL_ENV"))
}

func TestDiscoverIncludesOnlyInstalledShells(t *testing.T) {
	dir := t.TempDir()
	name := func(base string) string {
		if runtime.GOOS == "windows" {
			base += ".exe"
		}
		return filepath.Join(dir, base)
	}
	missing := name("missing")
	assert.Empty(t, discover(missing, []string{dir, "."}, nil).Paths)
	testutil.WriteExecutable(t, name("pwsh"), "shell fixture")
	testutil.WriteExecutable(t, name("nu"), "shell fixture")
	testutil.WriteExecutable(t, name("unlisted"), "shell fixture")
	inventory := discover(missing, []string{dir}, []string{name("unlisted"), name("nu")})
	assert.Empty(t, inventory.Default)
	assert.ElementsMatch(t, []string{name("pwsh"), name("nu"), name("unlisted")}, inventory.Paths)
	other := discover(name("nu"), []string{dir}, nil)
	assert.Equal(t, name("nu"), other.Default)
	assert.Equal(t, other.Default, other.Paths[0])
}
