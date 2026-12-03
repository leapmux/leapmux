//go:build !windows

package cmd

import (
	"testing"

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
