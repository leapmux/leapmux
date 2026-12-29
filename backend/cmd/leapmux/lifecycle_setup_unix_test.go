//go:build !windows

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli/clitest"
)

func TestUpPrintsOneSetupInvitationAfterSuccessfulStart(t *testing.T) {
	f := clitest.NewSetupTerminal(t)
	for i := range 2 {
		root := mustCanonicalDir(t, t.TempDir())
		runners := testCLIRunners(t)
		runners.modes.controller = nativeRecorderController(&nativeStartRecorder{t: t, accessURL: "http://127.0.0.1:4330"})
		code, text := f.Run(t, func() int {
			return runCLI(f.Context, []string{"up", "--data-dir", root, "--startup", "login", "--yes"}, f.Terminal, f.Terminal, f.Terminal, runners)
		})

		require.Equal(t, 0, code, text)
		if i == 0 {
			assert.Contains(t, text, "Run leapmux setup")
		} else {
			assert.NotContains(t, text, "Run leapmux setup")
		}
	}
	won, err := f.Host.PresentCLISuggestion(f.Context, func() error { return nil })
	require.NoError(t, err)
	assert.False(t, won)
}
