package devtools

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstallAndUninstallCLI_HappyPath(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("leapmux-bin"))
	testutil.WriteExecutable(t, source, "leapmux binary")
	h.cfg.CommandSource = source

	on := true
	resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())

	binDir := userCommandDir(a)
	leapmuxPath := filepath.Join(binDir, commandFilename("leapmux"))
	lmxPath := filepath.Join(binDir, commandFilename("lmx"))
	assert.FileExists(t, leapmuxPath)
	assert.FileExists(t, lmxPath)

	st, err := readAccountState(a)
	require.NoError(t, err)
	require.Len(t, st.ManagedCLIPaths, 2)
	if runtime.GOOS == "windows" {
		assert.NotEmpty(t, st.ManagedCLIPaths[0].SHA256)
	} else {
		assert.Equal(t, source, st.ManagedCLIPaths[0].LinkTarget)
	}

	off := false
	resp, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, resp.GetStatus().GetTerminal().GetState())
	assert.NoFileExists(t, leapmuxPath)
	assert.NoFileExists(t, lmxPath)
}

func TestInstallCLI_ExternalHomebrewShadow(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("leapmux-bin"))
	testutil.WriteExecutable(t, source, "leapmux binary")
	h.cfg.CommandSource = source

	brewBin := filepath.Join(a.Home, "homebrew", "bin")
	require.NoError(t, os.MkdirAll(brewBin, 0o755))
	externalBin := filepath.Join(brewBin, commandFilename("leapmux"))
	if runtime.GOOS == "windows" {
		require.NoError(t, os.Link(source, externalBin))
	} else {
		require.NoError(t, os.Symlink(source, externalBin))
	}

	binDir := userCommandDir(a)
	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return brewBin + string(os.PathListSeparator) + binDir
		}
		return ""
	}

	on := true
	resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	if runtime.GOOS == "windows" {
		assert.NoFileExists(t, filepath.Join(binDir, "leapmux.exe"))
	} else {
		assert.FileExists(t, filepath.Join(binDir, "leapmux"))
		target, err := os.Readlink(filepath.Join(binDir, "lmx"))
		require.NoError(t, err)
		assert.Equal(t, "leapmux", target)
		assert.True(t, sameTargetFile(externalBin, source))
	}
	assert.FileExists(t, filepath.Join(binDir, commandFilename("lmx")), "lmx is not shadowed and must be installed")

	var sawExternal bool
	for _, note := range resp.GetStatus().GetTerminal().GetNotes() {
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI && note.GetPath() == externalBin {
			sawExternal = true
			assert.False(t, note.GetCanResolve())
		}
	}
	assert.True(t, sawExternal)
}

func TestInstallCLI_ForeignConflictAndResolve(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("leapmux-bin"))
	testutil.WriteExecutable(t, source, "leapmux binary")
	h.cfg.CommandSource = source

	binDir := userCommandDir(a)
	require.NoError(t, os.MkdirAll(binDir, 0o755))

	// Foreign regular file at leapmux.
	foreignRegular := filepath.Join(binDir, commandFilename("leapmux"))
	testutil.WriteExecutable(t, foreignRegular, "foreign regular tool")

	// Foreign symlink at lmx (Unix).
	foreignTarget := filepath.Join(a.Home, "foreign-target")
	testutil.WriteExecutable(t, foreignTarget, "foreign symlink target")
	lmxPath := filepath.Join(binDir, commandFilename("lmx"))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(foreignTarget, lmxPath))
	} else {
		testutil.WriteExecutable(t, lmxPath, "foreign lmx")
	}

	on := true
	resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	var conflictIDs []string
	for _, note := range resp.GetStatus().GetTerminal().GetNotes() {
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI {
			assert.True(t, note.GetCanResolve())
			conflictIDs = append(conflictIDs, note.GetId())
		}
	}
	require.Len(t, conflictIDs, 2)

	// Default Set left both foreign entries untouched.
	gotRegular, err := os.ReadFile(foreignRegular)
	require.NoError(t, err)
	assert.Equal(t, "foreign regular tool", string(gotRegular))

	if runtime.GOOS != "windows" {
		h.writeCLI = func(string, string, string, ManagedCLIEntry, bool) (cliWriteResult, error) {
			return cliWriteResult{}, os.ErrPermission
		}
		failed, writeErr := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: conflictIDs[:1]})
		assert.True(t, writeErr != nil || failed.GetApplyError() != "")
		h.writeCLI = installCLIBinary
		matches, err := filepath.Glob(filepath.Join(a.stateRoot(), "backups", "*", ".local", "bin", "leapmux"))
		require.NoError(t, err)
		require.Len(t, matches, 1)
		for _, path := range []string{matches[0], foreignRegular} {
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "foreign regular tool", string(raw))
		}
		saved, err := readAccountState(a)
		require.NoError(t, err)
		assert.Empty(t, saved.ManagedCLIPaths)
	}
	// Resolve both conflicts via resolve_note_ids.
	resp, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: conflictIDs})
	require.NoError(t, err)
	require.Len(t, resp.GetChanges(), 2)
	for _, ch := range resp.GetChanges() {
		assert.NotEmpty(t, ch.GetBackupPath())
		assert.FileExists(t, ch.GetBackupPath())
	}

	// Foreign symlink target itself must remain completely untouched.
	gotTarget, err := os.ReadFile(foreignTarget)
	require.NoError(t, err)
	assert.Equal(t, "foreign symlink target", string(gotTarget))

	if runtime.GOOS != "windows" {
		target, err := os.Readlink(foreignRegular)
		require.NoError(t, err)
		assert.Equal(t, source, target)
		target, err = os.Readlink(lmxPath)
		require.NoError(t, err)
		assert.Equal(t, "leapmux", target)
	}
}

