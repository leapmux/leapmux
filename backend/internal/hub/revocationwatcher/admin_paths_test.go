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

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/oauthapp"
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
func TestCrossHubPath_CompleteRecovery_FencesOldCredentials(t *testing.T) {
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
	env := setup(t)
	ctx := context.Background()
	otherUserID := hubtestutil.CreateTestUser(t, env.st, "other-member", "other-member-password")

	appID := id.Generate()
	_, err := env.st.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
		ClientID:           appID,
		ClientName:         "shared-app",
		RedirectURIs:       "https://app.example.com/callback",
		Scopes:             "workspace:read workspace:write",
		GrantTypes:         "authorization_code refresh_token",
		ElevationAllowed:   true,
		RegistrationSource: store.OAuthClientSourceAdmin,
	})
	require.NoError(t, err)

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
	revoked, err := env.st.OAuthClients().RevokeUserTokens(ctx, appID, userid.MustNew(env.userID))
	require.NoError(t, err)
	assert.EqualValues(t, 1, revoked)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokAlice}, env.closer.bearerSnapshot())

	// RevokeApp closes remaining live tokens (Bob's) without re-closing Alice's.
	revoked, err = env.st.OAuthClients().RevokeTokens(ctx, appID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, revoked)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokAlice, tokBob}, env.closer.bearerSnapshot())
}

// TestCrossHubPath_OAuthClientPolicyChanges_PropagateAcrossHubs verifies scope
// narrowing (tears down only tokens that lost a scope), scope widening
// (cache-only invalidation), and elevation_allowed toggle (cache-only
// invalidation).
func TestCrossHubPath_OAuthClientPolicyChanges_PropagateAcrossHubs(t *testing.T) {
	env := setup(t)
	ctx := context.Background()

	appID := id.Generate()
	_, err := env.st.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
		ClientID:           appID,
		ClientName:         "policy-app",
		RedirectURIs:       "https://app.example.com/callback",
		Scopes:             "workspace:read workspace:write",
		GrantTypes:         "authorization_code refresh_token",
		ElevationAllowed:   true,
		RegistrationSource: store.OAuthClientSourceAdmin,
	})
	require.NoError(t, err)

	tokReadOnly := id.Generate()
	tokReadWrite := id.Generate()
	require.NoError(t, env.st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokReadOnly, UserID: userid.MustNew(env.userID), ClientID: appID,
		InstallationName: "ro", GrantedScopes: "workspace:read", SecretHash: []byte("h-ro"),
	}))
	require.NoError(t, env.st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokReadWrite, UserID: userid.MustNew(env.userID), ClientID: appID,
		InstallationName: "rw", GrantedScopes: "workspace:read workspace:write", SecretHash: []byte("h-rw"),
	}))

	// Register live leases for both tokens before narrowing to confirm
	// narrowing cancels only tokReadWrite and leaves tokReadOnly untouched.
	roCtx, roCancel := context.WithCancel(ctx)
	roRel, outcome := env.cache.RegisterAuthenticatedLease(ctx, &auth.UserInfo{
		ID: userid.MustNew(env.userID), Credential: auth.APICredential(tokReadOnly),
	}, roCancel)
	require.Equal(t, auth.LeaseGranted, outcome)
	t.Cleanup(roRel)

	rwCtx, rwCancel := context.WithCancel(ctx)
	rwRel, outcome := env.cache.RegisterAuthenticatedLease(ctx, &auth.UserInfo{
		ID: userid.MustNew(env.userID), Credential: auth.APICredential(tokReadWrite),
	}, rwCancel)
	require.Equal(t, auth.LeaseGranted, outcome)
	t.Cleanup(rwRel)

	// Narrow ceiling from read+write to read-only: only tokReadWrite loses a scope and closes.
	updated, err := env.st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
		ClientID:      appID,
		ClientName:    "policy-app",
		RedirectURIs:  "https://app.example.com/callback",
		Scopes:        "workspace:read",
		GrantTypes:    "authorization_code refresh_token",
		CallerUserID:  userid.MustNew(env.userID),
		CallerIsAdmin: true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, updated)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokReadWrite}, env.closer.bearerSnapshot())
	assert.NoError(t, roCtx.Err(), "read-only token lease must survive narrowing")
	assert.Error(t, rwCtx.Err(), "narrowed token lease must be canceled")

	// Register a fresh post-narrowing lease for tokReadWrite (with an
	// AuthGeneration past the narrowing mark) to confirm widening and elevation
	// toggles are cache-only (neither closes channels nor cancels leases).
	rwReauthCtx, rwReauthCancel := context.WithCancel(ctx)
	rwReauthRel, outcome := env.cache.RegisterAuthenticatedLease(ctx, &auth.UserInfo{
		ID: userid.MustNew(env.userID), Credential: auth.APICredential(tokReadWrite), AuthGeneration: 10,
	}, rwReauthCancel)
	require.Equal(t, auth.LeaseGranted, outcome)
	t.Cleanup(rwReauthRel)

	// Widen ceiling back to read+write: cache-only invalidation (no channel close, leases stay live).
	updated, err = env.st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
		ClientID:      appID,
		ClientName:    "policy-app",
		RedirectURIs:  "https://app.example.com/callback",
		Scopes:        "workspace:read workspace:write",
		GrantTypes:    "authorization_code refresh_token",
		CallerUserID:  userid.MustNew(env.userID),
		CallerIsAdmin: true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, updated)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokReadWrite}, env.closer.bearerSnapshot(), "widening must not close channels")
	assert.NoError(t, roCtx.Err())
	assert.NoError(t, rwReauthCtx.Err())

	// Disable elevation_allowed: cache-only invalidation for live tokens (no channel close, leases stay live).
	toggled, err := env.st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
		ClientID:         appID,
		ElevationAllowed: false,
		CallerUserID:     userid.MustNew(env.userID),
		CallerIsAdmin:    true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, toggled)
	require.NoError(t, env.watcher.RunOnce(ctx))
	assert.Equal(t, []string{tokReadWrite}, env.closer.bearerSnapshot(), "elevation toggle must not close channels")
	assert.NoError(t, roCtx.Err())
	assert.NoError(t, rwReauthCtx.Err())
}
