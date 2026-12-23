package devtools

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
	testutil.WriteCompletionGenerator(t, cli, version.CurrentIdentity(), "# generated completion\n")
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
			resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
			require.NoError(t, err)
			require.Len(t, resp.GetStatus().GetTerminal().GetShells(), 1)
			sh := resp.GetStatus().GetTerminal().GetShells()[0]
			assert.True(t, sh.GetConfigured())
			assert.True(t, sh.GetLineManaged())

			rcBytes, err := os.ReadFile(zshrc)
			require.NoError(t, err)
			assert.Contains(t, string(rcBytes), managedLineComment)
			assert.Contains(t, string(rcBytes), sh.GetIncludeLine())
			assert.Equal(t, `if [ -f "$HOME/.local/share/leapmux/shell/init.zsh" ]; then . "$HOME/.local/share/leapmux/shell/init.zsh"; fi`, sh.GetIncludeLine())
			assert.NotContains(t, string(rcBytes), a.Home, "managed rc line must use $HOME instead of hard-coding the home directory")
			if tc.initial != "" {
				assert.True(t, len(rcBytes) > len(tc.initial))
			}

			initBytes, err := os.ReadFile(initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH))
			require.NoError(t, err)
			assert.Contains(t, string(initBytes), "[[ -o interactive && -f ")
			assert.Contains(t, string(initBytes), "(( $+functions[compdef] ))")
			assert.Contains(t, string(initBytes), "autoload -Uz compinit && compinit -D -i")
			assert.NotContains(t, string(initBytes), "fpath=(")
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
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(a.Home, ".bashrc"))
		assert.FileExists(t, filepath.Join(a.Home, ".bash_profile"))

		initBytes, err := os.ReadFile(initScriptPath(a, pb.SetupShell_SETUP_SHELL_BASH))
		require.NoError(t, err)
		assert.Contains(t, string(initBytes), `[ -n "${BASH_VERSION-}" ]`)
	})

	t.Run("edits existing .profile without creating .bash_profile", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".profile"), []byte("export A=1\n"), 0o644))
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
	cli := filepath.Join(home, commandFilename("leapmux-gen"))
	testutil.WriteCompletionGenerator(t, cli, version.CurrentIdentity(), "# generated\n")
	h := New(Config{
		Account:       func(_ context.Context) (Account, error) { return account, nil },
		CommandSource: cli,
		Generator:     cli,
		Shells: func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{"/opt/homebrew/bin/nu", "/opt/homebrew/bin/elvish"}}
		},
		Getenv: func(string) string { return "" },
	})
	account = resolvedAccount(t, h)

	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	nuInit := initScriptPath(account, pb.SetupShell_SETUP_SHELL_NUSHELL)
	elvInit := initScriptPath(account, pb.SetupShell_SETUP_SHELL_ELVISH)
	elvLib := filepath.Join(home, ".config", "elvish", "lib", "leapmux.elv")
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

	// Read-only imports need inactive dependencies after turn-off.
	require.NoError(t, os.Chmod(nuConfig, 0o444))
	require.NoError(t, os.Chmod(elvRC, 0o444))
	t.Cleanup(func() {
		_ = os.Chmod(nuConfig, 0o644)
		_ = os.Chmod(elvRC, 0o644)
	})

	off := false
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)

	nuStub, err := os.ReadFile(nuInit)
	require.NoError(t, err)
	assert.Empty(t, nuStub, "init.nu must be truncated to an empty stub when config.nu line cannot be removed")
	elvStub, err := os.ReadFile(elvLib)
	require.NoError(t, err)
	assert.Equal(t, shellLoader(pb.SetupShell_SETUP_SHELL_ELVISH, elvInit), elvStub)
	assert.NoFileExists(t, elvInit)
	assert.DirExists(t, managedShellDir(account))

	// Make writable again, turn ON then OFF cleanly: scripts and managedShellDir must be deleted.
	require.NoError(t, os.Chmod(nuConfig, 0o644))
	require.NoError(t, os.Chmod(elvRC, 0o644))
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.NoFileExists(t, nuInit)
	assert.NoFileExists(t, elvLib)
	assert.NoDirExists(t, managedShellDir(account))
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
	cli := filepath.Join(home, commandFilename("leapmux-gen"))
	testutil.WriteCompletionGenerator(t, cli, version.CurrentIdentity(), "# generated\n")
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
	account = resolvedAccount(t, h)

	on := true
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	nuInit := initScriptPath(account, pb.SetupShell_SETUP_SHELL_NUSHELL)
	nuConfig := resolveStaticShellProfile(account, getenv, "/opt/homebrew/bin/nu", runtime.GOOS)[0].profilePath
	require.FileExists(t, nuInit)
	// Edit the managed line so exact removal leaves it untouched while still pointing at quoteNuPath(nuInit).
	edited := "source " + quoteNuPath(nuInit) + " # user comment\n"
	require.NoError(t, os.WriteFile(nuConfig, []byte(edited), 0o644))

	off := false
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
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
	first, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
	initBytes, err := os.ReadFile(initPath)
	require.NoError(t, err)
	assert.NotEmpty(t, first.GetChanges())

	// Second run on an already-configured shell emits zero changes.
	second, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Empty(t, second.GetChanges(), "idempotent re-run must emit zero planned changes")

	// Replace init.zsh with a symlink pointing to an external file with identical bytes.
	decoy := filepath.Join(t.TempDir(), "matching-init.zsh")
	require.NoError(t, os.WriteFile(decoy, initBytes, 0o644))
	require.NoError(t, os.Remove(initPath))
	require.NoError(t, os.Symlink(decoy, initPath))

	// Set(terminal=true) must NOT follow the symlink and treat it as current;
	// it must replace the symlink with a regular file so Configured is true.
	repaired, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		on := true
		enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, enabled.ApplyError)
		realZsh := filepath.Join(a.Home, "real-zshrc")
		require.NoError(t, os.WriteFile(realZsh, []byte("# symlink target\n"), 0o644))
		zshrc := filepath.Join(a.Home, ".zshrc")
		require.NoError(t, os.Remove(zshrc))
		require.NoError(t, os.Symlink(realZsh, zshrc))

		bashrc := filepath.Join(a.Home, ".bashrc")
		require.NoError(t, os.WriteFile(bashrc, []byte("# read-only\n"), 0o644))
		require.NoError(t, os.Chmod(bashrc, 0o444))
		t.Cleanup(func() { _ = os.Chmod(bashrc, 0o644) })

		resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Force: true})
		require.NoError(t, err)
		assert.Empty(t, resp.ApplyError)
		assert.Len(t, resp.Warnings, 2)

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
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		getResp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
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
		setResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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
		resolveResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{removedNote.GetId()}})
		require.NoError(t, err)
		rcResolved, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Contains(t, string(rcResolved), "init.zsh")
		for _, n := range resolveResp.GetStatus().GetTerminal().GetNotes() {
			assert.NotEqual(t, pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED, n.GetKind())
		}

		// Turning OFF resets state.Shells so a later turn-ON works cleanly even after opt-out.
		require.NoError(t, os.WriteFile(zshrc, []byte("export A=1\n"), 0o600))
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		off := false
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		rcReenabled, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Contains(t, string(rcReenabled), "init.zsh")
	})

	t.Run("edited rc line is left untouched on turn-off", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		on := true
		resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		inc := resp.GetStatus().GetTerminal().GetShells()[0].GetIncludeLine()
		edited := inc + " # my customization\n"
		require.NoError(t, os.WriteFile(zshrc, []byte(edited), 0o644))

		off := false
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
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
		shellNoteID(a, pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED, targets[0].shell, targets[0].profilePath),
		shellNoteID(a, pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED, targets[1].shell, targets[1].profilePath),
	)
}

