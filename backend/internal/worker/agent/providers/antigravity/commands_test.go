package antigravity

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, antigravityProvider{})
}

func TestAntigravitySlashCommandMatchesBeforeMemoryAndAppendsMemory(t *testing.T) {
	t.Parallel()

	info := json.RawMessage(`{"name":"review","type":"SLASH_COMMAND_TYPE_SKILL","description":"Review changes"}`)
	a, _ := testAgent(t)
	a.slashCommands = []listedSlashCommand{
		{Name: "review", Type: "SLASH_COMMAND_TYPE_SKILL", Info: info, DefinitionPath: "/repo/.agent/skills/review/SKILL.md"},
	}
	a.slashCommandsReady = true
	a.slashCommandsRev = 1

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 1)
	assert.Equal(t, "review", live[0].Name)
	assert.Equal(t, "Review changes", live[0].Description)

	// Slash command matches raw input text before memory is joined, and memory is appended after slash item.
	cmdInfo, rest, matched := a.slashCommand("/review src/")
	require.True(t, matched)
	items, _, err := a.buildMessageItems(rest, agenttest.MemoryBlockForTest, nil, cmdInfo)
	require.NoError(t, err)
	require.Len(t, items, 2)
	_, hasSlash := items[0]["item"].(map[string]any)["slashCommand"]
	assert.True(t, hasSlash, "first item must be slashCommand")
	text, _ := items[1]["text"].(string)
	assert.Contains(t, text, "src/")
	assert.Contains(t, text, "leapmux-memory")

	// Argument-free slash command with memory still preserves memory after slash item.
	cmdInfo2, rest2, matched2 := a.slashCommand("/review")
	require.True(t, matched2)
	items2, _, err := a.buildMessageItems(rest2, agenttest.MemoryBlockForTest, nil, cmdInfo2)
	require.NoError(t, err)
	require.Len(t, items2, 2)
	text2, _ := items2[1]["text"].(string)
	assert.Contains(t, text2, "leapmux-memory")
}
