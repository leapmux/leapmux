package devtools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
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

// A Worker that somebody starts with another HOME, such as a build under test,
// must not replace the tools in the real home of the OS account.
func TestRefreshOnStartup_LeavesTheAccountAloneForAnotherHome(t *testing.T) {
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	dir := filepath.Join(a.Home, ".agents", "skills", "leapmux")
	old := "# older bundled leapmux\n"
	hash := digestBytes([]byte(old))
	marker, err := skills.RecordBytes(skills.Marker{
		Name: "leapmux", ManagedBy: "leapmux", Version: "0.0.1", ContentHash: hash, Files: map[string]string{"SKILL.md": hash},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(old), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, skills.MarkerFileName), marker, 0o644))
	installed := func() string {
		raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		require.NoError(t, err)
		return string(raw)
	}

	foreign := a
	foreign.ProcessHome = t.TempDir()
	h.cfg.Account = func(context.Context) (Account, error) { return foreign, nil }
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.Equal(t, old, installed(), "the process runs with another home")

	h.cfg.Account = func(context.Context) (Account, error) { return a, nil }
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.NotEqual(t, old, installed(), "the same refresh works for the home of the account")
}

func TestForeignHome(t *testing.T) {
	home := t.TempDir()
	other := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(home, alias); err != nil {
		alias = home
	}
	assert.Empty(t, foreignHome(home, home))
	assert.Empty(t, foreignHome(home+string(filepath.Separator), home), "a trailing separator is the same directory")
	assert.Empty(t, foreignHome(alias, home), "a link leads to the same directory")
	assert.Empty(t, foreignHome("", home), "a process without HOME uses the home of the account")
	assert.Equal(t, other, foreignHome(other, home))
	missing := filepath.Join(other, "missing")
	assert.Equal(t, missing, foreignHome(missing, home))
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
	for _, kind := range []string{"file", "link", "nested", "extra", "unreadable", "marker link", "unreadable marker", "root", "unreadable root"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" && kind != "file" && kind != "root" {
				t.Skip("Unix links and permissions")
			}
			h, a := newTestHost(t)
			claude := filepath.Join(a.Home, ".claude", "skills")
			if kind == "unreadable root" {
				require.NoError(t, os.MkdirAll(claude, 0o755))
			}
			on := true
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			dir := filepath.Join(a.Home, ".agents", "skills")
			leaf := filepath.Join(dir, "leapmux")
			file := filepath.Join(leaf, "SKILL.md")
			marker := filepath.Join(leaf, skills.MarkerFileName)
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
			case "marker link":
				require.NoError(t, os.Remove(marker))
				require.NoError(t, os.Symlink(outside, marker))
			case "unreadable", "unreadable marker":
				if os.Geteuid() == 0 {
					t.Skip("root can read any mode")
				}
				unreadable := file
				if kind == "unreadable marker" {
					unreadable = marker
				}
				require.NoError(t, os.Chmod(unreadable, 0))
				t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
			case "root":
				require.NoError(t, os.RemoveAll(dir))
				require.NoError(t, os.WriteFile(dir, nil, 0o600))
			case "unreadable root":
				if os.Geteuid() == 0 {
					t.Skip("root can read any mode")
				}
				require.NoError(t, os.Chmod(dir, 0))
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
				resolved, err := skills.ResolveSkillRoot(dir)
				require.NoError(t, err)
				root, err := os.OpenRoot(resolved)
				if root != nil {
					require.NoError(t, root.Close())
				}
				require.ErrorIs(t, err, os.ErrPermission)
			}
			get, err := h.Get(t.Context(), nil)
			require.NoError(t, err)
			require.Len(t, get.Status.Agents.Notes, 1)
			note := get.Status.Agents.Notes[0]
			assert.False(t, note.CanDiff)
			if kind == "unreadable root" {
				assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_INSPECT_ERROR, note.Kind)
				assert.Equal(t, dir, note.Path)
				assert.Equal(t, errorNote, note.Severity)
				assert.False(t, note.CanResolve)
				assert.Contains(t, note.Message, "permissions")
				health := get.Status.Agents.SkillHealth
				require.NotNil(t, health)
				assert.Equal(t, uint32(len(skills.Names())), health.Current)
				assert.Zero(t, health.Outdated+health.Modified+health.Unmanaged+health.Missing+health.NeedsReview)
				assert.ErrorContains(t, h.RefreshOnStartup(t.Context()), "some skill copies could not be refreshed")

				off := false
				partial, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
				require.NoError(t, err)
				assert.Contains(t, partial.ApplyError, "setup agents --off")
				assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, partial.Status.Agents.State)
				assert.Len(t, partial.Changes, len(skills.Names()))
				state, err := readAccountState(a)
				require.NoError(t, err)
				assert.False(t, state.AgentsEnabled)
				assert.True(t, state.AllBundledSkills)
				require.NotNil(t, state.SkillTargets)
				assert.ElementsMatch(t, []string{"agents", "claude"}, *state.SkillTargets)

				require.NoError(t, os.Chmod(dir, 0o755))
				require.NoError(t, h.RefreshOnStartup(t.Context()))
				assert.FileExists(t, file)
				assert.NoDirExists(t, filepath.Join(claude, "leapmux"))

				retry, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
				require.NoError(t, err)
				assert.Empty(t, retry.ApplyError)
				assert.Len(t, retry.Changes, len(skills.Names()))
				assert.NoDirExists(t, leaf)
				assert.NoDirExists(t, filepath.Join(claude, "leapmux"))
				state, err = readAccountState(a)
				require.NoError(t, err)
				assert.False(t, state.AllBundledSkills)
				assert.Nil(t, state.SkillTargets)
				return
			}
			if kind == "nested" || kind == "root" || kind == "unreadable" || kind == "marker link" || kind == "unreadable marker" {
				assert.False(t, note.CanResolve)
				assert.Equal(t, errorNote, note.Severity)
				if kind == "marker link" || kind == "unreadable marker" {
					assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_NEEDS_REVIEW, note.Kind)
					forced, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on, Force: true})
					require.NoError(t, err)
					assert.NotEmpty(t, forced.ApplyError)
					assert.Empty(t, forced.Changes)
					assert.NoDirExists(t, backupDirectory(a))
				}
				return
			}
			require.True(t, note.CanResolve)
			req := &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}, DryRun: true}
			preview, err := h.Set(t.Context(), req)
			require.NoError(t, err)
			require.Len(t, preview.Changes, 1)
			assert.Empty(t, preview.Changes[0].BackupPath)
			if kind == "file" || kind == "link" {
				assert.Equal(t, []string{leaf}, preview.Changes[0].Paths)
			}
			assert.NoDirExists(t, backupDirectory(a))
			req.DryRun = false
			res, err := h.Set(t.Context(), req)
			require.NoError(t, err)
			require.Len(t, res.Changes, 1)
			if kind == "file" || kind == "link" {
				assert.Equal(t, []string{leaf}, res.Changes[0].Paths)
			}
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