func TestIncludeLineFor_HomeRelativeAndFallback(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "alice")
	siblingHome := filepath.Join(filepath.Dir(home), "alice2")
	outsideDir := t.TempDir()

	t.Run("bash and zsh use $HOME when initPath is under home", func(t *testing.T) {
		t.Parallel()
		bashInit := filepath.Join(home, ".local", "share", "leapmux", "shell", "init.bash")
		zshInit := filepath.Join(home, ".local", "share", "leapmux", "shell", "init.zsh")

		assert.Equal(
			t,
			`if [ -f "$HOME/.local/share/leapmux/shell/init.bash" ]; then . "$HOME/.local/share/leapmux/shell/init.bash"; fi`,
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, bashInit),
		)
		assert.Equal(
			t,
			`if [ -f "$HOME/.local/share/leapmux/shell/init.zsh" ]; then . "$HOME/.local/share/leapmux/shell/init.zsh"; fi`,
			includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, home, zshInit),
		)
	})

	t.Run("bash and zsh escape double-quote metacharacters in relative suffix", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Windows forbids quotes and backslashes inside path segments")
		}
		tricky := filepath.Join(home, `..dir with spaces`, `O'Brien "$HOME" `+"`id`"+` \end`, "init.bash")
		got := includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, tricky)
		wantPath := `"$HOME/..dir with spaces/O'Brien \"\$HOME\" \` + "`id\\` \\\\end/init.bash\""
		assert.Equal(t, "if [ -f "+wantPath+" ]; then . "+wantPath+"; fi", got)
	})

	t.Run("bash and zsh fall back to single-quoted literal outside home", func(t *testing.T) {
		t.Parallel()
		outsideInit := filepath.Join(outsideDir, "init.bash")
		siblingInit := filepath.Join(siblingHome, ".local", "share", "leapmux", "shell", "init.bash")

		assert.Equal(
			t,
			"if [ -f '"+outsideInit+"' ]; then . '"+outsideInit+"'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, outsideInit),
		)
		assert.Equal(
			t,
			"if [ -f '"+siblingInit+"' ]; then . '"+siblingInit+"'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, siblingInit),
		)
		assert.Equal(
			t,
			"if [ -f '"+home+"' ]; then . '"+home+"'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, home),
		)
		assert.Equal(
			t,
			"if [ -f '"+outsideInit+"' ]; then . '"+outsideInit+"'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, "", outsideInit),
		)
		assert.Equal(
			t,
			"if [ -f '"+filepath.Dir(home)+"' ]; then . '"+filepath.Dir(home)+"'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, filepath.Dir(home)),
		)
		assert.Equal(
			t,
			"if [ -f 'relative/init.bash' ]; then . 'relative/init.bash'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, "relative/init.bash"),
		)
		assert.Equal(
			t,
			"if [ -f '"+outsideInit+"' ]; then . '"+outsideInit+"'; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, "relative/home", outsideInit),
		)
		assert.Equal(
			t,
			"if [ -f '' ]; then . ''; fi",
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home, ""),
		)
		if runtime.GOOS != "windows" {
			assert.Equal(
				t,
				"if [ -f '/init.bash' ]; then . '/init.bash'; fi",
				includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, "/", "/init.bash"),
			)
		}
	})

	t.Run("normalizes trailing slashes and interior parent segments", func(t *testing.T) {
		t.Parallel()
		bashInit := filepath.Join(home, "tmp", "..", ".local", "share", "leapmux", "shell", "init.bash")
		assert.Equal(
			t,
			`if [ -f "$HOME/.local/share/leapmux/shell/init.bash" ]; then . "$HOME/.local/share/leapmux/shell/init.bash"; fi`,
			includeLineFor(pb.SetupShell_SETUP_SHELL_BASH, home+string(filepath.Separator), bashInit),
		)
	})

	t.Run("powershell uses Join-Path $HOME under home and falls back outside home", func(t *testing.T) {
		t.Parallel()
		psUnderHome := filepath.Join(home, ".local", "share", "leapmux", "shell", "init.ps1")
		relUnderHome := filepath.Join(".local", "share", "leapmux", "shell", "init.ps1")
		assert.Equal(
			t,
			"if (Test-Path -LiteralPath (Join-Path $HOME '"+relUnderHome+"')) { . (Join-Path $HOME '"+relUnderHome+"') }",
			includeLineFor(pb.SetupShell_SETUP_SHELL_POWERSHELL, home, psUnderHome),
		)

		psSpecial := filepath.Join(home, "O’Brien[1]", "init.ps1")
		relSpecial := filepath.Join("O’’Brien[1]", "init.ps1")
		assert.Equal(
			t,
			"if (Test-Path -LiteralPath (Join-Path $HOME '"+relSpecial+"')) { . (Join-Path $HOME '"+relSpecial+"') }",
			includeLineFor(pb.SetupShell_SETUP_SHELL_POWERSHELL, home, psSpecial),
		)

		psOutside := filepath.Join(outsideDir, "init.ps1")
		assert.Equal(
			t,
			"if (Test-Path -LiteralPath '"+psOutside+"') { . '"+psOutside+"' }",
			includeLineFor(pb.SetupShell_SETUP_SHELL_POWERSHELL, home, psOutside),
		)
	})

	t.Run("nushell and elvish keep their existing syntax", func(t *testing.T) {
		t.Parallel()
		nuInit := filepath.Join(home, ".local", "share", "leapmux", "shell", "init.nu")
		assert.Equal(
			t,
			"source "+quoteNuPath(nuInit),
			includeLineFor(pb.SetupShell_SETUP_SHELL_NUSHELL, home, nuInit),
		)
		assert.Equal(
			t,
			"use leapmux",
			includeLineFor(pb.SetupShell_SETUP_SHELL_ELVISH, home, filepath.Join(home, ".config", "elvish", "lib", "leapmux.elv")),
		)
		assert.Empty(t, includeLineFor(pb.SetupShell_SETUP_SHELL_FISH, home, filepath.Join(home, "leapmux.fish")))
		assert.Empty(t, includeLineFor(pb.SetupShell_SETUP_SHELL_UNSPECIFIED, home, filepath.Join(home, "init")))
	})
}

func TestBashInit_HomeRelativeAndExternalXDGDataRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix bash rc round-trip test")
	}

	t.Run("default data root writes and removes $HOME include line", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		bashrc := filepath.Join(a.Home, ".bashrc")
		require.NoError(t, os.WriteFile(bashrc, []byte("export EXISTING=1\n"), 0o644))

		on := true
		resp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.NotEmpty(t, resp.GetStatus().GetTerminal().GetShells())

		wantLine := `if [ -f "$HOME/.local/share/leapmux/shell/init.bash" ]; then . "$HOME/.local/share/leapmux/shell/init.bash"; fi`
		rcBytes, err := os.ReadFile(bashrc)
		require.NoError(t, err)
		assert.Contains(t, string(rcBytes), wantLine)
		assert.NotContains(t, string(rcBytes), a.Home)

		off := false
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		rcAfterOff, err := os.ReadFile(bashrc)
		require.NoError(t, err)
		assert.Equal(t, "export EXISTING=1\n", string(rcAfterOff))
	})

	t.Run("external XDG_DATA_HOME falls back to absolute path and removes cleanly", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/bash"})
		externalXDG := t.TempDir()
		h.cfg.Getenv = func(key string) string {
			if key == "XDG_DATA_HOME" {
				return externalXDG
			}
			return ""
		}
		bashrc := filepath.Join(a.Home, ".bashrc")
		require.NoError(t, os.WriteFile(bashrc, []byte("export EXISTING=1\n"), 0o644))

		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		expectedInit := filepath.Join(externalXDG, "leapmux", "shell", "init.bash")
		wantLine := "if [ -f '" + expectedInit + "' ]; then . '" + expectedInit + "'; fi"
		rcBytes, err := os.ReadFile(bashrc)
		require.NoError(t, err)
		assert.Contains(t, string(rcBytes), wantLine)
		assert.NotContains(t, string(rcBytes), "$HOME")

		// Idempotent re-run emits zero changes.
		second, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Empty(t, second.GetChanges())

		off := false
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		rcAfterOff, err := os.ReadFile(bashrc)
		require.NoError(t, err)
		assert.Equal(t, "export EXISTING=1\n", string(rcAfterOff))
	})
}

func TestIncludeLineFor_RealPOSIXShells(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix POSIX shell execution test")
	}

	home := filepath.Join(t.TempDir(), "O'Brien home")
	trickyDir := filepath.Join(home, `dir with spaces`, `sub "$UNSET" `+"`echo INJECTED`"+` \tail`)
	require.NoError(t, os.MkdirAll(trickyDir, 0o755))

	for _, tc := range []struct {
		bin      string
		shell    pb.SetupShell
		initName string
	}{
		{bin: "bash", shell: pb.SetupShell_SETUP_SHELL_BASH, initName: "init.bash"},
		{bin: "zsh", shell: pb.SetupShell_SETUP_SHELL_ZSH, initName: "init.zsh"},
	} {
		t.Run(tc.bin, func(t *testing.T) {
			t.Parallel()
			shellPath, err := exec.LookPath(tc.bin)
			if err != nil {
				t.Skipf("%s not installed", tc.bin)
			}
			initPath := filepath.Join(trickyDir, tc.initName)
			require.NoError(t, os.WriteFile(initPath, []byte("printf 'LOADED_OK'\n"), 0o644))

			line := includeLineFor(tc.shell, home, initPath)
			assert.Contains(t, line, `"$HOME/`)
			assert.NotContains(t, line, home)

			cmd := exec.CommandContext(testutil.WallClockContext(t), shellPath, "-c", line)
			cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "UNSET=WRONG"}
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s failed to evaluate %q: %s", tc.bin, line, string(out))
			assert.Equal(t, "LOADED_OK", strings.TrimSpace(string(out)))

			// When HOME points to a directory without the init script, the guard stays silent and exits 0.
			emptyHome := t.TempDir()
			cmdMissing := exec.CommandContext(testutil.WallClockContext(t), shellPath, "-c", line)
			cmdMissing.Env = []string{"HOME=" + emptyHome, "PATH=" + os.Getenv("PATH")}
			outMissing, err := cmdMissing.CombinedOutput()
			require.NoError(t, err, "%s failed when init script is absent: %s", tc.bin, string(outMissing))
			assert.Empty(t, string(outMissing))
		})
	}
}

