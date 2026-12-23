package devtools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackupFile_SymlinkCollision(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink backup test")
	}
	_, a := newTestHost(t)
	link := filepath.Join(a.Home, "my-link")
	require.NoError(t, os.Symlink("/target/one", link))

	fixed := time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC)
	first, err := backupFile(a, fixed, link)
	require.NoError(t, err)
	require.FileExists(t, first)

	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("/target/two", link))

	second, err := backupFile(a, fixed, link)
	require.NoError(t, err)
	require.FileExists(t, second)
	assert.NotEqual(t, first, second, "second symlink backup in same second must not overwrite first")

	rawFirst, err := os.ReadFile(first)
	require.NoError(t, err)
	assert.Equal(t, "/target/one\n", string(rawFirst))
	rawSecond, err := os.ReadFile(second)
	require.NoError(t, err)
	assert.Equal(t, "/target/two\n", string(rawSecond))
}

func TestSet_FailureDoesNotPersistCapabilityOrSuggestionClaimed(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("non-root Unix permission failure test")
	}
	h, a := newTestHost(t)
	src := filepath.Join(a.Home, commandFilename("leapmux-src"))
	testutil.WriteExecutable(t, src, "cli")
	h.cfg.CommandSource = src

	// Make userCommandDir read-only so installCLIBinary fails on the first step.
	binDir := userCommandDir(a)
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Chmod(binDir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(binDir, 0o755) })

	on := true
	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.NotEmpty(t, result.ApplyError)

	st, rErr := readAccountState(a)
	require.NoError(t, rErr)
	assert.False(t, st.TerminalEnabled, "failed installCLI must not persist TerminalEnabled=true")
	assert.False(t, st.SuggestionClaimed, "failed Set must not persist SuggestionClaimed=true")
}

func TestSet_GeneratorOnlyWorkerAllowsTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("zsh fixture test")
	}
	h, a := setupShellTestHost(t, []string{"/bin/zsh"})
	h.cfg.CommandSource = ""

	getResp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, getResp.GetStatus().GetTerminal().GetState(),
		"generator-only Worker with detected shell must allow turning Terminal on")

	on := true
	setResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, setResp.GetStatus().GetTerminal().GetState())
	assert.FileExists(t, initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH))
}

func TestDiffSkills_ReviewPreviewTruncatesLargeDiff(t *testing.T) {
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	skillFile := filepath.Join(a.Home, ".agents", "skills", "leapmux", "SKILL.md")
	huge := strings.Repeat("extra user line for review preview truncation test\n", 3000)
	require.NoError(t, os.WriteFile(skillFile, []byte(huge), 0o644))

	diffResp, err := h.DiffSkills(t.Context(), &pb.DiffWorkerSkillsRequest{
		SkillNames: []string{"leapmux"},
		Targets:    []string{"agents"},
	})
	require.NoError(t, err)
	require.Len(t, diffResp.GetResults(), 1)
	require.NotEmpty(t, diffResp.GetResults()[0].GetFiles())
	assert.True(t, diffResp.GetResults()[0].GetFiles()[0].GetTruncated(), "ReviewPreview must truncate oversized diffs")
	assert.LessOrEqual(t, len(diffResp.GetResults()[0].GetFiles()[0].GetUnifiedDiff()), 64*1024+512)
}

func TestUpdateWorkerSkills_EphemeralAutoTargetAndEmptyAutoSync(t *testing.T) {
	t.Run("ephemeral rejects UpdateWorkerSkills", func(t *testing.T) {
		h, _ := newTestHost(t)
		h.cfg.Ephemeral = true
		_, err := h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{
			AddSkills: []string{"leapmux"},
		}, false)
		require.ErrorIs(t, err, ErrEphemeral)
	})

	t.Run("auto target expands inside Host and AutoSync true survives empty Enabled", func(t *testing.T) {
		h, a := newTestHost(t)
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o755))

		getResp, err := h.GetWorkerSkills(t.Context(), []string{"auto"})
		require.NoError(t, err)
		assert.Contains(t, getResp.GetTargets(), "agents")
		assert.Contains(t, getResp.GetTargets(), "claude")

		autoOn := true
		_, err = h.UpdateWorkerSkills(t.Context(), skills.WorkerStateUpdate{
			AutoSync: &autoOn,
		}, false)
		require.NoError(t, err)

		st, err := readAccountState(a)
		require.NoError(t, err)
		assert.True(t, st.AgentsEnabled, "AutoSync=true must persist even when Enabled is empty")
	})
}

