package revocationwatcher_test

// Integration tests that pin the cross-process contract: each admin
// CLI revocation path records durable revocation events, and the watcher
// in turn drives EvictBearer / RevokeUserAuthContextAtGeneration +
// CloseChannelsByBearer / CloseChannelsByUserRevocation. The admin commands
// themselves run in a separate process from the hub in production;
// these tests exercise the database side they share.

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/revocationwatcher"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
)

// TestAdminPath_APITokenRevoke_ClosesBearerChannels mirrors what
// `leapmux control admin api-token revoke --id <id>` does (Revoke a single
// row). The watcher must pick that up and close any bearer-keyed
// channel that token authenticated.
func TestAdminPath_APITokenRevoke_ClosesBearerChannels(t *testing.T) {
	env := setup(t)

	apiTokenID := id.Generate()
	require.NoError(t, env.st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       apiTokenID, UserID: userid.MustNew(env.userID), ClientID: oauthapp.ControlCLIClientID, InstallationName: "test", GrantedScopes: authscope.NonAdminGrant().String(),
		SecretHash: []byte("hash"),
	}))

	// Admin CLI revoke shape: the row gets revoked_at; cache /
	// channel teardown is the watcher's job.
	_, err := env.st.APITokens().Revoke(context.Background(), apiTokenID)
	require.NoError(t, err)

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.Equal(t, []string{apiTokenID}, env.closer.bearerSnapshot())
}

// TestAdminPath_UserDelete_TearsDownEverything emulates the
// `leapmux control admin user delete` admin transaction: every credential
// the user had — sessions (separate concern), api_tokens,
// delegation_tokens — gets revoked, and `users.auth_generation`
// is bumped. The generation-bearing user event closes every channel;
// individual bearer events would be redundant for this atomic path.
func TestAdminPath_UserDelete_TearsDownEverything(t *testing.T) {
	env := setup(t)

	apiTok := id.Generate()
	require.NoError(t, env.st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       apiTok, UserID: userid.MustNew(env.userID), ClientID: oauthapp.ControlCLIClientID, InstallationName: "test", GrantedScopes: authscope.NonAdminGrant().String(),
		SecretHash: []byte("hash"),
	}))
	env.seedDelegationToken(t)

	// Mimic the admin transaction sequence.
	require.NoError(t, env.st.RunInTransaction(context.Background(), func(tx store.Store) error {
		if _, err := tx.APITokens().RevokeByUser(context.Background(), userid.MustNew(env.userID)); err != nil {
			return err
		}
		if _, err := tx.DelegationTokens().RevokeByUser(context.Background(), userid.MustNew(env.userID)); err != nil {
			return err
		}
		_, err := tx.Users().RevokeUserTokens(context.Background(), userid.MustNew(env.userID))
		return err
	}))

	require.NoError(t, env.watcher.RunOnce(context.Background()))

	assert.Empty(t, env.closer.bearerSnapshot())
	assert.Equal(t, []string{env.userID}, env.closer.userSnapshot())
}

// TestAdminPath_ResetPassword_RevokesTokensAndChannels mirrors
// `leapmux recover password reset`. The shape is the same as
// user delete except the user row stays and sessions are deleted
// instead of soft-revoked; from the watcher's perspective only
// the (api_tokens revoke + delegation revoke + auth_generation
// bump) tuple matters.
func TestAdminPath_ResetPassword_RevokesTokensAndChannels(t *testing.T) {
	env := setup(t)
	apiTok := id.Generate()
	require.NoError(t, env.st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       apiTok, UserID: userid.MustNew(env.userID), ClientID: oauthapp.ControlCLIClientID, InstallationName: "test", GrantedScopes: authscope.NonAdminGrant().String(),
		SecretHash: []byte("hash"),
	}))
	env.seedDelegationToken(t)

	require.NoError(t, env.st.RunInTransaction(context.Background(), func(tx store.Store) error {
		if _, err := tx.APITokens().RevokeByUser(context.Background(), userid.MustNew(env.userID)); err != nil {
			return err
		}
		if _, err := tx.DelegationTokens().RevokeByUser(context.Background(), userid.MustNew(env.userID)); err != nil {
			return err
		}
		_, err := tx.Users().RevokeUserTokens(context.Background(), userid.MustNew(env.userID))
		return err
	}))

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.Empty(t, env.closer.bearerSnapshot())
	assert.Equal(t, []string{env.userID}, env.closer.userSnapshot())
}

