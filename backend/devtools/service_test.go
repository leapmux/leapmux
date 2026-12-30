package devtools

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func digestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestSet_SingleCapabilityDryRunAndPartialFlush(t *testing.T) {
	t.Run("omitted capability unchanged and dry_run makes zero disk changes", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		on := true
		dryResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{
			Terminal: &on,
			Agents:   &on,
			DryRun:   true,
		})
		require.NoError(t, err)
		assert.NotEmpty(t, dryResp.GetChanges())
		assert.NoFileExists(t, stateFilePath(a))
		assert.NoFileExists(t, filepath.Join(userCommandDir(a), commandFilename("leapmux")))
		assert.NoDirExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux"))

		// Enable only Terminal; Agents stays OFF.
		resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, resp.GetStatus().GetAgents().GetState())

		// Enable only Agents; Terminal stays ON.
		resp, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetAgents().GetState())
	})

	t.Run("unknown resolve_note_ids returns ErrInvalidArgument", func(t *testing.T) {
		h, _ := newTestHost(t)
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{
			ResolveNoteIds: []string{"nonexistent:note"},
		})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	t.Run("malformed state.json returns clear error", func(t *testing.T) {
		h, a := newTestHost(t)
		require.NoError(t, ensurePrivateDir(a.stateRoot()))
		require.NoError(t, atomicfile.WriteFileDurable(stateFilePath(a), []byte("{not json"), 0o600))
		_, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
		require.ErrorContains(t, err, "parse developer tools settings")
	})

	t.Run("saves completed command ownership on a later failure", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		// Block ~/.agents/skills with a regular file so Agents fails AFTER Terminal CLI installs.
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".agents"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".agents", "skills"), []byte("blocker"), 0o644))

		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on})
		require.NoError(t, err)
		assert.NotEmpty(t, res.ApplyError)

		// Managed CLI paths written before the Agents failure must be persisted in state.json.
		st, rErr := readAccountState(a)
		require.NoError(t, rErr)
		assert.True(t, st.TerminalEnabled)
		assert.Len(t, st.ManagedCLIPaths, 2)
	})

	t.Run("concurrent Set and RefreshOnStartup are race-free", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		on := true
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on})
			}()
			go func() {
				defer wg.Done()
				_ = h.RefreshOnStartup(t.Context())
			}()
		}
		wg.Wait()

		resp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetAgents().GetState())
	})
}

func TestSet_EphemeralUnavailable(t *testing.T) {
	h, _ := newTestHost(t)
	h.cfg.Ephemeral = true

	resp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, resp.GetStatus().GetTerminal().GetState())
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, resp.GetStatus().GetAgents().GetState())
	assert.NotEmpty(t, resp.GetStatus().GetTerminal().GetUnavailableReason())

	on := true
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.ErrorIs(t, err, ErrEphemeral)
}

