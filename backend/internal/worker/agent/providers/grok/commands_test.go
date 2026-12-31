package grok

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGrokCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, grokProvider{})
}

func TestGrokDiscoveryUsesGrokHomeAndInitializeMetadata(t *testing.T) {
	t.Parallel()

	grokHome := t.TempDir()
	skillDir := filepath.Join(grokHome, "skills", "grok-lint")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: grok-lint\ndescription: Run Grok lint\n---\n"),
		0o644,
	))

	cfg := (grokProvider{}).CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"GROK_HOME": grokHome},
	})
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "grok-lint", entries[0].Name)

	var a Agent
	a.seedAvailableCommands([]byte(`{
		"protocolVersion": 1,
		"_meta": {
			"availableCommands": [
				{"name": "goal", "description": "Manage session goal", "input": {"hint": "<objective>"}}
			]
		}
	}`))
	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 1)
	assert.Equal(t, "goal", live[0].Name)
	assert.Equal(t, "Manage session goal", live[0].Description)
	assert.Equal(t, "<objective>", live[0].ArgumentHint)
}
