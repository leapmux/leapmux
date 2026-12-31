package zcode

import (
	"context"
	"encoding/json"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZCodeCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, zcodeProvider{})
}

func TestZCodeReferenceCatalogParser(t *testing.T) {
	t.Parallel()

	entries := parseZCodeReferenceCatalog(json.RawMessage(`{
		"skills": [
			{"name": "inspect", "description": "Inspect code", "path": "/repo/.zcode/skills/inspect/SKILL.md", "scope": "project"},
			{"name": "/deploy", "description": "Deploy app", "path": "/home/.zcode/skills/deploy/SKILL.md", "scope": "user"},
			{"name": "   ", "description": "Ignored blank"}
		]
	}`))
	require.Len(t, entries, 2)
	assert.Equal(t, "inspect", entries[0].Name)
	assert.Equal(t, "/inspect ", entries[0].LeadingText)
	assert.Equal(t, leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT, entries[0].Source)
	assert.Equal(t, "deploy", entries[1].Name)
	assert.Equal(t, leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER, entries[1].Source)
}

func TestZCodeProbeSessionlessCommands(t *testing.T) {
	// These subtests replace the package-level zcodeLocator, so they run serially.
	t.Run("returns parsed skills from skills/referenceCatalog", func(t *testing.T) {
		opts, calls := zcodeStartupFixture(t, "")
		entries, ok, err := (zcodeProvider{}).ProbeSessionlessCommands(t.Context(), agent.CommandDiscoveryQuery{
			WorkingDir: opts.WorkingDir,
			HomeDir:    opts.HomeDir,
			ShellPath:  opts.Shell,
			Env: map[string]string{
				"HOME":                                 opts.HomeDir,
				"USERPROFILE":                          opts.HomeDir,
				"LEAPMUX_ZCODE_FIXTURE_SKILLS_CATALOG": `{"skills":[{"name":"inspect","description":"Inspect code","path":"/repo/.zcode/skills/inspect/SKILL.md","scope":"project"}]}`,
			},
		})
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, entries, 1)
		assert.Equal(t, "inspect", entries[0].Name)
		assert.Equal(t, "Inspect code", entries[0].Description)
		assert.Equal(t, "/inspect ", entries[0].LeadingText)
		assert.Contains(t, zcodeStartupCalls(t, calls), zcodeMethodSkillsReferenceCatalog)
	})

	t.Run("tolerates MethodNotFound cleanly", func(t *testing.T) {
		opts, calls := zcodeStartupFixture(t, "")
		entries, ok, err := (zcodeProvider{}).ProbeSessionlessCommands(t.Context(), agent.CommandDiscoveryQuery{
			WorkingDir: opts.WorkingDir,
			HomeDir:    opts.HomeDir,
			ShellPath:  opts.Shell,
			Env: map[string]string{
				"HOME":        opts.HomeDir,
				"USERPROFILE": opts.HomeDir,
				"LEAPMUX_ZCODE_FIXTURE_SKILLS_METHOD_NOT_FOUND": "1",
			},
		})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, entries)
		assert.Contains(t, zcodeStartupCalls(t, calls), zcodeMethodSkillsReferenceCatalog)
	})

	t.Run("returns false cleanly when ZCode is not installed", func(t *testing.T) {
		previous := zcodeLocator
		zcodeLocator = launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{}, launch.Missing
		})
		t.Cleanup(func() { zcodeLocator = previous })

		entries, ok, err := (zcodeProvider{}).ProbeSessionlessCommands(t.Context(), agent.CommandDiscoveryQuery{
			WorkingDir: t.TempDir(),
			HomeDir:    t.TempDir(),
		})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, entries)
	})

	t.Run("returns false cleanly when working directory is empty", func(t *testing.T) {
		entries, ok, err := (zcodeProvider{}).ProbeSessionlessCommands(t.Context(), agent.CommandDiscoveryQuery{})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, entries)
	})
}