// TestAdminPath_SessionRevokeUser_TearsDownAllChannels mirrors
// `leapmux control admin session revoke-user`. Sessions are deleted (the
// watcher doesn't see those — they're hard-deleted, not flagged),
// so the user-wide auth_generation bump carries the signal for cookie
// channels; api / delegation tokens are revoked in the same
// transaction.
func TestAdminPath_SessionRevokeUser_TearsDownAllChannels(t *testing.T) {
	env := setup(t)
	apiTok := id.Generate()
	require.NoError(t, env.st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       apiTok, UserID: userid.MustNew(env.userID), ClientID: oauthapp.ControlCLIClientID, InstallationName: "test", GrantedScopes: authscope.NonAdminGrant().String(),
		SecretHash: []byte("hash"),
	}))
	env.seedDelegationToken(t)

	require.NoError(t, env.st.RunInTransaction(context.Background(), func(tx store.Store) error {
		// sessions are hard-deleted in production; from the
		// watcher's point of view this is a no-op.
		if _, err := tx.APITokens().RevokeByUser(context.Background(), userid.MustNew(env.userID)); err != nil {
			return err
		}
		if _, err := tx.DelegationTokens().RevokeByUser(context.Background(), userid.MustNew(env.userID)); err != nil {
			return err
		}
		_, err := tx.Users().RevokeUserTokens(context.Background(), userid.MustNew(env.userID))
		return err
	}))

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.Empty(t, env.closer.bearerSnapshot())
	assert.Equal(t, []string{env.userID}, env.closer.userSnapshot())
}

// TestAdminPath_RevokeAdmin_FencesUserCredentials mirrors
// `leapmux control admin user grant-admin` / `revoke-admin`. A grant stays on the soft user_info
// path (no channel teardown); a demotion emits a generation-bearing
// user_tokens event that CloseChannelsByUserRevocation fences.
func TestAdminPath_RevokeAdmin_FencesUserCredentials(t *testing.T) {
	env := setup(t)
	ctx := context.Background()
	// Use a non-admin so UpdateAdmin(true) is a real grant, not a no-op on
	// the already-admin fixture.
	targetID := hubtestutil.CreateTestUser(t, env.st, "gate-user", "password-gate-user-123")

	require.NoError(t, env.st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
		ID: targetID, IsAdmin: true,
	}))
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Empty(t, env.closer.userSnapshot(), "grant must not fence live streams")

	require.NoError(t, env.st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
		ID: targetID, IsAdmin: false,
	}))
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{targetID}, env.closer.userSnapshot())
}

// TestAdminPath_UnverifyEmail_FencesUserCredentials mirrors an admin
// `user update --email-verified=false`. Verify (grant) stays soft; un-verify
// fences via the same user_tokens watcher path as revoke-admin.
func TestAdminPath_UnverifyEmail_FencesUserCredentials(t *testing.T) {
	env := setup(t)
	ctx := context.Background()

	require.NoError(t, env.st.Users().UpdateEmailVerified(ctx, store.UpdateUserEmailVerifiedParams{
		ID: env.userID, EmailVerified: true,
	}))
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Empty(t, env.closer.userSnapshot(), "verify grant must not fence live streams")

	require.NoError(t, env.st.Users().UpdateEmailVerified(ctx, store.UpdateUserEmailVerifiedParams{
		ID: env.userID, EmailVerified: false,
	}))
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{env.userID}, env.closer.userSnapshot())
}