func TestZshInit_DoesNotClobberZcompdumpOrPolluteFpath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix zsh execution test")
	}
	zshPath, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}

	h, a := setupShellTestHost(t, []string{zshPath})
	// Emit a minimal real zsh completion function so we can verify _leapmux is
	// defined in memory rather than left as an autoload stub.
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.CurrentIdentity(), "#compdef leapmux lmx\n_leapmux() { print -r -- completed; }\n")

	on := true
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
	compDir := filepath.Join(managedShellDir(a), "completions")
	compFile := filepath.Join(compDir, "_leapmux")
	require.FileExists(t, initPath)
	require.FileExists(t, compFile)

	t.Run("interactive shell without prior compinit preserves existing zcompdump and registers completions", func(t *testing.T) {
		t.Parallel()
		zdotdir := t.TempDir()
		dumpPath := filepath.Join(zdotdir, ".zcompdump")
		sentinelDump := "# sentinel zcompdump content\n"
		require.NoError(t, os.WriteFile(dumpPath, []byte(sentinelDump), 0o644))

		// Pass -f (NO_RCS) alongside -i so host /etc/zsh/zshrc cannot run its
		// own compinit before init.zsh is sourced.
		cmd := exec.CommandContext(
			testutil.WallClockContext(t),
			zshPath, "-f", "-i", "-c",
			`source "$1" || exit 1
			 print -r -- "comps=${_comps[leapmux]}:${_comps[lmx]}"
			 print -r -- "whence=$(whence -w _leapmux)"
			 if (( ${fpath[(Ie)$2]} )); then print -r -- "fpath_has_compdir=yes"; else print -r -- "fpath_has_compdir=no"; fi`,
			"zsh-test", initPath, compDir,
		)
		cmd.Env = []string{"HOME=" + zdotdir, "ZDOTDIR=" + zdotdir, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "zsh failed: %s", string(out))
		assert.Contains(t, string(out), "comps=_leapmux:_leapmux")
		assert.Contains(t, string(out), "whence=_leapmux: function")
		assert.Contains(t, string(out), "fpath_has_compdir=no")

		gotDump, err := os.ReadFile(dumpPath)
		require.NoError(t, err)
		assert.Equal(t, sentinelDump, string(gotDump), "init.zsh must not overwrite an existing .zcompdump")
	})

	t.Run("fresh shell without any zcompdump registers completions without creating zcompdump", func(t *testing.T) {
		t.Parallel()
		zdotdir := t.TempDir()

		cmd := exec.CommandContext(
			testutil.WallClockContext(t),
			zshPath, "-f", "-i", "-c",
			`setopt NO_UNSET ERR_EXIT
			 source "$1"
			 print -r -- "comps=${_comps[leapmux]}:${_comps[lmx]}"
			 print -r -- "invoke=$(_leapmux)"`,
			"zsh-test", initPath,
		)
		cmd.Env = []string{"HOME=" + zdotdir, "ZDOTDIR=" + zdotdir, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "zsh failed under strict options: %s", string(out))
		assert.Contains(t, string(out), "comps=_leapmux:_leapmux")
		assert.Contains(t, string(out), "invoke=completed")
		assert.NoFileExists(t, filepath.Join(zdotdir, ".zcompdump"))
	})

	t.Run("shell with compdef already loaded does not call compinit again and replaces stale autoload stub", func(t *testing.T) {
		t.Parallel()
		zdotdir := t.TempDir()

		cmd := exec.CommandContext(
			testutil.WallClockContext(t),
			zshPath, "-f", "-i", "-c",
			`setopt NO_UNSET ERR_EXIT
			 typeset -A _comps
			 compdef() { _comps[$2]=$1; _comps[$3]=$1; }
			 compinit() { print -u2 "unexpected compinit call"; return 1; }
			 autoload -Uz _leapmux
			 source "$1"
			 print -r -- "comps=${_comps[leapmux]}:${_comps[lmx]}"
			 print -r -- "invoke=$(_leapmux)"`,
			"zsh-test", initPath,
		)
		cmd.Env = []string{"HOME=" + zdotdir, "ZDOTDIR=" + zdotdir, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "zsh failed when compdef was already loaded: %s", string(out))
		assert.Contains(t, string(out), "comps=_leapmux:_leapmux")
		assert.Contains(t, string(out), "invoke=completed")
		assert.NoFileExists(t, filepath.Join(zdotdir, ".zcompdump"))
	})

	t.Run("non-interactive shell updates PATH without running compinit", func(t *testing.T) {
		t.Parallel()
		zdotdir := t.TempDir()
		cmd := exec.CommandContext(
			testutil.WallClockContext(t),
			zshPath, "-f", "-c",
			`source "$1" || exit 1
			 print -r -- "has_compdef=$(( $+functions[compdef] ))"
			 print -r -- "path0=${path[1]}"`,
			"zsh-test", initPath,
		)
		cmd.Env = []string{"HOME=" + zdotdir, "ZDOTDIR=" + zdotdir, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "zsh failed: %s", string(out))
		assert.Contains(t, string(out), "has_compdef=0")
		assert.Contains(t, string(out), "path0="+userCommandDir(a))
		assert.NoFileExists(t, filepath.Join(zdotdir, ".zcompdump"))
	})

	t.Run("missing completion file stays silent when compdef is already loaded", func(t *testing.T) {
		t.Parallel()
		zdotdir := t.TempDir()
		missingCompDir := filepath.Join(zdotdir, "missing-completions")
		rendered := renderShellInit(pb.SetupShell_SETUP_SHELL_ZSH, userCommandDir(a), missingCompDir, []byte("#compdef leapmux\n"))
		missingInit := filepath.Join(zdotdir, "init.zsh")
		require.NoError(t, os.WriteFile(missingInit, rendered, 0o644))

		cmd := exec.CommandContext(
			testutil.WallClockContext(t),
			zshPath, "-f", "-i", "-c",
			`compdef() { :; }; source "$1"`,
			"zsh-test", missingInit,
		)
		cmd.Env = []string{"HOME=" + zdotdir, "ZDOTDIR=" + zdotdir, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "init.zsh must not fail when _leapmux is absent: %s", string(out))
		assert.Empty(t, strings.TrimSpace(string(out)))
	})
}

