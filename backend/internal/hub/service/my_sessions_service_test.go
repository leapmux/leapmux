package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

const macChromeUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"

// seedSession signs userID in with the given client and returns the cookie
// token and the session id.
func seedSession(t *testing.T, st store.Store, userID, userAgent string) (token, sessionID string) {
	t.Helper()
	session, err := auth.CreateSession(context.Background(), st, hubtestutil.TestSecretHasher(), userid.MustNew(userID),
		auth.SessionCreationOptions{Lifetime: auth.DefaultSessionDuration, Proof: auth.SignInProvedNoFactor, UserAgent: userAgent})
	require.NoError(t, err)
	return session.Token, session.ID
}

// seedVictim creates another account with one session.
func seedVictim(t *testing.T, st store.Store) (userID, sessionID string) {
	t.Helper()
	userID = id.Generate()
	require.NoError(t, st.Users().Create(context.Background(), store.CreateUserParams{
		ID: userID, Username: "victim", PasswordHash: "hash", DisplayName: "Victim", FirstCredentialExempt: true,
	}))
	_, sessionID = seedSession(t, st, userID, "LeapMux Desktop on victim@laptop")
	return userID, sessionID
}

// bearerForApp mints a working API credential of one app for the env's user.
func (e *userTestEnv) bearerForApp(t *testing.T, clientID, grant string) string {
	t.Helper()
	tokenID, secret, expires := id.Generate(), auth.MintAccessSecret(), time.Now().Add(time.Hour)
	require.NoError(t, e.store.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(e.userID),
		ClientID:         clientID,
		InstallationName: "an-app",
		GrantedScopes:    grant,
		SecretHash:       e.tv.HashSecret(secret),
		ExpiresAt:        &expires,
	}))
	return auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)
}

// liveSessionIDs reads the account's live sessions from the store.
func liveSessionIDs(t *testing.T, st store.Store, userID string) []string {
	t.Helper()
	page, err := st.Sessions().ListByUserID(context.Background(), store.ListUserSessionsParams{
		UserID: userid.MustNew(userID), PageParams: store.PageParams{Limit: 1000},
	}, time.Now().UTC())
	require.NoError(t, err)
	ids := make([]string, 0, len(page.Rows))
	for _, row := range page.Rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestListMySessions_ReportsTheAccountsOwnSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	currentID := hubtestutil.SessionIDFromCookie(t, env.token)
	_, desktopID := seedSession(t, env.store, env.userID, "LeapMux Desktop on alice@laptop")
	_, browserID := seedSession(t, env.store, env.userID, macChromeUserAgent)
	_, victimSessionID := seedVictim(t, env.store)

	resp, err := env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{}, env.token))
	require.NoError(t, err)

	byID := map[string]*leapmuxv1.MySession{}
	for _, session := range resp.GetSessions() {
		byID[session.GetId()] = session
	}
	require.Len(t, byID, 3)
	assert.NotContains(t, byID, victimSessionID, "the listing is per account")

	assert.True(t, byID[currentID].GetCurrent())
	assert.False(t, byID[desktopID].GetCurrent(), "exactly one session is the one that makes the call")
	assert.False(t, byID[browserID].GetCurrent())

	assert.Equal(t, "LeapMux Desktop on alice@laptop", byID[desktopID].GetClientLabel())
	assert.Equal(t, "Chrome on macOS", byID[browserID].GetClientLabel())
	assert.Equal(t, macChromeUserAgent, byID[browserID].GetUserAgent(), "the label hides nothing: the full text travels too")

	stored, err := env.store.Sessions().GetByID(ctx, desktopID, time.Now().UTC())
	require.NoError(t, err)
	assert.WithinDuration(t, stored.CreatedAt, byID[desktopID].GetCreatedAt().AsTime(), 0)
	assert.WithinDuration(t, stored.LastActiveAt, byID[desktopID].GetLastActiveAt().AsTime(), 0)
	assert.WithinDuration(t, stored.ExpiresAt, byID[desktopID].GetExpiresAt().AsTime(), 0)
	assert.Equal(t, stored.IPAddress, byID[desktopID].GetIpAddress())
}

