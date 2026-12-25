package authintegration_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/util/userid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/bootstrap"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

// setupInterceptorTestServer creates an httptest server with the AuthService
// registered behind the auth interceptor. It returns a ConnectRPC client and
// the admin credentials (username "admin", password "admin123").
func setupInterceptorTestServer(t *testing.T) leapmuxv1connect.AuthServiceClient {
	t.Helper()

	st := hubtestutil.OpenTestStore(t)

	hubtestutil.CreateTestAdmin(t, st)

	mux := http.NewServeMux()
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	connectServer := connect.NewServer(interceptor)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(nil, nil, nil)))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))
}

// authedReq returns a context carrying the session cookie and the message
// unchanged, so a client call takes the pair as its whole (ctx, req) argument
// list: client.Foo(authedReq(ctx, msg, token)).
func authedReq[T any](ctx context.Context, msg *T, token string) (context.Context, *T) {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	return ctx, msg
}

// bearerReq is authedReq for an Authorization header value the caller builds.
func bearerReq[T any](ctx context.Context, msg *T, authHeader string) (context.Context, *T) {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", authHeader)
	return ctx, msg
}

// loginAdmin logs in with the bootstrapped admin credentials and returns the
// session token extracted from the Set-Cookie response header.
func loginAdmin(t *testing.T, client leapmuxv1connect.AuthServiceClient) string {
	t.Helper()

	ctx, info := connect.NewClientContext(context.Background())
	_, err := client.Login(ctx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)
	return hubtestutil.SessionFromCookie(t, info.ResponseHeader().Get("Set-Cookie"))
}

func TestInterceptor_PublicProcedure_NoTokenRequired(t *testing.T) {
	client := setupInterceptorTestServer(t)

	// GetOAuthProviders is a public procedure -- it should succeed without a cookie.
	resp, err := client.GetOAuthProviders(context.Background(), &leapmuxv1.GetOAuthProvidersRequest{})
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestInterceptor_PrivateProcedure_NoCookie(t *testing.T) {
	client := setupInterceptorTestServer(t)

	// GetCurrentUser is a private procedure. Calling it without a session cookie
	// should produce an Unauthenticated error.
	_, err := client.GetCurrentUser(context.Background(), &leapmuxv1.GetCurrentUserRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestInterceptor_PrivateProcedure_ValidCookie(t *testing.T) {
	client := setupInterceptorTestServer(t)

	token := loginAdmin(t, client)

	// Use the valid session token in a cookie to call a private endpoint.
	resp, err := client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.NoError(t, err)

	// The interceptor should have attached UserInfo to the context, allowing
	// GetCurrentUser to return the admin user.
	assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
	assert.True(t, resp.GetSessionReport().GetUser().GetIsAdmin())
}

// workspaceListProbe answers ListWorkspaces only. What is under test is the
// interceptor's admission of a non-admin procedure, so the handler marks that
// the call reached it and nothing more.
type workspaceListProbe struct {
	leapmuxv1connect.UnimplementedWorkspaceServiceHandler
	ran atomic.Bool
}

func (p *workspaceListProbe) ListWorkspaces(context.Context, *leapmuxv1.ListWorkspacesRequest) (*leapmuxv1.ListWorkspacesResponse, error) {
	p.ran.Store(true)
	return &leapmuxv1.ListWorkspacesResponse{}, nil
}

// TestInterceptor_NonAdminProcedureRunsForAnUnelevatedAdministrator pins that
// the admin gate leaves non-admin procedures alone: an administrator whose
// session holds no step-up window reaches WorkspaceService/ListWorkspaces and
// the handler runs. The elevation rung belongs to Admin* procedures only.
func TestInterceptor_NonAdminProcedureRunsForAnUnelevatedAdministrator(t *testing.T) {
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)

	probe := &workspaceListProbe{}
	mux := http.NewServeMux()
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(connectServer, probe)
	connecthttp.Mount(mux, connectServer)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	workspaceClient := leapmuxv1connect.NewWorkspaceServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	// A sign-in writes a FreshAuthenticationWindow (A10), so the RPC login
	// would hand this test an ELEVATED session and the admin gate under test
	// could never refuse it. LoginWithoutWindow signs in and then drops the
	// window, which is the session shape this test asserts against.
	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), hubtestutil.TestAdminUsername, hubtestutil.TestAdminPassword, auth.DefaultSessionDuration)
	_, err := workspaceClient.ListWorkspaces(authedReq(context.Background(), &leapmuxv1.ListWorkspacesRequest{}, session.Token))
	require.NoError(t, err, "a non-admin procedure must run for an un-elevated session")
	assert.True(t, probe.ran.Load(), "the handler must run")
}

