package storetest

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// floorProbeResidue is the sub-millisecond tail carried by every bound instant
// in this group. The 750us half is deliberately >= 500us: a dialect that
// ROUNDS sub-millisecond fractions to its column precision (MySQL/TiDB
// DATETIME(3) round half up; SQLite's strftime '%f' does too before its
// Go-side floor) would store the NEXT millisecond and fail the "never after
// the requested instant" pin. The 999ns tail additionally exercises the nanosecond ->
// microsecond conversion on dialects that keep microsecond precision
// (pgx floors it for Postgres-family timestamptz columns).
const floorProbeResidue = 750*time.Microsecond + 999*time.Nanosecond

// floorProbe returns a future instant i whole milliseconds past a common
// base, carrying floorProbeResidue and expressed in boundaryZone (non-UTC, so
// offset normalization stays pinned too). Future-dated so liveness-guarded
// readbacks (GetActive, Extend) see the row as live.
func floorProbe(base time.Time, i int) time.Time {
	return base.Add(time.Duration(i)*time.Millisecond + floorProbeResidue).In(boundaryZone)
}

func floorProbeBase() time.Time {
	return time.Now().Add(time.Hour).Truncate(time.Millisecond)
}

// assertStoredInstant pins the round-trip contract for a Go-bound instant:
// the stored value must land inside [requested floored to ms, requested].
// "Never after the requested instant" is the load-bearing half -- a stored
// deadline that postdates the minted one overclaims remaining lifetime (a
// ceil-to-seconds report gains a whole second, see the api-token refresh CAS
// test). "Never below the ms floor" rejects coarser truncation (e.g. to whole
// seconds).
func assertStoredInstant(t *testing.T, label string, requested, stored time.Time) {
	t.Helper()
	floor := requested.Truncate(time.Millisecond)
	assert.False(t, stored.After(requested),
		"%s: stored %s postdates the requested %s -- the sub-ms fraction was rounded up",
		label, stored.UTC().Format(time.RFC3339Nano), requested.UTC().Format(time.RFC3339Nano))
	assert.False(t, stored.Before(floor),
		"%s: stored %s predates the requested instant's ms floor %s -- precision coarser than a millisecond",
		label, stored.UTC().Format(time.RFC3339Nano), floor.UTC().Format(time.RFC3339Nano))
}

