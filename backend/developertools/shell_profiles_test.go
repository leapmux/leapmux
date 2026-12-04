package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInspectUsesInstalledEditionsAndDestinationOverrides(t *testing.T) {
	h, a := newTestHost(t)
	config := filepath.Join(a.Home, "config with spaces")
	h.config.Getenv = func(key string) string {
		if key == "ZDOTDIR" || key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
	paths := []string{"zsh", "fish", "nu", "pwsh", "powershell", "tcsh"}
	for i, name := range paths {
		paths[i] = filepath.Join(a.Home, name)
	}
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: paths, Default: paths[0]} }
	r, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, r.InstalledShells, 5)
	assert.Equal(t, []string{paths[5]}, r.OtherDetectedShells)
	zsh := r.InstalledShells[0]
	assert.True(t, zsh.ProfileResolved)
	assert.True(t, zsh.IsDefault)
	assert.Equal(t, filepath.Join(config, ".zshrc"), zsh.InteractiveProfile)
	for _, profile := range r.InstalledShells[2:] {
		assert.False(t, profile.ProfileResolved)
		assert.Empty(t, profile.InteractiveProfile)
	}
	assert.NotEqual(t, r.InstalledShells[3].ProfileId, r.InstalledShells[4].ProfileId)
	p := resolveShellProfile(a, h.config.Getenv, paths[2], "")
	binding := &leapmuxv1.SetupInteractiveProfile{AbsolutePath: filepath.Join(a.Home, "custom", "config.nu")}
	p.useConfirmedProfile(binding)
	assert.Equal(t, filepath.Dir(binding.AbsolutePath), p.scriptDir)
	assert.True(t, p.installation.ProfileResolved)
}

func TestConfirmCustomProfileRequiresTheSamePhysicalParent(t *testing.T) {
	h, a := newTestHost(t)
	nu := filepath.Join(a.Home, "nu")
	testutil.WriteExecutable(t, nu, "fixture")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{nu, filepath.Join(a.Home, "bash")}}
	}
	dir := filepath.Join(a.Home, "config")
	require.NoError(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "interactive.nu")
	review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
	require.NoError(t, err)
	require.NoError(t, h.ConfirmProfile(t.Context(), review))
	assert.NoFileExists(t, path)
	r, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, r.InstalledShells, 2)
	assert.True(t, r.InstalledShells[0].ProfileResolved)
	assert.Equal(t, path, r.InstalledShells[0].InteractiveProfile)
	assert.NotEqual(t, path, r.InstalledShells[1].InteractiveProfile)
	state, err := readAccountState(a)
	require.NoError(t, err)
	require.Len(t, state.ConfirmedProfiles, 1)
	assert.Equal(t, review.ProfileID, state.ConfirmedProfiles[0].ProfileId)
	assert.Equal(t, leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, state.ConfirmedProfiles[0].Shell)
	require.NoError(t, os.Rename(dir, dir+".old"))
	require.NoError(t, os.Mkdir(dir, 0o700))
	r, err = h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.False(t, r.InstalledShells[0].ProfileResolved)
	assert.ErrorIs(t, h.ConfirmProfile(t.Context(), review), ErrReviewChanged)
}

func TestBashDiscoveryReviewsTheEffectiveLoginFile(t *testing.T) {
	h, a := newTestHost(t)
	shell := filepath.Join(a.Home, "bash")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
	}
	login := filepath.Join(a.Home, ".bash_login")
	require.NoError(t, os.WriteFile(login, []byte("export LANG=C\n"), 0o600))
	r, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	var found bool
	for _, p := range r.InstalledShells {
		if p.ProfileScope == "login" {
			found = true
			assert.Equal(t, login, p.InteractiveProfile)
		}
	}
	assert.True(t, found, "a login Bash reads .bash_login before .profile")
	require.NoError(t, os.WriteFile(login, []byte(". \"$HOME/.bashrc\"\n"), 0o600))
	r, err = h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for _, p := range r.InstalledShells {
		if p.ProfileScope == "login" {
			assert.Equal(t, filepath.Join(a.Home, ".bashrc"), p.InteractiveProfile)
		}
	}
}

