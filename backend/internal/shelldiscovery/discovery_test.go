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
	assert.Empty(t, discover([]string{missing}, []string{dir, "."}, nil).Paths)
	testutil.WriteExecutable(t, name("pwsh"), "shell fixture")
	testutil.WriteExecutable(t, name("nu"), "shell fixture")
	testutil.WriteExecutable(t, name("unlisted"), "shell fixture")
	inventory := discover([]string{missing}, []string{dir}, []string{name("unlisted"), name("nu")})
	assert.Empty(t, inventory.Default)
	assert.ElementsMatch(t, []string{name("pwsh"), name("nu"), name("unlisted")}, inventory.Paths)
	other := discover([]string{name("nu")}, []string{dir}, nil)
	assert.Equal(t, name("nu"), other.Default)
	assert.Equal(t, other.Default, other.Paths[0])
}

func TestDiscoverReadsChangedPATHAndDefaultShell(t *testing.T) {
	first, next := t.TempDir(), t.TempDir()
	fixture := func(dir, name string) string {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		path := filepath.Join(dir, name)
		testutil.WriteExecutable(t, path, "shell fixture")
		return path
	}
	firstShell := fixture(first, "nu")
	nextShell := fixture(next, "elvish")
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "nu")
	t.Setenv("SHELL", "")
	t.Setenv("PATH", first)
	before := Discover()
	assert.Equal(t, firstShell, before.Default)
	assert.Contains(t, before.Paths, firstShell)
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "elvish")
	t.Setenv("PATH", next)
	after := Discover()
	assert.Equal(t, nextShell, after.Default)
	assert.Contains(t, after.Paths, nextShell)
	assert.NotContains(t, after.Paths, firstShell)
}

func TestDiscoverAccountSkipsInvalidShellHints(t *testing.T) {
	dir := t.TempDir()
	name := "bash"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	login := filepath.Join(dir, name)
	testutil.WriteExecutable(t, login, "account shell")
	getenv := map[string]string{"LEAPMUX_DEFAULT_SHELL": filepath.Join(dir, "missing"), "SHELL": "also-missing"}
	inventory := DiscoverAccount(func(key string) string { return getenv[key] }, []string{dir}, login)
	assert.Equal(t, login, inventory.Default)
	assert.Contains(t, inventory.Paths, login)
}