func TestInterceptor_SoloModeRejectsPasswordlessTCP(t *testing.T) {
	st := hubtestutil.OpenTestStore(t)

	// Bootstrap in solo mode creates a user named "solo".
	err := bootstrap.Run(context.Background(), st, true)
	require.NoError(t, err)

	soloUser, err := auth.LoadSoloUser(context.Background(), st)
	require.NoError(t, err)

	mux := http.NewServeMux()
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, SoloUser: soloUser})
	connectServer := connect.NewServer(interceptor)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{SoloMode: true}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(nil, nil, nil)))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	_, err = client.GetCurrentUser(context.Background(), &leapmuxv1.GetCurrentUserRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// TestInterceptor_SoloMode_YieldsToAPresentedBearer pins the solo decision on
// the Connect surface: admitted local IPC authenticates the synthetic user, but
// a caller that PRESENTS an lmx_ bearer is asking to be its app, so the solo
// rung steps aside and the credential's grant binds.
//
// Without the yield, the narrow credential would receive success. The solo user is
// unscoped, so answering "you are the solo user" would hand a file:read
// credential every permission the account has, silently discarding the
// narrowing its owner accepted on a consent screen.
func TestInterceptor_SoloMode_YieldsToAPresentedBearer(t *testing.T) {
	st := hubtestutil.OpenTestStore(t)

	err := bootstrap.Run(context.Background(), st, true)
	require.NoError(t, err)

	soloUser, err := auth.LoadSoloUser(context.Background(), st)
	require.NoError(t, err)

	pepper := []byte("0123456789abcdef0123456789abcdef")
	tv, err := auth.NewTokenValidator(st, pepper)
	require.NoError(t, err)

	mux := http.NewServeMux()
	interceptor, contexts := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, SoloUser: soloUser, TokenValidator: tv})
	connectServer := connect.NewServer(interceptor)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{SoloMode: true}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(nil, nil, nil)))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer)

	// The server-side mark simulates a connection admitted by the IPC listener.
	server := httptest.NewUnstartedServer(mux)
	server.Config.BaseContext = func(net.Listener) context.Context { return peer.WithLocalIPC(context.Background()) }
	server.Start()
	t.Cleanup(server.Close)

	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	_, err = client.GetCurrentUser(context.Background(), &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err, "the fixture must admit a credentialless IPC caller")

	soloRow, err := st.Users().GetByUsername(context.Background(), "solo")
	require.NoError(t, err)

	// A credential whose grant does not reach GetCurrentUser (account:read).
	// file:read implies worker:read and nothing else, so the scope rung must
	// refuse it there.
	tokenID := newTestTokenID()
	secret := auth.MintAccessSecret()
	require.NoError(t, st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(soloRow.ID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "test",
		GrantedScopes:    "file:read",
		SecretHash:       tv.HashSecret(secret),
	}))

	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err),
		"the solo rung must yield to a presented bearer, so its grant binds instead of the account's unscoped authority")

	// The yield is on the PRESENCE of a bearer, not its validity: a malformed
	// one must be refused by the bearer rung, not fall back to solo -- falling
	// back would make a broken credential stronger than a working one.
	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer lmx_only-one-piece"))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err),
		"a malformed bearer must be refused, not answered as the solo user")
	_, err = st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)
	contexts.EvictBearer(auth.NewBearerRef(auth.BearerKindAPI, tokenID))
	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestInterceptor_PrivateProcedure_InvalidCookie(t *testing.T) {
	client := setupInterceptorTestServer(t)

	// Use an invalid session token in a cookie on a private endpoint.
	_, err := client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, "totally-invalid-token"))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestInterceptor_BearerTokenNotAccepted(t *testing.T) {
	client := setupInterceptorTestServer(t)

	token := loginAdmin(t, client)

	// Try using Bearer token in Authorization header — should NOT be accepted.
	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, "Bearer "+token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// setupInterceptorTestServerWithBearerSupport wires the TokenValidator
// into the interceptor so `Authorization: Bearer lmx_*` requests are
// validated. Returns the client plus the store so the caller can mint
// API tokens for the test.
func setupInterceptorTestServerWithBearerSupport(t *testing.T) (leapmuxv1connect.AuthServiceClient, store.Store, *auth.TokenValidator) {
	t.Helper()
	return setupBearerTestServer(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher()})
}

