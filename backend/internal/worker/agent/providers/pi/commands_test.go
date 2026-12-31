package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPiCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, piProvider{})
}

func TestPiCommandsCatalogRetainsSkillsPromptsExtensionsAndFiltersBridge(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{
		sink:        agent.NewProviderServices(sink),
		steerBridge: &piSteerBridge{Capability: "leapmux-steer-bridge"},
	}

	ok := a.applyPiCommandsPayload(json.RawMessage(`{
		"commands": [
			{"name": "leapmux-steer-bridge", "source": "extension"},
			{"name": "goal", "description": "Manage goal", "source": "extension"},
			{"name": "review", "description": "Review code", "source": "skill", "location": "project", "path": "/repo/.pi/skills/review/SKILL.md"},
			{"name": "summarize", "description": "Summarize diff", "source": "prompt", "location": "user"}
		]
	}`))
	require.True(t, ok)

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 3)
	assert.Equal(t, "goal", live[0].Name)
	assert.Equal(t, "/goal ", live[0].LeadingText)
	assert.Equal(t, "review", live[1].Name)
	assert.Equal(t, "/skill:review ", live[1].LeadingText)
	assert.Equal(t, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL, live[1].Kind)
	assert.Equal(t, "summarize", live[2].Name)
	assert.Equal(t, "/summarize ", live[2].LeadingText)
	assert.Equal(t, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT, live[2].Kind)
	assert.True(t, a.isPiExtensionCommand("/goal status"))
	assert.False(t, a.isPiExtensionCommand("/leapmux-steer-bridge"))
	assert.Len(t, sink.CommandUpdates(), 1)

	piDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(piDir, "skills", "deploy"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(piDir, "skills", "deploy", "SKILL.md"), []byte("---\nname: deploy\ndescription: Deploy\n---\n"), 0o644))
	cfg := (piProvider{}).CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"PI_CODING_AGENT_DIR": piDir},
	})
	discovered, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, discovered, 1)
	assert.Equal(t, "/skill:deploy ", cfg.LeadingFormat(discovered[0]))
}
