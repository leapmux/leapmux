package devtools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgents_InstallSkipEditedAndResolve(t *testing.T) {
	h, a := newTestHost(t)
	require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o755))

	// Place an unmanaged leapmux skill in ~/.agents/skills before enabling.
	unmanagedDir := filepath.Join(a.Home, ".agents", "skills", "leapmux")
	require.NoError(t, os.MkdirAll(unmanagedDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(unmanagedDir, "SKILL.md"), []byte("# unmanaged\n"), 0o644))

	on := true
	resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetAgents().GetState())
	assert.FileExists(t, filepath.Join(a.Home, ".claude", "skills", "leapmux-review", "SKILL.md"))

	// Edit leapmux-review in ~/.claude/skills.
	editedPath := filepath.Join(a.Home, ".claude", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(editedPath, []byte("# locally edited\n"), 0o644))

	// Re-running Set(agents=true) leaves both unmanaged and edited untouched and reports resolvable notes.
	resp, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	var editedNoteID, unmanagedNoteID string
	for _, note := range resp.GetStatus().GetAgents().GetNotes() {
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED && note.GetSkillName() == "leapmux-review" && note.GetSkillTarget() == "claude" {
			editedNoteID = note.GetId()
			assert.True(t, note.GetCanResolve())
			assert.NotEmpty(t, note.GetPath())
			assert.NotContains(t, note.GetMessage(), note.GetPath())
		}
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED && note.GetSkillName() == "leapmux" && note.GetSkillTarget() == "agents" {
			unmanagedNoteID = note.GetId()
			assert.True(t, note.GetCanResolve())
			assert.NotEmpty(t, note.GetPath())
			assert.NotContains(t, note.GetMessage(), note.GetPath())
		}
	}
	require.NotEmpty(t, editedNoteID)
	require.NotEmpty(t, unmanagedNoteID)

	// DiffSkills returns unified diff for the edited skill.
	diffResp, err := h.DiffSkills(t.Context(), &pb.DiffWorkerSkillsRequest{
		SkillNames: []string{"leapmux-review"},
		Targets:    []string{"claude"},
	})
	require.NoError(t, err)
	require.Len(t, diffResp.GetResults(), 1)
	assert.Equal(t, "modified", diffResp.GetResults()[0].GetState())
	require.NotEmpty(t, diffResp.GetResults()[0].GetFiles())
	assert.Contains(t, diffResp.GetResults()[0].GetFiles()[0].GetUnifiedDiff(), "locally edited")

	// Resolving both notes creates backups and restores bundled copies.
	resResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{
		ResolveNoteIds: []string{editedNoteID, unmanagedNoteID},
	})
	require.NoError(t, err)
	require.Len(t, resResp.GetChanges(), 2)
	for _, ch := range resResp.GetChanges() {
		assert.NotEmpty(t, ch.GetBackupPath())
		assert.DirExists(t, ch.GetBackupPath())
	}
	assert.Empty(t, resResp.GetStatus().GetAgents().GetNotes())
}

func TestAgents_TurnOffKeepsEditedNonResolvableAndPreservesEmptyTargets(t *testing.T) {
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	editedPath := filepath.Join(a.Home, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(editedPath, []byte("# user edit\n"), 0o644))

	off := false
	resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, resp.GetStatus().GetAgents().GetState())
	assert.NoDirExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux"))
	assert.FileExists(t, editedPath)

	var editedNote *pb.SetupNote
	for _, note := range resp.GetStatus().GetAgents().GetNotes() {
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED && note.GetSkillName() == "leapmux-review" {
			editedNote = note
		}
	}
	require.NotNil(t, editedNote)
	assert.False(t, editedNote.GetCanResolve())

	// Passing a non-resolvable note ID while Agents is OFF returns ErrInvalidArgument.
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{editedNote.GetId()}})
	require.ErrorIs(t, err, ErrInvalidArgument)

	// state.SkillTargets must be nil (omitted in JSON) after Set(agents=false),
	// so a later UpdateWorkerSkills defaults Targets to TargetAgents.
	st, err := readAccountState(a)
	require.NoError(t, err)
	assert.Nil(t, st.SkillTargets)
	rawJSON, err := os.ReadFile(stateFilePath(a))
	require.NoError(t, err)
	assert.NotContains(t, string(rawJSON), `"skill_targets"`)

	// Explicitly emptying targets via UpdateWorkerSkills serializes "skill_targets": []
	// and stays empty across reload without reverting to TargetAgents.
	_, err = h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{
		AddSkills: []string{"leapmux"},
		SyncNow:   true,
	}, false)
	require.NoError(t, err)
	_, err = h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{
		RemoveTargets: []skills.Target{skills.TargetAgents},
	}, false)
	require.NoError(t, err)

	rawJSON, err = os.ReadFile(stateFilePath(a))
	require.NoError(t, err)
	assert.Contains(t, string(rawJSON), `"skill_targets": []`)

	reloaded, err := readAccountState(a)
	require.NoError(t, err)
	require.NotNil(t, reloaded.SkillTargets)
	assert.Empty(t, *reloaded.SkillTargets)
	assert.Empty(t, reloaded.toWorkerState().Targets)
}

