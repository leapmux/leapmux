package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func defaultTestWorkerState() WorkerState {
	return WorkerState{
		AutoSync: false,
		Enabled:  []string{},
		Targets:  []Target{TargetAgents},
	}
}

// applyWorkerStateInMemory exercises ReviewWorkerUpdate against real skill
// directories without any skills-state.json file I/O.
func applyWorkerStateInMemory(prev WorkerState, homeDir string, req WorkerStateUpdate) (WorkerState, []TargetOutcome, error) {
	if strings.TrimSpace(homeDir) == "" {
		return prev, nil, errors.New("worker home directory is not configured")
	}
	update, err := ReviewWorkerUpdate(prev, req)
	if err != nil {
		return prev, nil, err
	}
	type plannedRemove struct {
		target Target
		dir    string
		plans  []uninstallPlan
	}
	type plannedInstall struct {
		target   Target
		dir      string
		plans    []installPlan
		anyWrite bool
	}
	removes := make([]plannedRemove, 0, len(update.Remove))
	for _, step := range update.Remove {
		dir, dErr := ResolveStandardTargetDir(homeDir, step.Target)
		if dErr != nil {
			return prev, nil, fmt.Errorf("%w: %w", ErrInvalidWorkerStateUpdate, dErr)
		}
		plans, pErr := planUninstall(dir, step.Skills, step.Options)
		if pErr != nil {
			return prev, nil, pErr
		}
		removes = append(removes, plannedRemove{target: step.Target, dir: dir, plans: plans})
	}
	installs := make([]plannedInstall, 0, len(update.Install))
	for _, step := range update.Install {
		dir, dErr := ResolveStandardTargetDir(homeDir, step.Target)
		if dErr != nil {
			return prev, nil, fmt.Errorf("%w: %w", ErrInvalidWorkerStateUpdate, dErr)
		}
		plans, anyWrite, pErr := planInstall(dir, step.Skills, step.Options)
		if pErr != nil {
			return prev, nil, pErr
		}
		installs = append(installs, plannedInstall{target: step.Target, dir: dir, plans: plans, anyWrite: anyWrite})
	}

	var outcomes []TargetOutcome
	for _, rm := range removes {
		outs, uErr := executeUninstall(rm.dir, rm.plans)
		if uErr != nil {
			return prev, nil, uErr
		}
		for _, o := range outs {
			outcomes = append(outcomes, TargetOutcome{Name: o.Name, Target: rm.target, Action: o.Action, Path: o.Path})
		}
	}
	for _, ins := range installs {
		outs, iErr := executeInstall(ins.dir, ins.plans, ins.anyWrite)
		if iErr != nil {
			return prev, nil, iErr
		}
		for _, o := range outs {
			outcomes = append(outcomes, TargetOutcome{Name: o.Name, Target: ins.target, Action: o.Action, Path: o.Path})
		}
	}
	return update.State, outcomes, nil
}

