package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

func testPreLaunchRegistry(t *testing.T) *Registry {
	t.Helper()
	noopStart := func(context.Context, Options, ProviderServices) (Agent, error) { return nil, nil }
	reg, err := NewRegistry(
		Registration{
			Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Plugin:        ProviderDefaults{},
			Start:         noopStart,
			Locator:       launch.Binaries("claude"),
			ManagesEffort: true,
			DefaultModels: []*ModelInfo{
				{
					Id:          "opus",
					DisplayName: "Opus",
					IsDefault:   true,
					SupportedEfforts: []*EffortInfo{
						{Id: "low", Name: "Low"},
						{Id: "medium", Name: "Medium"},
						{Id: "high", Name: "High"},
					},
				},
				{
					Id:          "haiku",
					DisplayName: "Haiku",
				},
			},
			ModelSubGroups: EffortSubGroups,
			OptionGroups: []*leapmuxv1.AvailableOptionGroup{
				{
					Id:           OptionIDPermissionMode,
					Label:        "Permission Mode",
					DefaultValue: "default",
					Mutable:      true,
					Options: []*leapmuxv1.AvailableOption{
						{Id: "default", Name: "Default"},
						{Id: "plan", Name: "Plan"},
						{Id: "bypass", Name: "Bypass"},
					},
				},
				{
					Id:             "startup_mirror",
					Label:          "Startup Mirror",
					DefaultValue:   "fixed",
					Mutable:        false,
					ReadOnlyReason: "Set at startup only",
					Options: []*leapmuxv1.AvailableOption{
						{Id: "fixed", Name: "Fixed"},
					},
				},
			},
		},
		Registration{
			Provider:       leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
			Plugin:         ProviderDefaults{},
			Start:          noopStart,
			Locator:        launch.Binaries("copilot"),
			ManagesEffort:  true,
			DefaultModels:  nil,
			ModelSubGroups: EffortSubGroups,
			OptionGroups: []*leapmuxv1.AvailableOptionGroup{
				{
					Id:           "thread_mode",
					Label:        "Thread Mode",
					DefaultValue: "smart",
					Mutable:      true,
					Options: []*leapmuxv1.AvailableOption{
						{Id: "smart", Name: "Smart"},
						{Id: "rush", Name: "Rush"},
					},
				},
			},
		},
	)
	require.NoError(t, err)
	return reg
}

