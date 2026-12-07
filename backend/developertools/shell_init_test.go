package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupShellTestHost(t *testing.T, shellPaths []string) (*Host, Account) {
	t.Helper()
	h, a := newTestHost(t)
	cli := filepath.Join(a.Home, commandFilename("leapmux-gen"))
	testutil.WriteCompletionGenerator(t, cli, version.Format(), "# generated completion\n")
	h.cfg.CommandSource = cli
	h.cfg.Generator = cli
	h.cfg.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: shellPaths}
	}
	return h, a
}

func TestZshInit_FreshAndOhMyZsh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("zsh test runs on Unix")
	}
	for _, tc := range []struct {
		name    string
		initial string
	}{
		{name: "fresh empty zshrc", initial: ""},
		{name: "oh-my-zsh zshrc", initial: "eval \"$(brew shellenv)\"\nsetopt auto_cd\nsource $ZSH/oh-my-zsh.sh\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := setupShellTestHost(t, []string{"/bin/zsh"})
			zshrc := filepath.Join(a.Home, ".zshrc")
			if tc.initial != "" {
				require.NoError(t, os.WriteFile(zshrc, []byte(tc.initial), 0o644))
			}

			on := true
			resp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
			require.NoError(t, err)
			require.Len(t, resp.GetStatus().GetTerminal().GetShells(), 1)
			sh := resp.GetStatus().GetTerminal().GetShells()[0]
			assert.True(t, sh.GetConfigured())
			assert.True(t, sh.GetLineManaged())

			rcBytes, err := os.ReadFile(zshrc)
			require.NoError(t, err)
			assert.Contains(t, string(rcBytes), managedLineComment)
			assert.Contains(t, string(rcBytes), sh.GetIncludeLine())
			if tc.initial != "" {
				assert.True(t, len(rcBytes) > len(tc.initial))
			}

			initBytes, err := os.ReadFile(initScriptPath(a, h.cfg.Getenv, pb.SetupShell_SETUP_SHELL_ZSH))
			require.NoError(t, err)
			assert.Contains(t, string(initBytes), "(( $+functions[compdef] ))")
			assert.Contains(t, string(initBytes), "autoload -Uz compinit && compinit")
		})
	}
}

func TestBashInit_MacOSLoginLookupOrder(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS login profile lookup order")
	}
	t.Run("creates .bash_profile when none exist", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(a.Home, ".bashrc"))
		assert.FileExists(t, filepath.Join(a.Home, ".bash_profile"))

		initBytes, err := os.ReadFile(initScriptPath(a, h.cfg.Getenv, pb.SetupShell_SETUP_SHELL_BASH))
		require.NoError(t, err)
		assert.Contains(t, string(initBytes), `[ -n "${BASH_VERSION-}" ]`)
	})

	t.Run("edits existing .profile without creating .bash_profile", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".profile"), []byte("export A=1\n"), 0o644))
		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.NoFileExists(t, filepath.Join(a.Home, ".bash_profile"))
		prof, err := os.ReadFile(filepath.Join(a.Home, ".profile"))
		require.NoError(t, err)
		assert.Contains(t, string(prof), "init.bash")
	})

	t.Run("edits existing .bash_login", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".bash_login"), []byte("export B=1\n"), 0o644))
		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.NoFileExists(t, filepath.Join(a.Home, ".bash_profile"))
		prof, err := os.ReadFile(filepath.Join(a.Home, ".bash_login"))
		require.NoError(t, err)
		assert.Contains(t, string(prof), "init.bash")
	})

	t.Run("skips login file when .bash_profile already sources .bashrc", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		orig := "source ~/.bashrc\n"
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".bash_profile"), []byte(orig), 0o644))
		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		got, err := os.ReadFile(filepath.Join(a.Home, ".bash_profile"))
		require.NoError(t, err)
		assert.Equal(t, orig, string(got))
	})
}

func TestFishInit_DropInAndPathConfD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fish drop-in test runs on Unix")
	}
	t.Run("writes conf.d when binDir is absent from PATH", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/opt/homebrew/bin/fish"})
		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(a.Home, ".config", "fish", "completions", "leapmux.fish"))
		assert.FileExists(t, filepath.Join(a.Home, ".config", "fish", "completions", "lmx.fish"))
		assert.FileExists(t, filepath.Join(a.Home, ".config", "fish", "conf.d", "leapmux.fish"))
		assert.NoFileExists(t, filepath.Join(a.Home, ".config", "fish", "config.fish"))
	})

	t.Run("omits conf.d when binDir is already on PATH", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/opt/homebrew/bin/fish"})
		binDir := userCommandDir(a)
		h.cfg.Getenv = func(k string) string {
			if k == "PATH" {
				return binDir
			}
			return ""
		}
		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(a.Home, ".config", "fish", "completions", "leapmux.fish"))
		assert.NoFileExists(t, filepath.Join(a.Home, ".config", "fish", "conf.d", "leapmux.fish"))
		assert.NoFileExists(t, filepath.Join(a.Home, ".config", "fish", "config.fish"))
	})
}

