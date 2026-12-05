package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupCLIReportsAnExplicitlyMissingShell(t *testing.T) {
	f := newSetupFixture(t)
	out := f.run("completion", "install", "fish", "--this-computer", "--yes", "--json")
	require.Equal(t, cli.ExitFailure, out.Code, out.Stdout+out.Stderr)
	assert.Contains(t, out.Stdout, "fish")
	assert.Contains(t, out.Stdout, "\"blocked\"")
	assert.NotContains(t, out.Stdout, "\"operation_id\"")
	assert.NoDirExists(t, f.stateDir)
}

func TestSetupCLIDistinguishesACommandCandidateOutsidePATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix account PATH discovery")
	}
	f := newSetupFixture(t)
	f.config.Getenv = nil
	t.Setenv("PATH", "")
	dir := filepath.Join(f.home, "bin")
	require.NoError(t, os.Mkdir(dir, 0o700))
	candidate := filepath.Join(dir, "lmx")
	testutil.WriteExecutable(t, candidate, "#!/bin/sh\nexit 0\n")

	out := f.run("setup", "status", "--this-computer")
	require.Equal(t, cli.ExitOK, out.Code, out.Stdout+out.Stderr)
	assert.Contains(t, out.Stdout, "Discovered lmx candidate: "+candidate)
	assert.NotContains(t, out.Stdout, "First lmx on the inspected PATH: "+candidate)
}

func TestSetupCLIVerificationRejectsAScriptResourceWithoutDispatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX Bash completion inventory")
	}
	f := newSetupFixture(t)
	f.useCompletionShell("bash")
	h := developertools.New(f.config)
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	index := slices.IndexFunc(status.Resources, func(row *pb.SetupResource) bool {
		return row.GetKey().GetCompletion() == pb.SetupShell_SETUP_SHELL_BASH && row.GetPath() != ""
	})
	require.NotEqual(t, -1, index)
	out := f.run("setup", "verify", "--this-computer", "--resource", status.Resources[index].Id, "--json")
	require.Equal(t, cli.ExitUsage, out.Code, out.Stdout+out.Stderr)
	assert.Contains(t, out.Stdout+out.Stderr, "Verify")
	pending, err := h.UncertainOutgoing(t.Context(), "local")
	require.NoError(t, err)
	assert.Empty(t, pending)
	dry := f.run("setup", "--this-computer", "--path", "--dry-run", "--json")
	require.Equal(t, cli.ExitOK, dry.Code, dry.Stdout+dry.Stderr)
	assert.Contains(t, dry.Stdout, "SETUP_ACTION_INSTALL_COMMAND")
}

func TestSetupCLIValidatesExplicitSelectionsOnEachWorker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell completion fixtures")
	}
	const origin = "https://setup-targets-fixture.example"
	const user = "owner"
	local := newSetupFixture(t)
	firstID, secondID := id.Generate(), id.Generate()
	first, second := newSetupFixture(t), newSetupFixture(t)
	first.useCompletionShell("fish")
	second.useCompletionShell("bash")
	require.NoError(t, os.Mkdir(filepath.Join(first.home, ".claude"), 0o700))
	workerHost := func(f setupCLIFixture, workerID string) *developertools.Host {
		t.Helper()
		f.config.WorkerID = workerID
		readAccount := f.config.Account
		f.config.Account = func(ctx context.Context) (developertools.Account, error) {
			account, err := readAccount(ctx)
			account.InstallationID = workerID
			return account, err
		}
		f.config.PolicyDirectory = filepath.Join(f.home, "worker-policy")
		require.NoError(t, os.Mkdir(f.config.PolicyDirectory, 0o700))
		store, err := developertools.PolicyStoreIdentity(f.config.PolicyDirectory)
		require.NoError(t, err)
		return developertools.New(f.config).ForPrincipal(developertools.Principal{
			Kind: "worker", UserID: user, AuthorityID: origin, WorkerID: workerID,
			PolicyOwnerID: user, PolicyStoreID: store, CanReadFiles: true,
		})
	}
	firstHost, secondHost := workerHost(first, firstID), workerHost(second, secondID)
	connectSetupWorkers(t, map[string]*developertools.Host{firstID: firstHost, secondID: secondHost}, user, origin)

	setup := local.run("setup", "--worker", secondID, "--skills", "--target", "agents", "--auto-sync", "--yes", "--json")
	require.Equal(t, cli.ExitOK, setup.Code, setup.Stdout+setup.Stderr)
	secondPolicy := filepath.Join(second.home, "worker-policy", skills.WorkerStateFileName)
	previous, err := os.ReadFile(secondPolicy)
	require.NoError(t, err)

	checkBatch := func(out cliOutcome, blocked string) {
		t.Helper()
		require.Equal(t, cli.ExitFailure, out.Code, out.Stdout+out.Stderr)
		var envelope struct {
			Data struct {
				Destinations []struct {
					WorkerID    string `json:"worker_id"`
					OperationID string `json:"operation_id"`
					Blocked     []string
				}
			}
		}
		require.NoError(t, json.Unmarshal([]byte(out.Stdout), &envelope))
		require.Len(t, envelope.Data.Destinations, 2)
		rows := envelope.Data.Destinations
		require.Equal(t, firstID, rows[0].WorkerID)
		require.True(t, validSetupOperation(rows[0].OperationID), out.Stdout)
		require.Equal(t, secondID, rows[1].WorkerID)
		assert.Empty(t, rows[1].OperationID)
		require.Len(t, rows[1].Blocked, 1)
		assert.Contains(t, rows[1].Blocked[0], blocked)
	}

	skillsRun := local.run("setup", "--worker", firstID, "--worker", secondID, "--skills", "--target", "claude", "--yes", "--json")
	checkBatch(skillsRun, "claude")
	after, err := os.ReadFile(secondPolicy)
	require.NoError(t, err)
	assert.Equal(t, previous, after)
	assert.FileExists(t, filepath.Join(first.home, ".claude", "skills", "leapmux", "SKILL.md"))

	completion := local.run("completion", "install", "fish", "--worker", firstID, "--worker", secondID, "--yes", "--json")
	checkBatch(completion, "fish")
	assert.FileExists(t, filepath.Join(first.home, ".config", "fish", "completions", "leapmux.fish"))
}
