package copilot

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/require"
)

// effortIDs lists the ids of a model's effort tiers, in menu order.
func effortIDs(model *agent.ModelInfo) []string {
	var ids []string
	for _, effort := range model.SupportedEfforts {
		ids = append(ids, effort.Id)
	}
	return ids
}

func TestCopilotNativeModelCatalog(t *testing.T) {
	models, err := parseCopilotModels(json.RawMessage(`{"list":[
		{"id":"gpt-5.6-luna","name":"GPT-5.6 Luna","capabilities":{"limits":{"max_context_window_tokens":1050000},"supports":{"reasoning_effort":["none","low","medium","high","xhigh","max","high",""]}}},
		{"id":"plain","capabilities":{"limits":{"max_context_window_tokens":-1}}},
		{"id":"future","capabilities":{"supports":{"reasoning_effort":["future-level","high","another-level"]}}}
	]}`))
	require.NoError(t, err)
	require.Len(t, models, 3)
	require.Equal(t, int64(1050000), models[0].ContextWindow)
	require.Empty(t, models[0].DefaultEffort, "the session catalogue does not specify a default effort")
	require.Equal(t, []string{agent.EffortAuto, "max", "xhigh", "high", "medium", "low", "none"}, effortIDs(models[0]),
		"Auto leads the runtime's tiers, strongest first")
	require.Equal(t, "plain", models[1].DisplayName)
	require.Zero(t, models[1].ContextWindow)
	require.Empty(t, models[1].SupportedEfforts, "a model without tiers offers no Auto either")
	require.Equal(t, []string{agent.EffortAuto, "high", "future-level", "another-level"}, effortIDs(models[2]))
}

// `auto` is LeapMux's own tier. A runtime level of that name would give one option two
// meanings, so the catalog keeps LeapMux's tier alone, and a model whose only level is
// `auto` offers no tier at all.
func TestCopilotNativeModelCatalogKeepsOneAutoTier(t *testing.T) {
	models, err := parseCopilotModels(json.RawMessage(`{"list":[
		{"id":"with-levels","capabilities":{"supports":{"reasoning_effort":["auto","low"]}}},
		{"id":"auto-only","capabilities":{"supports":{"reasoning_effort":["auto"]}}}
	]}`))
	require.NoError(t, err)
	require.Equal(t, []string{agent.EffortAuto, "low"}, effortIDs(models[0]))
	require.Same(t, copilotAutoEffortTier, models[0].SupportedEfforts[0])
	require.Empty(t, models[1].SupportedEfforts)
}

func TestCopilotNativeCatalogReadsSessionModels(t *testing.T) {
	models, err := parseCopilotModels(json.RawMessage(`{"list":[
		{"id":"session-model","name":"Session model","capabilities":{"limits":{"max_context_window_tokens":1050000},"supports":{"reasoning_effort":["none","low","high"]}}},
		{"id":"custom/provider-model","name":"Custom model","capabilities":{"supports":{"reasoning_effort":["custom-level"]}}}
	],"resolvedAuthLogin":"session-account"}`))
	require.NoError(t, err)
	require.Len(t, models, 2)
	require.Equal(t, "session-model", models[0].Id)
	require.Equal(t, int64(1050000), models[0].ContextWindow)
	require.Equal(t, []string{agent.EffortAuto, "high", "low", "none"}, effortIDs(models[0]))
	require.Equal(t, "custom/provider-model", models[1].Id)
	require.Equal(t, []string{agent.EffortAuto, "custom-level"}, effortIDs(models[1]))
}

func TestCopilotNativeModelCatalogRejectsInvalidShapes(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"list":null}`, `{"list":{}}`, `{"models":[]}`,
		`{"list":[{}]}`, `{"list":[{"id":1}]}`,
		`{"list":[{"id":"same"},{"id":"same"}]}`,
		`{"list":[{"id":"bad","capabilities":{"supports":{"reasoning_effort":[1]}}}]}`,
	} {
		_, err := parseCopilotModels(json.RawMessage(raw))
		require.Error(t, err, raw)
	}
	models, err := parseCopilotModels(json.RawMessage(`{"list":[]}`))
	require.NoError(t, err)
	require.Empty(t, models)
}
