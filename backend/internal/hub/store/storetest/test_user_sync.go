package storetest

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *Suite) testUserSync(t *testing.T) {
	ctx := context.Background()

	t.Run("only committed layout writes advance the layout revision", func(t *testing.T) {
		st := s.NewStore(t)
		owner := userid.MustNew(SeedUser(t, st, "layout-owner").ID)
		other := userid.MustNew(SeedUser(t, st, "other-owner").ID)
		_, err := st.UserSync().EnsureAndLockRev(ctx, other)
		require.NoError(t, err)
		for i := range 3 {
			_, err := st.UserSync().EnsureAndBumpRev(ctx, owner)
			require.NoError(t, err)
			if i == 1 {
				err = st.RunInTransaction(ctx, func(tx store.Store) error {
					if err := tx.UserSync().MarkLayoutRev(ctx, owner); err != nil {
						return err
					}
					return store.ErrInvalidArgument
				})
				require.ErrorIs(t, err, store.ErrInvalidArgument)
			} else {
				require.NoError(t, st.UserSync().MarkLayoutRev(ctx, owner))
			}
			rev, err := st.UserSync().GetLastLayoutRev(ctx, owner)
			require.NoError(t, err)
			assert.Equal(t, []uint64{1, 1, 3}[i], rev)
		}
		rev, err := st.UserSync().GetLastLayoutRev(ctx, other)
		require.NoError(t, err)
		assert.Zero(t, rev)
	})
	t.Run("monotonic rev and concurrent bumps", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sync-rev-user")
		uid := userid.MustNew(user.ID)

		rev, err := st.UserSync().GetRev(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, uint64(0), rev)

		rev1, err := st.UserSync().EnsureAndBumpRev(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, uint64(1), rev1)

		rev2, err := st.UserSync().EnsureAndBumpRev(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, uint64(2), rev2)

		got, err := st.UserSync().GetRev(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, uint64(2), got)

		const workers = 6
		runConcurrentBumps := func(label string, startRev uint64, bump func() (uint64, error)) {
			var wg sync.WaitGroup
			errs := make(chan error, workers)
			revs := make(chan uint64, workers)
			for range workers {
				wg.Go(func() {
					r, err := bump()
					if err != nil {
						errs <- err
						return
					}
					revs <- r
				})
			}
			wg.Wait()
			close(errs)
			close(revs)
			for err := range errs {
				require.NoError(t, err, label)
			}
			seen := map[uint64]bool{}
			for r := range revs {
				assert.False(t, seen[r], "duplicate rev %d under %s", r, label)
				assert.Greater(t, r, startRev, "%s returned rev %d <= start %d", label, r, startRev)
				assert.LessOrEqual(t, r, startRev+workers, "%s returned rev %d > expected max %d", label, r, startRev+workers)
				seen[r] = true
			}
			assert.Len(t, seen, workers, label)
			finalRev, err := st.UserSync().GetRev(ctx, uid)
			require.NoError(t, err)
			assert.Equal(t, startRev+workers, finalRev, label)
		}

		nextRev := uint64(2)
		runConcurrentBumps("concurrent non-transactional bumps", nextRev, func() (uint64, error) {
			return st.UserSync().EnsureAndBumpRev(ctx, uid)
		})
		nextRev += workers

		if s.ConcurrentWriteTransactions {
			runConcurrentBumps("concurrent transactional bumps", nextRev, func() (uint64, error) {
				var r uint64
				err := st.RunInTransaction(ctx, func(tx store.Store) error {
					var txErr error
					r, txErr = tx.UserSync().EnsureAndBumpRev(ctx, uid)
					return txErr
				})
				return r, err
			})
		}
	})

	t.Run("lane client acks monotonicity prefix scan and pruning", func(t *testing.T) {
		st := s.NewStore(t)
		userA := SeedUser(t, st, "sync-ack-a")
		userB := SeedUser(t, st, "sync-ack-b")
		uidA := userid.MustNew(userA.ID)
		uidB := userid.MustNew(userB.ID)

		base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

		// Out-of-order upserts must never regress last_client_seq.
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidA, "tab1:layout", 5, base))
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidA, "tab1:layout", 3, base.Add(time.Minute)))
		seq, err := st.UserSync().GetClientAck(ctx, uidA, "tab1:layout")
		require.NoError(t, err)
		assert.Equal(t, uint64(5), seq)

		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidA, "tab1:prefs", 2, base.Add(2*time.Minute)))
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidA, "tab10:layout", 9, base.Add(2*time.Minute)))
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidB, "tab1:layout", 99, base.Add(2*time.Minute)))

		// Half-open prefix scan for "tab1:" must return tab1:layout and tab1:prefs only (not tab10:layout or userB).
		acks, err := st.UserSync().ListClientAcksByPrefix(ctx, uidA, "tab1:", "tab1;")
		require.NoError(t, err)
		require.Len(t, acks, 2)
		assert.Equal(t, "tab1:layout", acks[0].ClientID)
		assert.Equal(t, uint64(5), acks[0].LastClientSeq)
		assert.Equal(t, "tab1:prefs", acks[1].ClientID)
		assert.Equal(t, uint64(2), acks[1].LastClientSeq)

		// PruneClientAcksBefore removes only rows older than cutoff across all users.
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidA, "old-tab:layout", 1, base.Add(-10*24*time.Hour)))
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, uidB, "old-tab-b:prefs", 4, base.Add(-9*24*time.Hour)))
		pruned, err := st.UserSync().PruneClientAcksBefore(ctx, base.Add(-7*24*time.Hour))
		require.NoError(t, err)
		assert.Equal(t, int64(2), pruned)

		oldSeq, err := st.UserSync().GetClientAck(ctx, uidA, "old-tab:layout")
		require.NoError(t, err)
		assert.Equal(t, uint64(0), oldSeq)
		liveSeq, err := st.UserSync().GetClientAck(ctx, uidA, "tab1:layout")
		require.NoError(t, err)
		assert.Equal(t, uint64(5), liveSeq)
	})

	t.Run("zero owner and invalid args rejected", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sync-invalid")
		uid := userid.MustNew(user.ID)

		_, err := st.UserSync().EnsureAndBumpRev(ctx, userid.UserID{})
		assert.ErrorIs(t, err, store.ErrInvalidArgument)

		rev, err := st.UserSync().GetRev(ctx, userid.UserID{})
		require.NoError(t, err)
		assert.Equal(t, uint64(0), rev)

		assert.ErrorIs(t, st.UserSync().UpsertClientAck(ctx, userid.UserID{}, "tab1:layout", 1, time.Now()), store.ErrInvalidArgument)
		assert.ErrorIs(t, st.UserSync().UpsertClientAck(ctx, uid, "", 1, time.Now()), store.ErrInvalidArgument)
		assert.ErrorIs(t, st.UserSync().UpsertClientAck(ctx, uid, "tab1:layout", math.MaxInt64+1, time.Now()), store.ErrInvalidArgument)

		acks, err := st.UserSync().ListClientAcksByPrefix(ctx, userid.UserID{}, "a:", "a;")
		require.NoError(t, err)
		assert.Empty(t, acks)
	})

	t.Run("ListCommandReceiptsByKeys batches and isolates owners", func(t *testing.T) {
		st := s.NewStore(t)
		userA := SeedUser(t, st, "receipts-batch-a")
		userB := SeedUser(t, st, "receipts-batch-b")
		uidA := userid.MustNew(userA.ID)
		uidB := userid.MustNew(userB.ID)
		exp := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

		h1 := make([]byte, 32)
		h1[0] = 1
		h2 := make([]byte, 32)
		h2[0] = 2
		hb := make([]byte, 32)
		hb[0] = 3
		require.NoError(t, st.CommandReceipts().InsertCommandReceipt(ctx, store.InsertCommandReceiptParams{
			UserID: uidA, IdempotencyKey: "k1", PrincipalID: "p1",
			RequestHash: h1, ResponsePayload: []byte("r1"), ExpiresAt: exp,
		}))
		require.NoError(t, st.CommandReceipts().InsertCommandReceipt(ctx, store.InsertCommandReceiptParams{
			UserID: uidA, IdempotencyKey: "k2", PrincipalID: "p1",
			RequestHash: h2, ResponsePayload: []byte("r2"), ExpiresAt: exp,
		}))
		require.NoError(t, st.CommandReceipts().InsertCommandReceipt(ctx, store.InsertCommandReceiptParams{
			UserID: uidB, IdempotencyKey: "k1", PrincipalID: "p2",
			RequestHash: hb, ResponsePayload: []byte("rb"), ExpiresAt: exp,
		}))

		rows, err := st.CommandReceipts().ListCommandReceiptsByKeys(ctx, uidA, []string{"k1", "k2", "missing"})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		byKey := map[string]store.CommandReceipt{}
		for _, r := range rows {
			byKey[r.IdempotencyKey] = r
		}
		assert.Equal(t, []byte("r1"), byKey["k1"].ResponsePayload)
		assert.Equal(t, []byte("r2"), byKey["k2"].ResponsePayload)

		empty, err := st.CommandReceipts().ListCommandReceiptsByKeys(ctx, uidA, nil)
		require.NoError(t, err)
		assert.Empty(t, empty)
	})
}
