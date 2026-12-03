//go:build !windows

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"

	"testing"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSuggestSetupClaimsOnlyForInteractiveSuccess(t *testing.T) {
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	for _, variable := range []string{"CI", "LEAPMUX_CONTROL_SOCK", "LEAPMUX_CONTROL_NO_PROMPT"} {
		t.Setenv(variable, "")
	}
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
			suggestSetup(inv, func(context.Context) (bool, error) {
				t.Fatal("suppressed hint consumed the invitation")
				return false, nil
			})
		})
	}
	for _, key := range []string{"CI", "LEAPMUX_CONTROL_SOCK", "LEAPMUX_CONTROL_NO_PROMPT"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "1")
			suggestSetup(makeInv(), func(context.Context) (bool, error) {
				t.Fatal("environment suppressed the invitation")
				return false, nil
			})
		})
	}
	calls := 0
	suggestSetup(makeInv(), func(context.Context) (bool, error) { calls++; return false, errors.New("inspect failed") })
	suggestSetup(makeInv(), func(context.Context) (bool, error) { calls++; return true, nil })
	assert.Equal(t, 2, calls)

	var buf [512]byte
	n, err := master.Read(buf[:])
	require.NoError(t, err)
	assert.Contains(t, string(buf[:n]), "Run leapmux setup")

}
