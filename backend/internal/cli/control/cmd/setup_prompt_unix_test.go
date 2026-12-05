//go:build !windows

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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

func TestSetupTerminalRejectsSkillRootChoicesWhileSkillsAreOff(t *testing.T) {
	fixture := newSetupFixture(t)
	require.NoError(t, os.Mkdir(filepath.Join(fixture.home, ".claude"), 0o700))

	terminal := clitest.NewSetupTerminal(t)
	host := developertools.New(fixture.config)
	ctx := cli.WithLocalSetupHost(terminal.Context, host)
	status, err := host.Inspect(ctx, nil)
	require.NoError(t, err)
	numbers := make(map[string]int)
	for _, option := range status.Options {
		key := setupKeyName(option.Key)
		if option.Applicable && numbers[key] == 0 {
			numbers[key] = len(numbers) + 1
		}
		if option.Key.GetTool() == pb.SetupTool_SETUP_TOOL_SKILLS {
			require.False(t, optionValue(option))
		}
	}
	root, group, agents := numbers["target claude"], numbers["tool skills"], numbers["target agents"]
	require.Positive(t, root)
	require.Positive(t, group)
	require.Positive(t, agents)
	run := func(input string) (int, string) {
		t.Helper()
		terminal.Enter(t, input+"\n")
		return terminal.Run(t, func() int {
			return cli.Execute(ctx, NewCommand(), []string{"setup", "--this-computer", "--dry-run"}, terminal.Terminal, terminal.Terminal, terminal.Terminal)
		})
	}
	code, out := run(fmt.Sprintf("+%d", root))
	require.Equal(t, cli.ExitUsage, code, out)
	assert.Contains(t, out, "enable Agent Skills in the same answer")
	code, out = run(fmt.Sprintf("+%d +%d -%d", group, root, agents))
	require.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, filepath.Join(fixture.home, ".claude", "skills", "leapmux", "SKILL.md"))
}
