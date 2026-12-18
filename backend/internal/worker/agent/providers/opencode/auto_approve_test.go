package opencode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestStartRefusesAnInvalidAutoApprove(t *testing.T) {
	t.Parallel()
	_, err := Start(t.Context(), agent.Options{AgentID: "opencode-invalid", Options: map[string]string{contracts.OpenCodeNativeOptionAutoApprove: "yes"}}, agent.NewProviderServices(&agenttest.Sink{}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auto-approve")
}

func TestRegistrationServesAutoApprove(t *testing.T) {
	t.Parallel()
	group := optionids.GroupByID(Registration().OptionGroups, contracts.OpenCodeNativeOptionAutoApprove)
	assert.Same(t, AutoApproveGroup, group)
	assert.Equal(t, "false", group.GetDefaultValue())
	assert.True(t, group.GetMutable())
	assert.NotNil(t, optionids.GroupByID(Registration().OptionGroups, "primaryAgent"), "the member keeps its own groups")
}
