package zcode

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// zcodeApplySettings folds a settings JSON document into an agent, the way every
// state-changing RPC reply and every session-scope patch does.
func zcodeApplySettings(t *testing.T, a *Agent, settingsJSON string) {
	t.Helper()
	var snap zcodeSettingsSnapshot
	require.NoError(t, json.Unmarshal([]byte(settingsJSON), &snap))
	a.Mu.Lock()
	a.applySettingsSnapshotLocked(&snap)
	a.Mu.Unlock()
}

// --- the mode axis ---

// `auto` is in the app-server's own enumeration and is NOT implemented in the
// shipped build: every tool call under it is denied. Offering it would give the user
// a mode in which nothing works.
func TestZCodeStaticOptionGroups_ModeListExcludesAuto(t *testing.T) {
	t.Parallel()

	group := optionids.GroupByID(
		Registration().OptionGroups, agent.OptionIDPermissionMode)
	require.NotNil(t, group)
	assert.Equal(t, ModeLabel, group.GetLabel())
	assert.Equal(t, contracts.ZCodeDefaultMode, group.GetDefaultValue())
	assert.True(t, group.GetMutable())

	ids := []string{}
	for _, option := range group.GetOptions() {
		ids = append(ids, option.GetId())
		assert.NotEmpty(t, option.GetName(), "every mode needs a display name")
		assert.NotEmpty(t, option.GetDescription(), "every mode needs a description")
	}
	assert.Equal(t, []string{contracts.ZCodeModePlan, contracts.ZCodeModeBuild, contracts.ZCodeModeEdit, contracts.ZCodeModeYolo}, ids)
	assert.NotContains(t, ids, "auto")
}

// The model list is deliberately empty before an agent runs: every ZCode model comes
// from the user's own configuration, so a hardcoded entry would name a model a given
// installation does not have.
func TestZCodeFallbackModels_IsEmpty(t *testing.T) {
	t.Parallel()

	assert.Empty(t, zcodeFallbackModels)
}

// --- the settings snapshot ---

func TestApplySettingsSnapshot_ReadsTheAuthoritativeCurrentFields(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	zcodeApplySettings(t, a, `{
      "appliedProviderRevision": "rev-1",
      "mode": {"current": "plan"},
      "model": {"current": {"providerId": "builtin:zai", "modelId": "GLM-5.3"}},
      "thoughtLevel": {"enabled": true, "current": "high", "defaultLevel": "low",
                       "available": [{"value":"low","label":"Low"},{"value":"high","label":"High"}]}
    }`)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeModePlan, a.mode)
	assert.Equal(t, "builtin:zai/GLM-5.3", a.model)
	assert.Equal(t, "high", a.thoughtLevel)

	ids := agenttest.OptionIDs(a.observedThoughtLevels)
	assert.Equal(t, []string{"high", "low"}, ids,
		"without a declared model default, Auto is omitted and concrete levels sort strongest first")
}

func TestApplySettingsSnapshot_BuildsTheCurrentProtocolModelCatalog(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.Mu.Lock()
	a.account = &zcodeAccountState{}
	a.Mu.Unlock()
	zcodeApplySettings(t, a, `{
      "model": {
        "current": {"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3"},
        "available": [
          {
            "ref":{"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3"},
            "label":"GLM-5.3", "providerLabel":"Z.AI Individual Coding Plan",
            "contextWindow":200000,
            "reasoning":{"levels":[{"value":"low","label":"low"},{"value":"max","label":"max"}],"defaultLevel":"max"},
            "properties":{"inputFormat":{"supportsText":true,"supportsImage":false,"supportsVideo":false,"supportsAudio":false,"supportsPdf":false}}
          },
          {
            "ref":{"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3-Flash"},
            "label":"GLM-5.3 Flash", "providerLabel":"Z.AI Individual Coding Plan",
            "contextWindow":128000,
            "properties":{"inputFormat":{"supportsText":true,"supportsImage":true,"supportsVideo":true,"supportsAudio":false,"supportsPdf":false}}
          }
        ]
      },
      "thoughtLevel":{"enabled":true,"current":"max","available":[{"value":"low"},{"value":"max"}]}
    }`)

	models, current, effort := a.zcodeModelsForUI()
	require.Len(t, models, 2)
	assert.Equal(t, "account:zai-individual-coding-plan/GLM-5.3", current)
	assert.Empty(t, effort, "the level that the session runs is no selection")
	assert.Equal(t, "max", optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort).GetObservedValue())
	assert.Equal(t, "GLM-5.3 (Z.AI Individual Coding Plan)", models[0].DisplayName)
	assert.Equal(t, []string{agent.EffortAuto, "max", "low"}, agenttest.OptionIDs(models[0].SupportedEfforts))
	assert.Equal(t, int64(200000), models[0].ContextWindow)

	a.Mu.Lock()
	resolved, ok := a.resolveZCodeModelIDLocked("account:zai-individual-coding-plan/GLM-5.3-Flash")
	flashModalities := a.liveModels["account:zai-individual-coding-plan/GLM-5.3-Flash"].modalities
	a.Mu.Unlock()
	assert.True(t, ok)
	assert.Equal(t, "account:zai-individual-coding-plan/GLM-5.3-Flash", resolved)
	assert.Contains(t, flashModalities, zcodeModalityImage)

	// A setModel response can narrow `available` to the selected model. It must not
	// erase the sibling that the create snapshot already offered.
	zcodeApplySettings(t, a, `{
      "model": {
        "current": {"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3"},
        "available": [{
          "ref":{"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3"},
          "label":"GLM-5.3", "providerLabel":"Z.AI Individual Coding Plan",
          "properties":{"inputFormat":{"supportsText":true,"supportsImage":false,"supportsVideo":false,"supportsAudio":false,"supportsPdf":false}}
        }]
      }
    }`)
	models, _, _ = a.zcodeModelsForUI()
	assert.Len(t, models, 2)
}

func TestApplySettingsSnapshot_DeduplicatesOneLiveModelRecord(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	zcodeApplySettings(t, a, `{
      "model": {
        "current": {"providerId":"account:acme","modelId":"ACME-1"},
        "available": [
          {
            "ref":{"providerId":"account:acme","modelId":"ACME-1"},
            "label":"Stale label",
            "properties":{"inputFormat":{"supportsText":true,"supportsImage":false}}
          },
          {
            "ref":{"providerId":"account:acme","modelId":"ACME-1"},
            "label":"Current label",
            "properties":{"inputFormat":{"supportsText":true,"supportsImage":true}}
          }
        ]
      }
    }`)

	models, _, _ := a.zcodeModelsForUI()
	require.Len(t, models, 1)
	assert.Equal(t, "Current label", models[0].DisplayName)
	a.Mu.Lock()
	modalities := a.liveModels["account:acme/ACME-1"].modalities
	a.Mu.Unlock()
	assert.Contains(t, modalities, zcodeModalityImage)
}

// The two lists of levels are built in two places -- the configured catalog
// (zcodeModelInfo) and this snapshot -- and the second REPLACES the first for the
// running model. Ordered differently, the menu would reorder itself the moment
// the agent reported its first snapshot, under a user reading it.
func TestApplySettingsSnapshot_OrdersTheLevelsLikeTheConfiguredCatalog(t *testing.T) {
	t.Parallel()

	catalog := zcodeTestCatalog(t, `{
      "provider": {"builtin:zai": {"kind": "openai", "options": {"apiKey": "k"},
        "models": {"GLM-5.3": {"reasoning": {"enabled": true, "variants": ["low", "max", "high"]}}}}}
    }`)
	require.Len(t, catalog.Models, 1)
	fromConfig := []string{}
	for _, level := range catalog.Models[0].SupportedEfforts {
		fromConfig = append(fromConfig, level.GetId())
	}

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	// The app-server reports the levels in the model's own configured order, which
	// is exactly the order that states no ladder.
	zcodeApplySettings(t, a, `{
      "thoughtLevel": {"enabled": true, "current": "high",
                       "available": [{"value":"low"},{"value":"max"},{"value":"high"}]}
    }`)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	fromSnapshot := agenttest.OptionIDs(a.observedThoughtLevels)
	assert.Equal(t, []string{"max", "high", "low"}, fromSnapshot)
	assert.Equal(t, fromConfig, fromSnapshot, "the live list must not reorder the menu")
}

// A patch carries only the axes that changed. An absent axis must leave the agent's
// value alone, which is why every axis is a pointer.
func TestApplySettingsSnapshot_APartialPatchLeavesTheOtherAxesAlone(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.Mu.Lock()
	a.model, a.thoughtLevel, a.mode = "p/m", "high", contracts.ZCodeModeBuild
	a.Mu.Unlock()

	zcodeApplySettings(t, a, `{"mode": {"current": "yolo"}}`)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeModeYolo, a.mode)
	assert.Equal(t, "p/m", a.model, "an absent model axis must not clear the model")
	assert.Equal(t, "high", a.thoughtLevel)
}

func TestApplySettingsSnapshot_EmptyCurrentValuesAreNotApplied(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.Mu.Lock()
	a.model, a.mode = "p/m", contracts.ZCodeModeEdit
	a.Mu.Unlock()

	zcodeApplySettings(t, a, `{"mode": {"current": ""}, "model": {"current": {"providerId": "", "modelId": ""}}}`)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeModeEdit, a.mode)
	assert.Equal(t, "p/m", a.model)
}

// `lastUsed` fills an UNSET model only. It is the app-server's record of a previous
// session, so it must never override a model the running session pinned.
func TestApplySettingsSnapshot_LastUsedFillsOnlyAnUnsetModel(t *testing.T) {
	t.Parallel()

	t.Run("unset model takes lastUsed", func(t *testing.T) {
		t.Parallel()
		a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
		zcodeApplySettings(t, a, `{"model": {"lastUsed": {"providerId": "p", "modelId": "m"}}}`)
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Equal(t, "p/m", a.model)
	})

	t.Run("a pinned model ignores lastUsed", func(t *testing.T) {
		t.Parallel()
		a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
		a.Mu.Lock()
		a.model = "pinned/model"
		a.Mu.Unlock()
		zcodeApplySettings(t, a, `{"model": {"lastUsed": {"providerId": "p", "modelId": "m"}}}`)
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Equal(t, "pinned/model", a.model)
	})

	t.Run("current wins over lastUsed", func(t *testing.T) {
		t.Parallel()
		a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
		zcodeApplySettings(t, a, `{"model": {
          "current": {"providerId": "now", "modelId": "m"},
          "lastUsed": {"providerId": "then", "modelId": "m"}}}`)
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Equal(t, "now/m", a.model)
	})
}

