package storetest

import (
	"bytes"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// accountKeyFingerprint is a fingerprint that belongs to no key.
func accountKeyFingerprint(fill string) string { return strings.Repeat(fill, 64) }

// accountKeyEnvelope is a sealed keyring of the smallest valid size.
func accountKeyEnvelope(workerID string, fill byte) store.WorkerEnvelope {
	return store.WorkerEnvelope{WorkerID: workerID, SealedKeyring: bytes.Repeat([]byte{fill}, 1722)}
}

func advanceAccountKey(st store.Store, p store.AccountKeyAdvance) (*store.AccountKeyHead, error) {
	var head *store.AccountKeyHead
	err := st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		head, err = store.AdvanceAccountKey(ctx, tx, p)
		return err
	})
	return head, err
}

func putWorkerAccountKeys(st store.Store, p store.AccountKeyDelivery) error {
	return st.RunInTransaction(ctx, func(tx store.Store) error {
		return store.PutWorkerAccountKeys(ctx, tx, p)
	})
}

// envelopeFills returns the epoch and the first byte of each envelope of a Worker.
func envelopeFills(t *testing.T, st store.Store, owner userid.UserID, workerID string) map[uint32]byte {
	t.Helper()
	envelopes, err := st.AccountKeys().ListEnvelopes(ctx, owner, workerID)
	require.NoError(t, err)
	out := make(map[uint32]byte, len(envelopes))
	last := uint32(0)
	for _, envelope := range envelopes {
		assert.Equal(t, workerID, envelope.WorkerID)
		assert.Greater(t, envelope.Epoch, last, "the oldest epoch comes first")
		last = envelope.Epoch
		out[envelope.Epoch] = envelope.SealedKeyring[0]
	}
	return out
}

