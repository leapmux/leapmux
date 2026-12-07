package storetest

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testWorkerTabPublications(t *testing.T) {
	st := s.NewStore(t)
	owner := SeedUser(t, st, "publication-owner")
	other := SeedUser(t, st, "publication-other")
	worker := SeedWorker(t, st, owner.ID)
	key := store.WorkerTabPublicationKey{UserID: userid.MustNew(owner.ID), WorkerID: worker.ID, TabID: "tab"}
	_, err := st.WorkerTabPublications().Get(t.Context(), key)
	require.ErrorIs(t, err, store.ErrNotFound)
	input := store.InsertWorkerTabPublicationParams{WorkerTabPublicationKey: key, WorkerTabPublication: store.WorkerTabPublication{RequestHash: bytes.Repeat([]byte{1}, 32), ResponsePayload: []byte("published")}}
	require.NoError(t, st.WorkerTabPublications().Insert(t.Context(), input))
	got, err := st.WorkerTabPublications().Get(t.Context(), key)
	require.NoError(t, err)
	assert.Equal(t, input.WorkerTabPublication, *got)
	require.Error(t, st.WorkerTabPublications().Insert(t.Context(), input), "the receipt cannot be overwritten")
	foreign := key
	foreign.UserID = userid.MustNew(other.ID)
	_, err = st.WorkerTabPublications().Get(t.Context(), foreign)
	require.ErrorIs(t, err, store.ErrNotFound)
	zero := key
	zero.UserID = userid.UserID{}
	_, err = st.WorkerTabPublications().Get(t.Context(), zero)
	require.ErrorIs(t, err, store.ErrNotFound)
	invalid := input
	invalid.WorkerTabPublicationKey = zero
	require.ErrorIs(t, st.WorkerTabPublications().Insert(t.Context(), invalid), store.ErrInvalidArgument)
	invalid = input
	invalid.RequestHash = []byte{1}
	require.ErrorIs(t, st.WorkerTabPublications().Insert(t.Context(), invalid), store.ErrInvalidArgument)
	invalid = input
	invalid.ResponsePayload = nil
	require.ErrorIs(t, st.WorkerTabPublications().Insert(t.Context(), invalid), store.ErrInvalidArgument)
	rollback := errors.New("rollback publication")
	transactional := input
	transactional.TabID = "transaction"
	err = st.RunInTransaction(t.Context(), func(tx store.Store) error {
		if err := tx.WorkerTabPublications().Insert(t.Context(), transactional); err != nil {
			return err
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = st.WorkerTabPublications().Get(t.Context(), transactional.WorkerTabPublicationKey)
	require.ErrorIs(t, err, store.ErrNotFound)
	require.NoError(t, st.RunInTransaction(t.Context(), func(tx store.Store) error { return tx.WorkerTabPublications().Insert(t.Context(), transactional) }))
	_, err = st.WorkerTabPublications().Get(t.Context(), transactional.WorkerTabPublicationKey)
	require.NoError(t, err)
	byTabID, err := st.WorkerTabPublications().GetByTabID(t.Context(), key.UserID, key.TabID)
	require.NoError(t, err)
	assert.Equal(t, key.WorkerID, byTabID.WorkerID)
	assert.Equal(t, input.WorkerTabPublication, byTabID.WorkerTabPublication)
	listed, err := st.WorkerTabPublications().ListByTabIDs(t.Context(), key.UserID, []string{key.TabID, transactional.TabID, "absent"})
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, byTabID, listed[key.TabID])
	assert.Equal(t, transactional.WorkerTabPublication, listed[transactional.TabID].WorkerTabPublication)
	foreignListed, err := st.WorkerTabPublications().ListByTabIDs(t.Context(), foreign.UserID, []string{key.TabID})
	require.NoError(t, err)
	assert.Empty(t, foreignListed)
	zeroListed, err := st.WorkerTabPublications().ListByTabIDs(t.Context(), userid.UserID{}, []string{key.TabID})
	require.NoError(t, err)
	assert.Empty(t, zeroListed)
	emptyListed, err := st.WorkerTabPublications().ListByTabIDs(t.Context(), key.UserID, nil)
	require.NoError(t, err)
	assert.Empty(t, emptyListed)
	_, err = st.WorkerTabPublications().GetByTabID(t.Context(), foreign.UserID, key.TabID)
	require.ErrorIs(t, err, store.ErrNotFound)
	collision := input
	collision.WorkerID = SeedWorker(t, st, owner.ID).ID
	collision.RequestHash = bytes.Repeat([]byte{2}, 32)
	collision.ResponsePayload = []byte("a different creation")
	require.ErrorIs(t, st.WorkerTabPublications().Insert(t.Context(), collision), store.ErrConflict)
	_, err = st.WorkerTabPublications().Get(t.Context(), collision.WorkerTabPublicationKey)
	require.ErrorIs(t, err, store.ErrNotFound)
	afterCollision, err := st.WorkerTabPublications().GetByTabID(t.Context(), key.UserID, key.TabID)
	require.NoError(t, err)
	assert.Equal(t, byTabID, afterCollision)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			candidate := input
			candidate.TabID = "concurrent"
			results <- st.WorkerTabPublications().Insert(t.Context(), candidate)
		})
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	assert.Equal(t, 1, successes, "exactly one concurrent insert owns the result")

	require.NoError(t, st.TestHelper().SetDeletedAt(t.Context(), store.EntityWorkers, worker.ID, time.Now().Add(-2*time.Hour)))
	deletedWorkers, err := st.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedWorkers)
	afterWorkerRemoval, err := st.WorkerTabPublications().GetByTabID(t.Context(), key.UserID, key.TabID)
	require.NoError(t, err)
	assert.Equal(t, byTabID, afterWorkerRemoval)
	require.NoError(t, st.TestHelper().SetDeletedAt(t.Context(), store.EntityWorkers, collision.WorkerID, time.Now().Add(-2*time.Hour)))
	deletedWorkers, err = st.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedWorkers)
	require.NoError(t, st.Users().Delete(t.Context(), owner.ID))
	deletedOwners, err := st.Cleanup().HardDeleteUsersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedOwners)
	_, err = st.WorkerTabPublications().GetByTabID(t.Context(), key.UserID, key.TabID)
	require.ErrorIs(t, err, store.ErrNotFound)
}