func TestShellInit_QuotingDryRunForceAndMultiReferenceStub(t *testing.T) {
	t.Run("include lines and fish/powershell quoting", func(t *testing.T) {
		posixLine := includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, "/home/dev", "/tmp/init.zsh")
		assert.Equal(t, "if [ -f '/tmp/init.zsh' ]; then . '/tmp/init.zsh'; fi", posixLine)

		psLine := includeLineFor(pb.SetupShell_SETUP_SHELL_POWERSHELL, "", `C:\Users\O’Brien[1]\init.ps1`)
		assert.Contains(t, psLine, "Test-Path -LiteralPath")
		assert.Contains(t, psLine, "O’’Brien[1]")

		fishConf := string(renderFishConfD(`/tmp/a\b'c`))
		assert.Contains(t, fishConf, `'/tmp/a\\b\'c'`, "fish quoting must escape backslash and single quote with backslashes")
	})

	t.Run("elvish init succeeds in non-interactive elvish -c", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix elvish test")
		}
		elvishBin, err := exec.LookPath("elvish")
		if err != nil {
			t.Skip("elvish not installed")
		}
		home := t.TempDir()
		libDir := filepath.Join(home, "elvish", "lib")
		require.NoError(t, os.MkdirAll(libDir, 0o755))
		script := []byte("set edit:completion:arg-completer[leapmux] = {|@a| }\n")
		initBytes := renderShellInit(pb.SetupShell_SETUP_SHELL_ELVISH, filepath.Join(home, "bin"), "", script)
		path := filepath.Join(home, "init.elv")
		require.NoError(t, os.WriteFile(path, initBytes, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(libDir, "leapmux.elv"), shellLoader(pb.SetupShell_SETUP_SHELL_ELVISH, path), 0o644))

		cmd := exec.CommandContext(testutil.WallClockContext(t), elvishBin, "-c", "use leapmux; echo $paths[0]")
		cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+home)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "non-interactive elvish -c must load lib/leapmux.elv cleanly: %s", string(out))
		assert.Contains(t, string(out), filepath.Join(home, "bin"))
	})

	t.Run("fish conf.d works without generator and is idempotent", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix fish test")
		}
		h, a := setupShellTestHost(t, []string{"/opt/homebrew/bin/fish"})
		h.cfg.Generator = ""

		on := true
		first, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(a.Home, ".config", "fish", "conf.d", "leapmux.fish"))
		assert.NotEmpty(t, first.GetChanges())

		second, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Empty(t, second.GetChanges(), "second fish run must be idempotent")
	})

	t.Run("bash/zsh completion file diff shown in dry-run and turn-off dry-run reports init scripts", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix zsh test")
		}
		h, _ := setupShellTestHost(t, []string{"/bin/zsh"})
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		// Change the completion generator output without changing init.zsh.
		testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.CurrentIdentity(), "# updated zsh completion v2\n")
		dryUpd, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, DryRun: true})
		require.NoError(t, err)
		assert.NotEmpty(t, dryUpd.GetChanges(), "dry-run must report updated _leapmux completion file")

		off := false
		dryOff, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off, DryRun: true})
		require.NoError(t, err)
		var sawInit bool
		for _, ch := range dryOff.GetChanges() {
			for _, p := range ch.GetPaths() {
				if strings.HasSuffix(p, "init.zsh") {
					sawInit = true
				}
			}
		}
		assert.True(t, sawInit, "turn-off dry-run must report removal of managed init.zsh")
	})

	t.Run("force re-adds removed shell line", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix zsh test")
		}
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		// User removes the line.
		require.NoError(t, os.WriteFile(zshrc, []byte("export A=1\n"), 0o644))

		// Set with Force: true must re-add it without resolve_note_ids.
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Force: true})
		require.NoError(t, err)
		got, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Contains(t, string(got), "init.zsh")
	})

	t.Run("nushell keeps empty stub when profile has both exact and edited reference", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/opt/homebrew/bin/nu"})
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		nuInit := initScriptPath(a, pb.SetupShell_SETUP_SHELL_NUSHELL)
		nuConfig := resolveStaticShellProfile(a, h.cfg.Getenv, "/opt/homebrew/bin/nu", runtime.GOOS)[0].profilePath
		inc := includeLineFor(pb.SetupShell_SETUP_SHELL_NUSHELL, a.Home, nuInit)
		both := inc + "\n" + inc + " # extra custom copy\n"
		require.NoError(t, os.WriteFile(nuConfig, []byte(both), 0o644))

		off := false
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)

		stub, err := os.ReadFile(nuInit)
		require.NoError(t, err)
		assert.Empty(t, stub, "init.nu must remain as empty stub when second reference survives removal")
	})
}