func TestElvishAndNushellInit_QuotingAndTurnOffStub(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix chmod 0444 test")
	}
	base := t.TempDir()
	home := filepath.Join(base, "O'Brien")
	require.NoError(t, os.MkdirAll(home, 0o755))
	account := Account{
		ID:             "u-obrien",
		Name:           "O'Brien",
		Home:           home,
		InstallationID: "inst-obrien",
		LocalData:      filepath.Join(home, "localdata"),
		RoamingData:    filepath.Join(home, "roaming"),
		Documents:      filepath.Join(home, "Documents"),
	}
	cli := filepath.Join(home, "leapmux-gen")
	testutil.WriteCompletionGenerator(t, cli, version.Format(), "# generated\n")
	h := New(Config{
		Account:       func(_ context.Context) (Account, error) { return account, nil },
		CommandSource: cli,
		Generator:     cli,
		Shells: func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{"/opt/homebrew/bin/nu", "/opt/homebrew/bin/elvish"}}
		},
		Getenv: func(string) string { return "" },
	})

	on := true
	_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)

	nuInit := initScriptPath(account, h.cfg.Getenv, pb.SetupShell_SETUP_SHELL_NUSHELL)
	elvLib := initScriptPath(account, h.cfg.Getenv, pb.SetupShell_SETUP_SHELL_ELVISH)
	assert.FileExists(t, nuInit)
	assert.FileExists(t, elvLib)

	elvInitRaw, err := os.ReadFile(elvLib)
	require.NoError(t, err)
	assert.Contains(t, string(elvInitRaw), "O''Brien", "Elvish single quotes escape apostrophes by doubling them")
	assert.NotContains(t, string(elvInitRaw), `'\''`, "Elvish must not receive POSIX single-quote escapes")

	nuConfig := resolveStaticShellProfile(account, h.cfg.Getenv, "/opt/homebrew/bin/nu", runtime.GOOS)[0].profilePath
	elvRC := resolveStaticShellProfile(account, h.cfg.Getenv, "/opt/homebrew/bin/elvish", runtime.GOOS)[0].profilePath
	nuRaw, err := os.ReadFile(nuConfig)
	require.NoError(t, err)
	assert.Contains(t, string(nuRaw), `source `+quoteNuPath(nuInit))
	elvRaw, err := os.ReadFile(elvRC)
	require.NoError(t, err)
	assert.Contains(t, string(elvRaw), "use leapmux")

	// Make config.nu and rc.elv read-only before turning OFF: scripts must be truncated to empty stubs, NOT deleted.
	require.NoError(t, os.Chmod(nuConfig, 0o444))
	require.NoError(t, os.Chmod(elvRC, 0o444))
	t.Cleanup(func() {
		_ = os.Chmod(nuConfig, 0o644)
		_ = os.Chmod(elvRC, 0o644)
	})

	off := false
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
	require.NoError(t, err)

	nuStub, err := os.ReadFile(nuInit)
	require.NoError(t, err)
	assert.Empty(t, nuStub, "init.nu must be truncated to an empty stub when config.nu line cannot be removed")
	elvStub, err := os.ReadFile(elvLib)
	require.NoError(t, err)
	assert.Empty(t, elvStub, "leapmux.elv must be truncated to an empty stub when rc.elv line cannot be removed")
	assert.DirExists(t, managedShellDir(account, h.cfg.Getenv))

	// Make writable again, turn ON then OFF cleanly: scripts and managedShellDir must be deleted.
	require.NoError(t, os.Chmod(nuConfig, 0o644))
	require.NoError(t, os.Chmod(elvRC, 0o644))
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.NoFileExists(t, nuInit)
	assert.NoFileExists(t, elvLib)
	assert.NoDirExists(t, managedShellDir(account, h.cfg.Getenv))
}