func TestShellInit_UpdatesAndDeduplicatesManagedLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix zsh profile test")
	}

	t.Run("replaces literal-path managed line in place without duplicating", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
		oldLine := "if [ -f '" + initPath + "' ]; then . '" + initPath + "'; fi"
		initial := "export A=1\n" + managedLineComment + "\n" + oldLine + "\nexport B=2\n"
		require.NoError(t, os.WriteFile(zshrc, []byte(initial), 0o644))

		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		wantLine := includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, a.Home, initPath)
		got, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, "export A=1\n"+managedLineComment+"\n"+wantLine+"\nexport B=2\n", string(got))
	})

	t.Run("collapses duplicate managed lines into one canonical block and removes cleanly", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
		wantLine := includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, a.Home, initPath)
		oldLine := "if [ -f '" + initPath + "' ]; then . '" + initPath + "'; fi"
		duplicated := "export A=1\n" +
			managedLineComment + "\n" + wantLine + "\n" +
			managedLineComment + "\n" + oldLine + "\n"
		require.NoError(t, os.WriteFile(zshrc, []byte(duplicated), 0o644))

		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		got, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, "export A=1\n"+managedLineComment+"\n"+wantLine+"\n", string(got))

		// Re-seed duplicates and confirm turning Terminal off removes both blocks.
		require.NoError(t, os.WriteFile(zshrc, []byte(duplicated), 0o644))
		off := false
		_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)

		afterOff, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, "export A=1\n", string(afterOff))
	})

	t.Run("stale managed line is not reported as LINE_REMOVED and RefreshOnStartup leaves dotfiles untouched", func(t *testing.T) {
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)

		// Replace the managed line with an older literal-path spelling while state.Shells records LineAdded=true.
		initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
		oldLine := "if [ -f '" + initPath + "' ]; then . '" + initPath + "'; fi"
		staleContent := "export A=1\n" + managedLineComment + "\n" + oldLine + "\n"
		require.NoError(t, os.WriteFile(zshrc, []byte(staleContent), 0o644))

		// Get must treat the shell as managed and NOT emit a false LINE_REMOVED opt-out note.
		getResp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
		require.NoError(t, err)
		require.Len(t, getResp.GetStatus().GetTerminal().GetShells(), 1)
		assert.True(t, getResp.GetStatus().GetTerminal().GetShells()[0].GetLineManaged())
		for _, n := range getResp.GetStatus().GetTerminal().GetNotes() {
			assert.NotEqual(t, pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED, n.GetKind())
		}

		// RefreshOnStartup must not edit user dotfiles even when a stale managed line is present.
		require.NoError(t, h.RefreshOnStartup(t.Context()))
		afterRefresh, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, staleContent, string(afterRefresh))

		// Explicit Set(terminal=true) updates the stale line in place without requiring Force,
		// backs up the profile, and reports an update change; a second Set is a no-op.
		updResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		wantLine := includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, a.Home, initPath)
		afterSet, err := os.ReadFile(zshrc)
		require.NoError(t, err)
		assert.Equal(t, "export A=1\n"+managedLineComment+"\n"+wantLine+"\n", string(afterSet))
		var sawUpdate bool
		for _, ch := range updResp.GetChanges() {
			if strings.HasPrefix(ch.GetSummary(), "Update LeapMux line in ") {
				sawUpdate = true
				assert.NotEmpty(t, ch.GetBackupPath())
			}
		}
		assert.True(t, sawUpdate, "updating an existing managed line should report an update change with backup")

		secondResp, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Empty(t, secondResp.GetChanges(), "second Set after update must be idempotent")
	})
}

func TestShellRepairHealth(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell fixtures")
	}
	h, a := setupShellTestHost(t, []string{"zsh", "fish", "elvish"})
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.CurrentIdentity(), "complete -c leapmux -f -a repair-candidate\n")
	on, off := true, false
	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, result.ApplyError)

	fishDir := filepath.Join(a.Home, ".config", "fish")
	conf := filepath.Join(fishDir, "conf.d", "leapmux.fish")
	completions := filepath.Join(managedShellDir(a), "completions")
	elvish := filepath.Join(a.Home, ".config", "elvish", "lib", "leapmux.elv")
	checkRepair := func(path string, expectedNotes int) {
		t.Helper()
		status, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, status.Status.Terminal.Notes, expectedNotes, path)
		var noteIDs []string
		for _, note := range status.Status.Terminal.Notes {
			require.True(t, note.CanResolve)
			noteIDs = append(noteIDs, note.Id)
		}
		fixed, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: noteIDs})
		require.NoError(t, err)
		assert.Empty(t, fixed.ApplyError)
		assert.Empty(t, fixed.Status.Terminal.Notes)
		assert.FileExists(t, path)
	}
	for _, path := range []string{
		filepath.Join(completions, "_leapmux"),
		filepath.Join(managedShellDir(a), "init.zsh"),
		conf,
		filepath.Join(managedShellDir(a), "init.fish"),
		filepath.Join(fishDir, "completions", "leapmux.fish"),
		filepath.Join(fishDir, "completions", "lmx.fish"),
		filepath.Join(completions, "leapmux.fish"),
		filepath.Join(completions, "lmx.fish"),
		elvish,
		filepath.Join(managedShellDir(a), "init.elv"),
	} {
		require.NoError(t, os.Remove(path))
		checkRepair(path, 1)
	}
	if executable, err := exec.LookPath("fish"); err == nil {
		for _, name := range []string{"leapmux", "lmx"} {
			cmd := exec.CommandContext(testutil.WallClockContext(t), executable, "--no-config", "-c",
				`source $argv[1]; echo $PATH[1]; set fish_complete_path $argv[2]; complete -C "$argv[3] repair-"`,
				conf, filepath.Join(fishDir, "completions"), name)
			cmd.Env = []string{"HOME=" + a.Home, "PATH=/bin:/usr/bin"}
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			assert.Equal(t, userCommandDir(a)+"\nrepair-candidate", strings.TrimSpace(string(out)), name)
		}
	}
	if executable, err := exec.LookPath("elvish"); err == nil {
		cmd := exec.CommandContext(testutil.WallClockContext(t), executable, "-c", "use leapmux; echo $paths[0]")
		cmd.Env = []string{"HOME=" + a.Home, "XDG_CONFIG_HOME=" + filepath.Join(a.Home, ".config"), "PATH=/bin:/usr/bin"}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Equal(t, userCommandDir(a), strings.TrimSpace(string(out)))
	}

	h.cfg.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"zsh", "fish", "elvish", "bash"}}
	}
	checkRepair(filepath.Join(a.Home, ".bashrc"), 2)
	for _, path := range []string{filepath.Join(completions, "leapmux.bash"), filepath.Join(managedShellDir(a), "init.bash")} {
		require.NoError(t, os.Remove(path))
		checkRepair(path, 2)
	}
	again, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Empty(t, again.Changes)

	// No completion files are required when no generator is configured.
	h.cfg.Generator = ""
	for _, path := range []string{
		filepath.Join(completions, "leapmux.fish"),
		filepath.Join(completions, "leapmux.bash"),
		filepath.Join(completions, "_leapmux"),
	} {
		require.NoError(t, os.Remove(path))
	}
	status, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, status.Status.Terminal.Notes)

	// Fish needs its private PATH script only when the bin directory is absent from PATH.
	require.NoError(t, os.Remove(initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH)))
	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return userCommandDir(a)
		}
		return ""
	}
	status, err = h.Get(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, status.Status.Terminal.Notes)

	require.NoError(t, os.WriteFile(conf, []byte("custom"), 0o600))
	h.cfg.Getenv = func(string) string { return "" }
	forced, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Force: true})
	require.NoError(t, err)
	require.Len(t, forced.Warnings, 1)
	assert.Contains(t, forced.Warnings[0], conf)
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	raw, err := os.ReadFile(conf)
	require.NoError(t, err)
	assert.Equal(t, "custom", string(raw))
}

