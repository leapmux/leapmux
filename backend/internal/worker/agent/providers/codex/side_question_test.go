package codex

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestCodexSideQuestionArgsIsolationAndStreaming(t *testing.T) {
	t.Parallel()

	args := codexBaseArgs(agent.Options{SideQuestion: true})
	assert.Equal(t, []string{"--enable", "multi_agent_v2", "--disable", "memories", "--enable", "code_mode_interrupt", "app-server", "--listen", "stdio://"}, args)
	normalArgs := codexBaseArgs(agent.Options{})
	assert.Contains(t, normalArgs, "--enable")
	assert.NotContains(t, normalArgs, "--disable")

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
		threadID:         "root-thread",
		sideQuestion:     true,
		sideQuestionText: func(delta string) { streamed = append(streamed, delta) },
	}
	a.handleAgentMessageDelta(json.RawMessage(`{"threadId":"root-thread","itemId":"item-1","delta":"root answer"}`))
	a.handleAgentMessageDelta(json.RawMessage(`{"threadId":"child-thread","itemId":"item-2","delta":"child answer"}`))
	assert.Equal(t, []string{"root answer"}, streamed)
}
