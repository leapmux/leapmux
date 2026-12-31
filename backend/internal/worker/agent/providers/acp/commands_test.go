package acp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACPCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, Provider{})
}

func TestACPBaseLiveCommandsAndMemoryOrdering(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	var b Base
	b.sink = agent.NewProviderServices(sink)

	b.observeAvailableCommands(json.RawMessage(`{
		"availableCommands": [
			{"name":"review","description":"Review changes","input":{"hint":"[branch]"}},
			{"name":"goal","description":"Set goal"}
		]
	}`))

	cmds, ready, rev := b.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, cmds, 2)
	assert.Equal(t, "review", cmds[0].Name)
	assert.Equal(t, "Review changes", cmds[0].Description)
	assert.Equal(t, "[branch]", cmds[0].ArgumentHint)
	assert.Equal(t, "/review ", cmds[0].LeadingText)
	assert.Len(t, sink.CommandUpdates(), 1)
	last, ok := sink.LastCommands()
	require.True(t, ok)
	require.Len(t, last, 2)

	// Recognized slash command keeps the command at byte 0 and appends memory after it.
	_, blocks, err := b.preparePromptBlocks("sess-1", agent.Input{
		Text:   "/review main",
		Memory: agenttest.MemoryBlockForTest,
	})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	text, _ := blocks[0]["text"].(string)
	assert.True(t, strings.HasPrefix(text, "/review main\n\n"), "slash command must stay at byte 0: %q", text)
	assert.Contains(t, text, "leapmux-memory")

	// Regular prose still prepends memory.
	_, proseBlocks, err := b.preparePromptBlocks("sess-1", agent.Input{
		Text:   "explain the server",
		Memory: agenttest.MemoryBlockForTest,
	})
	require.NoError(t, err)
	require.Len(t, proseBlocks, 1)
	proseText, _ := proseBlocks[0]["text"].(string)
	assert.True(t, strings.HasSuffix(proseText, "\n\nexplain the server"), "prose keeps memory prepended: %q", proseText)
}

func TestACPCommandMetadataAndEmptyCatalog(t *testing.T) {
	t.Parallel()
	var b Base
	assert.True(t, b.isRecognizedSlashCommand("/goal"))
	b.observeAvailableCommands(json.RawMessage(`{"availableCommands":[{"name":"goal","input":"prompt"}]}`))
	assert.True(t, b.HasAvailableCommand("goal"))
	b.ReplaceAvailableCommands(nil)
	assert.False(t, b.isRecognizedSlashCommand("/goal"))
}

func TestCommandLeadingInvocation(t *testing.T) {
	t.Parallel()
	assert.False(t, agent.DefaultCanSteerCommand("/team/review file", []agent.CommandEntry{{Name: "review", LeadingText: "/team/review "}}))
}