// setupBearerTestServer is setupInterceptorTestServerWithBearerSupport with
// options of the caller's own. It supplies the store and the validator.
func setupBearerTestServer(t *testing.T, opts auth.InterceptorOptions) (leapmuxv1connect.AuthServiceClient, store.Store, *auth.TokenValidator) {
	t.Helper()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)

	pepper := []byte("0123456789abcdef0123456789abcdef")
	tv, err := auth.NewTokenValidator(st, pepper)
	require.NoError(t, err)

	mux := http.NewServeMux()
	opts.Store, opts.TokenValidator = st, tv
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, opts)
	connectServer := connect.NewServer(interceptor)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(nil, nil, nil)))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), st, tv
}

// adminUserID looks up the bootstrap admin user's id so tests can mint
// tokens scoped to it.
func adminUserID(t *testing.T, st store.Store) string {
	t.Helper()
	u, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)
	return u.ID
}

func TestInterceptor_LeapMuxBearer_AcceptsValidToken(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	tokenID, secret := seedInterceptorAPIToken(t, st, tv, userID)

	resp, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))
	require.NoError(t, err)
	assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
}

func TestNewInterceptorRequiresTheServingContext(t *testing.T) {
	assert.PanicsWithValue(t, "auth interceptor requires the Hub's serving context", func() {
		auth.NewInterceptor(auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher()})
	})
}

// The bearer flight is detached from its leader's request, because its followers
// share the result. It must not be detached from the Hub: the store closes at
// the end of the Hub's life, so the flight has to end with it.
func TestInterceptor_LeapMuxBearer_FlightFollowsTheHubsLifetime(t *testing.T) {
	for _, tc := range []struct {
		name     string
		hubEnded bool
	}{
		{name: "a live hub validates the bearer"},
		{name: "an ended hub ends the flight", hubEnded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servingCtx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			client, st, tv := setupBearerTestServer(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), ServingCtx: servingCtx})
			tokenID, secret := seedInterceptorAPIToken(t, st, tv, adminUserID(t, st))
			if tc.hubEnded {
				cancel()
			}

			resp, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
				"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))

			if tc.hubEnded {
				require.Error(t, err, "a flight on an ended context must not read the store")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
		})
	}
}