// TestListMySessions_LeaksNoSecret searches the WHOLE response, so it also
// covers a field that somebody adds to the message later.
func TestListMySessions_LeaksNoSecret(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)

	resp, err := env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{}, env.token))
	require.NoError(t, err)
	require.Len(t, resp.GetSessions(), 1)

	raw, err := protojson.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), env.token, "the cookie must not come back")
	fields := (&leapmuxv1.MySession{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		name := string(fields.Get(i).Name())
		assert.False(t, strings.Contains(name, "secret") || strings.Contains(name, "hash"),
			"MySession must declare no secret-bearing field; found %q", name)
	}
}

func TestListMySessions_PagesAndFiltersByPrefix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	_, second := seedSession(t, env.store, env.userID, "second")

	seen := map[string]bool{}
	cursor := ""
	for range 2 {
		resp, err := env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{
			Page: &leapmuxv1.PageRequest{Cursor: cursor, Limit: 1},
		}, env.token))
		require.NoError(t, err)
		require.Len(t, resp.GetSessions(), 1)
		seen[resp.GetSessions()[0].GetId()] = true
		cursor = resp.GetPage().GetNextCursor()
	}
	assert.Empty(t, cursor, "the second page is the last one")
	assert.Len(t, seen, 2)

	resp, err := env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{IdPrefix: second[:12]}, env.token))
	require.NoError(t, err)
	require.Len(t, resp.GetSessions(), 1)
	assert.Equal(t, second, resp.GetSessions()[0].GetId())

	_, err = env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{
		Page: &leapmuxv1.PageRequest{Cursor: "not-a-cursor"},
	}, env.token))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "a malformed cursor is the caller's input")
}

// TestRevokeMySession_EndsOneSessionWithoutElevation covers the whole effect,
// on a session that proved no factor: the store row, the live connections, the
// next request of the ended session, and the durable record that refuses a
// step-up mutation which that session still has in flight.
func TestRevokeMySession_EndsOneSessionWithoutElevation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	currentID := hubtestutil.SessionIDFromCookie(t, env.token)
	stolenToken, stolenID := seedSession(t, env.store, env.userID, "LeapMux Desktop on alice@laptop")
	_, keptID := seedSession(t, env.store, env.userID, macChromeUserAgent)

	// The stolen session works, so its later refusal is the revocation's effect,
	// and the hub holds a cached entry for it that must go too.
	_, err := env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{}, stolenToken))
	require.NoError(t, err)

	_, err = env.client.RevokeMySession(authedReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: stolenID}, env.token))
	require.NoError(t, err, "an ending must work on a session that proved nothing")

	assert.Equal(t, []string{stolenID}, env.revocations.closedSessions(), "the hub closes the live connections of that session alone")
	assert.Empty(t, env.revocations.closedBearers())
	assert.Empty(t, env.revocations.recorded(), "one session is not a user-wide revocation")
	assert.ElementsMatch(t, []string{currentID, keptID}, liveSessionIDs(t, env.store, env.userID))

	_, err = env.client.ListMySessions(authedReq(ctx, &leapmuxv1.ListMySessionsRequest{}, stolenToken))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	revoked, err := env.store.RevocationEvents().SessionWasRevoked(ctx, stolenID)
	require.NoError(t, err)
	assert.True(t, revoked, "the durable record must say that the session was taken away, not that it signed out")

	_, err = env.client.RevokeMySession(authedReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: stolenID}, env.token))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "an ended session is one the caller can no longer see")
}

// A session of somebody else answers exactly like one that does not exist, and
// it survives.
func TestRevokeMySession_RefusesAnotherAccountsSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	victimID, victimSessionID := seedVictim(t, env.store)

	_, foreignErr := env.client.RevokeMySession(authedReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: victimSessionID}, env.token))
	require.Error(t, foreignErr)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(foreignErr))
	_, missingErr := env.client.RevokeMySession(authedReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: "no-such-session"}, env.token))
	require.Error(t, missingErr)
	assert.Equal(t, missingErr.Error(), foreignErr.Error(), "the refusal must not confirm that the id exists")

	_, err := env.client.RevokeMySession(authedReq(ctx, &leapmuxv1.RevokeMySessionRequest{}, env.token))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	assert.Equal(t, []string{victimSessionID}, liveSessionIDs(t, env.store, victimID))
	assert.Empty(t, env.revocations.closedSessions(), "a refused revoke closes nothing")
}

