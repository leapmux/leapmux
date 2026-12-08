package letta

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestLettaStartupAppliesExplicitEffort(t *testing.T) {
	t.Parallel()
	fake, a := newFakeAppServer(t)
	options := newTestOptions()
	options.Options[agent.OptionIDModel] = "openai/one"
	options.Options[agent.OptionIDEffort] = "high"
	returned := make(chan error, 1)
	go func() { returned <- a.openConversation(options) }()
	start := fake.nextCommand(t)
	require.Equal(t, "runtime_start", start["type"])
	replyLettaSettings(t, fake, start, map[string]any{
		"runtime":      map[string]string{"agent_id": "agent-local-1", "conversation_id": "local-conv-1"},
		"agent":        map[string]any{"id": "agent-local-1", "model": "openai/one"},
		"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1"},
	})
	catalog := fake.nextCommand(t)
	require.Equal(t, "list_models", catalog["type"])
	replyLettaSettings(t, fake, catalog, map[string]any{"entries": []any{
		map[string]any{"id": "one-high", "handle": "openai/one", "updateArgs": map[string]any{"reasoning_effort": "high"}},
	}})
	ctx := testutil.DeadlineContext(t)
	select {
	case err := <-returned:
		t.Fatalf("startup returned before applying its explicit effort: %v", err)
	case info := <-fake.commands:
		require.Equal(t, "app_server_info", info["type"])
		replyLettaSettings(t, fake, info, map[string]any{"backend": "local"})
	case <-ctx.Done():
		t.Fatal("startup never applied its explicit effort")
	}
	base := fake.nextCommand(t)
	require.Equal(t, "agent_retrieve", base["type"])
	replyLettaSettings(t, fake, base, map[string]any{"agent": map[string]any{"id": "agent-local-1", "model": "openai/one"}})
	read := fake.nextCommand(t)
	require.Equal(t, "conversation_retrieve", read["type"])
	replyLettaSettings(t, fake, read, map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1"}})
	write := fake.nextCommand(t)
	require.Equal(t, "conversation_update", write["type"])
	body, ok := write["body"].(map[string]any)
	require.True(t, ok)
	settings, ok := body["model_settings"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "high", settings["reasoning_effort"])
	replyLettaSettings(t, fake, write, map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1", "model_settings": settings}})
	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("startup did not return after confirming its effort")
	}
	assert.Equal(t, "high", a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
}

// nextLettaCommandBefore returns the next command, and fails when the call that
// the test waits on returns before it sends what.
func nextLettaCommandBefore[T any](t *testing.T, fake *fakeAppServer, returned <-chan T, what string) map[string]any {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	select {
	case command := <-fake.commands:
		return command
	case value := <-returned:
		t.Fatalf("the call returned before %s: %v", what, value)
	case <-ctx.Done():
		t.Fatalf("the driver never sent %s", what)
	}
	return nil
}

// answerLettaEffortWrite answers the effort write that starts with info on the local
// backend: the agent read, the conversation read, whose record holds model and
// settings, and the conversation update. It returns the model settings that the
// update sends. It confirms them, or refuses them with the error refusal.
func answerLettaEffortWrite(t *testing.T, fake *fakeAppServer, info map[string]any, model string, settings map[string]any, refusal string) map[string]any {
	t.Helper()
	require.Equal(t, "app_server_info", info["type"])
	replyLettaSettings(t, fake, info, map[string]any{"backend": "local"})
	base := fake.nextCommand(t)
	require.Equal(t, "agent_retrieve", base["type"])
	replyLettaSettings(t, fake, base, map[string]any{"agent": map[string]any{"id": "agent-local-1", "model": model}})
	read := fake.nextCommand(t)
	require.Equal(t, "conversation_retrieve", read["type"])
	replyLettaSettings(t, fake, read, map[string]any{"conversation": map[string]any{
		"id": "local-conv-1", "agent_id": "agent-local-1", "model": model, "model_settings": settings,
	}})
	write := fake.nextCommand(t)
	require.Equal(t, "conversation_update", write["type"])
	body, ok := write["body"].(map[string]any)
	require.True(t, ok)
	written, ok := body["model_settings"].(map[string]any)
	require.True(t, ok)
	if refusal != "" {
		replyLettaSettings(t, fake, write, map[string]any{"success": false, "error": refusal})
		return written
	}
	replyLettaSettings(t, fake, write, map[string]any{"conversation": map[string]any{
		"id": "local-conv-1", "agent_id": "agent-local-1", "model": model, "model_settings": written,
	}})
	return written
}

// startLettaConversation starts openConversation with options, and answers the
// runtime_start with a conversation whose record holds settings, then the model
// catalog of openai/one with a Low and a High preset.
func startLettaConversation(t *testing.T, fake *fakeAppServer, a *Agent, options agent.Options, settings map[string]any) <-chan error {
	t.Helper()
	returned := make(chan error, 1)
	go func() { returned <- a.openConversation(options) }()
	start := fake.nextCommand(t)
	require.Equal(t, "runtime_start", start["type"])
	conversation := map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1", "model": "openai/one"}
	if settings != nil {
		conversation["model_settings"] = settings
	}
	replyLettaSettings(t, fake, start, map[string]any{
		"runtime":      map[string]string{"agent_id": "agent-local-1", "conversation_id": "local-conv-1"},
		"agent":        map[string]any{"id": "agent-local-1", "model": "openai/one"},
		"conversation": conversation,
	})
	catalog := fake.nextCommand(t)
	require.Equal(t, "list_models", catalog["type"])
	replyLettaSettings(t, fake, catalog, map[string]any{"entries": []any{
		map[string]any{"id": "one-low", "handle": "openai/one", "updateArgs": map[string]any{"reasoning_effort": "low", "provider_type": "openai"}},
		map[string]any{"id": "one-high", "handle": "openai/one", "updateArgs": map[string]any{"reasoning_effort": "high", "provider_type": "openai"}},
	}})
	return returned
}

// waitLettaStartup waits for openConversation to return.
func waitLettaStartup(t *testing.T, returned <-chan error) error {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	select {
	case err := <-returned:
		return err
	case <-ctx.Done():
		t.Fatal("startup did not return")
		return nil
	}
}

// A stored Auto is a choice. The conversation record can hold a level, after an
// effort change while the agent was stopped: startup then writes the Auto reset.
func TestLettaStartupStatesAutoOverALevel(t *testing.T) {
	t.Parallel()
	settings := map[string]any{"provider_type": "openai", "reasoning_effort": "high"}
	fake, a := newFakeAppServer(t)
	options := newTestOptions()
	options.Options[agent.OptionIDModel] = "openai/one"
	options.Options[agent.OptionIDEffort] = agent.EffortAuto
	returned := startLettaConversation(t, fake, a, options, settings)
	info := nextLettaCommandBefore(t, fake, returned, "the Auto reset")
	written := answerLettaEffortWrite(t, fake, info, "openai/one", settings, "")
	assert.Equal(t, map[string]any{"reasoning_effort": nil}, written["reasoning"], "Auto clears every effort field")
	require.NoError(t, waitLettaStartup(t, returned))
	assert.Equal(t, agent.EffortAuto, a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort], "the readback keeps the stored Auto")
}

