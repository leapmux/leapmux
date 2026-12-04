package developertools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestHost(t *testing.T) (*Host, Account) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	account := Account{ID: "fixture-user", Name: "Test", Home: home, InstallationID: "fixture-installation", LocalData: home, RoamingData: home, Documents: home}
	return New(Config{
		Account: func(context.Context) (Account, error) { return account, nil },
		Shells:  func() shelldiscovery.Inventory { return shelldiscovery.Inventory{} },
		Getenv:  func(string) string { return "" },
	}), account
}

func TestInspectCommandsPreservesForeignEntries(t *testing.T) {
	h, a := newTestHost(t)
	dir := commandDirectories(a, h.config.Getenv, nil)[0].path
	require.NoError(t, os.MkdirAll(dir, 0o700))
	program := filepath.Join(dir, commandFilename("leapmux"))
	testutil.WriteExecutable(t, program, "foreign program")
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return dir
		}
		return ""
	}
	r, err := h.Inspect(t.Context(), &leapmuxv1.InspectSetupRequest{})
	require.NoError(t, err)
	first := r.Resources[0]
	assert.Equal(t, program, first.ResolvedPath)
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_UNMANAGED, first.State)
	assert.False(t, r.Options[0].Applicable)
	assert.NoFileExists(t, filepath.Join(a.stateRoot(), "state.pb"))
	assert.NoDirExists(t, a.stateRoot())
	if runtime.GOOS == "windows" {
		return
	}
	link := filepath.Join(dir, "lmx")
	require.NoError(t, os.Symlink("missing-cli", link))
	state, _ := commandObservation(link, nil)
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_UNMANAGED, state)
	state, _ = commandObservation(link, &leapmuxv1.SetupManagedFile{Path: link, LinkTarget: "missing-cli"})
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_OWNED_BROKEN, state)
}

func TestCommandSearchPathExcludesTabAndRelativePaths(t *testing.T) {
	first, tab := t.TempDir(), t.TempDir()
	getenv := func(string) string {
		return first + string(os.PathListSeparator) + tab + string(os.PathListSeparator) + "."
	}
	assert.Equal(t, []string{first}, commandSearchPath(getenv, tab))
	assert.False(t, systemSourceTrusted(first), "a directory writable by this account is not a system CLI source")
}

func TestStatusDistinguishesManagedCopiesAndUpdatedLinkSources(t *testing.T) {
	h, a := newTestHost(t)
	userDir := commandDirectories(a, h.config.Getenv, nil)[0].path
	require.NoError(t, os.MkdirAll(userDir, 0o700))
	aPath := filepath.Join(userDir, commandFilename("leapmux"))
	source := filepath.Join(a.Home, commandFilename("source"))
	testutil.WriteExecutable(t, source, "first")
	testutil.WriteExecutable(t, aPath, "first")
	h.config.CommandSource = source
	o, err := observeRegular(t.Context(), aPath, false)
	require.NoError(t, err)
	managed := &leapmuxv1.SetupManagedFile{Path: aPath, ResourceId: digestParts("command", leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER.String(), "leapmux"), LinkTarget: source, InstalledDigest: o.digest, InstalledObjectId: o.identity.object}
	state := &leapmuxv1.SetupAccountState{ManagedFiles: []*leapmuxv1.SetupManagedFile{managed}}
	current := func() leapmuxv1.SetupState {
		t.Helper()
		scan, err := h.newInventory(t.Context(), a, state)
		require.NoError(t, err)
		return scan.files[managed.ResourceId].row.State
	}
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_CURRENT, current())
	testutil.WriteExecutable(t, source, "second")
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_OUTDATED, current())
	testutil.WriteExecutable(t, aPath, "locally edited")
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_MODIFIED, current())
}

func TestAlreadyUsableExternalCommandKeepsItsPlaceOnPath(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("release-cli"))
	testutil.WriteExecutable(t, source, "release fixture")
	h.config.CommandSource = source
	external := filepath.Join(a.Home, "package-bin")
	require.NoError(t, os.Mkdir(external, 0o700))
	win := filepath.Join(external, commandFilename("leapmux"))
	if runtime.GOOS == "windows" {
		require.NoError(t, os.Link(source, win))
	} else {
		require.NoError(t, os.Symlink(source, win))
	}
	userDir := commandDirectories(a, h.config.Getenv, nil)[0].path
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return userDir + string(os.PathListSeparator) + external
		}
		return ""
	}
	req, plan := reviewedRequest(t, h, &leapmuxv1.SetupIntent{DestinationId: a.destinationID(), Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE, Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS}})
	for _, c := range plan.Changes {
		if len(c.Paths) == 1 && c.Paths[0] == filepath.Join(userDir, commandFilename("leapmux")) {
			assert.False(t, c.Actionable, "the user directory would displace an intentional working command")
		}
	}
	_, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(userDir, commandFilename("leapmux")))
	assert.FileExists(t, filepath.Join(userDir, commandFilename("lmx")))
}