func TestAgentsInvalidSkillMarker(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"malformed JSON", "invalid manifest"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			on, off := true, false
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			dir := filepath.Join(a.Home, ".agents", "skills")
			leaf := filepath.Join(dir, "leapmux")
			marker := filepath.Join(leaf, skills.MarkerFileName)
			file := filepath.Join(leaf, "SKILL.md")
			extra := filepath.Join(leaf, "extra")
			extraBytes := []byte("keep this extra")
			edit := []byte("local skill edit")
			invalidMarker := []byte("{invalid")
			if scenario == "invalid manifest" {
				invalidMarker, err = skills.RecordBytes(skills.Marker{
					Name: "leapmux", ManagedBy: "leapmux", Version: "0.0.1",
					Files: map[string]string{
						"extra":        digestBytes(extraBytes),
						"../unrelated": digestBytes(extraBytes),
					},
				})
				require.NoError(t, err)
			}
			require.NoError(t, os.WriteFile(marker, invalidMarker, 0o600))
			require.NoError(t, os.WriteFile(file, edit, 0o600))
			require.NoError(t, os.WriteFile(extra, extraBytes, 0o600))

			read := func(path string) []byte {
				t.Helper()
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				return raw
			}
			assertRepairable := func() *pb.SetupNote {
				t.Helper()
				get, err := h.Get(t.Context(), nil)
				require.NoError(t, err)
				require.Len(t, get.Status.Agents.Notes, 1)
				note := get.Status.Agents.Notes[0]
				assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED, note.Kind)
				assert.Equal(t, warningNote, note.Severity)
				assert.True(t, note.CanDiff)
				require.True(t, note.CanResolve)
				return note
			}
			note := assertRepairable()
			diffs, err := h.DiffSkills(t.Context(), &pb.DiffWorkerSkillsRequest{
				SkillNames: []string{"leapmux"}, Targets: []string{"agents"},
			})
			require.NoError(t, err)
			require.Len(t, diffs.Results, 1)
			assert.Equal(t, string(skills.StateUnmanaged), diffs.Results[0].State)
			var skillDiff string
			for _, fileDiff := range diffs.Results[0].Files {
				if fileDiff.RelativeFile == "SKILL.md" {
					skillDiff = fileDiff.UnifiedDiff
				}
			}
			assert.Contains(t, skillDiff, string(edit))

			preview, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}, DryRun: true})
			require.NoError(t, err)
			require.Len(t, preview.Changes, 1)
			assert.Empty(t, preview.ApplyError)
			assert.Empty(t, preview.Changes[0].BackupPath)
			assert.NoDirExists(t, backupDirectory(a))
			assert.Equal(t, invalidMarker, read(marker))

			offResult, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Force: true})
			require.NoError(t, err)
			assert.Empty(t, offResult.ApplyError)
			assert.Len(t, offResult.Changes, len(skills.Names())-1)
			assert.Equal(t, invalidMarker, read(marker))
			assert.Equal(t, edit, read(file))
			assert.Equal(t, extraBytes, read(extra))

			onResult, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			assert.Empty(t, onResult.ApplyError)
			note = assertRepairable()
			repair, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}})
			require.NoError(t, err)
			assert.Empty(t, repair.ApplyError)
			assert.Empty(t, repair.Status.Agents.Notes)
			require.Len(t, repair.Changes, 1)
			backup := repair.Changes[0].BackupPath
			assert.Equal(t, invalidMarker, read(filepath.Join(backup, skills.MarkerFileName)))
			assert.Equal(t, edit, read(filepath.Join(backup, "SKILL.md")))
			assert.Equal(t, extraBytes, read(extra))
			skill, ok := skills.Lookup("leapmux")
			require.True(t, ok)
			assert.Equal(t, skill.Content(), string(read(file)))
			assert.Equal(t, skills.StateUpToDate, skills.InspectOne(dir, skill).State)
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
		_, err = skills.Install(filepath.Join(a.Home, ".claude", "skills"), []string{"leapmux-review"}, skills.Options{})
		require.NoError(t, err)
		get, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.NotNil(t, get.Status.Agents.SkillHealth)
		assert.Equal(t, uint32(1), get.Status.Agents.SkillHealth.Current)

		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Force: force})
		require.NoError(t, err)
		assert.NoDirExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux"))
		assert.FileExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux-help", "SKILL.md"))
		assert.FileExists(t, filepath.Join(a.Home, ".claude", "skills", "leapmux", "SKILL.md"))
	}
}

