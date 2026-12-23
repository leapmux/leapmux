package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/bootstrap"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/mail"
	huboauth "github.com/leapmux/leapmux/internal/hub/oauth"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/usernames"
	hubwebauthn "github.com/leapmux/leapmux/internal/hub/webauthn"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/util/verifycode"
)

// authTestSeed configures the settings manager before the server fields
// its first request; nil leaves every setting at its default.
type authTestSeed func(t *testing.T, set *settings.Manager)

func setupAuthTestServerBase(t *testing.T, cfg *config.Config, st store.Store, seed authTestSeed, closers ...auth.CredentialChannelCloser) (authTestClient, store.Store, *settings.Manager) {
	t.Helper()

	set := servicetest.NewSettingsManager(t, st)
	if seed != nil {
		seed(t, set)
	}

	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(sc.Stop)
	var closer auth.CredentialChannelCloser
	if len(closers) > 0 {
		closer = closers[0]
	}
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, cfg, set, auth.NewCredentialLifecycleEffects(sc, closer, nil)))
	connectServer := connect.NewServer(interceptor)
	mountAuthAndSystem(t, connectServer, authSvc, set)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return newAuthTestClient(server.Client(), server.URL), st, set
}

func TestLifecycleAwareServicesRequireEffects(t *testing.T) {
	t.Parallel()

	assert.Panics(t, func() {
		service.NewAuthService(service.AuthServiceDeps{SessionHasher: hubtestutil.TestSecretHasher(), Renderer: mail.Renderer{}})
	})
	assert.Panics(t, func() {
		service.NewUserService(service.UserServiceDeps{Renderer: mail.Renderer{}})
	})
	assert.Panics(t, func() {
		service.NewWorkerDelegationHandler(nil, nil, nil)
	})
}

// setupEmptyAuthTestServer creates a test auth server with an empty database
// (no users). Used for testing the initial setup flow.
func setupEmptyAuthTestServer(t *testing.T, cfg *config.Config, seed authTestSeed) (authTestClient, store.Store, *settings.Manager) {
	return setupAuthTestServerBase(t, cfg, hubtestutil.OpenTestStore(t), seed)
}

func setupAuthTestServer(t *testing.T, cfg *config.Config, seed authTestSeed) (authTestClient, store.Store, *settings.Manager) {
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	return setupAuthTestServerBase(t, cfg, st, seed)
}

type sessionCloseRecorder struct {
	sessionIDs []string
}

func (r *sessionCloseRecorder) CloseChannelsBySession(sessionID string) int {
	r.sessionIDs = append(r.sessionIDs, sessionID)
	return 0
}

func (*sessionCloseRecorder) CloseChannelsByBearer(auth.BearerRef) int { return 0 }
func (*sessionCloseRecorder) CloseChannelsByBearerPolicyGeneration(auth.BearerRef, int64) int {
	return 0
}
func (*sessionCloseRecorder) CloseChannelsByUserRevocation(string, int64) int { return 0 }
func (*sessionCloseRecorder) RestampSessionGeneration(string, int64)          {}

func TestAuthService_LoginSuccess(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	ctx, callInfo := connect.NewClientContext(context.Background())
	resp, err := client.Login(ctx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)

	assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
	assert.True(t, resp.GetSessionReport().GetUser().GetIsAdmin())

	// Verify Set-Cookie header is present with session cookie.
	setCookie := callInfo.ResponseHeader().Get("Set-Cookie")
	assert.NotEmpty(t, setCookie)
	assert.Contains(t, setCookie, auth.CookieName+"=")
	assert.Contains(t, setCookie, "HttpOnly")
}

func TestAuthService_LoginInvalidPassword(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "wrongpwd",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestAuthService_SetInitialSoloPasswordCreatesElevatedSession(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	require.NoError(t, bootstrap.Run(context.Background(), st, true))
	client, _, _ := setupAuthTestServerBase(t, &config.Config{SoloMode: true}, st, nil)

	callCtx, callInfo := connect.NewClientContext(context.Background())
	callInfo.RequestHeader().Set("User-Agent", "setup-test")
	response, err := client.SetInitialSoloPassword(callCtx, &leapmuxv1.SetInitialSoloPasswordRequest{
		Password: "correct-horse-battery-staple",
	})
	require.NoError(t, err)
	assert.Equal(t, usernames.Solo, response.GetSessionReport().GetUser().GetUsername())
	assert.True(t, response.GetSessionReport().GetUser().GetPasswordSet())

	sessionToken := sessionFromCookie(t, callInfo.ResponseHeader().Get("Set-Cookie"))
	info, err := auth.ValidateToken(context.Background(), st, hubtestutil.TestSecretHasher(), sessionToken)
	require.NoError(t, err)
	assert.True(t, info.Elevated(time.Now()))

	// The deadline travels WITH the reply, so a client's elevation state comes
	// from the answer that granted it rather than from a second round trip. A
	// client that had to recover it from a following GetCurrentUser would show
	// the operator an un-elevated session, and prompt for the password they
	// just chose, whenever that call failed transiently.
	reported := response.GetSessionReport().GetElevationExpiresAt()
	require.NotNil(t, reported, "the reply must carry the elevation it granted")
	assert.WithinDuration(t, time.Now().Add(auth.ElevationWindow), reported.AsTime(), time.Minute)
	assert.True(t, info.Elevated(reported.AsTime().Add(-time.Second)),
		"the reported deadline must fall inside the window the store recorded")
	session, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, sessionToken), time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, "setup-test", session.UserAgent)

	user, err := st.Users().GetByUsername(context.Background(), usernames.Solo)
	require.NoError(t, err)
	matched, err := password.Verify(user.PasswordHash, "correct-horse-battery-staple")
	require.NoError(t, err)
	assert.True(t, matched)

	_, err = client.SetInitialSoloPassword(context.Background(), &leapmuxv1.SetInitialSoloPasswordRequest{Password: "another-correct-password"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestAuthService_SetInitialSoloPasswordRefusesOtherModes(t *testing.T) {
	t.Parallel()
	client, _, _ := setupAuthTestServer(t, testConfig(), nil)
	_, err := client.SetInitialSoloPassword(context.Background(), &leapmuxv1.SetInitialSoloPasswordRequest{Password: "correct-horse-battery-staple"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestAuthService_SetInitialSoloPasswordRejectsAnEmptyPasswordWithoutClaimingTheAccount(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	require.NoError(t, bootstrap.Run(context.Background(), st, true))
	client, _, _ := setupAuthTestServerBase(t, &config.Config{SoloMode: true}, st, nil)

	_, err := client.SetInitialSoloPassword(context.Background(), &leapmuxv1.SetInitialSoloPasswordRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	callCtx, callInfo := connect.NewClientContext(context.Background())
	_, err = client.SetInitialSoloPassword(callCtx, &leapmuxv1.SetInitialSoloPasswordRequest{Password: "correct-horse-battery-staple"})
	require.NoError(t, err)
	assert.NotEmpty(t, sessionFromCookie(t, callInfo.ResponseHeader().Get("Set-Cookie")))
}

func TestAuthService_ConcurrentInitialSoloPasswordHasOneWinner(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	require.NoError(t, bootstrap.Run(context.Background(), st, true))
	client, _, _ := setupAuthTestServerBase(t, &config.Config{SoloMode: true}, st, nil)

	const callers = 6
	type result struct {
		info *connect.CallInfo
		err  error
	}
	results := make(chan result, callers)
	var start sync.WaitGroup
	start.Add(1)
	var workers sync.WaitGroup
	workers.Add(callers)
	for index := range callers {
		go func() {
			defer workers.Done()
			start.Wait()
			// Concurrent calls need a separate CallInfo each: one shared
			// handle would race its response metadata.
			ctx, info := connect.NewClientContext(context.Background())
			_, err := client.SetInitialSoloPassword(ctx, &leapmuxv1.SetInitialSoloPasswordRequest{Password: fmt.Sprintf("correct-password-%d", index)})
			results <- result{info: info, err: err}
		}()
	}
	start.Done()
	workers.Wait()
	close(results)

	winners := 0
	for result := range results {
		if result.err != nil {
			assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(result.err))
			continue
		}
		winners++
		sessionToken := sessionFromCookie(t, result.info.ResponseHeader().Get("Set-Cookie"))
		info, err := auth.ValidateToken(context.Background(), st, hubtestutil.TestSecretHasher(), sessionToken)
		require.NoError(t, err)
		assert.True(t, info.Elevated(time.Now()))
	}
	assert.Equal(t, 1, winners)
}

func TestAuthService_GetCurrentUser(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	// Login first.
	loginCtx, loginInfo := connect.NewClientContext(context.Background())
	_, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)

	// Get current user with token.
	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie")))

	resp, err := client.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)
	assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
}

// TestAuthService_GetCurrentUser_ReportsTheProviderOptionForAPasswordAccount is
// half of what lets the step-up screen offer exactly the options the hub
// accepts.
//
// A provider may prove a step-up only for an account that holds no password
// and no passkey. This account holds a password, so BOTH links report false --
// including the OIDC one, which a client filtering on the provider's protocol
// capability would have offered. That capability is gone from the wire for
// exactly this reason: it never answered the question the form asks.
func TestAuthService_GetCurrentUser_ReportsTheProviderOptionForAPasswordAccount(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, st, _ := setupAuthTestServer(t, testConfig(), nil)

	loginCtx, loginInfo := connect.NewClientContext(ctx)
	loginResp, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{
		Username: "admin", Password: "admin123",
	})
	require.NoError(t, err)
	userID := loginResp.GetSessionReport().GetUser().GetId()

	for _, p := range []struct {
		id           string
		providerType leapmuxv1.IdentityProviderType
	}{
		{"gh", huboauth.ProviderTypeGitHub},
		{"okta", huboauth.ProviderTypeOIDC},
	} {
		require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
			ID: p.id, ProviderType: p.providerType, Name: p.id, ClientID: "cid",
			ClientSecret: []byte("secret"), Enabled: true,
		}))
		require.NoError(t, st.OAuthUserLinks().Create(ctx, store.CreateOAuthUserLinkParams{
			UserID: userid.MustNew(userID), ProviderID: p.id, ProviderSubject: "sub-" + p.id,
		}))
	}

	req := &leapmuxv1.GetCurrentUserRequest{}
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie")))
	resp, err := client.GetCurrentUser(ctx, req)
	require.NoError(t, err)

	assert.False(t, resp.GetSessionReport().GetUser().GetMayElevateThroughAProvider(),
		"a password account elevates with the password, never with a provider")
	ids := []string{}
	for _, p := range resp.GetSessionReport().GetUser().GetOauthProviders() {
		ids = append(ids, p.GetId())
		assert.Truef(t, p.GetEnabled(), "%s is an enabled provider", p.GetId())
	}
	assert.ElementsMatch(t, []string{"gh", "okta"}, ids,
		"both links are reported whatever the account rule answers")
}

// TestAuthService_GetCurrentUser_ReportsTheProviderOption is the other side of
// the same field: the hub DECIDES whether a provider may elevate, and the
// step-up form filters on that answer alone.
//
// The rule reads the ACCOUNT and is not derivable from
// requests_reauthentication. This account holds no password and no passkey,
// so the provider IS its sign-in credential and the option is available --
// GitHub included, which proves no re-authentication at all. The form spelled
// the rule out in TypeScript before this field existed, which made it a
// second source of truth for an authorization decision the OAuth legs
// enforce.
func TestAuthService_GetCurrentUser_ReportsTheProviderOption(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, st, _ := setupAuthTestServer(t, testConfig(), nil)

	// A passwordless account, built directly: Login needs a password, and a
	// password is exactly the fact this case must not have.
	userID := id.Generate()
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "oauthonly", PasswordHash: password.PlaceholderHash,
		DisplayName: "OAuth Only", FirstCredentialExempt: false,
	}))
	session, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userID), auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)

	for _, p := range []struct {
		id           string
		providerType leapmuxv1.IdentityProviderType
	}{
		{"gh", huboauth.ProviderTypeGitHub},
		{"okta", huboauth.ProviderTypeOIDC},
	} {
		require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
			ID: p.id, ProviderType: p.providerType, Name: p.id, ClientID: "cid",
			ClientSecret: []byte("secret"), Enabled: true,
		}))
		require.NoError(t, st.OAuthUserLinks().Create(ctx, store.CreateOAuthUserLinkParams{
			UserID: userid.MustNew(userID), ProviderID: p.id, ProviderSubject: "sub-" + p.id,
		}))
	}

	req := &leapmuxv1.GetCurrentUserRequest{}
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+session.Token)
	resp, err := client.GetCurrentUser(ctx, req)
	require.NoError(t, err)

	assert.True(t, resp.GetSessionReport().GetUser().GetMayElevateThroughAProvider(),
		"an account with no other factor elevates through any linked provider")
	ids := []string{}
	for _, p := range resp.GetSessionReport().GetUser().GetOauthProviders() {
		ids = append(ids, p.GetId())
	}
	assert.ElementsMatch(t, []string{"gh", "okta"}, ids)
}

// countByUserFails makes the passkey COUNT and the OAuth LINK read both fail,
// which is the state that turned one transient query into a wrong
// authorization answer and a dead page load.
type countByUserFails struct{ store.Store }

func (s countByUserFails) PasskeyCredentials() store.PasskeyCredentialStore {
	return failingPasskeyCounts{PasskeyCredentialStore: s.Store.PasskeyCredentials()}
}

