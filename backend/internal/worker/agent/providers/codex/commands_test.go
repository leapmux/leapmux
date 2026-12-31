package codex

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

func TestCodexCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, codexProvider{})
}

func TestCodexSkillTriggersFormattingAndSteeringGate(t *testing.T) {
	t.Parallel()

	p := codexProvider{}
	codexHome := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(codexHome, "skills", "deploy-app"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(codexHome, "skills", "deploy-app", "SKILL.md"), []byte("---\nname: deploy-app\ndescription: Deploy\n---\n"), 0o644))

	cfg := p.CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"CODEX_HOME": codexHome},
	})
	assert.Equal(t, []string{"/", "$"}, cfg.TriggerPrefixes)
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "$deploy-app ", cfg.LeadingFormat(entries[0]))
	assert.Equal(t, "$deploy-app", cfg.InlineFormat(entries[0]))

	assert.True(t, p.IsCommandText("$deploy-app prod", nil))
	assert.False(t, p.IsCommandText("$100 budget", nil))
	assert.False(t, p.CanSteerCommand("$deploy-app prod", nil))
	assert.False(t, p.CanSteerCommand("/compact", nil))
	assert.True(t, p.CanSteerCommand("use $deploy-app after tests", nil))

	parsed, err := parseCodexSkillsList(json.RawMessage(`{
		"data": [{
			"cwd": "/repo",
			"skills": [
				{"name": "review-pr", "description": "Review PR", "path": "/repo/.codex/skills/review-pr/SKILL.md", "scope": "repo", "enabled": true},
				{"name": "disabled-skill", "description": "Hidden", "enabled": false}
			]
		}]
	}`))
	require.NoError(t, err)
	require.Len(t, parsed, 1)
	assert.Equal(t, "review-pr", parsed[0].Name)
	assert.Equal(t, "$review-pr ", parsed[0].LeadingText)
	assert.Equal(t, "$review-pr", parsed[0].InlineText)
}