func TestAgentsRestoreObstruction(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"backup", "removeFail", "collision", "write", "link"} {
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
			replace := func(targetDir, name string, opts skills.Options) (bool, error) {
				switch phase {
				case "removeFail":
					return false, os.ErrPermission
				case "collision":
					require.NoError(t, os.Remove(filepath.Join(targetDir, name)))
					require.NoError(t, os.Mkdir(filepath.Join(targetDir, name), 0o755))
					return true, os.ErrExist
				case "write", "link":
					removed, err := skills.ReplaceObstruction(targetDir, name, opts)
					require.NoError(t, err)
					require.True(t, removed)
					return true, os.ErrPermission
				default:
					require.Failf(t, "unexpected replace", "unexpected replace in %s", phase)
					return false, nil
				}
			}
			_, err := ref.apply(a, false, true, false, h.cfg.Now(), skills.Install, replace)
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
				assert.True(t, setupfs.SupportedSymlink(leaf, info))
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
	agents := filepath.Join(a.Home, ".agents", "skills")
	olderLeaf := filepath.Join(agents, "leapmux")
	olderContent := "# Older LeapMux skill\n"
	writeOutdatedSkillFixture(t, olderLeaf, "leapmux", map[string]string{"SKILL.md": olderContent})
	// The Antigravity directory appears after the user enables skills.
	antigravity := filepath.Join(a.Home, ".gemini", "config", "skills")
	require.NoError(t, os.MkdirAll(antigravity, 0o700))
	get, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	status := get.Status.Agents
	require.NotNil(t, status.SkillHealth)
	assert.Equal(t, uint32(2*len(skills.Names())-2), status.SkillHealth.Current)
	assert.Equal(t, uint32(1), status.SkillHealth.Missing)
	assert.Equal(t, uint32(1), status.SkillHealth.Outdated)
	require.Len(t, status.Notes, 3)
	notes := make(map[pb.SetupNoteKind]*pb.SetupNote)
	for _, note := range status.Notes {
		assert.True(t, note.CanResolve)
		notes[note.Kind] = note
	}
	require.Contains(t, notes, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_MISSING)
	outdated := notes[pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_OUTDATED]
	require.NotNil(t, outdated)
	assert.Equal(t, warningNote, outdated.Severity)
	assert.Equal(t, filepath.Join(olderLeaf, "SKILL.md"), outdated.Path)

	updated, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{outdated.Id}})
	require.NoError(t, err)
	assert.Empty(t, updated.ApplyError)
	require.Len(t, updated.Changes, 1)
	backup, err := os.ReadFile(filepath.Join(updated.Changes[0].BackupPath, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, olderContent, string(backup))
	bundled, ok := skills.Lookup("leapmux")
	require.True(t, ok)
	actual, err := os.ReadFile(filepath.Join(olderLeaf, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, bundled.Content(), string(actual))
	assert.Zero(t, updated.Status.Agents.SkillHealth.Outdated)
	assert.NoDirExists(t, filepath.Join(antigravity, "leapmux"))

	enroll := notes[pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_TARGET_UNCONFIGURED]
	require.NotNil(t, enroll)
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{enroll.Id}})
	require.NoError(t, err)
	assert.Empty(t, res.ApplyError)
	assert.Equal(t, uint32(1), res.Status.Agents.SkillHealth.Missing)
	assert.FileExists(t, filepath.Join(antigravity, "leapmux", "SKILL.md"))
}

