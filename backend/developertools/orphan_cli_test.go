package developertools_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/cmd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrphanFixtureProcess(t *testing.T) {
	home := os.Getenv("LEAPMUX_ORPHAN_CLI_FIXTURE")
	if home == "" {
		return
	}
	i := slices.Index(os.Args, "--")
	require.NotEqual(t, -1, i)
	args := os.Args[i+1:]
	if len(args) == 0 {
		developertools.InterruptOrphanCLIFixture(t, home)
		return
	}
	ctx := cli.WithLocalSetupHost(t.Context(), developertools.OrphanCLIFixtureHost(home))
	os.Exit(cli.Execute(ctx, cmd.NewCommand(), args, os.Stdin, os.Stdout, os.Stderr))
}

func TestReconcileOrphanFromFreshCLIProcesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture creates a captured zsh startup file")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	profile := filepath.Join(home, ".zshrc")
	original := []byte("# Original user profile\n")
	require.NoError(t, os.WriteFile(profile, original, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(home, "worker"), 0o700))
	executable, err := os.Executable()
	require.NoError(t, err)
	run := func(args ...string) (string, string, int) {
		t.Helper()
		child := exec.CommandContext(t.Context(), executable, append([]string{"-test.run=^TestOrphanFixtureProcess$", "--"}, args...)...)
		child.Env = append(os.Environ(), "LEAPMUX_ORPHAN_CLI_FIXTURE="+home)
		var stdout, stderr bytes.Buffer
		child.Stdout, child.Stderr = &stdout, &stderr
		err := child.Run()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			code = exit.ExitCode()
		}
		return stdout.String(), stderr.String(), code
	}
	stdout, stderr, code := run()
	require.Equal(t, 73, code, stdout+stderr)
	local := developertools.OrphanCLIFixtureHost(home)
	require.NoError(t, local.RecordRegistrationChange(t.Context(), developertools.OrphanCLIFixtureBinding(t, home), nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))

	type listed struct {
		Data struct {
			Units []developertools.LocalUnitReview
		}
	}
	list := func() []developertools.LocalUnitReview {
		t.Helper()
		stdout, stderr, code := run("setup", "reconcile-local", "--json")
		require.Equal(t, 0, code, stdout+stderr)
		var body listed
		require.NoError(t, json.Unmarshal([]byte(stdout), &body))
		return body.Data.Units
	}
	units := list()
	require.Len(t, units, 1)
	unit := units[0]
	require.True(t, unit.CanReconcile, unit.Reason)
	require.Contains(t, unit.Paths, profile)
	foundCapture := false
	assertCaptures := func() {
		t.Helper()
		for _, path := range unit.RecoveryPaths {
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, original, data)
			foundCapture = true
		}
	}
	assertCaptures()
	require.True(t, foundCapture)
	preview := func() developertools.LocalUnitReview {
		t.Helper()
		stdout, stderr, code := run("setup", "reconcile-local", "--unit", unit.ID, "--json")
		require.Equal(t, 0, code, stdout+stderr)
		var body struct {
			Data developertools.LocalUnitReview
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &body))
		return body.Data
	}
	require.Equal(t, unit, preview())
	stdout, stderr, code = run("setup", "reconcile-local", "--unit", unit.ID)
	require.Equal(t, 0, code, stdout+stderr)
	assert.Contains(t, stdout, unit.Revision)
	for _, path := range unit.RecoveryPaths {
		assert.Contains(t, stdout, path)
	}
	confirm := func(revision string) (string, string, int) {
		t.Helper()
		return run("setup", "reconcile-local", "--unit", unit.ID, "--revision", revision, "--yes", "--json")
	}
	captureIndex := slices.IndexFunc(unit.RecoveryPaths, func(path string) bool { return filepath.Base(path) == "captured" })
	require.NotEqual(t, -1, captureIndex)
	capture := unit.RecoveryPaths[captureIndex]
	require.NoFileExists(t, profile)
	require.NoError(t, os.Rename(capture, capture+".away"))
	stdout, stderr, code = confirm(unit.Revision)
	require.NotEqual(t, 0, code, stdout+stderr)
	assert.Contains(t, stdout+stderr, developertools.ErrReviewChanged.Error())
	require.Len(t, list(), 1)
	require.NoError(t, os.Rename(capture+".away", capture))

	changed := []byte("# A new local edit after the preview\n")
	require.NoError(t, os.WriteFile(profile, changed, 0o600))

	stdout, stderr, code = confirm(unit.Revision)
	require.NotEqual(t, 0, code, stdout+stderr)
	assert.Contains(t, stdout+stderr, developertools.ErrReviewChanged.Error())
	assertCaptures()
	next := preview()
	require.NotEqual(t, unit.Revision, next.Revision)
	stdout, stderr, code = confirm(next.Revision)
	require.Equal(t, 0, code, stdout+stderr)
	assert.Contains(t, stdout, "SETUP_OUTCOME_KEPT")
	assert.Empty(t, list())
	actual, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, changed, actual)
	assertCaptures()
}