// testTimeFloor pins that every dialect FLOORS Go-bound instants to its
// column precision instead of rounding: reading a just-written deadline back
// must never yield a later instant than the one the caller minted. SQLite
// enforces this Go-side (sqltime.SQLiteTime/SQLiteNullTime.Value floor, because
// strftime '%f' rounds), MySQL/TiDB likewise Go-side (sqltime.MySQLTime, because
// the server rounds DATETIME(3) inserts half-up), and Postgres-family dialects
// via pgtime.Time (pgx floors nanoseconds to timestamptz microseconds). Each subtest drives a
// deadline-bearing write path through the store API with sub-millisecond
// probes and pins the readback.
func (s *Suite) testTimeFloor(t *testing.T) {
	t.Run("delegation token create floors bound expiry", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")
		worker := SeedWorker(t, st, user.ID)
		base := floorProbeBase()

		tokenID := id.Generate()
		expiresAt := floorProbe(base, 0)
		require.NoError(t, st.DelegationTokens().Create(ctx, store.CreateDelegationTokenParams{
			GrantedScopes: "workspace:read workspace:write worker:read",
			ID:            tokenID,
			UserID:        userid.MustNew(user.ID),
			WorkerID:      worker.ID,
			SecretHash:    []byte("secret"),
			ExpiresAt:     expiresAt,
		}))

		tok, err := st.DelegationTokens().GetByID(ctx, tokenID)
		require.NoError(t, err)
		assertStoredInstant(t, "expires_at", expiresAt, tok.ExpiresAt)
	})

	t.Run("api token create floors bound expiries", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")
		base := floorProbeBase()

		tokenID := id.Generate()
		expiresAt := floorProbe(base, 0)
		refreshExpiresAt := floorProbe(base, 1)
		require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance:         store.APITokenIssuanceAuthorizationCode,
			ID:               tokenID,
			UserID:           userid.MustNew(user.ID),
			ClientID:         oauthapp.ControlCLIClientID,
			InstallationName: "floor-client",
			GrantedScopes:    authscope.NonAdminGrant().String(),
			SecretHash:       []byte("secret"),
			ExpiresAt:        &expiresAt,
			RefreshExpiresAt: &refreshExpiresAt,
		}))

		tok, err := st.APITokens().GetByID(ctx, tokenID)
		require.NoError(t, err)
		require.NotNil(t, tok.ExpiresAt)
		assertStoredInstant(t, "expires_at", expiresAt, *tok.ExpiresAt)
		require.NotNil(t, tok.RefreshExpiresAt)
		assertStoredInstant(t, "refresh_expires_at", refreshExpiresAt, *tok.RefreshExpiresAt)
	})

	t.Run("session create and touch floor bound instants", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")
		base := floorProbeBase()

		sessionID := id.Generate()
		expiresAt := floorProbe(base, 0)
		createdLastActive := floorProbe(base.Add(-2*time.Minute), 0)
		require.NoError(t, st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
			ID:           sessionID,
			UserID:       userid.MustNew(user.ID),
			ExpiresAt:    expiresAt,
			LastActiveAt: createdLastActive,
		}))
		sess, err := st.Sessions().GetByID(ctx, sessionID, time.Now().UTC())
		require.NoError(t, err)
		assertStoredInstant(t, "expires_at", expiresAt, sess.ExpiresAt)
		assertStoredInstant(t, "last_active_at", createdLastActive, sess.LastActiveAt)

		// Touch writes both expires_at and last_active_at from caller-bound
		// hub-clock instants; LastActiveAt in TouchSessionParams is the
		// throttle threshold in the WHERE. A threshold after createdLastActive
		// and a touchedNow before expiresAt guarantee the conditional update
		// matches the just-created row.
		touchedExpiresAt := floorProbe(base, 2)
		touchedNow := floorProbe(base.Add(-time.Minute), 0)
		n, err := st.Sessions().Touch(ctx, store.TouchSessionParams{
			ID:           sessionID,
			ExpiresAt:    touchedExpiresAt,
			LastActiveAt: floorProbe(base, 1),
		}, touchedNow)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		sess, err = st.Sessions().GetByID(ctx, sessionID, touchedNow)
		require.NoError(t, err)
		assertStoredInstant(t, "touched expires_at", touchedExpiresAt, sess.ExpiresAt)
		assertStoredInstant(t, "touched last_active_at", touchedNow, sess.LastActiveAt)
	})

	t.Run("registration key create and extend floor bound expiry", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")
		base := floorProbeBase()

		expiresAt := floorProbe(base, 0)
		regID := SeedRegistrationKey(t, st, user.ID, expiresAt)
		key, err := st.RegistrationKeys().GetByID(ctx, regID)
		require.NoError(t, err)
		assertStoredInstant(t, "expires_at", expiresAt, key.ExpiresAt)

		extendedExpiresAt := floorProbe(base, 1)
		n, err := st.RegistrationKeys().Extend(ctx, store.ExtendRegistrationKeyParams{
			ID:        regID,
			CreatedBy: userid.MustNew(user.ID),
			ExpiresAt: extendedExpiresAt,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		key, err = st.RegistrationKeys().GetByID(ctx, regID)
		require.NoError(t, err)
		assertStoredInstant(t, "extended expires_at", extendedExpiresAt, key.ExpiresAt)
	})

	t.Run("cli authorization code create floors bound expiry", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")

		expiresAt := floorProbe(floorProbeBase(), 0)
		codeHash := FixtureSecretHash("floor-code")
		require.NoError(t, st.OAuthAuthorizationCodes().Create(ctx, store.CreateOAuthAuthorizationCodeParams{
			ClientID:      oauthapp.ControlCLIClientID,
			GrantedScopes: authscope.NonAdminGrant().String(),
			CodeHash:      codeHash,
			UserID:        userid.MustNew(user.ID),
			CodeChallenge: "challenge",
			ExpiresAt:     expiresAt,
			Redemption:    store.RedemptionKindToken,
		}))

		code, err := st.OAuthAuthorizationCodes().GetActive(ctx, codeHash, time.Now().UTC())
		require.NoError(t, err)
		assertStoredInstant(t, "expires_at", expiresAt, code.ExpiresAt)
	})

	t.Run("pending email expiry floors bound instant", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")

		expiresAt := floorProbe(floorProbeBase(), 0)
		minted, err := st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			ID:                      user.ID,
			PendingEmail:            "floor@example.com",
			PendingEmailToken:       "TOKEN1",
			PendingEmailExpiresAt:   &expiresAt,
			PendingEmailUnblockedAt: time.Now().UTC().Add(time.Minute),
			Now:                     time.Now().UTC(),
		})
		mustSetPendingEmail(t, minted, err)

		got, err := st.Users().GetByID(ctx, user.ID)
		require.NoError(t, err)
		require.NotNil(t, got.PendingEmailExpiresAt)
		assertStoredInstant(t, "pending_email_expires_at", expiresAt, *got.PendingEmailExpiresAt)
	})

	t.Run("command receipt insert floors bound expiry", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-user")
		uid := userid.MustNew(user.ID)

		expiresAt := floorProbe(floorProbeBase(), 0)
		require.NoError(t, st.CommandReceipts().InsertCommandReceipt(ctx, store.InsertCommandReceiptParams{
			UserID:          uid,
			IdempotencyKey:  "floor-cmd",
			PrincipalID:     user.ID,
			RequestHash:     FixtureSecretHash("floor-cmd"),
			ResponsePayload: []byte("floor-resp"),
			ExpiresAt:       expiresAt,
		}))

		row, err := st.CommandReceipts().GetCommandReceipt(ctx, uid, "floor-cmd")
		require.NoError(t, err)
		assertStoredInstant(t, "expires_at", expiresAt, row.ExpiresAt)
	})

	t.Run("checkout pin upsert floors bound created_at", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "floor-pin-user")
		uid := userid.MustNew(user.ID)
		wsID := SeedWorkspace(t, st, user.ID, "floor-ws")
		worker := SeedWorker(t, st, user.ID)

		createdAt := floorProbe(floorProbeBase(), 0)
		require.NoError(t, st.Layout().UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{
			UserID:      uid,
			WorkspaceID: wsID,
			PinID:       "floor-pin",
			WorkerID:    worker.ID,
			CreatedAt:   createdAt,
		}))

		pins, err := st.Layout().ListCheckoutPinsByWorkspace(ctx, uid, wsID)
		require.NoError(t, err)
		require.Len(t, pins, 1)
		assertStoredInstant(t, "created_at", createdAt, pins[0].CreatedAt)
	})
}