func TestShellProfileBackup(t *testing.T) {
	t.Parallel()
	h, a := setupShellTestHost(t, []string{"zsh"})
	path := filepath.Join(a.Home, ".zshrc")
	require.NoError(t, os.WriteFile(path, []byte("# original\n"), 0o600))
	for _, on := range []bool{true, false} {
		before, err := os.ReadFile(path)
		require.NoError(t, err)
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		var backups []string
		for _, change := range res.Changes {
			if change.BackupPath != "" {
				backups = append(backups, change.BackupPath)
			}
		}
		require.Len(t, backups, 1)
		saved, err := os.ReadFile(backups[0])
		require.NoError(t, err)
		assert.Equal(t, before, saved)
	}
}

func TestShellNewProfileAndExtraImport(t *testing.T) {
	t.Parallel()
	h, a := setupShellTestHost(t, nil)
	on, off := true, false
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	h.cfg.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{"elvish"}} }
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	resp, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, resp.Status.Terminal.Notes, 1)
	note := resp.Status.Terminal.Notes[0]
	assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SHELL_UNCONFIGURED, note.Kind)
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}})
	require.NoError(t, err)
	raw, err := os.ReadFile(note.Path)
	require.NoError(t, err)
	extra := "use 'leapmux' local\n"
	require.NoError(t, os.WriteFile(note.Path, append(raw, extra...), 0o600))
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	after, err := os.ReadFile(note.Path)
	require.NoError(t, err)
	assert.Equal(t, extra, string(after))
	assert.NoFileExists(t, filepath.Join(managedShellDir(a), "init.elv"))
	config, _ := configDirectories(a, h.cfg.Getenv)
	assert.FileExists(t, filepath.Join(config, "elvish", "lib", "leapmux.elv"))
}

func TestShellPrivateDirectoryAndLoaderOwnership(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix symbolic links")
	}
	t.Run("redirected private completions", func(t *testing.T) {
		t.Parallel()
		h, a := setupShellTestHost(t, []string{"zsh"})
		outside := t.TempDir()
		path := filepath.Join(outside, "_leapmux")
		require.NoError(t, os.WriteFile(path, []byte("mine"), 0o600))
		require.NoError(t, os.MkdirAll(managedShellDir(a), 0o700))
		require.NoError(t, os.Symlink(outside, filepath.Join(managedShellDir(a), "completions")))
		for _, enabled := range []bool{true, false} {
			res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &enabled, Force: true})
			require.NoError(t, err)
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "mine", string(raw))
			assert.True(t, res.ApplyError != "" || len(res.Warnings) > 0 || len(res.Status.Terminal.Notes) > 0)
		}
	})
	t.Run("untracked Elvish imports", func(t *testing.T) {
		t.Parallel()
		h, a := setupShellTestHost(t, []string{"elvish"})
		folder := filepath.Join(a.Home, ".config", "elvish")
		require.NoError(t, os.MkdirAll(filepath.Join(folder, "lib"), 0o700))
		path := filepath.Join(folder, "rc.elv")
		original := []byte("use leapmux\nuse leapmux\n")
		require.NoError(t, os.WriteFile(path, original, 0o600))
		for _, enabled := range []bool{true, false} {
			_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &enabled})
			require.NoError(t, err)
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, original, raw)
		}
	})
	t.Run("previous installation", func(t *testing.T) {
		t.Parallel()
		h, a := setupShellTestHost(t, []string{"elvish"})
		folder := filepath.Join(a.Home, ".config", "elvish")
		require.NoError(t, os.MkdirAll(filepath.Join(folder, "lib"), 0o700))
		path := filepath.Join(folder, "rc.elv")
		original := []byte(managedLineComment + "\nuse leapmux\n")
		require.NoError(t, os.WriteFile(path, original, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(folder, "lib", "leapmux.elv"), []byte("other installation"), 0o600))
		off := false
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, original, raw)
	})
}

func TestShellOffKeepsBlockedProfileRecords(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix profile fixtures")
	}
	for _, testCase := range []struct {
		name  string
		block func(*testing.T, string, []byte)
	}{
		{
			name: "symbolic link",
			block: func(t *testing.T, path string, original []byte) {
				linked := path + ".original"
				require.NoError(t, os.Rename(path, linked))
				require.NoError(t, os.Symlink(linked, path))
			},
		},
		{
			name: "unsupported encoding",
			block: func(t *testing.T, path string, original []byte) {
				require.NoError(t, os.WriteFile(path, append([]byte{0xff, 0x00, 0xfe}, original...), 0o600))
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			h, a := setupShellTestHost(t, []string{"zsh", "bash"})
			zsh := filepath.Join(a.Home, ".zshrc")
			bash := filepath.Join(a.Home, ".bashrc")
			unrelated := filepath.Join(a.Home, ".config", "elvish", "rc.elv")
			require.NoError(t, os.MkdirAll(filepath.Dir(unrelated), 0o700))
			require.NoError(t, os.WriteFile(unrelated, []byte{0xff}, 0o600))
			on, off := true, false
			enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
			require.NoError(t, err)
			require.Empty(t, enabled.ApplyError)
			original, err := os.ReadFile(zsh)
			require.NoError(t, err)
			testCase.block(t, zsh, original)
			blocked, err := os.ReadFile(zsh)
			require.NoError(t, err)

			result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
			require.NoError(t, err)
			assert.Contains(t, result.ApplyError, "leapmux setup terminal --off --yes")
			require.Len(t, result.Warnings, 1)
			assert.Contains(t, result.Warnings[0], zsh)
			after, err := os.ReadFile(zsh)
			require.NoError(t, err)
			assert.Equal(t, blocked, after)
			sibling, err := os.ReadFile(bash)
			require.NoError(t, err)
			assert.NotContains(t, string(sibling), managedLineComment)
			state, err := readAccountState(a)
			require.NoError(t, err)
			assert.False(t, state.TerminalEnabled)
			assert.Equal(t, ShellRecord{Shell: "zsh", ProfilePath: zsh, LineAdded: true}, state.Shells[canonicalProfileKey(zsh)])
			assert.NotContains(t, state.Shells, canonicalProfileKey(bash))
		})
	}
}

func TestElvishOffRetriesRecordedReadOnlyImport(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix chmod 0444 test")
	}
	h, a := setupShellTestHost(t, []string{"elvish", "zsh"})
	on, off := true, false
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	config, _ := configDirectories(a, h.cfg.Getenv)
	dir := filepath.Join(config, "elvish")
	rc := filepath.Join(dir, "rc.elv")
	loader := filepath.Join(dir, "lib", "leapmux.elv")
	// Removing only the managed comment leaves the saved record as the ownership proof.
	require.NoError(t, os.WriteFile(rc, []byte("use leapmux\n"), 0o600))
	require.NoError(t, os.Chmod(rc, 0o444))
	t.Cleanup(func() { _ = os.Chmod(rc, 0o600) })

	first, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.Contains(t, first.ApplyError, "leapmux setup terminal --off --yes")
	require.Len(t, first.Warnings, 1)
	assert.Contains(t, first.Warnings[0], rc)
	assert.FileExists(t, loader)
	assert.NoFileExists(t, initScriptPath(a, pb.SetupShell_SETUP_SHELL_ELVISH))
	assert.NoFileExists(t, initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH))
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.False(t, state.TerminalEnabled)
	assert.True(t, state.Shells[canonicalProfileKey(rc)].LineAdded)

	require.NoError(t, os.Chmod(rc, 0o600))
	retry, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.Empty(t, retry.ApplyError)
	assert.Empty(t, retry.Warnings)
	assert.NoFileExists(t, loader)
	after, err := os.ReadFile(rc)
	require.NoError(t, err)
	assert.Empty(t, after)
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.False(t, state.TerminalEnabled)
	assert.Empty(t, state.Shells)
}

func TestBashOffCleansLoginProfileThatNowSourcesBashrc(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix Bash login profile")
	}
	h, a := setupShellTestHost(t, []string{"bash"})
	on, off := true, false
	profile := filepath.Join(a.Home, ".bash_profile")
	original := "export LOGIN=1\n"
	source := ". ~/.bashrc\n"
	require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	raw, err := os.ReadFile(profile)
	require.NoError(t, err)
	require.Contains(t, string(raw), managedLineComment)
	require.NoError(t, os.WriteFile(profile, append(raw, source...), 0o600))

	disabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.Empty(t, disabled.ApplyError)
	after, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, original+source, string(after))
}

