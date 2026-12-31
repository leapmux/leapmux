package ohmypi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestOhMyPiSideQuestionIsolationAndStreaming(t *testing.T) {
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
	sink := agent.NewProbeProviderServices()
	a := &Agent{
		sink:             sink,
		sideQuestion:     true,
		sideQuestionText: func(delta string) { streamed = append(streamed, delta) },
	}
	root := newConversation(sink, "")
	child := newConversation(sink, "child-1")

	a.handleMessageUpdate(root, []byte(`{"assistantMessageEvent":{"type":"text_delta","delta":"hello ","contentIndex":0}}`))
	a.handleMessageUpdate(root, []byte(`{"assistantMessageEvent":{"type":"thinking_delta","delta":"hidden","contentIndex":0}}`))
	a.handleMessageUpdate(child, []byte(`{"assistantMessageEvent":{"type":"text_delta","delta":"child","contentIndex":0}}`))
	a.handleMessageUpdate(root, []byte(`{"assistantMessageEvent":{"type":"text_delta","delta":"world","contentIndex":0}}`))

	assert.Equal(t, []string{"hello ", "world"}, streamed)
}
