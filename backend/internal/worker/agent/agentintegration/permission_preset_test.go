package agentintegration_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

const presetProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE

// presetRegistration is testRegistration with a permission-mode group that
// lists three modes, a provider option, and two presets: Smart sets the
// permission mode, and Bypass sets the mode and the provider option together.
func presetRegistration() agent.Registration {
	reg := testRegistration(presetProvider)
	reg.OptionGroups = []*leapmuxv1.AvailableOptionGroup{{
		Id: agent.OptionIDPermissionMode,
		Options: []*leapmuxv1.AvailableOption{
			{Id: "default"}, {Id: "auto"}, {Id: "bypass"},
		},
	}}
	reg.AdditionalOptionIDs = []string{"sandbox"}
	reg.PermissionPresets = agent.PermissionPresets{
		agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: "auto"},
		agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: "bypass", "sandbox": "off"},
	}
	return reg
}

func TestNewRegistryRefusesAnUnusablePermissionPreset(t *testing.T) {
	t.Parallel()

	_, err := agent.NewRegistry(presetRegistration())
	require.NoError(t, err)
	fixed := presetRegistration()
	fixed.FixedPermissionModes = true
	_, err = agent.NewRegistry(fixed)
	require.NoError(t, err, "a fixed group that lists each preset mode is valid")

	for name, tc := range map[string]struct {
		mutate func(*agent.Registration)
		reason string
	}{
		"an UNSPECIFIED kind": {
			func(r *agent.Registration) {
				r.PermissionPresets[leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED] = map[string]string{"sandbox": "off"}
			},
			"not a standard preset",
		},
		"a kind outside the enum": {
			func(r *agent.Registration) {
				r.PermissionPresets[leapmuxv1.PermissionPresetKind(99)] = map[string]string{"sandbox": "off"}
			},
			"not a standard preset",
		},
		"a preset that sets nothing": {
			func(r *agent.Registration) { r.PermissionPresets[agent.PermissionPresetSmart] = map[string]string{} },
			"smart permission preset: sets no option",
		},
		"an option that the provider does not carry": {
			func(r *agent.Registration) {
				r.PermissionPresets[agent.PermissionPresetSmart] = map[string]string{"yolo": "true"}
			},
			`smart permission preset: sets "yolo", which the provider does not carry`,
		},
		"an empty value": {
			func(r *agent.Registration) {
				r.PermissionPresets[agent.PermissionPresetSmart] = map[string]string{"sandbox": ""}
			},
			`smart permission preset: sets "sandbox" to an empty value`,
		},
		"a whitespace-only value": {
			func(r *agent.Registration) {
				r.PermissionPresets[agent.PermissionPresetSmart] = map[string]string{"sandbox": " \t"}
			},
			`smart permission preset: sets "sandbox" to an empty value`,
		},
		"a declared blank option ID": {
			func(r *agent.Registration) {
				r.AdditionalOptionIDs = append(r.AdditionalOptionIDs, " \t")
				r.PermissionPresets[agent.PermissionPresetSmart] = map[string]string{" \t": "off"}
			},
			"empty option ID",
		},
		"a fixed permission mode that the group does not list": {
			func(r *agent.Registration) {
				r.FixedPermissionModes = true
				r.PermissionPresets[agent.PermissionPresetBypass] = map[string]string{agent.OptionIDPermissionMode: "yolo"}
			},
			`bypass permission preset: sets "permissionMode" to "yolo", which the static group does not list`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg := presetRegistration()
			tc.mutate(&reg)
			_, err := agent.NewRegistry(reg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.reason)
		})
	}
}

func TestNewRegistryAcceptsADiscoveredPermissionModeWithoutFixedModes(t *testing.T) {
	t.Parallel()
	reg := presetRegistration()
	// An ACP provider discovers its modes, and its static group is only a seed.
	reg.PermissionPresets[agent.PermissionPresetBypass] = map[string]string{agent.OptionIDPermissionMode: "yolo"}
	_, err := agent.NewRegistry(reg)
	require.NoError(t, err)
}

func TestRegistryPermissionPresets(t *testing.T) {
	t.Parallel()
	registry := agenttest.MustNewRegistry(presetRegistration())

	published := registry.PermissionPresets(presetProvider)
	require.Len(t, published, 2)
	assert.Equal(t, agent.PermissionPresetSmart, published[0].GetKind(), "the presets follow the order of their kinds")
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "auto"}, published[0].GetOptions())
	assert.Equal(t, agent.PermissionPresetBypass, published[1].GetKind())
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "bypass", "sandbox": "off"}, published[1].GetOptions())

	published[0].Options[agent.OptionIDPermissionMode] = "changed"
	assert.Equal(t, "auto", registry.PermissionPresets(presetProvider)[0].GetOptions()[agent.OptionIDPermissionMode],
		"a change to a returned preset leaves the Registration as it was")

	assert.Empty(t, registry.PermissionPresets(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), "a provider with no Registration offers nothing")
	none := agenttest.MustNewRegistry(testRegistration(presetProvider))
	assert.Empty(t, none.PermissionPresets(presetProvider), "a provider that states no preset offers nothing")
}

