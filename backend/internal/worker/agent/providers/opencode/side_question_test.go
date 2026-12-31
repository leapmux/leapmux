package opencode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestOpenCodeSideQuestionPermissionsIsolationAndStreaming(t *testing.T) {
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

	a := &Agent{sideQuestion: true}
	rules := a.ownPermissionRules("build")
	assert.Equal(t, []openCodePermissionRule{
		{Action: "*", Resource: "*", Effect: openCodeEffectDeny},
		{Action: openCodeActionRead, Resource: "*", Effect: openCodeEffectAllow},
		{Action: "glob", Resource: "*", Effect: openCodeEffectAllow},
		{Action: "grep", Resource: "*", Effect: openCodeEffectAllow},
	}, rules)

	var streamed []string
	streams := newOpenCodeTextStreams("sess-1", agent.NewProbeProviderServices())
	streams.onTextDelta = func(delta string) { streamed = append(streamed, delta) }

	textSeg, err := streams.segment("msg-1", 0, agent.AssembledMessageKindText)
	require.NoError(t, err)
	reasonSeg, err := streams.segment("msg-1", 0, agent.AssembledMessageKindReasoning)
	require.NoError(t, err)

	streams.append(textSeg, "live ")
	streams.append(reasonSeg, "thought")
	streams.replace(textSeg, "recovered")
	streams.append(textSeg, "tail")

	assert.Equal(t, []string{"live ", "tail"}, streamed)
}
