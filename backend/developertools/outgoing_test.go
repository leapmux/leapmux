package developertools

import (
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutgoingMembershipFencesConcurrentUnknownDispatch(t *testing.T) {
	h, _ := newTestHost(t)
	makeBatch := func() OutgoingBatch {
		return OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: "hub/user", Destinations: []OutgoingDestination{{DestinationID: "target", WorkerID: "worker", OperationID: uuid.NewString(), Route: "https://hub.example", Admission: "unknown"}}}
	}
	before, err := h.ListOutgoing(t.Context(), "hub/user")
	require.NoError(t, err)
	require.Empty(t, before)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		b := makeBatch()
		wg.Go(func() { errs <- h.SaveOutgoing(t.Context(), b) })
	}
	wg.Wait()
	close(errs)
	accepted := 0
	for err := range errs {
		if err == nil {
			accepted++
		}
	}
	require.Equal(t, 1, accepted)
	items, err := h.ListOutgoing(t.Context(), "hub/user")
	require.NoError(t, err)
	require.Len(t, items, 1)
	op := items[0].Destinations[0].OperationID
	err = h.SaveOutgoing(t.Context(), makeBatch())
	require.ErrorContains(t, err, op)
	require.NoError(t, h.ConfirmOutgoing(t.Context(), "hub/user", items[0].BatchID, op, "retired"))
	assert.ErrorIs(t, h.ConfirmOutgoing(t.Context(), "hub/user", items[0].BatchID, op, "admitted"), ErrOperationConflict)
	require.NoError(t, h.SaveOutgoing(t.Context(), makeBatch()))
	others, err := h.ListOutgoing(t.Context(), "other")
	require.NoError(t, err)
	assert.Empty(t, others)
}

func TestOutgoingFencesLocalDestinationAcrossAuthorities(t *testing.T) {
	h, account := newTestHost(t)
	local := OutgoingDestination{DestinationID: account.destinationID(), OperationID: uuid.NewString(), Route: "local", Admission: "unknown"}
	worker := OutgoingDestination{DestinationID: "worker-account", WorkerID: "worker", OperationID: uuid.NewString(), Route: "https://hub.example", Admission: "unknown"}
	mixed := OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: "hub/user", Destinations: []OutgoingDestination{local, worker}}
	require.NoError(t, h.SaveOutgoing(t.Context(), mixed))
	history, err := h.ListOutgoing(t.Context(), "local")
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, []OutgoingDestination{local}, history[0].Destinations)
	require.ErrorIs(t, h.ConfirmOutgoing(t.Context(), "local", mixed.BatchID, worker.OperationID, "retired"), ErrResultUnavailable)

	local.OperationID = uuid.NewString()
	batch := OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: "local", Destinations: []OutgoingDestination{local}}
	require.ErrorContains(t, h.SaveOutgoing(t.Context(), batch), mixed.Destinations[0].OperationID)
	require.NoError(t, h.ConfirmOutgoing(t.Context(), "local", mixed.BatchID, mixed.Destinations[0].OperationID, "retired"))
	require.NoError(t, h.SaveOutgoing(t.Context(), batch))
}
