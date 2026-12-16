package storetest

import (
	"errors"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testSessions(t *testing.T) {
	t.Run("secret digest length is enforced", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "session-digest-owner")
		checkSecretDigestLengths(t, func(digest []byte) error {
			return st.Sessions().Create(ctx, store.CreateSessionParams{ID: id.Generate(), SecretHash: digest, UserID: userid.MustNew(user.ID), LastActiveAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour)})
		})
	})
	t.Run("create and get by id", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-user")
		sess := SeedSession(t, st, user.ID)

		found, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, sess.ID, found.ID)
		assert.Equal(t, user.ID, found.UserID)
		assert.Equal(t, "test-agent", found.UserAgent)
		assert.Equal(t, "127.0.0.1", found.IPAddress)
		assert.False(t, found.CreatedAt.IsZero())
		assert.False(t, found.ExpiresAt.IsZero())
	})

	t.Run("issued_to_client round-trips", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-issued-to")

		sessID := id.Generate()
		require.NoError(t, st.Sessions().Create(ctx, store.CreateSessionParams{
			ID:             sessID,
			SecretHash:     FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			UserID:         userid.MustNew(user.ID),
			LastActiveAt:   time.Now().UTC(),
			ExpiresAt:      time.Now().Add(time.Hour),
			IssuedToClient: "leapmux-desktop",
		}))

		found, err := st.Sessions().GetByID(ctx, sessID, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, "leapmux-desktop", found.IssuedToClient)
	})

	t.Run("empty issued_to_client reads as empty", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-no-issued-to")
		sess := SeedSession(t, st, user.ID)

		found, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.Empty(t, found.IssuedToClient, "a session with no app must read as empty, not as a stored NULL")
	})

	t.Run("get by id not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.Sessions().GetByID(ctx, "nonexistent", time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("liveness follows the caller's clock, not the database clock", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-clock-user")
		sess := SeedSession(t, st, user.ID)

		// The same row is live at now and dead two days later: the bound
		// clock parameter decides, which is what keeps hub/database clock
		// skew from shifting session TTLs.
		found, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, sess.ID, found.ID)

		_, err = st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC().Add(48*time.Hour))
		assert.ErrorIs(t, err, store.ErrNotFound, "a session past the caller's clock must not resolve")
	})

	// The three session reads and the touch all bind the caller's clock the
	// same way GetByID does. Each one is asserted at a caller clock past the
	// row's expiry, because the omission that made these predicates
	// unconditional was invisible on sqlite/postgres/mysql (silently
	// always-true) and a hard error only on TiDB.
	t.Run("session listings and touch judge liveness on the caller clock", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-clock-listing-user")
		sess := SeedSession(t, st, user.ID)
		afterExpiry := time.Now().UTC().Add(48 * time.Hour)

		live, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 10},
		}, time.Now().UTC())
		require.NoError(t, err)
		require.Len(t, live.Rows, 1, "control: the row is live at the caller's own clock")

		dead, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 10},
		}, afterExpiry)
		require.NoError(t, err)
		assert.Empty(t, dead.Rows, "ListAllActive must exclude a session past the caller's clock")

		byUser, err := st.Sessions().ListByUserID(ctx, store.ListUserSessionsParams{
			UserID:     userid.MustNew(user.ID),
			PageParams: store.PageParams{Limit: 10},
		}, afterExpiry)
		require.NoError(t, err)
		assert.Empty(t, byUser.Rows, "ListByUserID must exclude a session past the caller's clock")

		n, err := st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           sess.ID,
			ExpiresAt:    afterExpiry.Add(time.Hour),
			LastActiveAt: afterExpiry,
		}, afterExpiry)
		require.NoError(t, err)
		assert.Zero(t, n, "Touch must not revive a session that is dead at the caller's clock")
	})

	t.Run("touch", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "touch-user")
		sess := SeedSession(t, st, user.ID)

		newExpiry := time.Now().Add(48 * time.Hour)
		// The WHERE clause uses LastActiveAt as a gate (last_active_at < ?),
		// so use a future time to ensure the condition matches.
		newActive := time.Now().Add(1 * time.Minute)
		touchNow := time.Now().UTC()
		n, err := st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           sess.ID,
			ExpiresAt:    newExpiry,
			LastActiveAt: newActive,
		}, touchNow)
		require.NoError(t, err)
		assert.Equal(t, int64(1), n, "a matched touch reports one updated row")

		updated, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.WithinDuration(t, newExpiry, updated.ExpiresAt, time.Second)
		// Touch writes last_active_at from the caller's hub-clock now argument.
		assert.WithinDuration(t, touchNow, updated.LastActiveAt, time.Second)
	})

	t.Run("delete", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "del-user")
		sess := SeedSession(t, st, user.ID)

		n, err := st.Sessions().Delete(ctx, sess.ID)
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		_, err = st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("delete publishes session revocation event", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "del-event-user")
		sess := SeedSession(t, st, user.ID)

		n, err := st.Sessions().Delete(ctx, sess.ID)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		published, err := st.RevocationEvents().PublishPending(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, int64(1), published)
		events, err := st.RevocationEvents().ListPublishedAfter(ctx, 0, 10)
		require.NoError(t, err)
		require.Len(t, events, 1)
		assert.Equal(t, store.RevocationEventKindSession, events[0].Event.Kind)
		assert.Equal(t, sess.ID, events[0].Event.SubjectID)
		assert.Equal(t, user.ID, events[0].Event.UserID)
	})

	t.Run("revoke publishes the administrator's own event kind", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "revoke-event-user")
		sess := SeedSession(t, st, user.ID)

		n, err := st.Sessions().Revoke(ctx, sess.ID)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		_, err = st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound, "revoke removes the same row delete does")

		published, err := st.RevocationEvents().PublishPending(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, int64(1), published)
		events, err := st.RevocationEvents().ListPublishedAfter(ctx, 0, 10)
		require.NoError(t, err)
		require.Len(t, events, 1)
		assert.Equal(t, store.RevocationEventKindSessionRevoked, events[0].Event.Kind)
		assert.Equal(t, sess.ID, events[0].Event.SubjectID)
		assert.Equal(t, user.ID, events[0].Event.UserID)
	})

	t.Run("revoke nonexistent returns zero", func(t *testing.T) {
		st := s.NewStore(t)
		n, err := st.Sessions().Revoke(ctx, "nonexistent")
		require.NoError(t, err)
		assert.Equal(t, int64(0), n)
	})

	// The whole point of the separate kind: a step-up mutation waiting on
	// the user-auth lock finds no acting session row either way, so this
	// read is what tells it which of the two happened.
	t.Run("session was revoked separates a revoke from a sign-out", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "was-revoked-user")
		revoked := SeedSession(t, st, user.ID)
		signedOut := SeedSession(t, st, user.ID)
		untouched := SeedSession(t, st, user.ID)

		before, err := st.RevocationEvents().SessionWasRevoked(ctx, revoked.ID)
		require.NoError(t, err)
		assert.False(t, before, "no event exists until the revoke runs")

		_, err = st.Sessions().Revoke(ctx, revoked.ID)
		require.NoError(t, err)
		_, err = st.Sessions().Delete(ctx, signedOut.ID)
		require.NoError(t, err)

		// PENDING events count: the insert is the fact, and the sequence
		// number only orders the broadcast. A mutation racing the revoke
		// reads this before the watcher publishes anything.
		got, err := st.RevocationEvents().SessionWasRevoked(ctx, revoked.ID)
		require.NoError(t, err)
		assert.True(t, got, "an administrator's revoke leaves a durable record")

		got, err = st.RevocationEvents().SessionWasRevoked(ctx, signedOut.ID)
		require.NoError(t, err)
		assert.False(t, got, "a sign-out deletes the same row and must stay tolerated")

		got, err = st.RevocationEvents().SessionWasRevoked(ctx, untouched.ID)
		require.NoError(t, err)
		assert.False(t, got, "nobody revoked the live session")

		// And it survives publication, because the read matches on kind and
		// subject alone.
		_, err = st.RevocationEvents().PublishPending(ctx, 10)
		require.NoError(t, err)
		got, err = st.RevocationEvents().SessionWasRevoked(ctx, revoked.ID)
		require.NoError(t, err)
		assert.True(t, got)
	})

	t.Run("delete nonexistent returns zero", func(t *testing.T) {
		st := s.NewStore(t)
		n, err := st.Sessions().Delete(ctx, "nonexistent")
		require.NoError(t, err)
		assert.Equal(t, int64(0), n)
	})

	t.Run("delete by user", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "del-by-user")
		SeedSession(t, st, user.ID)
		SeedSession(t, st, user.ID)

		err := st.Sessions().DeleteByUser(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)

		sessions := ListAllSessions(t, st, user.ID)
		require.NotNil(t, sessions)
		assert.Empty(t, sessions)
	})

	t.Run("delete others", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "others-user")
		keep := SeedSession(t, st, user.ID)
		SeedSession(t, st, user.ID)
		SeedSession(t, st, user.ID)

		err := st.Sessions().DeleteOthers(ctx, store.DeleteOtherSessionsParams{
			UserID: userid.MustNew(user.ID),
			KeepID: keep.ID,
		})
		require.NoError(t, err)

		sessions := ListAllSessions(t, st, user.ID)
		require.Len(t, sessions, 1)
		assert.Equal(t, keep.ID, sessions[0].ID)
	})

	t.Run("list by user id", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "list-user")
		SeedSession(t, st, user.ID)
		SeedSession(t, st, user.ID)

		sessions := ListAllSessions(t, st, user.ID)
		assert.Len(t, sessions, 2)
	})

	t.Run("validate with user", func(t *testing.T) {
		st := s.NewStore(t)

		userID := id.Generate()
		err := st.Users().Create(ctx, store.CreateUserParams{
			ID:                    userID,
			Username:              "validate-user",
			PasswordHash:          "hash",
			DisplayName:           "Val User",
			Email:                 "val@example.com",
			EmailVerified:         true,
			FirstCredentialExempt: true,
			IsAdmin:               true,
		})
		require.NoError(t, err)

		sess := SeedSession(t, st, userID)

		sw, err := st.Sessions().ValidateWithUser(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, userID, sw.UserID)
		assert.Equal(t, "validate-user", sw.Username)
		assert.True(t, sw.IsAdmin)
		assert.True(t, sw.EmailVerified)
	})

	t.Run("user revocation invalidates stale session generation", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "generation-user")
		sess := SeedSession(t, st, user.ID)

		sw, err := st.Sessions().ValidateWithUser(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, int64(0), sw.AuthGeneration)

		_, err = st.Users().RevokeUserTokens(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)
		_, err = st.Sessions().ValidateWithUser(ctx, sess.ID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)

		n, err := st.Sessions().RefreshAuthGeneration(ctx, store.RefreshSessionAuthGenerationParams{
			SessionID: sess.ID,
			UserID:    userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		sw, err = st.Sessions().ValidateWithUser(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, int64(1), sw.AuthGeneration)
	})

	t.Run("validate with user not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.Sessions().ValidateWithUser(ctx, "nonexistent", time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("expired session not returned", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "expired-user")

		sessID := id.Generate()
		err := st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID:           sessID,
			UserID:       userid.MustNew(user.ID),
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(-1 * time.Hour), // Already expired.
			UserAgent:    "test-agent",
			IPAddress:    "127.0.0.1",
		})
		require.NoError(t, err)

		_, err = st.Sessions().GetByID(ctx, sessID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("list all active", func(t *testing.T) {
		st := s.NewStore(t)
		user1 := SeedUser(t, st, "active-user1")
		user2 := SeedUser(t, st, "active-user2")
		SeedSession(t, st, user1.ID)
		SeedSession(t, st, user2.ID)

		page, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 100},
		}, time.Now().UTC())
		require.NoError(t, err)
		sessions := page.Rows
		assert.GreaterOrEqual(t, len(sessions), 2)

		// Verify fields are populated.
		for _, s := range sessions {
			assert.NotEmpty(t, s.ID)
			assert.NotEmpty(t, s.UserID)
			assert.NotEmpty(t, s.Username)
			assert.False(t, s.CreatedAt.IsZero())
		}
	})

	t.Run("validate expired session not found", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "expired-validate-user")

		sessID := id.Generate()
		err := st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID:           sessID,
			UserID:       userid.MustNew(user.ID),
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(-1 * time.Hour),
			UserAgent:    "test-agent",
			IPAddress:    "127.0.0.1",
		})
		require.NoError(t, err)

		_, err = st.Sessions().ValidateWithUser(ctx, sessID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("touch stale is no-op", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "touch-stale-user")
		sess := SeedSession(t, st, user.ID)

		// First touch with a future LastActiveAt — should succeed.
		futureActive := time.Now().Add(1 * time.Minute)
		newExpiry := time.Now().Add(48 * time.Hour)
		n, err := st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           sess.ID,
			ExpiresAt:    newExpiry,
			LastActiveAt: futureActive,
		}, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, int64(1), n, "the first (matching) touch updates one row")

		after1, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.WithinDuration(t, newExpiry, after1.ExpiresAt, time.Second)

		// Second touch with a past LastActiveAt — should be a no-op
		// because the session's last_active_at is already beyond this value.
		// It must report zero rows so the interceptor does not slide in-memory
		// lifecycle deadlines past the un-advanced DB expiry (see touchSession).
		staleActive := sess.CreatedAt.Add(-1 * time.Minute)
		staleExpiry := time.Now().Add(72 * time.Hour)
		n, err = st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           sess.ID,
			ExpiresAt:    staleExpiry,
			LastActiveAt: staleActive,
		}, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, int64(0), n, "a stale (below-threshold) touch matches no row")

		after2, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		// ExpiresAt should NOT have changed to staleExpiry.
		assert.WithinDuration(t, newExpiry, after2.ExpiresAt, time.Second)
	})

	// An expired session must stay expired. The Hub serves a validated session
	// from an in-memory cache for a short window, so a request can reach Touch
	// after the row expired; without the expiry predicate that request would
	// slide the dead session forward, and the re-issued cookie would hand the
	// caller a live session again.
	t.Run("touch does not revive an expired session", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "touch-expired-user")

		sessID := id.Generate()
		require.NoError(t, st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID:           sessID,
			UserID:       userid.MustNew(user.ID),
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(-time.Minute),
			UserAgent:    "test-agent",
			IPAddress:    "127.0.0.1",
		}))

		n, err := st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           sessID,
			ExpiresAt:    time.Now().Add(48 * time.Hour),
			LastActiveAt: time.Now().Add(time.Minute),
		}, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, int64(0), n, "an expired session must match no row")

		_, err = st.Sessions().ValidateWithUser(ctx, sessID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound, "the session must still be dead after the touch")
	})

	t.Run("touch non-existent", func(t *testing.T) {
		st := s.NewStore(t)

		// Touch a non-existent session should be a no-op (no error) and report
		// zero rows updated.
		n, err := st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           "nonexistent-sess",
			ExpiresAt:    time.Now().Add(24 * time.Hour),
			LastActiveAt: time.Now(),
		}, time.Now().UTC())
		require.NoError(t, err)
		assert.Equal(t, int64(0), n, "touching a missing session matches no row")
	})

	t.Run("touch rolls back with transaction", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "touch-tx-user")
		sess := SeedSession(t, st, user.ID)

		rollbackErr := errors.New("rollback touch")
		newExpiry := time.Now().Add(48 * time.Hour)
		err := st.RunInTransaction(ctx, func(tx store.Store) error {
			n, err := tx.Sessions().Touch(ctx, store.TouchSessionParams{
				ID:           sess.ID,
				ExpiresAt:    newExpiry,
				LastActiveAt: time.Now().Add(1 * time.Minute),
			}, time.Now().UTC())
			require.NoError(t, err)
			assert.Equal(t, int64(1), n, "the in-transaction touch updates one row before rollback")
			return rollbackErr
		})
		require.ErrorIs(t, err, rollbackErr)

		after, err := st.Sessions().GetByID(ctx, sess.ID, time.Now().UTC())
		require.NoError(t, err)
		assert.WithinDuration(t, sess.ExpiresAt, after.ExpiresAt, time.Second)
	})

	t.Run("delete others with single session", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "single-sess-user")
		sess := SeedSession(t, st, user.ID)

		// DeleteOthers when user has only one session should keep it.
		err := st.Sessions().DeleteOthers(ctx, store.DeleteOtherSessionsParams{
			UserID: userid.MustNew(user.ID),
			KeepID: sess.ID,
		})
		require.NoError(t, err)

		sessions := ListAllSessions(t, st, user.ID)
		require.Len(t, sessions, 1)
		assert.Equal(t, sess.ID, sessions[0].ID)
	})

	t.Run("list all active empty", func(t *testing.T) {
		st := s.NewStore(t)

		page, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 100},
		}, time.Now().UTC())
		require.NoError(t, err)
		require.NotNil(t, page.Rows)
		assert.Empty(t, page.Rows)
	})

	t.Run("list all active excludes expired", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "active-expired-user")

		// Create a valid session.
		SeedSession(t, st, user.ID)

		// Create an expired session.
		expiredID := id.Generate()
		err := st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID:           expiredID,
			UserID:       userid.MustNew(user.ID),
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(-1 * time.Hour),
			UserAgent:    "expired-agent",
			IPAddress:    "127.0.0.1",
		})
		require.NoError(t, err)

		page, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 100},
		}, time.Now().UTC())
		require.NoError(t, err)
		// Only the valid session should appear.
		require.Len(t, page.Rows, 1)
		assert.Equal(t, user.ID, page.Rows[0].UserID)
	})

	t.Run("list all active with limit", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "limit-user")
		SeedSession(t, st, user.ID)
		SeedSession(t, st, user.ID)
		SeedSession(t, st, user.ID)

		page, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 2},
		}, time.Now().UTC())
		require.NoError(t, err)
		assert.Len(t, page.Rows, 2)
	})

	t.Run("validate deleted user", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "validate-del-user")
		sess := SeedSession(t, st, user.ID)

		// Delete the user (soft-delete).
		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		// ValidateWithUser should return ErrNotFound for a deleted user's session.
		_, err = st.Sessions().ValidateWithUser(ctx, sess.ID, time.Now().UTC())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("list all active surfaces sessions of soft-deleted users", func(t *testing.T) {
		st := s.NewStore(t)
		alive := SeedUser(t, st, "active-alive-user")
		dead := SeedUser(t, st, "active-dead-user")
		SeedSession(t, st, alive.ID)
		SeedSession(t, st, dead.ID)

		err := st.Users().Delete(ctx, dead.ID)
		require.NoError(t, err)

		page, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 100},
		}, time.Now().UTC())
		require.NoError(t, err)
		// The soft-deleted user's still-live session must surface for operator audit
		// (LEFT JOIN with u.deleted_at IS NULL in the join condition, NOT an INNER
		// JOIN that drops the row), with UserDeleted set and an empty username
		// since the soft-deleted user row no longer satisfies the join -- the
		// presentation layer decides the placeholder. This is the audit surface
		// for "every active session"; hiding soft-deleted owners' sessions
		// would let a just-deleted user's sessions linger invisibly until expiry.
		var sawDead bool
		for _, s := range page.Rows {
			if s.UserID == dead.ID {
				sawDead = true
				assert.True(t, s.UserDeleted, "soft-deleted owner's session must surface with UserDeleted set")
				assert.Empty(t, s.Username, "soft-deleted owner must surface with an empty username")
			}
		}
		assert.True(t, sawDead, "soft-deleted user's live session must be listed for audit (LEFT JOIN)")
	})

	t.Run("list by user excludes expired sessions", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "list-expired-user")

		// Create a valid session.
		SeedSession(t, st, user.ID)

		// Create an expired session.
		expiredID := id.Generate()
		err := st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID: expiredID, UserID: userid.MustNew(user.ID),
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(-1 * time.Hour),
			UserAgent:    "test-agent", IPAddress: "127.0.0.1",
		})
		require.NoError(t, err)

		sessions := ListAllSessions(t, st, user.ID)
		assert.Len(t, sessions, 1)
	})

	t.Run("list by user pages by last_active_at", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-page-user")
		other := SeedUser(t, st, "sess-page-other")
		s1 := SeedSession(t, st, user.ID)
		s2 := SeedSession(t, st, user.ID)
		s3 := SeedSession(t, st, user.ID)
		// The other user's session is the most recent overall; it must not
		// leak into user's pages even across a cursor boundary.
		leak := SeedSession(t, st, other.ID)
		base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, s1.ID, base.Add(1*time.Second)))
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, s2.ID, base.Add(2*time.Second)))
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, s3.ID, base.Add(3*time.Second)))
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, leak.ID, base.Add(10*time.Second)))

		// ListByUserID pages on (last_active_at DESC, id DESC) -- NOT
		// created_at; a wrong PageCursor column or ORDER BY would misorder or
		// drop rows across this boundary.
		page, err := st.Sessions().ListByUserID(ctx, store.ListUserSessionsParams{UserID: userid.MustNew(user.ID), PageParams: store.PageParams{Limit: 2}}, time.Now().UTC())
		require.NoError(t, err)
		require.Len(t, page.Rows, 2)
		assert.Equal(t, s3.ID, page.Rows[0].ID)
		assert.Equal(t, s2.ID, page.Rows[1].ID)
		require.True(t, page.HasMore())

		page, err = st.Sessions().ListByUserID(ctx, store.ListUserSessionsParams{UserID: userid.MustNew(user.ID), PageParams: store.PageParams{Cursor: page.NextCursor, Limit: 2}}, time.Now().UTC())
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, s1.ID, page.Rows[0].ID)
		assert.False(t, page.HasMore())
		assert.Empty(t, page.NextCursor)
	})

	t.Run("list all active with cursor returns next page", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "cursor-user")

		// Three sessions on explicit, strictly increasing last_active_at,
		// stamped through the same test helper the tie case below uses.
		//
		// This used to sleep 1.1s between seeds so the wall clock would
		// separate them -- 2.2s of dead time, paid once per SQL dialect the
		// suite runs against. An explicit timestamp is both instant and
		// stricter: the expected page contents become exact instead of
		// "whatever order the clock happened to produce", which is why the
		// assertions below can now identify the rows.
		base := time.Now().UTC().Truncate(time.Millisecond)
		sessions := make([]*store.UserSession, 3)
		for i := range sessions {
			sessions[i] = SeedSession(t, st, user.ID)
			require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, sessions[i].ID, base.Add(time.Duration(i)*time.Second)))
		}

		// First page: newest first, so the last two seeds in reverse order.
		res1, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Limit: 2},
		}, time.Now().UTC())
		require.NoError(t, err)
		assert.True(t, res1.HasMore())
		page1 := res1.Rows
		require.Len(t, page1, 2)
		assert.Equal(t, []string{sessions[2].ID, sessions[1].ID}, []string{page1[0].ID, page1[1].ID},
			"ListAllActive orders newest-first on last_active_at")

		// Second page using last item's composite (last_active_at, id) cursor.
		cursor := store.EncodeCursor(page1[len(page1)-1].LastActiveAt, page1[len(page1)-1].ID)
		res2, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
			PageParams: store.PageParams{Cursor: cursor, Limit: 2},
		}, time.Now().UTC())
		require.NoError(t, err)
		page2 := res2.Rows
		require.Len(t, page2, 1)
		assert.Equal(t, sessions[0].ID, page2[0].ID, "the second page picks up exactly where the first stopped")
	})

	t.Run("list all active cursor survives same-millisecond tie", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-tie-user")

		// Three sessions: two share an identical last_active_at millisecond and
		// the third is strictly older. The cursor orders on last_active_at, so
		// the tie is forced on that column.
		tie := time.Now().UTC().Truncate(time.Millisecond)
		older := SeedSession(t, st, user.ID)
		tiedA := SeedSession(t, st, user.ID)
		tiedB := SeedSession(t, st, user.ID)
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, older.ID, tie.Add(-time.Second)))
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, tiedA.ID, tie))
		require.NoError(t, st.TestHelper().SetLastActiveAt(ctx, tiedB.ID, tie))

		seen := pageThroughByOne(t, func(cursor string) (store.Page[store.ActiveSession], error) {
			return st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
				PageParams: store.PageParams{Cursor: cursor, Limit: 1},
			}, time.Now().UTC())
		})
		assert.ElementsMatch(t, []string{older.ID, tiedA.ID, tiedB.ID}, seen,
			"same-millisecond sessions must not be skipped across page boundaries")
	})

	t.Run("duplicate session id returns conflict", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "dup-sess-user")
		sess := SeedSession(t, st, user.ID)

		err := st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID: sess.ID, UserID: userid.MustNew(user.ID),
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(24 * time.Hour),
			UserAgent:    "test", IPAddress: "127.0.0.1",
		})
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("create refuses zero last_active_at", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "sess-zero-last-active")

		err := st.Sessions().Create(ctx, store.CreateSessionParams{
			ID:         id.Generate(),
			SecretHash: FixtureSecretHash("zero-last-active"),
			UserID:     userid.MustNew(user.ID),
			ExpiresAt:  time.Now().UTC().Add(time.Hour),
		})
		assert.ErrorIs(t, err, store.ErrInvalidArgument)
	})

	t.Run("list all active rejects malformed cursor with ErrInvalidCursor", func(t *testing.T) {
		// Pins the store-level cursor-decode contract for a non-ListWorkers
		// method: a stale, truncated, or hand-edited --cursor must surface as
		// store.ErrInvalidCursor (not a generic store fault and not a silent
		// restart from page one) so the RPC and CLI layers can classify it as
		// bad client input. worker_mgmt_service_test.go covers the ListWorkers
		// RPC's InvalidArgument mapping; this covers the five sibling list
		// methods' shared decode path through store.ParseCursor.
		st := s.NewStore(t)
		SeedUser(t, st, "cursor-err-user")

		cases := map[string]string{
			"missing delimiter": "2026-07-20T12:34:56.789Z",
			"empty id":          "2026-07-20T12:34:56.789Z_",
			"bad timestamp":     "not-a-time_abc",
		}
		for name, bad := range cases {
			t.Run(name, func(t *testing.T) {
				_, err := st.Sessions().ListAllActive(ctx, store.ListAllActiveSessionsParams{
					PageParams: store.PageParams{Cursor: bad, Limit: 10},
				}, time.Now().UTC())
				assert.ErrorIs(t, err, store.ErrInvalidCursor,
					"cursor %q must surface as ErrInvalidCursor, not a generic store fault", bad)
			})
		}
	})
}