func TestSet_BatchSelection(t *testing.T) {
	t.Parallel()
	h, a := setupShellTestHost(t, nil)
	h.cfg.Getenv = func(k string) string {
		if k == "PATH" {
			return userCommandDir(a)
		}
		return ""
	}
	require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o700))
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on})
	require.NoError(t, err)
	missing := filepath.Join(userCommandDir(a), commandFilename("lmx"))
	// The unrelated program wins on PATH. The local leapmux remains
	// available as the target of the selected lmx repair.
	otherDir := filepath.Join(a.Home, "other-bin")
	require.NoError(t, os.Mkdir(otherDir, 0o700))
	other := filepath.Join(otherDir, commandFilename("leapmux"))
	h.cfg.Getenv = func(k string) string {
		if k == "PATH" {
			return otherDir + string(os.PathListSeparator) + userCommandDir(a)
		}
		return ""
	}
	require.NoError(t, os.Remove(missing))
	testutil.WriteExecutable(t, other, "other")
	originals := make(map[string]string)
	for _, target := range []string{".agents", ".claude"} {
		for _, name := range skills.Names() {
			path := filepath.Join(a.Home, target, "skills", name, "SKILL.md")
			originals[path] = target + "/" + name
			require.NoError(t, os.WriteFile(path, []byte(originals[path]), 0o600))
		}
	}
	get, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	var ids []string
	for _, note := range get.Status.Agents.Notes {
		ids = append(ids, note.Id)
	}
	require.Len(t, ids, len(originals))
	slices.Reverse(ids)
	require.Len(t, get.Status.Terminal.Notes, 2)
	require.Equal(t, missing, get.Status.Terminal.Notes[1].Path)
	ids = append(ids, get.Status.Terminal.Notes[1].Id, ids[0], "private-stale")
	for _, req := range []*pb.SetDevtoolsRequest{
		{ResolveNoteIds: ids[:1], Force: true},
		{ResolveNoteIds: ids[:1], Terminal: &on},
		{ResolveNoteIds: ids[:1], Agents: &on},
		{ResolveNoteIds: []string{""}},
		{ResolveNoteIds: []string{ids[0], " \t"}},
	} {
		_, err = h.Set(t.Context(), req)
		assert.ErrorIs(t, err, ErrInvalidArgument)
	}
	assert.NoDirExists(t, backupDirectory(a))
	preview, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: ids, DryRun: true})
	require.NoError(t, err)
	require.Empty(t, preview.ApplyError)
	require.Len(t, preview.Changes, len(originals)+1)
	for _, change := range preview.Changes {
		assert.Empty(t, change.BackupPath)
	}
	assert.NoFileExists(t, missing)
	assert.NoDirExists(t, backupDirectory(a))
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: ids})
	require.NoError(t, err)
	require.Empty(t, res.ApplyError)
	require.Len(t, res.Changes, len(originals)+1)
	assert.Equal(t, []string{"This item changed. Refresh to check again."}, res.Warnings)
	assert.Equal(t, []string{missing}, res.Changes[0].Paths)
	assert.Empty(t, res.Changes[0].BackupPath)
	assert.FileExists(t, missing)
	for i, change := range res.Changes[1:] {
		path := get.Status.Agents.Notes[i].Path
		require.Equal(t, []string{path}, change.Paths)
		assert.Equal(t, preview.Changes[i+1].Paths, change.Paths)
		require.Contains(t, originals, path)
		saved, err := os.ReadFile(filepath.Join(change.BackupPath, "SKILL.md"))
		require.NoError(t, err)
		assert.Equal(t, originals[path], string(saved))
		delete(originals, path)
	}
	assert.Empty(t, originals)
	assert.Empty(t, res.Status.Agents.Notes)
	assert.True(t, res.TerminalConfigured)
	raw, err := os.ReadFile(other)
	require.NoError(t, err)
	assert.Equal(t, "other", string(raw))
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: ids})
	require.ErrorIs(t, err, ErrInvalidArgument)
	assert.NotContains(t, err.Error(), "private-stale")
}

func TestSet_BackupFailureKeepsEditedCopyAndRepairsMissingSibling(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	on := true
	setup, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	require.Empty(t, setup.ApplyError)
	dir := filepath.Join(a.Home, ".agents", "skills")
	edited := filepath.Join(dir, "leapmux", "SKILL.md")
	missing := filepath.Join(dir, "leapmux-review")
	require.NoError(t, os.WriteFile(edited, []byte("keep this edit"), 0o600))
	require.NoError(t, os.RemoveAll(missing))
	require.NoError(t, os.WriteFile(backupDirectory(a), []byte("occupied"), 0o600))

	before, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	notes := before.Status.Agents.Notes
	require.Len(t, notes, 2)
	require.Equal(t, edited, notes[0].Path)
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{notes[0].Id, notes[1].Id}})
	require.NoError(t, err)
	assert.Contains(t, res.ApplyError, "leapmux")
	assert.Empty(t, res.RestoreFailures)
	require.Len(t, res.Changes, 1)
	assert.Equal(t, []string{filepath.Join(missing, "SKILL.md")}, res.Changes[0].Paths)
	assert.Empty(t, res.Changes[0].BackupPath)
	assert.FileExists(t, filepath.Join(missing, skills.MarkerFileName))
	raw, err := os.ReadFile(edited)
	require.NoError(t, err)
	assert.Equal(t, "keep this edit", string(raw))
	after, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, after.Status.Agents.Notes, 1)
	assert.Equal(t, notes[0].Id, after.Status.Agents.Notes[0].Id)
	assert.Equal(t, res.Status.Agents.SkillHealth.Current, after.Status.Agents.SkillHealth.Current)

	require.NoError(t, os.Remove(backupDirectory(a)))
	retry, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{notes[0].Id}})
	require.NoError(t, err)
	require.Empty(t, retry.ApplyError)
	require.Len(t, retry.Changes, 1)
	saved, err := os.ReadFile(filepath.Join(retry.Changes[0].BackupPath, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, "keep this edit", string(saved))
	assert.Empty(t, retry.Status.Agents.Notes)
}

func TestSet_DestinationAndNoWork(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	for _, v := range []bool{true, false} {
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &v, Agents: &v, ExpectedDestinationId: "previous"})
		assert.ErrorIs(t, err, ErrInvalidArgument)
		assert.NoDirExists(t, a.stateRoot())
	}
	_, err := h.Set(t.Context(), nil)
	require.NoError(t, err)
	assert.NoFileExists(t, stateFilePath(a))
}