func TestInterceptor_LeapMuxBearer_RejectsWrongSecretAfterCacheWarm(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	tokenID, secret := seedInterceptorAPIToken(t, st, tv, userID)

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))
	require.NoError(t, err)

	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, "wrong-secret")))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestInterceptor_LeapMuxBearer_RejectsRevoked(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	tokenID, secret := seedInterceptorAPIToken(t, st, tv, userID)
	_, err := st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestInterceptor_LeapMuxBearer_RejectsMalformed(t *testing.T) {
	client, _, _ := setupInterceptorTestServerWithBearerSupport(t)

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer lmx_only-one-piece"))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestInterceptor_LeapMuxBearer_RejectsUnknownTokenID(t *testing.T) {
	client, _, _ := setupInterceptorTestServerWithBearerSupport(t)

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, newTestTokenID(), "any")))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// TestInterceptor_LeapMuxBearer_CacheEvictedOnRevoke pins down the
// "revocation is immediate" contract from the plan. The cache TTL is
// 30s; without explicit eviction, a revoked token would keep working
// for up to 30s after the admin clicks Revoke. AuthContextRegistry.EvictBearer
// must purge the in-memory cache so the next request hits the DB and
// observes the revoked_at column.
func TestInterceptor_LeapMuxBearer_CacheEvictedOnRevoke(t *testing.T) {
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)

	pepper := []byte("0123456789abcdef0123456789abcdef")
	tv, err := auth.NewTokenValidator(st, pepper)
	require.NoError(t, err)

	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, TokenValidator: tv})
	t.Cleanup(sc.Stop)
	connectServer := connect.NewServer(interceptor)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(sc, nil, nil)))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	userID := adminUserID(t, st)
	tokenID, secret := seedInterceptorAPIToken(t, st, tv, userID)

	bearer := "Bearer " + auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)

	// Warm the bearer cache.
	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, bearer))
	require.NoError(t, err)

	// Revoke + evict.
	_, err = st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)
	sc.EvictBearer(auth.NewBearerRef(auth.BearerKindAPI, tokenID))

	// Next call must fail immediately, not 30s later.
	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, bearer))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// TestInterceptor_LeapMuxBearer_RejectsExpired pins down that the
// interceptor rejects API bearers whose access token has expired even
// when their underlying row is otherwise valid (not revoked, not
// malformed). Without this guard, expired tokens would keep working
// indefinitely as long as the row exists — defeating the purpose of
// `expires_at`.
func TestInterceptor_LeapMuxBearer_RejectsExpired(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	tokenID := newTestTokenID()
	secret := auth.MintAccessSecret()
	pastExpiry := time.Now().Add(-1 * time.Minute)
	require.NoError(t, st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "test",
		GrantedScopes:    authscope.NonAdminGrant().String(),
		SecretHash:       tv.HashSecret(secret),
		ExpiresAt:        &pastExpiry,
	}))

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err),
		"expired bearer must surface as Unauthenticated, got %v", err)
}

func TestInterceptor_LeapMuxBearer_CachedEntryExpiresWithCredential(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	tokenID := newTestTokenID()
	secret := auth.MintAccessSecret()
	// Keep elapsed test time separate from credential expiry. The validator's
	// clock moves only after each request completes.
	start := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	tv.Now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	expiresAt := start.Add(10 * time.Second)
	require.NoError(t, st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "test",
		GrantedScopes:    authscope.NonAdminGrant().String(),
		SecretHash:       tv.HashSecret(secret),
		ExpiresAt:        &expiresAt,
	}))

	bearer := "Bearer " + auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)
	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, bearer))
	require.NoError(t, err)

	clock.Store(expiresAt.Add(-time.Nanosecond).UnixNano())
	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, bearer))
	require.NoError(t, err, "the cached credential remains valid before its exclusive expiry")

	clock.Store(expiresAt.UnixNano())
	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, bearer))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err),
		"cached bearer must stop authenticating at its persisted expiry")
}

