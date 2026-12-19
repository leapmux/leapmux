package hermes

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTokenResumeRule(t *testing.T) {
	t.Parallel()
	agenttest.AssertTokenResumeRule(t, Registration().Plugin)
}

func TestChildCapabilities(t *testing.T) {
	t.Parallel()
	agenttest.AssertChildCapabilities(t, Registration().Plugin, (*Agent)(nil))
}

func TestReplyTextConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunReplyTextConformance(t, Registration())
}

func TestMessageResolutionConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunSupplementConformance(t, "hermes_message_content_conformance.json", hermesProvider{}.ResolveProviderData)
}

func TestResolveKeepsAMessageThatIsNoObject(t *testing.T) {
	t.Parallel()
	for _, original := range []string{"not json", "null", "[]"} {
		resolved := hermesProvider{}.ResolveProviderData(agent.MessageContent{Original: []byte(original), Supplemental: []byte(`{"toolCallIndex":1}`)})
		assert.Equal(t, original, string(resolved))
	}
	resolved := hermesProvider{}.ResolveProviderData(agent.MessageContent{Original: []byte(`{"a":1}`), Supplemental: []byte("not json")})
	assert.JSONEq(t, `{"a":1}`, string(resolved))
}

func TestAgentDirectories(t *testing.T) {
	t.Parallel()
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{})
}

func TestClassify(t *testing.T) {
	t.Parallel()
	status := func(kind, text string) object {
		return object{"type": "status.update", "payload": object{"kind": kind, "text": text}}
	}
	update := func(operation string, summary any) object {
		return object{"type": "session.updated", "payload": object{"operation": operation, "summary": summary}}
	}
	complete, incomplete := agent.CompactionBoundaryNotification(), agent.IncompleteCompactionBoundaryNotification()
	retry, none := agent.APIRetryNotification(), agent.NotificationClassification{}
	for name, tc := range map[string]struct {
		event any
		want  agent.NotificationClassification
	}{
		"a compaction in a turn":          {status("compacted", "done"), complete},
		"a compaction of the user":        {update("compress", object{"before": 900, "after": 100}), complete},
		"a compaction without a summary":  {update("compress", nil), complete},
		"nothing to compact":              {update("compress", object{"noop": true}), incomplete},
		"an aborted compaction":           {update("compress", object{"aborted": true}), incomplete},
		"a compaction that would grow":    {update("compress", object{"refused_would_grow": true}), incomplete},
		"a compaction that policy blocks": {update("compress", object{"blocked_by_data_policy": true}), incomplete},
		"another change":                  {update("model", nil), none},
		"a retry of a cycle":              {status("lifecycle", "retrying automatically in 15s (cycle 1/5)"), retry},
		"a retry of a call":               {status("lifecycle", "Retrying in 2s (attempt 2/3)..."), retry},
		"another notice":                  {status("lifecycle", "Switched the model (see /model)"), none},
		"a retry on the wait line":        {object{"type": "thinking.delta", "payload": object{"text": "⏳ waiting on provider — retrying in 2s (attempt 1/3)"}}, retry},
		"a cycle on the wait line":        {object{"type": "thinking.delta", "payload": object{"text": "retrying automatically in 15s (cycle 1/5)"}}, none},
		"the spinner of a terminal UI":    {object{"type": "thinking.delta", "payload": object{"text": "(°ロ°) deliberating..."}}, none},
		"a count in a warning":            {status("warn", "(attempt 2/3)"), none},
		"the output of a command":         {object{"type": "exec", "output": "(attempt 2/3)"}, none},
		"another event":                   {object{"type": "agent.later"}, none},
		"no object":                       {"text", none},
	} {
		assert.Equal(t, tc.want, hermesProvider{}.Classify(agenttest.MustJSON(t, tc.event)), name)
	}
}

func TestTurnEndToolUses(t *testing.T) {
	t.Parallel()
	uses, ok := hermesProvider{}.TurnEndToolUses([]byte(`{"type":"message.complete","num_tool_uses":3}`))
	assert.True(t, ok)
	assert.EqualValues(t, 3, uses)
	for _, raw := range []string{"not json", `{"type":"message.complete"}`, `{"type":"message.complete","num_tool_uses":-1}`, `{"type":"tool.start","num_tool_uses":3}`} {
		_, ok = hermesProvider{}.TurnEndToolUses([]byte(raw))
		assert.False(t, ok, raw)
	}
}