func TestMutateLocalSkills_SingleTargetAndCustomDir(t *testing.T) {
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	// Installing one skill into claude must not fan out other bundled skills into claude.
	claudeDir := filepath.Join(a.Home, ".claude", "skills")
	outs, err := h.MutateLocalSkills(t.Context(), true, []string{claudeDir}, []string{"claude"}, []string{"claude"}, []string{"leapmux"}, skills.Options{})
	require.NoError(t, err)
	require.Len(t, outs, 1)
	assert.Equal(t, skills.ActionInstalled, outs[0].Action)
	assert.FileExists(t, filepath.Join(claudeDir, "leapmux", "SKILL.md"))
	assert.NoDirExists(t, filepath.Join(claudeDir, "leapmux-review"))

	// Mixed standard + custom dir with conflict in second target leaves first target untouched.
	customDir := filepath.Join(a.Home, "custom-skills")
	require.NoError(t, os.MkdirAll(filepath.Join(customDir, "leapmux-help"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(customDir, "leapmux-help", "SKILL.md"), []byte("# unmanaged\n"), 0o644))
	_, err = h.MutateLocalSkills(
		t.Context(),
		true,
		[]string{claudeDir, customDir},
		[]string{"claude", "dir:" + customDir},
		[]string{"claude", "dir:" + customDir},
		[]string{"leapmux-help"},
		skills.Options{},
	)
	require.ErrorIs(t, err, skills.ErrSkillUnmanaged)
	assert.NoDirExists(t, filepath.Join(claudeDir, "leapmux-help"))

	// Dry-run uninstall does not remove files or prune EnabledSkills.
	agentsDir := filepath.Join(a.Home, ".agents", "skills")
	dryOuts, err := h.MutateLocalSkills(t.Context(), false, []string{agentsDir}, []string{"agents"}, nil, []string{"leapmux"}, skills.Options{DryRun: true})
	require.NoError(t, err)
	require.Len(t, dryOuts, 1)
	assert.Equal(t, skills.ActionRemoved, dryOuts[0].Action)
	assert.FileExists(t, filepath.Join(agentsDir, "leapmux", "SKILL.md"))

	// A covered uninstall saves an explicit selection so startup cannot reinstall leapmux.
	_, err = h.MutateLocalSkills(t.Context(), false, []string{agentsDir}, []string{"agents"}, nil, []string{"leapmux"}, skills.Options{})
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(agentsDir, "leapmux"))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.NoDirExists(t, filepath.Join(agentsDir, "leapmux"), "RefreshOnStartup must not resurrect pruned skill")
}