func TestCommandDirectoryRequiresAtLeastOneUsableSpelling(t *testing.T) {
	h, a := fileTestHost(t)
	userDir := commandDirectories(a, h.config.Getenv, nil)[0].path
	earlier := filepath.Join(a.Home, "earlier")
	require.NoError(t, os.Mkdir(earlier, 0o700))
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return earlier + string(os.PathListSeparator) + userDir
		}
		return ""
	}
	for _, name := range []string{"leapmux", "lmx"} {
		testutil.WriteExecutable(t, filepath.Join(earlier, commandFilename(name)), "another tool")
	}
	applicable := func() bool {
		t.Helper()
		scan, err := h.Inspect(t.Context(), nil)
		require.NoError(t, err)
		for _, option := range scan.Options {
			if option.GetKey().GetCliDirectory() == leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER {
				return option.Applicable
			}
		}
		t.Fatal("user command directory missing")
		return false
	}
	assert.False(t, applicable())
	require.NoError(t, os.Remove(filepath.Join(earlier, commandFilename("lmx"))))
	assert.True(t, applicable())
}

func TestNativeSetupUsesAccountPATHAndDisclosesUnknownPrecedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the Unix account's conventional bin directory")
	}
	_, a := newTestHost(t)
	t.Setenv("PATH", "")
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "")
	t.Setenv("SHELL", "")
	dir := filepath.Join(a.Home, "bin")
	require.NoError(t, os.Mkdir(dir, 0o700))
	nu := filepath.Join(dir, "nu")
	testutil.WriteExecutable(t, nu, "nu fixture")
	lmx := filepath.Join(dir, "lmx")
	testutil.WriteExecutable(t, lmx, "lmx fixture")
	source := filepath.Join(a.Home, "bundled")
	testutil.WriteExecutable(t, source, "source fixture")
	h := New(Config{Account: func(context.Context) (Account, error) { return a, nil }, CommandSource: source})
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(status.InstalledShells, func(shell *leapmuxv1.SetupShellInstallation) bool { return shell.Executable == nu }))
	for _, option := range status.Options {
		if option.GetKey().GetCliDirectory() == leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER {
			assert.Contains(t, option.Reason, unknownPATHPrecedence)
		}
	}
	var found bool
	for _, row := range status.Resources {
		if row.Name == "lmx" && row.GetKey().GetCliDirectory() == leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER {
			found = true
			assert.Equal(t, lmx, row.ResolvedPath)
		}
	}
	require.True(t, found)
	review, err := h.Preview(t.Context(), &leapmuxv1.PreviewSetupRequest{Intent: &leapmuxv1.SetupIntent{
		DestinationId: status.DestinationId, Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE, Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS},
	}})
	require.NoError(t, err)
	assert.Contains(t, review.Notes, unknownPATHPrecedence)
}

func TestNativeSetupSeparatesPATHFromConventionalDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix account directory conventions")
	}
	_, a := newTestHost(t)
	conventional := filepath.Join(a.Home, "bin")
	destination := filepath.Join(a.Home, ".local", "bin")
	require.NoError(t, os.MkdirAll(conventional, 0o700))
	source := filepath.Join(a.Home, "bundled")
	testutil.WriteExecutable(t, source, "CLI fixture")
	for _, spelling := range []string{"leapmux", "lmx"} {
		testutil.WriteExecutable(t, filepath.Join(conventional, spelling), "another tool")
	}
	h := New(Config{Account: func(context.Context) (Account, error) { return a, nil }, CommandSource: source})
	older := filepath.Join(a.Home, "other-bin")
	require.NoError(t, os.MkdirAll(older, 0o700))
	for _, spelling := range []string{"leapmux", "lmx"} {
		testutil.WriteExecutable(t, filepath.Join(older, spelling), "another tool")
	}
	for _, launcherPath := range []string{"", destination, older + string(os.PathListSeparator) + destination} {
		t.Setenv("PATH", launcherPath)
		scan, err := h.newInventory(t.Context(), a, nil)
		require.NoError(t, err)
		dir := scan.directories[0]
		assert.Equal(t, launcherPath != "", dir.onPath)
		assert.Equal(t, destination, dir.path)
		option := scan.reply.Options[0]
		assert.True(t, option.Applicable)
		assert.Contains(t, option.Reason, unknownPATHPrecedence)
		if launcherPath == "" {
			assert.Contains(t, option.Reason, "Add this directory to your interactive PATH")
		}
		candidate := conventional
		if launcherPath != "" && launcherPath != destination {
			candidate = older
		}
		for _, row := range scan.reply.Resources[:2] {
			assert.Equal(t, filepath.Join(candidate, row.Name), row.ResolvedPath)
			assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_ABSENT, row.State)
		}
	}
}

