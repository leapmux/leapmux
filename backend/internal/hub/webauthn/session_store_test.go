package webauthn

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gowebauthn "github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestSessionStore_LifecycleReplacementAndConsumption(t *testing.T) {
	now := time.Date(2030, 5, 1, 12, 0, 0, 0, time.UTC)
	alice := userid.MustNew("user-alice")
	bob := userid.MustNew("user-bob")

	t.Run("validation and defensive cloning", func(t *testing.T) {
		s := NewSessionStore()

		data := &gowebauthn.SessionData{Challenge: "c"}
		assert.ErrorIs(t, s.Create(CeremonySession{Kind: KindLogin, SessionData: data}), store.ErrInvalidArgument)
		assert.ErrorIs(t, s.Create(CeremonySession{ID: "s1", Kind: KindUnspecified, SessionData: data}), store.ErrInvalidArgument)
		assert.ErrorIs(t, s.Create(CeremonySession{ID: "s1", Kind: KindLogin}), store.ErrInvalidArgument)
		// Only a per-user ceremony has a user. One without a user would escape the
		// replacement that limits its kind.
		for _, kind := range []Kind{KindSignup, KindLogin} {
			assert.ErrorIs(t, s.Create(CeremonySession{ID: "s1", Kind: kind, UserID: alice, SessionData: data}), store.ErrInvalidArgument, kind)
		}
		for _, kind := range []Kind{KindRegister, KindElevation, KindRecovery} {
			assert.ErrorIs(t, s.Create(CeremonySession{ID: "s1", Kind: kind, SessionData: data}), store.ErrInvalidArgument, kind)
		}

		srcData := &gowebauthn.SessionData{
			Challenge:            "chal-1",
			UserID:               []byte("alice-handle"),
			AllowedCredentialIDs: [][]byte{[]byte("cred-1")},
		}
		require.NoError(t, s.Create(CeremonySession{
			ID:          "s1",
			Kind:        KindElevation,
			UserID:      alice,
			SessionData: srcData,
			ExpiresAt:   now.Add(time.Minute),
		}))

		// Mutate caller slices after Create.
		srcData.UserID[0] = 'X'
		srcData.AllowedCredentialIDs[0][0] = 'Y'

		got, ok := s.Get("s1")
		require.True(t, ok)
		assert.Equal(t, []byte("alice-handle"), got.SessionData.UserID)
		assert.Equal(t, []byte("cred-1"), got.SessionData.AllowedCredentialIDs[0])

		// Mutate read copy; stored state must stay intact.
		got.SessionData.UserID[0] = 'Z'
		again, ok := s.Get("s1")
		require.True(t, ok)
		assert.Equal(t, []byte("alice-handle"), again.SessionData.UserID)
	})

	t.Run("atomic per-user kind replacement and concurrent anonymous ceremonies", func(t *testing.T) {
		s := NewSessionStore()

		// Per-user replacement for same (user, kind), keeping other kinds and other users.
		require.NoError(t, s.Create(CeremonySession{
			ID: "alice-elevation-1", Kind: KindElevation, UserID: alice,
			SessionData: &gowebauthn.SessionData{Challenge: "1"}, ExpiresAt: now.Add(time.Minute),
		}))
		require.NoError(t, s.Create(CeremonySession{
			ID: "alice-recovery", Kind: KindRecovery, UserID: alice,
			SessionData: &gowebauthn.SessionData{Challenge: "e1"}, ExpiresAt: now.Add(time.Minute),
		}))
		require.NoError(t, s.Create(CeremonySession{
			ID: "bob-elevation-1", Kind: KindElevation, UserID: bob,
			SessionData: &gowebauthn.SessionData{Challenge: "b1"}, ExpiresAt: now.Add(time.Minute),
		}))
		require.NoError(t, s.Create(CeremonySession{
			ID: "alice-elevation-2", Kind: KindElevation, UserID: alice,
			SessionData: &gowebauthn.SessionData{Challenge: "2"}, ExpiresAt: now.Add(time.Minute),
		}))

		_, ok := s.Get("alice-elevation-1")
		assert.False(t, ok, "prior (alice, KindElevation) must be replaced atomically")
		_, ok = s.Get("alice-elevation-2")
		assert.True(t, ok)
		_, ok = s.Get("alice-recovery")
		assert.True(t, ok, "other kinds for same user must survive")
		_, ok = s.Get("bob-elevation-1")
		assert.True(t, ok, "same kind for another user must survive")

		// Anonymous ceremonies of one kind coexist: they can belong to different people.
		for _, kind := range []Kind{KindSignup, KindLogin} {
			first, second := kind.String()+"-a", kind.String()+"-b"
			for _, id := range []string{first, second} {
				require.NoError(t, s.Create(CeremonySession{
					ID: id, Kind: kind,
					SessionData: &gowebauthn.SessionData{Challenge: id}, ExpiresAt: now.Add(time.Minute),
				}))
			}
			_, ok = s.Get(first)
			assert.True(t, ok, kind)
			_, ok = s.Get(second)
			assert.True(t, ok, kind)
		}
	})

	t.Run("consume expiry boundary, wrong kind, and token mismatch leave ceremony unconsumed", func(t *testing.T) {
		s := NewSessionStore()
		expiry := now.Add(time.Minute)

		require.NoError(t, s.Create(CeremonySession{
			ID: "rec-1", Kind: KindRecovery, UserID: alice, TokenHash: "good-hash",
			SessionData: &gowebauthn.SessionData{Challenge: "r1"}, ExpiresAt: expiry,
		}))

		// Wrong kind does not consume.
		_, err := s.Consume("rec-1", KindRegister, "good-hash", now)
		assert.ErrorIs(t, err, ErrCeremonyInvalid)
		_, ok := s.Get("rec-1")
		assert.True(t, ok)

		// Wrong token hash does not consume.
		_, err = s.Consume("rec-1", KindRecovery, "wrong-hash", now)
		assert.ErrorIs(t, err, ErrCeremonyInvalid)
		_, ok = s.Get("rec-1")
		assert.True(t, ok)

		// Exact expiry instant (ExpiresAt == now) is refused and does not consume.
		_, err = s.Consume("rec-1", KindRecovery, "good-hash", expiry)
		assert.ErrorIs(t, err, ErrCeremonyInvalid)
		_, ok = s.Get("rec-1")
		assert.True(t, ok)

		// Matching kind + token before expiry succeeds once.
		got, err := s.Consume("rec-1", KindRecovery, "good-hash", expiry.Add(-time.Millisecond))
		require.NoError(t, err)
		assert.Equal(t, "r1", got.SessionData.Challenge)

		// Replay fails.
		_, err = s.Consume("rec-1", KindRecovery, "good-hash", expiry.Add(-time.Millisecond))
		assert.ErrorIs(t, err, ErrCeremonyInvalid)
	})

	t.Run("delete expired boundary", func(t *testing.T) {
		s := NewSessionStore()
		for id, expiry := range map[string]time.Time{
			"expired": now.Add(-time.Millisecond), "boundary": now, "live": now.Add(time.Millisecond),
		} {
			require.NoError(t, s.Create(CeremonySession{
				ID: id, Kind: KindSignup, SessionData: &gowebauthn.SessionData{Challenge: id}, ExpiresAt: expiry,
			}))
		}
		assert.EqualValues(t, 1, s.DeleteExpired(now))
		_, ok := s.Get("expired")
		assert.False(t, ok)
		_, ok = s.Get("boundary")
		assert.True(t, ok)
		_, ok = s.Get("live")
		assert.True(t, ok)
	})
}