func writeOutdatedSkillFixture(t *testing.T, leaf, name string, files map[string]string) {
	t.Helper()
	hashes := make(map[string]string, len(files))
	for rel, content := range files {
		path := filepath.Join(leaf, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		hashes[rel] = digestBytes([]byte(content))
	}
	marker, err := skills.RecordBytes(skills.Marker{
		Name: name, ManagedBy: "leapmux", Version: "0.0.1", ContentHash: hashes["SKILL.md"], Files: hashes,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(leaf, skills.MarkerFileName), marker, 0o600))
}

func TestAgentsRepairChecksActualWriteParents(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permissions")
	}
	for _, scenario := range []string{"changed nested member", "unchanged nested member"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			on := true
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			leaf := filepath.Join(a.Home, ".agents", "skills", "leapmux-review")
			child := filepath.Join(leaf, "agents")
			edited := filepath.Join(leaf, "SKILL.md")
			blocked := scenario == "changed nested member"
			if blocked {
				edited = filepath.Join(child, "openai.yaml")
			}
			require.NoError(t, os.WriteFile(edited, []byte("user edit"), 0o600))
			require.NoError(t, os.Chmod(child, 0o500))
			t.Cleanup(func() { _ = os.Chmod(child, 0o755) })

			status, err := h.Get(t.Context(), nil)
			require.NoError(t, err)
			require.Len(t, status.Status.Agents.Notes, 1)
			note := status.Status.Agents.Notes[0]
			assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED, note.Kind)
			assert.True(t, note.CanDiff)
			assert.Equal(t, !blocked, note.CanResolve)
			if blocked {
				assert.Contains(t, note.Message, child)
				selected, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}, DryRun: true})
				assert.ErrorIs(t, err, ErrInvalidArgument)
				assert.Nil(t, selected)
				force := &pb.SetDevtoolsRequest{Agents: &on, Force: true, DryRun: true}
				preview, err := h.Set(t.Context(), force)
				require.NoError(t, err)
				assert.Empty(t, preview.Changes)
				assert.NotEmpty(t, preview.ApplyError)
				force.DryRun = false
				actual, err := h.Set(t.Context(), force)
				require.NoError(t, err)
				assert.Empty(t, actual.Changes)
				assert.Equal(t, []string{"Allow writes to " + child + " and try again."}, actual.Warnings)
				assert.NotEmpty(t, actual.ApplyError)
				assert.NoDirExists(t, backupDirectory(a))
				raw, err := os.ReadFile(edited)
				require.NoError(t, err)
				assert.Equal(t, "user edit", string(raw))
				return
			}

			repaired, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}})
			require.NoError(t, err)
			assert.Empty(t, repaired.ApplyError)
			require.Len(t, repaired.Changes, 1)
			assert.Empty(t, repaired.Status.Agents.Notes)
		})
	}
	t.Run("missing copy", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		dir := filepath.Join(a.Home, ".agents", "skills")
		require.NoError(t, os.RemoveAll(filepath.Join(dir, "leapmux-review")))
		require.NoError(t, os.Chmod(dir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

		status, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, status.Status.Agents.Notes, 1)
		note := status.Status.Agents.Notes[0]
		assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_MISSING, note.Kind)
		assert.False(t, note.CanResolve)
		assert.Equal(t, "Allow writes to "+dir+" and try again.", note.Message)
	})
}