func TestPreLaunchOptionGroups(t *testing.T) {
	t.Parallel()
	reg := testPreLaunchRegistry(t)

	t.Run("static fallback when cached is nil", func(t *testing.T) {
		t.Parallel()
		groups := reg.PreLaunchOptionGroups(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, nil, "opus")
		modelGroup := optionids.GroupByID(groups, OptionIDModel)
		require.NotNil(t, modelGroup)
		assert.Equal(t, "opus", modelGroup.GetDefaultValue())
		assert.Empty(t, modelGroup.GetCurrentValue())
		assert.Empty(t, modelGroup.GetObservedValue())

		effortGroup := optionids.GroupByID(groups, OptionIDEffort)
		require.NotNil(t, effortGroup)
		assert.Empty(t, effortGroup.GetCurrentValue())
		assert.Empty(t, effortGroup.GetObservedValue())
	})

	t.Run("rebuilds model-dependent sub-groups from cached Haiku for Opus default", func(t *testing.T) {
		t.Parallel()
		cached := []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           OptionIDModel,
				Label:        "Model",
				CurrentValue: "haiku",
				DefaultValue: "opus",
				Mutable:      true,
				Options: []*leapmuxv1.AvailableOption{
					{
						Id:   "opus",
						Name: "Opus",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{
							{
								Id:            OptionIDEffort,
								Label:         "Effort",
								CurrentValue:  "high",
								ObservedValue: "medium",
								Mutable:       true,
								Options: []*leapmuxv1.AvailableOption{
									{Id: "low", Name: "Low"},
									{Id: "high", Name: "High"},
								},
							},
						},
					},
					{Id: "haiku", Name: "Haiku"},
				},
			},
			{
				Id:           "output_style",
				Label:        "Output Style",
				CurrentValue: "concise",
				Mutable:      true,
				Options: []*leapmuxv1.AvailableOption{
					{Id: "concise", Name: "Concise"},
				},
			},
		}
		snapshot := proto.Clone(cached[0]).(*leapmuxv1.AvailableOptionGroup)

		groups := reg.PreLaunchOptionGroups(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, cached, "opus")
		modelGroup := optionids.GroupByID(groups, OptionIDModel)
		require.NotNil(t, modelGroup)
		assert.Empty(t, modelGroup.GetCurrentValue())
		assert.Empty(t, modelGroup.GetObservedValue())

		effortGroup := optionids.GroupByID(groups, OptionIDEffort)
		require.NotNil(t, effortGroup, "effort sub-group must be rebuilt for opus")
		assert.Empty(t, effortGroup.GetCurrentValue())
		assert.Empty(t, effortGroup.GetObservedValue())

		styleGroup := optionids.GroupByID(groups, "output_style")
		require.NotNil(t, styleGroup, "dynamic model-independent groups must survive rebuild")
		assert.Empty(t, styleGroup.GetCurrentValue())

		assert.True(t, proto.Equal(snapshot, cached[0]), "input cached slice must not be mutated")
	})

	t.Run("rebuilds effort sub-groups for dynamic ManagesEffort provider with empty defaultModel", func(t *testing.T) {
		t.Parallel()
		cached := []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           OptionIDModel,
				Label:        "Model",
				CurrentValue: "gpt-mini",
				DefaultValue: "gpt-pro",
				Mutable:      true,
				Options: []*leapmuxv1.AvailableOption{
					{
						Id:   "gpt-pro",
						Name: "GPT Pro",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{
							{
								Id:            OptionIDEffort,
								Label:         "Effort",
								ObservedValue: "high",
								Mutable:       true,
								Options: []*leapmuxv1.AvailableOption{
									{Id: "medium", Name: "Medium"},
									{Id: "high", Name: "High"},
								},
							},
						},
					},
					{Id: "gpt-mini", Name: "GPT Mini"},
				},
			},
		}

		groups := reg.PreLaunchOptionGroups(leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, cached, "")
		effortGroup := optionids.GroupByID(groups, OptionIDEffort)
		require.NotNil(t, effortGroup, "cached default model's effort sub-group must be rebuilt when defaultModel is empty")
		assert.Empty(t, effortGroup.GetCurrentValue())
		assert.Empty(t, effortGroup.GetObservedValue())
	})

	t.Run("restores static options and mutability when a mutable group was persisted locked", func(t *testing.T) {
		t.Parallel()
		cached := []*leapmuxv1.AvailableOptionGroup{
			{
				Id:             OptionIDPermissionMode,
				Label:          "Permission Mode",
				CurrentValue:   "bypass",
				DefaultValue:   "bypass",
				Mutable:        false,
				ReadOnlyReason: "Locked mid-session",
				Options: []*leapmuxv1.AvailableOption{
					{Id: "bypass", Name: "Bypass"},
				},
			},
			{
				Id:             "startup_mirror",
				Label:          "Startup Mirror",
				CurrentValue:   "fixed",
				DefaultValue:   "fixed",
				Mutable:        false,
				ReadOnlyReason: "Stale reason",
				Options: []*leapmuxv1.AvailableOption{
					{Id: "fixed", Name: "Fixed"},
				},
			},
		}

		groups := reg.PreLaunchOptionGroups(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, cached, "opus")
		perm := optionids.GroupByID(groups, OptionIDPermissionMode)
		require.NotNil(t, perm)
		assert.True(t, perm.GetMutable())
		assert.Empty(t, perm.GetReadOnlyReason())
		assert.Equal(t, "default", perm.GetDefaultValue())
		assert.Len(t, perm.GetOptions(), 3)
		assert.Empty(t, perm.GetCurrentValue())

		mirror := optionids.GroupByID(groups, "startup_mirror")
		require.NotNil(t, mirror)
		assert.False(t, mirror.GetMutable())
		assert.Equal(t, "Set at startup only", mirror.GetReadOnlyReason())
	})

	t.Run("preserves live-enriched options when cached group is already mutable", func(t *testing.T) {
		t.Parallel()
		cached := []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           OptionIDPermissionMode,
				Label:        "Permission Mode",
				CurrentValue: "plan",
				DefaultValue: "default",
				Mutable:      true,
				Options: []*leapmuxv1.AvailableOption{
					{Id: "default", Name: "Default"},
					{Id: "plan", Name: "Plan"},
					{Id: "bypass", Name: "Bypass"},
					{Id: "auto", Name: "Auto"},
				},
			},
		}

		groups := reg.PreLaunchOptionGroups(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, cached, "opus")
		perm := optionids.GroupByID(groups, OptionIDPermissionMode)
		require.NotNil(t, perm)
		assert.True(t, perm.GetMutable())
		assert.Len(t, perm.GetOptions(), 4, "live-enriched options must be preserved for mutable cached groups")
		assert.Empty(t, perm.GetCurrentValue())
	})

	t.Run("returns nil for unknown provider", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, reg.PreLaunchOptionGroups(leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil, ""))
	})
}