func TestProjectedCommandFollowsTheDeclaredExtensionOrder(t *testing.T) {
	dir := t.TempDir()
	batch := filepath.Join(dir, "lmx.cmd")
	native := filepath.Join(dir, "lmx.exe")
	testutil.WriteExecutable(t, batch, "batch fixture")
	testutil.WriteExecutable(t, native, "CLI fixture")
	dirs := []string{dir}
	account := accountSearchPath{extensions: []string{".cmd", ".exe"}}
	launcher := accountSearchPath{extensions: []string{".exe", ".cmd"}}
	assert.Equal(t, native, launcher.winningCommand("lmx", dirs, nil))
	assert.Equal(t, batch, account.winningCommand("lmx", dirs, nil))
	require.NoError(t, os.Remove(native))
	assert.Equal(t, batch, account.winningCommand("lmx", dirs, func(path string) bool { return path == native }))
	require.NoError(t, os.Remove(batch))
	assert.Equal(t, native, account.winningCommand("lmx", dirs, func(path string) bool { return path == native }))
}

func TestStableSetupCLIRejectsCanonicalTemporaryLocations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tests Unix TMPDIR spellings")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	staging := filepath.Join(root, "staging")
	neighbor := filepath.Join(root, "staging-neighbor")
	require.NoError(t, os.Mkdir(staging, 0o700))
	require.NoError(t, os.Mkdir(neighbor, 0o700))
	temporary := filepath.Join(staging, "leapmux")
	persistent := filepath.Join(neighbor, "leapmux")
	testutil.WriteExecutable(t, temporary, "temporary CLI")
	testutil.WriteExecutable(t, persistent, "persistent CLI")
	alias := filepath.Join(root, "temporary-link")
	require.NoError(t, os.Symlink(staging, alias))
	for _, path := range []string{staging + string(filepath.Separator), alias} {
		t.Setenv("TMPDIR", path)
		assert.Empty(t, StableSetupCLI(temporary))
		assert.Equal(t, persistent, StableSetupCLI(persistent))
	}
}

func TestSetupDoesNotTreatForeignPackagePathsAsInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the Unix user command directory and package path")
	}
	h, a := fileTestHost(t)
	a.Home = filepath.Join(a.Home, "Cellar", "account")
	h.config.Account = func(context.Context) (Account, error) { return a, nil }
	dir := filepath.Join(a.Home, ".local", "bin")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "lmx")
	testutil.WriteExecutable(t, path, "a different tool")
	review, err := h.Preview(t.Context(), &leapmuxv1.PreviewSetupRequest{Intent: &leapmuxv1.SetupIntent{
		DestinationId: a.destinationID(), Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS},
	}})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(review.Changes, func(change *leapmuxv1.SetupChange) bool {
		return slices.Contains(change.Paths, path) && change.Outcome == leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW &&
			change.NextAction == leapmuxv1.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
	}))
}

func TestDanglingExternalCommandCanBeMovedAsideAndInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix command symlinks")
	}
	h, a := fileTestHost(t)
	dir := filepath.Join(a.Home, ".local", "bin")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "leapmux")
	oldSource := filepath.Join(a.Home, "old CLI")
	require.NoError(t, os.Symlink(oldSource, path))
	intent := &leapmuxv1.SetupIntent{DestinationId: a.destinationID(), Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS}}
	preview, err := h.Preview(t.Context(), &leapmuxv1.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(preview.Changes, func(change *leapmuxv1.SetupChange) bool {
		return slices.Contains(change.Paths, path) && !change.Actionable &&
			strings.Contains(change.Summary, oldSource) && strings.Contains(change.Summary, "move")
	}))
	target, err := os.Readlink(path)
	require.NoError(t, err)
	assert.Equal(t, oldSource, target)
	require.NoError(t, os.Rename(path, path+".old"))
	req, _ := reviewedRequest(t, h, intent)
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	actual, err := os.Readlink(path)
	require.NoError(t, err)
	assert.Equal(t, h.config.CommandSource, actual)

	working := filepath.Join(a.Home, "working CLI")
	testutil.WriteExecutable(t, working, "a separate CLI")
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink(working, path))
	scan, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	index := slices.IndexFunc(scan.Resources, func(row *leapmuxv1.SetupResource) bool { return row.Path == path })
	require.NotEqual(t, -1, index)
	row := scan.Resources[index]
	intent.Repairs = []*leapmuxv1.SetupRepair{{
		ResourceId: row.Id, Revision: row.Revision, Decision: leapmuxv1.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE,
	}}
	preview, err = h.Preview(t.Context(), &leapmuxv1.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	for _, change := range preview.Changes {
		if slices.Contains(change.Paths, path) {
			assert.False(t, change.Actionable)
		}
	}
	target, err = os.Readlink(path)
	require.NoError(t, err)
	assert.Equal(t, working, target)
}

func TestExternalCLIRequiresExecutePermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX execute permissions")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/leapmux/leapmux/cmd/leapmux\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main(){}\n"), 0o600))
	exe := filepath.Join(dir, "leapmux")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", exe, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.True(t, externalLeapMux(exe))
	require.NoError(t, os.Chmod(exe, 0o644))
	assert.False(t, externalLeapMux(exe))
}