func TestSet_OffPersistence(t *testing.T) {
	t.Parallel()
	for _, failAt := range []int{1, 2} {
		h, a := newTestHost(t)
		on, off := true, false
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		count := 0
		h.saveState = func(a Account, st AccountState) error {
			count++
			if count == failAt {
				return errors.New("forced save failure")
			}
			return saveAccountState(a, st)
		}
		result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
		require.NoError(t, err)
		assert.Contains(t, result.ApplyError, "save")
		h.saveState = saveAccountState
		require.NoError(t, h.RefreshOnStartup(t.Context()))
		path := filepath.Join(a.Home, ".agents", "skills", "leapmux")
		if failAt == 1 {
			assert.DirExists(t, path)
		} else {
			assert.NoDirExists(t, path)
		}
		retry, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
		require.NoError(t, err)
		assert.Empty(t, retry.ApplyError)
		assert.NoDirExists(t, path)
	}
}

func TestSet_ApplicationAndSaveFailure(t *testing.T) {
	t.Parallel()
	for _, unreadable := range []bool{false, true} {
		h, a := setupShellTestHost(t, nil)
		h.cfg.WorkerID = "owner"
		on := true
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".agents"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".agents", "skills"), nil, 0o600))
		h.saveState = func(a Account, _ AccountState) error {
			if unreadable {
				require.NoError(t, os.WriteFile(stateFilePath(a), []byte("{"), 0o600))
			}
			return errors.Join(
				os.ErrPermission,
				&restoreError{source: "/saved", destination: "/command", instruction: "Restore the command."},
				fmt.Errorf("restore failed: %w", &restoreError{source: "/second backup", destination: "/second command", instruction: "Move the second command back."}),
			)
		}
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on})
		require.NoError(t, err)
		assert.Contains(t, res.ApplyError, "skills")
		assert.Contains(t, res.ApplyError, "save")
		assert.False(t, res.TerminalConfigured)
		require.Len(t, res.RestoreFailures, 2)
		assert.Equal(t, "/saved", res.RestoreFailures[0].SourcePath)
		assert.Equal(t, "/command", res.RestoreFailures[0].DestinationPath)
		assert.Equal(t, "Restore the command.", res.RestoreFailures[0].Instruction)
		assert.Equal(t, "/second backup", res.RestoreFailures[1].SourcePath)
		assert.Equal(t, "/second command", res.RestoreFailures[1].DestinationPath)
		assert.Equal(t, "Move the second command back.", res.RestoreFailures[1].Instruction)
		assert.NotContains(t, res.ApplyError, "/second backup")
		assert.Equal(t, "owner", res.Status.WorkerId)
		assert.Equal(t, a.destinationID(), res.Status.DestinationId)
		require.Len(t, res.Changes, 2)
		for _, change := range res.Changes {
			assert.FileExists(t, change.Paths[0])
		}
		if unreadable {
			assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, res.Status.Terminal.State)
			assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, res.Status.Agents.State)
		} else {
			assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, res.Status.Terminal.State)
		}
	}
}

func TestSet_PartialOff(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	on, off := true, false
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	dir := filepath.Join(a.Home, ".agents", "skills")
	blocked := filepath.Join(dir, "leapmux", "SKILL.md")
	require.NoError(t, os.Rename(blocked, blocked+".original"))
	require.NoError(t, os.Mkdir(blocked, 0o700))
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
	require.NoError(t, err)
	assert.Contains(t, res.ApplyError, "setup agents --off")
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, res.Status.Agents.State)
	require.NoError(t, os.Remove(blocked))
	require.NoError(t, os.Rename(blocked+".original", blocked))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.NoDirExists(t, filepath.Join(dir, "leapmux-review"))
	retry, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off})
	require.NoError(t, err)
	assert.Empty(t, retry.ApplyError)
	assert.NoFileExists(t, blocked)
}

