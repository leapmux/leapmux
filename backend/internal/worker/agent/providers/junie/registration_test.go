package junie

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistrationRecognizesBraveMode(t *testing.T) {
	t.Parallel()

	registry, err := agent.NewRegistry(Registration())
	require.NoError(t, err)
	ids := registry.KnownOptionIDs(leapmuxv1.AgentProvider_AGENT_PROVIDER_JUNIE)
	assert.True(t, ids["brave_mode"])
	assert.True(t, ids["permissionMode"])
	assert.False(t, ids["brave-auto"])
	presets := registry.PermissionPresets(leapmuxv1.AgentProvider_AGENT_PROVIDER_JUNIE)
	require.Len(t, presets, 2)
	assert.Equal(t, agent.PermissionPresetSmart, presets[0].GetKind())
	assert.Equal(t, map[string]string{"brave_mode": "brave-auto"}, presets[0].GetOptions())
	assert.Equal(t, agent.PermissionPresetBypass, presets[1].GetKind())
	assert.Equal(t, map[string]string{"brave_mode": "on"}, presets[1].GetOptions())
}

func TestFallbackModesMatchInstalledNativeCatalog(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []*leapmuxv1.AvailableOption{
		{Id: "default", Name: "Default"},
		{Id: "plan", Name: "Plan"},
		{Id: "goal", Name: "Goal"},
	}, fallbackJunieModes())
}
