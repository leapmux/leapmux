//go:build !windows

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupTerminalChooserRequiresConfirmationAfterReview(t *testing.T) {
	f := clitest.NewSetupTerminal(t)
	for _, answer := range []string{"no", "yes"} {
		f.Enter(t, "\n"+answer+"\n")
		code, out := f.Run(t, func() int {
			return cli.Execute(f.Context, NewCommand(), []string{"setup", "--this-computer"}, f.Terminal, f.Terminal, f.Terminal)
		})
		require.Equal(t, cli.ExitOK, code, out)
		assert.Contains(t, out, "[x] Command-line tools")
		assert.Contains(t, out, "Apply the reviewed changes?")
		records, err := f.Host.ListOutgoing(f.Context, "local")
		require.NoError(t, err)
		if answer == "no" {
			assert.Empty(t, records)
		} else {
			require.Len(t, records, 1)
			assert.Equal(t, "admitted", records[0].Destinations[0].Admission)
		}
	}
}

func TestSetupTerminalDisclosesBackupBeforeConfirmation(t *testing.T) {
	terminal := clitest.NewSetupTerminal(t)
	fixture := newSetupFixture(t)
	fixture.useCompletionShell("zsh")
	profile := filepath.Join(fixture.home, ".zshrc")
	original := []byte("compinit\n")
	require.NoError(t, os.WriteFile(profile, original, 0o600))
	host := developertools.New(fixture.config)
	ctx := cli.WithLocalSetupHost(terminal.Context, host)
	terminal.Enter(t, "no\n")
	code, out := terminal.Run(t, func() int {
		args := []string{"setup", "--this-computer", "--completion", "--shell", "zsh"}
		return cli.Execute(ctx, NewCommand(), args, terminal.Terminal, terminal.Terminal, terminal.Terminal)
	})
	require.Equal(t, cli.ExitOK, code, out)
	disclosure := strings.Index(out, "Setup will back up the original file.")
	prompt := strings.Index(out, "Apply the reviewed changes?")
	require.GreaterOrEqual(t, disclosure, 0, out)
	require.Greater(t, prompt, disclosure, out)
	assert.Equal(t, 1, strings.Count(out, "Setup will back up the original file."), out)
	content, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, original, content)
	records, err := host.ListOutgoing(ctx, "local")
	require.NoError(t, err)
	assert.Empty(t, records)
}
