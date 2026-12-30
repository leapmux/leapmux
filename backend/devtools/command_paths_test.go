package devtools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestHost(t *testing.T) (*Host, Account) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	account := Account{
		ID:             "fixture-user",
		Name:           "Test",
		Home:           home,
		InstallationID: "fixture-installation",
		LocalData:      filepath.Join(home, "localdata"),
		RoamingData:    filepath.Join(home, "roaming"),
		Documents:      filepath.Join(home, "Documents"),
	}
	h := New(Config{
		Account: func(context.Context) (Account, error) { return account, nil },
		Shells:  func() shelldiscovery.Inventory { return shelldiscovery.Inventory{} },
		Getenv:  func(string) string { return "" },
	})
	// The account carries the data root that the host resolves, so that each
	// path that a test derives from it matches the path that the host writes.
	return h, resolvedAccount(t, h)
}

func TestInspectCommandsPreservesForeignEntriesAndStaysReadOnly(t *testing.T) {
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, commandFilename("bundled-cli"))
	testutil.WriteExecutable(t, source, "bundled fixture")
	h.cfg.CommandSource = source

	dir := userCommandDir(a)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	program := filepath.Join(dir, commandFilename("leapmux"))
	testutil.WriteExecutable(t, program, "foreign program")

	h.cfg.Getenv = func(key string) string {
		if key == "PATH" {
			return dir
		}
		return ""
	}
	resp, err := h.Get(t.Context(), &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	require.NotNil(t, resp.GetStatus().GetTerminal())
	assert.NoFileExists(t, stateFilePath(a))
	assert.NoDirExists(t, a.stateRoot())

	var sawConflict bool
	for _, note := range resp.GetStatus().GetTerminal().GetNotes() {
		if note.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI && note.GetPath() == program {
			sawConflict = true
			assert.False(t, note.GetCanResolve())
		}
	}
	assert.True(t, sawConflict)
}

func TestCommandSearchPathExcludesTabAndRelativePaths(t *testing.T) {
	first, tab := t.TempDir(), t.TempDir()
	getenv := func(string) string {
		return first + string(os.PathListSeparator) + tab + string(os.PathListSeparator) + "."
	}
	assert.Equal(t, []string{first}, commandSearchPath(getenv, tab))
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

func buildTestCLI(t *testing.T, dir, exe string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=true", "-o", exe, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.True(t, externalLeapMux(exe))
}

func testCLIRepo(t *testing.T) string {
	t.Helper()
	dir := testutil.NewGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/leapmux/leapmux/cmd/leapmux\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main(){}\n"), 0o600))
	for _, args := range [][]string{{"add", "."}, {"commit", "-m", "Test CLI"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	return dir
}

func TestExternalCLIRequiresExecutePermission(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX execute permissions")
	}
	exe := filepath.Join(t.TempDir(), "leapmux")
	buildTestCLI(t, testCLIRepo(t), exe)
	h, a := newTestHost(t)
	dest := filepath.Join(userCommandDir(a), "lmx")
	require.NoError(t, os.MkdirAll(filepath.Dir(dest), 0o755))
	require.NoError(t, os.Symlink(exe, dest))
	resp, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, resp.Status.Terminal.Notes, 1)
	assert.Equal(t, pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI, resp.Status.Terminal.Notes[0].Kind)
	require.NoError(t, os.Chmod(exe, 0o644))
	assert.False(t, externalLeapMux(exe))
	resp, err = h.Get(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, cliConflict, resp.Status.Terminal.CliCommands[1].State)
	require.Len(t, resp.Status.Terminal.Notes, 1)
	assert.Equal(t, warningNote, resp.Status.Terminal.Notes[0].Severity)
}
