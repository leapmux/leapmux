package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// teardownRecorder records every channel-teardown effect the lifecycle
// applies, so a test can assert that a grant caused NONE of them.
type teardownRecorder struct {
	mu        sync.Mutex
	sessions  []string
	users     []string
	bearers   []string
	restamped []string
}

func (r *teardownRecorder) CloseChannelsBySession(sessionID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions = append(r.sessions, sessionID)
	return 0
}

func (r *teardownRecorder) CloseChannelsByBearer(ref auth.BearerRef) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bearers = append(r.bearers, ref.TokenID())
	return 0
}

func (r *teardownRecorder) CloseChannelsByBearerPolicyGeneration(ref auth.BearerRef, _ int64) int {
	return r.CloseChannelsByBearer(ref)
}

func (r *teardownRecorder) CloseChannelsByUserRevocation(userID string, _ int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.users = append(r.users, userID)
	return 0
}

func (r *teardownRecorder) RestampSessionGeneration(sessionID string, _ int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.restamped = append(r.restamped, sessionID)
}

func (r *teardownRecorder) snapshot() (sessions, users, bearers []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sessions...), append([]string(nil), r.users...), append([]string(nil), r.bearers...)
}

type elevationEnv struct {
	service  *service.UserService
	client   leapmuxv1connect.UserServiceClient
	store    store.Store
	token    string
	userID   string
	teardown *teardownRecorder
}

func setupElevationTest(t *testing.T) *elevationEnv {
	t.Helper()
	ctx := context.Background()

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	userID := id.Generate()
	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "elevated", PasswordHash: hash,
		DisplayName: "Elevated", FirstCredentialExempt: true, IsAdmin: true,
	}))
	// A session that proved no factor: no window, and no queued event, the
	// shape the fixture had before A10. SignInProvedNoFactor rather than a
	// sign-in with the window dropped, because the drop queues a user_info
	// event and TestElevateSession_GrantTearsNothingDown counts the event
	// stream.
	session, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userID), auth.SessionCreationOptions{Lifetime: auth.DefaultSessionDuration, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)

	recorder := &teardownRecorder{}
	interceptor, contexts := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(contexts.Stop)
	userSvc := service.NewUserService(service.UserServiceDeps{
		Store:     st,
		Config:    testConfig(),
		Settings:  servicetest.NewSettingsManager(t, st),
		Lifecycle: auth.NewCredentialLifecycleEffects(contexts, recorder, nil),
		Mail:      mail.NewStubSender(),
		Renderer:  mail.Renderer{},
	})

	mux := http.NewServeMux()
	// The elevation response interceptor is production wiring: the marker and
	// the slide deadline ride it, so a refusal can only be read as "prove a
	// factor" through the chain a real client sees.
	connectServer := connect.NewServer(interceptor, service.NewElevationResponseInterceptor())
	leapmuxv1connect.RegisterUserServiceHandler(connectServer, userSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	return &elevationEnv{
		service:  userSvc,
		client:   leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0), connecthttp.WithGRPC()))),
		store:    st,
		token:    session.Token,
		userID:   userID,
		teardown: recorder,
	}
}