func TestConfirmationRejectsAParentReplacedAfterRevalidation(t *testing.T) {
	h, a := newTestHost(t)
	nu := filepath.Join(a.Home, "nu")
	testutil.WriteExecutable(t, nu, "fixture")
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{nu}} }
	dir := filepath.Join(a.Home, "config")
	require.NoError(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "interactive.nu")
	review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
	require.NoError(t, err)
	h.afterProfileReview = func(string) {
		require.NoError(t, os.Rename(dir, dir+".old"))
		require.NoError(t, os.Mkdir(dir, 0o700))
	}
	require.ErrorIs(t, h.ConfirmProfile(t.Context(), review), ErrReviewChanged)
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, state.GetConfirmedProfiles())
}

func TestRuntimeProfileEvidenceSeparatesDefaultsFromAmbiguousNuInvocations(t *testing.T) {
	h, a := newTestHost(t)
	nu := filepath.Join(a.Home, commandFilename("nu"))
	pwsh := filepath.Join(a.Home, commandFilename("pwsh"))
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{nu, pwsh}, Default: nu}
	}
	nuConfig := filepath.Join(a.Home, "Nushell Config", "config.nu")
	pwshProfile := filepath.Join(a.Home, "Redirected Documents", "PowerShell", "profile.ps1")
	h.probeProfile = func(_ context.Context, _ Account, probe *shelldiscoveryProfileProbe) string {
		t.Helper()
		if probe.executable == nu {
			assert.Contains(t, probe.args, "--no-config-file")
			return nuConfig
		}
		assert.Equal(t, pwsh, probe.executable)
		assert.Contains(t, probe.args, "-NoProfile")
		assert.Contains(t, probe.args, "-NonInteractive")
		return pwshProfile
	}
	scan, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, scan.InstalledShells, 2)
	assert.False(t, scan.InstalledShells[0].ProfileResolved)
	assert.True(t, scan.InstalledShells[1].ProfileResolved)
	assert.Equal(t, pwshProfile, scan.InstalledShells[1].InteractiveProfile)
	for _, option := range scan.Options {
		if option.GetKey().GetCompletion() == leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL {
			assert.Equal(t, []string{filepath.Join(filepath.Dir(nuConfig), "leapmux-completion.nu")}, option.ResolvedPaths)
		}
	}
	a.LoginShell = nu
	h.config.Account = func(context.Context) (Account, error) { return a, nil }
	scan, err = h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.True(t, scan.InstalledShells[0].ProfileResolved)
	assert.Equal(t, nuConfig, scan.InstalledShells[0].InteractiveProfile)
}

func TestBashLoginProfileStaysResolvedAfterApplyingItsLoader(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	login := filepath.Join(a.Home, ".bash_profile")
	require.NoError(t, os.WriteFile(login, []byte("export LANG=C\n"), 0o600))
	req, _ := reviewedRequest(t, h, completionIntent(a))
	_, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	bytes, err := os.ReadFile(login)
	require.NoError(t, err)
	require.Contains(t, string(bytes), profileBegin)
	require.NoError(t, os.WriteFile(login, append(bytes, []byte("export KEEP_SETTING=second\n")...), 0o600))
	inspect, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for _, p := range inspect.InstalledShells {
		if p.ProfileScope == bashLoginProfileScope {
			assert.True(t, p.ProfileResolved)
			assert.Equal(t, login, p.InteractiveProfile)
			return
		}
	}
	t.Fatal("login profile is missing from the shell inventory")
}

