package letta

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestLettaModelUpdateRejectsUnconfirmedSnapshots(t *testing.T) {
	t.Parallel()
	for name, alter := range map[string]func(map[string]any){
		"another runtime": func(reply map[string]any) {
			reply["runtime"] = map[string]string{"agent_id": "foreign", "conversation_id": "foreign"}
		},
		"absent model":       func(reply map[string]any) { delete(reply, "model_handle") },
		"absent settings":    func(reply map[string]any) { delete(reply, "model_settings") },
		"malformed settings": func(reply map[string]any) { reply["model_settings"] = []string{"high"} },
		"another command":    func(reply map[string]any) { reply["type"] = "conversation_update_response" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, a := openedAgent(t)
			configureLettaEffortTest(a)
			returned := make(chan agent.SettingsApplyResult, 1)
			go func() { returned <- a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "openai/two"}) }()
			command := fake.nextCommand(t)
			require.Equal(t, "update_model", command["type"])
			reply := map[string]any{
				"type": "update_model_response", "request_id": command["request_id"], "success": true,
				"runtime": command["runtime"], "model_handle": "openai/two", "model_settings": map[string]any{"reasoning_effort": "high"},
			}
			alter(reply)
			raw, err := json.Marshal(reply)
			require.NoError(t, err)
			fake.replies <- raw
			result := waitModeResult(t, returned)
			assert.False(t, result.AppliedLive)
			assert.Empty(t, result.ConfirmedOptions())
			assert.Equal(t, "openai/one", a.settings.model)
			assert.Equal(t, "low", a.settings.reasoningLevel)
		})
	}
}

// newLettaModelSwitchAgent returns an agent on model whose effort LeapMux chose as
// held, or that nobody chose when held is "". A held Auto runs over a record with no
// level. The catalog offers openai/one with a Low, a Medium and a High preset,
// openai/two with a Low and a High preset, and custom/plain with no preset.
func newLettaModelSwitchAgent(t *testing.T, model, held string) (*fakeAppServer, *Agent) {
	t.Helper()
	return newLettaModelSwitchAgentWithSink(t, &agenttest.Sink{}, model, held)
}

// newLettaModelSwitchAgentWithSink is newLettaModelSwitchAgent for a test that reads
// the settings refreshes.
func newLettaModelSwitchAgentWithSink(t *testing.T, sink *agenttest.Sink, model, held string) (*fakeAppServer, *Agent) {
	t.Helper()
	fake, a := newFakeAppServerWithSink(t, sink)
	a.Mu.Lock()
	a.agentID = "agent-local-1"
	a.conversationID = "local-conv-1"
	a.settings.model = model
	a.settings.selection = held
	if held != agent.EffortAuto {
		a.settings.reasoningLevel = held
	}
	a.catalog.models = []lettaModel{
		{id: "openai/one", variants: []lettaModelVariant{
			{id: "one-low", effort: "low", providerType: "openai"},
			{id: "one-medium", effort: "medium", providerType: "openai"},
			{id: "one-high", effort: "high", providerType: "openai"},
		}},
		{id: "openai/two", variants: []lettaModelVariant{
			{id: "two-low", effort: "low", providerType: "openai"},
			{id: "two-high", effort: "high", providerType: "openai"},
		}},
		{id: "custom/plain", variants: []lettaModelVariant{{id: "plain"}}},
	}
	a.Mu.Unlock()
	return fake, a
}

// replyLettaModelUpdate answers an update_model command with the model settings that
// the applied preset gives: provider_type and the effort applied.
func replyLettaModelUpdate(fake *fakeAppServer, command map[string]any, applied string) {
	fake.replies <- []byte(fmt.Sprintf(`{"type":"update_model_response","request_id":%q,"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"},"success":true,"model_handle":"openai/two","model_settings":{"provider_type":"openai","reasoning_effort":%q}}`, command["request_id"], applied))
}

// lettaObservedEffort returns the observed value of the effort group: the level that
// runs while nobody chose one.
func lettaObservedEffort(a *Agent) string {
	for _, group := range a.OptionGroups() {
		if group.GetId() == agent.OptionIDEffort {
			return group.GetObservedValue()
		}
	}
	return ""
}

