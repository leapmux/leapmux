//go:build !windows

package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/agentenv"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scrubNonInteractiveEnv(t *testing.T) {
	t.Helper()
	t.Setenv(cli.NoPromptEnv, "")
	t.Setenv(controlenv.TabTypeVariable, "")
	t.Setenv("CI", "")
	for _, key := range agentenv.HarnessDetectionMarkers {
		t.Setenv(key, "")
	}
}

func runSetupPTY(t *testing.T, f setupCLIFixture, input string, args ...string) (int, string) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	require.NoError(t, err)
	defer func() { _ = ptmx.Close() }()

	// Drain master concurrently so TTY writes never block on PTY buffer fullness.
	var captured bytes.Buffer
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		_, _ = io.Copy(&captured, ptmx)
	}()

	_, err = io.WriteString(ptmx, input)
	require.NoError(t, err)

	ctx := cli.WithLocalSetupHost(t.Context(), f.host())
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), args, tty, tty, tty)
	_ = tty.Close()
	<-drainDone
	return code, captured.String()
}

func TestSetupCLI_InteractivePTYAcceptAndDecline(t *testing.T) {
	scrubNonInteractiveEnv(t)
	f := newSetupFixture(t)
	skillMD := filepath.Join(f.home, ".agents", "skills", "leapmux", "SKILL.md")
	leapmuxBin := filepath.Join(f.commandDir, "leapmux")

	// 1. Declining interactive setup exits cleanly with zero disk mutation and no Hub prompt.
	code, out := runSetupPTY(t, f, "n\n", "setup")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both on? [Y/n]")
	assert.Contains(t, out, "Cancelled.")
	assert.NotContains(t, strings.ToLower(out), "hub url")
	assert.NoFileExists(t, skillMD)
	assert.NoFileExists(t, leapmuxBin)

	// 2. Accepting interactive setup with default Enter ("\n") installs both capabilities.
	code, out = runSetupPTY(t, f, "\n", "setup")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both on? [Y/n]")
	assert.FileExists(t, skillMD)
	assert.FileExists(t, leapmuxBin)

	// 3. Declining interactive setup --off with default Enter ("\n") leaves everything intact.
	code, out = runSetupPTY(t, f, "\n", "setup", "--off")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both off? [y/N]")
	assert.Contains(t, out, "Cancelled.")
	assert.FileExists(t, skillMD)
	assert.FileExists(t, leapmuxBin)

	// 4. Accepting interactive setup --off with "y\n" removes both capabilities.
	code, out = runSetupPTY(t, f, "y\n", "setup", "--off")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both off? [y/N]")
	assert.NoFileExists(t, skillMD)
	assert.NoFileExists(t, leapmuxBin)

	// Verify no ambient file leaked in home.
	_, err := os.Stat(skillMD)
	assert.ErrorIs(t, err, os.ErrNotExist)
}