// TestElevateSession_InvalidatesTheCacheWithoutSigningTheUserOut is the
// single most important regression test in the change.
//
// The grant must reach the NEXT request through a cache that the hub
// populated before it existed -- and it must do that on the one lane whose
// contract is
// "drop the cached UserInfo without logging the user out". Any of the other
// revocation lanes would also refresh the cache, and would also cancel the
// user's leases and close their channels: an elevation would then look like
// a security incident to every open connection the user has.
func TestElevateSession_InvalidatesTheCacheWithoutSigningTheUserOut(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)

	// WARM the cache with the pre-elevation UserInfo. Without this the test
	// proves nothing: a cold cache would re-read the row anyway.
	_, err := env.client.ListUserSettings(authedReq(ctx, &leapmuxv1.ListUserSettingsRequest{}, env.token))
	require.NoError(t, err)

	// A sensitive action on the warm cache: refused, because the session is
	// not elevated.
	_, err = env.client.ChangePassword(authedReq(ctx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "newpass123",
	}, env.token))
	require.Error(t, err)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	resp, err := env.client.ElevateSession(authedReq(ctx, &leapmuxv1.ElevateSessionRequest{
		CurrentPassword: "testpass",
	}, env.token))
	require.NoError(t, err)
	require.NotNil(t, resp.GetElevationExpiresAt())

	// (1) The next validation RE-READS: the same call the hub refused a
	// moment ago now lands, inside the auth cache's TTL.
	_, err = env.client.ChangePassword(authedReq(ctx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "newpass123",
	}, env.token))
	require.NoError(t, err, "the grant must reach the next request through the warm cache")

	// (2) Nothing signs the user out: the session still authenticates.
	// TestElevateSession_GrantTearsNothingDown isolates the teardown half,
	// away from the credential revocation ChangePassword performs on the
	// user's OTHER sessions and tokens.
	info, err := auth.ValidateToken(ctx, env.store, hubtestutil.TestSecretHasher(), env.token)
	require.NoError(t, err, "the session must survive its own elevation")
	assert.Equal(t, env.userID, info.ID.String())
}

// TestElevateSession_GrantTearsNothingDown isolates the effect of the grant
// itself, with no follow-up mutation to confuse the recorder.
func TestElevateSession_GrantTearsNothingDown(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)

	_, err := env.client.ListUserSettings(authedReq(ctx, &leapmuxv1.ListUserSettingsRequest{}, env.token))
	require.NoError(t, err)

	_, err = env.client.ElevateSession(authedReq(ctx, &leapmuxv1.ElevateSessionRequest{
		CurrentPassword: "testpass",
	}, env.token))
	require.NoError(t, err)

	sessions, users, bearers := env.teardown.snapshot()
	assert.Empty(t, sessions, "an elevation must close no session channel")
	assert.Empty(t, users, "an elevation must not look like a user-wide revocation")
	assert.Empty(t, bearers, "an elevation must not revoke the user's bearers")

	// And the durable stream carries the SOFT signal, not a revocation.
	_, err = env.store.RevocationEvents().PublishPending(ctx, 100)
	require.NoError(t, err)
	events, err := env.store.RevocationEvents().ListPublishedAfter(ctx, 0, 100)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, store.RevocationEventKindUserInfo, events[0].Event.Kind)
	assert.Equal(t, env.userID, events[0].Event.UserID)
}

// TestDropElevation_InvalidatesTheCacheImmediately is the polarity that
// matters on the way DOWN. A cached longer deadline fails OPEN, so the drop
// must reach the next request rather than waiting for the cache TTL to
// expire.
func TestDropElevation_InvalidatesTheCacheImmediately(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)

	_, err := env.client.ElevateSession(authedReq(ctx, &leapmuxv1.ElevateSessionRequest{
		CurrentPassword: "testpass",
	}, env.token))
	require.NoError(t, err)

	// Warm the cache with the ELEVATED UserInfo.
	_, err = env.client.ListUserSettings(authedReq(ctx, &leapmuxv1.ListUserSettingsRequest{}, env.token))
	require.NoError(t, err)

	_, err = env.client.DropElevation(authedReq(ctx, &leapmuxv1.DropElevationRequest{}, env.token))
	require.NoError(t, err)

	_, err = env.client.ChangePassword(authedReq(ctx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "newpass123",
	}, env.token))
	require.Error(t, err, "the drop must take effect before the auth cache would expire")
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	// The user is still signed in: dropping an elevation is not a logout.
	_, err = auth.ValidateToken(ctx, env.store, hubtestutil.TestSecretHasher(), env.token)
	assert.NoError(t, err)
}

