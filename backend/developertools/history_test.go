package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetirementAndHistorySurviveRestart(t *testing.T) {
	h, a := newTestHost(t)
	target := a.destinationID()
	read := &leapmuxv1.ListSetupResultsRequest{DestinationId: target, Limit: 1}
	empty, err := h.ListResults(t.Context(), read)
	require.NoError(t, err)
	assert.Empty(t, empty.Results)
	assert.NoDirExists(t, a.stateRoot())
	for range 2 {
		req := &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: uuid.NewString()}
		out, err := h.Retire(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SetupRunState_SETUP_RUN_STATE_RETIRED, out.Receipt.State)
		fresh := New(h.config)
		again, err := fresh.Retire(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, out.Receipt.JournalRevision, again.Receipt.JournalRevision)
		result, err := fresh.Result(t.Context(), &leapmuxv1.GetSetupResultRequest{DestinationId: target, OperationId: req.OperationId})
		require.NoError(t, err)
		assert.Equal(t, out.Receipt.JournalRevision, result.Receipt.JournalRevision)
	}
	page, err := h.ListResults(t.Context(), read)
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.NotEmpty(t, page.NextCursor)
	read.Cursor = page.NextCursor
	next, err := h.ListResults(t.Context(), read)
	require.NoError(t, err)
	require.Len(t, next.Results, 1)
	assert.Empty(t, next.NextCursor)
	assert.NotEqual(t, page.Results[0].OperationId, next.Results[0].OperationId)
}

func TestHistoryRefusesCorruptRecordsAndForeignPrincipals(t *testing.T) {
	h, a := newTestHost(t)
	h.config.WorkerID = "worker"
	one := h.ForPrincipal(Principal{Kind: "worker", UserID: "alice", PolicyOwnerID: "alice", WorkerID: "worker", AuthorityID: "hub"})
	two := h.ForPrincipal(Principal{Kind: "worker", UserID: "bob", PolicyOwnerID: "bob", WorkerID: "worker", AuthorityID: "hub"})
	id := uuid.NewString()
	target := a.destinationID()
	_, err := one.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: id})
	require.NoError(t, err)
	req := &leapmuxv1.GetSetupResultRequest{DestinationId: target, OperationId: id}
	_, err = two.Result(t.Context(), req)
	assert.ErrorIs(t, err, ErrResultUnavailable)
	store, err := one.journalStore(t.Context(), target)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(store.path(id), []byte("broken"), 0o600))
	_, err = one.Result(t.Context(), req)
	assert.Error(t, err)
	assert.FileExists(t, filepath.Join(a.stateRoot(), "account.lock"))
}
