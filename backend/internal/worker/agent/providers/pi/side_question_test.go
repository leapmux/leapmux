package pi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestPiSideQuestionIsolationAndStreaming(t *testing.T) {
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
		sideQuestionText: func(delta string) { streamed = append(streamed, delta) },
	}
	a.handlePiMessageUpdate([]byte(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`))
	a.handlePiMessageUpdate([]byte(`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"secret"}}`))
	assert.Equal(t, []string{"hello"}, streamed)
}