// A stranger starts sign-ins and sign-ups without an account. They must not use up the
// memory of the hub, and they must not stop the ceremonies of other people.
func TestSessionStore_AnonymousCeremoniesReplaceOnlyTheOldestAnonymousOnes(t *testing.T) {
	t.Parallel()
	expiry := time.Date(2030, 5, 1, 12, 5, 0, 0, time.UTC)
	alice := userid.MustNew("user-alice")
	s := NewSessionStore()
	s.maxAnonymous = 3
	create := func(id string, kind Kind, owner userid.UserID) {
		require.NoError(t, s.Create(CeremonySession{
			ID: id, Kind: kind, UserID: owner,
			SessionData: &gowebauthn.SessionData{Challenge: id}, ExpiresAt: expiry,
		}))
	}
	stored := func(id string) bool {
		_, ok := s.Get(id)
		return ok
	}
	create("alice-elevation", KindElevation, alice)
	create("alice-recovery", KindRecovery, alice)
	create("sign-in-1", KindLogin, userid.UserID{})
	create("sign-up-2", KindSignup, userid.UserID{})
	create("sign-in-3", KindLogin, userid.UserID{})
	assert.True(t, stored("sign-in-1"), "every place is free until the limit")

	create("sign-in-4", KindLogin, userid.UserID{})
	assert.False(t, stored("sign-in-1"), "the oldest one ends first")
	assert.True(t, stored("sign-up-2"))

	// A finished ceremony keeps its place, so its place is the next one to give away.
	_, err := s.Consume("sign-up-2", KindSignup, "", expiry.Add(-time.Minute))
	require.NoError(t, err)
	create("sign-in-5", KindLogin, userid.UserID{})
	for _, id := range []string{"sign-in-3", "sign-in-4", "sign-in-5"} {
		assert.True(t, stored(id), id)
	}

	for i := range 100 {
		create(fmt.Sprintf("flood-%d", i), KindLogin, userid.UserID{})
	}
	assert.False(t, stored("flood-96"))
	for _, id := range []string{"flood-97", "flood-98", "flood-99", "alice-elevation", "alice-recovery"} {
		assert.True(t, stored(id), id)
	}
	assert.Len(t, s.byID, 5, "the flood must leave nothing behind")
	assert.Len(t, s.anonymous, 3)
}