func TestAgentsRepairChecksRetirementParents(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permissions")
	}
	for _, edited := range []bool{false, true} {
		scenario := "unchanged retired member"
		if edited {
			scenario = "edited retired member"
		}
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			on := true
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			leaf := filepath.Join(a.Home, ".agents", "skills", "leapmux")
			parent := filepath.Join(leaf, "retired")
			member := filepath.Join(parent, "old")
			writeOutdatedSkillFixture(t, leaf, "leapmux", map[string]string{
				"SKILL.md":    "old skill",
				"retired/old": "retired file",
			})
			if edited {
				require.NoError(t, os.WriteFile(member, []byte("edited retired file"), 0o600))
			}
			require.NoError(t, os.Chmod(parent, 0o500))
			t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

			status, err := h.Get(t.Context(), nil)
			require.NoError(t, err)
			require.Len(t, status.Status.Agents.Notes, 1)
			note := status.Status.Agents.Notes[0]
			assert.Equal(t, edited, note.CanResolve)
			if !edited {
				assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_OUTDATED, note.Kind)
				guidance := "Allow writes to " + parent + " and try again."
				assert.Equal(t, guidance, note.Message)
				for _, dryRun := range []bool{true, false} {
					forced, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on, Force: true, DryRun: dryRun})
					require.NoError(t, err)
					assert.Empty(t, forced.Changes)
					assert.NotEmpty(t, forced.ApplyError)
					assert.Equal(t, []string{guidance}, forced.Warnings)
					assert.NoDirExists(t, backupDirectory(a))
				}
				require.NoError(t, os.Chmod(parent, 0o700))
				status, err = h.Get(t.Context(), nil)
				require.NoError(t, err)
				require.Len(t, status.Status.Agents.Notes, 1)
				note = status.Status.Agents.Notes[0]
			}
			require.True(t, note.CanResolve)
			repair, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}})
			require.NoError(t, err)
			assert.Empty(t, repair.ApplyError)
			require.Len(t, repair.Changes, 1)
			assert.Empty(t, repair.Status.Agents.Notes)
			if edited {
				raw, err := os.ReadFile(member)
				require.NoError(t, err)
				assert.Equal(t, "edited retired file", string(raw))
			} else {
				assert.NoDirExists(t, parent)
				raw, err := os.ReadFile(filepath.Join(repair.Changes[0].BackupPath, "retired", "old"))
				require.NoError(t, err)
				assert.Equal(t, "retired file", string(raw))
			}
		})
	}
}

