package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

func TestRegistry_BelongsToPermissions(t *testing.T) {
	t.Parallel()
	noopStart := func(context.Context, Options, ProviderServices) (Agent, error) { return nil, nil }
	const (
		codex    = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		pi       = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
		claude   = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		deepseek = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS
	)
	reg, err := NewRegistry(
		Registration{
			Provider: codex,
			Plugin:   ProviderDefaults{},
			Start:    noopStart,
			Locator:  launch.Binaries("codex"),
			OptionGroups: []*leapmuxv1.AvailableOptionGroup{
				{Id: OptionIDPermissionMode, Options: []*leapmuxv1.AvailableOption{{Id: "approve-for-me"}, {Id: "never"}}},
				{Id: "permission_profile", Options: []*leapmuxv1.AvailableOption{{Id: "workspace-write"}, {Id: "full-access"}}},
				{Id: "service_tier", Options: []*leapmuxv1.AvailableOption{{Id: "fast"}}},
			},
			PermissionPresets: PermissionPresets{
				PermissionPresetSmart:  {OptionIDPermissionMode: "approve-for-me", "permission_profile": "workspace-write"},
				PermissionPresetBypass: {OptionIDPermissionMode: "never", "permission_profile": "full-access"},
			},
		},
		Registration{
			Provider: deepseek,
			Plugin:   ProviderDefaults{},
			Start:    noopStart,
			Locator:  launch.Binaries("deepseek"),
			OptionGroups: []*leapmuxv1.AvailableOptionGroup{
				{Id: OptionIDPermissionMode, Options: []*leapmuxv1.AvailableOption{{Id: "act"}, {Id: "plan"}}},
				{Id: "permissions", Options: []*leapmuxv1.AvailableOption{{Id: "ask"}, {Id: "allow"}}},
			},
			PermissionPresets: PermissionPresets{
				PermissionPresetSmart:  {"permissions": "ask"},
				PermissionPresetBypass: {"permissions": "allow"},
			},
		},
		Registration{
			Provider: pi,
			Plugin:   ProviderDefaults{},
			Start:    noopStart,
			Locator:  launch.Binaries("pi"),
		},
	)
	require.NoError(t, err)

	assert.True(t, reg.BelongsToPermissions(codex, OptionIDPermissionMode))
	assert.True(t, reg.BelongsToPermissions(codex, "permission_profile"))
	assert.False(t, reg.BelongsToPermissions(codex, "service_tier"))
	assert.False(t, reg.BelongsToPermissions(codex, OptionIDModel))
	assert.Equal(t, OptionIDPermissionMode, reg.PrimaryPermissionOption(codex))

	assert.False(t, reg.BelongsToPermissions(deepseek, OptionIDPermissionMode), "DeepSeek permissionMode is Act/Plan, not permissions")
	assert.True(t, reg.BelongsToPermissions(deepseek, "permissions"))
	assert.Equal(t, "permissions", reg.PrimaryPermissionOption(deepseek))

	assert.True(t, reg.BelongsToPermissions(pi, OptionIDPermissionMode))
	assert.False(t, reg.BelongsToPermissions(pi, "permission_profile"))
	assert.True(t, reg.BelongsToPermissions(claude, OptionIDPermissionMode))
	assert.False(t, reg.BelongsToPermissions(claude, "permission_profile"))
}
