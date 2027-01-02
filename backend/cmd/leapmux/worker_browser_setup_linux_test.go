package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/browser"
)

func TestProfileSteps(t *testing.T) {
	t.Parallel()
	const marker = "# Managed by LeapMux. Put your changes in local/leapmux-browser."
	profile := browser.BrowserProfile{Path: "/etc/apparmor.d/leapmux-browser", Policy: marker + "\nexample user's policy\n"}
	initial, err := profileSteps(profile, nil)
	require.NoError(t, err)
	require.Len(t, initial, 2)
	require.Contains(t, initial[0].command(), `user'\''s`)
	require.Equal(t, profile.Policy, initial[0].input)
	require.Equal(t, []string{"/usr/sbin/apparmor_parser", "-r", "-K", profile.Path}, initial[1].args)
	existing, err := profileSteps(profile, []byte(profile.Policy))
	require.NoError(t, err)
	require.Equal(t, initial[1:], existing)
	for _, foreign := range []string{"", "local changes", marker + " extra\n", "# Other\n" + marker + "\n"} {
		steps, err := profileSteps(profile, []byte(foreign))
		require.Error(t, err)
		require.Empty(t, steps)
	}
	updated, err := profileSteps(profile, []byte(marker+"\nolder policy\n"))
	require.NoError(t, err)
	require.Equal(t, initial, updated)
}

// Exercise the exact pipe used by setup, without sudo or any system files.
func TestBrowserProfileUpgradeFromStdin(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/usr/bin/install"); os.IsNotExist(err) {
		t.Skip("no system install command")
	}
	const marker = "# Managed by LeapMux. Put your changes in local/leapmux-browser.\n"
	p := browser.BrowserProfile{Path: filepath.Join(t.TempDir(), "profile"), Policy: marker + "new\n"}
	old := []byte(marker + "old\n")
	require.NoError(t, os.WriteFile(p.Path, old, 0o644))
	steps, err := profileSteps(p, old)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	write := steps[0]
	cmd := exec.CommandContext(t.Context(), write.args[0], write.args[1:]...)
	cmd.Stdin = strings.NewReader(write.input)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	got, err := os.ReadFile(p.Path)
	require.NoError(t, err)
	require.Equal(t, p.Policy, string(got))
}

func TestBrowserPackageNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"libgtk-3-0t64", "libstdc++6", "libnss3", "libgcc-s1"} {
		require.True(t, packageName.MatchString(name))
	}
	for _, name := range []string{"--force-yes", "a", "libx;id", "pkg-", "-y", "lib+/bad", "pkg=1.0", "pkg+", "pkg\n"} {
		require.False(t, packageName.MatchString(name))
	}
}
