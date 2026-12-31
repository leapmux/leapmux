package storetest

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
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
	input := store.InsertWorkerTabPublicationParams{WorkerTabPublicationKey: key, RequestHash: bytes.Repeat([]byte{1}, 32), ResponsePayload: []byte("published")}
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
	_, err = st.WorkerTabPublications().GetByTabID(t.Context(), key.UserID, key.TabID)
	require.ErrorIs(t, err, store.ErrNotFound, "a receipt goes away with its Worker, which can no longer ask for it")
	require.NoError(t, st.TestHelper().SetDeletedAt(t.Context(), store.EntityWorkers, collision.WorkerID, time.Now().Add(-2*time.Hour)))
	deletedWorkers, err = st.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedWorkers)

	// The Hub deletes the Workers of a user before the user, so only the Worker of
	// another account can still hold a receipt of this owner.
	surviving := input
	surviving.WorkerID = SeedWorker(t, st, other.ID).ID
	require.NoError(t, st.WorkerTabPublications().Insert(t.Context(), surviving))
	require.NoError(t, st.Users().Delete(t.Context(), owner.ID))
	deletedOwners, err := st.Cleanup().HardDeleteUsersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedOwners)
	_, err = st.WorkerTabPublications().GetByTabID(t.Context(), key.UserID, key.TabID)
	require.ErrorIs(t, err, store.ErrNotFound)
}