func (s countByUserFails) OAuthUserLinks() store.OAuthUserLinkStore {
	return failingLinkList{OAuthUserLinkStore: s.Store.OAuthUserLinks()}
}

type failingPasskeyCounts struct{ store.PasskeyCredentialStore }

func (failingPasskeyCounts) CountByUser(context.Context, string) (int64, error) {
	return 0, errors.New("passkey count unavailable")
}

type failingLinkList struct{ store.OAuthUserLinkStore }

func (failingLinkList) ListByUser(context.Context, userid.UserID) ([]store.OAuthUserLink, error) {
	return nil, errors.New("link list unavailable")
}

// TestAuthService_GetCurrentUser_DoesNotDeriveTheProviderOptionFromAFailedCount
// pins the direction a discarded count must fail in.
//
// The count is best-effort, because this runs at every page load. Its zero is
// tolerable as a DISPLAYED number and intolerable as an authorization input:
// on a passkey-only account the zero says "no password and no passkey", which
// reports the provider option as the only one -- and providerMayElevateAccount
// re-reads the same facts from the store and refuses it. The client then hides
// the option that works and offers the one that cannot.
//
// The same zero made the page load FATAL. The link read reports its failure
// only for the account shape that has nothing else to fall back on, and the
// zero put every account into that shape, so one transient query left the
// client on a bootstrap error with no way into the app.
func TestAuthService_GetCurrentUser_DoesNotDeriveTheProviderOptionFromAFailedCount(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := hubtestutil.OpenTestStore(t)
	set := servicetest.NewSettingsManager(t, st)

	// A PASSKEY-ONLY account: no password, one passkey. Read properly it
	// elevates with the passkey and not through a provider.
	userID := id.Generate()
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "passkeyonly", PasswordHash: password.PlaceholderHash,
		DisplayName: "Passkey Only", FirstCredentialExempt: false,
	}))
	require.NoError(t, st.PasskeyCredentials().Create(ctx, store.CreatePasskeyCredentialParams{
		ID: id.Generate(), UserID: userID, CredentialID: []byte("cred"), PublicKey: []byte("pub"),
		Transports: "[]", FriendlyName: "Laptop", CreatedAt: time.Now().UTC(),
	}))
	sessionID := id.Generate()
	require.NoError(t, st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: hubtestutil.TestSecretHasher().Hash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
		ID: sessionID, UserID: userid.MustNew(userID),
		LastActiveAt: time.Now().UTC(),
		ExpiresAt:    time.Now().UTC().Add(time.Hour),
	}))

	svc := service.NewAuthService(servicetest.AuthServiceDeps(
		countByUserFails{Store: st}, testConfig(), set,
		auth.NewCredentialLifecycleEffects(nil, nil, nil)))
	acting := auth.WithUser(ctx, &auth.UserInfo{
		ID:         userid.MustNew(userID),
		Credential: auth.SessionCredential(sessionID),
	})

	resp, err := svc.GetCurrentUser(acting, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err, "a page load must survive a transient read of a list most accounts have no row in")
	assert.False(t, resp.GetSessionReport().GetUser().GetMayElevateThroughAProvider(),
		"an unread count must not report an option the OAuth legs would refuse")
	assert.EqualValues(t, 0, resp.GetSessionReport().GetUser().GetPasskeyCount(),
		"the DISPLAYED number still degrades to zero")
}

// The hub still reports a DISABLED provider's link, with enabled=false.
//
// The link survives an administrator disabling the provider, and this list is
// the only feed for the Linked Accounts section -- so filtering the row out
// left the owner holding a login method they could neither use nor remove,
// while UnlinkOAuthProvider's own last-login-method guard still counted it.
// The verification screen filters on the flag instead.
func TestAuthService_GetCurrentUser_ReportsADisabledLinkAsDisabled(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, st, _ := setupAuthTestServer(t, testConfig(), nil)

	userID := id.Generate()
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "haslink", PasswordHash: password.PlaceholderHash,
		DisplayName: "Has Link", FirstCredentialExempt: true,
	}))
	session, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userID), auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)
	require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID: "gh", ProviderType: huboauth.ProviderTypeGitHub, Name: "GitHub", ClientID: "cid",
		ClientSecret: []byte("secret"), Enabled: false,
	}))
	require.NoError(t, st.OAuthUserLinks().Create(ctx, store.CreateOAuthUserLinkParams{
		UserID: userid.MustNew(userID), ProviderID: "gh", ProviderSubject: "sub-gh",
	}))

	req := &leapmuxv1.GetCurrentUserRequest{}
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+session.Token)
	resp, err := client.GetCurrentUser(ctx, req)
	require.NoError(t, err)

	links := resp.GetSessionReport().GetUser().GetOauthProviders()
	require.Len(t, links, 1, "the link must stay visible so the owner can detach it")
	assert.Equal(t, "gh", links[0].GetId())
	assert.False(t, links[0].GetEnabled(), "the screen that offers step-up options filters on this")
}

// GetCurrentUser is the only response the /verify-email page's own
// bootstrap reads, so it has to carry the resend cooldown: without it a
// hard reload restarted the countdown at zero, the button re-enabled, and
// the click got a ResourceExhausted with no timestamp to restart from.
//
// It must also REPORT and never SEND, because every page load calls it.
func TestAuthService_GetCurrentUser_CarriesTheVerificationCooldown(t *testing.T) {
	t.Parallel()

	// An admin already exists, so this is a PUBLIC sign-up rather than the
	// setup-mode first user (which is always an admin, and admins are
	// exempt from verification).
	client, st, _ := setupAuthTestServer(t, testConfig(), func(t *testing.T, set *settings.Manager) {
		t.Helper()
		seedSMTP(t, set)
		enableSignup(t, set)
	})

	signUpCtx, signUpInfo := connect.NewClientContext(context.Background())
	signUp, err := client.SignUp(signUpCtx, &leapmuxv1.SignUpRequest{
		Username: "pending", Password: "strongpass1", DisplayName: "Pending",
		Email: "pending@example.test",
	})
	require.NoError(t, err)
	require.True(t, signUp.GetSessionReport().GetEmailVerification().GetVerificationRequired())
	seeded := signUp.GetSessionReport().GetEmailVerification().GetNextResendAvailableAt()
	require.NotNil(t, seeded, "sign-up hands out the first cooldown")

	req := &leapmuxv1.GetCurrentUserRequest{}
	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+sessionFromCookie(t, signUpInfo.ResponseHeader().Get("Set-Cookie")))
	resp, err := client.GetCurrentUser(ctx, req)
	require.NoError(t, err)

	status := resp.GetSessionReport().GetEmailVerification()
	require.NotNil(t, status, "the bootstrap response must carry the status")
	assert.True(t, status.GetVerificationRequired())
	require.NotNil(t, status.GetNextResendAvailableAt(),
		"a reload must resume the countdown the sign-up handed out")
	assert.WithinDuration(t, seeded.AsTime(), status.GetNextResendAvailableAt().AsTime(), time.Second)

	// Reporting, not sending: the call does not touch the pending code.
	before, err := st.Users().GetByUsername(context.Background(), "pending")
	require.NoError(t, err)
	_, err = client.GetCurrentUser(ctx, req)
	require.NoError(t, err)
	after, err := st.Users().GetByUsername(context.Background(), "pending")
	require.NoError(t, err)
	assert.Equal(t, before.PendingEmailToken, after.PendingEmailToken,
		"a page load must not mint or re-send a verification code")
}

func TestAuthService_GetCurrentUser_NoToken(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	_, err := client.GetCurrentUser(context.Background(), &leapmuxv1.GetCurrentUserRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestAuthService_Login_EmptyUsername(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Username: "",
		Password: "admin123",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestAuthService_Login_EmptyPassword(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestAuthService_SignUp_WhenEnabled(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	callCtx, callInfo := connect.NewClientContext(context.Background())
	resp, err := client.SignUp(callCtx, &leapmuxv1.SignUpRequest{
		Username:    "newuser",
		Password:    "newpass123",
		DisplayName: "New User",
		Email:       "new@example.com",
	})
	require.NoError(t, err)
	// The Set-Cookie check above replaces the token assertion.
	assert.Equal(t, "newuser", resp.GetSessionReport().GetUser().GetUsername())
	assert.Equal(t, "New User", resp.GetSessionReport().GetUser().GetDisplayName())

	// Verify Set-Cookie header is present.
	setCookie := callInfo.ResponseHeader().Get("Set-Cookie")
	assert.Contains(t, setCookie, auth.CookieName+"=")
	assert.Contains(t, setCookie, "HttpOnly")
}

// Every path that mints a session must stamp the configured duration, not only
// login. Each one calls CreateSession separately, so one left on the default is
// a silent split: those users get the built-in lifetime and nothing reports it.
// The verification-required branch mints its own session (the user needs one to
// call VerifyEmail), which is why this test exercises it apart from the plain
// sign-up.
func TestAuthService_SessionMintPathsUseConfiguredDuration(t *testing.T) {
	t.Parallel()

	const configured = 90 * time.Minute
	signUp := func(t *testing.T, seed authTestSeed, username string) (*leapmuxv1.SignUpResponse, store.Store, string) {
		t.Helper()
		client, st, _ := setupAuthTestServer(t, testConfig(), func(t *testing.T, s *settings.Manager) {
			if seed != nil {
				seed(t, s)
			}
			setSessionDuration(t, s, configured)
		})
		callCtx, callInfo := connect.NewClientContext(context.Background())
		resp, err := client.SignUp(callCtx, &leapmuxv1.SignUpRequest{
			Username:    username,
			Password:    "newpass123",
			DisplayName: "New User",
			Email:       username + "@example.com",
		})
		require.NoError(t, err)
		return resp, st, sessionFromCookie(t, callInfo.ResponseHeader().Get("Set-Cookie"))
	}

	assertExpiry := func(t *testing.T, st store.Store, sessionToken string, before time.Time) {
		t.Helper()
		sess, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, sessionToken), time.Now().UTC())
		require.NoError(t, err)
		hubtestutil.AssertSessionLifetime(t, before, configured, sess.ExpiresAt)
	}

	t.Run("sign-up", func(t *testing.T) {
		t.Parallel()
		before := time.Now()
		resp, st, sessionToken := signUp(t, enableSignup, "newuser")
		require.False(t, resp.GetSessionReport().GetEmailVerification().GetVerificationRequired(), "control: this is the plain branch")
		assertExpiry(t, st, sessionToken, before)
	})

	t.Run("sign-up with verification required", func(t *testing.T) {
		t.Parallel()
		before := time.Now()
		resp, st, sessionToken := signUp(t, func(t *testing.T, set *settings.Manager) {
			enableSignup(t, set)
			enableEmailVerification(t, set)
		}, "unverified")
		// Without this the subtest would silently repeat the branch above, and
		// the second CreateSession call site would go unexercised.
		require.True(t, resp.GetSessionReport().GetEmailVerification().GetVerificationRequired(), "this must take the verification branch")
		assertExpiry(t, st, sessionToken, before)
	})

	t.Run("login", func(t *testing.T) {
		t.Parallel()
		client, st, set := setupAuthTestServer(t, testConfig(), nil)
		setSessionDuration(t, set, configured)

		before := time.Now()
		callCtx, callInfo := connect.NewClientContext(context.Background())
		_, err := client.Login(callCtx, &leapmuxv1.LoginRequest{
			Username: hubtestutil.TestAdminUsername,
			Password: hubtestutil.TestAdminPassword,
		})
		require.NoError(t, err)
		assertExpiry(t, st, sessionFromCookie(t, callInfo.ResponseHeader().Get("Set-Cookie")), before)
	})
}

func TestAuthService_SignUp_WhenDisabled(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	// Signup is disabled by default.
	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username: "newuser",
		Password: "newpass123",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestAuthService_SignUp_DuplicateUsername(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	// First signup should succeed.
	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username: "dupuser",
		Password: "pass1234",
	})
	require.NoError(t, err)

	// Second signup with the same username should fail.
	_, err = client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username: "dupuser",
		Password: "pass4567",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
}

// TestAuthService_ChangePassword_NeedsElevatedSession pins the gate on the
// cookie path end to end: a session that holds no step-up window cannot
// change the password, and the refusal is FailedPrecondition -- the frontend
// reads Unauthenticated as "signed out" and would discard the session the
// user is about to elevate. The sign-in writes the five-minute window a
// proven factor earns; the setup drops it, so what the refusal measures is
// the gate rather than that window.
func TestAuthService_ChangePassword_NeedsElevatedSession(t *testing.T) {
	t.Parallel()

	client, st, set := setupAuthTestServer(t, testConfig(), nil)

	// Login to get a token.
	loginCtx, loginInfo := connect.NewClientContext(context.Background())
	_, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)
	token := sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie"))
	admin, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)
	_, err = st.Sessions().DropElevation(context.Background(), store.DropSessionElevationParams{
		SessionID: hubtestutil.SessionIDFromCookie(t, token),
		UserID:    userid.MustNew(admin.ID),
	})
	require.NoError(t, err)

	// Set up a UserService client using the same queries and auth interceptor.
	mux := http.NewServeMux()
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	userSvc := service.NewUserService(service.UserServiceDeps{
		Store:     st,
		Config:    testConfig(),
		Settings:  set,
		Lifecycle: auth.NewCredentialLifecycleEffects(nil, nil, nil),
		Mail:      mail.NewStubSender(),
		Renderer:  mail.Renderer{},
	})
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterUserServiceHandler(connectServer, userSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	userClient := leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	callCtx, callInfo := connect.NewClientContext(context.Background())
	callInfo.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err = userClient.ChangePassword(callCtx, &leapmuxv1.ChangePasswordRequest{NewPassword: "newpass123"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	// The password did not change: the old one still authenticates.
	_, _, err = auth.Login(context.Background(), st, hubtestutil.TestSecretHasher(), "admin", "admin123", auth.DefaultSessionDuration)
	require.NoError(t, err, "a refused change must leave the password alone")
}

func TestSignUp_DuplicateEmail_Rejected(t *testing.T) {
	t.Parallel()

	client, st, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	// Create a user with that email directly in the DB.
	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	err = st.Users().Create(context.Background(), store.CreateUserParams{
		ID:                    id.Generate(),
		Username:              "emailuser",
		PasswordHash:          hash,
		DisplayName:           "Email User",
		Email:                 "taken@example.com",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	require.NoError(t, err)

	// Try to sign up with the same email.
	_, err = client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "newuser",
		Password:    "newpass123",
		DisplayName: "New User",
		Email:       "taken@example.com",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
}

// pendingAddressFixture is a hub that verifies email addresses and limits requests as
// the real one does. The account "owner" owns taken@example.com.
type pendingAddressFixture struct {
	auth   leapmuxv1connect.AuthServiceClient
	user   leapmuxv1connect.UserServiceClient
	store  store.Store
	sender *mailSenderDouble
}

func newPendingAddressFixture(t *testing.T) *pendingAddressFixture {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	require.NoError(t, st.Users().Create(t.Context(), store.CreateUserParams{
		ID: id.Generate(), Username: "owner", PasswordHash: password.PlaceholderHash, Email: "taken@example.com", EmailVerified: true,
	}))
	set := servicetest.NewSettingsManager(t, st)
	enableSignup(t, set)
	enableEmailVerification(t, set)
	sender := &mailSenderDouble{}
	renderer := mail.Renderer{BaseURL: func() string { return "https://hub.example.test" }}
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher: hubtestutil.TestSecretHasher(), Store: st, Policy: servicetest.AuthPolicy(set),
	})
	t.Cleanup(sc.Stop)
	lifecycle := auth.NewCredentialLifecycleEffects(sc, nil, nil)
	authSvc := newInitializedAuthService(t, service.AuthServiceDeps{
		SessionHasher: hubtestutil.TestSecretHasher(), Store: st, Config: testConfig(), Settings: set,
		Lifecycle: lifecycle, Mail: sender, Renderer: renderer,
	})
	userSvc := service.NewUserService(service.UserServiceDeps{
		Store: st, Config: testConfig(), Settings: set, Lifecycle: lifecycle, Mail: sender, Renderer: renderer,
	})
	connectServer := connect.NewServer(interceptor, ratelimit.NewInterceptor(ratelimit.NewManager(set)))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	leapmuxv1connect.RegisterUserServiceHandler(connectServer, userSvc)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	transport := connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))
	return &pendingAddressFixture{
		auth:   leapmuxv1connect.NewAuthServiceClient(connect.NewClient(transport)),
		user:   leapmuxv1connect.NewUserServiceClient(connect.NewClient(transport)),
		store:  st,
		sender: sender,
	}
}

