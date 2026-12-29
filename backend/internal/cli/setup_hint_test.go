//go:build !windows

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"testing"

	"github.com/creack/pty"
	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSuggestSetupClaimsOnlyForInteractiveSuccess(t *testing.T) {
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	ClearNonInteractiveEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	makeInv := func() *Invocation {
		cmd := &cobra.Command{Use: "up"}
		AddOutputFlags(cmd)
		cmd.Flags().AddFlagSet(cmd.PersistentFlags())
		return &Invocation{Context: t.Context(), Stdin: slave, Command: cmd, Printer: &Printer{Out: slave, Err: slave}}
	}
	for _, tc := range []struct {
		name   string
		change func(*Invocation)
	}{
		{"redirected input", func(i *Invocation) { i.Stdin = bytes.NewReader(nil) }},
		{"redirected output", func(i *Invocation) { i.Printer.Out = io.Discard }},
		{"redirected error", func(i *Invocation) { i.Printer.Err = io.Discard }},
		{"explicit text", func(i *Invocation) { require.NoError(t, i.Command.Flags().Set("format", "text")) }},
		{"JSON", func(i *Invocation) { i.Printer.Format = FormatJSON }},
		{"quiet", func(i *Invocation) { i.Printer.Format = FormatQuiet }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := makeInv()
			tc.change(inv)
			suggestSetup(inv, func(context.Context, func() error) (bool, error) {
				t.Fatal("suppressed hint consumed the invitation")
				return false, nil
			})
		})
	}
	for _, tc := range []struct {
		key   string
		value string
	}{
		{"CI", "1"},
		{"LEAPMUX_CONTROL_SOCK", "1"},
		{"LEAPMUX_CONTROL_NO_PROMPT", "1"},
		{"LEAPMUX_CONTROL_TAB_TYPE", "agent"},
		{"CLAUDECODE", "1"},
		{"ANTIGRAVITY_AGENT", "1"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			suggestSetup(makeInv(), func(context.Context, func() error) (bool, error) {
				t.Fatal("environment suppressed the invitation")
				return false, nil
			})
		})
	}
	calls := 0
	suggestSetup(makeInv(), func(context.Context, func() error) (bool, error) { calls++; return false, errors.New("inspect failed") })
	suggestSetup(makeInv(), func(_ context.Context, deliver func() error) (bool, error) { calls++; return true, deliver() })
	assert.Equal(t, 2, calls)

	var buf [512]byte
	n, err := master.Read(buf[:])
	require.NoError(t, err)
	assert.Contains(t, string(buf[:n]), "Run leapmux setup")

}

func TestSuggestSetupPreservesTheInvitationWhenTheTerminalWriteFails(t *testing.T) {
	ClearNonInteractiveEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	readOnly, err := os.Open(slave.Name())
	require.NoError(t, err)
	t.Cleanup(func() { _ = readOnly.Close() })
	_, err = readOnly.WriteString("fixture")
	require.Error(t, err)

	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	source := filepath.Join(home, "fixture-cli")
	testutil.WriteExecutable(t, source, "#!/bin/sh\nexit 0\n")
	host := devtools.New(devtools.Config{
		CommandSource: source,
		Account: func(context.Context) (devtools.Account, error) {
			return devtoolstest.WithDefaultDataRoot(devtools.Account{ID: "fixture", Home: home, InstallationID: "suggestion-write"}), nil
		},
		Getenv: func(string) string { return "" },
	})
	cmd := &cobra.Command{Use: "up"}
	AddOutputFlags(cmd)
	cmd.Flags().AddFlagSet(cmd.PersistentFlags())
	inv := &Invocation{
		Context: WithLocalSetupHost(t.Context(), host), Stdin: slave, Command: cmd,
		Printer: &Printer{Out: slave, Err: readOnly},
	}
	require.True(t, SetupInteractive(inv))
	SuggestSetup(inv)
	// Because writing to readOnly failed, the suggestion must NOT have been consumed yet.
	inv.Printer.Err = slave
	SuggestSetup(inv)
	var buf [512]byte
	n, err := master.Read(buf[:])
	require.NoError(t, err)
	assert.Contains(t, string(buf[:n]), "Run leapmux setup to set up the CLI, shell completion, and Agent Skills.")

	// Now the suggestion has been consumed and PresentCLISuggestion must return false.
	claimed, err := host.PresentCLISuggestion(t.Context(), func() error { return nil })
	require.NoError(t, err)
	assert.False(t, claimed)
}