func TestRegistryOwnsItsPermissionPresetMaps(t *testing.T) {
	t.Parallel()

	registration := presetRegistration()
	registry := agenttest.MustNewRegistry(registration)
	registration.PermissionPresets[agent.PermissionPresetSmart][agent.OptionIDPermissionMode] = "changed"
	delete(registration.PermissionPresets, agent.PermissionPresetBypass)

	returned, ok := registry.Registration(presetProvider)
	require.True(t, ok)
	returned.PermissionPresets[agent.PermissionPresetSmart][agent.OptionIDPermissionMode] = "also changed"
	delete(returned.PermissionPresets, agent.PermissionPresetBypass)

	options, err := registry.ApplyPermissionPreset(presetProvider, agent.PermissionPresetSmart, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "auto"}, options)
	assert.Len(t, registry.PermissionPresets(presetProvider), 2)
}

func TestPermissionPresetMatchesRequiresEveryAxis(t *testing.T) {
	t.Parallel()
	read := func(id string) string { return map[string]string{"mode": "on", "profile": "workspace"}[id] }
	assert.False(t, agent.PermissionPresetMatches(nil, read))
	assert.False(t, agent.PermissionPresetMatches(map[string]string{"unknown": ""}, read))
	assert.False(t, agent.PermissionPresetMatches(map[string]string{"mode": "on", "profile": "full"}, read))
	assert.True(t, agent.PermissionPresetMatches(map[string]string{"mode": "on", "profile": "workspace"}, read))
}

func TestRegistryApplyPermissionPreset(t *testing.T) {
	t.Parallel()
	registry := agenttest.MustNewRegistry(presetRegistration())

	t.Run("adds the options of the preset to a new map", func(t *testing.T) {
		t.Parallel()
		options := map[string]string{agent.OptionIDModel: "opus"}
		applied, err := registry.ApplyPermissionPreset(presetProvider, agent.PermissionPresetBypass, options)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{agent.OptionIDModel: "opus", agent.OptionIDPermissionMode: "bypass", "sandbox": "off"}, applied)
		assert.Equal(t, map[string]string{agent.OptionIDModel: "opus"}, options, "the request's own map stays as it was")
	})
	t.Run("accepts nil options", func(t *testing.T) {
		t.Parallel()
		applied, err := registry.ApplyPermissionPreset(presetProvider, agent.PermissionPresetSmart, nil)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "auto"}, applied)
	})
	t.Run("accepts an option that already has the value of the preset", func(t *testing.T) {
		t.Parallel()
		applied, err := registry.ApplyPermissionPreset(presetProvider, agent.PermissionPresetSmart, map[string]string{agent.OptionIDPermissionMode: "auto"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "auto"}, applied)
	})
	t.Run("returns the options unchanged for no preset", func(t *testing.T) {
		t.Parallel()
		options := map[string]string{agent.OptionIDPermissionMode: "default"}
		applied, err := registry.ApplyPermissionPreset(presetProvider, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, options)
		require.NoError(t, err)
		assert.Equal(t, options, applied)
	})
	t.Run("refuses a preset that the provider does not offer", func(t *testing.T) {
		t.Parallel()
		smartless := presetRegistration()
		delete(smartless.PermissionPresets, agent.PermissionPresetSmart)
		_, err := agenttest.MustNewRegistry(smartless).ApplyPermissionPreset(presetProvider, agent.PermissionPresetSmart, nil)
		require.ErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
		assert.Contains(t, err.Error(), "Claude Code offers no smart permission preset")
	})
	t.Run("refuses a kind outside the enum", func(t *testing.T) {
		t.Parallel()
		_, err := registry.ApplyPermissionPreset(presetProvider, leapmuxv1.PermissionPresetKind(99), nil)
		require.ErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
	})
	t.Run("refuses a preset that conflicts with an option of the request", func(t *testing.T) {
		t.Parallel()
		_, err := registry.ApplyPermissionPreset(presetProvider, agent.PermissionPresetBypass, map[string]string{"sandbox": "on"})
		require.ErrorIs(t, err, agent.ErrPermissionPresetConflict)
		assert.Contains(t, err.Error(), `the bypass permission preset sets "sandbox" to "off", and the request sets it to "on"`)
	})
}