// A model switch selects a native preset. The reply, not the request, confirms effort.
// A level that the reply states with no choice from LeapMux is observed, not stored.
func TestLettaModelSwitchConfirmsNativeEffort(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		from    string
		held    string
		options optionmap.Map
		variant string
		applied string
		// confirmed is the effort that the result confirms, "" for none; observed is
		// the level that runs while nobody chose one.
		confirmed, observed string
	}{
		"a stored effort travels with the model": {
			held:    "high",
			options: optionmap.Map{agent.OptionIDModel: "openai/two", agent.OptionIDEffort: "high"},
			variant: "two-high", applied: "high", confirmed: "high",
		},
		// A plan passes only its own axes, so a missing effort is no choice.
		"a model-only edit keeps a held level that the new model offers": {
			held:    "high",
			options: optionmap.Map{agent.OptionIDModel: "openai/two"},
			variant: "two-high", applied: "high", confirmed: "high",
		},
		// The Worker clears a held level that the new model lacks. Letta Code then applies
		// the handle's own entry, and the reply states its level.
		"a model-only edit drops a held level that the new model lacks": {
			held:    "medium",
			options: optionmap.Map{agent.OptionIDModel: "openai/two"},
			applied: "low", observed: "low",
		},
		// A model with no preset offers no level, so the level of its reply is no choice.
		"a model-only edit drops a level that the old model did not offer": {
			from:    "custom/plain",
			held:    "high",
			options: optionmap.Map{agent.OptionIDModel: "openai/two"},
			applied: "low", observed: "low",
		},
		"a model-only edit with no choice observes the level of the new model": {
			options: optionmap.Map{agent.OptionIDModel: "openai/two"},
			applied: "low", observed: "low",
		},
		"an empty effort is no request": {
			held:    "high",
			options: optionmap.Map{agent.OptionIDModel: "openai/two", agent.OptionIDEffort: ""},
			variant: "two-high", applied: "high", confirmed: "high",
		},
		// A choice existed, so the level that the native store settles on stays the effort.
		"the native reply overrides the requested effort": {
			held:    "high",
			options: optionmap.Map{agent.OptionIDModel: "openai/two", agent.OptionIDEffort: "high"},
			variant: "two-high", applied: "low", confirmed: "low",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			from := tc.from
			if from == "" {
				from = "openai/one"
			}
			fake, a := newLettaModelSwitchAgent(t, from, tc.held)
			returned := make(chan agent.SettingsApplyResult, 1)
			go func() { returned <- a.UpdateSettings(tc.options) }()

			command := fake.nextCommand(t)
			require.Equal(t, "update_model", command["type"])
			payload, ok := command["payload"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "openai/two", payload["model_handle"])
			assert.NotContains(t, payload, "reasoning_effort", "ordinary model handles ignore this field")
			if tc.variant == "" {
				assert.NotContains(t, payload, "model_id")
			} else {
				assert.Equal(t, tc.variant, payload["model_id"])
			}
			replyLettaModelUpdate(fake, command, tc.applied)
			select {
			case result := <-returned:
				assert.Equal(t, "openai/two", result.ConfirmedOptions()[agent.OptionIDModel])
				assert.Equal(t, tc.confirmed, result.ConfirmedOptions()[agent.OptionIDEffort])
				assert.Equal(t, tc.observed, lettaObservedEffort(a))
			case <-time.After(30 * time.Second):
				t.Fatal("UpdateSettings did not return after the native model reply")
			}
		})
	}
}

// The Worker publishes the option groups again only after a settings refresh, so a
// switch that moves the observed level sends one. It carries no effort, because
// nobody chose one.
func TestLettaModelSwitchPublishesTheObservedLevel(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	fake, a := newLettaModelSwitchAgentWithSink(t, sink, "openai/one", "")
	returned := make(chan agent.SettingsApplyResult, 1)
	go func() { returned <- a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "openai/two"}) }()
	command := fake.nextCommand(t)
	require.Equal(t, "update_model", command["type"])
	replyLettaModelUpdate(fake, command, "low")
	result := waitModeResult(t, returned)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
	assert.Equal(t, "low", lettaObservedEffort(a))
	require.Equal(t, 1, sink.SettingsRefreshCount(), "the new observed level needs a published catalog")
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the refresh stores no level that nobody chose")
}

// update_model applies a preset of the new model, and the native store replaces the
// conversation's settings, so the nulls of Auto do not survive the switch. Auto then
// clears the effort again for the new model.
func TestLettaModelSwitchKeepsAuto(t *testing.T) {
	t.Parallel()
	for name, options := range map[string]optionmap.Map{
		"with Auto in the request": {agent.OptionIDModel: "openai/two", agent.OptionIDEffort: agent.EffortAuto},
		"with the model alone":     {agent.OptionIDModel: "openai/two"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, a := newLettaModelSwitchAgent(t, "openai/one", agent.EffortAuto)
			returned := make(chan agent.SettingsApplyResult, 1)
			go func() { returned <- a.UpdateSettings(options) }()

			command := fake.nextCommand(t)
			require.Equal(t, "update_model", command["type"])
			payload, ok := command["payload"].(map[string]any)
			require.True(t, ok)
			assert.NotContains(t, payload, "model_id", "Auto selects no preset")
			replyLettaModelUpdate(fake, command, "low")
			info := nextLettaCommandBefore(t, fake, returned, "the Auto reset after the model switch")
			written := answerLettaEffortWrite(t, fake, info, "openai/two", map[string]any{"provider_type": "openai", "reasoning_effort": "low"}, "")
			assert.Equal(t, map[string]any{"reasoning_effort": nil}, written["reasoning"], "the reset clears the level that the preset applied")
			assert.Contains(t, written, "reasoning_effort")
			assert.Nil(t, written["reasoning_effort"])

			result := waitModeResult(t, returned)
			assert.True(t, result.AppliedLive)
			assert.Equal(t, "openai/two", result.ConfirmedOptions()[agent.OptionIDModel])
			assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort], "Auto stays selected after the switch")
		})
	}

	t.Run("a refused reset reports the level that runs", func(t *testing.T) {
		t.Parallel()
		fake, a := newLettaModelSwitchAgent(t, "openai/one", agent.EffortAuto)
		returned := make(chan agent.SettingsApplyResult, 1)
		go func() {
			returned <- a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "openai/two", agent.OptionIDEffort: agent.EffortAuto})
		}()
		command := fake.nextCommand(t)
		require.Equal(t, "update_model", command["type"])
		replyLettaModelUpdate(fake, command, "low")
		info := nextLettaCommandBefore(t, fake, returned, "the Auto reset after the model switch")
		answerLettaEffortWrite(t, fake, info, "openai/two", map[string]any{"provider_type": "openai", "reasoning_effort": "low"}, "effort refused")

		result := waitModeResult(t, returned)
		assert.Equal(t, "openai/two", result.ConfirmedOptions()[agent.OptionIDModel])
		assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort], "the preset level runs, so the result never reports Auto")
	})
}