// A record whose effort fields are null or absent already runs the model's default,
// so a startup with Auto stored sends no reset: it records the Auto request only.
func TestLettaStartupKeepsAutoOverTheModelDefault(t *testing.T) {
	t.Parallel()
	for name, settings := range map[string]map[string]any{
		"over a record with nulls":       {"provider_type": "openai", "reasoning": map[string]any{"reasoning_effort": nil}, "reasoning_effort": nil},
		"over a record with no effort":   {"provider_type": "openai"},
		"over a record with no settings": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, a := newFakeAppServer(t)
			options := newTestOptions()
			options.Options[agent.OptionIDModel] = "openai/one"
			options.Options[agent.OptionIDEffort] = agent.EffortAuto
			returned := startLettaConversation(t, fake, a, options, settings)
			require.NoError(t, waitLettaStartup(t, returned))
			select {
			case command := <-fake.commands:
				t.Fatalf("startup over the model's default sent a settings command: %v", command["type"])
			default:
			}
			assert.Equal(t, agent.EffortAuto, a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort], "the readback keeps the stored Auto")
		})
	}
}

// Letta Code has no configuration level for effort. A new agent's record holds no
// effort field, so the agent reports no effort: nobody chose one, and nothing
// turns that into Auto. A record with a level, such as a server default, runs that
// level, which is observed and never stored.
func TestLettaNewAgentReportsNoEffort(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		settings map[string]any
		observed string
	}{
		"a record with no effort field": {settings: map[string]any{"provider_type": "openai", "max_tokens": 7000}},
		"a record with a level":         {settings: map[string]any{"provider_type": "openai", "reasoning_effort": "high"}, observed: "high"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, a := newFakeAppServer(t)
			options := newTestOptions()
			options.Options[agent.OptionIDModel] = "openai/one"
			returned := startLettaConversation(t, fake, a, options, tc.settings)
			require.NoError(t, waitLettaStartup(t, returned))
			select {
			case command := <-fake.commands:
				t.Fatalf("startup with no effort sent a settings command: %v", command["type"])
			default:
			}
			assert.NotContains(t, a.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort, "the readback reports no effort")
			effort := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, effort, "the model still offers its levels")
			assert.Empty(t, effort.GetCurrentValue(), "no level is selected")
			assert.Equal(t, tc.observed, effort.GetObservedValue(), "the level that runs is observed")
		})
	}
}

