//go:build setup_e2e

package service

import (
	"context"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRestartFixturePrompt(t *testing.T) {
	t.Setenv(restartPromptTitle, "selected")
	calls := 0
	ask := func(_ context.Context, p agent.StartupPrompt) (bool, error) {
		calls++
		assert.Equal(t, "Continue", p.ConfirmLabel)
		return false, nil
	}
	require.NoError(t, restartFixturePrompt(t.Context(), "other", ask))
	assert.Zero(t, calls)
	require.ErrorContains(t, restartFixturePrompt(t.Context(), "selected", ask), "declined")
	assert.Equal(t, 1, calls)
}