func TestProfileEdit_PreservesMixedLineEndings(t *testing.T) {
	line := includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, "/home/dev", "/tmp/init.zsh")
	mixed := []byte("export A=1\nexport B=2\r\nexport C=3\n")

	updated, changed, err := syncProfileInclude(mixed, pb.SetupShell_SETUP_SHELL_ZSH, line, "/home/dev", `/tmp/init.zsh`)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, strings.HasPrefix(string(updated), "export A=1\nexport B=2\r\nexport C=3\n"),
		"existing mixed LF/CRLF lines must stay byte-identical")

	removed, changed, err := removeProfileInclude(updated, pb.SetupShell_SETUP_SHELL_ZSH, line, "/home/dev", `/tmp/init.zsh`, false)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, string(mixed), string(removed))
}

func TestShellProfiles_LinuxBashLoginGuardedBashrcAndWindowsConfigDirs(t *testing.T) {
	home := t.TempDir()
	a := Account{
		ID:             "u1",
		Name:           "alice",
		Home:           home,
		InstallationID: "inst",
		LocalData:      filepath.Join(home, "Local"),
		RoamingData:    filepath.Join(home, "Roaming"),
		Documents:      filepath.Join(home, "Documents"),
	}
	emptyEnv := func(string) string { return "" }

	// Guarded .bashrc source prevents adding a duplicate bash (login) target.
	require.NoError(t, os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("[ -f ~/.bashrc ] && . ~/.bashrc\n"), 0o644))
	targets := resolveDetectedShellTargetsForOS(a, emptyEnv, shelldiscovery.Inventory{Paths: []string{"/bin/bash"}}, "linux")
	require.Len(t, targets, 1, "guarded [ -f ~/.bashrc ] && . ~/.bashrc must satisfy bash login check")
	assert.Equal(t, "bash", targets[0].label)

	// Without sourcing .bashrc, Linux bash also gets a login target.
	require.NoError(t, os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("export FOO=1\n"), 0o644))
	targets = resolveDetectedShellTargetsForOS(a, emptyEnv, shelldiscovery.Inventory{Paths: []string{"/bin/bash"}}, "linux")
	require.Len(t, targets, 2, "Linux bash login profile not sourcing .bashrc must be targeted")
	assert.Equal(t, "bash (login)", targets[1].label)

	// Windows goos uses RoamingData for fish/nushell/elvish config paths even when run on macOS/Linux.
	nuTargets := resolveDetectedShellTargetsForOS(a, emptyEnv, shelldiscovery.Inventory{Paths: []string{`C:\nu\nu.exe`}}, "windows")
	require.Len(t, nuTargets, 1)
	assert.Equal(t, filepath.Join(a.RoamingData, "nushell", "config.nu"), nuTargets[0].profilePath)
}

func TestCLI_UnrelatedShadowIsConflictNotExternal(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("leapmux-bin"))
	testutil.WriteExecutable(t, source, "leapmux binary")
	h.cfg.CommandSource = source

	otherBin := filepath.Join(a.Home, "other", "bin")
	require.NoError(t, os.MkdirAll(otherBin, 0o755))
	unrelated := filepath.Join(otherBin, commandFilename("lmx"))
	testutil.WriteExecutable(t, unrelated, "#!/bin/sh\necho unrelated tool\n")

	binDir := userCommandDir(a)
	h.cfg.Getenv = func(k string) string {
		if k == "PATH" {
			return otherBin + string(os.PathListSeparator) + binDir
		}
		return ""
	}

	resp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	var sawConflict, sawExternal bool
	for _, note := range resp.GetStatus().GetTerminal().GetNotes() {
		if note.GetPath() == unrelated {
			if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI {
				sawConflict = true
				assert.False(t, note.GetCanResolve())
			}
			if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI {
				sawExternal = true
			}
		}
	}
	assert.True(t, sawConflict, "unrelated shadowing binary must emit CONFLICT_CLI")
	assert.False(t, sawExternal, "unrelated shadowing binary must not emit EXTERNAL_CLI")
}

