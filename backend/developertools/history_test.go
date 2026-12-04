package developertools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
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
		req := &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: uuid.NewString(), RecoveryScopeId: testRecoveryScope(t, h)}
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
	_, err := one.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: id, RecoveryScopeId: testRecoveryScope(t, one)})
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

func TestResultRetainsOriginalUninstallMode(t *testing.T) {
	host, account := newTestHost(t)
	store, err := host.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	for _, mode := range []leapmuxv1.SetupMode{leapmuxv1.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION, leapmuxv1.SetupMode_SETUP_MODE_UNINSTALL_SKILLS} {
		j := store.newJournal(uuid.NewString(), 1)
		j.Input = &leapmuxv1.SetupJournal_Request{Request: &leapmuxv1.ApplySetupRequest{Intent: &leapmuxv1.SetupIntent{DestinationId: account.destinationID(), Mode: mode}, OperationId: j.Receipt.OperationId}}
		j.Receipt.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
		require.NoError(t, withAccountLock(t.Context(), account, func() error { return store.save(j, true) }))
		reply, err := host.Result(t.Context(), &leapmuxv1.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: j.Receipt.OperationId})
		require.NoError(t, err)
		require.Equal(t, mode, reply.Receipt.RequestedMode)
	}
}

func TestReceiptReadersReturnDurableProgressDuringAFileWrite(t *testing.T) {
	h, account := fileTestHost(t)
	destination := account.destinationID()
	req, _ := reviewedRequest(t, h, &leapmuxv1.SetupIntent{
		DestinationId: destination, Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE, Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS},
	})
	paused, release := make(chan struct{}), make(chan struct{})
	writes := 0
	h.beforePublication = func(string) {
		writes++
		if writes == 2 {
			close(paused)
			<-release
		}
	}
	type result struct {
		receipt *leapmuxv1.SetupReceipt
		err     error
	}
	done := make(chan result, 1)
	go func() {
		applied, err := h.Apply(t.Context(), req)
		done <- result{applied.GetReceipt(), err}
	}()
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
			<-done
		}
	})
	select {
	case <-paused:
	case finished := <-done:
		released = true
		close(release)
		t.Fatalf("Apply returned before the second publication: %v", finished.err)
	}
	reader := New(h.config)
	store, err := reader.journalStore(t.Context(), destination)
	require.NoError(t, err)
	journal, err := store.load(req.OperationId)
	require.NoError(t, err)
	durable := receiptForDisplay(journal)
	require.Len(t, durable.Items, 2)
	require.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, durable.Items[0].Outcome)
	require.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, durable.Items[1].Outcome)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	lookup := &leapmuxv1.GetSetupResultRequest{DestinationId: destination, OperationId: req.OperationId}
	got, err := reader.Result(ctx, lookup)
	assert.NoError(t, err)
	assert.True(t, proto.Equal(durable, got.GetReceipt()))
	replay, err := reader.Apply(ctx, req)
	assert.NoError(t, err)
	assert.True(t, proto.Equal(durable, replay.GetReceipt()))
	listed, err := reader.ListResults(ctx, &leapmuxv1.ListSetupResultsRequest{DestinationId: destination})
	assert.NoError(t, err)
	assert.Equal(t, []*leapmuxv1.SetupResultSummary{receiptSummary(durable)}, listed.GetResults())
	close(release)
	released = true
	finished := <-done
	require.NoError(t, finished.err)
	require.Equal(t, leapmuxv1.SetupRunState_SETUP_RUN_STATE_COMPLETE, finished.receipt.State)
	assert.Equal(t, 2, writes)
}

func TestHistoryReportsMissingOperationLock(t *testing.T) {
	host, account := newTestHost(t)
	target := account.destinationID()
	store, err := host.journalStore(t.Context(), target)
	require.NoError(t, err)
	old := uuid.NewString()
	_, err = host.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: old})
	require.NoError(t, err)
	active := store.newJournal(uuid.NewString(), 1<<50)
	req := &leapmuxv1.ListSetupResultsRequest{DestinationId: target}
	require.NoError(t, withAccountLock(t.Context(), account, func() error {
		lock, held, err := store.operationLock(active.Receipt.OperationId)
		require.NoError(t, err)
		require.True(t, held)
		defer releaseOperation(lock)
		return store.save(active, true)
	}))
	result, err := host.ListResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, result.GetResults(), 2)
	require.Equal(t, old, result.Results[1].OperationId)
	require.NoError(t, os.Remove(store.path(active.Receipt.OperationId)+".lock"))
	result, err = host.ListResults(t.Context(), req)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Nil(t, result)
}
