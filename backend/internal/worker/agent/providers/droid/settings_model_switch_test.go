package droid

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// D1: Droid is not in Registry.ManagesEffort, so the Worker sends the full merged option
// map including the held effort on a model-only edit. When the new model's ladder does not
// offer that held level, the provider ends the choice (droidEffortUnchosen), sends the
// model alone, persists no effort, and reports Droid's clamped level as observed instead of
// storing it as the user's choice. (This test previously pinned storing Droid's clamp as
// the choice, which violated D1 by persisting a level nobody chose.)
func TestUpdateSettingsModelSwitchEndsUnsupportedHeldLevelAndObservesNativeClamp(t *testing.T) {
	t.Parallel()
	writer := &droidRequestWriter{requests: make(chan droidEnvelope, 1)}
	sink := &agenttest.Sink{}
	processDone := make(chan struct{})
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID: "droid-model-switch-test", Stdin: writer, Ctx: context.Background(), ProcessDone: processDone,
		}),
		sink: agent.NewProviderServices(sink), sessionID: "native-session",
		settings: droidSettings{
			model: "custom:Droid-0", reasoningEffort: "none", effortChoice: droidEffortLevel,
			permissionMode: "default", interactionMode: "auto", autonomyLevel: "off",
		},
		catalog: droidCatalog{models: []droidModel{
			{id: "custom:Droid-0", efforts: []string{"none"}},
			{id: "claude-fable-5.1", efforts: []string{"low", "medium", "high"}},
		}},
	}
	t.Cleanup(func() {
		close(processDone)
		a.Process.Stop()
	})
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	result := make(chan agent.SettingsApplyResult, 1)
	go func() {
		result <- a.UpdateSettings(map[string]string{
			agent.OptionIDModel: "claude-fable-5.1", agent.OptionIDEffort: "none", agent.OptionIDPermissionMode: "default",
		})
	}()
	var request droidEnvelope
	select {
	case request = <-writer.requests:
	case <-deadline.C:
		t.Fatal("Droid did not receive the settings request")
	}
	var params map[string]any
	require.NoError(t, json.Unmarshal(request.Params, &params))
	assert.Equal(t, map[string]any{"modelId": "claude-fable-5.1"}, params, "an unsupported held effort and an unchanged mode are not sent")

	event, err := json.Marshal(map[string]any{
		"type": "settings_updated", "requestId": request.ID,
		"settings": map[string]any{"modelId": "claude-fable-5.1", "reasoningEffort": "medium", "interactionMode": "auto", "autonomyLevel": "off"},
	})
	require.NoError(t, err)
	notification := newDroidEnvelope(droidTypeNotification)
	notification.Method = droidMethodSessionNotif
	notification.Params, err = json.Marshal(map[string]any{"sessionId": "native-session", "notification": json.RawMessage(event)})
	require.NoError(t, err)
	line, err := notification.Marshal()
	require.NoError(t, err)
	a.HandleOutput(line)
	reply := newDroidEnvelope(droidTypeResponse)
	reply.ID = request.ID
	reply.Result = json.RawMessage(`{}`)
	line, err = reply.Marshal()
	require.NoError(t, err)
	a.HandleOutput(line)

	select {
	case applied := <-result:
		assert.True(t, applied.AppliedLive)
		assert.Equal(t, "claude-fable-5.1", applied.ConfirmedOptions()[agent.OptionIDModel])
		assert.NotContains(t, applied.ConfirmedOptions(), agent.OptionIDEffort, "ending the choice reports no confirmed effort")
		assert.Equal(t, "default", applied.ConfirmedOptions()[agent.OptionIDPermissionMode])
	case <-deadline.C:
		t.Fatal("Droid did not settle the settings request")
	}
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the stored row never persists Droid's clamped level as a choice")
	group := droidEffortGroupOf(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "medium", group.GetObservedValue())
}