func TestRefreshOnStartup_UpdatesManagedOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses zsh startup file fixture")
	}
	h, a := setupShellTestHost(t, []string{"/bin/zsh"})
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on})
	require.NoError(t, err)

	// Tamper with managed init.zsh, leave .zshrc clean, edit one skill, and simulate an outdated skill marker.
	initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, os.WriteFile(initPath, []byte("# stale init\n"), 0o644))
	zshrc := filepath.Join(a.Home, ".zshrc")
	rcBefore, err := os.ReadFile(zshrc)
	require.NoError(t, err)

	editedSkill := filepath.Join(a.Home, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(editedSkill, []byte("# user edit\n"), 0o644))

	// Make leapmux look outdated by editing both SKILL.md and its marker hash to match old content.
	outdatedDir := filepath.Join(a.Home, ".agents", "skills", "leapmux")
	oldContent := "# older bundled leapmux\n"
	require.NoError(t, os.WriteFile(filepath.Join(outdatedDir, "SKILL.md"), []byte(oldContent), 0o644))
	oldHash := digestBytes([]byte(oldContent))
	marker := skills.Marker{
		Name:        "leapmux",
		ManagedBy:   "leapmux",
		Version:     "0.0.1",
		ContentHash: oldHash,
		Files:       map[string]string{"SKILL.md": oldHash},
	}
	markerRaw, err := skills.RecordBytes(marker)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(outdatedDir, skills.MarkerFileName), markerRaw, 0o644))

	require.NoError(t, h.RefreshOnStartup(t.Context()))

	// init.zsh must be refreshed.
	initAfter, err := os.ReadFile(initPath)
	require.NoError(t, err)
	assert.Contains(t, string(initAfter), "(( $+functions[compdef] ))")

	// .zshrc must be completely untouched.
	rcAfter, err := os.ReadFile(zshrc)
	require.NoError(t, err)
	assert.Equal(t, string(rcBefore), string(rcAfter))

	// Outdated unmodified skill must be updated to bundled content.
	leapmuxSkill, ok := skills.Lookup("leapmux")
	require.True(t, ok)
	gotOutdated, err := os.ReadFile(filepath.Join(outdatedDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, leapmuxSkill.Content(), string(gotOutdated))

	// Edited skill must remain untouched.
	gotEdited, err := os.ReadFile(editedSkill)
	require.NoError(t, err)
	assert.Equal(t, "# user edit\n", string(gotEdited))

	// When Terminal and Agents are disabled in state.json, RefreshOnStartup must
	// leave stale managed init scripts and outdated skills untouched.
	state, err := readAccountState(a)
	require.NoError(t, err)
	state.TerminalEnabled = false
	state.AgentsEnabled = false
	require.NoError(t, saveAccountState(a, state))

	require.NoError(t, os.WriteFile(initPath, []byte("# disabled stale init\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(outdatedDir, "SKILL.md"), []byte(oldContent), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(outdatedDir, skills.MarkerFileName), markerRaw, 0o644))

	require.NoError(t, h.RefreshOnStartup(t.Context()))

	initDisabled, err := os.ReadFile(initPath)
	require.NoError(t, err)
	assert.Equal(t, "# disabled stale init\n", string(initDisabled), "disabled terminal must not refresh init.zsh")
	skillDisabled, err := os.ReadFile(filepath.Join(outdatedDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, oldContent, string(skillDisabled), "disabled agents must not refresh outdated skills")
}

func TestAgents_SyncMergesConfiguredAndDiscoveredTargets(t *testing.T) {
	h, a := newTestHost(t)

	// Explicitly enroll codex via UpdateWorkerSkills before ~/.codex exists.
	_, err := h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{
		AddTargets: []skills.Target{skills.TargetCodex},
	}, false)
	require.NoError(t, err)

	// Simulate newly installed Claude Code harness on disk.
	require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o755))

	// Turning Coding agents ON must preserve explicit codex AND discover claude.
	on := true
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	assert.FileExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux", "SKILL.md"))
	assert.FileExists(t, filepath.Join(a.Home, ".codex", "skills", "leapmux", "SKILL.md"))
	assert.FileExists(t, filepath.Join(a.Home, ".claude", "skills", "leapmux", "SKILL.md"))

	st, err := readAccountState(a)
	require.NoError(t, err)
	require.NotNil(t, st.SkillTargets)
	assert.ElementsMatch(t, []string{"agents", "codex", "claude"}, *st.SkillTargets)
}

func TestAgentsCatalogSelection(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	dir := filepath.Join(a.Home, ".agents", "skills")
	copyDir := filepath.Join(dir, "leapmux-review")
	verifyCatalog := func() {
		t.Helper()
		raw, err := os.ReadFile(stateFilePath(a))
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"all_bundled_skills": true`)
		assert.Contains(t, string(raw), `"enabled_skills": null`)
	}
	verifyCatalog()
	require.NoError(t, os.RemoveAll(copyDir))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.FileExists(t, filepath.Join(copyDir, "SKILL.md"))

	update := func(req skills.WorkerStateUpdate) {
		t.Helper()
		_, err := h.UpdateWorkerSkills(t.Context(), req, false)
		require.NoError(t, err)
		require.NoError(t, h.RefreshOnStartup(t.Context()))
	}
	update(skills.WorkerStateUpdate{SyncNow: true, AutoSync: &on})
	verifyCatalog()
	update(skills.WorkerStateUpdate{UpdateEnabledSkills: true, EnabledSkills: []string{"leapmux"}})
	assert.NoDirExists(t, copyDir)
	assert.DirExists(t, filepath.Join(dir, "leapmux"))
	update(skills.WorkerStateUpdate{RemoveAllSkills: true})
	assert.NoDirExists(t, filepath.Join(dir, "leapmux"))
	update(skills.WorkerStateUpdate{AddAllSkills: true, SyncNow: true})
	verifyCatalog()
	update(skills.WorkerStateUpdate{RemoveTargets: []skills.Target{skills.TargetAgents}})
	verifyCatalog()
	assert.NoDirExists(t, copyDir)
	update(skills.WorkerStateUpdate{AddTargets: []skills.Target{skills.TargetAgents}, SyncNow: true})
	_, err = h.MutateLocalSkills(t.Context(), false, []string{dir}, []string{"agents"}, nil, []string{"leapmux-review"}, skills.Options{})
	require.NoError(t, err)
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.NoDirExists(t, copyDir)
	st, err := readAccountState(a)
	require.NoError(t, err)
	assert.NotContains(t, st.toWorkerState().Enabled, "leapmux-review")
}

func TestAgentsObstructions(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"file", "link", "nested", "extra", "unreadable", "root"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" && kind != "file" && kind != "root" {
				t.Skip("Unix links and permissions")
			}
			h, a := newTestHost(t)
			on := true
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			dir := filepath.Join(a.Home, ".agents", "skills")
			leaf := filepath.Join(dir, "leapmux")
			file := filepath.Join(leaf, "SKILL.md")
			outside := filepath.Join(a.Home, "outside")
			require.NoError(t, os.WriteFile(outside, []byte("outside"), 0o600))
			switch kind {
			case "file", "link":
				require.NoError(t, os.RemoveAll(leaf))
				if kind == "file" {
					require.NoError(t, os.WriteFile(leaf, []byte("user"), 0o600))
				} else {
					require.NoError(t, os.Symlink(outside, leaf))
				}
			case "nested":
				require.NoError(t, os.Remove(file))
				require.NoError(t, os.Symlink(outside, file))
			case "extra":
				require.NoError(t, os.WriteFile(file, []byte("edited"), 0o600))
				require.NoError(t, os.Symlink(outside, filepath.Join(leaf, "extra")))
			case "unreadable":
				if os.Geteuid() == 0 {
					t.Skip("root can read any mode")
				}
				require.NoError(t, os.Chmod(file, 0))
				t.Cleanup(func() { _ = os.Chmod(file, 0o600) })
			case "root":
				require.NoError(t, os.RemoveAll(dir))
				require.NoError(t, os.WriteFile(dir, nil, 0o600))
			}
			get, err := h.Get(t.Context(), nil)
			require.NoError(t, err)
			require.Len(t, get.Status.Agents.Notes, 1)
			note := get.Status.Agents.Notes[0]
			assert.False(t, note.CanDiff)
			if kind == "nested" || kind == "root" || kind == "unreadable" {
				assert.False(t, note.CanResolve)
				assert.Equal(t, errorNote, note.Severity)
				return
			}
			require.True(t, note.CanResolve)
			req := &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}, DryRun: true}
			preview, err := h.Set(t.Context(), req)
			require.NoError(t, err)
			require.Len(t, preview.Changes, 1)
			assert.Empty(t, preview.Changes[0].BackupPath)
			assert.NoDirExists(t, backupDirectory(a))
			req.DryRun = false
			res, err := h.Set(t.Context(), req)
			require.NoError(t, err)
			require.Len(t, res.Changes, 1)
			backup := res.Changes[0].BackupPath
			expected := "user"
			if kind == "link" {
				expected = outside + "\n"
			}
			if kind == "extra" {
				expected = "edited"
				backup = filepath.Join(backup, "SKILL.md")
				assert.FileExists(t, filepath.Join(leaf, "extra"))
			}
			raw, err := os.ReadFile(backup)
			require.NoError(t, err)
			assert.Equal(t, expected, string(raw))
			assert.FileExists(t, file)
			raw, err = os.ReadFile(outside)
			require.NoError(t, err)
			assert.Equal(t, "outside", string(raw))
			assert.Empty(t, res.Status.Agents.Notes)
		})
	}
}

func TestAgentsConfiguredCopiesOnly(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{true, false} {
		h, a := newTestHost(t)
		on, off := true, false
		_, err := h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{AutoSync: &on, AddSkills: []string{"leapmux"}, SyncNow: true}, false)
		require.NoError(t, err)
		for _, dir := range []string{".agents", ".claude"} {
			_, err := skills.Install(filepath.Join(a.Home, dir, "skills"), []string{"leapmux", "leapmux-help"}, skills.Options{})
			require.NoError(t, err)
		}
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Force: force})
		require.NoError(t, err)
		assert.NoDirExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux"))
		assert.FileExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux-help", "SKILL.md"))
		assert.FileExists(t, filepath.Join(a.Home, ".claude", "skills", "leapmux", "SKILL.md"))
	}
}

func TestAgentsRestoreObstruction(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"backup", "mkdir", "collision", "open", "write", "link"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			dir := filepath.Join(a.Home, ".agents", "skills")
			leaf := filepath.Join(dir, "leapmux")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			target := filepath.Join(a.Home, "missing")
			if phase == "link" {
				require.NoError(t, os.Mkdir(target, 0o700))
				if err := os.Symlink(target, leaf); err != nil && runtime.GOOS == "windows" {
					t.Skipf("directory symlink unavailable: %v", err)
				} else {
					require.NoError(t, err)
				}
				require.NoError(t, os.Remove(target))
			} else {
				require.NoError(t, os.WriteFile(leaf, []byte("original"), 0o600))
			}
			if phase == "backup" {
				require.NoError(t, os.MkdirAll(a.stateRoot(), 0o700))
				require.NoError(t, os.WriteFile(backupDirectory(a), nil, 0o600))
			}
			ref := skillTargetRef{target: skills.TargetAgents, targetDir: dir, skillName: "leapmux"}
			mkdir := func(path string, mode os.FileMode) error {
				if phase == "mkdir" {
					return os.ErrPermission
				}
				if phase == "collision" {
					require.NoError(t, os.Mkdir(path, mode))
				}
				return os.Mkdir(path, mode)
			}
			_, err := ref.apply(a, false, true, false, h.cfg.Now(), func(dir string, names []string, opts skills.Options) ([]skills.InstallOutcome, error) {
				if phase == "write" || phase == "link" {
					_, err := skills.Install(dir, names, opts)
					require.NoError(t, err)
				} else if phase != "open" {
					t.Fatalf("unexpected writer in %s", phase)
				}
				return nil, os.ErrPermission
			}, mkdir)
			require.Error(t, err)
			var failure *restoreError
			if phase == "collision" {
				require.ErrorAs(t, err, &failure)
				assert.Equal(t, leaf, failure.destination)
				entries, err := os.ReadDir(leaf)
				require.NoError(t, err)
				assert.Empty(t, entries)
				leaf = failure.source
			} else {
				assert.False(t, errors.As(err, &failure))
			}
			if phase == "link" {
				actual, err := os.Readlink(leaf)
				require.NoError(t, err)
				assert.Equal(t, target, actual)
				info, err := os.Lstat(leaf)
				require.NoError(t, err)
				assert.True(t, supportedSkillLink(leaf, info))
				return
			}
			raw, err := os.ReadFile(leaf)
			require.NoError(t, err)
			assert.Equal(t, "original", string(raw))
		})
	}
}

func TestAgentsPhysicalCopies(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix alias")
	}
	h, a := newTestHost(t)
	override := filepath.Join(a.Home, "claude override")
	h.cfg.Getenv = func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return override
		}
		return ""
	}
	require.NoError(t, os.Mkdir(override, 0o700))
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	require.NoError(t, os.Symlink(override, filepath.Join(a.Home, ".codex")))
	require.NoError(t, os.RemoveAll(filepath.Join(override, "skills", "leapmux")))
	cursor := filepath.Join(a.Home, ".cursor", "skills")
	require.NoError(t, os.MkdirAll(cursor, 0o700))
	get, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	status := get.Status.Agents
	require.NotNil(t, status.SkillHealth)
	assert.Equal(t, uint32(2*len(skills.Names())-1), status.SkillHealth.Current)
	assert.Equal(t, uint32(1), status.SkillHealth.Missing)
	assert.Equal(t, []string{cursor}, status.SkillHealth.UnconfiguredTargets)
	require.Len(t, status.Notes, 2)
	assert.True(t, status.Notes[0].CanResolve)
	assert.True(t, status.Notes[1].CanResolve)
	assert.Equal(t, int32(len(skills.Names())), status.InstalledSkills)
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{status.Notes[1].Id}})
	require.NoError(t, err)
	assert.Empty(t, res.ApplyError)
	assert.Empty(t, res.Status.Agents.SkillHealth.UnconfiguredTargets)
	assert.Equal(t, uint32(1), res.Status.Agents.SkillHealth.Missing)
	assert.FileExists(t, filepath.Join(cursor, "leapmux", "SKILL.md"))
}