// TestRevokeMySessionDeniesZeroCaller pins the empty-id polarity of the owner
// check: a caller whose id was never minted owns no session, whoever holds the
// row.
func TestRevokeMySessionDeniesZeroCaller(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	sessionID := hubtestutil.SessionIDFromCookie(t, env.token)
	svc := service.NewUserService(service.UserServiceDeps{Store: env.store, Config: testConfig(), Lifecycle: env.lifecycle})

	zeroCaller := auth.WithUser(ctx, &auth.UserInfo{Username: "nobody", Credential: auth.SessionCredential("some-session")})
	_, err := svc.RevokeMySession(zeroCaller, &leapmuxv1.RevokeMySessionRequest{Id: sessionID})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Equal(t, []string{sessionID}, liveSessionIDs(t, env.store, env.userID), "the denied revoke must not have written")

	_, err = svc.RevokeMyOtherSessions(zeroCaller, &leapmuxv1.RevokeMyOtherSessionsRequest{})
	assert.Error(t, err)
	assert.Equal(t, []string{sessionID}, liveSessionIDs(t, env.store, env.userID))
}

// TestRevokeMyOtherSessions_KeepsTheActingSession seeds more sessions than one
// pass reads, so it covers the loop as well as the exception.
func TestRevokeMyOtherSessions_KeepsTheActingSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	currentID := hubtestutil.SessionIDFromCookie(t, env.token)
	victimID, victimSessionID := seedVictim(t, env.store)
	apiTokenID := seedAPIToken(t, env, "alice@laptop", "workspace:read")

	const others = 230
	var seeded []string
	for i := range others {
		_, sessionID := seedSession(t, env.store, env.userID, fmt.Sprintf("client %d", i))
		seeded = append(seeded, sessionID)
	}

	resp, err := env.client.RevokeMyOtherSessions(authedReq(ctx, &leapmuxv1.RevokeMyOtherSessionsRequest{}, env.token))
	require.NoError(t, err, "an ending must work on a session that proved nothing")
	assert.EqualValues(t, others, resp.GetRevokedSessionCount())
	assert.Equal(t, []string{currentID}, liveSessionIDs(t, env.store, env.userID))
	assert.ElementsMatch(t, seeded, env.revocations.closedSessions(), "every ended session loses its live connections")
	assert.Equal(t, []string{victimSessionID}, liveSessionIDs(t, env.store, victimID))

	// The connected apps stay, and so does the credential epoch, which the
	// delegation token of every running tab depends on.
	token, err := env.store.APITokens().GetByID(ctx, apiTokenID)
	require.NoError(t, err)
	assert.Nil(t, token.RevokedAt)
	assert.Empty(t, env.revocations.recorded(), "sessions alone end, not every credential of the user")

	again, err := env.client.RevokeMyOtherSessions(authedReq(ctx, &leapmuxv1.RevokeMyOtherSessionsRequest{}, env.token))
	require.NoError(t, err, "no other session is a state that the caller wanted, not an error")
	assert.Zero(t, again.GetRevokedSessionCount())
}

// The built-in CLI is the one app that reaches the sessions. It holds no
// session itself, so nothing is current and "all others" means every one.
func TestMySessions_AdmitTheControlCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	bearer := env.bearerFor(t)
	_, stolenID := seedSession(t, env.store, env.userID, "LeapMux Desktop on alice@laptop")

	resp, err := env.client.ListMySessions(bearerReq(ctx, &leapmuxv1.ListMySessionsRequest{}, bearer))
	require.NoError(t, err)
	require.Len(t, resp.GetSessions(), 2)
	for _, session := range resp.GetSessions() {
		assert.False(t, session.GetCurrent())
	}

	_, err = env.client.RevokeMySession(bearerReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: stolenID}, bearer))
	require.NoError(t, err, "the CLI needs no step-up to take access away")

	rest, err := env.client.RevokeMyOtherSessions(bearerReq(ctx, &leapmuxv1.RevokeMyOtherSessionsRequest{}, bearer))
	require.NoError(t, err)
	assert.EqualValues(t, 1, rest.GetRevokedSessionCount())
	assert.Empty(t, liveSessionIDs(t, env.store, env.userID))
}

