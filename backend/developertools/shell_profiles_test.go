package developertools

import (
	"os"
	"path/filepath"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInspectUsesInstalledEditionsAndDestinationOverrides(t *testing.T) {
	h, a := newTestHost(t)
	config := filepath.Join(a.Home, "config with spaces")
	h.config.Getenv = func(key string) string {
		if key == "ZDOTDIR" || key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
	paths := []string{"zsh", "fish", "nu", "pwsh", "powershell", "tcsh"}
	for i, name := range paths {
		paths[i] = filepath.Join(a.Home, name)
	}
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: paths, Default: paths[0]} }
	r, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, r.InstalledShells, 5)
	assert.Equal(t, []string{paths[5]}, r.OtherDetectedShells)
	zsh := r.InstalledShells[0]
	assert.True(t, zsh.ProfileResolved)
	assert.True(t, zsh.IsDefault)
	assert.Equal(t, filepath.Join(config, ".zshrc"), zsh.InteractiveProfile)
	for _, profile := range r.InstalledShells[2:] {
		assert.False(t, profile.ProfileResolved)
		assert.Empty(t, profile.InteractiveProfile)
	}
	assert.NotEqual(t, r.InstalledShells[3].ProfileId, r.InstalledShells[4].ProfileId)
	p := resolveShellProfile(a, h.config.Getenv, paths[2], "")
	binding := &leapmuxv1.SetupInteractiveProfile{AbsolutePath: filepath.Join(a.Home, "custom", "config.nu")}
	p.useConfirmedProfile(binding)
	assert.Equal(t, filepath.Dir(binding.AbsolutePath), p.scriptDir)
	assert.True(t, p.installation.ProfileResolved)
}

func TestConfirmCustomProfileRequiresTheSamePhysicalParent(t *testing.T) {
	h, a := newTestHost(t)
	nu := filepath.Join(a.Home, "nu")
	testutil.WriteExecutable(t, nu, "fixture")
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{nu}} }
	dir := filepath.Join(a.Home, "config")
	require.NoError(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "interactive.nu")
	review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
	require.NoError(t, err)
	require.NoError(t, h.ConfirmProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, review))
	assert.NoFileExists(t, path)
	r, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.True(t, r.InstalledShells[0].ProfileResolved)
	require.NoError(t, os.Rename(dir, dir+".old"))
	require.NoError(t, os.Mkdir(dir, 0o700))
	r, err = h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.False(t, r.InstalledShells[0].ProfileResolved)
	assert.ErrorIs(t, h.ConfirmProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, review), ErrReviewChanged)
}

func TestBashDiscoveryReviewsTheEffectiveLoginFile(t *testing.T) {
	h, a := newTestHost(t)
	shell := filepath.Join(a.Home, "bash")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
	}
	login := filepath.Join(a.Home, ".bash_login")
	require.NoError(t, os.WriteFile(login, []byte("export LANG=C\n"), 0o600))
	r, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	var found bool
	for _, p := range r.InstalledShells {
		if p.ProfileScope == "login" {
			found = true
			assert.Equal(t, login, p.InteractiveProfile)
		}
	}
	assert.True(t, found, "a login Bash reads .bash_login before .profile")
	require.NoError(t, os.WriteFile(login, []byte(". \"$HOME/.bashrc\"\n"), 0o600))
	r, err = h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for _, p := range r.InstalledShells {
		if p.ProfileScope == "login" {
			assert.Equal(t, filepath.Join(a.Home, ".bashrc"), p.InteractiveProfile)
		}
	}
}
