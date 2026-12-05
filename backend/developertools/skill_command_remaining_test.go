package developertools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerSkillPlanningUsesTheConfiguredEnvironment(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "a-relative-process-setting")
	h, a := boundSkillHost(t)
	claude := filepath.Join(a.Home, "worker-claude")
	require.NoError(t, os.Mkdir(claude, 0o700))
	h.config.Getenv = func(name string) string {
		if name == "CLAUDE_CONFIG_DIR" {
			return claude
		}
		return ""
	}
	state, _, err := h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{
		AddSkills: []string{recoverySkill}, AddTargets: []skills.Target{skills.TargetClaude},
	}, false)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(claude, "skills", recoverySkill, "SKILL.md"))
	assert.Equal(t, filepath.Join(claude, "skills"), state.ResolvedRoots[skills.TargetClaude].Path)
}

func TestSkillDryRunDistinguishesAnUpdateFromAnInstall(t *testing.T) {
	h, a := boundSkillHost(t)
	dir, _ := outdatedSkillFixture(t, h, a)
	path := filepath.Join(dir, "SKILL.md")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	checkOriginal := preserveSkillFiles(t, []string{path})
	request := skills.WorkerStateUpdate{AddSkills: []string{"leapmux", recoverySkill}, SyncNow: true}
	_, dry, err := h.WorkerSkillsUpdate(t.Context(), request, true)
	require.NoError(t, err)
	assert.Nil(t, dry.Receipt)
	for _, outcome := range dry.Outcomes {
		assert.Empty(t, outcome.BackupPath)
	}
	for name, action := range map[string]skills.Action{"leapmux": skills.ActionInstalled, recoverySkill: skills.ActionUpdated} {
		index := slices.IndexFunc(dry.Outcomes, func(outcome skills.TargetOutcome) bool { return outcome.Name == name })
		require.NotEqual(t, -1, index)
		assert.Equal(t, action, dry.Outcomes[index].Action)
	}
	checkOriginal()
	_, applied, err := h.WorkerSkillsUpdate(t.Context(), request, false)
	require.NoError(t, err)
	index := slices.IndexFunc(applied.Outcomes, func(outcome skills.TargetOutcome) bool { return outcome.Name == recoverySkill })
	require.NotEqual(t, -1, index)
	assert.Equal(t, skills.ActionUpdated, applied.Outcomes[index].Action)
	require.NotEmpty(t, applied.Outcomes[index].BackupPath)
	// A copy has several files. The returned primary backup belongs to SKILL.md.
	backup, err := os.ReadFile(applied.Outcomes[index].BackupPath)
	require.NoError(t, err)
	assert.Equal(t, data, backup)
}

func TestLocalSkillUninstallReportsAnAbsentCopy(t *testing.T) {
	h, a := newTestHost(t)
	root := filepath.Join(a.Home, "unused")
	mutation, err := h.LocalSkillOutcomes(t.Context(), []string{root}, []string{"custom"}, []string{recoverySkill}, true, false, false)
	outcomes := mutation.Outcomes
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	assert.Equal(t, skills.ActionNotInstalled, outcomes[0].Action)
	assert.NoDirExists(t, root)
}