func TestUninstallCLI_PreservesForeignReplacement(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("leapmux-bin"))
	testutil.WriteExecutable(t, source, "leapmux binary")
	h.cfg.CommandSource = source

	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	binDir := userCommandDir(a)
	leapmuxPath := filepath.Join(binDir, commandFilename("leapmux"))
	lmxPath := filepath.Join(binDir, commandFilename("lmx"))

	// Replace lmx with a foreign regular file.
	require.NoError(t, os.Remove(lmxPath))
	testutil.WriteExecutable(t, lmxPath, "user custom lmx")

	// On Unix, make leapmux a dangling symlink whose recorded link_target still matches.
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Remove(source))
	}

	off := false
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)

	// Untouched/dangling managed leapmux must be removed; foreign lmx must survive.
	_, lErr := os.Lstat(leapmuxPath)
	assert.True(t, os.IsNotExist(lErr))
	gotLmx, err := os.ReadFile(lmxPath)
	require.NoError(t, err)
	assert.Equal(t, "user custom lmx", string(gotLmx))
}

func TestCachedSSHWorkerTerminal(t *testing.T) {
	t.Parallel()
	h, a := setupShellTestHost(t, []string{"zsh"})
	h.cfg.SSHManaged = true
	h.cfg.CommandSource = ""

	on := true
	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, result.ApplyError)
	assert.Empty(t, result.Warnings)
	assert.False(t, result.TerminalConfigured, "shell setup alone does not make lmx available")
	terminal := result.Status.Terminal
	require.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, terminal.State)
	assert.Empty(t, terminal.UnavailableReason)
	assert.Empty(t, terminal.Notes)
	require.Len(t, terminal.CliCommands, 2)
	for _, cmd := range terminal.CliCommands {
		assert.Equal(t, cliMissing, cmd.State)
		assert.NoFileExists(t, cmd.Path)
	}

	// A second program using the command path is still a real conflict.
	bin := userCommandDir(a)
	require.NoError(t, os.MkdirAll(bin, 0o700))
	testutil.WriteExecutable(t, filepath.Join(bin, commandFilename("lmx")), "foreign program")
	status, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	notes := status.Status.Terminal.Notes
	require.Len(t, notes, 1)
	assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI, notes[0].Kind)
	assert.Equal(t, warningNote, notes[0].Severity)
	assert.False(t, notes[0].CanResolve)
}

func TestCachedSSHWorkerWithoutShells(t *testing.T) {
	t.Parallel()
	h, _ := setupShellTestHost(t, nil)
	h.cfg.SSHManaged = true
	h.cfg.CommandSource = ""
	on := true
	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	terminal := result.Status.Terminal
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, terminal.State)
	assert.NotEmpty(t, terminal.UnavailableReason)
	assert.Contains(t, result.Warnings, terminal.UnavailableReason)
	assert.Empty(t, result.Changes)
}