func TestInterceptor_DelegationBearer_RejectsAccountProcedure(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	// Seed a worker so the delegation row's worker_id FK is satisfied.
	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))
	// Seed a workspace owned by the user so the delegation's
	// workspace_id is meaningful for downstream scope checks.
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(userID),
		SealedMeta:  sealtest.WorkspaceMeta(t, userID, workspaceID, "ws"),
		RootNodeID:  id.Generate(),
	}))

	tokenID := newTestTokenID()
	secret := auth.MintAccessSecret()
	require.NoError(t, st.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            tokenID,
		UserID:        userid.MustNew(userID),
		WorkerID:      workerID,
		SecretHash:    tv.HashSecret(secret),
		ExpiresAt:     time.Now().Add(time.Hour),
	}))

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindDelegation, tokenID, secret)))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err),
		"delegation bearers must not authenticate account-level procedures")
}

// TestInterceptor_DelegationBearer_RejectsRevoked confirms the
// dispatch path handles revocation symmetrically across token kinds.
// A revoked delegation row should never authenticate, even though
// every other field still matches.
func TestInterceptor_DelegationBearer_RejectsRevoked(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(userID),
		SealedMeta:  sealtest.WorkspaceMeta(t, userID, workspaceID, "ws"),
		RootNodeID:  id.Generate(),
	}))

	tokenID := newTestTokenID()
	secret := auth.MintAccessSecret()
	require.NoError(t, st.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            tokenID,
		UserID:        userid.MustNew(userID),
		WorkerID:      workerID,
		SecretHash:    tv.HashSecret(secret),
		ExpiresAt:     time.Now().Add(time.Hour),
	}))
	_, err := st.DelegationTokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	_, err = client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindDelegation, tokenID, secret)))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// TestInterceptor_DelegationBearer_RejectsExpired pins the same
// expiry contract for delegation tokens. Their TTL is short by design
// (DelegationTokenTTL = 1h); the interceptor must enforce it.
func TestInterceptor_DelegationBearer_RejectsExpired(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(userID),
		SealedMeta:  sealtest.WorkspaceMeta(t, userID, workspaceID, "ws"),
		RootNodeID:  id.Generate(),
	}))

	tokenID := newTestTokenID()
	secret := auth.MintAccessSecret()
	require.NoError(t, st.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            tokenID,
		UserID:        userid.MustNew(userID),
		WorkerID:      workerID,
		SecretHash:    tv.HashSecret(secret),
		ExpiresAt:     time.Now().Add(-time.Minute), // already expired
	}))

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{},
		"Bearer "+auth.FormatBearer(auth.BearerKindDelegation, tokenID, secret)))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// TestInterceptor_LeapMuxBearer_RejectsUnknownKindTag pins the
// dispatch table's "unknown kind = reject without a DB round-trip"
// guarantee. Format is `lmx_<kind><id>_<secret>`; a kind char that
// isn't 'a' (api) or 'd' (delegation) must short-circuit at parse
// time. Without this, every spam request would burn a primary-key
// lookup on each table — measurable under load.
func TestInterceptor_LeapMuxBearer_RejectsUnknownKindTag(t *testing.T) {
	client, _, _ := setupInterceptorTestServerWithBearerSupport(t)

	// Manually craft a bearer with kind 'z' (unrecognised). Format:
	// lmx_<kind><id>_<secret>; FormatBearer hides the kind char so we
	// stitch one together by hand.
	tokenID := newTestTokenID()
	bogus := "lmx_z" + tokenID + "_anysecret"

	_, err := client.GetCurrentUser(bearerReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, "Bearer "+bogus))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func newTestTokenID() string {
	// Reuse the project's id generator for token primary keys.
	return id.Generate()
}

// setupInterceptorTestServerWithCache is like setupInterceptorTestServer but
// wires the AuthContextRegistry into the AuthService (so Logout evicts entries) and
// returns the store for DB inspection.
func setupInterceptorTestServerWithCache(t *testing.T) (leapmuxv1connect.AuthServiceClient, store.Store) {
	t.Helper()
	return setupSessionDurationTestServer(t, 0)
}

// authServiceWrap replaces the registered AuthService handler, so a test can
// make one procedure fail without rebuilding the whole fixture.
type authServiceWrap func(inner leapmuxv1connect.AuthServiceHandler) leapmuxv1connect.AuthServiceHandler

