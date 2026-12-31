package acp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestACPSideQuestionIsolationAndStreaming(t *testing.T) {
	t.Parallel()

	type stubAgent struct{ Base }
	spec := StartSpec[stubAgent]{
		ProviderName: "stub",
		NewAgent:     func() *stubAgent { return &stubAgent{} },
		Base:         func(a *stubAgent) *Base { return &a.Base },
	}
	for _, bad := range []agent.Options{
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: "sess-1"}},
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitFork, SessionID: "sess-1"}},
		{SideQuestion: true, AdditionalDirs: []string{"/extra"}},
		{SideQuestion: true, LoginShell: true},
	} {
		_, err := Start(t.Context(), bad, agent.NewProbeProviderServices(), spec)
		require.Error(t, err)
	}

	var streamed []string
	b := &Base{
		sink:             agent.NewProbeProviderServices(),
		sideQuestionText: func(delta string) { streamed = append(streamed, delta) },
	}
	root := &conversation{b: b, out: &acpTurnOutput{}}
	child := &conversation{b: b, childSink: agent.NewProbeProviderServices(), out: &acpTurnOutput{}}

	root.bufferChunk("agent_message_chunk", json.RawMessage(`{"type":"text","text":"hello "}`), "")
	root.bufferChunk("agent_thought_chunk", json.RawMessage(`{"type":"text","text":"thought"}`), "")
	child.bufferChunk("agent_message_chunk", json.RawMessage(`{"type":"text","text":"child"}`), "")
	root.bufferChunk("agent_message_chunk", json.RawMessage(`{"type":"text","text":"world"}`), "")

	assert.Equal(t, []string{"hello ", "world"}, streamed)
}