// signUp creates an account and returns its answer and its session cookie.
func (f *pendingAddressFixture) signUp(t *testing.T, username, email string) (pendingAddressAnswer, string) {
	t.Helper()
	ctx, info := connect.NewClientContext(t.Context())
	resp, err := f.auth.SignUp(ctx, &leapmuxv1.SignUpRequest{Username: username, Password: "password123", Email: email})
	require.NoError(t, err)
	return answerOf(resp.GetSessionReport().GetEmailVerification(), nil),
		sessionFromCookie(t, info.ResponseHeader().Get("Set-Cookie"))
}

// endCooldown lets the account ask for another message now.
func (f *pendingAddressFixture) endCooldown(t *testing.T, username string) {
	t.Helper()
	user, err := f.store.Users().GetByUsername(t.Context(), username)
	require.NoError(t, err)
	past := time.Now().Add(-time.Minute).UTC()
	require.NoError(t, f.store.Users().ClearPendingEmailCode(t.Context(), store.ClearPendingEmailCodeParams{
		ID: user.ID, UnblockedAt: past, Now: past,
	}))
}

// pendingAddressAnswer is what a caller learns from one call about a pending address. A
// deadline reports only its presence, because two calls never give the same instant.
type pendingAddressAnswer struct {
	code        connect.Code
	message     string
	required    bool
	sent        bool
	hasDeadline bool
}

func answerOf(status *leapmuxv1.EmailVerificationStatus, err error) pendingAddressAnswer {
	answer := pendingAddressAnswer{
		required:    status.GetVerificationRequired(),
		sent:        status.GetVerificationEmailSent(),
		hasDeadline: status.GetNextResendAvailableAt() != nil,
	}
	if err != nil {
		answer.code, answer.message = connect.CodeOf(err), err.Error()
	}
	return answer
}

// With email verification, a taken address must look like a free one to the person who
// signs up, in every call that they can make afterward. The owner of the address learns
// the reason by email.
func TestSignUp_VerificationRequired_DoesNotRevealATakenEmail(t *testing.T) {
	t.Parallel()
	f := newPendingAddressFixture(t)

	// run performs the calls of one new account, in order.
	run := func(username, email string) []pendingAddressAnswer {
		signedUp, token := f.signUp(t, username, email)
		resend := func() pendingAddressAnswer {
			resp, err := f.user.ResendVerificationEmail(authedReq(t.Context(), &leapmuxv1.ResendVerificationEmailRequest{}, token))
			return answerOf(resp.GetEmailVerification(), err)
		}
		signIn := func() pendingAddressAnswer {
			resp, err := f.auth.Login(t.Context(), &leapmuxv1.LoginRequest{Username: username, Password: "password123"})
			return answerOf(resp.GetSessionReport().GetEmailVerification(), err)
		}
		_, verifyErr := f.user.VerifyEmail(authedReq(t.Context(), &leapmuxv1.VerifyEmailRequest{VerificationToken: "ABC-DEF"}, token))
		answers := []pendingAddressAnswer{signedUp, answerOf(nil, verifyErr), resend(), signIn()}
		f.endCooldown(t, username)
		answers = append(answers, resend())
		f.endCooldown(t, username)
		return append(answers, signIn())
	}

	free, taken := run("first", "free@example.com"), run("second", "taken@example.com")
	assert.Equal(t, free, taken, "each call must give the same answer for both addresses")
	sent := pendingAddressAnswer{required: true, sent: true, hasDeadline: true}
	assert.Equal(t, sent, free[0], "the sign-up")
	assert.Equal(t, connect.CodeNotFound, free[1].code, "a wrong code")
	assert.Equal(t, connect.CodeResourceExhausted, free[2].code, "a resend inside the cooldown")
	assert.Equal(t, pendingAddressAnswer{required: true, hasDeadline: true}, free[3], "a sign-in inside the cooldown")
	assert.Equal(t, sent, free[4], "a resend after the cooldown")
	assert.Equal(t, sent, free[5], "a sign-in after the cooldown")

	second, err := f.store.Users().GetByUsername(t.Context(), "second")
	require.NoError(t, err)
	require.NotEmpty(t, second.PendingEmailToken)
	assert.Empty(t, second.Email)
	messages := map[string][]mail.Message{}
	for _, message := range f.sender.snapshot() {
		messages[message.To] = append(messages[message.To], message)
	}
	require.Len(t, messages["free@example.com"], 3, "the sign-up, the resend, and the sign-in each send one")
	for _, message := range messages["free@example.com"] {
		assert.Contains(t, message.Subject, "Verify your email address")
	}
	require.Len(t, messages["taken@example.com"], 3, "the owner gets a message where another person gets one")
	for _, message := range messages["taken@example.com"] {
		assertNoticeOfTakenAddress(t, message)
		assert.NotContains(t, message.Body, second.PendingEmailToken, "the email must carry no code for the new account")
	}
}

// assertNoticeOfTakenAddress checks that message tells the owner of an address about
// their account, and offers nothing that confirms the address for another account.
func assertNoticeOfTakenAddress(t *testing.T, message mail.Message) {
	t.Helper()
	assert.Contains(t, message.Subject, "You already have an account")
	assert.NotContains(t, message.Body, "verify-email")
	assert.NotContains(t, message.Body, "code")
}

func TestPromotePendingEmail_ClearsCompetingPendingEmails(t *testing.T) {
	t.Parallel()

	_, st, _ := setupAuthTestServer(t, testConfig(), enableSignup)
	ctx := context.Background()

	// Create two users, both with pending_email = "shared@example.com".
	for _, username := range []string{"user-a", "user-b"} {
		hash, err := password.Hash("testpass")
		require.NoError(t, err)
		userID := id.Generate()
		err = st.Users().Create(ctx, store.CreateUserParams{
			ID:                    userID,
			Username:              username,
			PasswordHash:          hash,
			DisplayName:           username,
			Email:                 "",
			FirstCredentialExempt: true,
			IsAdmin:               false,
		})
		require.NoError(t, err)
		_, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
			PendingEmail:            "shared@example.com",
			PendingEmailUnblockedAt: time.Now().Add(-5 * time.Minute).UTC(),
			PendingEmailToken:       verifycode.Generate(),
			PendingEmailExpiresAt:   ptrTime(time.Now().Add(24 * time.Hour).UTC()),
			ID:                      userID,
			Now:                     time.Now().UTC(),
		})
		require.NoError(t, err)
	}

	// Verify both have pending_email set.
	userA, err := st.Users().GetByUsername(ctx, "user-a")
	require.NoError(t, err)
	assert.Equal(t, "shared@example.com", userA.PendingEmail)
	userB, err := st.Users().GetByUsername(ctx, "user-b")
	require.NoError(t, err)
	assert.Equal(t, "shared@example.com", userB.PendingEmail)

	// User A promotes — this should also clear user B's pending_email.
	err = st.Users().PromotePendingEmail(ctx, userA.ID)
	require.NoError(t, err)
	err = st.Users().ClearCompetingPendingEmails(ctx, store.ClearCompetingPendingEmailsParams{
		PendingEmail: "shared@example.com",
		ExcludeID:    userA.ID,
	})
	require.NoError(t, err)

	// User A now has verified email.
	userA, err = st.Users().GetByUsername(ctx, "user-a")
	require.NoError(t, err)
	assert.Equal(t, "shared@example.com", userA.Email)
	assert.True(t, userA.EmailVerified)
	assert.Empty(t, userA.PendingEmail)

	// User B's pending_email should be cleared.
	userB, err = st.Users().GetByUsername(ctx, "user-b")
	require.NoError(t, err)
	assert.Empty(t, userB.PendingEmail)
	assert.Empty(t, userB.Email)
}

func TestSignUp_DirectEmail_ClearsCompetingPendingEmails(t *testing.T) {
	t.Parallel()

	client, st, _ := setupAuthTestServer(t, testConfig(), enableSignup)
	ctx := context.Background()

	// User A sets pending_email = "race@example.com" (unverified).
	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	userAID := id.Generate()
	err = st.Users().Create(ctx, store.CreateUserParams{
		ID:                    userAID,
		Username:              "racer",
		PasswordHash:          hash,
		DisplayName:           "Racer",
		Email:                 "",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	require.NoError(t, err)
	_, err = st.Users().SetPendingEmail(ctx, store.SetPendingEmailParams{
		PendingEmail:            "race@example.com",
		PendingEmailUnblockedAt: time.Now().Add(-5 * time.Minute).UTC(),
		PendingEmailToken:       verifycode.Generate(),
		PendingEmailExpiresAt:   ptrTime(time.Now().Add(24 * time.Hour).UTC()),
		ID:                      userAID,
		Now:                     time.Now().UTC(),
	})
	require.NoError(t, err)

	// User B signs up with email = "race@example.com" directly (verification off).
	_, err = client.SignUp(ctx, &leapmuxv1.SignUpRequest{
		Username:    "winner",
		Password:    "pass1234",
		DisplayName: "Winner",
		Email:       "race@example.com",
	})
	require.NoError(t, err)

	// User A's pending_email should be cleared.
	userA, err := st.Users().GetByUsername(ctx, "racer")
	require.NoError(t, err)
	assert.Empty(t, userA.PendingEmail, "competing pending_email should be cleared when another user claims the email directly")
}

func TestSignUp_EmptyEmail_AllowedMultiple(t *testing.T) {
	t.Parallel()

	client, _, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	// First signup with empty email should succeed.
	resp1, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "emptyemail1",
		Password:    "pass1234",
		DisplayName: "User 1",
		Email:       "",
	})
	require.NoError(t, err)
	assert.Equal(t, "emptyemail1", resp1.GetSessionReport().GetUser().GetUsername())

	// Second signup with empty email should also succeed.
	resp2, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "emptyemail2",
		Password:    "pass4567",
		DisplayName: "User 2",
		Email:       "",
	})
	require.NoError(t, err)
	assert.Equal(t, "emptyemail2", resp2.GetSessionReport().GetUser().GetUsername())
}