// setupSessionDurationTestServer builds that server with a configured session
// duration; zero leaves the setting's default. One settings manager feeds both
// the service that stamps the first expiry at login and the interceptor that
// slides it, so a test that pins a non-default duration exercises the whole
// wiring rather than one half of it. An optional wrap replaces the handler.
func setupSessionDurationTestServer(t *testing.T, sessionDuration time.Duration, wrap ...authServiceWrap) (leapmuxv1connect.AuthServiceClient, store.Store) {
	t.Helper()

	st := hubtestutil.OpenTestStore(t)

	hubtestutil.CreateTestAdmin(t, st)

	set := servicetest.NewSettingsManager(t, st)
	if sessionDuration > 0 {
		require.NoError(t, set.SetValue(context.Background(),
			settings.KeySessionDurationSeconds, int64(sessionDuration/time.Second)))
	}
	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(),
		Store:  st,
		Policy: servicetest.AuthPolicy(set),
	})
	t.Cleanup(sc.Stop)
	connectServer := connect.NewServer(interceptor)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{}, set, auth.NewCredentialLifecycleEffects(sc, nil, nil)))
	var handler leapmuxv1connect.AuthServiceHandler = authSvc
	for _, w := range wrap {
		handler = w(handler)
	}
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, handler)
	connecthttp.Mount(mux, connectServer)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), st
}

// refusingAuthService answers GetCurrentUser with a refusal and delegates
// every other procedure to the wrapped handler.
type refusingAuthService struct {
	leapmuxv1connect.AuthServiceHandler
	err error
}

func (r *refusingAuthService) GetCurrentUser(context.Context, *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	return nil, r.err
}

func TestTouchSession_ThrottledWithinThreshold(t *testing.T) {
	client, st := setupInterceptorTestServerWithCache(t)

	token := loginAdmin(t, client)

	// First authenticated request — triggers touchSession and updates last_active_at.
	_, err := client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.NoError(t, err)

	sess1, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, token), time.Now().UTC())
	require.NoError(t, err)
	t1 := sess1.LastActiveAt

	// Second authenticated request immediately — should be throttled (no DB write).
	_, err = client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.NoError(t, err)

	sess2, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, token), time.Now().UTC())
	require.NoError(t, err)
	t2 := sess2.LastActiveAt

	assert.Equal(t, t1, t2, "last_active_at should not change on rapid successive requests (throttled)")
}

// backdateLastActive puts a session's last_active_at an hour in the past, past
// any touch throttle, so the next authenticated request slides the expiry. The
// throttle is what makes a slide unobservable in a test that only logs in: the
// row is created with last_active_at = now, so the conditional UPDATE matches
// no row until the threshold passes.
func backdateLastActive(t *testing.T, st store.Store, sessionID string) {
	t.Helper()
	testable, ok := st.(store.TestableStore)
	require.True(t, ok, "the test store must expose the test helper")
	require.NoError(t, testable.TestHelper().SetLastActiveAt(context.Background(), sessionID, time.Now().Add(-time.Hour)))
}

// A slide must re-issue the cookie. The cookie carries its own Expires, so a
// browser drops it at the deadline the login set however far the row slid --
// which would sign an active user out one session duration after the login.
//
// The configured duration, not the default, is what both ends must carry.
func TestTouchSession_SlideRefreshesCookie(t *testing.T) {
	const configured = 36 * time.Hour
	client, st := setupSessionDurationTestServer(t, configured)

	token := loginAdmin(t, client)
	backdateLastActive(t, st, hubtestutil.SessionIDFromCookie(t, token))

	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	before := time.Now()
	_, err := client.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)

	setCookie := info.ResponseHeader().Get("Set-Cookie")
	require.NotEmpty(t, setCookie, "a slid session must re-issue its cookie")
	parsed, err := http.ParseSetCookie(setCookie)
	require.NoError(t, err)
	assert.Equal(t, auth.CookieName, parsed.Name)
	assert.Equal(t, token, parsed.Value, "the refresh must re-issue the same session, not mint one")
	assert.True(t, parsed.HttpOnly)
	assert.True(t, parsed.Expires.After(before.Add(configured)),
		"the browser's copy must outlive the configured duration measured from this request")
	assert.WithinDuration(t, before.Add(configured), parsed.Expires, 15*time.Minute,
		"the slide must follow the configured duration, not the default")

	sess, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, token), time.Now().UTC())
	require.NoError(t, err)
	assert.WithinDuration(t, sess.ExpiresAt, parsed.Expires, time.Second,
		"the cookie and the row must expire together, or one outlives the other silently")
}

