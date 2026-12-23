package authintegration_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
)

// These tests cover the refresh-reuse paths the plan called out beyond
// what api_token_test.go already exercises:
//
//   - the compromise revocation cascades: once
//     ValidateAPIRefresh detects out-of-grace previous-hash reuse and
//     revokes the row, subsequent bearer validation also fails (the
//     same row backs both the access-token and refresh paths);
//   - concurrent refreshes of the same row don't tear: at most one
//     caller rotates, the others see either the new current or the
//     previous-within-grace path — never silent acceptance of a
//     stale refresh nor a row in an inconsistent state;
//   - presenting one row's refresh against a different row's id
//     fails as bad input (not as compromise) — this is the
//     bearer-shape attack where a stolen secret is paired with a
//     guessed token id.
//
// `api_token_test.go` covers the single-call validator behavior. This
// file exercises concurrent validation and the resulting row state.

func mintAPIToken(t *testing.T, st store.Store, v *auth.TokenValidator, userID string) (tokenID, currentSecret, refreshSecret string) {
	t.Helper()
	tokenID = id.Generate()
	pair := v.MintBearerPair(auth.BearerKindAPI, tokenID, time.Now(), auth.AccessTokenTTL, auth.RefreshTokenTTL)
	createAPIToken(t, st, userID, tokenID, pair)
	return tokenID, secretOf(t, pair.AccessBearer), secretOf(t, pair.RefreshBearer)
}

// createAPIToken stores a credential whose current secrets are those of pair.
func createAPIToken(t *testing.T, st store.Store, userID, tokenID string, pair auth.MintedBearerPair) {
	t.Helper()
	require.NoError(t, st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "test",
		GrantedScopes:    authscope.NonAdminGrant().String(),
		SecretHash:       pair.AccessHash,
		RefreshHash:      pair.RefreshHash,
	}))
}

// secretOf returns the secret that a bearer carries.
func secretOf(t *testing.T, bearer string) string {
	t.Helper()
	_, _, secret, err := auth.ParseBearer(bearer)
	require.NoError(t, err)
	return secret
}