func TestAgentsPruneWarnings(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Unix directory permissions")
	}
	for _, operation := range []string{"repair", "enable", "off", "standalone uninstall"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			on := true
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
			require.NoError(t, err)
			dir := filepath.Join(a.Home, ".agents", "skills")
			leaf := filepath.Join(dir, "leapmux")
			writeOutdatedSkillFixture(t, leaf, "leapmux", map[string]string{
				"SKILL.md":      "old skill",
				"a/nested/old":  "retired one",
				"a/nested/old2": "retired two",
				"b/nested/old":  "retired three",
				"c/old":         "retired four",
				"z/old":         "retired five",
			})
			extra := filepath.Join(leaf, "c", "user.txt")
			require.NoError(t, os.WriteFile(extra, []byte("user file"), 0o600))
			for _, rel := range []string{"a", "b"} {
				parent := filepath.Join(leaf, rel)
				require.NoError(t, os.Chmod(parent, 0o500))
				t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
			}

			if operation == "standalone uninstall" {
				results, err := skills.Uninstall(dir, []string{"leapmux"}, skills.Options{})
				require.NoError(t, err)
				require.Len(t, results, 1)
				assert.Equal(t, skills.ActionRemoved, results[0].Action)
			} else {
				req := &pb.SetDevtoolsRequest{Agents: &on}
				switch operation {
				case "repair":
					status, err := h.Get(t.Context(), nil)
					require.NoError(t, err)
					require.Len(t, status.Status.Agents.Notes, 1)
					note := status.Status.Agents.Notes[0]
					require.True(t, note.CanResolve)
					req = &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}}
				case "off":
					off := false
					req.Agents = &off
				}
				res, err := h.Set(t.Context(), req)
				require.NoError(t, err)
				assert.Empty(t, res.ApplyError)
				assert.Empty(t, res.RestoreFailures)
				assert.Equal(t, []string{
					"Check the folder at " + filepath.Join(leaf, "a", "nested") + " and remove it only if it is empty.",
					"Check the folder at " + filepath.Join(leaf, "b", "nested") + " and remove it only if it is empty.",
				}, res.Warnings)
				require.NotEmpty(t, res.Changes)
				assert.DirExists(t, res.Changes[0].BackupPath)
			}

			assert.NoDirExists(t, filepath.Join(leaf, "z"))
			rawExtra, err := os.ReadFile(extra)
			require.NoError(t, err)
			assert.Equal(t, "user file", string(rawExtra))
			assert.NoFileExists(t, filepath.Join(leaf, "c", "old"))
			for _, rel := range []string{"a", "b"} {
				entries, err := os.ReadDir(filepath.Join(leaf, rel, "nested"))
				require.NoError(t, err)
				assert.Empty(t, entries)
			}
			if operation == "off" || operation == "standalone uninstall" {
				assert.NoFileExists(t, filepath.Join(leaf, "SKILL.md"))
				assert.NoFileExists(t, filepath.Join(leaf, skills.MarkerFileName))
			} else {
				skill, ok := skills.Lookup("leapmux")
				require.True(t, ok)
				assert.Equal(t, skills.StateUpToDate, skills.InspectOne(dir, skill).State)
				raw, err := os.ReadFile(filepath.Join(leaf, "SKILL.md"))
				require.NoError(t, err)
				assert.Equal(t, skill.Content(), string(raw))
			}
		})
	}
}

func TestAgentsStaleObstructionPathRejectsReplacement(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	leaf := filepath.Join(a.Home, ".agents", "skills", "leapmux")
	require.NoError(t, os.RemoveAll(leaf))
	require.NoError(t, os.WriteFile(leaf, []byte("old obstruction"), 0o600))
	before, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, before.Status.Agents.Notes, 1)
	old := before.Status.Agents.Notes[0]
	require.True(t, old.CanResolve)
	require.Equal(t, leaf, old.Path)

	require.NoError(t, os.Remove(leaf))
	require.NoError(t, os.Mkdir(leaf, 0o755))
	member := filepath.Join(leaf, "SKILL.md")
	userContent := []byte("different user's skill directory")
	require.NoError(t, os.WriteFile(member, userContent, 0o600))
	after, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, after.Status.Agents.Notes, 1)
	current := after.Status.Agents.Notes[0]
	require.True(t, current.CanResolve)
	assert.Equal(t, old.Kind, current.Kind)
	assert.Equal(t, member, current.Path)
	assert.NotEqual(t, old.Id, current.Id)

	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{old.Id}})
	assert.ErrorIs(t, err, ErrInvalidArgument)
	assert.Nil(t, res)
	assert.NoDirExists(t, backupDirectory(a))
	actual, err := os.ReadFile(member)
	require.NoError(t, err)
	assert.Equal(t, userContent, actual)
}