// A slide must re-issue the cookie even when the call fails. The slide commits
// to the row before the handler runs, and the throttle then blocks every other
// request for a whole window, so a client whose calls keep failing would slide
// the row again and again and never receive a cookie for it. The handler's
// refusal must reach the caller with its code and message intact: the refresh
// rides the response header and never touches the error.
func TestTouchSession_FailedCallStillCarriesRefresh(t *testing.T) {
	const configured = 36 * time.Hour
	client, st := setupSessionDurationTestServer(t, configured,
		func(inner leapmuxv1connect.AuthServiceHandler) leapmuxv1connect.AuthServiceHandler {
			return &refusingAuthService{AuthServiceHandler: inner, err: connect.NewError(connect.CodePermissionDenied, "refused")}
		})

	token := loginAdmin(t, client)
	backdateLastActive(t, st, hubtestutil.SessionIDFromCookie(t, token))

	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	before := time.Now()
	_, err := client.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.Error(t, err, "the handler must refuse the call")
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err),
		"the refresh must not alter the code the refusal carries")
	assert.Contains(t, err.Error(), "refused",
		"the refresh must not alter the message the refusal carries")

	setCookie := info.ResponseHeader().Get("Set-Cookie")
	require.NotEmpty(t, setCookie, "a failed call after a slide must still carry the refresh")
	parsed, err := http.ParseSetCookie(setCookie)
	require.NoError(t, err)
	assert.Equal(t, auth.CookieName, parsed.Name)
	assert.Equal(t, token, parsed.Value, "the refresh must re-issue the same session, not mint one")
	assert.True(t, parsed.Expires.After(before.Add(configured)),
		"the browser's copy must outlive the configured duration measured from this request")
}

// Login stamps the first expiry from the same configured duration. Without
// this, a configured value would take effect only at the first slide -- five
// minutes into the session, and never for a user who signs in and leaves.
func TestLogin_UsesConfiguredSessionDuration(t *testing.T) {
	const configured = 36 * time.Hour
	client, st := setupSessionDurationTestServer(t, configured)

	before := time.Now()
	token := loginAdmin(t, client)

	sess, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, token), time.Now().UTC())
	require.NoError(t, err)
	hubtestutil.AssertSessionLifetime(t, before, configured, sess.ExpiresAt)
}

// An unconfigured Hub issues the default, so an operator who sets nothing gets
// the documented lifetime rather than whatever the zero value would mean.
func TestLogin_UnconfiguredUsesDefaultSessionDuration(t *testing.T) {
	client, st := setupInterceptorTestServerWithCache(t)

	before := time.Now()
	token := loginAdmin(t, client)

	sess, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, token), time.Now().UTC())
	require.NoError(t, err)
	hubtestutil.AssertSessionLifetime(t, before, auth.DefaultSessionDuration, sess.ExpiresAt)
}

// The throttle governs the cookie too: a request that writes no row must not
// hand the browser an expiry the row does not carry.
func TestTouchSession_ThrottledRequestSendsNoCookie(t *testing.T) {
	client, _ := setupInterceptorTestServerWithCache(t)

	token := loginAdmin(t, client)

	// No backdating: login stamped last_active_at, so this request is inside the
	// throttle window and the conditional UPDATE matches no row.
	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err := client.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)

	assert.Empty(t, info.ResponseHeader().Values("Set-Cookie"))
}

