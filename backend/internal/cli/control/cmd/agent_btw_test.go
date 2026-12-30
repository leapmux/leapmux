package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
)

func TestAgentBtw_ValidatesBeforeConnecting(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct{ question, timeout, want string }{
		{"  ", "90s", "cannot be empty"},
		{"Explain the test.", "2s", "between 5s and 5m"},
		{"Explain the test.", "6m", "between 5s and 5m"},
	} {
		cmd := newAgentBtwCommand()
		require.NoError(t, cmd.Flags().Set("timeout", fixture.timeout))
		_, err := runAgentBtw(&cli.Invocation{Command: cmd, Args: []string{"agent", fixture.question}})
		require.ErrorContains(t, err, fixture.want)
		require.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	}
}
