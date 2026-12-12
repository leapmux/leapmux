//go:build !windows

package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/creack/pty"
	"github.com/leapmux/leapmux/devtools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runSetupPTY(t *testing.T, f setupCLIFixture, input string, args ...string) (int, string) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	require.NoError(t, err)
	defer func() { _ = ptmx.Close() }()
	var closeTTYOnce sync.Once
	closeTTY := func() { closeTTYOnce.Do(func() { _ = tty.Close() }) }
	defer closeTTY()

	// Drain master concurrently so TTY writes never block on PTY buffer fullness.
	var captured bytes.Buffer
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		_, _ = io.Copy(&captured, ptmx)
	}()

	_, err = io.WriteString(ptmx, input)
	require.NoError(t, err)

	ctx := cli.WithLocalSetupHost(t.Context(), f.host())
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), args, tty, tty, tty)
	closeTTY()
	<-drainDone
	return code, captured.String()
}

func TestSetupCLI_InteractivePTYAcceptAndDecline(t *testing.T) {
	cli.ClearNonInteractiveEnv(t)
	f := newSetupFixture(t)
	skillMD := filepath.Join(f.home, ".agents", "skills", "leapmux", "SKILL.md")
	leapmuxBin := filepath.Join(f.commandDir, "leapmux")

	// 1. Declining interactive setup exits cleanly with zero disk mutation and no Hub prompt.
	code, out := runSetupPTY(t, f, "n\n", "setup")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both on? [Y/n]")
	assert.Contains(t, out, "Cancelled.")
	assert.NotContains(t, strings.ToLower(out), "hub url")
	assert.NoFileExists(t, skillMD)
	assert.NoFileExists(t, leapmuxBin)

	// 2. Accepting interactive setup with default Enter ("\n") installs both capabilities.
	code, out = runSetupPTY(t, f, "\n", "setup")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both on? [Y/n]")
	assert.FileExists(t, skillMD)
	assert.FileExists(t, leapmuxBin)

	// 3. Declining interactive setup --off with default Enter ("\n") leaves everything intact.
	code, out = runSetupPTY(t, f, "\n", "setup", "--off")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both off? [y/N]")
	assert.Contains(t, out, "Cancelled.")
	assert.FileExists(t, skillMD)
	assert.FileExists(t, leapmuxBin)

	// 4. Accepting interactive setup --off with "y\n" removes both capabilities.
	code, out = runSetupPTY(t, f, "y\n", "setup", "--off")
	assert.Equal(t, cli.ExitOK, code, out)
	assert.Contains(t, out, "Turn both off? [y/N]")
	assert.NoFileExists(t, skillMD)
	assert.NoFileExists(t, leapmuxBin)

	// Verify no ambient file leaked in home.
	_, err := os.Stat(skillMD)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestSetupCLI_InteractivePTYAppliesOnlyMatchingPreviews(t *testing.T) {
	cli.ClearNonInteractiveEnv(t)
	const (
		stableID       = "worker-A"
		changingID     = "worker-changing"
		rejectedID     = "worker-ephemeral"
		blockedID      = "worker-preview-blocked"
		unverifiedID   = "worker-no-destination"
		offlineID      = "worker-offline"
		previewFailure = "Could not preview this account."
		previewWarning = "Check the account's skills folder."
	)
	stable := newSetupFixture(t)
	stable.config.WorkerID = stableID
	original, replacement := newSetupFixture(t), newSetupFixture(t)
	original.config.WorkerID = changingID
	changing := original
	rejected := newSetupFixture(t)
	rejected.config.WorkerID, rejected.config.Ephemeral = rejectedID, true
	blocked, unverified := newSetupFixture(t), newSetupFixture(t)
	blocked.config.WorkerID, unverified.config.WorkerID = blockedID, unverifiedID
	var accountChanged atomic.Bool
	changing.config.Account = func(ctx context.Context) (devtools.Account, error) {
		if accountChanged.Load() {
			return replacement.config.Account(ctx)
		}
		return original.config.Account(ctx)
	}
	stableHost, changingHost := stable.host(), changing.host()
	stableStatus, err := stableHost.Get(t.Context(), &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	changingStatus, err := changingHost.Get(t.Context(), &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	stableDestination := stableStatus.GetStatus().GetDestinationId()
	changingDestination := changingStatus.GetStatus().GetDestinationId()
	require.NotEmpty(t, stableDestination)
	require.NotEmpty(t, changingDestination)
	require.NotEqual(t, stableDestination, changingDestination)

	type request struct {
		workerID      string
		dryRun        bool
		destinationID string
	}
	var requests []request
	var requestsMu sync.Mutex
	hub := &recordingHub{workers: []*pb.Worker{
		{Id: blockedID, Online: true, RegisteredBy: "u-spawn"},
		{Id: changingID, Online: true, RegisteredBy: "u-spawn"},
		{Id: offlineID, Online: false, RegisteredBy: "u-spawn"},
		{Id: rejectedID, Online: true, RegisteredBy: "u-spawn"},
		{Id: stableID, Online: true, RegisteredBy: "u-spawn"},
		{Id: unverifiedID, Online: true, RegisteredBy: "u-spawn"},
	}}
	disp := &setupWorkerDispatcher{
		hosts: map[string]*devtools.Host{
			stableID: stableHost, changingID: changingHost, rejectedID: rejected.host(),
			blockedID: blocked.host(), unverifiedID: unverified.host(),
		},
		set: func(ctx context.Context, workerID string, host *devtools.Host, req *pb.SetDevtoolsRequest) (*pb.SetDevtoolsResponse, error) {
			requestsMu.Lock()
			requests = append(requests, request{workerID, req.GetDryRun(), req.GetExpectedDestinationId()})
			requestsMu.Unlock()

			resp, err := host.Set(ctx, req)
			if err != nil || !req.GetDryRun() {
				return resp, err
			}
			switch workerID {
			case changingID:
				// The preview contains the old identity. The apply resolves the replacement account.
				accountChanged.Store(true)
			case blockedID:
				resp.ApplyError = previewFailure
				resp.Warnings = append(resp.Warnings, previewWarning)
			case unverifiedID:
				resp.Status.DestinationId = ""
			}
			return resp, nil
		},
	}
	startSpawnIPC(t, hub, disp, func(r *controlipc.Router) { r.CrossWorker = disp })

	code, output := runSetupPTY(t, stable, "\n", "setup", "agents", "--all-workers")
	require.Equal(t, cli.ExitFailure, code, output)
	assert.Contains(t, output, "Turn Coding agents on? [Y/n]")
	assert.Contains(t, output, previewFailure)
	assert.Contains(t, output, previewWarning)
	assert.Regexp(t, blockedID+` \([^)]+\) · 0 changes`, output)
	assert.Regexp(t, stableID+` \([^)]+\) · [1-9][0-9]* changes?`, output)
	assert.Contains(t, output, devtools.ErrEphemeral.Error())
	assert.Contains(t, output, "offline (skipped)")
	assert.Contains(t, output, "Couldn’t verify this machine.")
	assert.Contains(t, output, "this machine changed. Refresh to check again")

	requestsMu.Lock()
	recorded := append([]request(nil), requests...)
	requestsMu.Unlock()
	assert.ElementsMatch(t, []request{
		{workerID: stableID, dryRun: true},
		{workerID: changingID, dryRun: true},
		{workerID: rejectedID, dryRun: true},
		{workerID: blockedID, dryRun: true},
		{workerID: unverifiedID, dryRun: true},
		{workerID: stableID, destinationID: stableDestination},
		{workerID: changingID, destinationID: changingDestination},
	}, recorded)
	assert.FileExists(t, filepath.Join(stable.home, ".agents", "skills", "leapmux", "SKILL.md"))
	for _, fixture := range []setupCLIFixture{original, replacement, blocked, unverified} {
		status, err := fixture.host().Get(t.Context(), &pb.GetDevtoolsRequest{})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, status.GetStatus().GetAgents().GetState())
		assert.NoDirExists(t, status.GetStatus().GetBackupDirectory())
		assert.NoDirExists(t, filepath.Join(fixture.home, ".agents", "skills"))
	}
	for _, fixture := range []setupCLIFixture{replacement, rejected} {
		account, err := fixture.config.Account(t.Context())
		require.NoError(t, err)
		assert.NoDirExists(t, account.StateRoot)
		assert.NoDirExists(t, filepath.Join(fixture.home, ".agents", "skills"))
	}
}