// setupEmailVerificationTestServer creates a test server with both
// UserService and AuthService, with the verification gate armed as the
// caller asks (both the services and the interceptor read it from the same
// settings).
func setupEmailVerificationTestServer(t *testing.T, emailVerificationRequired bool) (
	leapmuxv1connect.UserServiceClient,
	leapmuxv1connect.AuthServiceClient,
	store.Store,
) {
	t.Helper()

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	err = st.Migrator().Migrate(context.Background())
	require.NoError(t, err)

	hubtestutil.CreateTestAdmin(t, st)

	set := servicetest.NewSettingsManager(t, st)
	if emailVerificationRequired {
		enableEmailVerification(t, set)
	}

	mux := http.NewServeMux()
	interceptor, contexts := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, Policy: servicetest.AuthPolicy(set)})

	// The registry the interceptor caches into, wired into the lifecycle
	// effects exactly as the hub wires it. A nil registry drops
	// UserInfoInvalidated, so a grant that must reach the very next request
	// -- an elevation is one -- would be invisible until the cache lapsed,
	// and the fixture would refuse a call the hub admits.
	lifecycle := auth.NewCredentialLifecycleEffects(contexts, nil, nil)

	userSvc := service.NewUserService(service.UserServiceDeps{
		Store:     st,
		Config:    testConfig(),
		Settings:  set,
		Lifecycle: lifecycle,
		Mail:      mail.NewStubSender(),
		Renderer:  mail.Renderer{},
	})
	connectServer := connect.NewServer(interceptor, service.NewElevationResponseInterceptor())
	leapmuxv1connect.RegisterUserServiceHandler(connectServer, userSvc)

	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, testConfig(), set, lifecycle))
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	userClient := leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))
	authClient := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))
	return userClient, authClient, st
}

func TestEmailVerificationRule_UnverifiedBlocked(t *testing.T) {
	t.Parallel()

	userClient, _, st := setupEmailVerificationTestServer(t, true)

	// Create a user with email_verified=0 directly via DB.
	userID := id.Generate()
	hash, _ := password.Hash("testpass")
	_ = st.Users().Create(context.Background(), store.CreateUserParams{
		ID:                    userID,
		Username:              "unverified",
		PasswordHash:          hash,
		DisplayName:           "Unverified User",
		Email:                 "unverified@example.com",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	// email_verified defaults to 0 in the DB.

	sess, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "unverified", "testpass", auth.DefaultSessionDuration)

	// Try UpdateProfile — the verification restriction must block it.
	_, err := userClient.UpdateProfile(authedReq(context.Background(), &leapmuxv1.UpdateProfileRequest{
		Username:    "unverified",
		DisplayName: "Updated",
	}, sess.Token))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

func TestEmailVerificationRule_AdminExempt(t *testing.T) {
	t.Parallel()

	userClient, _, st := setupEmailVerificationTestServer(t, true)

	// The bootstrap admin has email_verified=0 by default (no email set).
	// Verify the admin can still call protected RPCs.
	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "admin", "admin123", auth.DefaultSessionDuration)

	// Admin should be able to call UpdateProfile even with email_verified=0.
	_, err := userClient.UpdateProfile(authedReq(context.Background(), &leapmuxv1.UpdateProfileRequest{
		Username:    "admin",
		DisplayName: "Admin Updated",
	}, session.Token))
	require.NoError(t, err)
}

func TestEmailVerificationRule_ConfigOff_NotBlocked(t *testing.T) {
	t.Parallel()

	userClient, _, st := setupEmailVerificationTestServer(t, false)

	// Create an unverified user.
	userID := id.Generate()
	hash, _ := password.Hash("testpass")
	_ = st.Users().Create(context.Background(), store.CreateUserParams{
		ID:                    userID,
		Username:              "nogate",
		PasswordHash:          hash,
		DisplayName:           "No Gate User",
		Email:                 "nogate@example.com",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	// email_verified defaults to 0 — but the restriction is OFF.

	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "nogate", "testpass", auth.DefaultSessionDuration)

	// Unverified user should be able to call UpdateProfile when the restriction
	// is off.
	_, err := userClient.UpdateProfile(authedReq(context.Background(), &leapmuxv1.UpdateProfileRequest{
		Username:    "nogate",
		DisplayName: "Updated",
	}, session.Token))
	require.NoError(t, err)
}

// --- SignUp with email verification (requires SMTP) ---

func TestSignUp_VerificationRequired_EmailInPendingColumn(t *testing.T) {
	t.Parallel()

	client, st, _ := setupAuthTestServer(t, testConfig(), func(t *testing.T, set *settings.Manager) {
		enableSignup(t, set)
		enableEmailVerification(t, set)
	})

	callCtx, callInfo := connect.NewClientContext(context.Background())
	resp, err := client.SignUp(callCtx, &leapmuxv1.SignUpRequest{
		Username:    "verifyuser",
		Password:    "password123",
		DisplayName: "Verify User",
		Email:       "verify@example.com",
	})
	require.NoError(t, err)

	// The response should indicate verification was required and that
	// the (stub) email send succeeded.
	assert.True(t, resp.GetSessionReport().GetEmailVerification().GetVerificationRequired())
	assert.True(t, resp.GetSessionReport().GetEmailVerification().GetVerificationEmailSent())
	assert.Equal(t, "verifyuser", resp.GetSessionReport().GetUser().GetUsername())

	// Email stays in the pending column until the user submits the code.
	// No more stub auto-verify: a real (stub-logged) email was dispatched
	// and verification waits on UserService.VerifyEmail.
	user, err := st.Users().GetByUsername(context.Background(), "verifyuser")
	require.NoError(t, err)
	assert.Empty(t, user.Email)
	assert.False(t, user.EmailVerified)
	assert.Equal(t, "verify@example.com", user.PendingEmail)
	assert.NotEmpty(t, user.PendingEmailToken)

	// Signup must issue a session even when verification is required —
	// otherwise the user can't authenticate to the verify endpoint.
	assert.Contains(t, callInfo.ResponseHeader().Get("Set-Cookie"), auth.CookieName+"=")
}

func TestSignUp_FailClosedWhenVerificationEmailFails(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	set := servicetest.NewSettingsManager(t, st)
	enableSignup(t, set)
	enableEmailVerification(t, set)

	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(sc.Stop)
	authSvc := newInitializedAuthService(t, service.AuthServiceDeps{SessionHasher: hubtestutil.TestSecretHasher(),
		Store:     st,
		Config:    testConfig(),
		Settings:  set,
		Lifecycle: auth.NewCredentialLifecycleEffects(sc, nil, nil),
		Mail:      &mailSenderDouble{err: errors.New("smtp down")},
		Renderer:  mail.Renderer{},
	})
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "failclosed",
		Password:    "password123",
		DisplayName: "Fail Closed",
		Email:       "failclosed@example.com",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	_, err = st.Users().GetByUsername(context.Background(), "failclosed")
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestEmailVerificationRule_LogoutAllowed(t *testing.T) {
	t.Parallel()

	_, authClient, st := setupEmailVerificationTestServer(t, true)

	// Create an unverified user.
	userID := id.Generate()
	hash, _ := password.Hash("testpass")
	_ = st.Users().Create(context.Background(), store.CreateUserParams{
		ID:                    userID,
		Username:              "logoutgating",
		PasswordHash:          hash,
		DisplayName:           "Logout Gating",
		Email:                 "logoutgating@example.com",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	// email_verified defaults to 0.

	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "logoutgating", "testpass", auth.DefaultSessionDuration)

	// Logout should be allowed for unverified users.
	callCtx, callInfo := connect.NewClientContext(context.Background())
	_, err := authClient.Logout(authedReq(callCtx, &leapmuxv1.LogoutRequest{}, session.Token))
	require.NoError(t, err)

	// Verify the cookie is cleared.
	logoutCookie := callInfo.ResponseHeader().Get("Set-Cookie")
	assert.Contains(t, logoutCookie, "Max-Age=0")
}

func TestEmailVerificationRule_RequestEmailChangeAllowed(t *testing.T) {
	t.Parallel()

	userClient, _, st := setupEmailVerificationTestServer(t, true)

	// Create an unverified user.
	userID := id.Generate()
	hash, _ := password.Hash("testpass")
	_ = st.Users().Create(context.Background(), store.CreateUserParams{
		ID:                    userID,
		Username:              "emailchangegate",
		PasswordHash:          hash,
		DisplayName:           "Email Change Gating",
		Email:                 "emailchangegate@example.com",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	// email_verified defaults to 0.

	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "emailchangegate", "testpass", auth.DefaultSessionDuration)

	// RequestEmailChange should be allowed for unverified users
	// (it should not return PermissionDenied from the verification
	// interceptor).
	_, err := userClient.RequestEmailChange(authedReq(context.Background(), &leapmuxv1.RequestEmailChangeRequest{
		NewEmail: "newemail@example.com",
	}, session.Token))
	// The RPC may succeed or fail for business logic reasons, but should NOT
	// be blocked by the verification interceptor (no PermissionDenied).
	if err != nil {
		assert.NotEqual(t, connect.CodePermissionDenied, connect.CodeOf(err),
			"RequestEmailChange should not be blocked by the verification restriction")
	}
}

func TestAuthService_Logout(t *testing.T) {
	t.Parallel()

	closer := &sessionCloseRecorder{}
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	client, _, _ := setupAuthTestServerBase(t, testConfig(), st, nil, closer)

	// Login.
	loginCtx, loginInfo := connect.NewClientContext(context.Background())
	_, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)

	token := sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie"))

	// Logout.
	logoutCtx, logoutInfo := connect.NewClientContext(context.Background())
	logoutInfo.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err = client.Logout(logoutCtx, &leapmuxv1.LogoutRequest{})
	require.NoError(t, err)

	// Verify logout response clears the cookie.
	logoutCookie := logoutInfo.ResponseHeader().Get("Set-Cookie")
	assert.Contains(t, logoutCookie, auth.CookieName+"=")
	assert.Contains(t, logoutCookie, "Max-Age=0")
	assert.Equal(t, []string{hubtestutil.SessionIDFromCookie(t, token)}, closer.sessionIDs)

	// Token should be invalidated.
	getUserCtx, getUserInfo := connect.NewClientContext(context.Background())
	getUserInfo.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err = client.GetCurrentUser(getUserCtx, &leapmuxv1.GetCurrentUserRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

type sessionOverrideStore struct {
	store.Store
	sessions store.SessionStore
}

func (s sessionOverrideStore) Sessions() store.SessionStore {
	return s.sessions
}

type sessionDeleteFailStore struct {
	store.SessionStore
}

func (s sessionDeleteFailStore) Delete(context.Context, string) (int64, error) {
	return 0, errors.New("forced session delete failure")
}

func TestAuthService_LogoutDeleteFailureReturnsInternal(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	wrapped := sessionOverrideStore{
		Store: st,
		sessions: sessionDeleteFailStore{
			SessionStore: st.Sessions(),
		},
	}

	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: wrapped})
	t.Cleanup(sc.Stop)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(wrapped, testConfig(), servicetest.NewSettingsManager(t, wrapped), auth.NewCredentialLifecycleEffects(sc, nil, nil)))
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	loginCtx, loginInfo := connect.NewClientContext(context.Background())
	_, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)
	token := sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie"))

	logoutCtx, logoutInfo := connect.NewClientContext(context.Background())
	logoutInfo.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err = client.Logout(logoutCtx, &leapmuxv1.LogoutRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	assert.Contains(t, logoutInfo.ResponseHeader().Get("Set-Cookie"), "Max-Age=0",
		"failed server-side revocation must still clear the browser's HttpOnly cookie")
	clears := logoutInfo.ResponseHeader().Values("Set-Cookie")
	require.Len(t, clears, 2)
	clearedNames := make(map[string]bool)
	for _, line := range clears {
		cookie, parseErr := http.ParseSetCookie(line)
		require.NoError(t, parseErr)
		assert.Negative(t, cookie.MaxAge)
		assert.Empty(t, cookie.Value)
		clearedNames[cookie.Name] = true
	}
	assert.True(t, clearedNames[auth.CookieName])
	assert.True(t, clearedNames[auth.SecureCookieName])

	getUserCtx, getUserInfo := connect.NewClientContext(context.Background())
	getUserInfo.RequestHeader().Set("Cookie", auth.CookieName+"="+token)
	_, err = client.GetCurrentUser(getUserCtx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err, "failed logout must not report success while leaving deletion unapplied")
}

// --- Setup mode tests ---

func TestSetupSignUp_CreatesAdminWithUnverifiedEmail(t *testing.T) {
	t.Parallel()

	// Signup disabled, but no users exist — setup mode should apply.
	client, st, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	callCtx, callInfo := connect.NewClientContext(context.Background())
	resp, err := client.SignUp(callCtx, &leapmuxv1.SignUpRequest{
		Username:    "myadmin",
		Password:    "strongpass1",
		DisplayName: "My Admin",
		Email:       "admin@example.com",
	})
	require.NoError(t, err)

	user := resp.GetSessionReport().GetUser()
	assert.Equal(t, "myadmin", user.GetUsername())
	assert.True(t, user.GetIsAdmin())
	assert.Equal(t, "admin@example.com", user.GetEmail())
	// NOT verified: nobody confirmed this address, and the operator typed it
	// into a form. The administrator can still sign in, because the login
	// gate takes its own exemption -- see auth.EmailVerificationFacts.Satisfied.
	assert.False(t, user.GetEmailVerified())

	// Session cookie should be set.
	setCookie := callInfo.ResponseHeader().Get("Set-Cookie")
	assert.Contains(t, setCookie, auth.CookieName+"=")

	// Verify in DB.
	dbUser, err := st.Users().GetByUsername(context.Background(), "myadmin")
	require.NoError(t, err)
	assert.True(t, dbUser.IsAdmin)
	assert.Equal(t, "admin@example.com", dbUser.Email)
	assert.False(t, dbUser.EmailVerified)
	assert.True(t, auth.EmailVerificationFactsFromUser(dbUser).Satisfied(true),
		"an unconfirmed address must not lock the hub's first administrator out")
}

func TestSetupSignUp_EmptyEmail(t *testing.T) {
	t.Parallel()

	client, st, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	resp, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "myadmin",
		Password:    "strongpass1",
		DisplayName: "My Admin",
		Email:       "",
	})
	require.NoError(t, err)

	user := resp.GetSessionReport().GetUser()
	assert.True(t, user.GetIsAdmin())
	assert.Empty(t, user.GetEmail())
	// With no address at all there is nothing anybody could have confirmed,
	// so the column says false. The setup-mode admin still signs in.
	assert.False(t, user.GetEmailVerified())

	// Verify in DB.
	dbUser, err := st.Users().GetByUsername(context.Background(), "myadmin")
	require.NoError(t, err)
	assert.True(t, dbUser.IsAdmin)
	assert.False(t, dbUser.EmailVerified)
	assert.True(t, auth.EmailVerificationFactsFromUser(dbUser).Satisfied(true))
}

// TestLoginReportsTheCompleteProjectionAndTheSignInWindow pins the
// SessionReport a sign-in returns: the same complete projection GetCurrentUser
// builds, linked providers included, and the five-minute window the sign-in
// wrote, reported as elevation_expires_at five minutes ahead.
func TestLoginReportsTheCompleteProjectionAndTheSignInWindow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, st, _ := setupAuthTestServer(t, testConfig(), nil)
	admin, err := st.Users().GetByUsername(ctx, "admin")
	require.NoError(t, err)
	require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID: "gh", ProviderType: huboauth.ProviderTypeGitHub, Name: "GitHub", ClientID: "cid",
		ClientSecret: []byte("secret"), Enabled: true,
	}))
	require.NoError(t, st.OAuthUserLinks().Create(ctx, store.CreateOAuthUserLinkParams{
		UserID: userid.MustNew(admin.ID), ProviderID: "gh", ProviderSubject: "sub-gh",
	}))

	resp, err := client.Login(ctx, &leapmuxv1.LoginRequest{Username: "admin", Password: "admin123"})
	require.NoError(t, err)
	report := resp.GetSessionReport()
	require.NotNil(t, report.GetUser(), "a readable account is reported with the sign-in")
	assert.Equal(t, admin.ID, report.GetUser().GetId())
	require.Len(t, report.GetUser().GetOauthProviders(), 1, "the sign-in reports the linked providers")
	assert.Equal(t, "gh", report.GetUser().GetOauthProviders()[0].GetId())
	assert.True(t, report.GetUser().GetPasswordSet())
	assert.NotNil(t, report.GetEmailVerification(), "the verification outcome rides the report")
	require.NotNil(t, report.GetElevationExpiresAt(), "a sign-in that proved a factor reports the window it wrote")
	assert.WithinDuration(t, time.Now().Add(auth.FreshAuthenticationWindow), report.GetElevationExpiresAt().AsTime(), time.Minute,
		"the deadline is the five-minute window the sign-in wrote")
}