func TestTerminalWarningsWithMissingCommands(t *testing.T) {
	t.Parallel()
	h, _ := setupShellTestHost(t, []string{"zsh"})
	source := h.cfg.CommandSource
	h.cfg.CommandSource = ""
	on := true
	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, result.ApplyError)
	assert.Contains(t, result.Warnings, temporaryCLILocationReason)
	require.Len(t, result.Status.Terminal.Notes, 2)
	for _, note := range result.Status.Terminal.Notes {
		assert.Equal(t, warningNote, note.Severity)
		assert.False(t, note.CanResolve)
	}

	// The bridge can also launch an installed executable.
	h.cfg.SSHManaged = true
	h.cfg.CommandSource = source
	status, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, status.Status.Terminal.Notes, 2)
	for _, note := range status.Status.Terminal.Notes {
		assert.Equal(t, warningNote, note.Severity)
		assert.True(t, note.CanResolve)
	}
}

func TestCLI_UnavailableCommandSource(t *testing.T) {
	t.Run("soft-degrades without flipping TerminalEnabled or touching dotfiles", func(t *testing.T) {
		h, a := newTestHost(t)
		h.cfg.CommandSource = ""
		h.cfg.Generator = ""
		h.cfg.Shells = func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{"/bin/zsh"}}
		}
		zshrc := filepath.Join(a.Home, ".zshrc")
		require.NoError(t, os.WriteFile(zshrc, []byte("# existing zshrc\n"), 0o644))

		resp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, resp.GetStatus().GetTerminal().GetState())
		assert.NotEmpty(t, resp.GetStatus().GetTerminal().GetUnavailableReason())

		on := true
		setResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.NotEmpty(t, setResp.GetWarnings())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, setResp.GetStatus().GetTerminal().GetState())
		assert.NoFileExists(t, filepath.Join(userCommandDir(a), commandFilename("leapmux")))

		st, err := readAccountState(a)
		require.NoError(t, err)
		assert.False(t, st.TerminalEnabled, "unavailable Terminal must not flip TerminalEnabled to true")

		gotRC, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, "# existing zshrc\n", string(gotRC), "unavailable Terminal must not modify shell dotfiles")
	})
}

func TestCLIStatusAndRepairWithLaterForeignWinner(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	h.cfg.CommandSource = filepath.Join(a.Home, commandFilename("source"))
	testutil.WriteExecutable(t, h.cfg.CommandSource, "bundled")
	bin := userCommandDir(a)
	later := filepath.Join(a.Home, "later")
	require.NoError(t, os.Mkdir(later, 0o700))
	foreign := filepath.Join(later, commandFilename("lmx"))
	testutil.WriteExecutable(t, foreign, "other program")
	path := bin + string(os.PathListSeparator) + later
	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return path
		}
		return ""
	}
	require.NoError(t, os.MkdirAll(bin, 0o700))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(h.cfg.CommandSource, filepath.Join(bin, "leapmux")))
	}
	require.NoError(t, saveAccountState(a, AccountState{TerminalEnabled: true}))
	dest := filepath.Join(bin, commandFilename("lmx"))
	get, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	terminal := get.Status.Terminal
	require.Len(t, terminal.CliCommands, 2)
	assert.Equal(t, cliMissing, terminal.CliCommands[1].State)
	assert.Equal(t, dest, terminal.CliCommands[1].Path)
	var note *pb.SetupNote
	for _, candidate := range terminal.Notes {
		if candidate.Path == dest {
			note = candidate
			break
		}
	}
	require.NotNil(t, note)
	require.True(t, note.CanResolve)

	// A different observed winner does not invalidate a choice for this slot.
	path = bin
	fixed, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}})
	require.NoError(t, err)
	require.Empty(t, fixed.ApplyError)
	require.Len(t, fixed.Changes, 1)
	assert.Equal(t, []string{dest}, fixed.Changes[0].Paths)
	assert.Equal(t, cliCurrent, fixed.Status.Terminal.CliCommands[1].State)
	assert.Equal(t, dest, fixed.Status.Terminal.CliCommands[1].Path)
	raw, err := os.ReadFile(foreign)
	require.NoError(t, err)
	assert.Equal(t, "other program", string(raw))
}

func TestCLIRequiresExecutableSourceLinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX execute permissions")
	}
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, source, "bundled")
	h.cfg.CommandSource = source
	bin := userCommandDir(a)
	on, off := true, false
	setup, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, setup.ApplyError)
	st, err := readAccountState(a)
	require.NoError(t, err)
	require.Len(t, st.ManagedCLIPaths, 2)
	st.ManagedCLIPaths = st.ManagedCLIPaths[:1]
	require.NoError(t, saveAccountState(a, st))

	before, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, before.Status.Terminal.CliCommands, 2)
	assert.Equal(t, cliCurrent, before.Status.Terminal.CliCommands[0].State)
	assert.Equal(t, cliExternal, before.Status.Terminal.CliCommands[1].State)

	require.NoError(t, os.Chmod(source, 0o600))
	after, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, after.Status.Terminal.CliCommands, 2)
	assert.Equal(t, cliOutdated, after.Status.Terminal.CliCommands[0].State)
	assert.Equal(t, cliConflict, after.Status.Terminal.CliCommands[1].State)
	for _, note := range after.Status.Terminal.Notes {
		assert.Equal(t, warningNote, note.Severity)
		assert.Contains(t, note.Message, "execute permission")
		assert.False(t, note.CanResolve)
	}
	require.Len(t, after.Status.Terminal.Notes, 2)

	turnedOff, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	require.Empty(t, turnedOff.ApplyError)
	_, err = os.Lstat(filepath.Join(bin, "leapmux"))
	require.ErrorIs(t, err, os.ErrNotExist)
	target, err := os.Readlink(filepath.Join(bin, "lmx"))
	require.NoError(t, err)
	assert.Equal(t, "leapmux", target)
	assert.FileExists(t, source)
}

func TestCLIHealth(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher PATH and symlinks")
	}
	fixture, a := newTestHost(t)
	bin := userCommandDir(a)
	t.Setenv("PATH", bin)
	src := filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, src, "bundled")
	h := New(Config{Account: fixture.cfg.Account, Shells: fixture.cfg.Shells, CommandSource: src})
	other := filepath.Join(a.Home, "bin")
	require.NoError(t, os.Mkdir(other, 0o755))
	discovery := filepath.Join(other, "lmx")
	on, off := true, false
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	require.NoError(t, os.Symlink(src, discovery))
	discoveredLink, err := os.Lstat(discovery)
	require.NoError(t, err)
	inspect := func() *pb.SetupCapabilityStatus {
		t.Helper()
		resp, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(a.stateRoot(), "backups"), resp.Status.BackupDirectory)
		return resp.Status.Terminal
	}
	dest := filepath.Join(bin, "lmx")
	for _, i := range []int{1, 0} {
		name := cliSpellings[i]
		path := filepath.Join(bin, name)
		sibling := filepath.Join(bin, cliSpellings[1-i])
		before, err := os.Lstat(sibling)
		require.NoError(t, err)
		require.NoError(t, os.Remove(path))
		status := inspect()
		require.Len(t, status.CliCommands, 2)
		assert.Equal(t, name, status.CliCommands[i].Command)
		assert.Equal(t, cliMissing, status.CliCommands[i].State)
		if name == "lmx" {
			assert.Contains(t, status.Notes, &pb.SetupNote{
				Id:         cliNoteID(a, pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI, name, discovery),
				Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI,
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Severity:   infoNote,
				Title:      "lmx is outside PATH",
				Path:       discovery,
			})
		}
		var id string
		for _, n := range status.Notes {
			if n.Path == path && n.CanResolve {
				id = n.Id
			}
		}
		require.NotEmpty(t, id)
		fixed, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{id}})
		require.NoError(t, err)
		require.Empty(t, fixed.ApplyError)
		require.Len(t, fixed.Changes, 1)
		assert.Equal(t, []string{path}, fixed.Changes[0].Paths)
		target, err := os.Readlink(path)
		require.NoError(t, err)
		if name == "lmx" {
			assert.Equal(t, "leapmux", target)
		} else {
			assert.Equal(t, src, target)
		}
		after, err := os.Lstat(sibling)
		require.NoError(t, err)
		assert.True(t, os.SameFile(before, after))
	}
	unchangedDiscovery, err := os.Lstat(discovery)
	require.NoError(t, err)
	assert.True(t, os.SameFile(discoveredLink, unchangedDiscovery))
	target, err := os.Readlink(discovery)
	require.NoError(t, err)
	assert.Equal(t, src, target)
	require.NoError(t, os.Remove(discovery))
	testutil.WriteExecutable(t, discovery, "other command")
	t.Setenv("PATH", other+":"+bin)
	assert.Equal(t, cliConflict, inspect().CliCommands[1].State)
	t.Setenv("PATH", bin+":"+other)
	assert.Equal(t, cliCurrent, inspect().CliCommands[1].State)
	h.cfg.CommandSource = ""
	require.NoError(t, os.Remove(dest))
	assert.False(t, inspect().Notes[0].CanResolve)
	require.NoError(t, os.Mkdir(dest, 0o700))
	assert.Equal(t, errorNote, inspect().Notes[0].Severity)
	require.NoError(t, os.Remove(dest))
	require.NoError(t, os.Symlink("leapmux", dest))
	h.cfg.CommandSource = filepath.Join(a.Home, "updated")
	testutil.WriteExecutable(t, h.cfg.CommandSource, "v2")
	assert.Equal(t, cliOutdated, inspect().CliCommands[0].State)
	h.cfg.CommandSource = src
	require.NoError(t, os.Remove(stateFilePath(a)))
	assert.Equal(t, cliExternal, inspect().CliCommands[1].State)
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	st, err := readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, st.ManagedCLIPaths)
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	target, err = os.Readlink(dest)
	require.NoError(t, err)
	assert.Equal(t, "leapmux", target)
	assert.FileExists(t, src)
}