func TestFishLoadersInWriteSearchOnlyDirectories(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions for an unprivileged account")
	}
	for _, tc := range []struct {
		dir      string
		pathLoad bool
	}{
		{dir: "completions"},
		{dir: "conf.d", pathLoad: true},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			t.Parallel()
			h, a := setupShellTestHost(t, []string{"fish"})
			testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.CurrentIdentity(), "complete -c leapmux -f -a repair-candidate\n")
			config := filepath.Join(a.Home, ".config")
			dir := filepath.Join(config, "fish", tc.dir)
			require.NoError(t, os.MkdirAll(dir, 0o700))
			loader := filepath.Join(dir, "leapmux.fish")
			init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH)
			on, off := true, false

			if tc.pathLoad {
				enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
				require.NoError(t, err)
				require.Empty(t, enabled.ApplyError)
				require.True(t, enabled.Status.Terminal.Shells[0].Configured)
				if fish, err := exec.LookPath("fish"); err == nil {
					assert.Equal(t, filepath.Join(userCommandDir(a), "lmx"), runNativeFish(t, fish, a, "command -s lmx"))
				}
			}
			require.NoError(t, os.Chmod(dir, 0o300))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

			result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
			require.NoError(t, err)
			require.Len(t, result.Status.Terminal.Shells, 1)
			if tc.pathLoad {
				assert.NotEmpty(t, result.ApplyError)
				require.Len(t, result.Warnings, 1)
				assert.Contains(t, result.Warnings[0], dir)
				assert.Contains(t, result.Warnings[0], "read")
				assert.False(t, result.Status.Terminal.Shells[0].Configured)
				require.Len(t, result.Status.Terminal.Notes, 1)
				assert.Equal(t, dir, result.Status.Terminal.Notes[0].Path)
				if fish, err := exec.LookPath("fish"); err == nil {
					assert.Empty(t, runNativeFish(t, fish, a, "command -s lmx; true"))
				}
			} else {
				assert.Empty(t, result.ApplyError)
				assert.Empty(t, result.Warnings)
				assert.Empty(t, result.Status.Terminal.Notes)
				assert.True(t, result.Status.Terminal.Shells[0].Configured)
				assert.Contains(t, setupChangePaths(result), loader)
				if fish, err := exec.LookPath("fish"); err == nil {
					assert.Contains(t, runNativeFish(t, fish, a, "complete -C 'leapmux repair-'"), "repair-candidate")
				}
				again, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
				require.NoError(t, err)
				assert.Empty(t, again.ApplyError)
				assert.Empty(t, again.Changes)
				assert.True(t, again.Status.Terminal.Shells[0].Configured)
			}
			assert.FileExists(t, loader)
			assert.FileExists(t, init)
			disabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
			require.NoError(t, err)
			assert.Empty(t, disabled.ApplyError)
			assert.Contains(t, setupChangePaths(disabled), loader)
			assert.NoFileExists(t, loader)
			assert.NoFileExists(t, init)

			if tc.pathLoad {
				blocked, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
				require.NoError(t, err)
				assert.NotEmpty(t, blocked.ApplyError)
				assert.False(t, blocked.Status.Terminal.Shells[0].Configured)
				assert.NoFileExists(t, loader)
				assert.NoFileExists(t, init)
				assert.FileExists(t, filepath.Join(config, "fish", "completions", "leapmux.fish"))
			}
		})
	}
}

func runNativeFish(t *testing.T, fish string, a Account, script string) string {
	t.Helper()
	cmd := exec.CommandContext(testutil.WallClockContext(t), fish, "-c", script)
	cmd.Env = []string{"HOME=" + a.Home, "XDG_CONFIG_HOME=" + filepath.Join(a.Home, ".config"), "PATH=/bin:/usr/bin"}
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	return strings.TrimSpace(string(output))
}

func setupChangePaths(result *pb.SetDevtoolsResponse) []string {
	var paths []string
	for _, change := range result.Changes {
		paths = append(paths, change.Paths...)
	}
	return paths
}

func TestFishSetupContinuesAfterBlockedCompletion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix Fish fixture")
	}
	h, a := setupShellTestHost(t, []string{"fish"})
	config := filepath.Join(a.Home, ".config", "fish")
	payload := filepath.Join(managedShellDir(a), "completions", "leapmux.fish")
	require.NoError(t, os.MkdirAll(payload, 0o700))
	blocked := filepath.Join(config, "completions", "leapmux.fish")
	sibling := filepath.Join(config, "completions", "lmx.fish")
	pathLoader := filepath.Join(config, "conf.d", "leapmux.fish")
	on := true
	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.NotEmpty(t, result.ApplyError)
	require.Len(t, result.Warnings, 1)
	assert.Contains(t, result.Warnings[0], payload)
	assert.DirExists(t, payload)
	assert.NoFileExists(t, blocked)
	paths := setupChangePaths(result)
	assert.NotContains(t, paths, blocked)
	for _, path := range []string{sibling, pathLoader, initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH)} {
		assert.FileExists(t, path)
		assert.Contains(t, paths, path)
	}
}

func TestNuOffRecreatesMissingStubForSurvivingImport(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix chmod 0444 test")
	}
	h, a := setupShellTestHost(t, []string{"nu"})
	on, off := true, false
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	target := resolveStaticShellProfile(a, h.cfg.Getenv, "nu", runtime.GOOS)[0]
	require.NoError(t, os.Chmod(target.profilePath, 0o444))
	t.Cleanup(func() { _ = os.Chmod(target.profilePath, 0o600) })
	init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_NUSHELL)
	require.NoError(t, os.RemoveAll(managedShellDir(a)))

	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.Contains(t, setupChangePaths(result), init)
	stub, err := os.ReadFile(init)
	require.NoError(t, err)
	assert.Empty(t, stub)
	if nu, err := exec.LookPath("nu"); err == nil {
		cmd := exec.CommandContext(testutil.WallClockContext(t), nu, "--no-config-file", "-c", "source "+quoteNuPath(target.profilePath))
		cmd.Env = []string{"HOME=" + a.Home, "PATH=/bin:/usr/bin"}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
	}
}

func TestElvishOffKeepsLoaderForRelativeImport(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix Elvish fixture")
	}
	h, a := setupShellTestHost(t, []string{"elvish"})
	on, off := true, false
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	profile := filepath.Join(a.Home, ".config", "elvish", "rc.elv")
	loader := filepath.Join(filepath.Dir(profile), "lib", "leapmux.elv")
	raw, err := os.ReadFile(profile)
	require.NoError(t, err)
	edited := "use \"./lib/leapmux\" local\n"
	require.NoError(t, os.WriteFile(profile, append(raw, edited...), 0o600))

	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.Empty(t, result.ApplyError)
	remaining, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, edited, string(remaining))
	init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ELVISH)
	assert.NoFileExists(t, init)
	currentLoader, err := os.ReadFile(loader)
	require.NoError(t, err)
	assert.Equal(t, shellLoader(pb.SetupShell_SETUP_SHELL_ELVISH, init), currentLoader)
	if elvish, err := exec.LookPath("elvish"); err == nil {
		cmd := exec.CommandContext(testutil.WallClockContext(t), elvish, profile)
		cmd.Env = []string{"HOME=" + a.Home, "PATH=/bin:/usr/bin"}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
	}
}

func TestShellBlockedLoaderKeepsVersionUntilStartupCanRefresh(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix Elvish fixture")
	}
	h, a := setupShellTestHost(t, []string{"elvish"})
	on := true
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ELVISH)
	original, err := os.ReadFile(init)
	require.NoError(t, err)
	loader := filepath.Join(a.Home, ".config", "elvish", "lib", "leapmux.elv")
	require.NoError(t, os.WriteFile(loader, []byte("# foreign contents\n"), 0o600))
	state, err := readAccountState(a)
	require.NoError(t, err)
	state.LastVersion = "older-build"
	require.NoError(t, saveAccountState(a, state))
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.CurrentIdentity(), "# new completion\n")

	result, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Len(t, result.Warnings, 1)
	assert.Contains(t, result.Warnings[0], loader)
	assert.Error(t, h.RefreshOnStartup(t.Context()))
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, "older-build", state.LastVersion)
	beforeRetry, err := os.ReadFile(init)
	require.NoError(t, err)
	assert.Equal(t, original, beforeRetry)

	require.NoError(t, os.WriteFile(loader, shellLoader(pb.SetupShell_SETUP_SHELL_ELVISH, init), 0o600))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	afterRetry, err := os.ReadFile(init)
	require.NoError(t, err)
	assert.Contains(t, string(afterRetry), "# new completion")
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, version.CurrentIdentity().String(), state.LastVersion)
}