func TestBashLoginUsesInteractiveLoaderWhenDotProfileSourcesBashrc(t *testing.T) {
	h, a := newTestHost(t)
	require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".profile"), []byte(". \"$HOME/.bashrc\"\n"), 0o600))
	bash := filepath.Join(a.Home, "bash")
	interactive := resolveShellProfile(a, h.config.Getenv, bash, bash)
	login, ok := bashLoginScope(a, interactive)
	require.True(t, ok)
	assert.True(t, login.installation.ProfileResolved)
	assert.Equal(t, interactive.installation.InteractiveProfile, login.installation.InteractiveProfile)
	assert.Equal(t, interactive.loader, login.loader)
}

func TestBashLoginAssignmentMustNotBypassReachabilityReview(t *testing.T) {
	h, a := newTestHost(t)
	t.Setenv("SHELLOPTS", "errexit")
	login := filepath.Join(a.Home, ".bash_profile")
	require.NoError(t, os.WriteFile(login, []byte("export SHELLOPTS=braceexpand\n. \"$HOME/.bashrc\"\n"), 0o600))
	bash := filepath.Join(a.Home, "bash")
	profile, ok := bashLoginScope(a, resolveShellProfile(a, h.config.Getenv, bash, bash))
	require.True(t, ok)
	assert.False(t, profile.installation.ProfileResolved)
	assert.Equal(t, login, profile.installation.InteractiveProfile)
}

func TestConfirmationRejectsALeafSubstitutionInTheSameParent(t *testing.T) {
	for _, existed := range []bool{false, true} {
		t.Run(map[bool]string{true: "replacement", false: "creation"}[existed], func(t *testing.T) {
			h, a := newTestHost(t)
			nu := filepath.Join(a.Home, commandFilename("nu"))
			testutil.WriteExecutable(t, nu, "fixture")
			h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{nu}} }
			path := filepath.Join(a.Home, "interactive.nu")
			if existed {
				require.NoError(t, os.WriteFile(path, []byte("# reviewed"), 0o600))
			}
			review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
			require.NoError(t, err)
			h.afterProfileReview = func(string) {
				if existed {
					require.NoError(t, os.Rename(path, path+".old"))
				}
				require.NoError(t, os.WriteFile(path, []byte("# external"), 0o600))
			}
			require.ErrorIs(t, h.ConfirmProfile(t.Context(), review), ErrReviewChanged)
			state, err := readAccountState(a)
			require.NoError(t, err)
			assert.Empty(t, state.GetConfirmedProfiles())
		})
	}
}

func TestInventoryRevalidatesConfirmedProfileIdentityAndProtection(t *testing.T) {
	h, a := newTestHost(t)
	nu := filepath.Join(a.Home, commandFilename("nu"))
	testutil.WriteExecutable(t, nu, "fixture")
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{nu}} }
	path := filepath.Join(a.Home, "interactive.nu")
	require.NoError(t, os.WriteFile(path, []byte("# original"), 0o600))
	confirm := func() {
		t.Helper()
		review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
		require.NoError(t, err)
		require.NoError(t, h.ConfirmProfile(t.Context(), review))
	}
	resolved := func() bool {
		t.Helper()
		inventory, err := h.Inspect(t.Context(), nil)
		require.NoError(t, err)
		return inventory.InstalledShells[0].ProfileResolved
	}
	confirm()
	assert.True(t, resolved())
	require.NoError(t, os.WriteFile(path, []byte("# changed in place"), 0o600))
	assert.True(t, resolved())
	require.NoError(t, os.Rename(path, path+".old"))
	require.NoError(t, os.WriteFile(path, []byte("# changed in place"), 0o600))
	assert.False(t, resolved())
	confirm()
	require.NoError(t, os.Chmod(path, 0o400))
	assert.False(t, resolved())
}