func TestRefreshReuse_CompromiseRevocationCascadesToAccessBearer(t *testing.T) {
	st := newTestStore(t)
	v := newValidator(t, st)
	userID := seedUser(t, st)
	tokenID, _, prevSecret := mintAPIToken(t, st, v, userID)

	// Rotate so prevSecret moves to previous_refresh_hash with an
	// already-expired grace expiry. Reuse-after-grace must revoke.
	expiredGrace := time.Now().Add(-time.Hour)
	accessSecret := auth.MintAccessSecret()
	rows, err := st.APITokens().RotateRefresh(context.Background(), store.RotateAPITokenRefreshParams{
		ID:                       tokenID,
		NewSecretHash:            v.HashSecret(accessSecret),
		NewRefreshHash:           v.HashSecret(auth.MintAccessSecret()),
		PreviousRefreshHash:      v.HashSecret(prevSecret),
		PreviousRefreshExpiresAt: &expiredGrace,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	_, err = v.ValidateBearer(context.Background(), auth.FormatBearer(auth.BearerKindAPI, tokenID, accessSecret))
	require.NoError(t, err, "precondition: the rotated access bearer is live before refresh reuse")
	row, err := st.APITokens().GetByID(context.Background(), tokenID)
	require.NoError(t, err)
	require.Nil(t, row.RevokedAt)

	// Reuse outside grace → compromise → row revoked.
	_, _, err = v.ValidateAPIRefresh(context.Background(), auth.FormatBearer(auth.BearerKindAPI, tokenID, prevSecret))
	require.ErrorIs(t, err, auth.ErrRefreshReused)

	// The compromise revocation must also kill the access-token
	// path — otherwise an attacker who replayed an old refresh
	// could keep using the still-cached access bearer until the
	// hour-long TTL ran out.
	_, err = v.ValidateBearer(context.Background(), auth.FormatBearer(auth.BearerKindAPI, tokenID, accessSecret))
	require.Error(t, err, "access bearer must fail after compromise revocation")
	row, err = st.APITokens().GetByID(context.Background(), tokenID)
	require.NoError(t, err)
	assert.NotNil(t, row.RevokedAt)
}

func TestRefreshReuse_RevokedRowRefreshFails(t *testing.T) {
	st := newTestStore(t)
	v := newValidator(t, st)
	userID := seedUser(t, st)
	tokenID, _, refreshSecret := mintAPIToken(t, st, v, userID)

	// Admin-driven revoke (the cleanup path the AuthContextRegistry.EvictBearer
	// test already covers for the unary call). Refresh must reject
	// even though the secret matches the current refresh_hash.
	_, err := st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	_, _, err = v.ValidateAPIRefresh(context.Background(), auth.FormatBearer(auth.BearerKindAPI, tokenID, refreshSecret))
	require.Error(t, err, "refresh on a revoked row must fail")
	require.NotErrorIs(t, err, auth.ErrRefreshReused,
		"this is benign-revoke, not compromise — must not surface as ErrRefreshReused")
}

func TestRefreshReuse_CrossTokenSecretRejected(t *testing.T) {
	st := newTestStore(t)
	v := newValidator(t, st)
	userID := seedUser(t, st)
	rowA, _, refreshA := mintAPIToken(t, st, v, userID)
	rowB, _, _ := mintAPIToken(t, st, v, userID)

	// Pair token id B with token A's refresh secret. The PK lookup
	// hits row B; the hash compare misses; the path must fall
	// through to "invalid token", not revoke either row.
	_, _, err := v.ValidateAPIRefresh(context.Background(), auth.FormatBearer(auth.BearerKindAPI, rowB, refreshA))
	require.Error(t, err)
	require.NotErrorIs(t, err, auth.ErrRefreshReused,
		"cross-token shape attack must not be classified as compromise")

	rowAState, err := st.APITokens().GetByID(context.Background(), rowA)
	require.NoError(t, err)
	assert.Nil(t, rowAState.RevokedAt, "row A must remain unrevoked")
	rowBState, err := st.APITokens().GetByID(context.Background(), rowB)
	require.NoError(t, err)
	assert.Nil(t, rowBState.RevokedAt, "row B must remain unrevoked")
}

func TestRefreshReuse_ConcurrentRefreshDoesNotTearRow(t *testing.T) {
	st := newTestStore(t)
	v := newValidator(t, st)
	userID := seedUser(t, st)
	tokenID, _, refreshSecret := mintAPIToken(t, st, v, userID)

	// Many goroutines validate the same refresh concurrently. None
	// should fail — current_hash matches → all return retry=false.
	const racers = 16
	var (
		successes atomic.Int32
		failures  atomic.Int32
		retries   atomic.Int32
		wg        sync.WaitGroup
	)
	wg.Add(racers)
	for i := 0; i < racers; i++ {
		go func() {
			defer wg.Done()
			_, retry, err := v.ValidateAPIRefresh(context.Background(), auth.FormatBearer(auth.BearerKindAPI, tokenID, refreshSecret))
			switch {
			case err != nil:
				failures.Add(1)
			case retry:
				retries.Add(1)
			default:
				successes.Add(1)
			}
		}()
	}
	wg.Wait()

	assert.Zero(t, failures.Load(), "current refresh must not fail under concurrency")
	assert.Equal(t, int32(racers), successes.Load(),
		"all racers must observe the current refresh as valid")
	assert.Zero(t, retries.Load(),
		"none of these should hit the previous-hash grace path")
}

// rotateRefresh rotates the refresh token with the digest current, as the token endpoint
// does: each pair derives from the digest before it. It returns the new pair.
func rotateRefresh(t *testing.T, st store.Store, v *auth.TokenValidator, tokenID string, current []byte) auth.MintedBearerPair {
	t.Helper()
	pair := v.DeriveRefreshBearerPair(auth.BearerKindAPI, tokenID, current, time.Now(), auth.AccessTokenTTL, auth.RefreshTokenTTL)
	grace := time.Now().Add(auth.RefreshReuseGrace)
	rows, err := st.APITokens().RotateRefresh(t.Context(), store.RotateAPITokenRefreshParams{
		ID: tokenID, NewSecretHash: pair.AccessHash, NewRefreshHash: pair.RefreshHash,
		PreviousRefreshHash: current, PreviousRefreshExpiresAt: &grace,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	return pair
}

// A thief can rotate a stolen token as often as they like. The token that the victim
// still holds proves the theft, however many rotations ago it was current.
func TestRefreshReuse_AnOlderRotationRevokes(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	v := newValidator(t, st)
	tokenID := id.Generate()
	first := v.MintBearerPair(auth.BearerKindAPI, tokenID, time.Now(), auth.AccessTokenTTL, auth.RefreshTokenTTL)
	stolen := secretOf(t, first.RefreshBearer)

	// More rotations than a client makes in the whole life of a credential, twice over.
	// The row holds the digests of the last two refresh tokens only, so the test derives
	// the others without a write for each.
	current := first
	for range 2 * int(auth.AbsoluteTokenLifetime/auth.AccessTokenTTL) {
		current = v.DeriveRefreshBearerPair(auth.BearerKindAPI, tokenID, current.RefreshHash, time.Now(), auth.AccessTokenTTL, auth.RefreshTokenTTL)
	}
	createAPIToken(t, st, seedUser(t, st), tokenID, current)
	rotateRefresh(t, st, v, tokenID, current.RefreshHash)

	_, _, err := v.ValidateAPIRefresh(t.Context(), auth.FormatBearer(auth.BearerKindAPI, tokenID, stolen))
	require.ErrorIs(t, err, auth.ErrRefreshReused)
	row, err := st.APITokens().GetByID(t.Context(), tokenID)
	require.NoError(t, err)
	assert.NotNil(t, row.RevokedAt)

	_, _, err = v.ValidateAPIRefresh(t.Context(), auth.FormatBearer(auth.BearerKindAPI, tokenID, stolen))
	assert.ErrorIs(t, err, auth.ErrInvalidToken, "the credential is already revoked")
}

// Only a refresh token that the hub issued for this credential proves a theft. A token ID
// is not a secret, so a caller who knows only that must not be able to end the credential.
func TestRefreshReuse_ASecretThatIsNoRefreshTokenOfTheCredentialRevokesNothing(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	v := newValidator(t, st)
	userID := seedUser(t, st)
	tokenID, mintedAccess, first := mintAPIToken(t, st, v, userID)
	_, _, otherRefresh := mintAPIToken(t, st, v, userID)
	second := rotateRefresh(t, st, v, tokenID, v.HashSecret(first))
	third := rotateRefresh(t, st, v, tokenID, second.RefreshHash)

	for name, secret := range map[string]string{
		"a random secret":                       auth.MintAccessSecret(),
		"an empty secret with a seal of zeros":  strings.Repeat("A", 43),
		"a refresh token of another credential": otherRefresh,
		"the first access token":                mintedAccess,
		"the current access token":              secretOf(t, third.AccessBearer),
		"an older refresh token, shortened":     first[:len(first)-1],
		"an older refresh token, extended":      first + "A",
		"an older refresh token, altered":       "~" + first[1:],
	} {
		_, _, err := v.ValidateAPIRefresh(t.Context(), auth.FormatBearer(auth.BearerKindAPI, tokenID, secret))
		require.ErrorIs(t, err, auth.ErrInvalidToken, name)
	}
	row, err := st.APITokens().GetByID(t.Context(), tokenID)
	require.NoError(t, err)
	require.Nil(t, row.RevokedAt, "no secret above proves a theft")

	_, _, err = v.ValidateAPIRefresh(t.Context(), auth.FormatBearer(auth.BearerKindAPI, tokenID, first))
	require.ErrorIs(t, err, auth.ErrRefreshReused, "the unaltered older token does")
}