func TestNuOffKeepsStubForRelativeSource(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix Nushell fixture")
	}
	for _, spelling := range []string{"profile", "home", "raw", "escaped"} {
		t.Run(spelling, func(t *testing.T) {
			t.Parallel()
			h, a := setupShellTestHost(t, []string{"nu"})
			on, off := true, false
			enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
			require.NoError(t, err)
			require.Empty(t, enabled.ApplyError)
			profile := resolveStaticShellProfile(a, h.cfg.Getenv, "nu", runtime.GOOS)[0].profilePath
			init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_NUSHELL)
			relative, err := filepath.Rel(filepath.Dir(profile), init)
			require.NoError(t, err)
			homeRelative, err := filepath.Rel(a.Home, init)
			require.NoError(t, err)
			expr := "'" + relative + "'"
			switch spelling {
			case "home":
				expr = "'~/" + homeRelative + "'"
			case "raw":
				expr = "r##'" + relative + "'##"
			case "escaped":
				expr = strings.Replace(quoteNuPath(relative), "init.nu", `\u{69}nit.nu`, 1)
			}
			edited := "source " + expr + " # keep this source\n"
			require.NoError(t, os.WriteFile(profile, []byte(edited), 0o600))
			runProfile := func(want string) {
				t.Helper()
				if nu, err := exec.LookPath("nu"); err == nil {
					cmd := exec.CommandContext(testutil.WallClockContext(t), nu, "--no-config-file", "-c",
						"source "+quoteNuPath(profile)+"; print ($env.PATH | first)")
					cmd.Env = []string{"HOME=" + a.Home, "PATH=/bin:/usr/bin"}
					output, err := cmd.CombinedOutput()
					require.NoError(t, err, "%s", output)
					assert.Equal(t, want, strings.TrimSpace(string(output)))
				}
			}
			runProfile(userCommandDir(a))

			disabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
			require.NoError(t, err)
			assert.Empty(t, disabled.ApplyError)
			remaining, err := os.ReadFile(profile)
			require.NoError(t, err)
			assert.Equal(t, edited, string(remaining))
			stub, err := os.ReadFile(init)
			assert.NoError(t, err)
			assert.Empty(t, stub)
			runProfile("/bin")
		})
	}
}

func TestTerminalEnableReportsBlockedProfileAndContinues(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix profile fixtures")
	}
	h, a := setupShellTestHost(t, []string{"zsh", "bash"})
	profile := filepath.Join(a.Home, ".zshrc")
	original := []byte("# keep my startup file\n")
	require.NoError(t, os.WriteFile(profile, original, 0o444))
	on := true
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Empty(t, enabled.ApplyError)
	assert.False(t, enabled.TerminalConfigured)
	if assert.Len(t, enabled.Warnings, 1) {
		assert.Contains(t, enabled.Warnings[0], profile)
	}
	assert.Contains(t, setupChangePaths(enabled), filepath.Join(a.Home, ".bashrc"))
	after, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, original, after)
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.True(t, state.TerminalEnabled)
	assert.True(t, state.SuggestionClaimed)
	assert.Empty(t, state.LastVersion)
	assert.NotContains(t, state.Shells, canonicalProfileKey(profile))
	assert.True(t, state.Shells[canonicalProfileKey(filepath.Join(a.Home, ".bashrc"))].LineAdded)
	var manualFound bool
	for _, note := range enabled.GetStatus().GetTerminal().GetNotes() {
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL && note.GetPath() == profile {
			manualFound = true
			assert.NotEmpty(t, note.GetManualLine())
		}
	}
	assert.True(t, manualFound, "expected PROFILE_MANUAL note for read-only profile")
}

func TestStartupIgnoresForeignLoaderForNeverConfiguredFish(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell fixtures")
	}
	h, a := setupShellTestHost(t, []string{"zsh"})
	on := true
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	h.cfg.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"zsh", "fish"}}
	}
	loader := filepath.Join(a.Home, ".config", "fish", "conf.d", "leapmux.fish")
	require.NoError(t, os.MkdirAll(filepath.Dir(loader), 0o700))
	custom := []byte("# my custom Fish file\n")
	require.NoError(t, os.WriteFile(loader, custom, 0o600))
	state, err := readAccountState(a)
	require.NoError(t, err)
	state.LastVersion = "old-build"
	require.NoError(t, saveAccountState(a, state))
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.CurrentIdentity(), "# refreshed completion\n")

	assert.NoError(t, h.RefreshOnStartup(t.Context()))
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, version.CurrentIdentity().String(), state.LastVersion)
	assert.NoFileExists(t, initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH))
	after, err := os.ReadFile(loader)
	require.NoError(t, err)
	assert.Equal(t, custom, after)
	completion, err := os.ReadFile(filepath.Join(managedShellDir(a), "completions", "_leapmux"))
	require.NoError(t, err)
	assert.Contains(t, string(completion), "# refreshed completion")

	init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH)
	explicit, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.NotEmpty(t, explicit.ApplyError)
	assert.NoFileExists(t, init)

	require.NoError(t, os.WriteFile(loader, shellLoader(pb.SetupShell_SETUP_SHELL_FISH, init), 0o600))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.FileExists(t, init)

	require.NoError(t, os.WriteFile(loader, custom, 0o600))
	state, err = readAccountState(a)
	require.NoError(t, err)
	state.LastVersion = "old-build"
	require.NoError(t, saveAccountState(a, state))
	assert.Error(t, h.RefreshOnStartup(t.Context()))
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, "old-build", state.LastVersion)
}

func TestShellHealthRequiresReadablePrivateInit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix file permissions for an unprivileged account")
	}
	h, a := setupShellTestHost(t, []string{"zsh"})
	on := true
	enabled, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, enabled.ApplyError)
	require.True(t, enabled.Status.Terminal.Shells[0].Configured)
	zsh, nativeErr := exec.LookPath("zsh")
	runZsh := func() (string, error) {
		t.Helper()
		// Skip host /etc/zsh/* so system compinit without -i does not abort on
		// stderr when stdin has no terminal; the test verifies $ZDOTDIR/.zshrc
		// and LeapMux's init.zsh.
		cmd := exec.CommandContext(testutil.WallClockContext(t), zsh, "--no-globalrcs", "-ic", "command -v lmx")
		cmd.Env = []string{"HOME=" + a.Home, "ZDOTDIR=" + a.Home, "PATH=/bin:/usr/bin"}
		output, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(output)), err
	}
	if nativeErr == nil {
		output, err := runZsh()
		require.NoError(t, err, "%s", output)
		assert.Equal(t, filepath.Join(userCommandDir(a), "lmx"), output)
	}

	init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, os.Chmod(init, 0o000))
	t.Cleanup(func() { _ = os.Chmod(init, 0o600) })
	if nativeErr == nil {
		output, err := runZsh()
		require.Error(t, err)
		assert.Contains(t, output, "permission denied")
	}

	unhealthy, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	assert.False(t, unhealthy.Status.Terminal.Shells[0].Configured)
	require.Len(t, unhealthy.Status.Terminal.Notes, 1)
	note := unhealthy.Status.Terminal.Notes[0]
	assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_SHELL_INCOMPLETE, note.Kind)
	require.True(t, note.CanResolve)
	fixed, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{note.Id}})
	require.NoError(t, err)
	assert.Empty(t, fixed.ApplyError)
	assert.Empty(t, fixed.Status.Terminal.Notes)
	assert.True(t, fixed.Status.Terminal.Shells[0].Configured)
	if nativeErr == nil {
		output, err := runZsh()
		require.NoError(t, err, "%s", output)
		assert.Equal(t, filepath.Join(userCommandDir(a), "lmx"), output)
	}
}