// TestCrossHubPath_CompleteRecovery_FencesOldCredentials verifies that
// self-service account recovery emits a durable user_tokens event carrying the
// committed generation so peer Hubs evict caches and close old-generation
// channels.
func createTestOAuthApp(t *testing.T, st store.Store, name, scopes string) string {
	t.Helper()
	appID := id.Generate()
	_, err := st.OAuthClients().Create(context.Background(), store.CreateOAuthClientParams{
		ClientID:           appID,
		ClientName:         name,
		RedirectURIs:       "https://app.example.com/callback",
		Scopes:             scopes,
		GrantTypes:         "authorization_code refresh_token",
		ElevationAllowed:   true,
		RegistrationSource: store.OAuthClientSourceAdmin,
	})
	require.NoError(t, err)
	return appID
}

func updateTestOAuthAppScopes(t *testing.T, st store.Store, appID, name, scopes string, caller userid.UserID) {
	t.Helper()
	updated, _, err := st.OAuthClients().Update(context.Background(), store.UpdateOAuthClientParams{
		ClientID:      appID,
		ClientName:    name,
		RedirectURIs:  "https://app.example.com/callback",
		Scopes:        scopes,
		GrantTypes:    "authorization_code refresh_token",
		CallerUserID:  caller,
		CallerIsAdmin: true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, updated)
}

func registerTestBearerLease(t *testing.T, cache *auth.AuthContextRegistry, userID, tokenID string, policyGen int64) context.Context {
	t.Helper()
	leaseCtx, leaseCancel := context.WithCancel(context.Background())
	rel, outcome := cache.RegisterAuthenticatedLease(context.Background(), &auth.UserInfo{
		ID:                     userid.MustNew(userID),
		Credential:             auth.APICredential(tokenID),
		ClientPolicyGeneration: policyGen,
	}, leaseCancel)
	require.Equal(t, auth.LeaseGranted, outcome)
	t.Cleanup(rel)
	return leaseCtx
}

func TestCrossHubPath_CompleteRecovery_FencesOldCredentials(t *testing.T) {
	t.Parallel()
	env := setup(t)
	ctx := context.Background()

	now := time.Now().UTC()
	minted, err := env.st.Users().SetPendingRecovery(ctx, store.SetPendingRecoveryParams{
		ID:                         env.userID,
		PendingRecoveryToken:       "recovery-hash",
		PendingRecoveryExpiresAt:   now.Add(time.Hour),
		PendingRecoveryUnblockedAt: now.Add(time.Minute),
		Now:                        now,
	})
	require.NoError(t, err)
	require.True(t, minted)

	rev, err := env.st.Users().CompleteRecovery(ctx, store.CompleteRecoveryParams{
		ID:                    env.userID,
		PasswordHash:          "new-hash",
		FirstCredentialExempt: true,
		PendingRecoveryToken:  "recovery-hash",
	})
	require.NoError(t, err)

	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{env.userID}, env.closer.userSnapshot())
	assert.Equal(t, []int64{rev.AuthGeneration}, env.closer.userGenerationSnapshot())
}

// TestCrossHubPath_OAuthClientAppRevokeAndDisconnect_CloseBearerChannels
// verifies that OAuthClients().RevokeTokens (RevokeApp) and
// OAuthClients().RevokeUserTokens (DisconnectApp) emit durable per-token
// revocation events consumed by peer Hubs.
func TestCrossHubPath_OAuthClientAppRevokeAndDisconnect_CloseBearerChannels(t *testing.T) {
	t.Parallel()
	env := setup(t)
	ctx := context.Background()
	otherUserID := hubtestutil.CreateTestUser(t, env.st, "other-member", "other-member-password")

	appID := createTestOAuthApp(t, env.st, "shared-app", "workspace:read workspace:write")

	tokAlice := id.Generate()
	tokBob := id.Generate()
	require.NoError(t, env.st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokAlice, UserID: userid.MustNew(env.userID), ClientID: appID,
		InstallationName: "alice", GrantedScopes: "workspace:read", SecretHash: []byte("h1"),
	}))
	require.NoError(t, env.st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokBob, UserID: userid.MustNew(otherUserID), ClientID: appID,
		InstallationName: "bob", GrantedScopes: "workspace:read", SecretHash: []byte("h2"),
	}))

	// DisconnectApp for Alice closes only Alice's token.
	revoked, _, err := env.st.OAuthClients().RevokeUserTokens(ctx, appID, userid.MustNew(env.userID))
	require.NoError(t, err)
	assert.EqualValues(t, 1, revoked)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokAlice}, env.closer.bearerSnapshot())

	// RevokeApp closes remaining live tokens (Bob's) without re-closing Alice's.
	revoked, _, err = env.st.OAuthClients().RevokeTokens(ctx, appID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, revoked)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokAlice, tokBob}, env.closer.bearerSnapshot())
}