func TestCLIProfileRepairWithNonExecutableManagedCommand(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX execute permissions")
	}
	h, a := setupShellTestHost(t, []string{"/bin/zsh"})
	h.cfg.Generator = ""
	on := true
	initial, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.True(t, initial.TerminalConfigured)
	profile := filepath.Join(a.Home, ".zshrc")
	require.NoError(t, os.Remove(profile))
	require.NoError(t, os.Chmod(h.cfg.CommandSource, 0o600))

	get, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	var profileNote *pb.SetupNote
	for _, note := range get.Status.Terminal.Notes {
		if note.Path == profile {
			profileNote = note
			break
		}
	}
	require.NotNil(t, profileNote)
	require.True(t, profileNote.CanResolve)
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{profileNote.Id}})
	require.NoError(t, err)
	require.Empty(t, res.ApplyError)
	require.Len(t, res.Changes, 1)
	assert.Equal(t, []string{profile}, res.Changes[0].Paths)
	require.Len(t, res.Status.Terminal.Shells, 1)
	assert.True(t, res.Status.Terminal.Shells[0].Configured)
	assert.False(t, res.TerminalConfigured)
}

func TestCLIProfileRepairWithForeignWinnerAndUsableManagedCommand(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell profile")
	}
	h, a := newTestHost(t)
	h.cfg.CommandSource = filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, h.cfg.CommandSource, "bundled")
	other := filepath.Join(a.Home, "other")
	require.NoError(t, os.Mkdir(other, 0o700))
	winner := filepath.Join(other, "lmx")
	testutil.WriteExecutable(t, winner, "other program")
	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return other
		}
		return ""
	}
	on := true
	initial, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, initial.ApplyError)
	assert.Equal(t, cliCurrent, initial.Status.Terminal.CliCommands[1].State)
	assert.Equal(t, filepath.Join(userCommandDir(a), "lmx"), initial.Status.Terminal.CliCommands[1].Path)
	assert.False(t, initial.TerminalConfigured)

	h.cfg.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/zsh"}}
	}
	get, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, get.Status.Terminal.Notes, 1)
	profile := get.Status.Terminal.Notes[0]
	require.Equal(t, filepath.Join(a.Home, ".zshrc"), profile.Path)
	require.True(t, profile.CanResolve)
	repaired, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{profile.Id}})
	require.NoError(t, err)
	require.Empty(t, repaired.ApplyError)
	require.Len(t, repaired.Status.Terminal.Shells, 1)
	assert.True(t, repaired.Status.Terminal.Shells[0].Configured)
	assert.True(t, repaired.TerminalConfigured)
}

func TestInstallCLIBinary_RequireVacantUnix(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink vacancy check")
	}
	_, a := newTestHost(t)
	source := filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, source, "bundled")
	binDir := userCommandDir(a)
	require.NoError(t, os.MkdirAll(binDir, 0o700))
	dest := filepath.Join(binDir, commandFilename("lmx"))
	testutil.WriteExecutable(t, dest, "concurrent foreign binary")

	_, err := installCLIBinary(binDir, "lmx", source, ManagedCLIEntry{}, true)
	require.ErrorIs(t, err, os.ErrExist)
	raw, readErr := os.ReadFile(dest)
	require.NoError(t, readErr)
	assert.Equal(t, "concurrent foreign binary", string(raw))
}

func TestInstallCLI_ForceDoesNotSilentlySkipBlockedConflict(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, source, "bundled")
	h.cfg.CommandSource = source
	binDir := userCommandDir(a)
	// A directory occupying the destination produces an errorNote cliConflict.
	require.NoError(t, os.MkdirAll(filepath.Join(binDir, commandFilename("lmx")), 0o700))

	on := true
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Force: true})
	require.NoError(t, err)
	assert.NotEmpty(t, res.ApplyError)
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.False(t, state.TerminalEnabled)
}