func (s *Suite) testAccountKeys(t *testing.T) {
	t.Run("two concurrent advances from nothing give one head", func(t *testing.T) {
		st := s.NewStore(t)
		owner := userid.MustNew(SeedUser(t, st, "key-first-owner").ID)
		s.expectOneWinner(t, st, store.AccountKeyAdvance{UserID: owner})
		head, err := st.AccountKeys().GetHead(ctx, owner)
		require.NoError(t, err)
		assert.EqualValues(t, 1, head.CurrentEpoch)
		assert.EqualValues(t, 1, head.FirstEpoch)
		assert.False(t, head.RotationRequired)
	})

	t.Run("two concurrent advances of an existing head give one epoch", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "key-next-owner")
		owner := userid.MustNew(user.ID)
		worker := SeedWorker(t, st, user.ID)
		_, err := advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint("1")})
		require.NoError(t, err)
		s.expectOneWinner(t, st, store.AccountKeyAdvance{
			UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("1"),
			Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(worker.ID, 1)},
		})
		head, err := st.AccountKeys().GetHead(ctx, owner)
		require.NoError(t, err)
		assert.EqualValues(t, 2, head.CurrentEpoch)
	})

	t.Run("an advance needs the current head and at least one Worker", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "key-guard-owner")
		owner := userid.MustNew(user.ID)
		worker := SeedWorker(t, st, user.ID)
		_, err := st.AccountKeys().GetHead(ctx, owner)
		require.ErrorIs(t, err, store.ErrNotFound)
		_, err = advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("0"), KeyFingerprint: accountKeyFingerprint("1")})
		require.ErrorIs(t, err, store.ErrConflict, "no head exists")
		require.ErrorIs(t, putWorkerAccountKeys(st, store.AccountKeyDelivery{UserID: owner, Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(worker.ID, 1)}}), store.ErrConflict,
			"an envelope without a head has no epoch")

		_, err = advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint("1")})
		require.NoError(t, err, "the first key needs no Worker")
		next := store.AccountKeyAdvance{
			UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("1"), KeyFingerprint: accountKeyFingerprint("2"),
			Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(worker.ID, 1)},
		}
		alone := next
		alone.Envelopes = nil
		_, err = advanceAccountKey(st, alone)
		require.ErrorIs(t, err, store.ErrAccountKeyNeedsWorker)
		for name, change := range map[string]func(*store.AccountKeyAdvance){
			"no expected head":    func(p *store.AccountKeyAdvance) { p.ExpectedEpoch, p.ExpectedKeyFingerprint = 0, "" },
			"another epoch":       func(p *store.AccountKeyAdvance) { p.ExpectedEpoch = 2 },
			"another fingerprint": func(p *store.AccountKeyAdvance) { p.ExpectedKeyFingerprint = accountKeyFingerprint("2") },
		} {
			stale := next
			change(&stale)
			_, err := advanceAccountKey(st, stale)
			require.ErrorIs(t, err, store.ErrConflict, name)
		}
		_, err = advanceAccountKey(st, store.AccountKeyAdvance{KeyFingerprint: accountKeyFingerprint("1")})
		require.ErrorIs(t, err, store.ErrInvalidArgument, "a zero user id addresses no account")
		assert.Empty(t, envelopeFills(t, st, owner, worker.ID), "no refused advance stored an envelope")
		_, err = advanceAccountKey(st, next)
		require.NoError(t, err)
	})

	t.Run("an advance stores no envelope for a Worker of another user or a removed one", func(t *testing.T) {
		st := s.NewStore(t)
		user, other := SeedUser(t, st, "key-worker-owner"), SeedUser(t, st, "key-worker-other")
		owner := userid.MustNew(user.ID)
		mine, foreign, removed := SeedWorker(t, st, user.ID), SeedWorker(t, st, other.ID), SeedWorker(t, st, user.ID)
		require.NoError(t, st.Workers().MarkDeleted(ctx, removed.ID))
		for name, workerID := range map[string]string{"a foreign Worker": foreign.ID, "a removed Worker": removed.ID, "an unknown Worker": "no-such-worker"} {
			envelopes := []store.WorkerEnvelope{accountKeyEnvelope(mine.ID, 1), accountKeyEnvelope(workerID, 1)}
			_, err := advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint("1"), Envelopes: envelopes})
			require.ErrorIs(t, err, store.ErrNotFound, name)
			_, err = st.AccountKeys().GetHead(ctx, owner)
			require.ErrorIs(t, err, store.ErrNotFound, "%s: the whole advance is refused", name)
			assert.Empty(t, envelopeFills(t, st, owner, mine.ID), name)
		}
		_, err := advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint("1")})
		require.NoError(t, err)
		err = putWorkerAccountKeys(st, store.AccountKeyDelivery{
			UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("1"),
			Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(mine.ID, 1), accountKeyEnvelope(foreign.ID, 1)},
		})
		require.ErrorIs(t, err, store.ErrNotFound)
		assert.Empty(t, envelopeFills(t, st, owner, mine.ID))
	})

	t.Run("each removal of a Worker deletes its envelopes and requires a rotation", func(t *testing.T) {
		for name, remove := range map[string]func(st store.Store, owner userid.UserID, workerID string) error{
			"Deregister": func(st store.Store, owner userid.UserID, workerID string) error {
				_, err := st.Workers().Deregister(ctx, store.DeregisterWorkerParams{ID: workerID, RegisteredBy: owner})
				return err
			},
			"ForceDeregister": func(st store.Store, _ userid.UserID, workerID string) error {
				_, err := st.Workers().ForceDeregister(ctx, workerID)
				return err
			},
			"MarkDeleted": func(st store.Store, _ userid.UserID, workerID string) error {
				return st.Workers().MarkDeleted(ctx, workerID)
			},
		} {
			t.Run(name, func(t *testing.T) {
				st := s.NewStore(t)
				user, other := SeedUser(t, st, "key-remove-owner"), SeedUser(t, st, "key-remove-other")
				owner, otherOwner := userid.MustNew(user.ID), userid.MustNew(other.ID)
				gone, kept, withoutHead := SeedWorker(t, st, user.ID), SeedWorker(t, st, user.ID), SeedWorker(t, st, user.ID)
				require.NoError(t, remove(st, owner, withoutHead.ID), "a removal without a head changes no head")

				_, err := advanceAccountKey(st, store.AccountKeyAdvance{
					UserID: owner, KeyFingerprint: accountKeyFingerprint("1"),
					Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(gone.ID, 1), accountKeyEnvelope(kept.ID, 2)},
				})
				require.NoError(t, err)
				_, err = advanceAccountKey(st, store.AccountKeyAdvance{UserID: otherOwner, KeyFingerprint: accountKeyFingerprint("2")})
				require.NoError(t, err)

				require.NoError(t, remove(st, owner, gone.ID))
				assert.Empty(t, envelopeFills(t, st, owner, gone.ID))
				assert.Equal(t, map[uint32]byte{1: 2}, envelopeFills(t, st, owner, kept.ID))
				head, err := st.AccountKeys().GetHead(ctx, owner)
				require.NoError(t, err)
				assert.True(t, head.RotationRequired)
				otherHead, err := st.AccountKeys().GetHead(ctx, otherOwner)
				require.NoError(t, err)
				assert.False(t, otherHead.RotationRequired, "the head of another user stays")

				_, err = advanceAccountKey(st, store.AccountKeyAdvance{
					UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("1"), KeyFingerprint: accountKeyFingerprint("3"),
					Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(kept.ID, 3)},
				})
				require.NoError(t, err)
				head, err = st.AccountKeys().GetHead(ctx, owner)
				require.NoError(t, err)
				assert.False(t, head.RotationRequired, "the advance is the rotation")

				require.NoError(t, remove(st, owner, gone.ID), "a second removal changes nothing")
				head, err = st.AccountKeys().GetHead(ctx, owner)
				require.NoError(t, err)
				assert.False(t, head.RotationRequired)
			})
		}
	})

	t.Run("an advance and a removal at the same time always end with a required rotation or without the envelope", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "key-race-owner")
		owner := userid.MustNew(user.ID)
		worker := SeedWorker(t, st, user.ID)
		_, err := advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint("1")})
		require.NoError(t, err)

		var wg sync.WaitGroup
		var advanceErr, removeErr error
		wg.Go(func() {
			_, advanceErr = advanceAccountKey(st, store.AccountKeyAdvance{
				UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("1"), KeyFingerprint: accountKeyFingerprint("2"),
				Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(worker.ID, 1)},
			})
		})
		wg.Go(func() {
			// Every deregistration takes the lock of the user first.
			removeErr = st.RunInTransaction(ctx, func(tx store.Store) error {
				if _, err := tx.UserSync().EnsureAndLockRev(ctx, owner); err != nil {
					return err
				}
				_, err := tx.Workers().Deregister(ctx, store.DeregisterWorkerParams{ID: worker.ID, RegisteredBy: owner})
				return err
			})
		})
		wg.Wait()
		require.NoError(t, removeErr)
		if advanceErr != nil {
			require.ErrorIs(t, advanceErr, store.ErrNotFound)
		}
		head, err := st.AccountKeys().GetHead(ctx, owner)
		require.NoError(t, err)
		assert.True(t, head.RotationRequired)
		assert.Empty(t, envelopeFills(t, st, owner, worker.ID))
	})

	t.Run("an envelope of a later epoch replaces those of its line, and Start Over keeps the earlier ones", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "key-line-owner")
		owner := userid.MustNew(user.ID)
		online, offline := SeedWorker(t, st, user.ID), SeedWorker(t, st, user.ID)
		advance := func(epoch uint32, startOver bool, envelopes ...store.WorkerEnvelope) *store.AccountKeyHead {
			t.Helper()
			p := store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint(string('1' + rune(epoch))), StartOver: startOver, Envelopes: envelopes}
			if epoch > 0 {
				p.ExpectedEpoch, p.ExpectedKeyFingerprint = epoch, accountKeyFingerprint(string('0'+rune(epoch)))
			}
			head, err := advanceAccountKey(st, p)
			require.NoError(t, err)
			return head
		}
		advance(0, false, accountKeyEnvelope(online.ID, 1), accountKeyEnvelope(offline.ID, 1))
		withoutKey, err := st.AccountKeys().ListWorkerIDsWithoutKey(ctx, owner, 1)
		require.NoError(t, err)
		assert.Empty(t, withoutKey)

		head := advance(1, false, accountKeyEnvelope(online.ID, 2))
		assert.EqualValues(t, 1, head.FirstEpoch)
		assert.Equal(t, map[uint32]byte{2: 2}, envelopeFills(t, st, owner, online.ID), "the new envelope contains the older key")
		assert.Equal(t, map[uint32]byte{1: 1}, envelopeFills(t, st, owner, offline.ID))
		withoutKey, err = st.AccountKeys().ListWorkerIDsWithoutKey(ctx, owner, 2)
		require.NoError(t, err)
		assert.Equal(t, []string{offline.ID}, withoutKey)

		head = advance(2, true, accountKeyEnvelope(online.ID, 3), accountKeyEnvelope(offline.ID, 3))
		assert.EqualValues(t, 3, head.FirstEpoch)
		assert.Equal(t, map[uint32]byte{2: 2, 3: 3}, envelopeFills(t, st, owner, online.ID))
		assert.Equal(t, map[uint32]byte{1: 1, 3: 3}, envelopeFills(t, st, owner, offline.ID))

		head = advance(3, false, accountKeyEnvelope(online.ID, 4), accountKeyEnvelope(offline.ID, 4))
		assert.EqualValues(t, 3, head.FirstEpoch)
		assert.Equal(t, map[uint32]byte{2: 2, 4: 4}, envelopeFills(t, st, owner, online.ID))
		assert.Equal(t, map[uint32]byte{1: 1, 4: 4}, envelopeFills(t, st, owner, offline.ID), "an offline Worker still gets the line before the Start Over")

		require.NoError(t, putWorkerAccountKeys(st, store.AccountKeyDelivery{
			UserID: owner, ExpectedEpoch: 4, ExpectedKeyFingerprint: accountKeyFingerprint("4"), Envelopes: []store.WorkerEnvelope{accountKeyEnvelope(online.ID, 9)},
		}))
		assert.Equal(t, map[uint32]byte{2: 2, 4: 9}, envelopeFills(t, st, owner, online.ID), "a second envelope of one epoch replaces the first one")
	})

	t.Run("Start Over needs no Worker", func(t *testing.T) {
		st := s.NewStore(t)
		owner := userid.MustNew(SeedUser(t, st, "key-over-owner").ID)
		_, err := advanceAccountKey(st, store.AccountKeyAdvance{UserID: owner, KeyFingerprint: accountKeyFingerprint("1")})
		require.NoError(t, err)
		head, err := advanceAccountKey(st, store.AccountKeyAdvance{
			UserID: owner, ExpectedEpoch: 1, ExpectedKeyFingerprint: accountKeyFingerprint("1"), KeyFingerprint: accountKeyFingerprint("2"), StartOver: true,
		})
		require.NoError(t, err)
		assert.EqualValues(t, 2, head.FirstEpoch)
	})

	t.Run("no call reads or writes a key without a user", func(t *testing.T) {
		keys := s.NewStore(t).AccountKeys()
		var nobody userid.UserID
		head := store.AccountKeyHead{CurrentEpoch: 1, FirstEpoch: 1, KeyFingerprint: accountKeyFingerprint("1")}
		_, err := keys.GetHead(ctx, nobody)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		require.ErrorIs(t, keys.CreateHead(ctx, head), store.ErrInvalidArgument)
		_, err = keys.AdvanceHead(ctx, store.AdvanceAccountKeyHeadParams{Head: head})
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		require.ErrorIs(t, keys.PutEnvelope(ctx, nobody, store.WorkerSealedAccountKey{WorkerID: "worker", Epoch: 1, SealedKeyring: make([]byte, 2000)}), store.ErrInvalidArgument)
		require.ErrorIs(t, keys.DeleteEnvelopesFrom(ctx, nobody, "worker", 1), store.ErrInvalidArgument)
		_, err = keys.ListEnvelopes(ctx, nobody, "worker")
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		_, err = keys.ListWorkerIDsWithoutKey(ctx, nobody, 1)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
	})

	t.Run("no epoch follows the last one", func(t *testing.T) {
		st := s.NewStore(t)
		owner := userid.MustNew(SeedUser(t, st, "key-last-epoch-owner").ID)
		last := store.AccountKeyHead{UserID: owner, CurrentEpoch: math.MaxInt32, FirstEpoch: 1, KeyFingerprint: accountKeyFingerprint("1")}
		require.NoError(t, st.AccountKeys().CreateHead(ctx, last))
		_, err := advanceAccountKey(st, store.AccountKeyAdvance{
			UserID: owner, ExpectedEpoch: last.CurrentEpoch, ExpectedKeyFingerprint: last.KeyFingerprint, KeyFingerprint: accountKeyFingerprint("2"), StartOver: true,
		})
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		head, err := st.AccountKeys().GetHead(ctx, owner)
		require.NoError(t, err)
		assert.EqualValues(t, math.MaxInt32, head.CurrentEpoch)
	})

	t.Run("the schema refuses a malformed row", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "key-schema-owner")
		owner := userid.MustNew(user.ID)
		worker := SeedWorker(t, st, user.ID)
		require.Error(t, st.AccountKeys().CreateHead(ctx, store.AccountKeyHead{UserID: owner, CurrentEpoch: 1, FirstEpoch: 1, KeyFingerprint: "short"}))
		require.Error(t, st.AccountKeys().CreateHead(ctx, store.AccountKeyHead{UserID: owner, CurrentEpoch: 1, FirstEpoch: 2, KeyFingerprint: accountKeyFingerprint("1")}))
		require.Error(t, st.AccountKeys().CreateHead(ctx, store.AccountKeyHead{UserID: owner, KeyFingerprint: accountKeyFingerprint("1")}))
		for _, size := range []int{0, 1721, 65537} {
			require.Error(t, st.AccountKeys().PutEnvelope(ctx, owner, store.WorkerSealedAccountKey{WorkerID: worker.ID, Epoch: 1, SealedKeyring: make([]byte, size)}), "%d bytes", size)
		}
		require.NoError(t, st.AccountKeys().PutEnvelope(ctx, owner, store.WorkerSealedAccountKey{WorkerID: worker.ID, Epoch: 1, SealedKeyring: make([]byte, 65536)}))
	})
}

// expectOneWinner runs the same advance twice at the same time, with two different new
// keys, and requires that one of them wins and the other one sees the conflict.
func (s *Suite) expectOneWinner(t *testing.T, st store.Store, p store.AccountKeyAdvance) {
	t.Helper()
	fingerprints := []string{accountKeyFingerprint("a"), accountKeyFingerprint("b")}
	results := make([]error, len(fingerprints))
	var wg sync.WaitGroup
	for i, fingerprint := range fingerprints {
		wg.Go(func() {
			attempt := p
			attempt.KeyFingerprint = fingerprint
			_, results[i] = advanceAccountKey(st, attempt)
		})
	}
	wg.Wait()
	winner := 0
	if results[0] != nil {
		winner = 1
	}
	require.NoError(t, results[winner], "one advance wins")
	require.ErrorIs(t, results[1-winner], store.ErrConflict, "the other advance sees the conflict")
	head, err := st.AccountKeys().GetHead(ctx, p.UserID)
	require.NoError(t, err)
	assert.Equal(t, fingerprints[winner], head.KeyFingerprint)
}