// A sign-up proves a factor, so it reports the window it wrote exactly as a
// login does. Both branches mint their own session -- the verification-required
// branch needs one the user can call VerifyEmail with -- so both are driven
// here: each holds its own CreateSession call and its own report, and a branch
// that dropped the deadline would read as "no window" to a client that shows
// the fresh-authentication deadline.
func TestSignUpReportsTheSignInWindow(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name             string
		seed             authTestSeed
		email            string
		wantVerification bool
	}{
		{name: "plain", seed: enableSignup, email: "new@example.com"},
		{name: "with verification required", seed: func(t *testing.T, set *settings.Manager) {
			enableSignup(t, set)
			enableEmailVerification(t, set)
		}, email: "unverified@example.com", wantVerification: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _, _ := setupAuthTestServer(t, testConfig(), tc.seed)
			resp, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
				Username:    "newuser",
				Password:    "newpass123",
				DisplayName: "New User",
				Email:       tc.email,
			})
			require.NoError(t, err)
			// Without this the subtests would silently share one branch, and
			// the second CreateSession call site would go unexercised.
			require.Equal(t, tc.wantVerification,
				resp.GetSessionReport().GetEmailVerification().GetVerificationRequired(),
				"this subtest must take the branch it names")
			report := resp.GetSessionReport()
			require.NotNil(t, report.GetElevationExpiresAt(), "a sign-up that proved a factor reports the window it wrote")
			assert.WithinDuration(t, time.Now().Add(auth.FreshAuthenticationWindow), report.GetElevationExpiresAt().AsTime(), time.Minute,
				"the deadline is the five-minute window the sign-up wrote")
		})
	}
}

// An OAuth completion proves no factor: the provider never re-authenticated,
// so the session holds no window and the report must say so. The field is
// optional on the wire and its absence is the answer -- a zero deadline here
// would tell the user their session is elevated.
func TestCompleteOAuthSignupReportsNoElevationDeadline(t *testing.T) {
	t.Parallel()

	env := setupOAuthTestEnvWithAuthService(t)
	providerID := createTestProvider(t, env.store, env.ks)
	signupToken := id.Generate()
	insertPendingSignup(t, env.pendingSignups, providerID, signupToken, "bob@example.com", "Bob", "sub-bob", time.Now().Add(5*time.Minute).UTC())

	resp, err := env.client.CompleteOAuthSignup(signupReq(context.Background(), &leapmuxv1.CompleteOAuthSignupRequest{
		SignupToken: signupToken,
		Username:    "bobuser",
		DisplayName: "Bob User",
	}))
	require.NoError(t, err)
	assert.Nil(t, resp.GetSessionReport().GetElevationExpiresAt(),
		"an OAuth completion proved no factor, so the report carries no deadline")
}

func TestCompleteOAuthSignupReturnsNotFoundWhenProviderDeleted(t *testing.T) {
	t.Parallel()

	env := setupOAuthTestEnvWithAuthService(t)
	providerID := createTestProvider(t, env.store, env.ks)
	signupToken := id.Generate()
	insertPendingSignup(t, env.pendingSignups, providerID, signupToken, "bob@example.com", "Bob", "sub-bob", time.Now().Add(5*time.Minute).UTC())

	// Delete the provider row directly in SQL without evicting pendingSignups
	// (simulating the race between DB commit and local/remote cache eviction).
	require.NoError(t, env.store.OAuthProviders().Delete(context.Background(), providerID))

	_, err := env.client.CompleteOAuthSignup(signupReq(context.Background(), &leapmuxv1.CompleteOAuthSignupRequest{
		SignupToken: signupToken,
		Username:    "bobuser",
		DisplayName: "Bob User",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err),
		"a deleted OAuth provider must reject the pending signup with NotFound rather than Internal")
}

func TestSetupSignUp_GetSystemInfoReturnsSetupRequired(t *testing.T) {
	t.Parallel()

	client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	// Before setup: setup_required should be true.
	infoResp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.True(t, infoResp.GetSetupRequired())

	// Perform setup.
	_, err = client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "myadmin",
		Password:    "strongpass1",
		DisplayName: "My Admin",
	})
	require.NoError(t, err)

	// After setup: setup_required should be false.
	infoResp, err = client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.False(t, infoResp.GetSetupRequired())
}

func TestSetupSignUp_RejectedWhenUsersExist(t *testing.T) {
	t.Parallel()

	// Signup disabled, admin user already exists.
	client, _, _ := setupAuthTestServer(t, testConfig(), nil)

	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "newuser",
		Password:    "strongpass1",
		DisplayName: "New User",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestSetupSignUp_RejectedInSoloMode(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.SoloMode = true

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	err = st.Migrator().Migrate(context.Background())
	require.NoError(t, err)

	// No solo user is seeded — the test asserts that AuthService rejects setup
	// signup in solo mode at the service layer, independent of the interceptor.
	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(sc.Stop)
	authSvc := service.NewAuthService(servicetest.AuthServiceDeps(st, cfg, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(sc, nil, nil)))
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	_, err = client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "myadmin",
		Password:    "strongpass1",
		DisplayName: "My Admin",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestSetupSignUp_NormalSignupStillCreatesNonAdmin(t *testing.T) {
	t.Parallel()

	// Signup enabled + users already exist = normal non-admin signup.
	client, st, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	resp, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "regularuser",
		Password:    "strongpass1",
		DisplayName: "Regular User",
		Email:       "regular@example.com",
	})
	require.NoError(t, err)

	user := resp.GetSessionReport().GetUser()
	assert.False(t, user.GetIsAdmin())

	dbUser, err := st.Users().GetByUsername(context.Background(), "regularuser")
	require.NoError(t, err)
	assert.False(t, dbUser.IsAdmin)
}

func TestSetupSignUp_WithSignupEnabled(t *testing.T) {
	t.Parallel()

	// Signup enabled + no users = setup mode should still create admin.
	client, st, _ := setupEmptyAuthTestServer(t, testConfig(), enableSignup)

	resp, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "myadmin",
		Password:    "strongpass1",
		DisplayName: "My Admin",
		Email:       "admin@example.com",
	})
	require.NoError(t, err)

	user := resp.GetSessionReport().GetUser()
	assert.True(t, user.GetIsAdmin(), "first user should be admin even when signup is enabled")
	// Unconfirmed, like every other setup-mode address; the login gate is
	// what keeps the administrator in.
	assert.False(t, user.GetEmailVerified())

	dbUser, err := st.Users().GetByUsername(context.Background(), "myadmin")
	require.NoError(t, err)
	assert.True(t, dbUser.IsAdmin)
}

func TestSetupSignUp_RaceCondition(t *testing.T) {
	t.Parallel()

	// Two setup signups — only the first should succeed.
	client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	// First signup should succeed.
	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "admin1",
		Password:    "strongpass1",
		DisplayName: "Admin 1",
	})
	require.NoError(t, err)

	// Second signup should fail (users now exist, signup disabled).
	_, err = client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "admin2",
		Password:    "strongpass2",
		DisplayName: "Admin 2",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestSetupSignUp_ValidatesInputs(t *testing.T) {
	t.Parallel()

	client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	tests := []struct {
		name     string
		username string
		password string
		email    string
	}{
		{"empty username", "", "strongpass1", ""},
		{"weak password", "myadmin", "short", ""},
		{"invalid email", "myadmin", "strongpass1", "not-an-email"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
				Username: tt.username,
				Password: tt.password,
				Email:    tt.email,
			})
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		})
	}
}

func TestGetSystemInfo_DevModeReportsSetupRequired(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.DevMode = true

	client, _, _ := setupEmptyAuthTestServer(t, cfg, nil)

	resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.True(t, resp.GetSetupRequired(), "dev mode with empty DB should require setup")
}

func TestGetSystemInfo_WorkerHubURL(t *testing.T) {
	t.Parallel()

	t.Run("PublicURL wins over the bind set", func(t *testing.T) {
		cfg := testConfig()
		cfg.Listen = []string{":4327"}

		client, _, _ := setupEmptyAuthTestServer(t, cfg, func(t *testing.T, set *settings.Manager) {
			require.NoError(t, settings.KeyPublicURL.Set(context.Background(), set, "https://hub.example.com"))
		})

		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.Equal(t, "https://hub.example.com", resp.GetWorkerHubUrl())
		assert.Equal(t, "https://hub.example.com", resp.GetHttpUrl())
	})

	t.Run("a local-only bind set and no PublicURL falls back to the local socket", func(t *testing.T) {
		// NoTCP/desktop scenario: a local-only bind set, no PublicURL → the
		// local socket URL workers can always dial locally, and no HTTP URL.
		cfg := testConfig()
		local := "unix:" + filepath.Join(t.TempDir(), "hub.sock")
		cfg.Listen = []string{local}

		client, _, _ := setupEmptyAuthTestServer(t, cfg, nil)

		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.Equal(t, local, resp.GetWorkerHubUrl())
		assert.Empty(t, resp.GetHttpUrl())
	})

	t.Run("a local-only bind set keeps HttpUrl empty even when PublicURL is set", func(t *testing.T) {
		cfg := testConfig()
		local := "unix:" + filepath.Join(t.TempDir(), "hub.sock")
		cfg.Listen = []string{local}

		client, _, _ := setupEmptyAuthTestServer(t, cfg, func(t *testing.T, set *settings.Manager) {
			require.NoError(t, settings.KeyPublicURL.Set(context.Background(), set, "https://hub.example.com"))
		})

		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.Equal(t, "https://hub.example.com", resp.GetWorkerHubUrl())
		assert.Empty(t, resp.GetHttpUrl())
	})

	t.Run("a TCP bind set and no PublicURL leaves WorkerHubUrl empty and populates HttpUrl", func(t *testing.T) {
		// Frontend then falls back to window.location.origin.
		cfg := testConfig()
		cfg.Listen = []string{":4327"}

		client, _, _ := setupEmptyAuthTestServer(t, cfg, nil)

		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.Empty(t, resp.GetWorkerHubUrl())
		assert.Equal(t, "http://localhost:4327", resp.GetHttpUrl())
	})
}

