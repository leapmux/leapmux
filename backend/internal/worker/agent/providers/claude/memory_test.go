package claude

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func memoryTestAgent(stdin *agenttest.Stdin) *Agent {
	return &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{Stdin: stdin}), sink: agenttest.Nop()}
}

func TestClaudeMemoryConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			stdin := &agenttest.Stdin{}
			a := memoryTestAgent(stdin)
			_, err := a.SendInput(input)
			require.NoError(t, err)
			return []byte(stdin.String())
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			stdin := &agenttest.Stdin{}
			a := memoryTestAgent(stdin)
			a.turnActive, a.sessionID = true, "s-1"
			_, err := a.SteerInput(request)
			require.NoError(t, err)
			return []byte(stdin.String())
		},
	})
}

// The CLI reads the prompt from the last block, and its title readers skip a block that opens with
// a tag. So the memory comes first, before the attachments also.
func TestClaudeMemoryComesBeforeTheAttachments(t *testing.T) {
	t.Parallel()
	raw, err := marshalClaudeUserInput("id", "", agent.Input{Text: claudeOrderPrompt, Memory: agenttest.MemoryBlockForTest}, agent.ClassifyAttachments([]*leapmuxv1.Attachment{claudeOrderPNG()}))
	require.NoError(t, err)
	var frame struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal(raw, &frame))
	block, err := json.Marshal(map[string]string{"type": "text", "text": agenttest.MemoryBlockForTest})
	require.NoError(t, err)
	assert.JSONEq(t, "["+string(block)+","+claudeOrderPNGBlock+","+claudeOrderPromptBlock+"]", string(frame.Message.Content))
	assert.True(t, claudeContextMarkup.MatchString(agenttest.MemoryBlockForTest))
}

func TestClaudeMemoryStartText(t *testing.T) {
	t.Parallel()
	directory, path, err := prepareClaudeLaunchDirectory(t.Context(), agent.Options{})
	require.NoError(t, err)
	assert.Nil(t, directory)
	assert.Empty(t, path, "a session without a text gets no argument")

	_, _, err = prepareClaudeLaunchDirectory(t.Context(), agent.Options{MemoryStartText: "text"})
	require.ErrorContains(t, err, "private directories")

	dirs, err := agentdir.Start(t.Context(), agentdir.Config{Specs: []agentdir.Spec{*Registration().AgentDir}, Bases: []string{t.TempDir()}})
	require.NoError(t, err)
	directory, path, err = prepareClaudeLaunchDirectory(context.Background(), agent.Options{MemoryStartText: "Port 4327 & $HOME", AgentDirs: dirs})
	require.NoError(t, err)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "Port 4327 & $HOME", string(content))
	require.NoError(t, directory.Close())
	assert.NoFileExists(t, path)
}
