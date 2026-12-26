package qoder

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestQoderMemoryConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			a := newOfflineAgent(t, &agenttest.Sink{})
			stdin := &agenttest.Stdin{}
			a.SetStdinForTest(stdin)
			_, err := a.SendInput(input)
			require.NoError(t, err)
			return []byte(sentUserFrame(t, stdin))
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			a := newOfflineAgent(t, &agenttest.Sink{})
			stdin := &agenttest.Stdin{}
			a.SetStdinForTest(stdin)
			a.mu.Lock()
			a.active = true
			a.mu.Unlock()
			_, err := a.SteerInput(request)
			require.NoError(t, err)
			return []byte(sentUserFrame(t, stdin))
		},
	})
}

// Qoder reads the prompt from the last block, and its title readers skip a block that opens with a tag.
func TestQoderMemoryHasABlockOfItsOwn(t *testing.T) {
	t.Parallel()
	content, err := qoderUserContent(agent.Input{Text: "Hi", Memory: agenttest.MemoryBlockForTest}, nil)
	require.NoError(t, err)
	assert.Equal(t, []any{qoderTextBlock{Type: "text", Text: agenttest.MemoryBlockForTest}, qoderTextBlock{Type: "text", Text: "Hi"}}, content)
	assert.True(t, qoderMarkup.MatchString(agenttest.MemoryBlockForTest))
}
