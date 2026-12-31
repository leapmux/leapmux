package copilot

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestCopilotSideQuestionConfigIsolationAndStreaming(t *testing.T) {
	t.Parallel()

	for _, bad := range []agent.Options{
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: "sess-1"}},
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitFork, SessionID: "sess-1"}},
		{SideQuestion: true, AdditionalDirs: []string{"/extra"}},
		{SideQuestion: true, LoginShell: true},
	} {
		_, err := Start(t.Context(), bad, agent.NewProbeProviderServices())
		require.Error(t, err)
	}

	cfg := newCopilotSessionConfig(agent.Options{WorkingDir: "/project", SideQuestion: true}, "side-1", false)
	assert.False(t, cfg.EnableConfigDiscovery)
	assert.False(t, cfg.Skills.Enabled)
	assert.False(t, cfg.State.EnableCrossSessionStore)
	require.NotNil(t, cfg.State.Memory)
	assert.False(t, cfg.State.Memory.Enabled)
	assert.False(t, cfg.Extensions.Enabled)
	assert.False(t, cfg.Interaction.RequestElicitation)
	assert.False(t, cfg.Events.IncludeSubAgentStreamingEvents)
	assert.Empty(t, cfg.Experiments.Flags)

	var streamed []string
	sink := agent.NewProbeProviderServices()
	a := &Agent{
		sink: sink,
		opts: agent.Options{
			SideQuestion:     true,
			SideQuestionText: func(delta string) { streamed = append(streamed, delta) },
		},
	}
	a.reportNativeTextProgress(sink, copilotEvent{
		Type: contracts.CopilotEventAssistantMessageDelta,
		Data: json.RawMessage(`{"messageId":"m1","deltaContent":"root "}`),
	})
	a.reportNativeTextProgress(sink, copilotEvent{
		Type: contracts.CopilotEventAssistantReasoningDelta,
		Data: json.RawMessage(`{"reasoningId":"r1","deltaContent":"thought"}`),
	})
	a.reportNativeTextProgress(sink, copilotEvent{
		Type:    contracts.CopilotEventAssistantMessageDelta,
		AgentID: "child-1",
		Data:    json.RawMessage(`{"messageId":"m2","deltaContent":"child"}`),
	})
	a.reportNativeTextProgress(sink, copilotEvent{
		Type: contracts.CopilotEventAssistantMessageDelta,
		Data: json.RawMessage(`{"messageId":"m1","deltaContent":"answer"}`),
	})
	assert.Equal(t, []string{"root ", "answer"}, streamed)
}
