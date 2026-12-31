package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, claudeProvider{})
}

func TestClaudeInitializeAndChangedCommandsFilterTerminalOnly(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}

	rawControl := json.RawMessage(`{
		"type": "control_response",
		"response": {
			"subtype": "success",
			"request_id": "req-1",
			"response": {
				"commands": [
					{"name": "review", "description": "Review PR", "argumentHint": "[pr]"},
					{"name": "vim", "description": "Interactive vim mode", "builtin": true},
					{"name": "goal", "description": "Session goal", "builtin": true}
				],
				"terminal_slash_commands": ["vim"]
			}
		}
	}`)
	parsed := parseClaudeControlResult(rawControl)
	a.observeInitializeCommands(parsed.Commands, parsed.TerminalSlashCommands)

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 2)
	assert.Equal(t, "review", live[0].Name)
	assert.Equal(t, "[pr]", live[0].ArgumentHint)
	assert.Equal(t, "goal", live[1].Name)
	assert.Len(t, sink.CommandUpdates(), 1)

	// commands_changed replaces the catalog and still hides terminal_slash_commands.
	a.observeChangedCommands([]byte(`{
		"type": "system",
		"subtype": "commands_changed",
		"commands": [
			{"name": "deploy", "description": "Deploy app", "plugin": "ops"},
			{"name": "vim", "description": "Interactive vim mode"}
		]
	}`))
	live, ready, rev = a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(2), rev)
	require.Len(t, live, 1)
	assert.Equal(t, "deploy", live[0].Name)
	assert.Equal(t, "ops", live[0].SourceLabel)
	assert.Len(t, sink.CommandUpdates(), 2)
	assert.Empty(t, a.SupportedGoalActions())
}

func TestClaudeDiscoveryIncludesConfigDirSkillsAndFlatCommands(t *testing.T) {
	t.Parallel()

	cfgDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(cfgDir, "skills", "audit"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "skills", "audit", "SKILL.md"), []byte("---\nname: audit\ndescription: Audit code\n---\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(cfgDir, "commands"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "commands", "release.md"), []byte("---\ndescription: Cut release\n---\n"), 0o644))

	cfg := (claudeProvider{}).CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"CLAUDE_CONFIG_DIR": cfgDir},
	})
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	assert.Contains(t, names, "audit")
	assert.Contains(t, names, "release")
}

func TestClaudeOptionalCommandMetadata(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	a.observeInitializeCommands(json.RawMessage(`[{"name":"goal"}]`), nil)
	a.observeChangedCommands([]byte(`{"subtype":"commands_changed","commands":[{"name":"deploy","plugin":{"name":"ops"}}]}`))
	live, _, _ := a.LiveCommands(t.Context())
	require.Len(t, live, 1)
	assert.Equal(t, "deploy", live[0].Name)
}