func TestAgentsDeepReviewRegressions(t *testing.T) {
	t.Parallel()

	t.Run("SCAN-5 partial sync tracks written targets so turn-off cleans them up", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		// Block ~/.claude/skills with a regular file so ~/.agents/skills writes succeed
		// while ~/.claude/skills fails.
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".claude", "skills"), []byte("blocker"), 0o600))

		on, off := true, false
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		require.NotEmpty(t, res.ApplyError)
		agentsSkill := filepath.Join(a.Home, ".agents", "skills", "leapmux", "SKILL.md")
		require.FileExists(t, agentsSkill)

		// Turning Agents off must clean up the skills that were already written.
		offRes, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
		require.NoError(t, err)
		require.Empty(t, offRes.ApplyError)
		assert.NoFileExists(t, agentsSkill)
	})

	t.Run("REMOVALS-6 canceled context does not emit false SKILL_INSPECT_ERROR", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		insp := h.inspectAgents(ctx, a, AccountState{AgentsEnabled: true})
		assert.Empty(t, insp.status.Notes)
	})

	t.Run("REMOVALS-10 regular file at ~/.claude is ignored as a non-target", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".claude"), []byte("user note"), 0o600))

		get, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, get.Status.Agents.Notes)

		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		assert.Empty(t, res.ApplyError)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, res.Status.Agents.State)
		assert.Empty(t, res.Status.Agents.Notes)
	})

	t.Run("REMOVALS-4 follow-up forced off cleans locally edited skills left by non-forced off", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o755))

		on, off := true, false
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)

		// Edit leapmux in both .agents and .claude, add a user-only file, and create an unmanaged skill.
		agentsLeaf := filepath.Join(a.Home, ".agents", "skills", "leapmux")
		claudeLeaf := filepath.Join(a.Home, ".claude", "skills", "leapmux")
		unmanagedDir := filepath.Join(a.Home, ".agents", "skills", "leapmux-review")
		require.NoError(t, os.WriteFile(filepath.Join(agentsLeaf, "SKILL.md"), []byte("edited agents"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(agentsLeaf, "notes.txt"), []byte("keep me"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(claudeLeaf, "SKILL.md"), []byte("edited claude"), 0o600))
		require.NoError(t, os.Remove(filepath.Join(unmanagedDir, skills.MarkerFileName)))

		// Non-forced off clears state and leaves modified and unmanaged copies intact.
		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		assert.FileExists(t, filepath.Join(agentsLeaf, "SKILL.md"))
		assert.FileExists(t, filepath.Join(claudeLeaf, "SKILL.md"))
		assert.FileExists(t, filepath.Join(unmanagedDir, "SKILL.md"))

		// Follow-up forced off dry-run previews the modified removals without mutating disk.
		dry, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Force: true, DryRun: true})
		require.NoError(t, err)
		require.Empty(t, dry.ApplyError)
		assert.Len(t, dry.Changes, 2)
		assert.FileExists(t, filepath.Join(agentsLeaf, "SKILL.md"))
		assert.FileExists(t, filepath.Join(claudeLeaf, "SKILL.md"))

		// Follow-up forced off backs up and removes tracked files of modified copies,
		// preserves user-added files, and leaves unmanaged directories untouched.
		forced, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Force: true})
		require.NoError(t, err)
		require.Empty(t, forced.ApplyError)
		assert.Len(t, forced.Changes, 2)
		for _, ch := range forced.Changes {
			assert.NotEmpty(t, ch.BackupPath)
		}
		assert.NoFileExists(t, filepath.Join(agentsLeaf, "SKILL.md"))
		assert.NoFileExists(t, filepath.Join(agentsLeaf, skills.MarkerFileName))
		assert.FileExists(t, filepath.Join(agentsLeaf, "notes.txt"))
		assert.NoDirExists(t, claudeLeaf)
		assert.FileExists(t, filepath.Join(unmanagedDir, "SKILL.md"))
	})
}