func TestApplyAdvancesAConfirmedProfileAfterItsManagedReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	for _, exists := range []bool{false, true} {
		t.Run(map[bool]string{false: "create", true: "replace"}[exists], func(t *testing.T) {
			h, a := fileTestHost(t)
			nu := filepath.Join(a.Home, "nu")
			testutil.WriteExecutable(t, nu, "fixture")
			h.config.Shells = func() shelldiscovery.Inventory {
				return shelldiscovery.Inventory{Paths: []string{nu}, Default: nu}
			}
			path := filepath.Join(a.Home, "interactive.nu")
			if exists {
				require.NoError(t, os.WriteFile(path, []byte("# existing startup file\n"), 0o600))
			}
			review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
			require.NoError(t, err)
			require.NoError(t, h.ConfirmProfile(t.Context(), review))
			req, _ := reviewedRequest(t, h, completionIntent(a))
			out, err := h.Apply(t.Context(), req)
			require.NoError(t, err)
			for _, item := range out.Receipt.Items {
				require.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome, "%s", item.Detail)
			}
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Contains(t, string(content), profileBegin)
			state, err := readAccountState(a)
			require.NoError(t, err)
			require.Len(t, state.ConfirmedProfiles, 1)
			assert.NotEqual(t, review.leafRevision, state.ConfirmedProfiles[0].LeafRevision)
			r, err := h.Inspect(t.Context(), nil)
			require.NoError(t, err)
			assert.True(t, r.InstalledShells[0].ProfileResolved)
			assert.Equal(t, path, r.InstalledShells[0].InteractiveProfile)

			require.NoError(t, os.Rename(path, path+".old"))
			require.NoError(t, os.WriteFile(path, content, 0o600))
			r, err = h.Inspect(t.Context(), nil)
			require.NoError(t, err)
			assert.False(t, r.InstalledShells[0].ProfileResolved)
		})
	}
}

func TestBashLoginUsesPlainAssignmentsButRequiresReviewAfterChangingHome(t *testing.T) {
	h, a := newTestHost(t)
	startup := filepath.Join(a.Home, ".bash_profile")
	bash := filepath.Join(a.Home, "bash")
	profile := resolveShellProfile(a, h.config.Getenv, bash, bash)
	for _, tc := range []struct {
		name, assignment string
		resolved         bool
	}{
		{"plain assignment", "export KEEP_SETTING=first", true},
		{"home assignment", "export HOME=/another/location", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(startup, []byte(tc.assignment+"\n. \"$HOME/.bashrc\"\n"), 0o600))
			login, ok := bashLoginScope(a, profile)
			require.True(t, ok)
			assert.Equal(t, tc.resolved, login.installation.ProfileResolved)
			if tc.resolved {
				assert.Equal(t, profile.installation.InteractiveProfile, login.installation.InteractiveProfile)
			} else {
				assert.Equal(t, startup, login.installation.InteractiveProfile)
			}
		})
	}
}

func TestBashWithAmbiguousLoginAllowsScriptOnlySetup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	login := filepath.Join(a.Home, ".bash_profile")
	original := []byte("if ready; then\n  . \"$HOME/.bashrc\"\nfi\n")
	require.NoError(t, os.WriteFile(login, original, 0o600))
	intent := completionIntent(a)
	preview, err := h.Preview(t.Context(), &leapmuxv1.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(preview.Changes, func(c *leapmuxv1.SetupChange) bool {
		return c.NextAction == leapmuxv1.SetupRecovery_SETUP_RECOVERY_RESOLVE_PROFILE
	}))
	inventory, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, inventory.InstalledShells, 2)
	for _, installation := range inventory.InstalledShells {
		intent.Changes = append(intent.Changes, &leapmuxv1.SetupChoice{Key: profileKey(installation.ProfileId), Selected: false})
	}
	req, preview := reviewedRequest(t, h, intent)
	assert.False(t, slices.ContainsFunc(preview.Changes, func(c *leapmuxv1.SetupChange) bool {
		return c.Outcome == leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
	}))
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *leapmuxv1.SetupResultItem) bool {
		return item.Action == leapmuxv1.SetupAction_SETUP_ACTION_WRITE_COMPLETION && item.Outcome == leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED
	}))
	assert.False(t, slices.ContainsFunc(result.Receipt.Items, func(item *leapmuxv1.SetupResultItem) bool {
		return item.Outcome == leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
	}))
	assert.NoFileExists(t, filepath.Join(a.Home, ".bashrc"))
	actual, err := os.ReadFile(login)
	require.NoError(t, err)
	assert.Equal(t, original, actual)
}