// TestMySessions_RefuseEveryOtherCredential pins who does NOT reach the
// sessions. Each credential below belongs to the account, and the apps hold
// both account scopes, so the scope rung alone would admit them.
func TestMySessions_RefuseEveryOtherCredential(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupUserTest(t)
	_, otherID := seedSession(t, env.store, env.userID, "LeapMux Desktop on alice@laptop")
	before := liveSessionIDs(t, env.store, env.userID)

	thirdParty := id.Generate()
	_, err := env.store.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
		ClientID: thirdParty, ClientName: "Other app", RedirectURIs: "https://other.example.com/callback",
		Scopes: "account:read account:write", GrantTypes: "authorization_code refresh_token",
		RegistrationSource: store.OAuthClientSourceAdmin,
	})
	require.NoError(t, err)

	delegation := func() string {
		tokenID, secret := id.Generate(), auth.MintAccessSecret()
		require.NoError(t, env.store.DelegationTokens().Create(ctx, store.CreateDelegationTokenParams{
			ID: tokenID, UserID: userid.MustNew(env.userID),
			WorkerID: seedWorkersForOwner(t, env.store, userid.MustNew(env.userID), 1)[0],
			// The widest grant that a corrupt row could hold. The ceiling of the
			// credential kind must refuse it the account scopes all the same.
			GrantedScopes: authscope.NonAdminGrant().String(),
			SecretHash:    env.tv.HashSecret(secret), ExpiresAt: time.Now().Add(time.Hour),
		}))
		return auth.FormatBearer(auth.BearerKindDelegation, tokenID, secret)
	}

	for name, bearer := range map[string]string{
		"a third-party app":             env.bearerForApp(t, thirdParty, "account:read account:write"),
		"a service token":               env.bearerForApp(t, oauthapp.ServiceAccountClientID, authscope.NonAdminGrant().String()),
		"the delegation token of a tab": delegation(),
	} {
		t.Run(name, func(t *testing.T) {
			for method, call := range map[string]func() error{
				"ListMySessions": func() error {
					_, err := env.client.ListMySessions(bearerReq(ctx, &leapmuxv1.ListMySessionsRequest{}, bearer))
					return err
				},
				"RevokeMySession": func() error {
					_, err := env.client.RevokeMySession(bearerReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: otherID}, bearer))
					return err
				},
				"RevokeMyOtherSessions": func() error {
					_, err := env.client.RevokeMyOtherSessions(bearerReq(ctx, &leapmuxv1.RevokeMyOtherSessionsRequest{}, bearer))
					return err
				},
			} {
				assert.Equalf(t, connect.CodePermissionDenied, connect.CodeOf(call()), method)
			}
		})
	}
	assert.ElementsMatch(t, before, liveSessionIDs(t, env.store, env.userID), "a refused call ends nothing")
}

// Solo mode's local user holds no session and no token. It still reaches the
// sessions, because a browser that signs in over the network has one.
func TestMySessions_AdmitTheLocalSoloUser(t *testing.T) {
	t.Parallel()
	env := setupUserTest(t)
	phoneToken := hubtestutil.SessionIDFromCookie(t, env.token)
	svc := service.NewUserService(service.UserServiceDeps{Store: env.store, Config: testConfig(), Lifecycle: env.lifecycle})
	local := auth.WithUser(context.Background(), &auth.UserInfo{
		ID: userid.MustNew(env.userID), Username: "solo", Solo: true, Scopes: authscope.UnscopedGrant(),
	})

	resp, err := svc.ListMySessions(local, &leapmuxv1.ListMySessionsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetSessions(), 1)
	assert.Equal(t, phoneToken, resp.GetSessions()[0].GetId())
	assert.False(t, resp.GetSessions()[0].GetCurrent(), "the local user has no session of its own")

	_, err = svc.RevokeMySession(local, &leapmuxv1.RevokeMySessionRequest{Id: phoneToken})
	require.NoError(t, err)
	assert.Empty(t, liveSessionIDs(t, env.store, env.userID))
}
