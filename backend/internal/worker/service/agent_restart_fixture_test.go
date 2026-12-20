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
	t.Parallel()
	svc, _, _ := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "restart-prompt", "session")
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET title = 'selected' WHERE id = ?", row.ID)
	require.NoError(t, err)
	asks, launches := 0, 0
	approve := false
	opts := agent.Options{AgentID: row.ID, ConfirmStartupPrompt: func(_ context.Context, prompt agent.StartupPrompt) (bool, error) {
		asks++
		assert.Equal(t, "Continue", prompt.ConfirmLabel)
		return approve, nil
	}}
	start := svc.withRestartPrompt(func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		launches++
		return nil, nil
	}, "selected")
	_, err = start(t.Context(), opts, nil)
	require.NoError(t, err)
	assert.Zero(t, asks)
	claim := svc.AgentStartup.beginManualRestart(row.ID, func() {})
	require.NotNil(t, claim)
	defer svc.AgentStartup.finishEntry(claim)
	_, err = start(t.Context(), opts, nil)
	require.ErrorContains(t, err, "declined")
	assert.Equal(t, 1, launches)
	approve = true
	_, err = start(t.Context(), opts, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, asks)
	assert.Equal(t, 2, launches)
}