func TestBashLoginFollowsTheStandardGuardedBashrc(t *testing.T) {
	guard := "# If running Bash, include .bashrc if it exists.\n" +
		"if [ -n \"$BASH_VERSION\" ]; then\n" +
		"    # The guarded source applies to Bash only.\n" +
		"    if [ -f \"$HOME/.bashrc\" ]; then\n" +
		"        . \"$HOME/.bashrc\"\n" +
		"    fi\nfi\n"
	pathSetup := "if [ -d \"$HOME/bin\" ] ; then\n    PATH=\"$HOME/bin:$PATH\"\nfi\n"
	for _, tc := range []struct {
		name, profile, entry string
		want                 bool
	}{
		{"stock guard with regular startup file", guard + pathSetup, "file", true},
		{"missing startup file", guard + pathSetup, "", false},
		{"directory at the startup path", guard + pathSetup, "directory", false},
		{"different condition", "if ready; then\n  . \"$HOME/.bashrc\"\nfi\n" + pathSetup, "file", false},
		{"preceding command with uncertain reachability", "return\n" + guard + pathSetup, "file", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := newTestHost(t)
			bash := filepath.Join(a.Home, "bash")
			interactive := resolveShellProfile(a, h.config.Getenv, bash, bash)
			rc := interactive.installation.InteractiveProfile
			switch tc.entry {
			case "file":
				require.NoError(t, os.WriteFile(rc, []byte("# User settings\n"), 0o600))
			case "directory":
				require.NoError(t, os.Mkdir(rc, 0o700))
			}
			dotProfile := filepath.Join(a.Home, ".profile")
			require.NoError(t, os.WriteFile(dotProfile, []byte(tc.profile), 0o600))
			login, found := bashLoginScope(a, interactive)
			require.True(t, found)
			assert.Equal(t, tc.want, login.installation.ProfileResolved)
			if tc.want {
				assert.Equal(t, rc, login.installation.InteractiveProfile)
				assert.Equal(t, interactive.loader, login.loader)
			} else {
				assert.Equal(t, dotProfile, login.installation.InteractiveProfile)
			}
		})
	}
}

func TestApplyRejectsChangedPermissionsOnPublishedConfirmedProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX mode bits")
	}
	h, a := fileTestHost(t)
	nu := filepath.Join(a.Home, "nu")
	testutil.WriteExecutable(t, nu, "fixture")
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{nu}, Default: nu} }
	path := filepath.Join(a.Home, "interactive.nu")
	require.NoError(t, os.WriteFile(path, []byte("# original\n"), 0o600))
	review, err := h.ReviewProfile(t.Context(), leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL, "", path)
	require.NoError(t, err)
	require.NoError(t, h.ConfirmProfile(t.Context(), review))
	request, _ := reviewedRequest(t, h, completionIntent(a))
	h.afterPublication = func(p string) {
		if p == path {
			require.NoError(t, os.Chmod(p, 0o640))
		}
	}
	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	var profile *leapmuxv1.SetupResultItem
	for _, item := range result.Receipt.Items {
		if item.Action == leapmuxv1.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			profile = item
		}
	}
	require.NotNil(t, profile)
	require.NotEqual(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, profile.Outcome)
	require.FileExists(t, profile.BackupPath)
	state, err := readAccountState(a)
	require.NoError(t, err)
	require.Equal(t, review.leafRevision, state.ConfirmedProfiles[0].LeafRevision)
	inventory, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.False(t, inventory.InstalledShells[0].ProfileResolved)
}