// A receipt is retired when it has no live tab. Only the receipts of one owner
// on one Worker are listed and deleted, and a live tab keeps its receipt, also
// when the caller asks for the deletion.
func (s *Suite) testRetiredWorkerTabPublications(t *testing.T) {
	st := s.NewStore(t)
	owner, other := SeedUser(t, st, "retired-owner"), SeedUser(t, st, "retired-other")
	ownerID, otherID := userid.MustNew(owner.ID), userid.MustNew(other.ID)
	worker, second := SeedWorker(t, st, owner.ID), SeedWorker(t, st, owner.ID)
	workspace := SeedWorkspace(t, st, owner.ID)
	publish := func(userID userid.UserID, workerID, tabID string) store.WorkerTabPublicationKey {
		key := store.WorkerTabPublicationKey{UserID: userID, WorkerID: workerID, TabID: tabID}
		require.NoError(t, st.WorkerTabPublications().Insert(t.Context(), store.InsertWorkerTabPublicationParams{
			WorkerTabPublicationKey: key,
			RequestHash:             bytes.Repeat([]byte{1}, 32), ResponsePayload: []byte("published"),
		}))
		return key
	}
	exists := func(key store.WorkerTabPublicationKey) bool {
		_, err := st.WorkerTabPublications().Get(t.Context(), key)
		if errors.Is(err, store.ErrNotFound) {
			return false
		}
		require.NoError(t, err)
		return true
	}
	open := publish(ownerID, worker.ID, "open")
	closed, unasked := publish(ownerID, worker.ID, "closed"), publish(ownerID, worker.ID, "unasked")
	elsewhere := publish(ownerID, second.ID, "elsewhere")
	// Another user can have a tab with the ID of the open tab. That tab is not
	// live for the other user, and its receipt belongs to that user only.
	foreign := publish(otherID, worker.ID, "open")
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: ownerID, NodeID: "tile", WorkspaceID: workspace, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID: ownerID, TabID: "open", WorkspaceID: workspace, TileID: "tile", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
		WorkerID: worker.ID, Position: "a", UpdatedRev: 1,
	}))

	retired, err := st.WorkerTabPublications().ListRetiredTabIDs(t.Context(), ownerID, worker.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"closed", "unasked"}, retired)
	retired, err = st.WorkerTabPublications().ListRetiredTabIDs(t.Context(), otherID, worker.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"open"}, retired)
	for _, invalid := range []struct {
		owner    userid.UserID
		workerID string
	}{{userid.UserID{}, worker.ID}, {ownerID, ""}} {
		retired, err = st.WorkerTabPublications().ListRetiredTabIDs(t.Context(), invalid.owner, invalid.workerID)
		require.NoError(t, err)
		assert.Empty(t, retired)
		require.ErrorIs(t, st.WorkerTabPublications().DeleteRetired(t.Context(), invalid.owner, invalid.workerID, []string{"closed"}), store.ErrInvalidArgument)
	}

	require.NoError(t, st.WorkerTabPublications().DeleteRetired(t.Context(), ownerID, worker.ID, nil))
	assert.True(t, exists(closed), "an empty list deletes nothing")
	require.NoError(t, st.WorkerTabPublications().DeleteRetired(t.Context(), ownerID, worker.ID, []string{"open", "closed", "elsewhere", "absent"}))
	assert.False(t, exists(closed))
	assert.True(t, exists(open), "a live tab keeps its receipt")
	assert.True(t, exists(unasked))
	assert.True(t, exists(elsewhere), "the receipt of another Worker stays")
	assert.True(t, exists(foreign), "the receipt of another user stays")

	// A list that needs more than one statement deletes its first and its last ID.
	many := make([]string, 2*sqlutil.TabIDsPerDelete+1)
	for i := range many {
		many[i] = fmt.Sprintf("many-%d", i)
	}
	first, last := publish(ownerID, worker.ID, many[0]), publish(ownerID, worker.ID, many[len(many)-1])
	require.NoError(t, st.WorkerTabPublications().DeleteRetired(t.Context(), ownerID, worker.ID, many))
	assert.False(t, exists(first))
	assert.False(t, exists(last))
	assert.True(t, exists(unasked))

	// Replacement receipts stay out of ordinary retired inventory pruning,
	// keep their live rows on expiry sweeps, and expire in batches once retired.
	publishKind := func(tabID string, kind store.WorkerTabPublicationReceiptKind) store.WorkerTabPublicationKey {
		key := store.WorkerTabPublicationKey{UserID: ownerID, WorkerID: worker.ID, TabID: tabID}
		require.NoError(t, st.WorkerTabPublications().Insert(t.Context(), store.InsertWorkerTabPublicationParams{
			WorkerTabPublicationKey: key,
			RequestHash:             bytes.Repeat([]byte{2}, 32),
			ReceiptKind:             kind,
			ResponsePayload:         []byte("replaced"),
		}))
		return key
	}
	liveReplacement := publishKind("live-replacement", store.WorkerTabPublicationReceiptKindReplacement)
	retiredReplacementA := publishKind("retired-replacement-a", store.WorkerTabPublicationReceiptKindReplacement)
	retiredReplacementB := publishKind("retired-replacement-b", store.WorkerTabPublicationReceiptKindReplacement)
	require.NoError(t, st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID: ownerID, TabID: "live-replacement", WorkspaceID: workspace, TileID: "tile", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
		WorkerID: worker.ID, Position: "b", UpdatedRev: 2,
	}))

	gotReplacement, err := st.WorkerTabPublications().Get(t.Context(), retiredReplacementA)
	require.NoError(t, err)
	assert.Equal(t, store.WorkerTabPublicationReceiptKindReplacement, gotReplacement.ReceiptKind)

	retired, err = st.WorkerTabPublications().ListRetiredTabIDs(t.Context(), ownerID, worker.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"unasked"}, retired)
	require.NoError(t, st.WorkerTabPublications().DeleteRetired(t.Context(), ownerID, worker.ID, []string{"retired-replacement-a", "retired-replacement-b"}))
	assert.True(t, exists(retiredReplacementA))
	assert.True(t, exists(retiredReplacementB))

	now := time.Now().UTC()
	deleted, err := st.WorkerTabPublications().DeleteExpiredRetiredReplacements(t.Context(), now.Add(-time.Hour), 256)
	require.NoError(t, err)
	assert.Zero(t, deleted)
	deleted, err = st.WorkerTabPublications().DeleteExpiredRetiredReplacements(t.Context(), now.Add(time.Hour), 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	deleted, err = st.WorkerTabPublications().DeleteExpiredRetiredReplacements(t.Context(), now.Add(time.Hour), 256)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	assert.False(t, exists(retiredReplacementA))
	assert.False(t, exists(retiredReplacementB))
	assert.True(t, exists(liveReplacement), "a live replacement tab keeps its receipt")
	assert.True(t, exists(unasked), "ordinary publication receipts are untouched by replacement expiry")
}