// Logout writes the clearing cookie itself. A refresh must not follow it: a
// browser keeps the last Set-Cookie for a name, so the user would stay signed
// in on a session the Hub deleted.
func TestLogout_SlideDoesNotResurrectCookie(t *testing.T) {
	client, st := setupInterceptorTestServerWithCache(t)

	token := loginAdmin(t, client)
	backdateLastActive(t, st, hubtestutil.SessionIDFromCookie(t, token))

	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err := client.Logout(ctx, &leapmuxv1.LogoutRequest{})
	require.NoError(t, err)

	values := info.ResponseHeader().Values("Set-Cookie")
	require.Len(t, values, 2, "logout must clear both session spellings")
	parsed, err := http.ParseSetCookie(values[0])
	require.NoError(t, err)
	assert.Empty(t, parsed.Value)
	assert.Negative(t, parsed.MaxAge, "the clearing cookie must survive the slide's refresh")
}

// A bearer holds no session cookie, so a bearer-authenticated call must never
// answer with one -- that would hand a CLI or an agent a browser credential.
func TestBearerRequest_SendsNoSessionCookie(t *testing.T) {
	client, st, tv := setupInterceptorTestServerWithBearerSupport(t)
	userID := adminUserID(t, st)

	tokenID, secret := seedInterceptorAPIToken(t, st, tv, userID)

	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Authorization", "Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret))
	_, err := client.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)

	assert.Empty(t, info.ResponseHeader().Values("Set-Cookie"))
}

func TestLogout_EvictsSessionFromCache(t *testing.T) {
	client, _ := setupInterceptorTestServerWithCache(t)

	token := loginAdmin(t, client)

	// Verify the session is valid.
	resp, err := client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.NoError(t, err)
	assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())

	// Logout — deletes session from DB and evicts from cache.
	_, err = client.Logout(authedReq(context.Background(), &leapmuxv1.LogoutRequest{}, token))
	require.NoError(t, err)

	// Using the same token should now fail with Unauthenticated.
	_, err = client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestAuthContextRegistry_RapidRequestsSucceed(t *testing.T) {
	client, _ := setupInterceptorTestServerWithCache(t)

	token := loginAdmin(t, client)

	// Issue multiple rapid requests — the session cache should serve
	// the cached UserInfo without repeated DB queries.
	for range 5 {
		resp, err := client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
		require.NoError(t, err)
		assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
	}
}

func TestAuthContextRegistry_EvictInvalidatesCache(t *testing.T) {
	// This test verifies that logging out (which evicts from cache) immediately
	// invalidates the session, even if it was recently cached.
	client, _ := setupInterceptorTestServerWithCache(t)

	token := loginAdmin(t, client)

	// Warm the session cache.
	_, err := client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.NoError(t, err)

	// Logout evicts from cache.
	_, err = client.Logout(authedReq(context.Background(), &leapmuxv1.LogoutRequest{}, token))
	require.NoError(t, err)

	// The cached session must be gone — request should fail immediately.
	_, err = client.GetCurrentUser(authedReq(context.Background(), &leapmuxv1.GetCurrentUserRequest{}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func seedInterceptorAPIToken(t *testing.T, st store.Store, validator *auth.TokenValidator, userID string) (tokenID, secret string) {
	t.Helper()
	tokenID = newTestTokenID()
	secret = auth.MintAccessSecret()
	require.NoError(t, st.APITokens().Create(t.Context(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokenID, UserID: userid.MustNew(userID), ClientID: oauthapp.ControlCLIClientID,
		InstallationName: "test", GrantedScopes: authscope.NonAdminGrant().String(), SecretHash: validator.HashSecret(secret),
	}))
	return tokenID, secret
}
