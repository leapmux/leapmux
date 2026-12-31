package deepseekharness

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

func TestDeepSeekHarnessCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, deepseekHarnessProvider{})
}

func TestDeepSeekHarnessDiscoversDshHomeAndBuiltins(t *testing.T) {
	t.Parallel()

	dshHome := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dshHome, "skills", "triage"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dshHome, "skills", "triage", "SKILL.md"), []byte("---\nname: triage\ndescription: Triage bugs\n---\n"), 0o644))

	cfg := (deepseekHarnessProvider{}).CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"DSH_HOME": dshHome},
	})
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "triage", entries[0].Name)

	builtinNames := make([]string, 0, len(cfg.Builtins))
	for _, b := range cfg.Builtins {
		builtinNames = append(builtinNames, b.Name)
	}
	assert.Contains(t, builtinNames, "plan")
	assert.Contains(t, builtinNames, "permission")
	assert.Contains(t, builtinNames, "goal")
}