func TestSessionStore_DeleteByUserBeforeGeneration(t *testing.T) {
	now := time.Date(2030, 5, 1, 12, 0, 0, 0, time.UTC)
	userA := userid.MustNew("user-a")
	userB := userid.MustNew("user-b")

	s := NewSessionStore()
	require.NoError(t, s.Create(CeremonySession{
		ID: "a-gen1", Kind: KindRegister, UserID: userA, UserAuthGeneration: 1,
		SessionData: &gowebauthn.SessionData{Challenge: "a1"}, ExpiresAt: now.Add(time.Minute),
	}))
	require.NoError(t, s.Create(CeremonySession{
		ID: "a-gen2", Kind: KindElevation, UserID: userA, UserAuthGeneration: 2,
		SessionData: &gowebauthn.SessionData{Challenge: "a2"}, ExpiresAt: now.Add(time.Minute),
	}))
	require.NoError(t, s.Create(CeremonySession{
		ID: "b-gen1", Kind: KindRegister, UserID: userB, UserAuthGeneration: 1,
		SessionData: &gowebauthn.SessionData{Challenge: "b1"}, ExpiresAt: now.Add(time.Minute),
	}))

	assert.Zero(t, s.DeleteByUserBeforeGeneration(userid.UserID{}, 2), "zero user ID must evict nothing")
	assert.EqualValues(t, 1, s.DeleteByUserBeforeGeneration(userA, 2))
	_, ok := s.Get("a-gen1")
	assert.False(t, ok, "older generation ceremony for user A must be evicted")
	_, ok = s.Get("a-gen2")
	assert.True(t, ok, "current generation ceremony for user A must survive")
	_, ok = s.Get("b-gen1")
	assert.True(t, ok, "user B ceremony must survive")

	// Non-positive generation evicts all remaining sessions for user A.
	assert.EqualValues(t, 1, s.DeleteByUserBeforeGeneration(userA, 0))
	_, ok = s.Get("a-gen2")
	assert.False(t, ok)
	_, ok = s.Get("b-gen1")
	assert.True(t, ok)
}

func TestSessionStore_ConcurrentCreateAndConsume(t *testing.T) {
	now := time.Date(2030, 5, 1, 12, 0, 0, 0, time.UTC)
	alice := userid.MustNew("user-alice")
	s := NewSessionStore()

	// 16 goroutines racing Consume on a shared session: at most 1 wins.
	require.NoError(t, s.Create(CeremonySession{
		ID: "shared", Kind: KindLogin,
		SessionData: &gowebauthn.SessionData{Challenge: "shared"}, ExpiresAt: now.Add(time.Minute),
	}))

	const workers = 16
	start := make(chan struct{})
	var consumedShared atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			<-start
			if _, err := s.Consume("shared", KindLogin, "", now); err == nil {
				consumedShared.Add(1)
			}
			// Also race per-user Create replacements + consumes under -race.
			id := fmt.Sprintf("race-%d", idx)
			_ = s.Create(CeremonySession{
				ID: id, Kind: KindElevation, UserID: alice,
				SessionData: &gowebauthn.SessionData{Challenge: id}, ExpiresAt: now.Add(time.Minute),
			})
			_, _ = s.Consume(id, KindElevation, "", now)
		}(i)
	}
	close(start)
	wg.Wait()
	assert.EqualValues(t, 1, consumedShared.Load(), "at most one goroutine may consume a session ID")
}