func TestSet_PreviewKeepsInspectedSwitches(t *testing.T) {
	t.Parallel()
	h, a := setupShellTestHost(t, []string{"zsh"})
	on, off := true, false
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on, Terminal: &on})
	require.NoError(t, err)
	before, err := os.ReadFile(stateFilePath(a))
	require.NoError(t, err)
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Terminal: &off, DryRun: true})
	require.NoError(t, err)
	assert.NotEmpty(t, res.Changes)
	assert.False(t, res.TerminalConfigured)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, res.Status.Terminal.State)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, res.Status.Agents.State)
	after, err := os.ReadFile(stateFilePath(a))
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestSet_ChangedSkillChoice(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, "claude")
	require.NoError(t, os.Mkdir(dir, 0o700))
	h.cfg.Getenv = func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return dir
		}
		return ""
	}
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)
	edit := func() string {
		t.Helper()
		path := filepath.Join(dir, "skills", "leapmux", "SKILL.md")
		require.NoError(t, os.WriteFile(path, []byte("mine"), 0o600))
		resp, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, resp.Status.Agents.Notes, 1)
		return resp.Status.Agents.Notes[0].Id
	}
	stale := &pb.SetDevtoolsRequest{ResolveNoteIds: []string{edit()}}
	require.NoError(t, os.Remove(filepath.Join(dir, "skills", "leapmux", skills.MarkerFileName)))
	_, err = h.Set(t.Context(), stale)
	require.ErrorIs(t, err, ErrInvalidArgument)
	stale.ResolveNoteIds[0] = edit()
	moved := dir + "-moved"
	require.NoError(t, os.Rename(dir, moved))
	dir = moved
	_, err = h.Set(t.Context(), stale)
	require.ErrorIs(t, err, ErrInvalidArgument)
	assert.NoDirExists(t, backupDirectory(a))
}

func TestSet_TerminalResult(t *testing.T) {
	t.Parallel()
	h, a := setupShellTestHost(t, []string{"zsh"})
	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return userCommandDir(a)
		}
		return ""
	}
	on := true
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.Identity{Version: "other-build"}, "new")
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.False(t, res.TerminalConfigured)
	assert.NotEmpty(t, res.Warnings)
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, state.LastVersion)
	h.cfg.Generator = ""
	for _, expected := range []bool{true, false} {
		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Equal(t, expected, res.TerminalConfigured)
	}
}

func TestSet_TerminalResultWithManualUninstallGuidance(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("source"))
	testutil.WriteExecutable(t, source, "bundled")
	h.cfg.CommandSource = source
	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return userCommandDir(a)
		}
		return ""
	}
	writer := h.writeCLI
	h.writeCLI = func(bin, name, source string, old ManagedCLIEntry, requireVacant bool) (cliWriteResult, error) {
		written, err := writer(bin, name, source, old, requireVacant)
		return cliWriteResult{retired: written.retired}, err
	}

	on := true
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, res.ApplyError)
	require.Len(t, res.Changes, 2)
	require.Equal(t, []string{
		manualCLIUninstall(filepath.Join(userCommandDir(a), commandFilename("leapmux"))),
		manualCLIUninstall(filepath.Join(userCommandDir(a), commandFilename("lmx"))),
	}, res.Warnings)
	assert.True(t, res.TerminalConfigured)
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, state.ManagedCLIPaths)

	res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Empty(t, res.Changes)
	assert.False(t, res.TerminalConfigured)
}

func TestRefreshOnStartup_PreservesRetiredCommandWithoutSource(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	path := filepath.Join(userCommandDir(a), ".lmx-old-123.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	testutil.WriteExecutable(t, path, "previous command")
	retired := testRetiredCLIEntry(t, path)
	state := AccountState{TerminalEnabled: true, LastVersion: "older", ManagedCLIPaths: []ManagedCLIEntry{retired}}
	require.NoError(t, saveAccountState(a, state))

	require.Error(t, h.RefreshOnStartup(t.Context()))
	stored, err := readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, state.LastVersion, stored.LastVersion)
	assert.Equal(t, state.ManagedCLIPaths, stored.ManagedCLIPaths)
	assert.FileExists(t, path)
}

func TestServiceDeepReviewRegressions(t *testing.T) {
	t.Parallel()

	t.Run("REMOVALS-11 resolveNotes trims whitespace around note IDs", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)
		require.NoError(t, os.RemoveAll(filepath.Join(a.Home, ".agents", "skills", "leapmux")))

		get, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, get.Status.Agents.Notes, 1)
		noteID := get.Status.Agents.Notes[0].Id

		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{"  " + noteID + "  "}})
		require.NoError(t, err)
		assert.Empty(t, res.ApplyError)
		assert.Empty(t, res.Status.Agents.Notes)
	})

	t.Run("WRAPPERS-4 UpdateWorkerSkills and PresentCLISuggestion use Host.saveState", func(t *testing.T) {
		t.Parallel()
		h, _ := newTestHost(t)
		calls := 0
		orig := h.saveState
		h.saveState = func(a Account, st AccountState) error {
			calls++
			return orig(a, st)
		}
		claimed, err := h.PresentCLISuggestion(t.Context(), func() error { return nil })
		require.NoError(t, err)
		assert.True(t, claimed)
		assert.Equal(t, 1, calls)

		on := true
		_, err = h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{
			AutoSync:  &on,
			AddSkills: []string{"leapmux"},
			SyncNow:   true,
		}, false)
		require.NoError(t, err)
		assert.Equal(t, 2, calls)
	})
}