// TestGetSystemInfo_EmailEnabled covers the email_enabled flag the
// frontend reads to decide whether to render the "Send email" button on
// the worker registration dialog. We mirror it directly off SMTPValue's
// own Enabled() so admins control it through the same SMTP block they
// configure for verification emails.
//
// Enabled() needs the host AND the from address, because the settings
// write path accepts a half-staged SMTP block on purpose: the dialog
// writes one field per row, so the host lands before the from address. A
// flag mirrored off the host alone would offer to send email through a
// relay with no envelope sender.
func TestGetSystemInfo_EmailEnabled(t *testing.T) {
	t.Parallel()

	t.Run("false when the SMTP block is empty", func(t *testing.T) {
		client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)
		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.False(t, resp.GetEmailEnabled())
	})

	t.Run("false when only the host is staged", func(t *testing.T) {
		client, _, _ := setupEmptyAuthTestServer(t, testConfig(), func(t *testing.T, set *settings.Manager) {
			t.Helper()
			require.NoError(t, set.Update(context.Background(), settings.KeySMTP,
				json.RawMessage(`{"host":"smtp.example.test"}`)))
		})
		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.False(t, resp.GetEmailEnabled(), "a relay with no from address cannot send")
	})

	t.Run("true when the host and the from address are both set", func(t *testing.T) {
		client, _, _ := setupEmptyAuthTestServer(t, testConfig(), seedSMTP)
		resp, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
		require.NoError(t, err)
		assert.True(t, resp.GetEmailEnabled())
	})
}

func TestSignUp_RejectsSoloAlways(t *testing.T) {
	t.Parallel()

	t.Run("setup mode", func(t *testing.T) {
		client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

		for _, input := range []string{"solo", "SOLO", "  solo  "} {
			_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
				Username:    input,
				Password:    "strongpass1",
				DisplayName: "First",
			})
			require.Errorf(t, err, "setup mode must reject %q", input)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		}
	})

	t.Run("public signup", func(t *testing.T) {
		client, _, _ := setupAuthTestServer(t, testConfig(), enableSignup)

		for _, input := range []string{"solo", "SOLO"} {
			_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
				Username:    input,
				Password:    "strongpass1",
				DisplayName: "Someone",
			})
			require.Errorf(t, err, "public signup must reject %q", input)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		}
	})
}

func TestSignUp_AllowsAdminInSetupMode(t *testing.T) {
	t.Parallel()

	client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	resp, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "admin",
		Password:    "strongpass1",
		DisplayName: "First Admin",
	})
	require.NoError(t, err)
	assert.Equal(t, "admin", resp.GetSessionReport().GetUser().GetUsername())
	assert.True(t, resp.GetSessionReport().GetUser().GetIsAdmin())
}

// The other half of the setup exemption, and the half that matters for
// safety: `admin` becomes claimable in setup mode, `solo` never does. The hub
// uses a user by that name as the synthetic local IPC identity if somebody
// opens the same data directory in solo mode.
func TestSignUp_RejectsSoloInSetupMode(t *testing.T) {
	t.Parallel()

	client, _, _ := setupEmptyAuthTestServer(t, testConfig(), nil)

	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    usernames.Solo,
		Password:    "strongpass1",
		DisplayName: "Not The Solo User",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "reserved username")
}

func TestSignUp_RejectsAdminInPublicSignup(t *testing.T) {
	t.Parallel()

	// A seeded user exists, so isSetupMode=false and the public reservation applies.
	client, _, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "admin",
		Password:    "strongpass1",
		DisplayName: "Squatter",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestSignUp_RequiresEmailWhenSMTPConfigured(t *testing.T) {
	t.Parallel()

	client, _, set := setupAuthTestServer(t, testConfig(), enableSignup)
	enableEmailVerification(t, set)

	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "noemail",
		Password:    "password123",
		DisplayName: "No Email",
		Email:       "",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "email is required")
}

func TestSignUp_SMTPOff_StoresUnverifiedEmail(t *testing.T) {
	t.Parallel()

	client, st, _ := setupAuthTestServer(t, testConfig(), enableSignup)

	callCtx, callInfo := connect.NewClientContext(context.Background())
	resp, err := client.SignUp(callCtx, &leapmuxv1.SignUpRequest{
		Username:    "smtpoff",
		Password:    "password123",
		DisplayName: "SMTP Off",
		Email:       "smtpoff@example.com",
	})
	require.NoError(t, err)
	assert.False(t, resp.GetSessionReport().GetEmailVerification().GetVerificationRequired())
	assert.NotEmpty(t, callInfo.ResponseHeader().Get("Set-Cookie"))

	user, err := st.Users().GetByUsername(context.Background(), "smtpoff")
	require.NoError(t, err)
	assert.Equal(t, "smtpoff@example.com", user.Email)
	assert.False(t, user.EmailVerified)
	assert.Empty(t, user.PendingEmail)
}

func TestLogin_ReturnsVerificationFlagsWhenVerificationRequired(t *testing.T) {
	t.Parallel()

	client, st, set := setupAuthTestServer(t, testConfig(), enableSignup)
	enableEmailVerification(t, set)

	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "gateduser",
		Password:    "password123",
		DisplayName: "Guarded",
		Email:       "gated@example.com",
	})
	require.NoError(t, err)

	user, err := st.Users().GetByUsername(context.Background(), "gateduser")
	require.NoError(t, err)
	assert.False(t, user.EmailVerified)

	loginResp, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Username: "gateduser",
		Password: "password123",
	})
	require.NoError(t, err)
	assert.True(t, loginResp.GetSessionReport().GetEmailVerification().GetVerificationRequired())
	// Signup already issued pending_email; login surfaces cooldown without resending.
	assert.False(t, loginResp.GetSessionReport().GetEmailVerification().GetVerificationEmailSent())
	require.NotNil(t, loginResp.GetSessionReport().GetEmailVerification().GetNextResendAvailableAt())
}

// A sign-in can mint the account's pending verification row: an account that
// signed up with an unverified address before SMTP was configured has none.
// The account that the sign-in reports must then hold the pending address,
// exactly as GetCurrentUser reports it.
func TestLogin_ReportsThePendingAddressItsVerificationMinted(t *testing.T) {
	t.Parallel()

	client, st, set := setupAuthTestServer(t, testConfig(), enableSignup)
	_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "lateverify",
		Password:    "password123",
		DisplayName: "Late Verify",
		Email:       "late@example.com",
	})
	require.NoError(t, err)
	before, err := st.Users().GetByUsername(context.Background(), "lateverify")
	require.NoError(t, err)
	require.Empty(t, before.PendingEmail, "precondition: the sign-up left no pending row")
	enableEmailVerification(t, set)

	loginCtx, loginInfo := connect.NewClientContext(context.Background())
	loginResp, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{Username: "lateverify", Password: "password123"})
	require.NoError(t, err)

	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie")))
	current, err := client.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)
	require.Equal(t, "late@example.com", current.GetSessionReport().GetUser().GetPendingEmail(),
		"precondition: the sign-in minted the pending row")
	assert.Equal(t, current.GetSessionReport().GetUser().GetPendingEmail(),
		loginResp.GetSessionReport().GetUser().GetPendingEmail(),
		"the sign-in reports the pending address that GetCurrentUser reports")
}

