package sqlite

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
)

func TestSQLiteStore(t *testing.T) {
	st, err := OpenTestable(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	suite := &storetest.Suite{
		NewStore: func(t *testing.T) store.TestableStore {
			t.Helper()
			// Re-migrate first in case a migrator test rolled back the schema.
			err := st.Migrator().Migrate(context.Background())
			require.NoError(t, err)
			err = st.TestHelper().TruncateAll(context.Background())
			require.NoError(t, err)
			// After the subtest's writes (cleanup runs before the next
			// NewStore truncates), walk every DATETIME column of every table
			// and assert the canonical on-disk layout -- so ANY store write
			// path the suite exercises that forgets its strftime wrap fails
			// here, not as a silent row drop in production.
			t.Cleanup(func() {
				require.NoError(t, CheckCanonicalTimestamps(context.Background(), st))
			})
			return st
		},
	}
	suite.Run(t)
}

func TestSQLitePingFailsAfterClose(t *testing.T) {
	t.Parallel()
	st, err := OpenTestable(":memory:")
	require.NoError(t, err)
	require.NoError(t, st.Ping(context.Background()))
	require.NoError(t, st.Close())
	require.Error(t, st.Ping(context.Background()))
}

func TestSQLiteBulkRevocationEventsInsertChunksAcrossLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := OpenTestable(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	user := storetest.SeedUser(t, st, "bulk-rev-user")

	total := sqlutil.RevocationEventsInsertChunkSize + 5
	events := make([]store.CredentialEvent, total)
	for i := range events {
		events[i] = store.CredentialEvent{
			Kind:             store.RevocationEventKindAPITokenNarrowed,
			SubjectID:        fmt.Sprintf("tok-%04d", i),
			UserID:           user.ID,
			PolicyGeneration: 7,
		}
	}

	conn := st.RevocationEvents().(*revocationEventStore).conn
	// Empty slice is a no-op.
	require.NoError(t, emitCredentialEvents(ctx, conn, nil))
	// Multi-chunk insert persists all 505 events cleanly.
	require.NoError(t, emitCredentialEvents(ctx, conn, events))

	published, err := st.RevocationEvents().PublishPending(ctx, int32(total+10))
	require.NoError(t, err)
	assert.EqualValues(t, total, published)

	got, err := st.RevocationEvents().ListPublishedAfter(ctx, 0, int32(total+10))
	require.NoError(t, err)
	require.Len(t, got, total)
	seen := make(map[string]struct{}, total)
	for _, ev := range got {
		seen[ev.Event.SubjectID] = struct{}{}
		assert.Equal(t, store.RevocationEventKindAPITokenNarrowed, ev.Event.Kind)
		assert.Equal(t, int64(7), ev.Event.PolicyGeneration)
	}
	assert.Len(t, seen, total)
	assert.Contains(t, seen, "tok-0000")
	assert.Contains(t, seen, fmt.Sprintf("tok-%04d", total-1))
}