func TestRefreshOnStartup_OffDoesNotCreateLockFile(t *testing.T) {
	h, a := newTestHost(t)
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.NoFileExists(t, filepath.Join(a.stateRoot(), "account.lock"))
}

func TestRemoveAgents_ForceBacksUpEditedSkill(t *testing.T) {
	h, a := newTestHost(t)
	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
	require.NoError(t, err)

	editedPath := filepath.Join(a.Home, ".agents", "skills", "leapmux", "SKILL.md")
	require.NoError(t, os.WriteFile(editedPath, []byte("# user custom skill\n"), 0o644))

	extras := []string{filepath.Join(filepath.Dir(editedPath), "extra"), filepath.Join(a.Home, ".agents", "skills", "leapmux-review", "extra")}
	for _, path := range extras {
		require.NoError(t, os.WriteFile(path, []byte("extra"), 0o600))
		if runtime.GOOS != "windows" {
			require.NoError(t, os.Symlink("extra", path+".link"))
		}
	}
	off := false
	resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &off, Force: true})
	require.NoError(t, err)
	assert.NoFileExists(t, editedPath)
	for _, path := range extras {
		assert.FileExists(t, path)
		if runtime.GOOS != "windows" {
			assert.FileExists(t, path+".link")
		}
	}
	var backupDir string
	for _, ch := range resp.Changes {
		if len(ch.Paths) > 0 && ch.Paths[0] == editedPath {
			backupDir = ch.BackupPath
		}
	}
	require.NotEmpty(t, backupDir, "forced removal of edited skill must record backup_path")
	rawBackup, err := os.ReadFile(filepath.Join(backupDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, "# user custom skill\n", string(rawBackup))
}

func TestProfileWritable_ReadOnlyParentDirUnix(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("non-root Unix directory permission test")
	}
	dir := filepath.Join(t.TempDir(), "rodir")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	rc := filepath.Join(dir, ".zshrc")
	require.NoError(t, os.WriteFile(rc, []byte("# writable file\n"), 0o644))
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	_, writable, err := checkProfileWritable(rc)
	require.NoError(t, err)
	assert.False(t, writable, "atomic rename requires parent dir write permission")
}

func TestBackupFile_ReturnsErrorInsteadOfLoopingOnNonExistError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix non-dir path error test")
	}
	_, a := newTestHost(t)
	src := filepath.Join(a.Home, "sub", "file.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(src), 0o755))
	require.NoError(t, os.WriteFile(src, []byte("hello"), 0o644))

	fixed := time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC)
	// Put a regular file at backups/<stamp>/sub so Lstat(backups/<stamp>/sub/file.txt) returns ENOTDIR.
	blockerDir := filepath.Join(a.stateRoot(), "backups", fixed.UTC().Format("20060102-150405"))
	require.NoError(t, os.MkdirAll(blockerDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(blockerDir, "sub"), []byte("not a dir"), 0o600))

	_, err := backupFile(a, fixed, src)
	require.Error(t, err)
	assert.False(t, errors.Is(err, os.ErrNotExist))
}

func TestWithAdmission_BlocksMutationUnderLockAndRead(t *testing.T) {
	h, a := newTestHost(t)
	src := filepath.Join(a.Home, commandFilename("leapmux-src"))
	testutil.WriteExecutable(t, src, "cli")
	h.cfg.CommandSource = src

	denied := errors.New("session changed")
	ctx := WithAdmission(t.Context(), func() error { return denied })

	on := true
	_, err := h.Set(ctx, &pb.SetDevtoolsRequest{Terminal: &on})
	require.ErrorIs(t, err, denied)
	assert.NoFileExists(t, filepath.Join(userCommandDir(a), commandFilename("leapmux")))

	_, err = h.Get(ctx, &pb.GetDevtoolsRequest{})
	require.ErrorIs(t, err, denied)
}

func TestCLI_UninstallDoesNotDeleteRegularReplacementOfManagedSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink replacement test")
	}
	h, a := newTestHost(t)
	src := filepath.Join(a.Home, commandFilename("leapmux-src"))
	testutil.WriteExecutable(t, src, "cli")
	h.cfg.CommandSource = src

	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	leapmuxPath := filepath.Join(userCommandDir(a), commandFilename("leapmux"))
	require.NoError(t, os.Remove(leapmuxPath))
	testutil.WriteExecutable(t, leapmuxPath, "standalone user binary")

	off := false
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	raw, err := os.ReadFile(leapmuxPath)
	require.NoError(t, err)
	assert.Equal(t, "standalone user binary", string(raw))
}