func TestNuOffDistinguishesOtherInstallations(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	profile := filepath.Join(home, ".config", "nushell", "config.nu")
	init := filepath.Join(home, ".local", "share", "leapmux", "shell", "init.nu")
	for _, line := range []string{
		"source '~/other/leapmux/shell/init.nu'",
		"source-env r##'~/other installation/leapmux/shell/init.nu'##",
		"source ../other/init.nu",
	} {
		assert.False(t, nushellSourcesCurrentInit(line, profile, init, home, true), line)
	}
	const unknown = `source "dir/\u{69}nit.nu"`
	assert.True(t, nushellSourcesCurrentInit(unknown, profile, init, home, true))
	assert.False(t, nushellSourcesCurrentInit(unknown, profile, init, home, false))
}

func TestShellDeepReviewRegressions(t *testing.T) {
	t.Parallel()

	t.Run("SCAN-1 turn off cleans previously recorded profile after XDG_CONFIG_HOME changes", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix XDG_CONFIG_HOME fixture")
		}
		h, a := setupShellTestHost(t, []string{"nu"})
		cfg1 := filepath.Join(a.Home, "cfg1")
		cfg2 := filepath.Join(a.Home, "cfg2")
		currentCfg := cfg1
		h.cfg.Getenv = func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return currentCfg
			}
			return ""
		}
		on, off := true, false
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		oldProfile := filepath.Join(cfg1, "nushell", "config.nu")
		require.FileExists(t, oldProfile)

		// Change XDG_CONFIG_HOME before turning Terminal off.
		currentCfg = cfg2
		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		raw, err := os.ReadFile(oldProfile)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "init.nu")
	})

	t.Run("SCAN-6 Elvish loader conflict clears ManualLine", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix Elvish fixture")
		}
		h, a := setupShellTestHost(t, []string{"elvish"})
		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		loader := filepath.Join(a.Home, ".config", "elvish", "lib", "leapmux.elv")
		require.NoError(t, os.WriteFile(loader, []byte("custom loader\n"), 0o600))

		get, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		var found *pb.SetupNote
		for _, n := range get.Status.Terminal.Notes {
			if n.Path == loader {
				found = n
			}
		}
		require.NotNil(t, found)
		assert.Empty(t, found.ManualLine)
	})

	t.Run("REMOVALS-3 pre-existing managed line is recorded so later removal is opt-out", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix zsh fixture")
		}
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		zshrc := filepath.Join(a.Home, ".zshrc")
		init := initScriptPath(a, pb.SetupShell_SETUP_SHELL_ZSH)
		line := includeLineFor(pb.SetupShell_SETUP_SHELL_ZSH, a.Home, init)
		require.NoError(t, os.WriteFile(zshrc, []byte(line+"\n"), 0o600))

		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)

		// User removes the line after Terminal was enabled.
		require.NoError(t, os.WriteFile(zshrc, []byte("# opted out\n"), 0o600))
		get, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, get.Status.Terminal.Notes, 1)
		assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED, get.Status.Terminal.Notes[0].Kind)
	})

	t.Run("REMOVALS-9 Fish removes redundant conf.d loader when binDir enters PATH", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix Fish fixture")
		}
		h, a := setupShellTestHost(t, []string{"fish"})
		pathEnv := ""
		h.cfg.Getenv = func(key string) string {
			if key == "PATH" {
				return pathEnv
			}
			return ""
		}
		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		confD := filepath.Join(a.Home, ".config", "fish", "conf.d", "leapmux.fish")
		initFish := initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH)
		require.FileExists(t, confD)
		require.FileExists(t, initFish)

		// User adds binDir to PATH and re-runs setup.
		pathEnv = userCommandDir(a)
		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		assert.NoFileExists(t, confD)
		assert.NoFileExists(t, initFish)
	})

	t.Run("TRAPS-1 Nushell dynamic source expressions keep init stub", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		profile := filepath.Join(home, ".config", "nushell", "config.nu")
		init := filepath.Join(home, ".local", "share", "leapmux", "shell", "init.nu")
		for _, line := range []string{
			`source ($env.HOME | path join ".local/share/leapmux/shell/init.nu")`,
			`source $leapmux_init`,
		} {
			assert.True(t, nushellSourcesCurrentInit(line, profile, init, home, true), line)
			assert.False(t, nushellSourcesCurrentInit(line, profile, init, home, false), line)
		}
	})

	t.Run("TRAPS-2 Elvish compound quoted paths and escapes keep loader", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		profile := filepath.Join(home, ".config", "elvish", "rc.elv")
		loader := filepath.Join(home, ".config", "elvish", "lib", "leapmux.elv")
		for _, line := range []string{
			`use ./lib/'leapmux'`,
			`use "leap\x{6d}ux"`,
		} {
			assert.True(t, elvishUsesCurrentLoader(line, profile, loader), line)
		}
	})

	t.Run("REMOVALS-1 non-UTF-8 profile enables Terminal with PROFILE_MANUAL warning", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix profile fixture")
		}
		h, a := setupShellTestHost(t, []string{"zsh", "bash"})
		profile := filepath.Join(a.Home, ".zshrc")
		invalidUTF8 := []byte{0x80, 0xfe, 0xff, '\n'}
		require.NoError(t, os.WriteFile(profile, invalidUTF8, 0o600))
		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Empty(t, res.ApplyError)
		require.Len(t, res.Warnings, 1)
		assert.Contains(t, res.Warnings[0], profile)
		after, err := os.ReadFile(profile)
		require.NoError(t, err)
		assert.Equal(t, invalidUTF8, after)
		state, err := readAccountState(a)
		require.NoError(t, err)
		assert.True(t, state.TerminalEnabled)
		var manualFound bool
		for _, note := range res.GetStatus().GetTerminal().GetNotes() {
			if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL && note.GetPath() == profile {
				manualFound = true
				assert.NotEmpty(t, note.GetManualLine())
			}
		}
		assert.True(t, manualFound, "expected PROFILE_MANUAL note for non-UTF-8 profile")
	})

	t.Run("REMOVALS-1 unexpected profile read error still returns ApplyError", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix oversized/unreadable profile test")
		}
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		profile := filepath.Join(a.Home, ".zshrc")
		// Exceed maxProfileBytes so readProfileNoFollow returns a real read error regardless of UID.
		require.NoError(t, os.WriteFile(profile, bytes.Repeat([]byte("a"), maxProfileBytes+1), 0o644))
		on := true
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.NotEmpty(t, res.ApplyError)
		state, err := readAccountState(a)
		require.NoError(t, err)
		assert.False(t, state.TerminalEnabled)
	})

	t.Run("ALTITUDE-8 os.Root allows symlinked DataRoot, rejects symlinked shell dir, and keeps Get read-only", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Unix symlink test")
		}
		h, a := setupShellTestHost(t, []string{"/bin/zsh"})
		// Read-only Get must not create a missing DataRoot.
		require.NoDirExists(t, a.DataRoot)
		_, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		assert.NoDirExists(t, a.DataRoot)

		// Symlinked DataRoot is allowed.
		realData := filepath.Join(a.Home, "real-data")
		require.NoError(t, os.MkdirAll(realData, 0o755))
		require.NoError(t, os.MkdirAll(filepath.Dir(a.DataRoot), 0o755))
		require.NoError(t, os.Symlink(realData, a.DataRoot))
		on, off := true, false
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Empty(t, res.ApplyError)
		assert.FileExists(t, filepath.Join(realData, "shell", "init.zsh"))

		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		assert.Empty(t, res.ApplyError)
		assert.NoFileExists(t, filepath.Join(realData, "shell", "init.zsh"))

		// Symlinked shell dir inside DataRoot is rejected.
		outside := filepath.Join(a.Home, "outside-shell")
		require.NoError(t, os.MkdirAll(outside, 0o755))
		require.NoError(t, os.Symlink(outside, filepath.Join(realData, "shell")))
		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.NotEmpty(t, res.ApplyError)
		assert.NoFileExists(t, filepath.Join(outside, "init.zsh"))
	})
}
