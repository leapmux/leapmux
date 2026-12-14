package cline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestProbeCatalogLocal_ReadsConfiguredProviderModelsWithoutDaemon(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	settingsDir := filepath.Join(home, ".cline", "data", "settings")
	require.NoError(t, os.MkdirAll(settingsDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(settingsDir, "providers.json"),
		[]byte(`{"version":1,"lastUsedProvider":"anthropic","providers":{"anthropic":{"updatedAt":"2026-01-01T00:00:00Z","settings":{"provider":"anthropic","model":"claude-sonnet-4-6"}}}}`),
		0o600,
	))

	groups, err := probeCatalogLocal(t.Context(), agent.Options{
		HomeDir: home,
		Shell:   filepath.Join(home, "no-such-shell"),
	}, func(string) string { return "" })
	require.NoError(t, err)

	modelGroup := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, modelGroup)
	assert.Equal(t, "claude-sonnet-4-6", modelGroup.GetCurrentValue())
	assert.Greater(t, len(modelGroup.GetOptions()), 1)
	assert.NotNil(t, optionids.GroupByID(groups, agent.OptionIDPermissionMode))
	assert.NotNil(t, optionids.GroupByID(groups, OptionThinking))
	assert.NotNil(t, optionids.GroupByID(groups, OptionAgentTeams))
}
