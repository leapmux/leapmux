package developertools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNushellStartupLoaderPreservesUnicodeInDiscoveredAndConfirmedPaths(t *testing.T) {
	nu, err := exec.LookPath("nu")
	if err != nil {
		t.Skip("requires the native Nushell parser")
	}
	h, account := newTestHost(t)
	account.LoginShell = nu
	path := filepath.Join(account.Home, "conf\u200biguration", "config.nu")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "leapmux-completion.nu"),
		[]byte("export def fixture-command [] { 'expected fixture output' }\n"), 0o600))
	h.probeProfile = func(context.Context, Account, *shelldiscoveryProfileProbe) string { return path }
	for _, confirmed := range []bool{false, true} {
		p := resolveShellProfile(account, h.config.Getenv, nu, nu)
		if confirmed {
			p.useConfirmedProfile(&pb.SetupInteractiveProfile{AbsolutePath: path})
		} else {
			h.discoverRuntimeProfile(t.Context(), account, &p)
		}
		require.True(t, p.installation.ProfileResolved)
		edit, err := editStartupProfile(nil, p, "", false, false)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, edit.content, 0o600))
		cmd := exec.CommandContext(t.Context(), nu, "--no-config-file", "--commands", "source "+quoteNuFixture(path)+"; fixture-command")
		out, err := cmd.CombinedOutput()
		assert.NoError(t, err, "confirmed=%v: %s", confirmed, out)
		assert.Contains(t, string(out), "expected fixture output")
	}
}

// The outer source uses a raw fixture path. The generated use inside the
// file is the literal under test.
func quoteNuFixture(path string) string { return "r#'" + path + "'#" }