func TestReviewWorkerUpdate_RemoveTargetsUninstallsManagedSkills(t *testing.T) {
	t.Parallel()

	t.Run("RemoveTargets uninstalls all previously enabled skills from removed target and reports outcomes", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux", "leapmux-review"},
			AddTargets:      []Target{TargetClaude},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.NoError(t, err)

		agentsLeapmux := filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md")
		agentsReview := filepath.Join(homeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
		claudeLeapmux := filepath.Join(homeDir, ".claude", "skills", "leapmux", "SKILL.md")
		claudeReview := filepath.Join(homeDir, ".claude", "skills", "leapmux-review", "SKILL.md")
		require.FileExists(t, agentsLeapmux)
		require.FileExists(t, agentsReview)
		require.FileExists(t, claudeLeapmux)
		require.FileExists(t, claudeReview)

		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets:   []Target{TargetClaude},
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetAgents}, st.Targets)
		assert.Equal(t, []string{"leapmux", "leapmux-review"}, st.Enabled)

		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux"))
		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux-review"))
		assert.FileExists(t, agentsLeapmux)
		assert.FileExists(t, agentsReview)

		require.Len(t, outcomes, 2)
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux",
			Target: TargetClaude,
			Action: ActionRemoved,
			Path:   claudeLeapmux,
		}, outcomes[0])
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux-review",
			Target: TargetClaude,
			Action: ActionRemoved,
			Path:   claudeReview,
		}, outcomes[1])
	})

	t.Run("Targets replacement uninstalls previously enabled skills from dropped target", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets:             []Target{TargetAgents, TargetClaude},
			UpdateEnabledSkills: true,
			EnabledSkills:       []string{"leapmux"},
			SyncNow:             true,
		})
		require.NoError(t, err)
		claudeLeapmux := filepath.Join(homeDir, ".claude", "skills", "leapmux", "SKILL.md")
		require.FileExists(t, claudeLeapmux)

		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets: []Target{TargetAgents},
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetAgents}, st.Targets)
		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux"))
		assert.FileExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md"))
		require.Len(t, outcomes, 1)
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux",
			Target: TargetClaude,
			Action: ActionRemoved,
			Path:   claudeLeapmux,
		}, outcomes[0])
	})

	t.Run("RemoveTargets respects StrictConflicts, SkipProtected, and Force for modified skills", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:  []string{"leapmux", "leapmux-review"},
			AddTargets: []Target{TargetClaude},
			SyncNow:    true,
		})
		require.NoError(t, err)

		claudeReview := filepath.Join(homeDir, ".claude", "skills", "leapmux-review", "SKILL.md")
		require.NoError(t, os.WriteFile(claudeReview, []byte("# local claude edit\n"), 0o644))

		// StrictConflicts without Force fails before mutating disk or state.
		next, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets:   []Target{TargetClaude},
			StrictConflicts: true,
		})
		require.ErrorIs(t, err, ErrSkillModified)
		assert.FileExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux", "SKILL.md"))
		assert.Equal(t, []Target{TargetAgents, TargetClaude}, next.Targets)

		// Non-strict skips modified skill while removing clean skill and dropping target.
		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets: []Target{TargetClaude},
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetAgents}, st.Targets)
		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux"))
		assert.FileExists(t, claudeReview)
		require.Len(t, outcomes, 2)
		assert.Equal(t, ActionRemoved, outcomes[0].Action)
		assert.Equal(t, ActionSkippedModified, outcomes[1].Action)

		// Re-add claude (with Force to restore), re-modify, and Force-remove target.
		st, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddTargets: []Target{TargetClaude},
			Force:      true,
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(claudeReview, []byte("# local claude edit 2\n"), 0o644))

		st, outcomes, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets: []Target{TargetClaude},
			Force:         true,
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetAgents}, st.Targets)
		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux-review"))
		require.Len(t, outcomes, 2)
		assert.Equal(t, ActionRemoved, outcomes[0].Action)
		assert.Equal(t, ActionRemoved, outcomes[1].Action)
	})

	t.Run("combining RemoveSkills and RemoveTargets removes disabled skills everywhere and all enabled skills from removed target", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:  []string{"leapmux", "leapmux-review"},
			AddTargets: []Target{TargetClaude},
			SyncNow:    true,
		})
		require.NoError(t, err)

		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveSkills:    []string{"leapmux"},
			RemoveTargets:   []Target{TargetClaude},
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetAgents}, st.Targets)
		assert.Equal(t, []string{"leapmux-review"}, st.Enabled)

		assert.NoDirExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux"))
		assert.FileExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux-review", "SKILL.md"))
		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux"))
		assert.NoDirExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux-review"))

		require.Len(t, outcomes, 3)
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux",
			Target: TargetAgents,
			Action: ActionRemoved,
			Path:   filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md"),
		}, outcomes[0])
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux",
			Target: TargetClaude,
			Action: ActionRemoved,
			Path:   filepath.Join(homeDir, ".claude", "skills", "leapmux", "SKILL.md"),
		}, outcomes[1])
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux-review",
			Target: TargetClaude,
			Action: ActionRemoved,
			Path:   filepath.Join(homeDir, ".claude", "skills", "leapmux-review", "SKILL.md"),
		}, outcomes[2])
	})

	t.Run("removing an unconfigured target does not touch its disk directory", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		claudeDir := filepath.Join(homeDir, ".claude", "skills")
		_, err := Install(claudeDir, []string{"leapmux"}, Options{})
		require.NoError(t, err)
		st, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills: []string{"leapmux"},
			SyncNow:   true,
		})
		require.NoError(t, err)

		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets: []Target{TargetClaude},
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetAgents}, st.Targets)
		assert.Empty(t, outcomes)
		assert.FileExists(t, filepath.Join(claudeDir, "leapmux", "SKILL.md"))
	})
}

func TestInstallAndUninstallTargets_DryRunLeavesDiskUntouched(t *testing.T) {
	t.Parallel()

	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")

	// Dry-run install returns planned outcomes without creating directories or files.
	outs, err := InstallTargets([]string{dirA, dirB}, []string{"leapmux"}, Options{DryRun: true})
	require.NoError(t, err)
	require.Len(t, outs, 2)
	assert.Equal(t, ActionInstalled, outs[0][0].Action)
	assert.Equal(t, ActionInstalled, outs[1][0].Action)
	assert.NoDirExists(t, dirA)
	assert.NoDirExists(t, dirB)

	// Real install writes both targets.
	_, err = InstallTargets([]string{dirA, dirB}, []string{"leapmux"}, Options{})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dirA, "leapmux", "SKILL.md"))
	require.FileExists(t, filepath.Join(dirB, "leapmux", "SKILL.md"))

	// Dry-run uninstall returns planned removal without deleting files.
	rmOuts, err := UninstallTargets([]string{dirA, dirB}, []string{"leapmux"}, Options{DryRun: true})
	require.NoError(t, err)
	require.Len(t, rmOuts, 2)
	assert.Equal(t, ActionRemoved, rmOuts[0][0].Action)
	assert.Equal(t, ActionRemoved, rmOuts[1][0].Action)
	assert.FileExists(t, filepath.Join(dirA, "leapmux", "SKILL.md"))
	assert.FileExists(t, filepath.Join(dirB, "leapmux", "SKILL.md"))

	// Dry-run install still runs preflight and fails on unmanaged conflicts.
	require.NoError(t, os.WriteFile(filepath.Join(dirB, "leapmux", "SKILL.md"), []byte("# edited\n"), 0o644))
	_, err = InstallTargets([]string{dirA, dirB}, []string{"leapmux"}, Options{DryRun: true})
	require.ErrorIs(t, err, ErrSkillModified)
}
