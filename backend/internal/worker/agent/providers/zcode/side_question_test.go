package zcode

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestZCodeSideQuestionIsolationAndStreaming(t *testing.T) {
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

	var streamed []string
	a := &Agent{
		sink:             agent.NewProbeProviderServices(),
		sideQuestion:     true,
		sideQuestionText: func(delta string) { streamed = append(streamed, delta) },
	}
	owner := &zcodeTurnState{}
	a.handleZCodeModelStreaming(zcodeEventEnvelope{
		Payload: json.RawMessage(`{"kind":"text_delta","assistantMessageId":"m1","delta":"hello"}`),
	}, owner)
	a.handleZCodeModelStreaming(zcodeEventEnvelope{
		Payload: json.RawMessage(`{"kind":"reasoning_delta","assistantMessageId":"m1","delta":"hidden"}`),
	}, owner)
	assert.Equal(t, []string{"hello"}, streamed)
}
