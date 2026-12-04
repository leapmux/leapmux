package cmd

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupRecoverySelectorsUseASavedDispatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX command fixture")
	}
	isolateCLIEnv(t)
	local, remote := newSetupFixture(t), newSetupFixture(t)
	const origin = "https://setup-routing-fixture.example"
	const owner = "owner"
	worker := id.Generate()
	remote.config.WorkerID = worker
	readAccount := remote.config.Account
	remote.config.Account = func(ctx context.Context) (developertools.Account, error) {
		account, err := readAccount(ctx)
		account.InstallationID = worker
		return account, err
	}
	var attempts atomic.Int32
	remote.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
		if attempts.Add(1) > 1 {
			return nil, developertools.ErrReviewChanged
		}
		return func() {}, nil
	}
	host := developertools.New(remote.config).ForPrincipal(developertools.Principal{
		Kind: "worker", UserID: owner, AuthorityID: origin, WorkerID: worker, PolicyOwnerID: owner,
	})
	status, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	interrupted := applyFixtureSetup(t, host, &pb.SetupIntent{
		DestinationId: status.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{commandsTool},
	})
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, interrupted.State)

	connectSetupWorker(t, host, worker, owner, origin)
	history := local.run("setup", "history", "--all-destinations", "--json")
	require.Equal(t, cli.ExitOK, history.Code, history.Stdout+history.Stderr)
	assert.Contains(t, history.Stdout, interrupted.OperationId)
	broadWithoutDispatch := local.run("setup", "result", interrupted.OperationId, "--all-destinations", "--json")
	assert.Contains(t, broadWithoutDispatch.requireFailure(t, cli.CodeUsage).Message, "select exactly one destination")
	explicit := local.run("setup", "result", interrupted.OperationId, "--worker", worker, "--json")
	assert.Contains(t, explicit.Stdout, "\"receipt\":{\"destination_id\":\""+interrupted.DestinationId+"\",\"operation_id\":\""+interrupted.OperationId+"\"")
	assert.Contains(t, explicit.Stdout, "SETUP_RUN_STATE_INTERRUPTED")

	localHost := developertools.New(local.config)
	require.NoError(t, localHost.SaveOutgoing(t.Context(), developertools.OutgoingBatch{
		BatchID: uuid.NewString(), AuthorityID: setupAuthority(origin, owner),
		Destinations: []developertools.OutgoingDestination{{
			OperationID: interrupted.OperationId, DestinationID: interrupted.DestinationId, WorkerID: worker,
			Route: origin, Admission: "unknown", RecoveryScopeID: interrupted.RecoveryScopeId,
		}},
	}))
	broadWithDispatch := local.run("setup", "result", interrupted.OperationId, "--all-destinations", "--json")
	assert.Contains(t, broadWithDispatch.Stdout, "\"receipt\":{\"destination_id\":\""+interrupted.DestinationId+"\",\"operation_id\":\""+interrupted.OperationId+"\"")
	assert.Contains(t, broadWithDispatch.Stdout, "SETUP_RUN_STATE_INTERRUPTED")
}
