package hermes

import (
	"context"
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

func TestHermesCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, hermesProvider{})
}

func TestHermesUntrustedProjectSkillMarkedTrustRequiredAndSteeringBlocked(t *testing.T) {
	t.Parallel()

	p := hermesProvider{}
	assert.False(t, p.CanSteerCommand("/compact", nil))
	assert.True(t, p.CanSteerCommand("hello world", nil))

	hermesHome := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("skills:\n  trusted_project_dirs: []\n"), 0o644))

	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".hermes", "skills", "local-skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".hermes", "skills", "local-skill", "SKILL.md"), []byte("---\nname: local-skill\ndescription: Local\n---\n"), 0o644))

	cfg := p.CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		WorkingDir: repo,
		HomeDir:    t.TempDir(),
		Env:        map[string]string{"HERMES_HOME": hermesHome},
	})
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_TRUST_REQUIRED, cfg.AvailabilityFor(entries[0]))

	pairs := parseHermesCommandPairs([][]string{{"/compress", "Compress context"}, {"/help", "Show help"}})
	require.Len(t, pairs, 2)
	assert.Equal(t, "compress", pairs[0].Name)
	assert.Equal(t, "Compress context", pairs[0].Description)
}
