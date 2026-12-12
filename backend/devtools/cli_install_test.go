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
	assert.NoFileExists(t, filepath.Join(binDir, commandFilename("leapmux")), "must skip installing leapmux when shadowed earlier on PATH")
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
		h.writeCLI = func(string, string, string, ManagedCLIEntry) (ManagedCLIEntry, *ManagedCLIEntry, error) {
			return ManagedCLIEntry{}, nil, os.ErrPermission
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
		assert.Equal(t, source, target)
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
	require.NoError(t, os.Symlink(src, discovery))
	require.NoError(t, saveAccountState(a, AccountState{TerminalEnabled: true}))
	inspect := func() *pb.SetupCapabilityStatus {
		t.Helper()
		resp, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(a.stateRoot(), "backups"), resp.Status.BackupDirectory)
		return resp.Status.Terminal
	}
	initial := inspect()
	require.Len(t, initial.CliCommands, 2)
	assert.Equal(t, cliMissing, initial.CliCommands[1].State)
	assert.Equal(t, "lmx", initial.CliCommands[1].Command)
	on, off := true, false
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	dest := filepath.Join(bin, "lmx")
	assert.FileExists(t, dest)
	assert.FileExists(t, discovery)
	for i, name := range cliSpellings {
		path := filepath.Join(bin, name)
		sibling := filepath.Join(bin, cliSpellings[1-i])
		before, err := os.Lstat(sibling)
		require.NoError(t, err)
		require.NoError(t, os.Remove(path))
		status := inspect()
		assert.Equal(t, cliMissing, status.CliCommands[i].State)
		var id string
		for _, n := range status.Notes {
			if n.Path == path && n.CanResolve {
				id = n.Id
			}
		}
		require.NotEmpty(t, id)
		fixed, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{id}})
		require.NoError(t, err)
		require.Len(t, fixed.Changes, 1)
		after, err := os.Lstat(sibling)
		require.NoError(t, err)
		assert.True(t, os.SameFile(before, after))
	}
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
	require.NoError(t, os.Symlink(src, dest))
	h.cfg.CommandSource = filepath.Join(a.Home, "updated")
	testutil.WriteExecutable(t, h.cfg.CommandSource, "v2")
	assert.Equal(t, cliOutdated, inspect().CliCommands[1].State)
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
	assert.FileExists(t, filepath.Join(bin, "leapmux"))
	assert.FileExists(t, src)
}
