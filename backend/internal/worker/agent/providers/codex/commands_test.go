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
	assert.False(t, p.IsCommandText("$€", nil))
	assert.False(t, p.IsCommandText("$HOME is wrong", nil))
	assert.True(t, p.IsCommandText("$HOME", []string{"HOME"}))
	assert.True(t, p.IsCommandText("$日本語", nil))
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
	require.Len(t, parsed, 2)
	assert.False(t, parsed[1].UserInvocable)
	assert.Equal(t, "$disabled-skill ", parsed[1].LeadingText)
	assert.Equal(t, "review-pr", parsed[0].Name)
	assert.Equal(t, "$review-pr ", parsed[0].LeadingText)
	assert.Equal(t, "$review-pr", parsed[0].InlineText)
}

func TestCodexReadSkillsCatalogNotifyAndMethodNotFoundTolerance(t *testing.T) {
	t.Parallel()

	t.Run("captures skills/list into LiveCommands and notifies sink only on change", func(t *testing.T) {
		t.Parallel()
		a, sink, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
			if method == codexMethodSkillsList {
				return agenttest.RPCReply{Result: json.RawMessage(`{
					"data": [{
						"cwd": "/repo",
						"skills": [
							{"name": "review-pr", "description": "Review PR", "path": "/repo/.codex/skills/review-pr/SKILL.md", "scope": "repo", "enabled": true}
						]
					}]
				}`)}
			}
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
		})
		a.workingDir = "/repo"

		a.readSkillsCatalog()
		live, ready, rev := a.LiveCommands(context.Background())
		require.True(t, ready)
		assert.Equal(t, uint64(1), rev)
		require.Len(t, live, 1)
		assert.Equal(t, "review-pr", live[0].Name)
		assert.Equal(t, "$review-pr ", live[0].LeadingText)
		require.Len(t, sink.CommandUpdates(), 1)
		require.Len(t, methodRequests(requests(), codexMethodSkillsList), 1)

		// Second read with identical payload does not fire duplicate NotifyCommandsChanged.
		a.readSkillsCatalog()
		_, _, rev2 := a.LiveCommands(context.Background())
		assert.Equal(t, uint64(1), rev2)
		assert.Len(t, sink.CommandUpdates(), 1)
	})

	t.Run("MethodNotFound on skills/list is tolerated cleanly", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
		})
		a.workingDir = "/repo"

		a.readSkillsCatalog()
		live, ready, _ := a.LiveCommands(context.Background())
		assert.False(t, ready)
		assert.Empty(t, live)
		assert.Empty(t, sink.CommandUpdates())
	})
}