// A model that offers no thought level hides the axis instead of offering an Auto option
// that sends nothing. No level runs, so the agent reports none. Auto is a choice, and
// nobody chose it here.
func TestApplySettingsSnapshot_AModelWithNoThoughtLevelsReportsNoLevel(t *testing.T) {
	t.Parallel()

	for name, settings := range map[string]string{
		"disabled":       `{"thoughtLevel": {"enabled": false, "available": [{"value":"low"}]}}`,
		"empty list":     `{"thoughtLevel": {"enabled": true, "available": []}}`,
		"blank values":   `{"thoughtLevel": {"enabled": true, "available": [{"value":""}]}}`,
		"no list at all": `{"thoughtLevel": {"enabled": true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
			a.Mu.Lock()
			a.thoughtLevel = "high"
			a.Mu.Unlock()

			zcodeApplySettings(t, a, settings)

			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.Empty(t, a.thoughtLevel)
			assert.Empty(t, a.thoughtLevelAxisLocked())
			assert.NotNil(t, a.observedThoughtLevels, "non-nil empty slice overrides any catalog levels")
			assert.Empty(t, a.observedThoughtLevels)
		})
	}
}

// A level set for a DIFFERENT model, which this one does not offer, must not be
// reported: claiming the old one would be a lie about the next turn. The snapshot
// states no current level, so the agent reports none. Auto is a choice, and nobody
// chose it here.
func TestApplySettingsSnapshot_ALevelTheNewModelDoesNotOfferReportsNoLevel(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.Mu.Lock()
	a.thoughtLevel = "max"
	a.Mu.Unlock()

	zcodeApplySettings(t, a, `{"thoughtLevel": {"enabled": true, "defaultLevel": "low",
      "available": [{"value":"low"},{"value":"high"}]}}`)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Empty(t, a.thoughtLevel)
	assert.Empty(t, a.thoughtLevelAxisLocked())
}

// A level the new model DOES offer survives, and the app-server's own `current` wins
// over it when stated.
func TestApplySettingsSnapshot_CurrentLevelWinsAndAnOfferedLevelSurvives(t *testing.T) {
	t.Parallel()

	t.Run("current is authoritative", func(t *testing.T) {
		t.Parallel()
		a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
		a.Mu.Lock()
		a.thoughtLevel = "low"
		a.Mu.Unlock()
		zcodeApplySettings(t, a, `{"thoughtLevel": {"enabled": true, "current": "high",
          "available": [{"value":"low"},{"value":"high"}]}}`)
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Equal(t, "high", a.thoughtLevel, "the observed value overrides the requested one")
	})

	t.Run("an offered level survives an absent current", func(t *testing.T) {
		t.Parallel()
		a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
		a.Mu.Lock()
		a.thoughtLevel = "low"
		a.Mu.Unlock()
		zcodeApplySettings(t, a, `{"thoughtLevel": {"enabled": true,
          "available": [{"value":"low"},{"value":"high"}]}}`)
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Equal(t, "low", a.thoughtLevel)
	})

	t.Run("a held auto survives a current level", func(t *testing.T) {
		t.Parallel()
		a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
		a.Mu.Lock()
		a.setThoughtLevelAxisLocked(agent.EffortAuto)
		a.Mu.Unlock()
		zcodeApplySettings(t, a, `{"thoughtLevel": {"enabled": true, "current": "low", "available": [{"value":"low"}]}}`)
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Equal(t, agent.EffortAuto, a.thoughtLevelAxisLocked())
		assert.Equal(t, "low", a.thoughtLevel, "the snapshot states the level that the session runs")
	})
}

func TestApplySettingsSnapshot_NilIsANoop(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.Mu.Lock()
	a.applySettingsSnapshotLocked(nil)
	mode := a.mode
	a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeDefaultMode, mode)
}

// --- the option groups ---

func TestZCodeOptionGroups_ExposesModelThoughtLevelAndMode(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
	a.Mu.Lock()
	a.model, a.mode = "builtin:zai/GLM-5.3", contracts.ZCodeModePlan
	a.setThoughtLevelAxisLocked("high")
	a.Mu.Unlock()

	groups := a.OptionGroups()

	modelGroup := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, modelGroup)
	modelIDs := agenttest.OptionIDs(modelGroup.GetOptions())
	assert.Contains(t, modelIDs, "builtin:zai/GLM-5.3")
	assert.Contains(t, modelIDs, "acme/acme-1")
	assert.Equal(t, "builtin:zai/GLM-5.3", modelGroup.GetCurrentValue())

	effortGroup := optionids.GroupByID(groups, agent.OptionIDEffort)
	require.NotNil(t, effortGroup)
	assert.Equal(t, ThoughtLevelLabel, effortGroup.GetLabel(),
		"the app-server calls it a thought level, not a generic effort")
	assert.Equal(t, "high", effortGroup.GetCurrentValue())

	modeGroup := optionids.GroupByID(groups, agent.OptionIDPermissionMode)
	require.NotNil(t, modeGroup)
	assert.Equal(t, contracts.ZCodeModePlan, modeGroup.GetCurrentValue())
}

// The configured variants are the base list because they cover every model; the live
// `thoughtLevel.available` covers only the running model and is authoritative for it.
// The default stays the one that the configuration declares.
func TestZCodeModelsForUI_OverridesOnlyTheCurrentModelsEfforts(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
	a.Mu.Lock()
	a.model = "builtin:zai/GLM-5.3"
	a.observedThoughtLevels = []*agent.EffortInfo{zcodeAutoEffort, {Id: "turbo", Name: "Turbo"}}
	a.Mu.Unlock()

	models, current, _ := a.zcodeModelsForUI()
	assert.Equal(t, "builtin:zai/GLM-5.3", current)

	byID := map[string]*agent.ModelInfo{}
	for _, m := range models {
		byID[m.GetId()] = m
	}

	live := byID["builtin:zai/GLM-5.3"]
	require.NotNil(t, live)
	liveIDs := agenttest.OptionIDs(live.SupportedEfforts)
	assert.Equal(t, []string{agent.EffortAuto, "turbo"}, liveIDs)
	assert.Equal(t, agent.FindAvailableModel(a.catalog.Models, "builtin:zai/GLM-5.3").DefaultEffort, live.DefaultEffort,
		"the live levels replace the list, never the declared default")

	other := byID["acme/acme-1"]
	require.NotNil(t, other)
	assert.Empty(t, other.SupportedEfforts, "another model keeps its own configured list")

	// The override must be a COPY: the catalog entry is shared with every other
	// reader, and mutating it would leak one model's live levels into the static
	// fallback the picker shows before an agent runs.
	for _, m := range a.catalog.Models {
		if m.GetId() == "builtin:zai/GLM-5.3" {
			ids := agenttest.OptionIDs(m.SupportedEfforts)
			assert.Equal(t, []string{agent.EffortAuto, "max", "high", "low"}, ids,
				"the shared catalog entry must not be mutated")
		}
	}
}

// The default of the effort group is the default that the model declares: the
// reasoning.defaultLevel of the model list. The snapshot's thoughtLevel.defaultLevel
// restates the level that the session runs, so it is not the model's default, and a
// model that declares none has no default. Auto is a choice, never a default.
func TestZCodeOptionGroups_TheEffortDefaultIsTheModelsDeclaredDefault(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		snapshotDefault string
		want            string
	}{
		"the snapshot restates the running level": {snapshotDefault: "low", want: "high"},
		"the snapshot states no default":          {want: "high"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := zcodeAgentOnTheWideModel(t, "low")
			zcodeApplySettings(t, a, fmt.Sprintf(`{"thoughtLevel":{"enabled":true,"current":"low","defaultLevel":%q,
              "available":[{"value":"low"},{"value":"high"},{"value":"max"}]}}`, test.snapshotDefault))

			group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, group)
			assert.Equal(t, test.want, group.GetDefaultValue())
		})
	}

	t.Run("a model with no thought levels hides the effort group", func(t *testing.T) {
		t.Parallel()
		a, _ := zcodeAgentOnTheWideModel(t, "low")
		zcodeApplySettings(t, a, `{"thoughtLevel":{"enabled":false}}`)

		group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
		assert.Nil(t, group)
	})
}

func TestZCodeModelsForUI_WithNoObservedLevelsReturnsTheCatalogUnchanged(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
	a.Mu.Lock()
	a.model = "builtin:zai/GLM-5.3"
	a.Mu.Unlock()

	models, _, _ := a.zcodeModelsForUI()
	assert.Len(t, models, len(a.catalog.Models))
}

// --- state.updated ---

// The settings axes sit at the TOP LEVEL of a session-scope patch. A wrapper struct
// silently matched nothing and dropped every mid-turn mode switch.
func TestHandleZCodeStateUpdated_SessionPatchAppliesTopLevelAxes(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.Mu.Lock()
	a.recordPlanRequestLocked(contracts.ZCodeModeBuild)
	a.Mu.Unlock()
	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "mode_changed", `{"mode":{"current":"yolo"}}`))

	a.Mu.Lock()
	mode := a.mode
	a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeModeYolo, mode)
	require.Equal(t, 1, sink.SettingsRefreshCount(),
		"a setting the AGENT changed must reach the picker, or a restart loses it")
	assert.Equal(t, contracts.ZCodeModeYolo, sink.LastSettingsRefresh().PermissionMode)
}

// The workspace scope patches `modelCatalog`, whose keys the settings struct does not
// read. Applying it as settings would read an all-absent snapshot.
func TestHandleZCodeStateUpdated_NonSessionScopeIsNotSettings(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeWorkspace, "catalog_changed", `{"mode":{"current":"yolo"}}`))

	a.Mu.Lock()
	mode := a.mode
	a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeDefaultMode, mode)
	assert.Equal(t, 0, sink.SettingsRefreshCount())
	assert.False(t, zcodeCatalogRefreshActive(a), "a workspace patch without modelCatalog schedules no refresh")
}

// A workspace patch that carries `modelCatalog` schedules the registry-plus-catalog
// refresh. Its own data never folds into session settings or the event watermark.
func TestHandleZCodeStateUpdated_WorkspaceModelCatalogPatchRefreshesTheCatalog(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	a.Mu.Lock()
	a.model, a.thoughtLevel, a.mode, a.modeObserved, a.lastSeq = "personal:p/A", "high", "edit", true, int64(7)
	a.Mu.Unlock()

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeWorkspace, "catalog_changed",
		`{"modelCatalog":{"revision":2},"mode":{"current":"yolo"},"runtime":{"eventSeq":42},"model":{"current":{"providerId":"personal:p","modelId":"B"}}}`))
	zcodeAnswerRegistryRefresh(t, a, stdin, 1)
	assert.Zero(t, sink.SettingsRefreshCount(), "the workspace patch must not publish session settings")
	zcodeAnswerCatalogResume(t, a, stdin, 1, `[{"ref":{"providerId":"personal:p","modelId":"A"}}]`)
	require.Eventually(t, func() bool {
		return !zcodeCatalogRefreshActive(a)
	}, 30*time.Second, time.Millisecond)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "edit", a.mode, "workspace data is no session setting")
	assert.Equal(t, "high", a.thoughtLevel, "workspace data is no session setting")
	assert.Equal(t, "personal:p/A", a.model, "workspace data is no session setting")
	assert.Equal(t, int64(7), a.lastSeq, "a workspace patch moves no event watermark")
	assert.Equal(t, 1, sink.SettingsRefreshCount(), "the completed catalog refresh must publish once")
}

// A burst of workspace patches requests exactly one following pass: the refresh
// runs beside the read loop, and the coalescer keeps one pass per burst.
func TestHandleZCodeStateUpdated_WorkspaceModelCatalogPatchesCoalesce(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.Sink{}), stdin)

	// The three patches land while the first pass waits for its registry answer.
	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeWorkspace, "catalog_changed", `{"modelCatalog":{"revision":2}}`))
	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeWorkspace, "catalog_changed", `{"modelCatalog":{"revision":3}}`))
	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeWorkspace, "catalog_changed", `{"modelCatalog":{"revision":4}}`))
	zcodeAnswerRegistryRefresh(t, a, stdin, 1)
	zcodeAnswerCatalogResume(t, a, stdin, 1, `[]`)
	zcodeAnswerRegistryRefresh(t, a, stdin, 2)
	zcodeAnswerCatalogResume(t, a, stdin, 2, `[]`)
	assert.Eventually(t, func() bool {
		return !zcodeCatalogRefreshActive(a)
	}, 30*time.Second, time.Millisecond)
	assert.Len(t, stdin.RequestsFor(MethodProviderRefreshRegistry), 2,
		"three patches during one pass request exactly one following pass")
}

// A patch that changed only `status` must not persist a settings refresh: an all-nil
// snapshot compares equal, and the write would be pointless.
func TestHandleZCodeStateUpdated_StatusOnlyPatchPersistsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "prompt_started", `{"status":"running"}`))

	assert.Equal(t, 0, sink.SettingsRefreshCount())
}

// A patch that restates the value the agent already has changed nothing, so it must
// not persist either.
func TestHandleZCodeStateUpdated_UnchangedAxesPersistNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.Mu.Lock()
	a.mode = contracts.ZCodeModePlan
	a.Mu.Unlock()

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "mode_changed", `{"mode":{"current":"plan"}}`))

	assert.Equal(t, 0, sink.SettingsRefreshCount())
}

// The shipped build sends `runtime` only in the session/read reply, but reading it
// here costs nothing and keeps a build that starts sending it working unchanged.
func TestHandleZCodeStateUpdated_RuntimeInAPatchIsApplied(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "runtime",
		`{"runtime":{"contextUsage":{"used":1234,"size":200000,"cost":{"amount":0.5,"currency":"USD"}}}}`))

	info := sink.LastSessionInfo()
	usage, ok := info["context_usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(1234), usage["context_tokens"])
	assert.InDelta(t, 0.5, info["total_cost_usd"], 1e-9)
}

func TestHandleZCodeStateUpdated_MalformedAndEmptyPayloadsAreSurvivable(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	for _, line := range []string{
		`{"method":"state.updated"}`,
		`{"method":"state.updated","params":{}}`,
		`{"method":"state.updated","params":{"scope":"session"}}`,
		`{"method":"state.updated","params":{"scope":"session","patch":null}}`,
		`{"method":"state.updated","params":{"scope":"session","patch":"not an object"}}`,
		`{"method":"state.updated","params":{"scope":"session","patch":[1,2]}}`,
	} {
		a.HandleOutput([]byte(line))
	}

	assert.Equal(t, 0, sink.SettingsRefreshCount())
	a.Mu.Lock()
	mode := a.mode
	a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeDefaultMode, mode)
}

func TestZCodeStatePatchBody_HasSettings(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		`{"status":"running"}`:               false,
		`{}`:                                 false,
		`{"runtime":{"eventSeq":3}}`:         false,
		`{"mode":{"current":"plan"}}`:        true,
		`{"model":{"current":{}}}`:           true,
		`{"thoughtLevel":{"enabled":false}}`: true,
	}
	for patch, want := range cases {
		var body zcodeStatePatchBody
		require.NoError(t, json.Unmarshal([]byte(patch), &body))
		assert.Equalf(t, want, body.hasSettings(), "patch %s", patch)
	}
}

// --- the setters' guards ---

func TestZCodeSetters_RefuseWithoutASession(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
	a.Mu.Lock()
	a.sessionID = ""
	a.Mu.Unlock()

	_, modelErr := a.applyZCodeModel("builtin:zai/GLM-5.3", a.thoughtLevel, 0)
	assert.ErrorIs(t, modelErr, errNoZCodeSession)
	assert.ErrorIs(t, a.applyZCodeThoughtLevel("high", 0), errNoZCodeSession)
	assert.ErrorIs(t, a.applyZCodeMode(contracts.ZCodeModePlan, 0), errNoZCodeSession)
}

// A model the catalog does not hold is refused BEFORE any RPC, so a typo does not
// reach the app-server as a request it would answer with a schema error.
func TestApplyZCodeModel_RefusesAnUnknownModelWithoutAnRPC(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)

	_, err := a.applyZCodeModel("nope", a.thoughtLevel, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nope", "the message must name the id, because the usual cause is a stale configuration")
	assert.Empty(t, stdin.Frames(), "an unresolvable model must not reach the wire")
}

// The model selection carries the thought level so a model switch preserves it.
//
// Auto resolves to the MODEL's own declared default rather than to nothing: ZCode
// 3.18.2 refuses a model selection that carries no level ("Reasoning level is
// required"), and a level that ZCode chose for the session would not be the default
// that the label promises.
func TestApplyZCodeModel_SelectionCarriesTheLevelAndAutoResolvesTheDefault(t *testing.T) {
	t.Parallel()
	for level, want := range map[string]string{"high": "high", "low": "low", agent.EffortAuto: "high", "": "high"} {
		t.Run("level "+level, func(t *testing.T) {
			t.Parallel()
			a, stdin := zcodeAgentOnTheWideModel(t, "high")
			zcodeRecordRequestRepliesWithoutState(t, a, stdin)
			_, _ = a.applyZCodeModel("account:p/narrow", level, 0)
			requests := stdin.Requests(t)
			require.Len(t, requests, 1)
			assert.Equal(t, MethodSetModel, requests[0].Method)
			var params struct {
				Model   zcodeModelSelection `json:"model"`
				Persist bool                `json:"persistAsWorkspaceLastUsed"`
			}
			require.NoError(t, json.Unmarshal(requests[0].Params, &params))
			require.NotNil(t, params.Model.Options)
			assert.Equal(t, want, params.Model.Options.ReasoningLevel)
			assert.Equal(t, "narrow", params.Model.ModelID)
			assert.False(t, params.Persist)
			assert.NotContains(t, string(requests[0].Params), "runtimeModel")
		})
	}
}

func TestApplyZCodeModel_AccountConfigOmitsTheLegacyRuntimeModel(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.account = &zcodeAccountState{}
	a.thoughtLevel = "high"
	a.Mu.Unlock()
	zcodeApplySettings(t, a, `{
      "model": {
        "current":{"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3"},
        "available":[{
          "ref":{"providerId":"account:zai-individual-coding-plan","modelId":"GLM-5.3"},
          "label":"GLM-5.3", "providerLabel":"Z.AI Individual Coding Plan",
          "properties":{"inputFormat":{"supportsText":true,"supportsImage":false,"supportsVideo":false,"supportsAudio":false,"supportsPdf":false}}
        }]
      }
    }`)

	zcodeRecordRequestRepliesWithoutState(t, a, stdin)
	_, _ = a.applyZCodeModel("account:zai-individual-coding-plan/GLM-5.3", a.thoughtLevel, 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1)
	var params map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.NotContains(t, params, "runtimeModel", "ZCode 0.16.9 rejects this legacy field")
	var persist bool
	require.NoError(t, json.Unmarshal(params["persistAsWorkspaceLastUsed"], &persist))
	assert.False(t, persist, "a model switch must not change the workspace default")
	var model struct {
		zcodeModelRef
		Options struct {
			ReasoningLevel string `json:"reasoningLevel"`
		} `json:"options"`
	}
	require.NoError(t, json.Unmarshal(params["model"], &model))
	assert.Equal(t, zcodeModelRef{ProviderID: "account:zai-individual-coding-plan", ModelID: "GLM-5.3"}, model.zcodeModelRef)
	assert.Equal(t, "high", model.Options.ReasoningLevel)
}

// A model that declares NO default level gets no level: the selection must not invent
// one the model would refuse.
func TestApplyZCodeModel_SelectionOmitsTheLevelWhenTheModelDeclaresNoDefault(t *testing.T) {
	t.Parallel()
	a, stdin := zcodeAgentOnSnapshot(t, `{"model":{"current":{"providerId":"account:p","modelId":"plain"},"available":[{"ref":{"providerId":"account:p","modelId":"plain"},"properties":{"inputFormat":{"supportsText":true}}}]},"thoughtLevel":{"enabled":false,"current":%q}}`, "")
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)
	_, _ = a.applyZCodeModel("account:p/plain", "", 0)
	requests := stdin.Requests(t)
	require.Len(t, requests, 1)
	var params struct {
		Model zcodeModelSelection `json:"model"`
	}
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Nil(t, params.Model.Options)
	assert.NotContains(t, string(requests[0].Params), "runtimeModel")
}

// The parameter is REQUIRED even though the app-server's schema marks it optional:
// its handler throws for a missing value. persistAsWorkspaceLastUsed is sent
// explicitly, so a thought-level change never rewrites the workspace default.
func TestApplyZCodeThoughtLevel_AlwaysSendsTheLevel(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)
	_ = a.applyZCodeThoughtLevel("max", 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1)
	assert.Equal(t, MethodSetThoughtLevel, requests[0].Method)
	var params map[string]any
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Equal(t, "max", params["thoughtLevel"])
	assert.Equal(t, "sess-1", params["sessionId"])
	assert.Equal(t, false, params["persistAsWorkspaceLastUsed"],
		"a thought-level change must not change the workspace default")
}

func TestApplyZCodeMode_SendsTheModeAndAppliesNoLocalValue(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)
	_ = a.applyZCodeMode(contracts.ZCodeModeYolo, 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1)
	assert.Equal(t, MethodSetMode, requests[0].Method)
	var params map[string]any
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Equal(t, contracts.ZCodeModeYolo, params["mode"])

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeDefaultMode, a.mode,
		"the mode is read from settings.mode.current, never assumed from the request")
}

// --- UpdateSettings ---

// Auto runs the model's own default level. The model list states it as
// reasoning.defaultLevel, and session/setThoughtLevel applies a level live, so Auto
// needs no restart. The snapshot's own thoughtLevel.defaultLevel restates the current
// level, which is not the model's default. The reply reports the concrete level, and
// the agent keeps reporting Auto, which the user chose.
func TestZCodeUpdateSettings_EffortToAutoSendsTheModelDefault(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	zcodeApplySettings(t, a, fmt.Sprintf(zcodeWideAndNarrowSnapshot, "low"))
	answerZCodeSettersLikeZCode(t, a, stdin)

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, result.AppliedLive, "Auto applies without a restart")
	requests := zcodeRequestsFor(t, stdin, MethodSetThoughtLevel)
	require.Len(t, requests, 1)
	var params map[string]any
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Equal(t, "high", params["thoughtLevel"], "the wide model's reasoning.defaultLevel")
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, agent.EffortAuto, zcodeEffortAxis(t, a))
	assert.Equal(t, "high", zcodeRunningThoughtLevel(a))
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort, "the refresh never reports the level in place of Auto")
}

// A refused Auto request leaves the session on its level. The edit asks for a restart,
// whose startup states Auto again, and until then the agent reports the level that
// runs, never a false Auto.
func TestZCodeUpdateSettings_ARefusedAutoRequestAsksForARestart(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	zcodeApplySettings(t, a, fmt.Sprintf(zcodeWideAndNarrowSnapshot, "low"))
	answerZCodeSettersLikeZCode(t, a, stdin, MethodSetThoughtLevel)

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})

	assert.False(t, result.AppliedLive)
	assert.Len(t, zcodeRequestsFor(t, stdin, MethodSetThoughtLevel), 1, "the edit tried the live request first")
	assert.Empty(t, zcodeEffortAxis(t, a), "the prior selection stays: nobody chose a level")
	assert.Equal(t, "low", zcodeEffortGroup(t, a).GetObservedValue())
}

// A level chosen after Auto replaces it, even when the session already runs that level
// as the model's default: the request states the level, and the agent reports it.
func TestZCodeUpdateSettings_ALevelAfterAutoIsStated(t *testing.T) {
	t.Parallel()

	for _, level := range []string{"high", "max"} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			a, stdin := zcodeAgentHoldingAuto(t)

			result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: level})

			require.True(t, result.AppliedLive)
			requests := zcodeRequestsFor(t, stdin, MethodSetThoughtLevel)
			require.Len(t, requests, 1)
			var params map[string]any
			require.NoError(t, json.Unmarshal(requests[0].Params, &params))
			assert.Equal(t, level, params["thoughtLevel"])
			assert.Equal(t, level, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, level, zcodeEffortAxis(t, a))
		})
	}
}

// Nothing to change means nothing to send, and the refresh still records the trio so
// the picker and the stored row agree.
func TestZCodeUpdateSettings_NoChangeSendsNothingAndSucceeds(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	a.Mu.Lock()
	a.model, a.thoughtLevel, a.mode = "p/m", "high", contracts.ZCodeModeBuild
	a.setThoughtLevelAxisLocked("high")
	a.modelObserved, a.modeObserved, a.planObserved = true, true, true
	a.unresolvedSettings = map[string]struct{}{agent.OptionIDEffort: {}}
	a.Mu.Unlock()

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:          "p/m",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: contracts.ZCodeModeBuild,
	})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State,
		"an axis stays unresolved until a provider snapshot reports it")
	assert.Empty(t, stdin.Frames())

	require.Equal(t, 1, sink.SettingsRefreshCount())
	refresh := sink.LastSettingsRefresh()
	assert.Equal(t, "p/m", refresh.Model)
	assert.Empty(t, refresh.Effort, "an unresolved effort must not be republished as confirmed")
	assert.Equal(t, contracts.ZCodeModeBuild, refresh.PermissionMode)
}

// A re-spelled separator is the same model, so it must not read as a switch and must
// not produce an RPC.
func TestZCodeUpdateSettings_ARespelledModelIsNotASwitch(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.model = "p/m"
	a.Mu.Unlock()

	assert.True(t, a.UpdateSettings(map[string]string{agent.OptionIDModel: `p\m`}).AppliedLive)
	assert.Empty(t, stdin.Frames())
}

// A failed apply must restore what was captured, so nothing in between reads a
// half-applied trio, and must ask for a restart rather than claim success.
func TestZCodeUpdateSettings_AFailedApplyRestoresTheCapturedTrio(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
	a.Mu.Lock()
	a.model, a.thoughtLevel, a.mode = "builtin:zai/GLM-5.3", "high", contracts.ZCodeModeBuild
	a.Mu.Unlock()
	// A cancelled context makes every setter fail at the wire.
	a.CancelForTest()

	assert.False(t, a.UpdateSettings(map[string]string{
		agent.OptionIDModel:          "builtin:zai/GLM-5.3-Flash",
		agent.OptionIDPermissionMode: contracts.ZCodeModeYolo,
	}).AppliedLive)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "builtin:zai/GLM-5.3", a.model)
	assert.Equal(t, "high", a.thoughtLevel)
	assert.Equal(t, contracts.ZCodeModeBuild, a.mode)
	assert.Equal(t, 0, sink.SettingsRefreshCount(), "a refused change must not persist a refresh")
}

func TestNewInvalidZCodeModelError_NamesTheModel(t *testing.T) {
	t.Parallel()

	assert.Contains(t, newInvalidZCodeModelError("p/m").Error(), `"p/m"`)
}

// Ladder exhaustion must not restart the agent into the same rejected pair. The
// edit reports the observed live values instead, with the model and the
// unattempted effort left unresolved, and the live catalog metadata stands.
func TestZCodeUpdateSettings_LadderExhaustionKeepsTheObservedSettingsWithoutARestart(t *testing.T) {
	t.Parallel()

	a, stdin := zcodeAgentOnTheWideModel(t, "max")
	runZCodeSetModelScript(a, stdin,
		zcodeSetModelRejectLevel("account:p/narrow"),
		zcodeSetModelRejectLevel("account:p/narrow"),
	)
	done := updateZCodeSettings(a, map[string]string{agent.OptionIDModel: "account:p/narrow", agent.OptionIDEffort: "low"})
	result := receiveZCodeResult(t, done)

	require.Len(t, zcodeSetModelAttempts(t, stdin), 2, "the whole ladder runs before the switch gives up")
	requireNoZCodeThoughtLevelRequest(t, stdin, "the unattempted effort is never sent")

	assert.True(t, result.AppliedLive, "exhaustion returns the observed settings instead of a restart")
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDModel)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "account:p/wide", a.model, "the observed model stands")
	assert.Equal(t, "max", a.thoughtLevel, "the observed level stands")
	narrow := a.liveModels["account:p/narrow"]
	require.NotNil(t, narrow.info)
	assert.Equal(t, int64(128000), narrow.info.ContextWindow, "the live catalog metadata survives exhaustion")
	assert.Equal(t, []string{zcodeModalityText}, narrow.modalities, "the modality metadata survives exhaustion")
}

// The setter must keep settings.model.current from the reply, never the id it asked
// for. Overwriting after the snapshot would report a model the session does not have
// whenever the app-server clamps the request.
func TestApplyZCodeModel_ReportsTheObservedModel(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)

	errCh := make(chan error, 1)
	go func() {
		_, err := a.applyZCodeModel("builtin:zai/GLM-5.3-Flash", a.thoughtLevel, time.Second)
		errCh <- err
	}()

	req := waitZCodeRequest(t, stdin, MethodSetModel)
	a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, req), json.RawMessage(
		`{"settings":{"model":{"current":{"providerId":"builtin:zai","modelId":"GLM-5.3"}}}}`,
	)))

	require.NoError(t, <-errCh)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "builtin:zai/GLM-5.3", a.model,
		"the observed snapshot wins over the requested id")
}

// session/create HONORS its mode parameter, and openSession sends one on every
// create, so the opened session already runs in the requested mode and the setter is
// one blocking RPC of pure repetition.
//
// The create reply does not show this for plan mode. ZCode keeps plan mode in a
// `planEnabled` flag beside the native mode, so a create with `mode:"plan"` answers
// `settings.mode.current:"build"`: the native mode, with the flag on. The runtime
// folds the create's mode parameter as it folds a session/setMode request
// (resolveExecutionState in the app-server bundle), so the create request itself
// states the flag.
func TestApplyStartupSettings_SkipsTheModeSetterWhenTheSessionRunsInThatMode(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.sessionID = ""
	a.model = ""
	a.mode = contracts.ZCodeModePlan // the launch request
	a.Mu.Unlock()
	answerZCodeRequest(t, a, stdin, MethodSessionCreate,
		`{"session":{"sessionId":"sess-new"},"runtime":{"eventSeq":0},"settings":{"mode":{"current":"build"}}}`)
	require.NoError(t, a.openSession("", zcodeTestRPCTimeout))
	// A setter that runs against this expectation must fail at once, not wait for a
	// reply that nothing sends.
	a.CancelForTest()

	a.applyStartupSettings(zcodeSettingsRequest{Mode: contracts.ZCodeModePlan}, 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1, "a session that already runs in the requested mode needs no setter")
	assert.Equal(t, MethodSessionCreate, requests[0].Method)
	var params struct {
		Mode string `json:"mode"`
	}
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Equal(t, contracts.ZCodeModePlan, params.Mode)
	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a),
		"the session runs in plan mode although settings.mode.current reads build")
}

// A resume restores the plan flag from ZCode's own store, and the resume reply does
// not state it. The reply therefore cannot prove that the session runs in the
// requested mode, and the setter runs: a session left in plan mode reports
// `settings.mode.current:"build"` exactly as a session in Build mode does.
func TestApplyStartupSettings_PinsTheModeOnAResumedSession(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	answerZCodeRequest(t, a, stdin, MethodSessionResume,
		`{"session":{"sessionId":"sess-existing"},"runtime":{"eventSeq":4},"settings":{"mode":{"current":"build"}}}`)
	require.NoError(t, a.openSession("sess-existing", zcodeTestRPCTimeout))
	a.Mu.Lock()
	a.model = ""
	a.Mu.Unlock()
	// The native refusal leaves the observed settings unchanged.
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)

	a.applyStartupSettings(zcodeSettingsRequest{Mode: contracts.ZCodeModeBuild}, 0)

	setModes := zcodeRequestsFor(t, stdin, MethodSetMode)
	require.Len(t, setModes, 1, "the resume reply cannot show the plan flag, so it cannot justify a skip")
	var params map[string]any
	require.NoError(t, json.Unmarshal(setModes[0].Params, &params))
	assert.Equal(t, "sess-existing", params["sessionId"])
	assert.Equal(t, contracts.ZCodeModeBuild, params["mode"])
}

// The skip needs the app-server's own report. A reply that carried no
// `settings.mode.current` leaves `mode` holding what the LAUNCH asked for, and
// comparing that against itself would skip the setter on no evidence at all.
func TestApplyStartupSettings_PinsTheModeWhenTheSessionReportedNone(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.model = ""
	a.mode = contracts.ZCodeModePlan // the launch request, echoed into the field, not an observation
	a.Mu.Unlock()
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)

	a.applyStartupSettings(zcodeSettingsRequest{Mode: contracts.ZCodeModePlan}, 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1, "with no observed mode the setter must run")
	assert.Equal(t, MethodSetMode, requests[0].Method)
}

// A launch that asks for no mode runs on the mode the app-server chose. That mode is
// not always contracts.ZCodeDefaultMode: a create with no `mode` parameter inherits the last
// mode session/setMode applied, so the observed value is the only truth here.
func TestApplyStartupSettings_SkipsTheModeSetterWhenTheLaunchAsksForNoMode(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.model = ""
	a.mode = contracts.ZCodeModeYolo
	a.Mu.Unlock()

	a.applyStartupSettings(zcodeSettingsRequest{}, 0)

	assert.Empty(t, stdin.Frames())
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, contracts.ZCodeModeYolo, a.mode, "the observed mode stands where the launch asked for none")
}

// The setter still runs where the two differ: a resumed session was left in another
// mode, or the launch asks for a mode the create did not settle on.
func TestApplyStartupSettings_SendsTheModeSetterWhenTheSessionRunsInAnotherMode(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.model = ""
	a.mode = contracts.ZCodeModeYolo
	a.Mu.Unlock()
	// The reply omits settings; this test inspects the outgoing request.
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)

	a.applyStartupSettings(zcodeSettingsRequest{Mode: contracts.ZCodeModePlan}, 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1)
	assert.Equal(t, MethodSetMode, requests[0].Method)
	var params map[string]any
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Equal(t, "sess-1", params["sessionId"])
	assert.Equal(t, contracts.ZCodeModePlan, params["mode"])
}

// --- thought-level labels ---
//
// ZCode spells a level as a bare id and repeats it as the label, and the level list
// reaches the popover through two paths: the configured catalog (every model) and
// the live snapshot (the running model). One label function serves both, or the same
// level reads "Low" in one group and "low" in the other.

func TestZCodeEffortTier_UsesTheSharedLabel(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "Low", zcodeEffortTier("low", "low", "").GetName())
	assert.Equal(t, "Max", zcodeEffortTier("max", "max", "").GetName())
	assert.Equal(t, "Off", zcodeEffortTier("off", "off", "").GetName())
	assert.Equal(t, "Enabled", zcodeEffortTier("enabled", "ENABLED", "").GetName(),
		"a label that only differs in case says nothing the table does not")
	assert.Equal(t, "Deep thinking", zcodeEffortTier("max", "Deep thinking", "").GetName(),
		"a label that differs carries what the shared table cannot know")

	tier := zcodeEffortTier("high", "", "burns tokens")
	assert.Equal(t, "high", tier.GetId())
	assert.Equal(t, "High", tier.GetName())
	assert.Equal(t, "burns tokens", tier.GetDescription())
}

func TestZCodeOptionGroups_LabelsTheLiveAndConfiguredLevelsAlike(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
	a.Mu.Lock()
	// The running model is the one whose levels come from the LIVE snapshot;
	// GLM-5.3's sub-group therefore still comes from the configured catalog, which is
	// what makes the two paths comparable in one snapshot of the groups.
	a.model = "acme/acme-1"
	a.Mu.Unlock()
	var snap zcodeSettingsSnapshot
	require.NoError(t, json.Unmarshal([]byte(`{"thoughtLevel":{"enabled":true,"current":"max",
	  "defaultLevel":"max","available":[{"value":"low","label":"low"},{"value":"max","label":"max"}]}}`), &snap))
	a.Mu.Lock()
	a.applySettingsSnapshotLocked(&snap)
	a.Mu.Unlock()

	groups := a.OptionGroups()
	live := map[string]string{}
	for _, e := range optionids.GroupByID(groups, agent.OptionIDEffort).GetOptions() {
		live[e.GetId()] = e.GetName()
	}
	// acme/acme-1 declares no default variant, so its live list omits Auto.
	assert.Equal(t, map[string]string{"low": "Low", "max": "Max"}, live)

	// The catalog path builds the level list for every OTHER model, and reads the same.
	configured := map[string]string{}
	for _, m := range optionids.GroupByID(groups, agent.OptionIDModel).GetOptions() {
		if m.GetId() != "builtin:zai/GLM-5.3" {
			continue
		}
		for _, g := range m.GetSubGroups() {
			if g.GetId() != agent.OptionIDEffort {
				continue
			}
			for _, o := range g.GetOptions() {
				configured[o.GetId()] = o.GetName()
			}
		}
	}
	assert.Equal(t, map[string]string{agent.EffortAuto: "Auto", "low": "Low", "high": "High", "max": "Max"}, configured)

	for id, name := range live {
		if configuredName, ok := configured[id]; ok {
			assert.Equal(t, name, configuredName, "one spelling for level %q, whichever path built it", id)
		}
	}
}

// --- the launch request survives the snapshot fold ---

// Opening a session folds the app-server's own settings over the agent's mirror, and
// its `thoughtLevel.current` is the level of ZCode's configured default selection or
// of its fallback selection, not the level that the launch asked for. Reading the
// fields back after that fold compares the observed level against itself, so a launch
// that asked for `max` sent no setter at all.
func TestApplyStartupSettings_TheRequestedLevelWinsOverTheFoldedOne(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	// What openSession left behind: the app-server's own fallback.
	a.thoughtLevel = "low"
	a.mode = ""
	a.model = ""
	a.Mu.Unlock()
	zcodeRecordRequestRepliesWithoutState(t, a, stdin)

	a.applyStartupSettings(zcodeSettingsRequest{ThoughtLevel: "max"}, 0)

	requests := stdin.Requests(t)
	require.Len(t, requests, 1)
	assert.Equal(t, MethodSetThoughtLevel, requests[0].Method)
	var params map[string]any
	require.NoError(t, json.Unmarshal(requests[0].Params, &params))
	assert.Equal(t, "max", params["thoughtLevel"], "the LAUNCH asked for max, not the app-server")
}

// Where the caller asked for nothing on an axis, the observed value stands: there is
// no request to restore, and the app-server's own answer is the truth.
func TestApplyStartupSettings_AnEmptyRequestKeepsTheObservedValue(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.thoughtLevel = "low"
	a.model = ""
	a.mode = ""
	a.Mu.Unlock()
	a.CancelForTest()

	a.applyStartupSettings(zcodeSettingsRequest{}, 0)

	a.Mu.Lock()
	level := a.thoughtLevel
	a.Mu.Unlock()
	assert.Equal(t, "low", level)
}

// --- the plan flag ---
//
// ZCode keeps plan mode in a `planEnabled` flag beside the native mode: build, edit,
// yolo or auto. `settings.mode.current` states the native mode only, so a session in
// plan mode reports `build` there, in every state document and every state.updated
// patch. The flag reaches the client in ZCode's SessionModeChanged event. The
// app-server has no protocol type for that event, so it sends the raw payload as a
// generic `session.updated`.
//
// LeapMux carries plan mode as the `plan` value of its permission-mode axis, as it
// does for Kimi Code: `plan` means "the flag is on", and every other value means
// "the flag is off, in this native mode".

// zcodePermissionMode is the value that the agent reports on LeapMux's
// permission-mode axis. The mode chip shows this value.
func zcodePermissionMode(t *testing.T, a *Agent) string {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDPermissionMode)
	require.NotNil(t, group)
	return group.GetCurrentValue()
}

// zcodeRequestsFor returns the requests for one method that the agent wrote.
func zcodeRequestsFor(t *testing.T, stdin *zcodeRecordedStdin, method string) []zcodeSentRequest {
	t.Helper()
	out := []zcodeSentRequest{}
	for _, req := range stdin.Requests(t) {
		if req.Method == method {
			out = append(out, req)
		}
	}
	return out
}

// zcodeModeChangedPayload is the payload of ZCode's SessionModeChanged event.
type zcodeModeChangedPayload struct {
	Mode                string `json:"mode"`
	PlanEnabled         bool   `json:"planEnabled"`
	PreviousMode        string `json:"previousMode"`
	PreviousPlanEnabled bool   `json:"previousPlanEnabled"`
	// Source is `command` for session/setMode and `tool` for the EnterPlanMode and
	// ExitPlanMode tools.
	Source     string `json:"source"`
	ToolCallID string `json:"toolCallId,omitempty"`
}

// zcodeModeChangedLine renders one SessionModeChanged event as the app-server sends
// it: a generic session.updated that carries the raw payload.
func zcodeModeChangedLine(t *testing.T, seq int64, change zcodeModeChangedPayload) []byte {
	t.Helper()
	payload, err := json.Marshal(change)
	require.NoError(t, err)
	return zcodeEventLine(t, seq, contracts.ZCodeEventSessionUpdated, string(payload))
}

// zcodePlanEntered is the event that ZCode sends when its EnterPlanMode tool turns
// the plan flag on. The native mode stays `build`.
var zcodePlanEntered = zcodeModeChangedPayload{
	Mode: contracts.ZCodeModeBuild, PlanEnabled: true,
	PreviousMode: contracts.ZCodeModeBuild, PreviousPlanEnabled: false,
	Source: "tool", ToolCallID: "call-enter",
}

func TestZCodePlanFlag_AModeEventThatTurnsThePlanFlagOnReportsPlan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))

	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a),
		"the plan flag is on, although the native mode in the same event reads build")
	require.Equal(t, 1, sink.SettingsRefreshCount(),
		"a mode that the AGENT changed must reach the stored row, or a restart loses it")
	assert.Equal(t, contracts.ZCodeModePlan, sink.LastSettingsRefresh().PermissionMode)
}

// The full-access grant of a permission prompt changes the native mode to yolo and
// leaves the plan flag as it was. With the flag off, the axis is the native mode.
func TestZCodePlanFlag_AModeEventWithThePlanFlagOffReportsTheNativeMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeYolo, PlanEnabled: false,
		PreviousMode: contracts.ZCodeModeBuild, PreviousPlanEnabled: false,
		Source: "command",
	}))

	assert.Equal(t, contracts.ZCodeModeYolo, zcodePermissionMode(t, a))
	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Equal(t, contracts.ZCodeModeYolo, sink.LastSettingsRefresh().PermissionMode)
}

// An event that restates the axis value changes nothing, so it persists nothing.
func TestZCodePlanFlag_ARepeatedModeEventPersistsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))
	a.HandleOutput(zcodeModeChangedLine(t, 2, zcodePlanEntered))

	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a))
	assert.Equal(t, 1, sink.SettingsRefreshCount())
}

// `session.updated` is the app-server's catch-all. Only a payload that states a
// native mode AND a boolean plan flag is a mode change. A payload whose `mode` is not
// a string must not stop the other readers of the same event either: a model response
// that happened to carry one still reaches the transcript.
func TestZCodePlanFlag_APayloadWithoutAModeAndABooleanFlagIsNotAModeChange(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	for i, payload := range []string{
		`{"mode":"yolo"}`,
		`{"planEnabled":true}`,
		`{"mode":"","planEnabled":true}`,
		`{"mode":"yolo","planEnabled":"true"}`,
		`{"mode":"yolo","planEnabled":null}`,
		`{"mode":{"current":"yolo"},"planEnabled":true}`,
	} {
		a.HandleOutput(zcodeEventLine(t, int64(i+1), contracts.ZCodeEventSessionUpdated, payload))
	}

	assert.Equal(t, contracts.ZCodeDefaultMode, zcodePermissionMode(t, a))
	assert.Equal(t, 0, sink.SettingsRefreshCount())

	a.HandleOutput(zcodeEventLine(t, 7, contracts.ZCodeEventSessionUpdated,
		`{"mode":{"current":"yolo"},"content":"The model answered.","stopReason":"stop"}`))
	assert.Equal(t, 1, sink.MessageCount(), "a model response with an unrelated `mode` shape still persists")
}

// A declined plan keeps ZCode in plan mode. ZCode asks for the plan approval as the
// permission check of its ExitPlanMode tool, and the tool's handler, which turns the
// plan flag off, runs only after an approval. So a decline sends no mode event, and
// the turn ends with a settings patch that states the native mode only.
func TestZCodePlanFlag_ADeclinedPlanKeepsPlanMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))
	a.HandleOutput(zcodeRequestLine(t, 9, contracts.ZCodeMethodRequestUserInput, zcodePlanParams))
	_, resolution := zcodeResolve(t, zcodeStoredPayload(t, sink), zcodeAnswer(t, "req-plan", contracts.ControlAnswerBehaviorDeny, "Split step 2.", nil))
	require.NotEmpty(t, resolution.Content)
	require.NoError(t, a.SendRawInput(sink.Answer(sink.LastPublishedControl().RequestID, resolution.Content)))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventUserInputResolved, `{"requestId":"req-plan"}`))
	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "prompt_completed", `{"mode":{"current":"build"}}`))

	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a),
		"the declined ExitPlanMode never ran, so the plan flag is still on")
	require.Positive(t, sink.SettingsRefreshCount())
	assert.Equal(t, contracts.ZCodeModePlan, sink.LastSettingsRefresh().PermissionMode,
		"the plan-blind patch must not store the native mode as the axis value")
}

// An approved plan runs ExitPlanMode, which turns the plan flag off and keeps the
// native mode. The session continues in that native mode, which is not always build.
func TestZCodePlanFlag_AnApprovedPlanReturnsToTheNativeMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeEdit, PlanEnabled: true,
		PreviousMode: contracts.ZCodeModeEdit, PreviousPlanEnabled: false,
		Source: "command",
	}))
	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a))

	a.HandleOutput(zcodeRequestLine(t, 9, contracts.ZCodeMethodRequestUserInput, zcodePlanParams))
	_, resolution := zcodeResolve(t, zcodeStoredPayload(t, sink), zcodeAnswer(t, "req-plan", contracts.ControlAnswerBehaviorAllow, "", nil))
	require.NotEmpty(t, resolution.Content)
	require.NoError(t, a.SendRawInput(sink.Answer(sink.LastPublishedControl().RequestID, resolution.Content)))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventUserInputResolved, `{"requestId":"req-plan"}`))
	a.HandleOutput(zcodeModeChangedLine(t, 3, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeEdit, PlanEnabled: false,
		PreviousMode: contracts.ZCodeModeEdit, PreviousPlanEnabled: true,
		Source: "tool", ToolCallID: "call-plan",
	}))
	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "prompt_completed", `{"mode":{"current":"edit"}}`))

	assert.Equal(t, contracts.ZCodeModeEdit, zcodePermissionMode(t, a))
	require.Equal(t, 2, sink.SettingsRefreshCount(), "one refresh for plan on, one for plan off")
	assert.Equal(t, contracts.ZCodeModeEdit, sink.LastSettingsRefresh().PermissionMode)
}

// session/setMode with `plan` turns the flag on and keeps the native mode, so the reply
// reads `settings.mode.current:"build"`. The reply carries no flag, and the event that
// states it can arrive after the reply. ZCode's runtime folds the request by a fixed
// rule (resolveExecutionState): `plan` turns the flag on, and any other mode turns it
// off. That rule is the evidence that the reply gives.
func TestZCodeUpdateSettings_ChoosingPlanReportsPlan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	a.SetAPITimeoutForTest(zcodeTestRPCTimeout)

	done := make(chan agent.SettingsApplyResult, 1)
	go func() {
		done <- a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ZCodeModePlan})
	}()
	req := waitZCodeRequest(t, stdin, MethodSetMode)
	var params map[string]any
	require.NoError(t, json.Unmarshal(req.Params, &params))
	assert.Equal(t, contracts.ZCodeModePlan, params["mode"], "session/setMode accepts plan, and folds it into the flag")
	a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, req), json.RawMessage(
		`{"session":{"sessionId":"sess-1"},"settings":{"mode":{"current":"build"},"permission":{"mode":"build"}}}`)))
	result := <-done

	assert.True(t, result.AppliedLive)
	assert.Equal(t, contracts.ZCodeModePlan, result.SurfacedOptions[agent.OptionIDPermissionMode])
	settlement := result.Settlements[agent.OptionIDPermissionMode]
	assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	require.NotNil(t, settlement.Value)
	assert.Equal(t, contracts.ZCodeModePlan, *settlement.Value)
	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a))
	require.Positive(t, sink.SettingsRefreshCount())
	assert.Equal(t, contracts.ZCodeModePlan, sink.LastSettingsRefresh().PermissionMode)
}

// The usual wire order: the event of the setMode request arrives before its reply.
// Both state the same flag, so the axis reads Plan once and stays there.
func TestZCodeUpdateSettings_ThePlanEventBeforeTheReplyAgreesWithIt(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	a.SetAPITimeoutForTest(zcodeTestRPCTimeout)

	done := make(chan agent.SettingsApplyResult, 1)
	go func() {
		done <- a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ZCodeModePlan})
	}()
	req := waitZCodeRequest(t, stdin, MethodSetMode)
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeBuild, PlanEnabled: true,
		PreviousMode: contracts.ZCodeModeBuild, PreviousPlanEnabled: false,
		Source: "command",
	}))
	a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, req), json.RawMessage(
		`{"session":{"sessionId":"sess-1"},"settings":{"mode":{"current":"build"}}}`)))
	result := <-done

	assert.True(t, result.AppliedLive)
	assert.Equal(t, contracts.ZCodeModePlan, result.SurfacedOptions[agent.OptionIDPermissionMode])
	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a))
}

// Plan mode reads `build` in settings.mode.current. A comparison against that field
// would take a switch from Plan to Build for no change, and the session would stay in
// plan mode while the chip read Build.
func TestZCodeUpdateSettings_LeavingPlanForBuildSendsSetMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	a.SetAPITimeoutForTest(zcodeTestRPCTimeout)
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))

	done := make(chan agent.SettingsApplyResult, 1)
	go func() {
		done <- a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ZCodeModeBuild})
	}()
	req := waitZCodeRequest(t, stdin, MethodSetMode)
	var params map[string]any
	require.NoError(t, json.Unmarshal(req.Params, &params))
	assert.Equal(t, contracts.ZCodeModeBuild, params["mode"])
	a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, req), json.RawMessage(
		`{"session":{"sessionId":"sess-1"},"settings":{"mode":{"current":"build"}}}`)))
	result := <-done

	assert.True(t, result.AppliedLive)
	assert.Equal(t, contracts.ZCodeModeBuild, result.SurfacedOptions[agent.OptionIDPermissionMode])
	assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
}

// A mode event that arrives after LeapMux sent session/setMode and before the reply
// states a LATER state than the request: here the model's EnterPlanMode ran after the
// request turned the flag off. The request's own rule must not overwrite that event.
func TestZCodeApplyMode_AModeEventAfterTheRequestWinsOverTheRequest(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))

	errCh := make(chan error, 1)
	go func() {
		errCh <- a.applyZCodeMode(contracts.ZCodeModeBuild, zcodeTestRPCTimeout)
	}()
	req := waitZCodeRequest(t, stdin, MethodSetMode)
	// The event of the request itself, then the event of the tool that ran after it.
	a.HandleOutput(zcodeModeChangedLine(t, 2, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeBuild, PlanEnabled: false,
		PreviousMode: contracts.ZCodeModeBuild, PreviousPlanEnabled: true,
		Source: "command",
	}))
	a.HandleOutput(zcodeModeChangedLine(t, 3, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeBuild, PlanEnabled: true,
		PreviousMode: contracts.ZCodeModeBuild, PreviousPlanEnabled: false,
		Source: "tool", ToolCallID: "call-enter-again",
	}))
	a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, req), json.RawMessage(
		`{"session":{"sessionId":"sess-1"},"settings":{"mode":{"current":"build"}}}`)))
	require.NoError(t, <-errCh)

	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a),
		"the newest event wins over the rule that the older request implies")
}

// A refused request changed nothing in ZCode, so it changes nothing in LeapMux. The
// app-server refuses plan mode while a goal is active.
func TestZCodeApplyMode_ARefusedPlanRequestLeavesTheAxisAlone(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	refuseZCodeRequest(t, a, stdin, MethodSetMode, ErrInternal, "Plan and Goal cannot be active at the same time.")

	err := a.applyZCodeMode(contracts.ZCodeModePlan, zcodeTestRPCTimeout)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Plan and Goal")
	assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
}

// The two halves of the axis split as ZCode's runtime splits a mode request: `plan`
// turns the flag on and keeps the native mode, and any other value replaces the
// native mode and turns the flag off. A pin is LeapMux's own request, so it proves
// nothing about the session. An accepted request does.
func TestZCodePermissionMode_SplitsTheAxisValueAsZCodeDoes(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.Mu.Lock()
	defer a.Mu.Unlock()
	a.mode = contracts.ZCodeModeEdit

	a.pinPermissionModeLocked(contracts.ZCodeModePlan)
	assert.Equal(t, contracts.ZCodeModePlan, a.permissionModeLocked())
	assert.Equal(t, contracts.ZCodeModeEdit, a.mode, "plan mode keeps the native mode under it")
	assert.False(t, a.planObserved, "a pin is a request, not an observation")

	a.pinPermissionModeLocked(contracts.ZCodeModeYolo)
	assert.Equal(t, contracts.ZCodeModeYolo, a.permissionModeLocked())
	assert.False(t, a.planEnabled)

	a.recordPlanRequestLocked(contracts.ZCodeModePlan)
	assert.Equal(t, contracts.ZCodeModePlan, a.permissionModeLocked())
	assert.Equal(t, contracts.ZCodeModeYolo, a.mode, "an accepted request leaves the native mode to the reply's snapshot")
	assert.True(t, a.planObserved)

	a.recordPlanRequestLocked(contracts.ZCodeModeBuild)
	assert.Equal(t, contracts.ZCodeModeYolo, a.permissionModeLocked(),
		"the flag is off, and the native mode waits for the reply's snapshot")
	assert.True(t, a.planObserved)
}

// Start pins the launch request through the same split, so a launch in plan mode
// leaves the native mode at its default and the flag on. The create request still
// asks for plan, and the create's own fold makes the setter unnecessary.
func TestApplyStartupSettings_ALaunchInPlanOpensTheSessionInPlan(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.sessionID = ""
	a.model = ""
	a.pinPermissionModeLocked(contracts.ZCodeModePlan) // what Start does with the launch request
	request := zcodeSettingsRequest{Mode: a.permissionModeLocked()}
	a.Mu.Unlock()
	answerZCodeRequest(t, a, stdin, MethodSessionCreate,
		`{"session":{"sessionId":"sess-new"},"runtime":{"eventSeq":0},"settings":{"mode":{"current":"build"}}}`)
	require.NoError(t, a.openSession("", zcodeTestRPCTimeout))
	a.CancelForTest()

	a.applyStartupSettings(request, 0)

	creates := zcodeRequestsFor(t, stdin, MethodSessionCreate)
	require.Len(t, creates, 1)
	var params struct {
		Mode string `json:"mode"`
	}
	require.NoError(t, json.Unmarshal(creates[0].Params, &params))
	assert.Equal(t, contracts.ZCodeModePlan, params.Mode)
	assert.Empty(t, zcodeRequestsFor(t, stdin, MethodSetMode))
	assert.Equal(t, contracts.ZCodeModePlan, zcodePermissionMode(t, a))
}

// A setter reply that carried no mode leaves the axis unresolved. The event states
// both halves of the axis, so it settles the axis.
func TestZCodePlanFlag_AModeEventSettlesAnUnresolvedMode(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.markSettingUnresolved(agent.OptionIDPermissionMode)
	require.Equal(t, agent.OptionSettlementUnresolved,
		a.SettingsSnapshot().Settlements[agent.OptionIDPermissionMode].State)

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))

	settlement := a.SettingsSnapshot().Settlements[agent.OptionIDPermissionMode]
	assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	require.NotNil(t, settlement.Value)
	assert.Equal(t, contracts.ZCodeModePlan, *settlement.Value)
}

// ClearContext replaces the session without stopping the old one, so a mode event of
// the replaced session can arrive after the swap. It describes another session, and
// it must not move this session's axis.
func TestZCodePlanFlag_AModeEventOfAnotherSessionIsIgnored(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.Mu.Lock()
	a.sessionID = "sess-2" // zcodeEventLine stamps every event with sess-1
	a.Mu.Unlock()

	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodePlanEntered))

	assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
	assert.Equal(t, 0, sink.SettingsRefreshCount())
}

func TestParseZCodeModeSourceReadsOnlyAString(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]string{
		`"tool"`:    zcodeModeSourceTool,
		`"command"`: "command",
		``:          "",
		`null`:      "",
		`7`:         "",
		`{"a":1}`:   "",
	} {
		assert.Equal(t, want, parseZCodeModeSource(json.RawMessage(raw)), "raw %q", raw)
	}
}

// zcodeExitEvent is the SessionModeChanged event of the ExitPlanMode tool: the plan flag
// goes off, and the native mode stays as it was.
func zcodeExitEvent(mode string) zcodeModeChangedPayload {
	return zcodeModeChangedPayload{
		Mode: mode, PlanEnabled: false,
		PreviousMode: contracts.ZCodeModeBuild, PreviousPlanEnabled: true,
		Source: "tool", ToolCallID: "call-exit",
	}
}

// zcodeAgentInPlanMode is a test agent whose session runs in plan mode, in the native
// mode build.
func zcodeAgentInPlanMode(t *testing.T, stdin *zcodeRecordedStdin) *Agent {
	t.Helper()
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	a.Mu.Lock()
	a.planEnabled = true
	a.planObserved = true
	a.mode = contracts.ZCodeModeBuild
	a.Mu.Unlock()
	return a
}

// deferZCodePlanExit hands a the mode of an approved plan, and returns the outcomes that the
// agent reports.
func deferZCodePlanExit(a *Agent, mode string) <-chan error {
	outcomes := make(chan error, 2)
	a.DeferPlanExitMode(mode, func(refusal error) { outcomes <- refusal })
	return outcomes
}

func awaitZCodePlanExit(t *testing.T, outcomes <-chan error) error {
	t.Helper()
	select {
	case refusal := <-outcomes:
		return refusal
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the agent did not report the outcome of the plan exit")
		return nil
	}
}

func zcodePlanExitPending(a *Agent) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.pendingExit != nil
}

// DeferPlanExitMode stores the mode an approved plan exit chose. ZCode's
// session/setMode turns the plan flag off, so the mode cannot go out before the
// approved ExitPlanMode ran: the first SessionModeChanged of the exit tool that reports
// the flag OFF is the moment ZCode finished the exit, and the mode goes out right then.
func TestZCodeDeferPlanExitModeAppliesTheModeWhenTheExitTurnsTheFlagOff(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := zcodeAgentInPlanMode(t, stdin)
	answerZCodeRequest(t, a, stdin, MethodSetMode, `{"settings":{"mode":{"current":"yolo"}}}`)

	outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)
	assert.Empty(t, zcodeRequestsFor(t, stdin, MethodSetMode), "the exit did not run yet")
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeExitEvent(contracts.ZCodeModeBuild)))

	request := waitZCodeRequest(t, stdin, MethodSetMode)
	assert.Contains(t, string(request.Params), contracts.ZCodeModeYolo,
		"the deferred mode goes to the session the exit just left")
	require.NoError(t, awaitZCodePlanExit(t, outcomes))
	assert.Equal(t, contracts.ZCodeModeYolo, zcodePermissionMode(t, a))
}

// A refused mode leaves the session in the mode of the exit. The agent reports the refusal,
// and its settings and the stored settings state the mode that runs.
func TestZCodeReportsAPlanExitModeThatZCodeRefuses(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		answer func(a *Agent, stdin *zcodeRecordedStdin)
		want   string
	}{
		"an error reply": {func(a *Agent, stdin *zcodeRecordedStdin) {
			refuseZCodeRequest(t, a, stdin, MethodSetMode, -32602, "the workspace does not allow yolo")
		}, "the workspace does not allow yolo"},
		"a reply that states another mode": {func(a *Agent, stdin *zcodeRecordedStdin) {
			answerZCodeRequest(t, a, stdin, MethodSetMode, `{"settings":{"mode":{"current":"build"}}}`)
		}, "states the mode build"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stdin := &zcodeRecordedStdin{}
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
			a.Mu.Lock()
			a.planEnabled = true
			a.planObserved = true
			a.mode = contracts.ZCodeModeBuild
			a.Mu.Unlock()
			tc.answer(a, stdin)

			outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)
			a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeExitEvent(contracts.ZCodeModeBuild)))

			require.ErrorContains(t, awaitZCodePlanExit(t, outcomes), tc.want)
			assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
			assert.Equal(t, contracts.ZCodeModeBuild, sink.LastSettingsRefresh().PermissionMode)
		})
	}
}

// The stored mode belongs to the approved exit. The user can ask for a mode of their own
// while the session still runs in plan mode, for example after the exit failed before it
// turned the flag off: the chip sends session/setMode, and ZCode reports a flag-off event
// of the source `command`. That later choice stands. The stored exit is dropped: no request
// goes out, and no outcome reports a mode that the user replaced.
func TestZCodeDeferPlanExitModeIsNotReleasedByAFlagOffRequestOfTheUser(t *testing.T) {
	t.Parallel()

	for _, source := range []string{"command", ""} {
		t.Run("source "+source, func(t *testing.T) {
			t.Parallel()
			a := zcodeAgentInPlanMode(t, &zcodeRecordedStdin{})

			// The approval chose Bypass. The approved exit never reports.
			outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)
			// The user picks Build.
			ended := a.handleZCodeModeChanged(contracts.ZCodeModeBuild, false, source)

			assert.Nil(t, ended, "the flag-off request of the user is not the approved exit")
			assert.False(t, zcodePlanExitPending(a), "the later choice of the user drops the stored exit, so no later event can fire it")
			assert.Empty(t, outcomes)
			assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a), "the session stays in the mode that the user chose")
		})
	}
}

// A mode event ends the stored exit only for the exit tool with the flag turned off.
func TestZCodeDeferPlanExitModeIsReleasedOnlyByTheExitTool(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		mode        string
		planEnabled bool
		source      string
		want        string
	}{
		{name: "the exit tool turns the flag off", mode: contracts.ZCodeModeBuild, source: "tool", want: contracts.ZCodeModeYolo},
		{name: "the exit already landed in the stored mode", mode: contracts.ZCodeModeYolo, source: "tool", want: contracts.ZCodeModeYolo},
		{name: "a tool event that leaves the flag on", mode: contracts.ZCodeModeBuild, planEnabled: true, source: "tool"},
		{name: "a flag-off command", mode: contracts.ZCodeModeBuild, source: "command"},
		{name: "a flag-off event that states no source", mode: contracts.ZCodeModeBuild},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := zcodeAgentInPlanMode(t, &zcodeRecordedStdin{})
			deferZCodePlanExit(a, contracts.ZCodeModeYolo)

			ended := a.handleZCodeModeChanged(tc.mode, tc.planEnabled, tc.source)

			if tc.want == "" {
				assert.Nil(t, ended)
			} else if assert.NotNil(t, ended) {
				assert.Equal(t, tc.want, ended.mode)
			}
			assert.False(t, zcodePlanExitPending(a), "each mode event consumes the stored exit")
		})
	}
}

// An approval with no choice carries the default of the plan banner, which is build. A
// session that entered plan mode from edit keeps edit under plan mode. The exit event
// reports edit, and the stored default then replaces it, so the session ends in build.
func TestZCodeDeferPlanExitModeOfTheBannerDefaultReplacesTheNativeModeOfPlanMode(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := zcodeAgentInPlanMode(t, stdin)
	a.Mu.Lock()
	a.mode = contracts.ZCodeModeEdit
	a.Mu.Unlock()
	answerZCodeRequest(t, a, stdin, MethodSetMode, `{"settings":{"mode":{"current":"build"}}}`)

	outcomes := deferZCodePlanExit(a, (zcodeProvider{}).PlanModePermissionMode(agent.PlanModeControlExit))
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeExitEvent(contracts.ZCodeModeEdit)))

	require.NoError(t, awaitZCodePlanExit(t, outcomes))
	assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
}

// The exit itself can land in the mode the approval chose. No request goes out, because the
// event already reports the session in that mode. The outcome still reports the exit.
func TestZCodeDeferPlanExitModeSendsNothingWhenTheExitLandsInTheChosenMode(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := zcodeAgentInPlanMode(t, stdin)

	outcomes := deferZCodePlanExit(a, contracts.ZCodeModeBuild)
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeExitEvent(contracts.ZCodeModeBuild)))

	require.NoError(t, awaitZCodePlanExit(t, outcomes))
	assert.Empty(t, zcodeRequestsFor(t, stdin, MethodSetMode))
	assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
}

// The exit may already have run when the approval settles, so the deferral goes
// out at once when the flag is already off.
func TestZCodeDeferPlanExitModeSendsAtOnceWhenTheExitAlreadyRan(t *testing.T) {
	t.Parallel()

	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.ControlSink{}), stdin)
	answerZCodeRequest(t, a, stdin, MethodSetMode, `{"sessionId":"zcode-test-session"}`)
	a.Mu.Lock()
	a.sessionID = "zcode-test-session"
	a.planEnabled = false
	a.planObserved = true
	a.mode = contracts.ZCodeModeBuild
	a.Mu.Unlock()

	outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)

	request := waitZCodeRequest(t, stdin, MethodSetMode)
	assert.Contains(t, string(request.Params), contracts.ZCodeModeYolo,
		"an exit that already ran takes its mode at once")
	require.NoError(t, awaitZCodePlanExit(t, outcomes))
	assert.False(t, zcodePlanExitPending(a), "no later exit takes this mode")
}

// EnterPlanMode clears a deferral: a session that re-entered plan mode chose to
// keep planning, so a stale exit mode must not fire at a later exit.
func TestZCodeDeferPlanExitModeIsClearedByEnteringPlanModeAgain(t *testing.T) {
	t.Parallel()

	a := zcodeAgentInPlanMode(t, &zcodeRecordedStdin{})

	outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)
	assert.Nil(t, a.handleZCodeModeChanged(contracts.ZCodeModeBuild, true, zcodeModeSourceTool))
	assert.Nil(t, a.handleZCodeModeChanged(contracts.ZCodeModeBuild, false, zcodeModeSourceTool),
		"the later exit has no stored mode to release")
	assert.Empty(t, outcomes)
}

// The approved exit runs inside the turn that asked for it. A turn that ends with the
// stored exit had no exit, so the end of the turn refuses the mode, and the user learns that
// the agent still plans. A background turn says nothing about the exit of the user's turn.
func TestZCodeReportsAPlanExitWhoseTurnEndsInPlanMode(t *testing.T) {
	t.Parallel()

	t.Run("a user turn", func(t *testing.T) {
		t.Parallel()
		a := zcodeAgentInPlanMode(t, &zcodeRecordedStdin{})
		outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)
		zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnCompleted, `{}`))

		require.ErrorIs(t, awaitZCodePlanExit(t, outcomes), errZCodePlanModeKept)
		assert.False(t, zcodePlanExitPending(a))
	})

	t.Run("a background turn", func(t *testing.T) {
		t.Parallel()
		a := zcodeAgentInPlanMode(t, &zcodeRecordedStdin{})
		outcomes := deferZCodePlanExit(a, contracts.ZCodeModeYolo)
		zcodeStartTestTurn(t, a, `{"turnNumber":1,"inputSource":"background_task"}`)

		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnCompleted, `{}`))

		assert.True(t, zcodePlanExitPending(a))
		assert.Empty(t, outcomes)
	})
}

// ZCode puts a full settings snapshot on the patch of every reason, and it emits the
// `prompt_completed` patch of a turn beside the `mode_changed` patch of a mode request that
// the turn ran. Both patches carry revision 5 in the native app-server, and either one can
// arrive last. The snapshot of `prompt_completed` states the mode that held before the
// request, so it must not replace a mode that the session already reported.
func TestHandleZCodeStateUpdated_AStaleSnapshotOfAnotherReasonKeepsTheObservedMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeYolo, PreviousMode: contracts.ZCodeModeBuild, Source: "command",
	}))
	require.Equal(t, contracts.ZCodeModeYolo, zcodePermissionMode(t, a))
	refreshes := sink.SettingsRefreshCount()

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "prompt_completed", `{"mode":{"current":"build"}}`))

	assert.Equal(t, contracts.ZCodeModeYolo, zcodePermissionMode(t, a),
		"a snapshot that rides on another reason is older than the reported mode")
	assert.Equal(t, refreshes, sink.SettingsRefreshCount(), "a snapshot that changes nothing persists nothing")
	assert.Equal(t, contracts.ZCodeModeYolo, sink.LastSettingsRefresh().PermissionMode)
}

// The `mode_changed` patch is the record of a mode change, so it applies at any time.
func TestHandleZCodeStateUpdated_AModeChangedPatchReplacesTheObservedMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeModeChangedLine(t, 1, zcodeModeChangedPayload{
		Mode: contracts.ZCodeModeYolo, PreviousMode: contracts.ZCodeModeBuild, Source: "command",
	}))

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "mode_changed", `{"mode":{"current":"build"}}`))

	assert.Equal(t, contracts.ZCodeModeBuild, zcodePermissionMode(t, a))
	assert.Equal(t, contracts.ZCodeModeBuild, sink.LastSettingsRefresh().PermissionMode)
}

// Before any source states the mode, the snapshot of any reason is the only evidence.
func TestHandleZCodeStateUpdated_ASnapshotOfAnotherReasonStatesTheFirstMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, "prompt_completed", `{"mode":{"current":"yolo"}}`))

	assert.Equal(t, contracts.ZCodeModeYolo, zcodePermissionMode(t, a))
}

// The compaction lifecycle owns the compaction rows now. A `state.updated`
// compaction reason is the release signal for the queue turn, and a row from it as
// well would draw the same compaction twice. The reasons still finish the turn:
// the queue must not stay busy on a row nobody writes any more.
func TestHandleZCodeStateUpdated_CompactionReasonsPersistNothingAndStillFinishTheTurn(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		reason string
		finish bool
	}{
		{contracts.ZCodeStateReasonCompactStarted, false},
		{contracts.ZCodeStateReasonSessionCompacted, true},
		{contracts.ZCodeStateReasonSessionCompactFailed, true},
		{contracts.ZCodeStateReasonSessionCompactCancelled, true},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			a.Mu.Lock()
			a.compactionSessionID = "sess-1"
			a.Mu.Unlock()
			a.PublishTurnActive()

			a.HandleOutput(zcodeStateLine(t, contracts.ZCodeScopeSession, tc.reason, `{"status":"idle"}`))

			assert.Equal(t, 0, sink.MessageCount(), "the state.updated reason is no row")
			assert.Equal(t, 0, sink.NotificationCount())
			a.Mu.Lock()
			running := a.compactionSessionID
			a.Mu.Unlock()
			active, _ := sink.LastTurnActive()
			if tc.finish {
				assert.Empty(t, running, "a final reason releases the compaction state")
				assert.False(t, active, "a final reason releases the queue turn")
				return
			}
			assert.Equal(t, "sess-1", running, "the start of a rewrite keeps the compaction state")
			assert.True(t, active, "the start of a rewrite keeps the queue turn busy")
		})
	}
}

func TestZCodeModelObservation_DoesNotReuseThePreviousModelsThoughtAxis(t *testing.T) {
	t.Parallel()
	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.Sink{}))
	var first, second zcodeSettingsSnapshot
	require.NoError(t, json.Unmarshal([]byte(`{"model":{"current":{"providerId":"p","modelId":"A"},"available":[{"ref":{"providerId":"p","modelId":"A"}},{"ref":{"providerId":"p","modelId":"B"},"reasoning":{"levels":[{"value":"medium"}],"defaultLevel":"medium"}}]},"thoughtLevel":{"enabled":true,"current":"high","available":[{"value":"high"}]}}`), &first))
	require.NoError(t, json.Unmarshal([]byte(`{"model":{"current":{"providerId":"p","modelId":"B"}}}`), &second))
	a.Mu.Lock()
	a.applySettingsSnapshotLocked(&first)
	a.applySettingsSnapshotLocked(&second)
	a.Mu.Unlock()
	models, current, _ := a.zcodeModelsForUI()
	assert.Equal(t, "p/B", current)
	model := agent.FindAvailableModel(models, current)
	require.NotNil(t, model)
	var levels []string
	for _, level := range model.SupportedEfforts {
		levels = append(levels, level.Id)
	}
	assert.Contains(t, levels, "medium")
	assert.NotContains(t, levels, "high")
}

func TestZCodeSettingsReceipt_CannotRollbackANewerObservation(t *testing.T) {
	t.Parallel()
	for _, axis := range []string{agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPermissionMode} {
		for _, receipt := range []string{"older", "zero", "unversioned", "replacement"} {
			t.Run(axis+" "+receipt, func(t *testing.T) {
				t.Parallel()
				stdin := &zcodeRecordedStdin{}
				a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(&agenttest.Sink{}), stdin)
				a.catalog = zcodeTestCatalog(t, zcodeTwoProviderConfig)
				a.planObserved = true
				done := make(chan error, 1)
				method := MethodSetModel
				if axis == agent.OptionIDEffort {
					method = MethodSetThoughtLevel
				}
				if axis == agent.OptionIDPermissionMode {
					method = MethodSetMode
				}
				go func() {
					switch axis {
					case agent.OptionIDModel:
						_, err := a.applyZCodeModel("builtin:zai/GLM-5.3-Flash", "", zcodeTestRPCTimeout)
						done <- err
					case agent.OptionIDEffort:
						done <- a.applyZCodeThoughtLevel("low", zcodeTestRPCTimeout)
					case agent.OptionIDPermissionMode:
						done <- a.applyZCodeMode("plan", zcodeTestRPCTimeout)
					}
				}()
				request := waitZCodeRequest(t, stdin, method)
				newer := `{"model":{"current":{"providerId":"p","modelId":"B"}},"thoughtLevel":{"enabled":true,"current":"high","available":[{"value":"high"}]},"mode":{"current":"yolo"}}`
				if receipt == "replacement" {
					var snapshot zcodeStateSnapshot
					require.NoError(t, json.Unmarshal([]byte(`{"session":{"sessionId":"sess-1"},"runtime":{"stateRevision":9},"settings":`+newer+`}`), &snapshot))
					a.adoptCompleteZCodeSessionSnapshot(snapshot, true)
				} else {
					a.handleZCodeStateUpdated(json.RawMessage(`{"scope":"session","sessionId":"sess-1","revision":9,"reason":"mode_changed","patch":` + newer + `}`))
				}
				revision := `"runtime":{"stateRevision":8},`
				if receipt == "zero" {
					revision = `"runtime":{"stateRevision":0},`
				}
				if receipt == "unversioned" {
					revision = ""
				}
				if receipt == "replacement" {
					revision = `"runtime":{"stateRevision":100},`
				}
				reply := `{"session":{"sessionId":"sess-1"},` + revision + `"settings":{"model":{"current":{"providerId":"builtin:zai","modelId":"GLM-5.3-Flash"}},"thoughtLevel":{"enabled":true,"current":"low","available":[{"value":"low"}]},"mode":{"current":"build"}}}`
				a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, request), json.RawMessage(reply)))
				err := <-done
				if receipt == "replacement" {
					assert.ErrorIs(t, err, errNoZCodeSession)
				} else {
					require.NoError(t, err)
				}
				a.Mu.Lock()
				assert.Equal(t, "p/B", a.model)
				assert.Equal(t, "high", a.thoughtLevel)
				assert.Equal(t, "yolo", a.mode)
				assert.False(t, a.planEnabled)
				assert.NotContains(t, a.unresolvedSettings, axis)
				a.Mu.Unlock()
			})
		}
	}
}
