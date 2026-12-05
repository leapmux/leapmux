package cmd

import (
	"testing"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupCLIRetiresALocalMixedDispatchWithoutHubAccess(t *testing.T) {
	isolateCLIEnv(t)
	f := newSetupFixture(t)
	host := developertools.New(f.config)
	status, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	const origin = "https://lost-setup-hub.example"
	authority := setupAuthority(origin, "former-user")
	local := developertools.OutgoingDestination{
		DestinationID: status.DestinationId, RecoveryScopeID: status.RecoveryScopeId,
		OperationID: uuid.NewString(), Route: "local", Admission: "unknown",
	}
	remote := developertools.OutgoingDestination{
		OperationID: uuid.NewString(), DestinationID: "remote-destination", WorkerID: id.Generate(), Route: origin, Admission: "unknown",
	}
	batch := developertools.OutgoingBatch{
		BatchID: uuid.NewString(), AuthorityID: authority, Destinations: []developertools.OutgoingDestination{local, remote},
	}
	require.NoError(t, host.SaveOutgoing(t.Context(), batch))
	attempt := f.run("setup", "--this-computer", "--path", "--dry-run", "--json")
	require.Equal(t, cli.ExitFailure, attempt.Code, attempt.Stdout+attempt.Stderr)
	assert.Contains(t, attempt.Stdout, local.OperationID)
	history := f.run("setup", "history", "--this-computer", "--json")
	require.Equal(t, cli.ExitOK, history.Code, history.Stdout+history.Stderr)
	assert.Contains(t, history.Stdout, local.OperationID)
	assert.NotContains(t, history.Stdout, remote.OperationID)

	retired := f.run("setup", "retire", local.OperationID, "--this-computer", "--yes", "--json")
	require.Equal(t, cli.ExitOK, retired.Code, retired.Stdout+retired.Stderr)
	assert.Contains(t, retired.Stdout, "SETUP_RUN_STATE_RETIRED")
	review := f.run("setup", "--this-computer", "--path", "--dry-run", "--json")
	require.Equal(t, cli.ExitOK, review.Code, review.Stdout+review.Stderr)
	assert.Contains(t, review.Stdout, "SETUP_ACTION_INSTALL_COMMAND")

	records, err := host.ListOutgoing(t.Context(), authority)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Len(t, records[0].Destinations, 2)
	assert.Equal(t, "retired", records[0].Destinations[0].Admission)
	assert.Equal(t, remote, records[0].Destinations[1])
}