// TestCrossHubPath_OAuthClientPolicyChanges_PropagateAcrossHubs verifies scope
// narrowing (policy-generation-selective teardown sparing post-narrowing
// reconnects), scope widening (cache-only invalidation), and elevation_allowed
// toggle (cache-only invalidation), asserting real AuthContextRegistry cache
// eviction on widening and elevation toggles.
func TestCrossHubPath_OAuthClientPolicyChanges_PropagateAcrossHubs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	adminUser, err := st.Users().GetByUsername(ctx, "admin")
	require.NoError(t, err)
	callerUID := userid.MustNew(adminUser.ID)

	validator, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	interceptor, cache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher:  hubtestutil.TestSecretHasher(),
		Store:          st,
		TokenValidator: validator,
	})
	t.Cleanup(cache.Stop)

	closer := &fakeCloser{}
	watcher := revocationwatcher.New(st, auth.NewCredentialLifecycleEffects(cache, closer, nil))
	require.NoError(t, watcher.SeedCursor(ctx))
	t.Cleanup(func() { require.NoError(t, watcher.Close(ctx)) })

	appID := createTestOAuthApp(t, st, "policy-app", "workspace:read workspace:write")

	tokReadOnly := id.Generate()
	tokReadWrite := id.Generate()
	roSecret := "secret-ro-" + id.Generate()
	rwSecret := "secret-rw-" + id.Generate()
	elevProven := time.Now().UTC()
	elevExpires := elevProven.Add(15 * time.Minute)
	require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokReadOnly, UserID: callerUID, ClientID: appID,
		InstallationName: "ro", GrantedScopes: "workspace:read", SecretHash: validator.HashSecret(roSecret),
	}))
	require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokReadWrite, UserID: callerUID, ClientID: appID,
		InstallationName: "rw", GrantedScopes: "workspace:read workspace:write", SecretHash: validator.HashSecret(rwSecret),
	}))
	_, err = st.APITokens().Elevate(ctx, store.ElevateAPITokenParams{
		TokenID: tokReadWrite, UserID: callerUID, ElevationProvenAt: elevProven, ElevationExpiresAt: elevExpires,
	}, elevProven)
	require.NoError(t, err)

	rwBearer := auth.FormatBearer(auth.BearerKindAPI, tokReadWrite, rwSecret)
	authViaInterceptor := func() *auth.UserInfo {
		t.Helper()
		var got *auth.UserInfo
		srv := connect.NewServer()
		srv.Register(connect.Method{
			Spec: connect.Spec{
				Procedure:  leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure,
				StreamType: connect.StreamTypeUnary,
			},
			Handler: interceptor(func(innerCtx context.Context, _ connect.Spec, _ connect.ServerStream) error {
				got = auth.GetUser(innerCtx)
				return nil
			}),
		})
		info := &connect.CallInfo{}
		info.RequestHeader().Set("Authorization", "Bearer "+rwBearer)
		require.NoError(t, srv.Call(ctx, leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, info, nil))
		require.NotNil(t, got)
		return got
	}

	// Warm the interceptor cache before narrowing and capture initial policyGen=0.
	initialUser := authViaInterceptor()
	assert.True(t, initialUser.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE))
	assert.Equal(t, int64(0), initialUser.ClientPolicyGeneration)

	roCtx := registerTestBearerLease(t, cache, adminUser.ID, tokReadOnly, 0)
	rwCtx := registerTestBearerLease(t, cache, adminUser.ID, tokReadWrite, 0)

	// Narrow ceiling from read+write to read-only: only tokReadWrite loses a scope.
	updateTestOAuthAppScopes(t, st, appID, "policy-app", "workspace:read", callerUID)

	// Simulate a client that already reconnected with the narrowed policy
	// BEFORE the watcher replays the durable narrowing event. Its fresh
	// UserInfo carries ClientPolicyGeneration=1 and must survive watcher replay.
	reloadedTok, err := st.APITokens().GetByID(ctx, tokReadWrite)
	require.NoError(t, err)
	assert.Equal(t, int64(1), reloadedTok.ClientPolicyGeneration)
	rwPostNarrowCtx := registerTestBearerLease(t, cache, adminUser.ID, tokReadWrite, reloadedTok.ClientPolicyGeneration)

	require.NoError(t, watcher.RunOnce(ctx))
	narrowedIDs, narrowedGens := closer.narrowedBearerSnapshot()
	assert.Equal(t, []string{tokReadWrite}, narrowedIDs)
	assert.Equal(t, []int64{1}, narrowedGens)
	assert.Empty(t, closer.bearerSnapshot(), "narrowing must use policy-generation-selective channel close")
	assert.NoError(t, roCtx.Err(), "read-only token lease must survive narrowing")
	assert.Error(t, rwCtx.Err(), "pre-narrowing token lease must be canceled")
	assert.NoError(t, rwPostNarrowCtx.Err(), "post-narrowing reconnected token lease must survive watcher replay")

	// Warm the bearer cache with the narrowed read-only scopes (so widening
	// below proves AuthContextRegistry cache eviction actually happens).
	narrowedUser := authViaInterceptor()
	assert.False(t, narrowedUser.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE),
		"narrowing must evict stale pre-narrowing cached scopes")
	assert.Equal(t, int64(1), narrowedUser.ClientPolicyGeneration)

	// Widen ceiling back to read+write: cache-only invalidation (no channel close, leases stay live, cache refreshes).
	updateTestOAuthAppScopes(t, st, appID, "policy-app", "workspace:read workspace:write", callerUID)
	require.NoError(t, watcher.RunOnce(ctx))
	narrowedAfterWiden, _ := closer.narrowedBearerSnapshot()
	assert.Equal(t, []string{tokReadWrite}, narrowedAfterWiden, "widening must not close channels")
	assert.NoError(t, roCtx.Err())
	assert.NoError(t, rwPostNarrowCtx.Err())
	widenedUser := authViaInterceptor()
	assert.True(t, widenedUser.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE),
		"widening must evict AuthContextRegistry cache so the next request sees workspace:write immediately")
	assert.True(t, widenedUser.Elevation.IsCurrent(time.Now().UTC()), "elevation should be active before disabling elevation_allowed")

	// Disable elevation_allowed: cache-only invalidation for live tokens (no channel close, leases stay live, cache drops elevation).
	toggled, _, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
		ClientID:         appID,
		ElevationAllowed: false,
		CallerUserID:     callerUID,
		CallerIsAdmin:    true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, toggled)
	require.NoError(t, watcher.RunOnce(ctx))
	narrowedAfterToggle, _ := closer.narrowedBearerSnapshot()
	assert.Equal(t, []string{tokReadWrite}, narrowedAfterToggle, "elevation toggle must not close channels")
	assert.NoError(t, roCtx.Err())
	assert.NoError(t, rwPostNarrowCtx.Err())
	postToggleUser := authViaInterceptor()
	assert.False(t, postToggleUser.Elevation.IsCurrent(time.Now().UTC()),
		"disabling elevation_allowed must evict AuthContextRegistry cache so the next request sees zeroed elevation")
	assert.True(t, postToggleUser.Credential.AppElevationDisabled())
}
