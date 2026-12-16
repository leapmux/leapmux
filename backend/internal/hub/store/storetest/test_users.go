package storetest

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/util/verifycode"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testUsers(t *testing.T) {
	t.Run("administrator membership", s.testAdministratorMembership)
	// users.id is the parent key every owner-keyed child row hangs off, so a
	// blank one is what would make a blank-OWNER row storable at all -- and no
	// predicate could then name that row, because binding "" matches every
	// blank-owner row rather than none (see userid.OwnerFilter). Refusing it
	// here is what makes the whole family unreachable: every user_id column in
	// the schema is `REFERENCES users(id)`, so with no blank parent there is no
	// blank-owner child.
	//
	// Cross-dialect because the refusal has to hold on all six: the fail-open it
	// prevents is a property of the SQL bind, not of any one engine.
	t.Run("create refuses a blank id, closing every blank-owner row with it", func(t *testing.T) {
		st := s.NewStore(t)

		require.ErrorIs(t, st.Users().Create(ctx, store.CreateUserParams{
			ID: "", Username: "blank-id-refused", PasswordHash: "h",
			DisplayName: "Blank", FirstCredentialExempt: true,
		}), store.ErrInvalidArgument,
			"a blank users.id is the parent key of every blank-owner row")

		_, err := st.Users().GetByID(ctx, "")
		require.ErrorIs(t, err, store.ErrNotFound,
			"and nothing was written: the refusal happens before the query")

		// The session API refuses a missing user before its INSERT, through
		// the user-auth transaction lock. Workspace and Worker creation reach
		// their INSERTs and exercise the foreign keys directly.
		require.ErrorIs(t, st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID: "sess-blank-owner", UserID: userid.UserID{},
			LastActiveAt: time.Now().UTC(),
			ExpiresAt:    time.Now().Add(time.Hour).UTC(),
		}), store.ErrNotFound, "the session API must refuse a missing owner")

		require.Error(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
			ID: "ws-blank-owner", OwnerUserID: userid.UserID{}, Title: "blank-owner", RootNodeID: id.Generate(),
		}), "a workspace has no blank-id owner to reference")

		keysErr := st.Workers().Create(ctx, store.CreateWorkerParams{
			ID: "worker-blank-registrant", AuthTokenHash: FixtureSecretHash("token-blank-registrant"),
			RegisteredBy: userid.UserID{},
			PublicKeys:   WorkerKeys(workerkeystest.SeededWorkerFill),
		})
		require.Error(t, keysErr, "a worker has no blank-id registrant for its foreign key to point at")
		assert.NotErrorIs(t, keysErr, store.ErrInvalidArgument, "the keys are valid, so the refusal is the foreign key")
	})

	t.Run("create and get by id", func(t *testing.T) {
		st := s.NewStore(t)
		userID := id.Generate()

		err := st.Users().Create(ctx, store.CreateUserParams{
			ID:                    userID,
			Username:              "alice",
			PasswordHash:          "hash123",
			DisplayName:           "Alice Smith",
			Email:                 "alice@example.com",
			EmailVerified:         true,
			FirstCredentialExempt: true,
			IsAdmin:               false,
		})
		require.NoError(t, err)

		user, err := st.Users().GetByID(ctx, userID)
		require.NoError(t, err)
		assert.Equal(t, userID, user.ID)
		assert.Equal(t, "alice", user.Username)
		assert.Equal(t, "hash123", user.PasswordHash)
		assert.Equal(t, "Alice Smith", user.DisplayName)
		assert.Equal(t, "alice@example.com", user.Email)
		assert.True(t, user.EmailVerified)
		assert.True(t, user.FirstCredentialExempt)
		assert.False(t, user.IsAdmin)
		assert.False(t, user.CreatedAt.IsZero())
		assert.False(t, user.UpdatedAt.IsZero())
		assert.Nil(t, user.DeletedAt)
	})

	t.Run("get by username", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "bob")

		found, err := st.Users().GetByUsername(ctx, "bob")
		require.NoError(t, err)
		assert.Equal(t, user.ID, found.ID)
	})

	t.Run("get by email", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "carol")

		found, err := st.Users().GetByEmail(ctx, "carol@example.com")
		require.NoError(t, err)
		assert.Equal(t, user.ID, found.ID)
	})

	t.Run("get by id not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.Users().GetByID(ctx, "nonexistent")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("get first admin", func(t *testing.T) {
		st := s.NewStore(t)

		// No users: ErrNotFound.
		_, err := st.Users().GetFirstAdmin(ctx)
		assert.ErrorIs(t, err, store.ErrNotFound)

		// Non-admin user only: still ErrNotFound.
		SeedUser(t, st, "regular")
		_, err = st.Users().GetFirstAdmin(ctx)
		assert.ErrorIs(t, err, store.ErrNotFound)

		// Sleep between creates so created_at ordering is deterministic
		// (some backends only have millisecond precision).
		time.Sleep(5 * time.Millisecond)
		older := SeedUser(t, st, "older-admin")
		require.NoError(t, st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
			ID:      older.ID,
			IsAdmin: true,
		}))
		time.Sleep(5 * time.Millisecond)
		newer := SeedUser(t, st, "newer-admin")
		require.NoError(t, st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
			ID:      newer.ID,
			IsAdmin: true,
		}))

		// With two admins, returns the one with the oldest created_at.
		found, err := st.Users().GetFirstAdmin(ctx)
		require.NoError(t, err)
		assert.Equal(t, older.ID, found.ID)

		// Soft-deleted admins are ignored.
		require.NoError(t, st.Users().Delete(ctx, older.ID))
		found, err = st.Users().GetFirstAdmin(ctx)
		require.NoError(t, err)
		assert.Equal(t, newer.ID, found.ID)

		require.ErrorIs(t, st.Users().Delete(ctx, newer.ID), store.ErrLastAdministrator)
		found, err = st.Users().GetFirstAdmin(ctx)
		require.NoError(t, err)
		assert.Equal(t, newer.ID, found.ID)
	})

	t.Run("has any", func(t *testing.T) {
		st := s.NewStore(t)

		has, err := st.Users().HasAny(ctx)
		require.NoError(t, err)
		assert.False(t, has)

		SeedUser(t, st, "first")

		has, err = st.Users().HasAny(ctx)
		require.NoError(t, err)
		assert.True(t, has)
	})

	t.Run("count", func(t *testing.T) {
		st := s.NewStore(t)

		count, err := st.Users().Count(ctx)
		require.NoError(t, err)
		assert.Equal(t, int64(0), count)

		SeedUser(t, st, "u1")
		SeedUser(t, st, "u2")

		count, err = st.Users().Count(ctx)
		require.NoError(t, err)
		assert.Equal(t, int64(2), count)
	})

	t.Run("count excludes soft-deleted users", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "count-del-user")
		SeedUser(t, st, "count-alive-user")

		count, err := st.Users().Count(ctx)
		require.NoError(t, err)
		assert.Equal(t, int64(2), count)

		err = st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		count, err = st.Users().Count(ctx)
		require.NoError(t, err)
		assert.Equal(t, int64(1), count)
	})

	t.Run("list all", func(t *testing.T) {
		st := s.NewStore(t)

		// Sleep between creates to ensure distinct created_at timestamps
		// (some backends only have millisecond precision).
		SeedUser(t, st, "u1")
		time.Sleep(5 * time.Millisecond)
		SeedUser(t, st, "u2")
		time.Sleep(5 * time.Millisecond)
		SeedUser(t, st, "u3")

		// First page: limit 2.
		page, err := st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Limit: 2}})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 2)

		// Second page: use cursor from last item of first page.
		last := page.Rows[len(page.Rows)-1]
		cursor := store.EncodeCursor(last.CreatedAt, last.ID)
		page, err = st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Cursor: cursor, Limit: 10}})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 1)
	})

	t.Run("search", func(t *testing.T) {
		st := s.NewStore(t)

		SeedUser(t, st, "searchable-alice")
		SeedUser(t, st, "searchable-bob")
		SeedUser(t, st, "other-carol")

		q := "searchable"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 10},
		})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 2)
	})

	t.Run("search folds non-ASCII display names case-insensitively", func(t *testing.T) {
		st := s.NewStore(t)

		// A non-ASCII, mixed-case display name. The username is a slug (ASCII), so
		// display_name is the field that exercises the folded column.
		require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
			ID:                    id.Generate(),
			Username:              "olaf-user",
			DisplayName:           "Ölaf Müller",
			Email:                 "olaf@example.com",
			FirstCredentialExempt: true,
		}))

		// A prefix query in any casing must match: this is the divergence the folded
		// column closes -- SQLite's bare LIKE would fold only ASCII and miss "Ö"<->"ö",
		// while the pre-folded column + Go-folded query match identically on every backend.
		for _, query := range []string{"öl", "ÖL", "Öl", "ölaf", "ÖLAF"} {
			q := query
			page, err := st.Users().Search(ctx, store.SearchUsersParams{Query: &q, PageParams: store.PageParams{Limit: 10}})
			require.NoError(t, err, "query %q", query)
			require.Len(t, page.Rows, 1, "query %q must match the non-ASCII display name case-insensitively", query)
			assert.Equal(t, "Ölaf Müller", page.Rows[0].DisplayName, "the ORIGINAL (unfolded) display name is returned")
		}

		// A non-matching prefix still misses.
		miss := "xyz"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{Query: &miss, PageParams: store.PageParams{Limit: 10}})
		require.NoError(t, err)
		assert.Empty(t, page.Rows)
	})

	t.Run("search matches LIKE metacharacters literally", func(t *testing.T) {
		st := s.NewStore(t)

		// Two users whose emails differ only at the character a bare `_`
		// wildcard would blur; `_` is legal in an email local part.
		require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
			ID: id.Generate(), Username: "underscore-user",
			Email: "a_b@example.com", FirstCredentialExempt: true,
		}))
		require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
			ID: id.Generate(), Username: "literal-x-user",
			Email: "axb@example.com", FirstCredentialExempt: true,
		}))

		// `a_b` must match only the literal-underscore email: an unescaped
		// LIKE would treat `_` as a one-char wildcard and return both rows.
		q := "a_b"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{Query: &q, PageParams: store.PageParams{Limit: 10}})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1, "`_` must match literally, not as a one-char wildcard")
		assert.Equal(t, "a_b@example.com", page.Rows[0].Email)

		// `%` must prefix-match a literal percent sign (no user has one), not
		// act as match-anything and dump every user.
		pct := "%"
		page, err = st.Users().Search(ctx, store.SearchUsersParams{Query: &pct, PageParams: store.PageParams{Limit: 10}})
		require.NoError(t, err)
		assert.Empty(t, page.Rows, "a literal %-search must not act as a wildcard dump")
	})

	t.Run("update profile", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "profile-user")

		err := st.Users().UpdateProfile(ctx, store.UpdateUserProfileParams{
			ID:          user.ID,
			Username:    "new-username",
			DisplayName: "New Display",
		})
		require.NoError(t, err)

		updated, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "new-username", updated.Username)
		assert.Equal(t, "New Display", updated.DisplayName)
	})

	t.Run("update profile rejects an empty username", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "real-user")

		err := st.Users().UpdateProfile(ctx, store.UpdateUserProfileParams{
			ID:          user.ID,
			Username:    "", // empty must be refused
			DisplayName: "Whatever",
		})
		assert.ErrorIs(t, err, store.ErrInvalidArgument,
			"an empty username must be refused before any row is touched")

		reloaded, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "real-user", reloaded.Username, "the user row must be untouched")
	})

	t.Run("update password", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "pw-user")

		err := st.Users().UpdatePassword(ctx, store.UpdateUserPasswordParams{
			ID:           user.ID,
			PasswordHash: "newhash",
		})
		require.NoError(t, err)

		updated, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "newhash", updated.PasswordHash)
	})

	t.Run("update email", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "email-user")

		err := st.Users().UpdateEmail(ctx, store.UpdateUserEmailParams{
			ID:            user.ID,
			Email:         "new@example.com",
			EmailVerified: false,
		})
		require.NoError(t, err)

		updated, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "new@example.com", updated.Email)
		assert.False(t, updated.EmailVerified)
	})

	t.Run("update email verified", func(t *testing.T) {
		st := s.NewStore(t)

		userID := id.Generate()
		err := st.Users().Create(ctx, store.CreateUserParams{
			ID:                    userID,
			Username:              "unverified",
			PasswordHash:          "hash",
			DisplayName:           "Unverified",
			Email:                 "unverified@example.com",
			EmailVerified:         false,
			FirstCredentialExempt: true,
			IsAdmin:               false,
		})
		require.NoError(t, err)

		before, err := st.Users().GetByID(ctx, userID)
		require.NoError(t, err)
		genBefore := before.AuthGeneration

		err = st.Users().UpdateEmailVerified(ctx, store.UpdateUserEmailVerifiedParams{
			ID:            userID,
			EmailVerified: true,
		})
		require.NoError(t, err)

		updated, err := st.Users().GetByID(ctx, userID)
		require.NoError(t, err)
		assert.True(t, updated.EmailVerified)
		assert.Equal(t, genBefore, updated.AuthGeneration, "grant must not bump auth_generation")

		err = st.Users().UpdateEmailVerified(ctx, store.UpdateUserEmailVerifiedParams{
			ID:            userID,
			EmailVerified: false,
		})
		require.NoError(t, err)

		reduced, err := st.Users().GetByID(ctx, userID)
		require.NoError(t, err)
		assert.False(t, reduced.EmailVerified)
		assert.Equal(t, genBefore+1, reduced.AuthGeneration, "reduction must bump auth_generation")
	})

	t.Run("update admin", func(t *testing.T) {
		st := s.NewStore(t)
		seedMembershipAdministrator(t, st, "retained-admin")
		user := SeedUser(t, st, "admin-user")

		before, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		genBefore := before.AuthGeneration

		err = st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
			ID:      user.ID,
			IsAdmin: true,
		})
		require.NoError(t, err)

		updated, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.True(t, updated.IsAdmin)
		assert.Equal(t, genBefore, updated.AuthGeneration, "grant must not bump auth_generation")

		err = st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
			ID:      user.ID,
			IsAdmin: false,
		})
		require.NoError(t, err)

		reduced, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.False(t, reduced.IsAdmin)
		assert.Equal(t, genBefore+1, reduced.AuthGeneration, "reduction must bump auth_generation")
	})

	t.Run("update prefs", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "prefs-user")

		err := st.Users().UpdatePrefs(ctx, store.UpdateUserPrefsParams{
			ID:    user.ID,
			Prefs: `{"theme":{"name":"nord","mode":"dark"}}`,
		})
		require.NoError(t, err)

		prefs, err := st.Users().GetPrefs(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, `{"theme":{"name":"nord","mode":"dark"}}`, prefs)
	})

	t.Run("pending email lifecycle", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "pending-email-user")

		token := verifycode.Generate()
		expires := time.Now().Add(1 * time.Hour)
		_, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "new-pending@example.com",
			PendingEmailToken:       token,
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		require.NoError(t, err)

		// GetByID should expose the pending columns; verification is now
		// per-user, so there is no global token lookup.
		found, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "new-pending@example.com", found.PendingEmail)
		assert.Equal(t, token, found.PendingEmailToken)

		// PromotePendingEmail should update the email.
		err = st.Users().PromotePendingEmail(ctx, user.ID)
		require.NoError(t, err)

		promoted, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "new-pending@example.com", promoted.Email)
		assert.Empty(t, promoted.PendingEmail)
		assert.Empty(t, promoted.PendingEmailToken)
	})

	t.Run("concurrent verification attempts return their own atomic increments", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "concurrent-verification-attempts")
		expires := time.Now().Add(time.Hour)
		minted, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "new-concurrent@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		mustSetPendingEmail(t, minted, err)

		const attemptCount = 24
		start := make(chan struct{})
		type attemptResult struct {
			attempt int64
			err     error
		}
		results := make(chan attemptResult, attemptCount)
		for range attemptCount {
			go func() {
				<-start
				updated, err := st.Users().ConsumeVerificationAttempt(ctx, user.ID, time.Now().UTC(), 5)
				if err != nil {
					results <- attemptResult{err: err}
					return
				}
				results <- attemptResult{attempt: updated.PendingEmailAttempts}
			}()
		}
		close(start)

		got := make([]int64, 0, attemptCount)
		for range attemptCount {
			result := <-results
			require.NoError(t, result.err)
			got = append(got, result.attempt)
		}
		sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
		want := make([]int64, attemptCount)
		for i := range want {
			want[i] = int64(i + 1)
		}
		assert.Equal(t, want, got)
	})

	// The mint is conditional, exactly like its twin SetPendingRecovery.
	// Without it, ResendVerificationEmail's cooldown was a Go read-then-check
	// that two concurrent calls both passed, and RequestEmailChange had no
	// check at all -- a logged-in user could send one message per request to
	// any address they named.
	t.Run("pending email mint refuses inside the cooldown window", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "pending-mint-user")

		issued := time.Now().UTC()
		expires := issued.Add(30 * time.Minute)
		minted, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "first@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: issued.Add(time.Minute),
			Now:                     issued,
		})
		require.NoError(t, err)
		require.True(t, minted, "a fresh row holds no blockade, so the first mint lands")

		// The first mint armed unblocked_at = issued+60s; a mint whose Now
		// is still inside that window must refuse, and the FIRST code must
		// survive, whatever address is asked for.
		minted, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "second@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: issued.Add(2 * time.Minute),
			Now:                     issued,
		})
		require.NoError(t, err)
		assert.False(t, minted)

		after, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "first@example.com", after.PendingEmail,
			"a refused mint must leave the live code and its address untouched")

		// One cooldown after the mint, the blockade elapsed and the mint
		// lands.
		later := issued.Add(time.Minute)
		minted, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "third@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: later.Add(time.Minute),
			Now:                     later,
		})
		require.NoError(t, err)
		assert.True(t, minted)
	})

	t.Run("pending email mint does not overwrite another elapsed account", func(t *testing.T) {
		st := s.NewStore(t)
		a := SeedUser(t, st, "pending-elapsed-a")
		b := SeedUser(t, st, "pending-elapsed-b")
		issued := time.Now().UTC()
		expires := issued.Add(time.Hour)
		tokenA := verifycode.Generate()
		tokenB := verifycode.Generate()

		mintA, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      a.ID,
			PendingEmail:            "a@example.com",
			PendingEmailToken:       tokenA,
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: issued.Add(time.Minute),
			Now:                     issued,
		})
		require.NoError(t, err)
		require.True(t, mintA)
		mintB, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      b.ID,
			PendingEmail:            "b@example.com",
			PendingEmailToken:       tokenB,
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: issued.Add(time.Minute),
			Now:                     issued,
		})
		require.NoError(t, err)
		require.True(t, mintB)

		later := issued.Add(time.Minute)
		laterExpires := later.Add(time.Hour)
		mintA2, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      a.ID,
			PendingEmail:            "a2@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &laterExpires,
			PendingEmailUnblockedAt: later.Add(time.Minute),
			Now:                     later,
		})
		require.NoError(t, err)
		require.True(t, mintA2)

		afterB, err := st.Users().GetByID(ctx, b.ID)
		require.NoError(t, err)
		assert.Equal(t, "b@example.com", afterB.PendingEmail)
		assert.Equal(t, tokenB, afterB.PendingEmailToken,
			"a remint for A must not write A's code onto B whose cooldown also elapsed")
	})

	// ClearPendingEmailCode is the failed-send path: it must drop the code
	// and KEEP the address, because a verification-required sign-up stores
	// the address only in pending_email.
	t.Run("clearing the code keeps the pending address and leaves the failure window", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "clear-code-user")

		// Production shape: the mint arms one cooldown, and a failed send
		// clears the code while that blockade is still live.
		issued := time.Now().UTC()
		expires := issued.Add(30 * time.Minute)
		minted, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "keep@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: issued.Add(time.Minute),
			Now:                     issued,
		})
		require.NoError(t, err)
		require.True(t, minted)

		// The deadline a failed send arms at `issued` with a 10s failure
		// window: 10s ahead, not the full cooldown.
		require.NoError(t, st.Users().ClearPendingEmailCode(ctx, store.ClearPendingEmailCodeParams{
			ID:          user.ID,
			UnblockedAt: issued.Add(10 * time.Second),
			Now:         issued,
		}))

		after, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "keep@example.com", after.PendingEmail,
			"the address is the only record of what the account is verifying")
		assert.Empty(t, after.PendingEmailToken)
		assert.Nil(t, after.PendingEmailExpiresAt)
		require.NotNil(t, after.PendingEmailUnblockedAt,
			"the clear arms the failure window, so the gate and the reported countdown agree")
		assert.WithinDuration(t, issued.Add(10*time.Second), *after.PendingEmailUnblockedAt, time.Second)
		assert.Zero(t, after.PendingEmailAttempts)

		// Inside the failure window the retry is refused: a retry that no
		// window holds back is a mint-send-clear loop that costs the relay
		// one SMTP transaction per request.
		retry := issued.Add(5 * time.Second)
		minted, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "keep@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: retry.Add(time.Minute),
			Now:                     retry,
		})
		require.NoError(t, err)
		assert.False(t, minted, "the failure window must refuse the retry a failed send invites")

		// Once the window elapses the retry lands -- the person whose relay
		// hiccuped waits seconds, not a minute.
		afterWindow := issued.Add(11 * time.Second)
		minted, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "keep@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: afterWindow.Add(time.Minute),
			Now:                     afterWindow,
		})
		require.NoError(t, err)
		assert.True(t, minted, "a cleared code must not block the retry past the failure window")

		// The rotation teardown's clear (the zero instant, which binds
		// NULL) leaves no blockade at all: the very next mint is free.
		require.NoError(t, st.Users().ClearPendingEmailCode(ctx, store.ClearPendingEmailCodeParams{
			ID:          user.ID,
			UnblockedAt: time.Time{},
			Now:         afterWindow,
		}))
		immediately := issued.Add(12 * time.Second)
		minted, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "keep@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: immediately.Add(time.Minute),
			Now:                     immediately,
		})
		require.NoError(t, err)
		assert.True(t, minted, "a NULL deadline must not block anything")
	})

	// An address-level clear must leave NO blockade behind: the admin email
	// edit wipes the code, and a codeless row that still carries the old
	// deadline would refuse the next mint -- the user would wait out a
	// cooldown for a code that no longer exists. UpdateEmail NULLs the
	// column like every sibling clear.
	t.Run("admin email edit clears the deadline, so the next mint is free", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "admin-edit-clears-stamp")

		issued := time.Now().UTC()
		expires := issued.Add(30 * time.Minute)
		minted, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "old@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: issued.Add(time.Minute),
			Now:                     issued,
		})
		require.NoError(t, err)
		require.True(t, minted)

		// The admin edit runs seconds after the mint, inside the cooldown.
		require.NoError(t, st.Users().UpdateEmail(ctx, store.UpdateUserEmailParams{
			ID:            user.ID,
			Email:         "corrected@example.com",
			EmailVerified: false,
		}))

		after, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Nil(t, after.PendingEmailUnblockedAt,
			"the clear must drop the stale deadline with the code it rode")

		// A mint at the same instant must admit: no live code and no stale
		// deadline means nothing holds it.
		minted, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "corrected@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		require.NoError(t, err)
		assert.True(t, minted, "a codeless row with no issue instant must mint at once")
	})

	// The required time.Time field removed the nil case; the adapter guard
	// removes the zero case. A zero deadline binds as year 1 -- eternally
	// open -- so a live token minted under it never cools down: the guard
	// must refuse it rather than store a gate that cannot close.
	t.Run("a mint with a zero deadline is refused", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "zero-instant-user")
		expires := time.Now().Add(30 * time.Minute)

		_, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "zero@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Time{},
			Now:                     time.Time{},
		})
		assert.ErrorIs(t, err, store.ErrPendingUnblockedAtRequired)

		_, err = st.Users().SetPendingRecovery(ctx, store.SetPendingRecoveryParams{
			ID:                         user.ID,
			PendingRecoveryToken:       "token",
			PendingRecoveryExpiresAt:   expires,
			PendingRecoveryUnblockedAt: time.Time{},
			Now:                        time.Time{},
		})
		assert.ErrorIs(t, err, store.ErrPendingUnblockedAtRequired)
	})

	// The mirror of "attempt budget comes from the caller, not the SQL text"
	// in test_account_recovery.go. MySQL reads an already-updated column in a
	// later SET clause, so an increment-first ordering makes the force-expiry
	// CASE fire one charge early and MySQL gives one attempt fewer than
	// sqlite and postgres. Only a boundary assertion catches that, and only
	// on the mysql backend -- TiDB does not reproduce it.
	t.Run("verification attempt budget comes from the caller, not the SQL text", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "verify-budget-user")
		expires := time.Now().Add(24 * time.Hour)
		minted, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "budget@example.com",
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		mustSetPendingEmail(t, minted, err)

		// A budget of 2 force-expires at the third charge (2 + 1 > 2 in the
		// SQL CASE). Charges 1 and 2 must leave the expiry untouched: an
		// off-by-one in the clause ordering shows up as charge 2 forcing it.
		for i := 1; i <= 2; i++ {
			updated, err := st.Users().ConsumeVerificationAttempt(ctx, user.ID, time.Now().UTC(), 2)
			require.NoErrorf(t, err, "charge %d failed", i)
			assert.Equal(t, int64(i), updated.PendingEmailAttempts)
			require.NotNil(t, updated.PendingEmailExpiresAt, "charge %d must not clear the expiry", i)
			assert.Truef(t, updated.PendingEmailExpiresAt.After(time.Now().UTC()),
				"charge %d is inside the budget, so the code must stay live", i)
		}

		forced, err := st.Users().ConsumeVerificationAttempt(ctx, user.ID, time.Now().UTC(), 2)
		require.NoError(t, err)
		assert.Equal(t, int64(3), forced.PendingEmailAttempts)
		require.NotNil(t, forced.PendingEmailExpiresAt)
		assert.False(t, forced.PendingEmailExpiresAt.After(time.Now().UTC()),
			"the charge past the budget must force-expire the code")
	})

	t.Run("clear pending email", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "clear-pending-user")

		token := verifycode.Generate()
		expires := time.Now().Add(1 * time.Hour)
		_, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "pending@example.com",
			PendingEmailToken:       token,
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		require.NoError(t, err)

		err = st.Users().ClearPendingEmail(ctx, user.ID)
		require.NoError(t, err)

		updated, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Empty(t, updated.PendingEmail)
		assert.Empty(t, updated.PendingEmailToken)
	})

	t.Run("clear competing pending emails", func(t *testing.T) {
		st := s.NewStore(t)
		user1 := SeedUser(t, st, "compete1")
		user2 := SeedUser(t, st, "compete2")

		expires := time.Now().Add(1 * time.Hour)
		// Both users request the same pending email.
		for _, u := range []*store.User{user1, user2} {
			_, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
				ID:                      u.ID,
				PendingEmail:            "contested@example.com",
				PendingEmailToken:       verifycode.Generate(),
				PendingEmailExpiresAt:   &expires,
				PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
				Now:                     time.Now().UTC(),
			})
			require.NoError(t, err)
		}

		// Clear competing pending emails for user1 (keep user1, clear user2).
		err := st.Users().ClearCompetingPendingEmails(ctx, store.ClearCompetingPendingEmailsParams{
			PendingEmail: "contested@example.com",
			ExcludeID:    user1.ID,
		})
		require.NoError(t, err)

		u1, err := st.Users().GetByID(ctx, user1.ID)
		require.NoError(t, err)
		assert.Equal(t, "contested@example.com", u1.PendingEmail)

		u2, err := st.Users().GetByID(ctx, user2.ID)
		require.NoError(t, err)
		assert.Empty(t, u2.PendingEmail)
	})

	t.Run("delete (soft)", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "deleteme")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		_, err = st.Users().GetByID(ctx, user.ID)
		assert.ErrorIs(t, err, store.ErrNotFound)

		// Include deleted should still find it.
		found, err := st.Users().GetByIDIncludeDeleted(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, user.ID, found.ID)
		assert.NotNil(t, found.DeletedAt)
	})

	t.Run("duplicate username returns conflict", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "unique-name")

		err := st.Users().Create(ctx, store.CreateUserParams{
			ID:                    id.Generate(),
			Username:              "unique-name",
			PasswordHash:          "hash",
			DisplayName:           "Dup",
			Email:                 "different@example.com",
			FirstCredentialExempt: true,
		})
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("get by username not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.Users().GetByUsername(ctx, "nonexistent-user")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("get by email not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.Users().GetByEmail(ctx, "nonexistent@example.com")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("get prefs default", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "default-prefs-user")

		prefs, err := st.Users().GetPrefs(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "{}", prefs)
	})

	t.Run("deleted user excluded from get by username", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "del-username-user")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		_, err = st.Users().GetByUsername(ctx, "del-username-user")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("deleted user excluded from get by email", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "del-email-user")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		_, err = st.Users().GetByEmail(ctx, "del-email-user@example.com")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("deleted user excluded from list all", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "alive-all-user")
		dead := SeedUser(t, st, "dead-all-user")

		err := st.Users().Delete(ctx, dead.ID)
		require.NoError(t, err)

		page, err := st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Limit: 100}})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, "alive-all-user", page.Rows[0].Username)
	})

	t.Run("deleted user excluded from search", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "searchdel-alive")
		dead := SeedUser(t, st, "searchdel-dead")

		err := st.Users().Delete(ctx, dead.ID)
		require.NoError(t, err)

		q := "searchdel"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 100},
		})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, "searchdel-alive", page.Rows[0].Username)
	})

	t.Run("duplicate email returns conflict", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "email-orig")

		err := st.Users().Create(ctx, store.CreateUserParams{
			ID:                    id.Generate(),
			Username:              "email-dup",
			PasswordHash:          "hash",
			DisplayName:           "Dup Email",
			Email:                 "email-orig@example.com", // Same email as email-orig
			FirstCredentialExempt: true,
		})
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("search empty string query returns all", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "sqall-a")
		SeedUser(t, st, "sqall-b")

		q := ""
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 100},
		})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 2)
	})

	t.Run("list all pagination", func(t *testing.T) {
		st := s.NewStore(t)
		for i := 0; i < 5; i++ {
			if i > 0 {
				time.Sleep(5 * time.Millisecond)
			}
			SeedUser(t, st, "page-user-"+id.Generate()[:6])
		}

		// First page: limit 2.
		page1, err := st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Limit: 2}})
		require.NoError(t, err)
		assert.Len(t, page1.Rows, 2)
		assert.True(t, page1.HasMore())

		// Second page using cursor from last item.
		last := page1.Rows[len(page1.Rows)-1]
		cursor := store.EncodeCursor(last.CreatedAt, last.ID)
		page2, err := st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Cursor: cursor, Limit: 2}})
		require.NoError(t, err)
		assert.Len(t, page2.Rows, 2)
	})

	t.Run("list all has-more is exact at page boundaries", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "exact-a")
		SeedUser(t, st, "exact-b")
		SeedUser(t, st, "exact-c")

		// Limit == total: the limit+1 probe proves no further page exists, so
		// HasMore must be false and no cursor is handed out (the old
		// len(rows)==limit heuristic would have claimed more).
		page, err := st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Limit: 3}})
		require.NoError(t, err)
		require.Len(t, page.Rows, 3)
		assert.False(t, page.HasMore())
		assert.Empty(t, page.NextCursor)

		// Limit < total: a further page exists and the store encodes its cursor.
		page, err = st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Limit: 2}})
		require.NoError(t, err)
		require.Len(t, page.Rows, 2)
		assert.True(t, page.HasMore())
		require.NotEmpty(t, page.NextCursor)

		// Following the store-produced cursor drains the remaining row.
		page, err = st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Cursor: page.NextCursor, Limit: 2}})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.False(t, page.HasMore())
		assert.Empty(t, page.NextCursor)
	})

	t.Run("list all cursor beyond total", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "beyond-user")

		// Use a cursor far in the past to get no results.
		cursor := store.EncodeCursor(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), "beyond")
		page, err := st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Cursor: cursor, Limit: 10}})
		require.NoError(t, err)
		require.NotNil(t, page.Rows)
		assert.Empty(t, page.Rows)
	})

	t.Run("list all cursor survives same-millisecond tie", func(t *testing.T) {
		st := s.NewStore(t)
		tie := time.Now().UTC().Truncate(time.Millisecond)
		older := SeedUser(t, st, "tie-older")
		tiedA := SeedUser(t, st, "tie-a")
		tiedB := SeedUser(t, st, "tie-b")
		require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityUsers, older.ID, tie.Add(-time.Second)))
		require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityUsers, tiedA.ID, tie))
		require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityUsers, tiedB.ID, tie))

		seen := pageThroughByOne(t, func(cursor string) (store.Page[store.UserListItem], error) {
			return st.Users().ListAll(ctx, store.ListAllUsersParams{PageParams: store.PageParams{Cursor: cursor, Limit: 1}})
		})
		assert.ElementsMatch(t, []string{older.ID, tiedA.ID, tiedB.ID}, seen,
			"same-millisecond users must not be skipped across page boundaries")
	})

	t.Run("has any after delete", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "hasany-del-user")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		// HasAny should return false when all users are soft-deleted.
		has, err := st.Users().HasAny(ctx)
		require.NoError(t, err)
		assert.False(t, has)
	})

	t.Run("update profile username conflict", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "conflict-alice")
		SeedUser(t, st, "conflict-bob")

		err := st.Users().UpdateProfile(ctx, store.UpdateUserProfileParams{
			ID: alice.ID, Username: "conflict-bob", DisplayName: alice.DisplayName,
		})
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("update email conflict", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "email-conflict-alice")
		bob := SeedUser(t, st, "email-conflict-bob")

		err := st.Users().UpdateEmail(ctx, store.UpdateUserEmailParams{
			ID: alice.ID, Email: bob.Email, EmailVerified: true,
		})
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("reuse username after soft delete", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "reuse-user")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		// Creating a new user with the same username should succeed.
		err = st.Users().Create(ctx, store.CreateUserParams{
			ID: id.Generate(), Username: "reuse-user",
			PasswordHash: "hash", DisplayName: "Reuse", Email: "reuse-new@example.com",
			EmailVerified: true, FirstCredentialExempt: true, IsAdmin: false,
		})
		require.NoError(t, err)
	})

	t.Run("reuse email after soft delete", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "reuse-email-user")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		// Creating a new user with the same email should succeed.
		err = st.Users().Create(ctx, store.CreateUserParams{
			ID: id.Generate(), Username: "reuse-email-user2",
			PasswordHash: "hash", DisplayName: "Reuse", Email: user.Email,
			EmailVerified: true, FirstCredentialExempt: true, IsAdmin: false,
		})
		require.NoError(t, err)
	})

	t.Run("promote pending email conflicting with existing email", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "promote-conflict-alice")
		bob := SeedUser(t, st, "promote-conflict-bob")

		// Set bob's pending email to alice's email.
		expires := time.Now().Add(24 * time.Hour)
		_, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      bob.ID,
			PendingEmail:            alice.Email,
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		require.NoError(t, err)

		// Promoting should fail with ErrConflict since alice already has that email.
		err = st.Users().PromotePendingEmail(ctx, bob.ID)
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("search finds user by exact username", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "searchable-user")

		q := "searchable-user"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 10},
		})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 1)
	})

	t.Run("delete already deleted user is no-op", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "double-del-user")

		err := st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)

		// Second delete should not error.
		err = st.Users().Delete(ctx, user.ID)
		require.NoError(t, err)
	})

	t.Run("search with nil query returns all", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "nilq-user1")
		SeedUser(t, st, "nilq-user2")

		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      nil,
			PageParams: store.PageParams{Limit: 100},
		})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(page.Rows), 2)
	})

	t.Run("update profile preserves email", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "preserve-email-user")

		err := st.Users().UpdateProfile(ctx, store.UpdateUserProfileParams{
			ID: user.ID, Username: "new-username", DisplayName: "New Name",
		})
		require.NoError(t, err)

		found, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "new-username", found.Username)
		assert.Equal(t, user.Email, found.Email, "email should be preserved")
	})

	t.Run("update email preserves username", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "preserve-uname-user")

		err := st.Users().UpdateEmail(ctx, store.UpdateUserEmailParams{
			ID: user.ID, Email: "new-email@example.com", EmailVerified: true,
		})
		require.NoError(t, err)

		found, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, "new-email@example.com", found.Email)
		assert.Equal(t, user.Username, found.Username, "username should be preserved")
	})

	t.Run("search with cursor and limit", func(t *testing.T) {
		st := s.NewStore(t)
		for i := 0; i < 5; i++ {
			if i > 0 {
				time.Sleep(5 * time.Millisecond)
			}
			SeedUser(t, st, fmt.Sprintf("pagesearch-%d", i))
		}

		q := "pagesearch"
		// First page.
		page1, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 2},
		})
		require.NoError(t, err)
		assert.Len(t, page1.Rows, 2)
		assert.True(t, page1.HasMore())

		// Second page using cursor.
		last := page1.Rows[len(page1.Rows)-1]
		cursor := store.EncodeCursor(last.CreatedAt, last.ID)
		page2, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Cursor: cursor, Limit: 2},
		})
		require.NoError(t, err)
		assert.Len(t, page2.Rows, 2)
	})

	t.Run("search cursor survives same-millisecond tie", func(t *testing.T) {
		st := s.NewStore(t)
		tie := time.Now().UTC().Truncate(time.Millisecond)
		older := SeedUser(t, st, "srtie-older")
		tiedA := SeedUser(t, st, "srtie-a")
		tiedB := SeedUser(t, st, "srtie-b")
		require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityUsers, older.ID, tie.Add(-time.Second)))
		require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityUsers, tiedA.ID, tie))
		require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityUsers, tiedB.ID, tie))

		q := "srtie"
		seen := pageThroughByOne(t, func(cursor string) (store.Page[store.UserListItem], error) {
			return st.Users().Search(ctx, store.SearchUsersParams{Query: &q, PageParams: store.PageParams{Cursor: cursor, Limit: 1}})
		})
		assert.ElementsMatch(t, []string{older.ID, tiedA.ID, tiedB.ID}, seen,
			"same-millisecond search results must not be skipped across page boundaries")
	})

	t.Run("search is case insensitive", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "MixedCaseSearchUser")

		q := "mixedcasesearchuser"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 10},
		})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 1)
	})

	t.Run("search is prefix not substring", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "alice")
		SeedUser(t, st, "superalice")

		// "alice" is a prefix of "alice" but NOT "superalice".
		q := "alice"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 10},
		})
		require.NoError(t, err)
		assert.Len(t, page.Rows, 1)
		assert.Equal(t, "alice", page.Rows[0].Username)
	})

	t.Run("username and email are case-normalized on create", func(t *testing.T) {
		st := s.NewStore(t)

		userID := id.Generate()
		err := st.Users().Create(ctx, store.CreateUserParams{
			ID: userID, Username: "MixedCase",
			PasswordHash: "hash", DisplayName: "Mixed", Email: "Mixed@Example.COM",
			EmailVerified: true, FirstCredentialExempt: true, IsAdmin: false,
		})
		require.NoError(t, err)

		// Stored username and email should be lowercase.
		user, err := st.Users().GetByID(ctx, userID)
		require.NoError(t, err)
		assert.Equal(t, "mixedcase", user.Username)
		assert.Equal(t, "mixed@example.com", user.Email)
	})

	t.Run("get by username is case-insensitive", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "lookupuser")

		// Lookup with different case should find the user.
		user, err := st.Users().GetByUsername(ctx, "LookupUser")
		require.NoError(t, err)
		assert.Equal(t, "lookupuser", user.Username)
	})

	t.Run("get by email is case-insensitive", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "emaillookup")

		// Lookup with different case should find the user.
		found, err := st.Users().GetByEmail(ctx, "EMAILLOOKUP@example.com")
		require.NoError(t, err)
		assert.Equal(t, user.ID, found.ID)
	})

	t.Run("mixed-case username conflicts with lowercase", func(t *testing.T) {
		st := s.NewStore(t)
		SeedUser(t, st, "conflictcase")

		// Creating with different case should conflict.
		err := st.Users().Create(ctx, store.CreateUserParams{
			ID: id.Generate(), Username: "ConflictCase",
			PasswordHash: "hash", DisplayName: "X", Email: "other@example.com",
			EmailVerified: true, FirstCredentialExempt: true, IsAdmin: false,
		})
		assert.ErrorIs(t, err, store.ErrConflict)
	})

	t.Run("search excludes deleted users without panic", func(t *testing.T) {
		st := s.NewStore(t)

		// Create and immediately soft-delete users so the bucket table has
		// entries but the hydrated result set is empty.
		for i := 0; i < 3; i++ {
			u := SeedUser(t, st, fmt.Sprintf("del-search-%d", i))
			err := st.Users().Delete(ctx, u.ID)
			require.NoError(t, err)
		}

		q := "del-search"
		page, err := st.Users().Search(ctx, store.SearchUsersParams{
			Query:      &q,
			PageParams: store.PageParams{Limit: 10},
		})
		require.NoError(t, err)
		assert.Empty(t, page.Rows)
	})

	t.Run("update profile conflict preserves original fields", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "rollback-profile-alice")
		SeedUser(t, st, "rollback-profile-bob")

		// Record alice's state before the conflicting update.
		before, err := st.Users().GetByID(ctx, alice.ID)
		require.NoError(t, err)

		// Try to rename alice to bob's username — should conflict.
		err = st.Users().UpdateProfile(ctx, store.UpdateUserProfileParams{
			ID: alice.ID, Username: "rollback-profile-bob", DisplayName: "Changed",
		})
		assert.ErrorIs(t, err, store.ErrConflict)

		// Verify alice's record is unchanged.
		after, err := st.Users().GetByID(ctx, alice.ID)
		require.NoError(t, err)
		assert.Equal(t, before.Username, after.Username, "username should be rolled back")
		assert.Equal(t, before.DisplayName, after.DisplayName, "display_name should be rolled back")
		assert.Equal(t, before.UpdatedAt.UnixMilli(), after.UpdatedAt.UnixMilli(), "updated_at should be rolled back")
	})

	t.Run("update email conflict preserves original fields", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "rollback-email-alice")
		bob := SeedUser(t, st, "rollback-email-bob")

		before, err := st.Users().GetByID(ctx, alice.ID)
		require.NoError(t, err)

		// Try to change alice's email to bob's — should conflict.
		err = st.Users().UpdateEmail(ctx, store.UpdateUserEmailParams{
			ID: alice.ID, Email: bob.Email, EmailVerified: false,
		})
		assert.ErrorIs(t, err, store.ErrConflict)

		after, err := st.Users().GetByID(ctx, alice.ID)
		require.NoError(t, err)
		assert.Equal(t, before.Email, after.Email, "email should be rolled back")
		assert.Equal(t, before.EmailVerified, after.EmailVerified, "email_verified should be rolled back")
		assert.Equal(t, before.UpdatedAt.UnixMilli(), after.UpdatedAt.UnixMilli(), "updated_at should be rolled back")
	})

	t.Run("promote pending email conflict preserves original fields", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "rollback-promote-alice")
		bob := SeedUser(t, st, "rollback-promote-bob")

		// Set bob's pending email to alice's email.
		token := verifycode.Generate()
		expires := time.Now().Add(24 * time.Hour)
		_, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      bob.ID,
			PendingEmail:            alice.Email,
			PendingEmailToken:       token,
			PendingEmailExpiresAt:   &expires,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		require.NoError(t, err)

		before, err := st.Users().GetByID(ctx, bob.ID)
		require.NoError(t, err)

		// Promoting should fail since alice already has that email.
		err = st.Users().PromotePendingEmail(ctx, bob.ID)
		assert.ErrorIs(t, err, store.ErrConflict)

		// Verify bob's record is unchanged — pending_email, token, and
		// updated_at should all be preserved.
		after, err := st.Users().GetByID(ctx, bob.ID)
		require.NoError(t, err)
		assert.Equal(t, before.Email, after.Email, "email should be rolled back")
		assert.Equal(t, before.EmailVerified, after.EmailVerified, "email_verified should be rolled back")
		assert.Equal(t, before.PendingEmail, after.PendingEmail, "pending_email should be preserved")
		assert.Equal(t, before.PendingEmailToken, after.PendingEmailToken, "pending_email_token should be preserved")
		assert.Equal(t, before.UpdatedAt.UnixMilli(), after.UpdatedAt.UnixMilli(), "updated_at should be rolled back")
	})
}
