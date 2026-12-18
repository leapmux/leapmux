package acp

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
)

// Hooks that state no sink and no model keep what the start gave the base, and
// every other hook takes effect.
func TestApplyHooksKeepsTheLaunchSinkAndModelWhenTheHooksStateNone(t *testing.T) {
	t.Parallel()

	launchSink := agent.NewProviderServices(&agenttest.Sink{})
	b := &Base{sink: launchSink, model: "launch-model"}
	b.applyHooks(Hooks{ModeChannel: ModeChannelPrimaryAgent, PreferredFirstMode: "safe"})

	// == compares the sink pointers. An equality of two empty sinks holds for two
	// different sinks too, so it would prove nothing.
	assert.True(t, b.sink == launchSink, "the launch sink stays")
	assert.Equal(t, "launch-model", b.model)
	assert.Equal(t, ModeChannelPrimaryAgent, b.hooks.ModeChannel)
	assert.Equal(t, "safe", b.hooks.PreferredFirstMode)
}

// A hook sink and an initial model replace the launch values. The kept hooks
// hold neither, because the base changes both fields after the start.
func TestApplyHooksReplacesTheSinkAndModelAndKeepsNoCopy(t *testing.T) {
	t.Parallel()

	launchSink := agent.NewProviderServices(&agenttest.Sink{})
	wrapped := agent.NewProviderServices(&agenttest.Sink{})
	b := &Base{sink: launchSink, model: "launch-model"}
	b.applyHooks(Hooks{Sink: wrapped, InitialModel: "normalized-model"})

	assert.True(t, b.sink == wrapped, "the hook sink replaces the launch sink")
	assert.Equal(t, "normalized-model", b.model)
	assert.Nil(t, b.hooks.Sink, "the kept hooks hold no copy of the sink")
	assert.Empty(t, b.hooks.InitialModel, "the kept hooks hold no copy of the model")
}

func TestSteerTargetTracksThePromptSession(t *testing.T) {
	t.Parallel()
	b := &Base{sessionID: "session-1"}
	active, session := b.SteerTarget()
	assert.False(t, active)
	assert.Equal(t, "session-1", session)
	b.promptActive = true
	active, session = b.SteerTarget()
	assert.True(t, active)
	assert.Equal(t, "session-1", session)
	b.clearActivePrompt()
	active, _ = b.SteerTarget()
	assert.False(t, active)
}

// The setters record what a provider wrote to the session itself, and
// AvailableModes returns the list that the session offers.
func TestProviderWritesToTheBaseState(t *testing.T) {
	t.Parallel()

	b := &Base{}
	b.SetCurrentModel("model-1")
	b.SetPermissionMode("normal")
	assert.Equal(t, "model-1", b.model)
	assert.Equal(t, "normal", b.permissionMode)

	assert.Empty(t, b.AvailableModes())
	modes := []*leapmuxv1.AvailableOption{{Id: "normal"}, {Id: "goal"}}
	b.availableModes = modes
	assert.Equal(t, modes, b.AvailableModes())
}

func TestCurrentModelReadsTheConfirmedSessionValue(t *testing.T) {
	t.Parallel()
	b := &Base{}
	assert.Empty(t, b.CurrentModel())
	b.SetCurrentModel("voice/provider")
	assert.Equal(t, "voice/provider", b.CurrentModel())
	b.SetCurrentModel("")
	assert.Empty(t, b.CurrentModel())
}