// The per-user MUTATIONS must REFUSE an unminted caller, not no-op.
//
// These are the destructive half of the store's per-user surface, and their
// polarity is inverted from an ownership read: binding "" would address every
// blank-owner row, while silently affecting nothing would report a successful
// revocation that revoked nothing -- an operator's one containment action
// failing quietly. Both are worse than an error, so a zero id is refused.
//
// The methods below are exactly those whose ONLY channel is an error. A method
// that also returns a rows-affected count is deliberately absent: there, a
// refusal is already distinguishable as 0 rows, and every caller maps that to
// NotFound the same way it maps "someone else's row".
func (s *Suite) testZeroIDMutationsRefused(t *testing.T) {
	st := s.NewStore(t)
	user := SeedUser(t, st, "zero-bulk-user")
	ownerID := userid.MustNew(user.ID)

	// Bulk: every row belonging to one user.
	require.ErrorIs(t, st.Sessions().DeleteByUser(ctx, userid.UserID{}), store.ErrInvalidArgument)
	require.ErrorIs(t, st.Workspaces().SoftDeleteAllByUser(ctx, userid.UserID{}), store.ErrInvalidArgument)

	_, err := st.Users().RevokeUserTokens(ctx, userid.UserID{})
	require.ErrorIs(t, err, store.ErrInvalidArgument)
	_, err = st.APITokens().RevokeByUser(ctx, userid.UserID{})
	require.ErrorIs(t, err, store.ErrInvalidArgument)
	_, err = st.DelegationTokens().RevokeByUser(ctx, userid.UserID{})
	require.ErrorIs(t, err, store.ErrInvalidArgument)

	// Scoped: one row, or one user's rows within a narrower scope. These used
	// to return nil -- reporting that a mutation the store refused SUCCEEDED.
	// ChangePassword is the sharpest case: it calls DeleteOthers and answers
	// 200, so a nil here told the user the hub signed every other device out
	// while every session stayed live.
	require.ErrorIs(t, st.Sessions().DeleteOthers(ctx, store.DeleteOtherSessionsParams{
		UserID: userid.UserID{}, KeepID: "keep",
	}), store.ErrInvalidArgument)
	require.ErrorIs(t, st.OAuthUserLinks().Delete(ctx, store.DeleteOAuthUserLinkParams{
		UserID: userid.UserID{}, ProviderID: "github",
	}), store.ErrInvalidArgument)
	require.ErrorIs(t, st.WorkspaceSections().UpdatePosition(ctx, store.UpdateWorkspaceSectionPositionParams{
		ID: "sec", UserID: userid.UserID{}, Position: "a",
	}), store.ErrInvalidArgument)
	require.ErrorIs(t, st.WorkspaceSections().UpdateSidebarPosition(ctx, store.UpdateWorkspaceSectionSidebarPositionParams{
		ID: "sec", UserID: userid.UserID{}, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT, Position: "a",
	}), store.ErrInvalidArgument)
	require.ErrorIs(t, st.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{
		UserID: userid.UserID{}, WorkspaceID: "ws",
	}), store.ErrInvalidArgument)

	// Control: each still works for a real user, so the refusals above are
	// about the id rather than the operation being broken. Without a control a
	// refusal assertion passes for any reason at all, including the method
	// becoming unconditionally broken.
	require.NoError(t, st.Sessions().DeleteByUser(ctx, ownerID))
	n, err := st.Users().RevokeUserTokens(ctx, ownerID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "control: a real user's tokens revoke")

	// The scoped mutations address no row for this fixture, but the store must
	// let a real id reach the query instead of refusing it first.
	require.NoError(t, st.Sessions().DeleteOthers(ctx, store.DeleteOtherSessionsParams{
		UserID: ownerID, KeepID: "keep",
	}), "control: a real caller reaches the query")
	require.NoError(t, st.OAuthUserLinks().Delete(ctx, store.DeleteOAuthUserLinkParams{
		UserID: ownerID, ProviderID: "github",
	}), "control: a real caller reaches the query")
	require.NoError(t, st.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{
		UserID: ownerID, WorkspaceID: "ws",
	}), "control: a real caller reaches the query")
}