// TestElevateSession_WrongFactorDoesNotReadAsADeadSession is the behaviour
// the marker exists for, driven through a real client so the metadata a
// browser would see is what the assertion reads.
//
// This is the bug the E2E suite found: the wrong-password answer was a bare
// Unauthenticated, and the frontend's general "Unauthenticated means signed
// out" rule ended the very session the prompt protected.
func TestElevateSession_WrongFactorDoesNotReadAsADeadSession(t *testing.T) {
	t.Parallel()

	ctx, info := connect.NewClientContext(context.Background())
	env := setupElevationTest(t)

	_, err := env.client.ElevateSession(authedReq(ctx, &leapmuxv1.ElevateSessionRequest{
		CurrentPassword: "definitely-not-the-password",
	}, env.token))
	require.Error(t, err)
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err),
		"a rejected credential is what Unauthenticated means; the marker says which one")
	assert.Equal(t, "1", info.ResponseHeader().Get(service.CredentialRejectedHeader),
		"without the marker a browser signs the user out of the session it is verifying")

	// The session really is still alive.
	_, err = auth.ValidateToken(ctx, env.store, hubtestutil.TestSecretHasher(), env.token)
	assert.NoError(t, err)

	// An EMPTY password takes the same path: a client must not be signed out
	// for submitting an empty prompt either.
	_, err = env.client.ElevateSession(authedReq(ctx, &leapmuxv1.ElevateSessionRequest{}, env.token))
	require.Error(t, err)
	assert.Equal(t, "1", info.ResponseHeader().Get(service.CredentialRejectedHeader))

	// And the refusal granted nothing.
	row, err := env.store.Sessions().GetByID(ctx, hubtestutil.SessionIDFromCookie(t, env.token), time.Now().UTC())
	require.NoError(t, err)
	assert.Nil(t, row.ElevationExpiresAt)
}

// Session-elevation handlers accept browser sessions only. API credentials
// obtain their own elevation through browser approval at /oauth/step-up.
func TestElevateSession_RefusesABearer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)

	pepper := []byte("0123456789abcdef0123456789abcdef")
	tv, err := auth.NewTokenValidator(env.store, pepper)
	require.NoError(t, err)
	tokenID := id.Generate()
	secret := auth.MintAccessSecret()
	expires := time.Now().Add(time.Hour)
	require.NoError(t, env.store.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokenID, UserID: userid.MustNew(env.userID), ClientID: oauthapp.ControlCLIClientID, InstallationName: "laptop", GrantedScopes: authscope.NonAdminGrant().String(),
		SecretHash: tv.HashSecret(secret), ExpiresAt: &expires,
	}))

	base := auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(env.userID), Credential: auth.APICredential(tokenID)})
	var response *leapmuxv1.ElevateSessionResponse
	info, err := callUnderServerInfo(base, func(ctx context.Context) error {
		var callErr error
		response, callErr = env.service.ElevateSession(ctx, &leapmuxv1.ElevateSessionRequest{CurrentPassword: "testpass"})
		return callErr
	})
	assertCannotVerify(t, info, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "this credential cannot verify your identity")
	assert.Empty(t, info.ResponseHeader().Get(service.CredentialRejectedHeader))
	row, err := env.store.APITokens().GetByID(ctx, tokenID)
	require.NoError(t, err)
	assert.Nil(t, row.ElevationExpiresAt)
}

func TestElevateSession_BearerTransportRefusesScopeNeverEvenAfterElevation(t *testing.T) {
	t.Parallel()
	env := setupUserTest(t)
	bearer := env.bearerFor(t)
	_, err := env.client.ListUserSettings(bearerReq(context.Background(), &leapmuxv1.ListUserSettingsRequest{}, bearer))
	require.NoError(t, err, "the bearer must authenticate on a permitted read")
	for _, elevated := range []bool{false, true} {
		if elevated {
			elevateAPITokenRow(t, env.store, tokenIDOf(t, bearer), env.userID)
			env.contexts.EvictByUserID(env.userID)
		}
		ctx, info := connect.NewClientContext(context.Background())
		info.RequestHeader().Set("Authorization", "Bearer "+bearer)
		_, err := env.client.ElevateSession(ctx, &leapmuxv1.ElevateSessionRequest{CurrentPassword: "testpass"})
		assertOutOfScope(t, info, err)
	}
}

