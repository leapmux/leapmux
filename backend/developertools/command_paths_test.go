package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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
	state, _ := commandObservation(link, "", nil)
	assert.Equal(t, leapmuxv1.SetupState_SETUP_STATE_UNMANAGED, state)
	state, _ = commandObservation(link, "", &leapmuxv1.SetupManagedFile{Path: link, LinkTarget: "missing-cli"})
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
