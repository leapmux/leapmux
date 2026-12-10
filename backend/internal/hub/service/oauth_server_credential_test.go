package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// apiTokenWithScopes mints an API token with the given grant and expiry for the
// environment's user, and returns its row ID and its bearer.
func apiTokenWithScopes(t *testing.T, env *apiAuthEnv, scopes string, expiresAt *time.Time) (tokenID, bearer string) {
	t.Helper()
	tokenID = id.Generate()
	secret := auth.MintAccessSecret()
	require.NoError(t, env.store.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceDeviceCode,
		ID:               tokenID,
		UserID:           userid.MustNew(env.userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "describe-test",
		GrantedScopes:    scopes,
		SecretHash:       env.validator.HashSecret(secret),
		ExpiresAt:        expiresAt,
	}))
	return tokenID, auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)
}

// describeCredential calls GET /oauth/credential with bearer, or with no
// Authorization header when bearer is empty.
func describeCredential(t *testing.T, env *apiAuthEnv, method, bearer string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, env.server.URL+"/oauth/credential", nil)
	require.NoError(t, err)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := env.server.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// decodeDescription reads the 200 answer as a map, so a test can tell an absent
// field from a zero one.
func decodeDescription(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return body
}

func TestDescribeCredential_ReportsTheCallingAPIToken(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	expiresAt := env.now().Add(time.Hour)
	tokenID, bearer := apiTokenWithScopes(t, env, authscope.NonAdminGrant().String(), &expiresAt)

	body := decodeDescription(t, describeCredential(t, env, http.MethodGet, bearer))
	assert.Equal(t, tokenID, body["token_id"])
	assert.Equal(t, oauthapp.ControlCLIClientID, body["client_id"])
	assert.Equal(t, env.userID, body["user_id"])
	assert.Equal(t, "admin", body["username"], "the grant reaches account:read, so the answer names the account")
	assert.Equal(t, authscope.NonAdminGrant().String(), body["scope"])
	require.Contains(t, body, "expires_in")
	assert.InDelta(t, 3600, body["expires_in"], 1)
}

// A grant without account:read learns the ID of its account and not its name,
// because the name belongs to the profile that account:read guards.
func TestDescribeCredential_OmitsTheUsernameWithoutAccountRead(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	expiresAt := env.now().Add(time.Hour)
	tokenID, bearer := apiTokenWithScopes(t, env, "file:read worker:read", &expiresAt)

	body := decodeDescription(t, describeCredential(t, env, http.MethodGet, bearer))
	assert.Equal(t, tokenID, body["token_id"])
	assert.Equal(t, env.userID, body["user_id"])
	assert.NotContains(t, body, "username")
	canonical, err := authscope.Parse("file:read worker:read")
	require.NoError(t, err)
	assert.Equal(t, canonical.String(), body["scope"], "the scope is in the canonical order of /oauth/token")
}

// A token without its own expiry still ends at the absolute lifetime of every
// API token, and the answer reports that end.
func TestDescribeCredential_ReportsTheAbsoluteLifetimeOfATokenWithoutItsOwnExpiry(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	_, bearer := apiTokenWithScopes(t, env, authscope.NonAdminGrant().String(), nil)

	body := decodeDescription(t, describeCredential(t, env, http.MethodGet, bearer))
	require.Contains(t, body, "expires_in")
	assert.InDelta(t, auth.AbsoluteTokenLifetime.Seconds(), body["expires_in"], 5)
}

func TestDescribeCredential_RefusesACallerWithoutALiveAPIToken(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	expired := env.now().Add(-time.Minute)
	_, expiredBearer := apiTokenWithScopes(t, env, authscope.NonAdminGrant().String(), &expired)
	_, liveBearer := apiTokenWithScopes(t, env, authscope.NonAdminGrant().String(), nil)
	revokedID, revokedBearer := apiTokenWithScopes(t, env, authscope.NonAdminGrant().String(), nil)
	_, err := env.store.APITokens().Revoke(context.Background(), revokedID)
	require.NoError(t, err)

	for name, bearer := range map[string]string{
		"no credential": "",
		// Appending a character always yields a different secret. Flipping
		// the last character to a fixed one is a no-op when the generated
		// secret already ends with it.
		"a wrong secret":  liveBearer + "x",
		"an expired one":  expiredBearer,
		"a revoked one":   revokedBearer,
		"not a bearer at": "not-a-leapmux-bearer",
	} {
		t.Run(name, func(t *testing.T) {
			resp := describeCredential(t, env, http.MethodGet, bearer)
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			assert.Equal(t, `Bearer error="invalid_token"`, resp.Header.Get("WWW-Authenticate"))
		})
	}
}

// A delegation bearer belongs to a Worker's agent, and the CLI cannot save it
// as its own credential.
func TestDescribeCredential_RefusesADelegationToken(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	workerID, _ := seedDelegationFixtures(t, env)
	delegationID := id.Generate()
	secret := auth.MintAccessSecret()
	require.NoError(t, env.store.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read worker:read",
		ID:            delegationID,
		UserID:        userid.MustNew(env.userID),
		WorkerID:      workerID,
		SecretHash:    env.validator.HashSecret(secret),
		ExpiresAt:     time.Now().Add(time.Hour),
	}))

	resp := describeCredential(t, env, http.MethodGet, auth.FormatBearer(auth.BearerKindDelegation, delegationID, secret))
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	var body struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "unsupported_credential", body.Error)
}

func TestDescribeCredential_AcceptsOnlyGET(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	_, bearer := apiTokenWithScopes(t, env, authscope.NonAdminGrant().String(), nil)
	assert.Equal(t, http.StatusMethodNotAllowed, describeCredential(t, env, http.MethodPost, bearer).StatusCode)
}