func TestRegistration(t *testing.T) {
	t.Parallel()
	registration := Registration()
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, registration.Provider)
	assert.True(t, registration.Plugin.SupportsFork())
	assert.True(t, registration.ManagesEffort)
	require.Len(t, registration.OptionGroups, 1)
	modes := registration.OptionGroups[0]
	assert.Equal(t, []string{"ask", "yolo"}, agenttest.OptionIDs(modes.GetOptions()))
	assert.NotContains(t, registration.PermissionPresets, agent.PermissionPresetSmart, "the smart approval of Hermes belongs to the whole profile")
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "yolo"}, map[string]string(registration.PermissionPresets[agent.PermissionPresetBypass]))
	assert.Equal(t, "ask", registration.PermissionDefaults.Fallback)
	assert.Equal(t, "hermes", registration.AgentDir.Prefix)
}

func TestConvertModelOptions(t *testing.T) {
	t.Parallel()
	var options modelOptions
	require.NoError(t, json.Unmarshal([]byte(`{"model":"m1","provider":"acme","providers":[
		{"slug":"acme","name":"Acme","authenticated":true,"models":["m1","org/m2","m1","gone"],"unavailable_models":["gone"],
		 "capabilities":{"m1":{"fast":true,"reasoning":true,"reasoning_efforts":["high","none",""],"can_disable_reasoning":true,"context_window":1000},
		                 "org/m2":{"reasoning":true,"reasoning_efforts":["low"],"can_disable_reasoning":false}}},
		{"slug":"signed-out","authenticated":false,"models":["x"]},
		{"slug":"bad/slug","models":["x"]},
		{"slug":"","models":["x"]},
		{"slug":"bare","models":["unknown",""]}]}`), &options))
	catalog := convertModelOptions(options, modelRef{provider: "acme", model: "m1"})
	assert.Equal(t, []string{"acme/m1", "acme/org/m2", "bare/unknown"}, modelIDs(catalog))
	assert.Equal(t, map[string]bool{"acme/m1": true, "acme/org/m2": false, "bare/unknown": false}, catalog.fast)
	first := catalog.find(modelRef{provider: "acme", model: "m1"})
	assert.Equal(t, "m1", first.DisplayName)
	assert.Equal(t, "Acme", first.Description)
	assert.EqualValues(t, 1000, first.ContextWindow)
	assert.Equal(t, []string{"auto", "high", "none"}, effortIDs(first))
	assert.Equal(t, []string{"auto", "low"}, effortIDs(catalog.models[1]))
	assert.Equal(t, append([]string{"auto"}, hermesEfforts...), effortIDs(catalog.models[2]), "a model without an entry takes every level")
	assert.Equal(t, "bare", catalog.models[2].Description)

	assert.True(t, catalog.offersEffort(modelRef{"acme", "org/m2"}, "low"))
	assert.False(t, catalog.offersEffort(modelRef{"acme", "org/m2"}, "none"))
	assert.False(t, catalog.offersEffort(modelRef{"acme", "absent"}, "low"))

	catalog = convertModelOptions(options, modelRef{provider: "custom", model: "mine"})
	assert.Equal(t, "custom/mine", modelIDs(catalog)[0], "the model of the session stays in the list")
	assert.Empty(t, convertModelOptions(modelOptions{}, modelRef{}).models)
}

func modelIDs(catalog modelCatalog) []string {
	var ids []string
	for _, model := range catalog.models {
		ids = append(ids, model.Id)
	}
	return ids
}

func effortIDs(model *agent.ModelInfo) []string {
	var ids []string
	for _, effort := range model.SupportedEfforts {
		ids = append(ids, effort.Id)
	}
	return ids
}

func TestParseModelRef(t *testing.T) {
	t.Parallel()
	ref, err := parseModelRef("openrouter/anthropic/claude-opus-5")
	require.NoError(t, err)
	assert.Equal(t, modelRef{provider: "openrouter", model: "anthropic/claude-opus-5"}, ref)
	assert.Equal(t, "openrouter/anthropic/claude-opus-5", ref.id())
	for _, id := range []string{"", "model", "/model", "provider/"} {
		_, err := parseModelRef(id)
		assert.Error(t, err, id)
	}
	assert.Empty(t, modelRef{provider: "acme"}.id())
}