// freshSignIn signs in with the fixture's password, so the session carries
// the FreshAuthenticationWindow the sign-in granted rather than the window
// this file's other setups stamp by hand. Only the sign-in-window rows call
// auth.Login directly: every other test drops the window so the assertion
// measures the behavior behind the gate rather than the window itself.
func freshSignIn(t *testing.T, env *elevationEnv) auth.CreatedSession {
	t.Helper()
	session, _, err := auth.Login(context.Background(), env.store, hubtestutil.TestSecretHasher(),
		"elevated", "testpass", auth.DefaultSessionDuration)
	require.NoError(t, err)
	return session
}

// The sign-in window is the first row of the sliding elevation rule. A
// sensitive action inside it passes with no step-up, and that action slides
// the ordinary ElevationWindow forward -- so one password sign-in admits the
// work that follows for two hours rather than for five minutes.
func TestSensitiveActionInsideTheSignInWindowPassesAndSlides(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)
	session := freshSignIn(t, env)

	row, err := env.store.Sessions().GetByID(ctx, hubtestutil.SessionIDFromCookie(t, session.Token), time.Now().UTC())
	require.NoError(t, err)
	require.NotNil(t, row.ElevationExpiresAt, "the sign-in must write the fresh window")
	assert.WithinDuration(t, time.Now().Add(auth.FreshAuthenticationWindow), *row.ElevationExpiresAt, time.Minute,
		"precondition: the window is the sign-in's five minutes")

	_, err = env.client.ChangePassword(authedReq(ctx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "newpass123",
	}, session.Token))
	require.NoError(t, err, "the fresh window admits a sensitive action with no step-up")

	row, err = env.store.Sessions().GetByID(ctx, hubtestutil.SessionIDFromCookie(t, session.Token), time.Now().UTC())
	require.NoError(t, err)
	require.NotNil(t, row.ElevationExpiresAt)
	assert.WithinDuration(t, time.Now().Add(auth.ElevationWindow), *row.ElevationExpiresAt, time.Minute,
		"the action slides the window to the ordinary two hours")
	assert.True(t, row.ElevationExpiresAt.After(time.Now().Add(auth.FreshAuthenticationWindow)),
		"the slide must move the deadline past the five-minute window the sign-in wrote")
}

// The same action after the window: the pair sits six minutes back, so the
// five minutes the sign-in wrote have closed. The refusal carries the marker
// a step-up prompt keys on, because the window is the one thing a factor can
// restore.
func TestSensitiveActionAfterTheSignInWindowIsRefused(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)
	session := freshSignIn(t, env)
	moveElevationPairBack(t, env.store, session.Token, env.userID, 6*time.Minute)

	callCtx, info := connect.NewClientContext(ctx)
	_, err := env.client.ChangePassword(authedReq(callCtx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "newpass123",
	}, session.Token))
	require.Error(t, err, "the expired fresh window must not admit a sensitive action")
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, "1", info.ResponseHeader().Get(service.ElevationRequiredHeader),
		"the refusal must carry the marker a step-up prompt can clear")
}

// "End now" inside the sign-in window closes the window early, and the next
// sensitive action is refused exactly as an expired one is. Ending the window
// is the user's own choice, so it must not be recoverable by waiting out the
// five minutes the sign-in wrote.
func TestDropElevationInsideTheSignInWindowRefusesTheNextAction(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := setupElevationTest(t)
	session := freshSignIn(t, env)

	_, err := env.client.DropElevation(authedReq(ctx, &leapmuxv1.DropElevationRequest{}, session.Token))
	require.NoError(t, err, "the sign-in window is a window a user may end")

	callCtx, info := connect.NewClientContext(ctx)
	_, err = env.client.ChangePassword(authedReq(callCtx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "newpass123",
	}, session.Token))
	require.Error(t, err, "a window the user ended must not admit the next sensitive action")
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, "1", info.ResponseHeader().Get(service.ElevationRequiredHeader),
		"the refusal must carry the marker a step-up prompt can clear")
}
