package storetest

import (
	"slices"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testPendingLifecycleOwners(t *testing.T) {
	st := s.NewStore(t)
	outbox := st.LifecycleOutbox()
	owners := []string{
		SeedUser(t, st, "outbox-a").ID,
		SeedUser(t, st, "outbox-b").ID,
		SeedUser(t, st, "outbox-c").ID,
		SeedUser(t, st, "outbox-d").ID,
	}
	slices.Sort(owners)
	insert := func(owner string) {
		t.Helper()
		require.NoError(t, outbox.Insert(t.Context(), store.InsertLifecycleOutboxParams{
			UserID: userid.MustNew(owner), OpType: leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_DELETE,
			Payload: []byte("workspace lifecycle payload"),
		}))
	}
	for i := len(owners) - 1; i >= 0; i-- {
		insert(owners[i])
	}
	insert(owners[0])
	consumed, err := outbox.ListPending(t.Context(), store.ListPendingLifecycleOutboxParams{
		UserID: userid.MustNew(owners[1]), Limit: 1,
	})
	require.NoError(t, err)
	require.Len(t, consumed, 1)
	require.NoError(t, outbox.MarkConsumed(t.Context(), store.MarkLifecycleOutboxConsumedParams{
		ID: consumed[0].ID, ConsumedAt: time.Now(),
	}))

	first, err := outbox.ListPendingLifecycleOwners(t.Context(), "", 2)
	require.NoError(t, err)
	require.Equal(t, []string{owners[0], owners[2]}, first)
	next, err := outbox.ListPendingLifecycleOwners(t.Context(), first[1], 2)
	require.NoError(t, err)
	require.Equal(t, []string{owners[3]}, next)
	end, err := outbox.ListPendingLifecycleOwners(t.Context(), next[0], 2)
	require.NoError(t, err)
	require.Empty(t, end)
}