func TestFinishPasskeySignUp_FailClosedWhenVerificationEmailFails(t *testing.T) {
	t.Parallel()

	env := setupPasskeyAuthTestServer(t, func(t *testing.T, set *settings.Manager) {
		enableSignup(t, set)
		enableEmailVerification(t, set)
	}, &mailSenderDouble{err: errors.New("smtp down")})

	begin := beginPasskeySignUp(t, env.client, "pkfailclosed", "pkfailclosed@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)

	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	_, err = env.store.Users().GetByUsername(context.Background(), "pkfailclosed")
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestFinishPasskeyLogin_ReturnsVerificationFlagsWhenVerificationRequired(t *testing.T) {
	t.Parallel()

	env := setupPasskeyAuthTestServer(t, func(t *testing.T, set *settings.Manager) {
		enableSignup(t, set)
		enableEmailVerification(t, set)
	}, nil)

	begin := beginPasskeySignUp(t, env.client, "pkgated", "pkgated@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	signUpResp, err := finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.NoError(t, err)
	assert.True(t, signUpResp.GetSessionReport().GetEmailVerification().GetVerificationRequired())

	user, err := env.store.Users().GetByUsername(context.Background(), "pkgated")
	require.NoError(t, err)
	assert.False(t, user.EmailVerified)

	loginBegin := beginPasskeyLogin(t, env.client, "pkgated")
	assertionJSON, err := ceremony.assertionResponse(loginBegin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	loginResp, err := finishPasskeyLogin(t, env.client, loginBegin.GetChallenge().GetSessionId(), assertionJSON)
	require.NoError(t, err)
	assert.True(t, loginResp.GetSessionReport().GetEmailVerification().GetVerificationRequired())
	assert.False(t, loginResp.GetSessionReport().GetEmailVerification().GetVerificationEmailSent())
	require.NotNil(t, loginResp.GetSessionReport().GetEmailVerification().GetNextResendAvailableAt())
}

// The passkey twin of TestLogin_ReportsThePendingAddressItsVerificationMinted.
func TestFinishPasskeyLogin_ReportsThePendingAddressItsVerificationMinted(t *testing.T) {
	t.Parallel()

	var set *settings.Manager
	env := setupPasskeyAuthTestServer(t, func(t *testing.T, seeded *settings.Manager) {
		enableSignup(t, seeded)
		set = seeded
	}, nil)

	begin := beginPasskeySignUp(t, env.client, "pklate", "pklate@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.NoError(t, err)
	before, err := env.store.Users().GetByUsername(context.Background(), "pklate")
	require.NoError(t, err)
	require.Empty(t, before.PendingEmail, "precondition: the sign-up left no pending row")
	enableEmailVerification(t, set)

	loginBegin := beginPasskeyLogin(t, env.client, "pklate")
	assertionJSON, err := ceremony.assertionResponse(loginBegin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	loginResp, err := finishPasskeyLogin(t, env.client, loginBegin.GetChallenge().GetSessionId(), assertionJSON)
	require.NoError(t, err)

	// GetCurrentUser projects the stored row, so the row is what it reports.
	after, err := env.store.Users().GetByUsername(context.Background(), "pklate")
	require.NoError(t, err)
	require.Equal(t, "pklate@example.com", after.PendingEmail, "precondition: the sign-in minted the pending row")
	assert.Equal(t, after.PendingEmail, loginResp.GetSessionReport().GetUser().GetPendingEmail(),
		"the sign-in reports the pending address that GetCurrentUser reports")
}

func TestBeginPasskeySignUp_RequiresEmailWhenSMTPConfigured(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	set := servicetest.NewSettingsManager(t, st)
	enableSignup(t, set)
	enableEmailVerification(t, set)
	hubtestutil.CreateTestAdmin(t, st)

	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(sc.Stop)
	authSvc := newInitializedAuthService(t, service.AuthServiceDeps{SessionHasher: hubtestutil.TestSecretHasher(),
		Store:     st,
		Config:    testConfig(),
		Settings:  set,
		Lifecycle: auth.NewCredentialLifecycleEffects(sc, nil, nil),
		Mail:      mail.NewStubSender(),
		Renderer:  mail.Renderer{},
	})
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	req := &leapmuxv1.BeginPasskeySignUpRequest{
		Username:    "nopkemail",
		DisplayName: "No Email",
		Email:       "",
	}
	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Origin", "https://localhost")
	_, err := client.BeginPasskeySignUp(ctx, req)
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "email is required")
}

// The first administrator registers with a passkey, exactly as they can with
// a password. Signup stays DISABLED here (the default), which is the whole
// point of the setup exemption: the setting is an administrator's decision,
// and setup mode is the state in which no administrator exists to have made
// it.
func TestPasskeySignUp_SetupModeCreatesFirstAdmin(t *testing.T) {
	t.Parallel()

	env := setupEmptyPasskeyAuthTestServer(t, nil, nil)

	infoResp, err := env.client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	require.True(t, infoResp.GetSetupRequired())

	// `admin` is the conventional first-administrator name, and it is
	// squat-protected everywhere else. Claiming it here proves the setup
	// exemption reaches the passkey path's username rule too.
	begin := beginPasskeySignUp(t, env.client, usernames.Admin, "first@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)

	signUpResp, err := finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.NoError(t, err)
	assert.True(t, signUpResp.GetSessionReport().GetUser().GetIsAdmin())
	assert.Equal(t, int32(1), signUpResp.GetSessionReport().GetUser().GetPasskeyCount())
	assert.False(t, signUpResp.GetSessionReport().GetEmailVerification().GetVerificationRequired())

	dbUser, err := env.store.Users().GetByUsername(context.Background(), usernames.Admin)
	require.NoError(t, err)
	assert.True(t, dbUser.IsAdmin)
	// Nobody chose a password, so nothing may claim somebody did: the account
	// signs in with its passkey until the owner adds a password from
	// Preferences.
	assert.False(t, dbUser.FirstCredentialExempt)

	// Setup is over, so the hub withdraws /setup.
	infoResp, err = env.client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.False(t, infoResp.GetSetupRequired())

	// And the credential works: the account can sign back in with it.
	loginBegin := beginPasskeyLogin(t, env.client, usernames.Admin)
	assertionJSON, err := ceremony.assertionResponse(loginBegin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	loginResp, err := finishPasskeyLogin(t, env.client, loginBegin.GetChallenge().GetSessionId(), assertionJSON)
	require.NoError(t, err)
	assert.Equal(t, usernames.Admin, loginResp.GetSessionReport().GetUser().GetUsername())
	// The passkey sign-in reports the complete projection, as GetCurrentUser
	// does: the stored passkey count, and the five-minute window the sign-in
	// wrote.
	assert.Equal(t, int32(1), loginResp.GetSessionReport().GetUser().GetPasskeyCount())
	require.NotNil(t, loginResp.GetSessionReport().GetElevationExpiresAt(), "a sign-in that proved a factor reports the window it wrote")
	assert.WithinDuration(t, time.Now().Add(auth.FreshAuthenticationWindow), loginResp.GetSessionReport().GetElevationExpiresAt().AsTime(), time.Minute)
}

// An administrator never waits behind a pending verification row, so their
// address lands in the email column unverified -- the same outcome
// signUpSetupMode produces for a password sign-up, and the reason
// FinishPasskeySignUp reads the STORED code rather than its own pre-call
// intent.
func TestFinishPasskeySignUp_SetupModePromotesEmailPastVerification(t *testing.T) {
	t.Parallel()

	env := setupEmptyPasskeyAuthTestServer(t, enableEmailVerification, nil)

	begin := beginPasskeySignUp(t, env.client, "pksetupmail", "pksetupmail@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)

	signUpResp, err := finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.NoError(t, err)
	assert.False(t, signUpResp.GetSessionReport().GetEmailVerification().GetVerificationRequired())

	dbUser, err := env.store.Users().GetByUsername(context.Background(), "pksetupmail")
	require.NoError(t, err)
	assert.True(t, dbUser.IsAdmin)
	assert.Equal(t, "pksetupmail@example.com", dbUser.Email)
	assert.Empty(t, dbUser.PendingEmail)
	// Nobody confirmed the address, and the column records only what somebody
	// confirmed.
	assert.False(t, dbUser.EmailVerified)
}

// FinishPasskeySignUp re-reads setup mode rather than carries it over from
// Begin, and this is the window that makes the difference: a second operator
// wins the race to become the first administrator while the browser is still
// in the ceremony. The ceremony that started in setup mode must land under
// PUBLIC rules -- `admin` squat-protected, the signup setting binding -- or
// the race loser bypasses both.
// Signup ENABLED, so the reserved-name rule is the one under test rather than
// the signup setting: `admin` was claimable when the ceremony began and is
// squat-protected by the time it ends.
func TestFinishPasskeySignUp_SetupModeEndingMidCeremonyReservesAdmin(t *testing.T) {
	t.Parallel()

	env := setupEmptyPasskeyAuthTestServer(t, enableSignup, nil)

	begin := beginPasskeySignUp(t, env.client, usernames.Admin, "race@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)

	// The race: somebody else finishes setup first, under a different name so
	// the refusal below is the reserved rule rather than a name collision.
	_, winnerErr := env.client.SignUp(t.Context(), &leapmuxv1.SignUpRequest{Username: "winner", Password: "password123"})
	require.NoError(t, winnerErr)

	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "reserved username")

	_, err = env.store.Users().GetByUsername(context.Background(), usernames.Admin)
	assert.ErrorIs(t, err, store.ErrNotFound)
}

// And the setting itself, which is the ordinary deployment: signup stays off,
// so the ceremony that Begin admitted under the setup exemption is refused at
// Finish the moment an administrator exists to have made that decision.
func TestFinishPasskeySignUp_SetupModeEndingMidCeremonyHonorsSignupDisabled(t *testing.T) {
	t.Parallel()

	env := setupEmptyPasskeyAuthTestServer(t, nil, nil)

	begin := beginPasskeySignUp(t, env.client, "racer", "racer@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)

	_, winnerErr := env.client.SignUp(t.Context(), &leapmuxv1.SignUpRequest{Username: "winner", Password: "password123"})
	require.NoError(t, winnerErr)

	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "sign-up is disabled")

	_, err = env.store.Users().GetByUsername(context.Background(), "racer")
	assert.ErrorIs(t, err, store.ErrNotFound)
}

// `solo` carries a hazard that belongs to the DATABASE rather than to the
// flow that wrote the row: opening a non-solo data directory in solo mode
// gives local IPC the synthetic account. Setup mode exempts `admin` and
// nothing else.
func TestBeginPasskeySignUp_SetupModeStillRejectsSoloUsername(t *testing.T) {
	t.Parallel()

	env := setupEmptyPasskeyAuthTestServer(t, nil, nil)

	_, err := env.client.BeginPasskeySignUp(context.Background(), beginPasskeySignUpRequest(usernames.Solo, ""))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "reserved username")
}

// The polarity of the exemption, which a setup-mode-only test cannot pin: a
// hub that already has an account is public signup, and there `admin` stays
// squat-protected.
func TestBeginPasskeySignUp_PublicModeRejectsAdminUsername(t *testing.T) {
	t.Parallel()

	// Another administrator username leaves "admin" available, so the
	// reserved-name rule causes the refusal rather than an existing row.
	env := setupEmptyPasskeyAuthTestServer(t, enableSignup, nil)
	_, err := env.client.SignUp(t.Context(), &leapmuxv1.SignUpRequest{Username: "someone", Password: "password123"})
	require.NoError(t, err)

	_, err = env.client.BeginPasskeySignUp(context.Background(), beginPasskeySignUpRequest(usernames.Admin, ""))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "reserved username")
}

// Signup disabled is an administrator's decision, so it binds once one
// exists. Without this the setup exemption would read as "passkey sign-up is
// always open".
func TestBeginPasskeySignUp_PublicModeRefusesWhenSignupDisabled(t *testing.T) {
	t.Parallel()

	env := setupPasskeyAuthTestServer(t, nil, nil)

	_, err := env.client.BeginPasskeySignUp(context.Background(), beginPasskeySignUpRequest("latecomer", ""))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "sign-up is disabled")
}

func TestBeginPasskeyLogin_UnknownAndNoPasskeysShareError(t *testing.T) {
	t.Parallel()

	env := setupPasskeyAuthTestServer(t, enableSignup, nil)

	unknownReq := &leapmuxv1.BeginPasskeyLoginRequest{Username: "nobody"}
	_, errUnknown := env.client.BeginPasskeyLogin(passkeyCtx(context.Background()), unknownReq)
	require.Error(t, errUnknown)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(errUnknown))

	_, err := env.client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{
		Username:    "nopasskeys",
		Password:    "password123",
		DisplayName: "No Keys",
		Email:       "nopasskeys@example.com",
	})
	require.NoError(t, err)

	noneReq := &leapmuxv1.BeginPasskeyLoginRequest{Username: "nopasskeys"}
	_, errNone := env.client.BeginPasskeyLogin(passkeyCtx(context.Background()), noneReq)
	require.Error(t, errNone)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(errNone))
	assert.Equal(t, errUnknown.Error(), errNone.Error())
}

func TestFinishPasskeyLogin_FailedAssertionConsumesCeremony(t *testing.T) {
	t.Parallel()

	env := setupPasskeyAuthTestServer(t, enableSignup, nil)

	begin := beginPasskeySignUp(t, env.client, "pkburn", "pkburn@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.NoError(t, err)

	loginBegin := beginPasskeyLogin(t, env.client, "pkburn")
	_, err = finishPasskeyLogin(t, env.client, loginBegin.GetChallenge().GetSessionId(), "not-a-credential")
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	assertionJSON, err := ceremony.assertionResponse(loginBegin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	_, err = finishPasskeyLogin(t, env.client, loginBegin.GetChallenge().GetSessionId(), assertionJSON)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "failed Finish must consume the ceremony")
}

// TestAuthService_GetCurrentUser_MarksADisabledLinkedProvider pins BOTH
// halves of the disabled-provider rule, which one flag cannot carry.
//
// The link survives an administrator disabling the provider, and nothing
// behind it works: both OAuth legs answer 403 "provider disabled" from
// loadEnabledProvider. So it must not be offered as a step-up option -- for
// an OAuth-only account that is the one option it has, so that account has no
// way to verify at all.
//
// It must still be REPORTED, though, and omitting it was the defect that
// hiding it introduced: this list is the only feed for the Linked Accounts
// section, so an omitted link left the owner unable to detach it while
// UnlinkOAuthProvider's own last-login-method guard still counted the row.
// The flag says which, and the verification screen filters on it.
func TestAuthService_GetCurrentUser_MarksADisabledLinkedProvider(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, st, _ := setupAuthTestServer(t, testConfig(), nil)

	loginCtx, loginInfo := connect.NewClientContext(ctx)
	loginResp, err := client.Login(loginCtx, &leapmuxv1.LoginRequest{
		Username: "admin", Password: "admin123",
	})
	require.NoError(t, err)
	userID := loginResp.GetSessionReport().GetUser().GetId()

	for _, p := range []struct {
		id      string
		enabled bool
	}{
		{"live", true},
		{"dead", false},
	} {
		require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
			ID: p.id, ProviderType: huboauth.ProviderTypeOIDC, Name: p.id, ClientID: "cid",
			ClientSecret: []byte("secret"), Enabled: p.enabled,
		}))
		require.NoError(t, st.OAuthUserLinks().Create(ctx, store.CreateOAuthUserLinkParams{
			UserID: userid.MustNew(userID), ProviderID: p.id, ProviderSubject: "sub-" + p.id,
		}))
	}

	req := &leapmuxv1.GetCurrentUserRequest{}
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+sessionFromCookie(t, loginInfo.ResponseHeader().Get("Set-Cookie")))
	resp, err := client.GetCurrentUser(ctx, req)
	require.NoError(t, err)

	enabledByID := map[string]bool{}
	for _, p := range resp.GetSessionReport().GetUser().GetOauthProviders() {
		enabledByID[p.GetId()] = p.GetEnabled()
	}
	assert.Equal(t, map[string]bool{"live": true, "dead": false}, enabledByID,
		"both links stay detachable, and the flag is what stops the disabled one being offered")
}

// TestEmailVerificationRule_MistypedAddressRecoversThroughElevation is the
// whole recovery path for the account shape that used to have no way out.
//
// The unverified allowlist must be CLOSED under the preconditions of its own
// members. RequestEmailChange was on it, and the address is a recovery
// identity, so the handler demands an elevated credential -- and the three
// elevation procedures were NOT on the allowlist. A user who mistyped their
// address at sign-up was therefore refused the change AND refused the
// elevation that change needs, so the account stayed unusable until an
// administrator repaired it.
//
// The three verify a factor rather than spend one, so admitting them before
// verification widens nothing. This walks the whole route, because each rung
// refuses for a different reason and only the last one proves the route is
// open end to end.
func TestEmailVerificationRule_MistypedAddressRecoversThroughElevation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	userClient, _, st := setupEmailVerificationTestServer(t, true)

	// The account the mistyped address produced: unverified, on a hub that
	// requires verification, with mail going to an address nobody holds.
	userID := id.Generate()
	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID:                    userID,
		Username:              "mistyped",
		PasswordHash:          hash,
		DisplayName:           "Mistyped",
		Email:                 "mistpyed@example.com",
		FirstCredentialExempt: true,
	}))
	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "mistyped", "testpass", auth.DefaultSessionDuration)

	// Rung one: the email gate admits the change, and the elevation gate
	// refuses it. The refusal must be the one a step-up prompt can clear --
	// PermissionDenied here would mean the allowlist dropped the procedure.
	callCtx, callInfo := connect.NewClientContext(ctx)
	_, err = userClient.RequestEmailChange(authedReq(callCtx, &leapmuxv1.RequestEmailChangeRequest{
		NewEmail: "mistyped@example.com",
	}, session.Token))
	require.Error(t, err)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err),
		"an unverified account must reach the elevation gate, not the email gate")
	assert.Equal(t, "1", callInfo.ResponseHeader().Get(service.ElevationRequiredHeader))

	// Rung two: the elevation itself. This is the procedure the allowlist
	// used to refuse, and its refusal was PermissionDenied from the email
	// gate -- a remedy the user could not act on.
	_, err = userClient.ElevateSession(authedReq(ctx, &leapmuxv1.ElevateSessionRequest{
		CurrentPassword: "testpass",
	}, session.Token))
	require.NoError(t, err, "an unverified user must be able to prove the factor their remedy needs")

	// Rung three: the change lands. The corrected address goes to
	// pending_email, because the hub verifies it before it becomes the
	// account's own.
	_, err = userClient.RequestEmailChange(authedReq(ctx, &leapmuxv1.RequestEmailChangeRequest{
		NewEmail: "mistyped@example.com",
	}, session.Token))
	require.NoError(t, err)

	user, err := st.Users().GetByID(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, "mistyped@example.com", user.PendingEmail,
		"the corrected address must be waiting for its confirmation")
}