func TestNuInitStub_PreservesWhenUserEditedEscapedWindowsPath(t *testing.T) {
	// Simulate an initPath containing backslashes (as on Windows) that quoteNuPath
	// escapes to doubled backslashes in config.nu. When the user edits that line
	// so it no longer matches the exact includeLine verbatim, turning Terminal off
	// must still detect the reference and keep an empty stub rather than deleting init.nu.
	home := t.TempDir()
	xdgData := filepath.Join(home, `data\with\backslash`)
	account := Account{
		ID:             "u-nu-backslash",
		Name:           "alice",
		Home:           home,
		InstallationID: "inst-nu-backslash",
		LocalData:      filepath.Join(home, "localdata"),
		RoamingData:    filepath.Join(home, "roaming"),
		Documents:      filepath.Join(home, "Documents"),
	}
	cli := filepath.Join(home, "leapmux-gen")
	testutil.WriteCompletionGenerator(t, cli, version.Format(), "# generated\n")
	getenv := func(key string) string {
		if key == "XDG_DATA_HOME" {
			return xdgData
		}
		return ""
	}
	h := New(Config{
		Account:       func(_ context.Context) (Account, error) { return account, nil },
		CommandSource: cli,
		Generator:     cli,
		Shells: func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{"/opt/homebrew/bin/nu"}}
		},
		Getenv: getenv,
	})

	on := true
	_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)

	nuInit := initScriptPath(account, getenv, pb.SetupShell_SETUP_SHELL_NUSHELL)
	nuConfig := resolveStaticShellProfile(account, getenv, "/opt/homebrew/bin/nu", runtime.GOOS)[0].profilePath
	require.FileExists(t, nuInit)
	// Edit the managed line so exact removal leaves it untouched while still pointing at quoteNuPath(nuInit).
	edited := "source " + quoteNuPath(nuInit) + " # user comment\n"
	require.NoError(t, os.WriteFile(nuConfig, []byte(edited), 0o644))

	off := false
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
	require.NoError(t, err)

	nuStub, err := os.ReadFile(nuInit)
	require.NoError(t, err)
	assert.Empty(t, nuStub, "init.nu must remain as an empty stub when config.nu still points at quoteNuPath(initPath)")
}

func TestShellInit_ReplacesSymlinkedInitAndIsIdempotent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink test")
	}
	h, a := setupShellTestHost(t, []string{"/bin/zsh"})

	// First run installs init.zsh and reports it in planned changes.
	on := true
	first, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	initPath := initScriptPath(a, h.cfg.Getenv, pb.SetupShell_SETUP_SHELL_ZSH)
	initBytes, err := os.ReadFile(initPath)
	require.NoError(t, err)
	assert.NotEmpty(t, first.GetChanges())

	// Second run on an already-configured shell emits zero changes.
	second, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Empty(t, second.GetChanges(), "idempotent re-run must emit zero planned changes")

	// Replace init.zsh with a symlink pointing to an external file with identical bytes.
	decoy := filepath.Join(t.TempDir(), "matching-init.zsh")
	require.NoError(t, os.WriteFile(decoy, initBytes, 0o644))
	require.NoError(t, os.Remove(initPath))
	require.NoError(t, os.Symlink(decoy, initPath))

	// Set(terminal=true) must NOT follow the symlink and treat it as current;
	// it must replace the symlink with a regular file so Configured is true.
	repaired, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	info, err := os.Lstat(initPath)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular(), "symlinked init.zsh must be replaced with a regular file")
	require.NotEmpty(t, repaired.GetStatus().GetTerminal().GetShells())
	assert.True(t, repaired.GetStatus().GetTerminal().GetShells()[0].GetConfigured())
}

func TestShellInit_SymlinkRefusalAndOptOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink and chmod 0444 test")
	}

	t.Run("symlink and 0444 profiles emit PROFILE_MANUAL and stay untouched", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh", "/bin/bash"})
		realZsh := filepath.Join(a.Home, "real-zshrc")
		require.NoError(t, os.WriteFile(realZsh, []byte("# symlink target\n"), 0o644))
		require.NoError(t, os.Symlink(realZsh, filepath.Join(a.Home, ".zshrc")))

		bashrc := filepath.Join(a.Home, ".bashrc")
		require.NoError(t, os.WriteFile(bashrc, []byte("# read-only\n"), 0o444))
		t.Cleanup(func() { _ = os.Chmod(bashrc, 0o644) })

		on := true
		resp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)

		gotReal, err := os.ReadFile(realZsh)
		require.NoError(t, err)
		assert.Equal(t, "# symlink target\n", string(gotReal))
		gotBash, err := os.ReadFile(bashrc)
		require.NoError(t, err)
		assert.Equal(t, "# read-only\n", string(gotBash))

		manualPaths := map[string]string{}
		for _, note := range resp.GetStatus().GetTerminal().GetNotes() {
			if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL {
				manualPaths[note.GetPath()] = note.GetManualLine()
				assert.False(t, note.GetCanResolve())
			}
		}
		assert.NotEmpty(t, manualPaths[filepath.Join(a.Home, ".zshrc")])
		assert.NotEmpty(t, manualPaths[bashrc])
	})

	t.Run("opt-out detection is read-only on Get, respected on Set, resolvable, and reset on turn-off", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		require.NoError(t, os.WriteFile(zshrc, []byte("export A=1\n"), 0o600))

		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)

		// Preserves 0600 permissions on writable dotfile.
		info, err := os.Stat(zshrc)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

		// User deletes the LeapMux line.
		require.NoError(t, os.WriteFile(zshrc, []byte("export A=1\n"), 0o600))
		rawStateBeforeGet, err := os.ReadFile(stateFilePath(a))
		require.NoError(t, err)

		// Get emits LINE_REMOVED without mutating state.json.
		getResp, err := h.Get(t.Context(), &pb.GetDeveloperToolsRequest{})
		require.NoError(t, err)
		var removedNote *pb.SetupNote
		for _, n := range getResp.GetStatus().GetTerminal().GetNotes() {
			if n.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED {
				removedNote = n
			}
		}
		require.NotNil(t, removedNote)
		assert.True(t, removedNote.GetCanResolve())
		rawStateAfterGet, err := os.ReadFile(stateFilePath(a))
		require.NoError(t, err)
		assert.Equal(t, rawStateBeforeGet, rawStateAfterGet, "Get must stay strictly read-only")

		// Subsequent Set(terminal=true) respects opt-out and keeps LINE_REMOVED note active.
		setResp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		rcAfter, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, "export A=1\n", string(rcAfter))
		var stillRemoved bool
		for _, n := range setResp.GetStatus().GetTerminal().GetNotes() {
			if n.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED {
				stillRemoved = true
			}
		}
		assert.True(t, stillRemoved, "LINE_REMOVED note must remain active while opted out")

		// Resolving the LINE_REMOVED note re-adds the line and clears the note.
		resolveResp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{ResolveNoteIds: []string{removedNote.GetId()}})
		require.NoError(t, err)
		rcResolved, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Contains(t, string(rcResolved), "init.zsh")
		for _, n := range resolveResp.GetStatus().GetTerminal().GetNotes() {
			assert.NotEqual(t, pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED, n.GetKind())
		}

		// Turning OFF resets state.Shells so a later turn-ON works cleanly even after opt-out.
		require.NoError(t, os.WriteFile(zshrc, []byte("export A=1\n"), 0o600))
		_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		off := false
		_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
		require.NoError(t, err)
		_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		rcReenabled, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Contains(t, string(rcReenabled), "init.zsh")
	})

	t.Run("edited rc line is left untouched on turn-off", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		on := true
		resp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		inc := resp.GetStatus().GetTerminal().GetShells()[0].GetIncludeLine()
		edited := inc + " # my customization\n"
		require.NoError(t, os.WriteFile(zshrc, []byte(edited), 0o644))

		off := false
		_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
		require.NoError(t, err)
		got, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, edited, string(got))
	})
}

func TestPowerShellInit_DualEditions(t *testing.T) {
	home := t.TempDir()
	a := Account{
		ID:             "u-ps",
		Name:           "alice",
		Home:           home,
		InstallationID: "inst-ps",
		LocalData:      filepath.Join(home, "AppData", "Local"),
		RoamingData:    filepath.Join(home, "AppData", "Roaming"),
		Documents:      filepath.Join(home, "Documents"),
	}
	inv := shelldiscovery.Inventory{Paths: []string{
		`C:\Program Files\PowerShell\7\pwsh.exe`,
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
	}}
	targets := resolveDetectedShellTargetsForOS(a, func(string) string { return "" }, inv, "windows")
	require.Len(t, targets, 2)
	assert.Equal(t, "PowerShell 7", targets[0].label)
	assert.Equal(t, "Windows PowerShell 5.1", targets[1].label)
	assert.NotEqual(t, canonicalProfileKey(targets[0].profilePath), canonicalProfileKey(targets[1].profilePath))
	assert.NotEqual(
		t,
		shellNoteID(targets[0].shell, targets[0].profilePath),
		shellNoteID(targets[1].shell, targets[1].profilePath),
	)
}
