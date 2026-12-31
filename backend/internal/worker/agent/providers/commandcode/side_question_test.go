package commandcode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestCommandCodeSideQuestionLaunchArgsIsolationAndStreaming(t *testing.T) {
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

	args, err := launchArgs(agent.Options{
		SideQuestion: true,
		Options:      map[string]string{agent.OptionIDPermissionMode: contracts.CommandCodePermissionModePlan},
	}, "/tmp/dir")
	require.NoError(t, err)
	assert.Contains(t, args, "--no-session")
	assert.Contains(t, args, "--plan")

	var streamed []string
	a := &Agent{
		sink:             agent.NewProbeProviderServices(),
		sideQuestion:     true,
		sideQuestionText: func(delta string) { streamed = append(streamed, delta) },
	}
	a.handleEvent([]byte(`{"type":"event","seq":1,"event":{"type":"text_delta","delta":"answer"}}`))
	a.handleEvent([]byte(`{"type":"event","seq":2,"event":{"type":"thinking_delta","delta":"hidden"}}`))
	assert.Equal(t, []string{"answer"}, streamed)
}