func TestAuthService_LogoutRequiresTheVictimsSessionSecret(t *testing.T) {
	t.Parallel()
	client, st, _ := setupAuthTestServer(t, testConfig(), nil)
	ctx, info := connect.NewClientContext(t.Context())
	_, err := client.Login(ctx, &leapmuxv1.LoginRequest{Username: "admin", Password: "admin123"})
	require.NoError(t, err)
	token := sessionFromCookie(t, info.ResponseHeader().Get("Set-Cookie"))
	sessionID, secret, ok := auth.ParseSessionToken(token)
	require.True(t, ok)
	prefix := "A"
	if secret[0] == 'A' {
		prefix = "B"
	}
	for _, invalid := range []string{sessionID, auth.FormatSessionToken(sessionID, prefix+secret[1:])} {
		_, err := client.Logout(authedReq(t.Context(), &leapmuxv1.LogoutRequest{}, invalid))
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
		_, err = auth.ValidateToken(t.Context(), st, hubtestutil.TestSecretHasher(), token)
		require.NoError(t, err, "a refused logout must keep the victim's session")
	}
	_, err = client.Logout(authedReq(t.Context(), &leapmuxv1.LogoutRequest{}, token))
	require.NoError(t, err)
	_, err = st.Sessions().GetByID(t.Context(), sessionID, time.Now().UTC())
	assert.ErrorIs(t, err, store.ErrNotFound)
}

// setupStateAuthEnv keeps the store, settings and encryption key shared while
// newClient creates a separate AuthService instance for restart comparisons.
type setupStateAuthEnv struct {
	store            store.Store
	settings         *settings.Manager
	webauthnSessions *hubwebauthn.SessionStore
	client           authTestClient
}

func newSetupStateAuthEnv(t *testing.T, st store.Store, signupEnabled bool) *setupStateAuthEnv {
	t.Helper()
	set := servicetest.NewSettingsManager(t, st)
	require.NoError(t, settings.KeyPublicURL.Set(context.Background(), set, passkeyTestOrigin))
	require.NoError(t, settings.KeySignupEnabled.Set(context.Background(), set, signupEnabled))
	env := &setupStateAuthEnv{store: st, settings: set, webauthnSessions: hubwebauthn.NewSessionStore()}
	env.client = env.newClient(t)
	return env
}

func (e *setupStateAuthEnv) newClient(t *testing.T) authTestClient {
	t.Helper()
	client, err := e.newClientWithInitialization(t)
	require.NoError(t, err)
	return client
}

func (e *setupStateAuthEnv) newClientWithInitialization(t *testing.T) (authTestClient, error) {
	t.Helper()
	interceptor, contexts := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher: hubtestutil.TestSecretHasher(), Store: e.store,
	})
	t.Cleanup(contexts.Stop)
	deps := servicetest.AuthServiceDeps(e.store, testConfig(), e.settings,
		auth.NewCredentialLifecycleEffects(contexts, nil, nil))
	deps.WebAuthnSessions = e.webauthnSessions
	authSvc := service.NewAuthService(deps)
	initializationErr := authSvc.InitializeAccountState(t.Context())
	server := connect.NewServer(interceptor)
	registerAuthAndSystem(server, authSvc, e.settings)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	return newAuthTestClient(httpServer.Client(), httpServer.URL), initializationErr
}

func requireSetupState(t *testing.T, client authTestClient, setupRequired, signupEnabled bool) {
	t.Helper()
	info, err := client.GetSystemInfo(passkeyCtx(context.Background()), &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.Equal(t, setupRequired, info.GetSetupRequired())
	assert.Equal(t, signupEnabled, info.GetSignupEnabled())
	assert.True(t, info.GetPasskeyEnabled(), "the shared fixture must support real passkey ceremonies")
}

func refuseFinalAdministratorDeletion(t *testing.T, admin *adminUserEnv) {
	t.Helper()
	ctx := context.Background()
	count, err := admin.st.Users().Count(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	_, err = admin.client.DeleteUser(authedReq(ctx, &leapmuxv1.DeleteUserRequest{
		User: service.SelectUserByID(admin.adminID), Force: true,
	}, admin.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	remaining, err := admin.st.Users().GetByID(ctx, admin.adminID)
	require.NoError(t, err)
	assert.True(t, remaining.IsAdmin)
}

func TestSetupState_LastAdministratorRefusalMatchesFreshService(t *testing.T) {
	t.Parallel()
	for _, signupEnabled := range []bool{false, true} {
		for _, serviceInstance := range []string{"running", "fresh"} {
			for _, signupMethod := range []string{"password", "passkey"} {
				t.Run(fmt.Sprintf("signup_enabled=%t/%s/%s", signupEnabled, serviceInstance, signupMethod), func(t *testing.T) {
					admin := setupAdminUserTest(t)
					env := newSetupStateAuthEnv(t, admin.st, signupEnabled)
					requireSetupState(t, env.client, false, signupEnabled)
					refuseFinalAdministratorDeletion(t, admin)
					fresh := env.newClient(t)
					requireSetupState(t, env.client, false, signupEnabled)
					requireSetupState(t, fresh, false, signupEnabled)
					client := env.client
					if serviceInstance == "fresh" {
						client = fresh
					}
					var report *leapmuxv1.SessionReport
					if signupMethod == "password" {
						response, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{Username: "ordinary", Password: "ordinary-password"})
						if !signupEnabled {
							require.Error(t, err)
							assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
							return
						}
						require.NoError(t, err)
						report = response.GetSessionReport()
					} else {
						begin, err := client.BeginPasskeySignUp(passkeyCtx(context.Background()), beginPasskeySignUpRequest("ordinarykey", "ordinarykey@example.test"))
						if !signupEnabled {
							require.Error(t, err)
							assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
							return
						}
						require.NoError(t, err)
						ceremony := newPasskeyCeremony()
						credential, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
						require.NoError(t, err)
						response, err := finishPasskeySignUp(t, client, begin.GetChallenge().GetSessionId(), credential)
						require.NoError(t, err)
						report = response.GetSessionReport()
						assert.Equal(t, int32(1), report.GetUser().GetPasskeyCount())
					}
					require.NotNil(t, report.GetUser())
					assert.False(t, report.GetUser().GetIsAdmin(), "a refused deletion cannot reopen setup")
					count, err := admin.st.Users().Count(context.Background())
					require.NoError(t, err)
					assert.EqualValues(t, 2, count)
					remaining, err := admin.st.Users().GetByID(context.Background(), admin.adminID)
					require.NoError(t, err)
					assert.True(t, remaining.IsAdmin)
					requireSetupState(t, env.client, false, signupEnabled)
					requireSetupState(t, fresh, false, signupEnabled)
				})
			}
		}
	}
}

func TestSetupState_NonFinalDeletionKeepsSetupClosed(t *testing.T) {
	t.Parallel()

	for _, signupEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("signup_enabled=%t", signupEnabled), func(t *testing.T) {
			ctx := context.Background()
			admin := setupAdminUserTest(t)
			env := newSetupStateAuthEnv(t, admin.st, signupEnabled)
			created, err := admin.client.CreateUser(authedReq(ctx, &leapmuxv1.CreateUserRequest{
				Username: "secondary", Password: "secondary-password",
			}, admin.token))
			require.NoError(t, err)
			require.NotNil(t, created.GetUser())
			requireSetupState(t, env.client, false, signupEnabled)
			_, err = admin.client.DeleteUser(authedReq(ctx, &leapmuxv1.DeleteUserRequest{
				User: service.SelectUserByID(created.GetUser().GetId()),
			}, admin.token))
			require.NoError(t, err)
			count, err := admin.st.Users().Count(ctx)
			require.NoError(t, err)
			require.Equal(t, int64(1), count)
			remaining, err := admin.st.Users().GetByID(ctx, admin.adminID)
			require.NoError(t, err)
			require.True(t, remaining.IsAdmin)
			requireSetupState(t, env.client, false, signupEnabled)
			requireSetupState(t, env.newClient(t), false, signupEnabled)

			resp, err := env.client.SignUp(ctx, &leapmuxv1.SignUpRequest{
				Username: "ordinary", Password: "ordinary-password",
			})
			if !signupEnabled {
				require.Error(t, err)
				assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
				_, err = env.client.BeginPasskeySignUp(passkeyCtx(ctx), beginPasskeySignUpRequest("ordinarykey", ""))
				require.Error(t, err)
				assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
				return
			}
			require.NoError(t, err)
			require.NotNil(t, resp.GetSessionReport().GetUser())
			assert.False(t, resp.GetSessionReport().GetUser().GetIsAdmin())
			stored, err := admin.st.Users().GetByID(ctx, resp.GetSessionReport().GetUser().GetId())
			require.NoError(t, err)
			assert.False(t, stored.IsAdmin)
		})
	}
}

func TestFinishPasskeySignUp_RefusedDeletionCannotReopenSetupDuringCeremony(t *testing.T) {
	t.Parallel()
	admin := setupAdminUserTest(t)
	env := newSetupStateAuthEnv(t, admin.st, true)
	requireSetupState(t, env.client, false, true)
	begin := beginPasskeySignUp(t, env.client, "ceremonyordinary", "ceremony@example.test")
	ceremony := newPasskeyCeremony()
	credential, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	require.NoError(t, settings.KeySignupEnabled.Set(context.Background(), env.settings, false))
	refuseFinalAdministratorDeletion(t, admin)
	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credential)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = admin.st.Users().GetByUsername(context.Background(), "ceremonyordinary")
	require.ErrorIs(t, err, store.ErrNotFound)
	requireSetupState(t, env.client, false, false)
}

type setupStateHasAnyFault struct {
	store.UserStore
	fail  atomic.Bool
	calls atomic.Int64
}

func (s *setupStateHasAnyFault) HasAny(ctx context.Context) (bool, error) {
	s.calls.Add(1)
	if s.fail.Load() {
		return false, errors.New("forced live-user lookup failure")
	}
	return s.UserStore.HasAny(ctx)
}

type setupStateFaultStore struct {
	store.Store
	users *setupStateHasAnyFault
}

func (s setupStateFaultStore) Users() store.UserStore { return s.users }

func TestSetupState_ReadFailureBeforeInitializationFailsClosed(t *testing.T) {
	t.Parallel()
	testSetupStatePresenceReadFault(t, false)
}

func TestSetupState_PopulatedRuntimeDoesNotReadPresenceAgain(t *testing.T) {
	t.Parallel()
	testSetupStatePresenceReadFault(t, true)
}

func testSetupStatePresenceReadFault(t *testing.T, populatedRuntime bool) {
	t.Helper()
	admin := setupAdminUserTest(t)
	users := &setupStateHasAnyFault{UserStore: admin.st.Users()}
	env := newSetupStateAuthEnv(t, setupStateFaultStore{Store: admin.st, users: users}, false)
	requireSetupState(t, env.client, false, false)
	require.NoError(t, settings.KeySignupEnabled.Set(context.Background(), env.settings, true))
	begin := beginPasskeySignUp(t, env.client, "blockedfinish", "blockedfinish@example.test")
	ceremony := newPasskeyCeremony()
	credential, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	require.NoError(t, settings.KeySignupEnabled.Set(context.Background(), env.settings, false))
	before := users.calls.Load()
	require.Positive(t, before)
	users.fail.Store(true)
	for _, scenario := range []struct {
		name string
		call func(authTestClient) error
	}{
		{"system info", func(client authTestClient) error {
			_, err := client.GetSystemInfo(context.Background(), &leapmuxv1.GetSystemInfoRequest{})
			return err
		}},
		{"password signup", func(client authTestClient) error {
			_, err := client.SignUp(context.Background(), &leapmuxv1.SignUpRequest{Username: "blockedpassword", Password: "blocked-password"})
			return err
		}},
		{"passkey signup", func(client authTestClient) error {
			_, err := client.BeginPasskeySignUp(passkeyCtx(context.Background()), beginPasskeySignUpRequest("blockedpasskey", ""))
			return err
		}},
		{"passkey signup finish", func(client authTestClient) error {
			_, err := finishPasskeySignUp(t, client, begin.GetChallenge().GetSessionId(), credential)
			return err
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			client := env.client
			if !populatedRuntime {
				var initializationErr error
				client, initializationErr = env.newClientWithInitialization(t)
				require.ErrorContains(t, initializationErr, "forced live-user lookup failure")
			}
			err := scenario.call(client)
			if populatedRuntime && scenario.name == "system info" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			expected := connect.CodeInternal
			if populatedRuntime {
				expected = connect.CodeFailedPrecondition
			}
			assert.Equal(t, expected, connect.CodeOf(err))
		})
	}
	expectedReads := before
	if !populatedRuntime {
		expectedReads += 4
	}
	assert.Equal(t, expectedReads, users.calls.Load())
	count, err := admin.st.Users().Count(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)
}

// The guard of an unowned Hub must learn that the state is unreadable. An answer in
// place of the error would admit a web page, or refuse the owner.
func TestHubClaimed_ReturnsTheErrorOfAnUnreadableState(t *testing.T) {
	t.Parallel()
	for name, solo := range map[string]bool{"multi-user": false, "solo": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := hubtestutil.OpenTestStore(t)
			deps := servicetest.AuthServiceDeps(st, &config.Config{SoloMode: solo}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(nil, nil, nil))
			deps.SoloGate = auth.NewSoloGate(solo, st)
			svc := newInitializedAuthService(t, deps)
			claimed, err := svc.HubClaimed(t.Context())
			require.NoError(t, err)
			require.False(t, claimed)

			require.NoError(t, st.Close())
			_, err = svc.HubClaimed(t.Context())
			assert.Error(t, err)
		})
	}
}
