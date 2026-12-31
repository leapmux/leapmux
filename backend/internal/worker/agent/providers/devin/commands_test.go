package devin

import (
	"context"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDevinCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, devinProvider{})
}

func TestDevinPluginsChangedNotifiesCommandsRefreshed(t *testing.T) {
	t.Parallel()

	var a Agent
	a.ReplaceAvailableCommands([]string{"goal"})
	_, ready, beforeRev := a.LiveCommands(context.Background())
	require.True(t, ready)

	line := providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"_cognition.ai/plugins/changed","params":{}}`))
	assert.True(t, a.handleExtraMethod(line))

	_, _, afterRev := a.LiveCommands(context.Background())
	assert.Greater(t, afterRev, beforeRev)
}
