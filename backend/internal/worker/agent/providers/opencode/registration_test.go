package opencode

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/stretchr/testify/assert"
)

func TestOpenCodeRegisteredSecondaryFallback(t *testing.T) {
	t.Parallel()
	acptest.AssertSecondaryFallback(t, acp.SecondaryFallbackFrom(opencodeStaticOptionGroups, acp.ModeChannelPrimaryAgent), fallbackOpenCodePrimaryAgents(),
		Registration().OptionGroups, opencodeStaticOptionGroups)
	registered := Registration()
	assert.Equal(t, "LEAPMUX_OPENCODE_DEFAULT_MODEL", registered.EnvModelKey)
	assert.Equal(t, "LEAPMUX_OPENCODE_DEFAULT_EFFORT", registered.EnvEffortKey)
}