// configureLettaEffortTest gives the agent the level Low, which LeapMux chose.
func configureLettaEffortTest(a *Agent) {
	a.settings.model = "openai/one"
	a.settings.selection = "low"
	a.settings.reasoningLevel = "low"
	a.catalog.models = []lettaModel{{id: "openai/one", displayName: "One", variants: []lettaModelVariant{
		{id: "one-low", effort: "low", providerType: "openai"},
		{id: "one-high", effort: "high", providerType: "openai"},
	}}}
}

func replyLettaSettings(t *testing.T, fake *fakeAppServer, command map[string]any, fields map[string]any) {
	t.Helper()
	fields["type"] = command["type"].(string) + "_response"
	fields["request_id"] = command["request_id"]
	if _, present := fields["success"]; !present {
		fields["success"] = true
	}
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	fake.replies <- raw
}

func TestLettaEffortPreservesNativeSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		backend string
		effort  string
		applied string
	}{
		{"local high", "local", "high", "high"},
		{"API high", "api", "high", "high"},
		{"native normalizes the request", "local", "high", "low"},
		{"local reset", "local", agent.EffortAuto, agent.EffortAuto},
		{"API reset", "api", agent.EffortAuto, agent.EffortAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, a := openedAgent(t)
			configureLettaEffortTest(a)
			returned := make(chan agent.SettingsApplyResult, 1)
			go func() { returned <- a.UpdateSettings(map[string]string{agent.OptionIDEffort: tc.effort}) }()
			info := fake.nextCommand(t)
			require.Equal(t, "app_server_info", info["type"])
			replyLettaSettings(t, fake, info, map[string]any{"backend": tc.backend})
			base := fake.nextCommand(t)
			require.Equal(t, "agent_retrieve", base["type"])
			assert.Equal(t, "agent-local-1", base["agent_id"])
			replyLettaSettings(t, fake, base, map[string]any{"agent": map[string]any{
				"id": "agent-local-1", "model": "openai/one",
				"model_settings": map[string]any{"provider_type": "openai", "max_tokens": 7000, "reasoning": map[string]any{"reasoning_effort": "low", "summary": "detailed"}},
			}})
			read := fake.nextCommand(t)
			require.Equal(t, "conversation_retrieve", read["type"])
			assert.Equal(t, "local-conv-1", read["conversation_id"])
			existing := map[string]any{"provider_type": "openai", "max_tokens": 9000, "verbosity": "low", "custom": map[string]any{"zero": 0, "enabled": false}, "context_window_limit": 200000}
			replyLettaSettings(t, fake, read, map[string]any{"conversation": map[string]any{
				"id": "local-conv-1", "agent_id": "agent-local-1", "model_settings": existing,
			}})
			write := fake.nextCommand(t)
			require.Equal(t, "conversation_update", write["type"])
			assert.Equal(t, "local-conv-1", write["conversation_id"])
			body, ok := write["body"].(map[string]any)
			require.True(t, ok)
			assert.NotContains(t, body, "model")
			assert.NotContains(t, body, "context_window_limit")
			settings, ok := body["model_settings"].(map[string]any)
			require.True(t, ok)
			for key, value := range existing {
				raw, err := json.Marshal(value)
				require.NoError(t, err)
				actual, err := json.Marshal(settings[key])
				require.NoError(t, err)
				assert.JSONEq(t, string(raw), string(actual), "preserve %s", key)
			}
			var effort any = tc.effort
			if tc.effort == agent.EffortAuto {
				effort = nil
			}
			assert.Equal(t, map[string]any{"reasoning_effort": effort, "summary": "detailed"}, settings["reasoning"])
			if tc.backend == "local" {
				assert.Contains(t, settings, "reasoning_effort")
				assert.Equal(t, effort, settings["reasoning_effort"])
			} else {
				assert.NotContains(t, settings, "reasoning_effort")
			}
			select {
			case <-returned:
				t.Fatal("the requested effort was confirmed before the native update reply")
			default:
			}
			var nativeEffort any = tc.applied
			if tc.applied == agent.EffortAuto {
				nativeEffort = nil
			}
			settings["reasoning"] = map[string]any{"reasoning_effort": nativeEffort, "summary": "detailed"}
			if tc.backend == "local" {
				settings["reasoning_effort"] = nativeEffort
			}
			replyLettaSettings(t, fake, write, map[string]any{"conversation": map[string]any{
				"id": "local-conv-1", "agent_id": "agent-local-1", "model_settings": settings,
			}})
			result := waitModeResult(t, returned)
			assert.True(t, result.AppliedLive)
			assert.Equal(t, tc.applied, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, "openai/one", a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDModel])
		})
	}
}

