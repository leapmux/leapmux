package commandcode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestProbeCatalogLocal_ReadsProvidersJSONAndHonorsLocalOnly(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cfgDir := filepath.Join(home, ".commandcode")
	require.NoError(t, os.MkdirAll(cfgDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(cfgDir, "providers.json"),
		[]byte(`{"providers":{"local":{"models":{"my-custom-model":{"name":"My Custom Model","reasoningEfforts":["low","high"]}}}}}`),
		0o600,
	))

	// Local-only excludes gateway models and keeps custom provider models.
	localGroups := probeCatalogLocal(agent.Options{HomeDir: home}, func(key string) string {
		if key == "CMD_LOCAL_ONLY" {
			return "1"
		}
		return ""
	})
	modelGroup := optionids.GroupByID(localGroups, agent.OptionIDModel)
	require.NotNil(t, modelGroup)
	require.Len(t, modelGroup.GetOptions(), 1)
	assert.Equal(t, "local/my-custom-model", modelGroup.GetOptions()[0].GetId())
	assert.NotNil(t, optionids.GroupByID(localGroups, agent.OptionIDPermissionMode))

	// Default mode includes both gateway models and custom provider models.
	allGroups := probeCatalogLocal(agent.Options{HomeDir: home}, func(string) string { return "" })
	allModels := optionids.GroupByID(allGroups, agent.OptionIDModel)
	require.NotNil(t, allModels)
	assert.Greater(t, len(allModels.GetOptions()), 1)

	// config.json with localOnly: true excludes gateway models even when CMD_LOCAL_ONLY is unset.
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"localOnly":true}`), 0o600))
	cfgLocalGroups := probeCatalogLocal(agent.Options{HomeDir: home}, func(string) string { return "" })
	cfgLocalModels := optionids.GroupByID(cfgLocalGroups, agent.OptionIDModel)
	require.NotNil(t, cfgLocalModels)
	require.Len(t, cfgLocalModels.GetOptions(), 1)
	assert.Equal(t, "local/my-custom-model", cfgLocalModels.GetOptions()[0].GetId())

	// COMMANDCODE_API_ENV=staging reads config.staging.json instead of config.json.
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "config.staging.json"), []byte(`{"localOnly":false}`), 0o600))
	stagingGroups := probeCatalogLocal(agent.Options{HomeDir: home}, func(key string) string {
		if key == "COMMANDCODE_API_ENV" {
			return "staging"
		}
		return ""
	})
	stagingModels := optionids.GroupByID(stagingGroups, agent.OptionIDModel)
	require.NotNil(t, stagingModels)
	assert.Greater(t, len(stagingModels.GetOptions()), 1)
}