func TestLettaEffortRejectsUnconfirmedWrites(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		fields  map[string]any
		refused bool
	}{
		{"missing success", map[string]any{"success": nil}, false},
		{"native refusal", map[string]any{"success": false, "error": "effort refused"}, true},
		{"missing record", map[string]any{}, false},
		{"foreign conversation", map[string]any{"conversation": map[string]any{"id": "foreign", "agent_id": "agent-local-1", "model_settings": map[string]any{"reasoning_effort": "high"}}}, false},
		{"foreign agent", map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "foreign", "model_settings": map[string]any{"reasoning_effort": "high"}}}, false},
		{"missing settings", map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1"}}, false},
		{"missing effort", map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1", "model_settings": map[string]any{"provider_type": "openai"}}}, false},
		{"invalid effort", map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1", "model_settings": map[string]any{"reasoning_effort": 7}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, a := openedAgent(t)
			configureLettaEffortTest(a)
			returned := make(chan agent.SettingsApplyResult, 1)
			go func() { returned <- a.UpdateSettings(map[string]string{agent.OptionIDEffort: "high"}) }()
			info := fake.nextCommand(t)
			require.Equal(t, "app_server_info", info["type"])
			replyLettaSettings(t, fake, info, map[string]any{"backend": "local"})
			base := fake.nextCommand(t)
			require.Equal(t, "agent_retrieve", base["type"])
			replyLettaSettings(t, fake, base, map[string]any{"agent": map[string]any{"id": "agent-local-1", "model": "openai/one", "model_settings": map[string]any{"provider_type": "openai", "reasoning_effort": "low"}}})
			read := fake.nextCommand(t)
			require.Equal(t, "conversation_retrieve", read["type"])
			replyLettaSettings(t, fake, read, map[string]any{"conversation": map[string]any{"id": "local-conv-1", "agent_id": "agent-local-1"}})
			write := fake.nextCommand(t)
			require.Equal(t, "conversation_update", write["type"])
			replyLettaSettings(t, fake, write, tc.fields)
			result := waitModeResult(t, returned)
			assert.Equal(t, tc.refused, result.AppliedLive)
			assert.NotEqual(t, "high", result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, "low", a.settings.reasoningLevel)
		})
	}
}

func TestLettaRestoresNativeModelSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		conversation string
		want         string
	}{
		{"inherits agent effort", `{}`, "high"},
		{"conversation overrides agent", `{"model":"openai/one","model_settings":{"reasoning":{"reasoning_effort":"low"}}}`, "low"},
		// The reset runs the model's default. Only LeapMux's own Auto request reads as
		// Auto, and a startup with Auto stored records it (openConversation).
		{"explicit reset overrides agent", `{"model_settings":{"reasoning":null,"reasoning_effort":null}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, a := openedAgent(t)
			configureLettaEffortTest(a)
			a.settings.model = "stale-model"
			a.settings.reasoningLevel = "stale-effort"
			var conversation map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.conversation), &conversation))
			conversation["id"] = "local-conv-1"
			conversation["agent_id"] = "agent-local-1"
			raw, err := json.Marshal(map[string]any{
				"type": "runtime_start_response", "success": true,
				"runtime":      map[string]string{"agent_id": "agent-local-1", "conversation_id": "local-conv-1"},
				"agent":        map[string]any{"id": "agent-local-1", "model": "openai/one", "model_settings": map[string]any{"provider_type": "openai", "reasoning": map[string]any{"reasoning_effort": "high"}}},
				"conversation": conversation,
			})
			require.NoError(t, err)
			a.handleFrame(raw)
			assert.Equal(t, "openai/one", a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDModel])
			assert.Equal(t, tc.want, a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
		})
	}
}
