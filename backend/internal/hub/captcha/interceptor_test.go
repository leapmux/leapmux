package captcha

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	utiltest "github.com/leapmux/leapmux/internal/util/testutil"
)

// mountUnary registers one stub procedure behind the interceptor on server:
// the handler answers an empty response and flips the flag it returns, so a
// test proves a request reached (or never reached) the handler. Taking the
// server lets a harness register several procedures before one Mount, each
// with its own flag.
func mountUnary[Req any, Resp any](server *connect.Server, procedure string) *bool {
	called := false
	server.Register(connect.Method{
		Spec: connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: procedure},
		Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
			var req Req
			if err := stream.Receive(&req); err != nil {
				return err
			}
			called = true
			return stream.Send(new(Resp))
		},
	})
	return &called
}

// newLoginServer wires a one-procedure Login handler behind the interceptors,
// so requests reach it with a fully populated Spec exactly as the hub's mux
// would populate it. The flag reports whether the protected handler ran.
func newLoginServer(t *testing.T, interceptors ...connect.ServerInterceptor) (*httptest.Server, *bool) {
	t.Helper()
	connectServer := connect.NewServer(interceptors...)
	called := mountUnary[leapmuxv1.LoginRequest, leapmuxv1.LoginResponse](connectServer, leapmuxv1connect.AuthServiceLoginProcedure)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, called
}

// newLoginClient returns a client of the server that newLoginServer builds.
func newLoginClient(t *testing.T, ic connect.ServerInterceptor) (leapmuxv1connect.AuthServiceClient, *bool) {
	t.Helper()
	server, called := newLoginServer(t, ic)
	return leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), called
}

func freshVerifiedPayload(t *testing.T, e *testEnv) string {
	t.Helper()
	applyTestAltchaSettings(t, e, cheapAltchaSettings)
	challengeJSON, err := e.m.AltchaChallengeJSON(context.Background())
	require.NoError(t, err)
	return solveChallenge(t, challengeJSON)
}

// disableSelected flips the verification switch off, the way `captcha
// disable` does.
func disableSelected(t *testing.T, e *testEnv) {
	t.Helper()
	require.NoError(t, e.m.EnsureProvisioned(context.Background()))
	require.NoError(t, CaptchaEnabledKey.Set(context.Background(), e.set, false))
}

// TestInterceptorPassesProcedureAction pins the procedure-to-action
// mapping: the stub answers success only for the login action, so a Login
// that passes verification proves the interceptor asked for "login".
func TestInterceptorPassesProcedureAction(t *testing.T) {
	stub := newSiteverifyStub(t)
	stub.body = `{"success":true,"action":"login"}`
	e := newTestManager(t, false, WithTurnstileEndpoint(stub.server.URL))
	activateExternal(t, e, ProviderTurnstile, `{"site_key":"1x00000000000000000000AA"}`, "secret-key")
	client, called := newLoginClient(t, NewInterceptor(e.m))

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: "token"},
	})
	require.NoError(t, err)
	assert.True(t, *called)
}

func TestInterceptorVerificationPrecedesRateLimitAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finishVerification := func() { releaseOnce.Do(func() { close(release) }) }
	verification := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("response") == "slow" {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"success":false}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"action":"login"}`))
	}))
	t.Cleanup(verification.Close)
	t.Cleanup(finishVerification)
	e := newTestManager(t, false, WithTurnstileEndpoint(verification.URL))
	activateExternal(t, e, ProviderTurnstile, `{"site_key":"site-key"}`, "secret-key")
	rateSettings := settings.NewManager(e.st, ratelimit.SettingsDescriptors())
	require.NoError(t, rateSettings.Load(ctx))
	key, ok := ratelimit.LimitKey(ratelimit.OpLoginAnonymous)
	require.True(t, ok)
	require.NoError(t, key.Set(ctx, rateSettings, ratelimit.LimitValue{Enabled: true, MaxAttempts: 1, WindowSeconds: 900}))
	limiter := ratelimit.NewInterceptor(ratelimit.NewManager(rateSettings))
	client, called := newLoginClient(t, func(next connect.ServerFunc) connect.ServerFunc {
		return NewInterceptor(e.m)(limiter(next))
	})
	done := make(chan error, 1)
	go func() {
		_, err := client.Login(ctx, &leapmuxv1.LoginRequest{Captcha: &leapmuxv1.CaptchaProof{Payload: "slow"}})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := client.Login(ctx, &leapmuxv1.LoginRequest{Captcha: &leapmuxv1.CaptchaProof{Payload: "valid"}})
	assert.NoError(t, err, "pending verification must not occupy the login allowance")
	assert.True(t, *called)
	select {
	case err := <-done:
		t.Fatalf("the first verification ended before its release: %v", err)
	default:
	}
	finishVerification()
	select {
	case err := <-done:
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestInterceptorAllowsVerifiedSubmission(t *testing.T) {
	e := newTestManager(t, false)
	payload := freshVerifiedPayload(t, e)
	client, called := newLoginClient(t, NewInterceptor(e.m))

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Username: "user",
		Password: "pass",
		Captcha:  &leapmuxv1.CaptchaProof{Payload: payload},
	})
	require.NoError(t, err)
	assert.True(t, *called)
}

func TestInterceptorDeniesMissingOrInvalidPayload(t *testing.T) {
	e := newTestManager(t, false)
	freshVerifiedPayload(t, e) // configure + provision
	client, called := newLoginClient(t, NewInterceptor(e.m))

	for _, payload := range []string{"", "garbage"} {
		_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
			Captcha: &leapmuxv1.CaptchaProof{Payload: payload},
		})
		require.Error(t, err, "payload %q", payload)
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	}
	// A request that carries no proof at all reads as an empty payload, so
	// it is denied exactly like one.
	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{})
	require.Error(t, err, "an absent proof")
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.False(t, *called)
}

func TestInterceptorDeniesHoneypotUniformly(t *testing.T) {
	e := newTestManager(t, false)
	payload := freshVerifiedPayload(t, e)
	client, called := newLoginClient(t, NewInterceptor(e.m))

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: payload, Honeypot: "http://spam.example"},
	})
	require.Error(t, err)
	// Same code and message as a captcha failure: no oracle for which
	// check tripped. (ErrorIs cannot be used across the wire — the client
	// rebuilds the error from code + message.)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Contains(t, err.Error(), ErrVerificationFailed.Error())
	assert.False(t, *called)
}

func TestInterceptorDeniesReplay(t *testing.T) {
	e := newTestManager(t, false)
	payload := freshVerifiedPayload(t, e)
	client, _ := newLoginClient(t, NewInterceptor(e.m))

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: payload},
	})
	require.NoError(t, err)

	_, err = client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: payload},
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	// The denial is uniform, so a client cannot tell a replay from a failure.
	assert.Contains(t, err.Error(), ErrVerificationFailed.Error())
}

func TestInterceptorPassesThroughWhenDisabled(t *testing.T) {
	e := newTestManager(t, false)
	disableSelected(t, e)
	client, called := newLoginClient(t, NewInterceptor(e.m))
	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{})
	require.NoError(t, err)
	assert.True(t, *called)

	solo := newTestManager(t, true)
	soloClient, soloCalled := newLoginClient(t, NewInterceptor(solo.m))
	_, err = soloClient.Login(context.Background(), &leapmuxv1.LoginRequest{})
	require.NoError(t, err)
	assert.True(t, *soloCalled)
}

// TestInterceptorIgnoresOriginForTheSecureContextGate is the security
// half of the secure-context rule, and the reason the gate stopped reading
// the request.
//
// The gate used to take its answer from the Origin header, so any caller
// could send "Origin: http://a" and switch ALTCHA off for its own request
// -- in front of Login, RequestAccountRecovery and both passkey Begin
// procedures, which have no other automation control. The hub now decides
// from its own configuration, so a forged header changes nothing.
func TestInterceptorIgnoresOriginForTheSecureContextGate(t *testing.T) {
	// A published HTTPS hub: ALTCHA is enforced here, and no header may
	// say otherwise.
	e := newTestManagerPublishedAt(t, testPublicURL, false)
	freshVerifiedPayload(t, e) // provision + cheap settings; settings stay enabled
	client, called := newLoginClient(t, NewInterceptor(e.m))

	for _, origin := range []string{
		"http://a",
		"http://192.168.1.5:8080",
		"http://evil.test",
		"null",
	} {
		*called = false
		ctx, info := connect.NewClientContext(context.Background())
		info.RequestHeader().Set("Origin", origin)
		// Referer is the other half of the old header pair, so forge both.
		info.RequestHeader().Set("Referer", "http://192.168.1.5:8080/login")
		_, err := client.Login(ctx, &leapmuxv1.LoginRequest{})
		require.Errorf(t, err, "Origin %q must not disable the captcha", origin)
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		assert.Falsef(t, *called,
			"Origin %q reached the Argon2 handler with no captcha token", origin)
	}

	// A real token still passes, so the check refuses the forgery rather
	// than refusing everything.
	*called = false
	payload := freshVerifiedPayload(t, e)
	okCtx, okInfo := connect.NewClientContext(context.Background())
	okInfo.RequestHeader().Set("Origin", "http://a")
	_, err := client.Login(okCtx, &leapmuxv1.LoginRequest{Captcha: &leapmuxv1.CaptchaProof{Payload: payload}})
	require.NoError(t, err)
	assert.True(t, *called)
}

// TestInterceptorStandsDownWhenTheHubCannotServeASecureContext pins the
// usability half: on a hub that cannot offer a solvable ALTCHA challenge,
// a payload-less Login passes. The honeypot keeps running either way.
func TestInterceptorStandsDownWhenTheHubCannotServeASecureContext(t *testing.T) {
	e := newTestManagerPublishedAt(t, "http://192.168.1.5:8080", false)
	// Provision the ALTCHA row and its cheap tuning WITHOUT minting a
	// challenge: this hub stands ALTCHA down, so AltchaChallengeJSON
	// correctly returns nothing and there is no challenge to solve.
	applyTestAltchaSettings(t, e, cheapAltchaSettings)
	client, called := newLoginClient(t, NewInterceptor(e.m))

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{})
	require.NoError(t, err)
	assert.True(t, *called)
	assert.True(t, CaptchaEnabledKey.Of(e.set.Snapshot(context.Background())),
		"the interceptor must not persist captcha.enabled=false")

	*called = false
	honeypotReq := &leapmuxv1.LoginRequest{Captcha: &leapmuxv1.CaptchaProof{Honeypot: "http://spam.example"}}
	_, err = client.Login(context.Background(), honeypotReq)
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.False(t, *called)
}

// TestInterceptorHoneypotRunsWhileCaptchaDisabled pins the always-on
// honeypot: it must keep catching naive bots after `captcha disable`,
// with the same uniform denial as a captcha failure.
func TestInterceptorHoneypotRunsWhileCaptchaDisabled(t *testing.T) {
	e := newTestManager(t, false)
	disableSelected(t, e)
	client, called := newLoginClient(t, NewInterceptor(e.m))

	_, err := client.Login(context.Background(), &leapmuxv1.LoginRequest{
		Captcha: &leapmuxv1.CaptchaProof{Honeypot: "http://spam.example"},
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Contains(t, err.Error(), ErrVerificationFailed.Error())
	assert.False(t, *called)
}

func TestInterceptorIgnoresUnprotectedProcedures(t *testing.T) {
	e := newTestManager(t, false)
	freshVerifiedPayload(t, e)

	// Logout carries neither captcha field; routed through the same
	// interceptor it must reach its handler unconditionally.
	connectServer := connect.NewServer(NewInterceptor(e.m))
	logoutCalled := mountUnary[leapmuxv1.LogoutRequest, leapmuxv1.LogoutResponse](connectServer, leapmuxv1connect.AuthServiceLogoutProcedure)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	_, err := client.Logout(context.Background(), &leapmuxv1.LogoutRequest{})
	require.NoError(t, err)
	assert.True(t, *logoutCalled)
}

// newVerificationClient wires the two captcha-protected UserService
// procedures behind the captcha interceptor, the way newLoginClient wires
// Login. These are the first AUTHENTICATED procedures in
// protectedProcedures, and this harness proves the map entries bite on the
// real procedure paths rather than only in the classification test.
func newVerificationClient(t *testing.T, ic connect.ServerInterceptor) (leapmuxv1connect.UserServiceClient, *bool, *bool) {
	t.Helper()
	connectServer := connect.NewServer(ic)
	verifyCalled := mountUnary[leapmuxv1.VerifyEmailRequest, leapmuxv1.VerifyEmailResponse](connectServer, leapmuxv1connect.UserServiceVerifyEmailProcedure)
	resendCalled := mountUnary[leapmuxv1.ResendVerificationEmailRequest, leapmuxv1.ResendVerificationEmailResponse](connectServer, leapmuxv1connect.UserServiceResendVerificationEmailProcedure)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), verifyCalled, resendCalled
}

// TestInterceptorProtectsTheVerificationProcedures pins the enforcement
// itself: both authenticated procedures deny without a solved payload and
// admit with one, exactly like the anonymous ones.
func TestInterceptorProtectsTheVerificationProcedures(t *testing.T) {
	e := newTestManager(t, false)
	payload := freshVerifiedPayload(t, e)
	client, verifyCalled, resendCalled := newVerificationClient(t, NewInterceptor(e.m))

	_, err := client.VerifyEmail(context.Background(), &leapmuxv1.VerifyEmailRequest{
		VerificationToken: "AB2CDE",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.False(t, *verifyCalled, "a payload-less verify must never reach the handler")

	_, err = client.VerifyEmail(context.Background(), &leapmuxv1.VerifyEmailRequest{
		VerificationToken: "AB2CDE",
		Captcha:           &leapmuxv1.CaptchaProof{Payload: payload},
	})
	require.NoError(t, err)
	assert.True(t, *verifyCalled)

	// ALTCHA rejects salt reuse, so solve a fresh challenge for the
	// resend path.
	secondPayload := freshVerifiedPayload(t, e)
	_, err = client.ResendVerificationEmail(context.Background(), &leapmuxv1.ResendVerificationEmailRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.False(t, *resendCalled, "a payload-less resend must never reach the handler")

	_, err = client.ResendVerificationEmail(context.Background(), &leapmuxv1.ResendVerificationEmailRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: secondPayload},
	})
	require.NoError(t, err)
	assert.True(t, *resendCalled)
}

// TestInterceptorPassesVerificationProcedureActions pins the ACTION each
// procedure verifies under: the Turnstile stub answers success only for the
// action named in its body, so the passing call proves the interceptor used
// that action, and the mismatching one proves the comparison is enforced.
func TestInterceptorPassesVerificationProcedureActions(t *testing.T) {
	stub := newSiteverifyStub(t)
	e := newTestManager(t, false, WithTurnstileEndpoint(stub.server.URL))
	activateExternal(t, e, ProviderTurnstile, `{"site_key":"1x00000000000000000000AA"}`, "secret-key")
	client, verifyCalled, resendCalled := newVerificationClient(t, NewInterceptor(e.m))

	stub.body = `{"success":true,"action":"login"}`
	_, err := client.VerifyEmail(context.Background(), &leapmuxv1.VerifyEmailRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: "token"},
	})
	require.Error(t, err, "a token minted under a different action must be refused")
	assert.False(t, *verifyCalled)

	stub.body = `{"success":true,"action":"verify_email"}`
	_, err = client.VerifyEmail(context.Background(), &leapmuxv1.VerifyEmailRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: "token"},
	})
	require.NoError(t, err)
	assert.True(t, *verifyCalled)

	stub.body = `{"success":true,"action":"resend_verification"}`
	_, err = client.ResendVerificationEmail(context.Background(), &leapmuxv1.ResendVerificationEmailRequest{
		Captcha: &leapmuxv1.CaptchaProof{Payload: "token"},
	})
	require.NoError(t, err)
	assert.True(t, *resendCalled)
}

// limitedTurnstileManager is a manager whose Turnstile provider is stub, with a limit of
// two failed verifications for each address.
func limitedTurnstileManager(t *testing.T, stub *siteverifyStub) *testEnv {
	t.Helper()
	limits := settings.NewManager(newTestManager(t, false).st, ratelimit.SettingsDescriptors())
	require.NoError(t, limits.Load(t.Context()))
	key, ok := ratelimit.LimitKey(ratelimit.OpCaptcha)
	require.True(t, ok)
	require.NoError(t, key.Set(t.Context(), limits, ratelimit.LimitValue{Enabled: true, MaxAttempts: 2, WindowSeconds: 900}))
	e := newTestManager(t, false, WithTurnstileEndpoint(stub.server.URL), WithVerificationLimit(ratelimit.NewManager(limits).ReserveCaptcha))
	activateExternal(t, e, ProviderTurnstile, `{"site_key":"site-key"}`, "secret-key")
	return e
}

// limitedTurnstile is limitedTurnstileManager with a client that signs in through it.
func limitedTurnstile(t *testing.T, stub *siteverifyStub) (*testEnv, leapmuxv1connect.AuthServiceClient) {
	t.Helper()
	e := limitedTurnstileManager(t, stub)
	client, _ := newLoginClient(t, NewInterceptor(e.m))
	return e, client
}

func loginWithToken(t *testing.T, client leapmuxv1connect.AuthServiceClient, token string) error {
	t.Helper()
	_, err := client.Login(t.Context(), &leapmuxv1.LoginRequest{Captcha: &leapmuxv1.CaptchaProof{Payload: token}})
	return err
}

// Each bad token costs the operator a request to the provider, so the Hub must stop
// asking after a few of them.
func TestVerificationLimit_StopsTheProviderCalls(t *testing.T) {
	t.Parallel()
	stub := newSiteverifyStub(t)
	stub.body = `{"success":false}`
	e, client := limitedTurnstile(t, stub)
	for range 2 {
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(loginWithToken(t, client, "bad")))
	}
	for range 5 {
		err := loginWithToken(t, client, "bad")
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
		assert.ErrorContains(t, err, "try again in")
	}
	assert.EqualValues(t, 2, stub.requests.Load())

	// An administrator who turns the captcha off lets everybody in again at once.
	disableSelected(t, e)
	require.NoError(t, loginWithToken(t, client, "bad"))
}

// An outage of the provider is not the fault of the caller.
func TestVerificationLimit_DoesNotCountAnOutage(t *testing.T) {
	t.Parallel()
	stub := newSiteverifyStub(t)
	stub.status = http.StatusInternalServerError
	_, client := limitedTurnstile(t, stub)
	for range siteverifyBreakerThreshold - 1 {
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(loginWithToken(t, client, "tok")))
	}
	stub.status = http.StatusOK
	stub.body = `{"success":true,"action":"login"}`
	require.NoError(t, loginWithToken(t, client, "tok"))
}

// A wrong secret refuses every token, also a good one. That is a fault of the operator:
// it must lock out nobody, and the log must say what is wrong. Turnstile reports it with
// status 400, and reCAPTCHA with status 200.
func TestVerificationLimit_DoesNotCountAWrongSecret(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			logs := utiltest.CaptureDefaultLogger(t)
			stub := newSiteverifyStub(t)
			stub.status = status
			stub.body = `{"success":false,"error-codes":["invalid-input-secret"]}`
			_, client := limitedTurnstile(t, stub)
			for range 3 {
				assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(loginWithToken(t, client, "tok")))
			}
			assert.Contains(t, logs.String(), "invalid-input-secret")
		})
	}
}

// The caller chooses the token, so an answer that blames the token must count, whatever
// its status. An uncounted answer would let the caller escape the limit, and five of them
// would open the breaker for everybody.
func TestVerificationLimit_CountsARefusedTokenWhateverTheStatus(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		for _, code := range []string{"invalid-input-response", "bad-request", "timeout-or-duplicate"} {
			t.Run(http.StatusText(status)+" "+code, func(t *testing.T) {
				t.Parallel()
				stub := newSiteverifyStub(t)
				stub.status = status
				stub.body = `{"success":false,"error-codes":["` + code + `"]}`
				e, client := limitedTurnstile(t, stub)
				for range 2 {
					assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(loginWithToken(t, client, "bad")))
				}
				assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(loginWithToken(t, client, "bad")))
				assert.EqualValues(t, 2, stub.requests.Load())
				assert.Zero(t, e.m.turnstile.faults, "a refusal is an answer of a healthy provider")
			})
		}
	}
}

// A caller that leaves before the provider answers must not escape the limit. The Hub
// waits for the answer, which then decides like any other one.
func TestVerificationLimit_CountsACancelledVerification(t *testing.T) {
	t.Parallel()
	asked, answer := make(chan struct{}), make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		close(asked)
		<-answer
		_, _ = w.Write([]byte(`{"success":false}`))
	}))
	t.Cleanup(provider.Close)
	var outcomes []bool
	reserve := func(context.Context) (func(bool), error) {
		return func(failed bool) { outcomes = append(outcomes, failed) }, nil
	}
	e := newTestManager(t, false, WithTurnstileEndpoint(provider.URL), WithVerificationLimit(reserve))
	activateExternal(t, e, ProviderTurnstile, `{"site_key":"site-key"}`, "secret-key")
	require.NoError(t, e.m.EnsureProvisioned(t.Context()))
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-asked
		cancel()
		close(answer)
	}()
	require.ErrorIs(t, e.m.Verify(ctx, "login", "tok"), ErrVerificationFailed)
	assert.Equal(t, []bool{true}, outcomes)
	assert.Zero(t, e.m.turnstile.faults, "the provider answered")
}

// A caller chooses the deadline of a request with a header. A deadline that ends before
// the provider answers must neither escape the limit nor look like an outage: five
// outages in a row open the breaker, and nobody can sign in while it is open.
func TestVerificationLimit_CountsAVerificationPastTheDeadlineOfTheCaller(t *testing.T) {
	t.Parallel()
	stub := newSiteverifyStub(t)
	stub.body = `{"success":false,"error-codes":["invalid-input-response"]}`
	stub.hold = make(chan struct{})
	e := limitedTurnstileManager(t, stub)
	// The provider answers each call only after the deadline of the caller.
	answerAfterDeadline := func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			go func() {
				<-ctx.Done()
				select {
				case stub.hold <- struct{}{}:
				case <-t.Context().Done():
				}
			}()
			return next(ctx, spec, stream)
		}
	}
	server, called := newLoginServer(t,
		auth.NewTimeoutInterceptor(func() time.Duration { return time.Minute }), answerAfterDeadline, NewInterceptor(e.m))

	login := func() string {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+leapmuxv1connect.AuthServiceLoginProcedure,
			strings.NewReader(`{"captcha":{"payload":"junk"}}`))
		require.NoError(t, err)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Connect-Protocol-Version", "1")
		request.Header.Set("Connect-Timeout-Ms", "40")
		response, err := server.Client().Do(request)
		require.NoError(t, err)
		defer func() { _ = response.Body.Close() }()
		var answer struct {
			Code string `json:"code"`
		}
		require.NoError(t, json.NewDecoder(response.Body).Decode(&answer))
		return answer.Code
	}
	for range 2 {
		assert.Equal(t, "permission_denied", login())
	}
	for range siteverifyBreakerThreshold {
		assert.Equal(t, "resource_exhausted", login())
	}
	assert.EqualValues(t, 2, stub.requests.Load())
	assert.False(t, e.m.turnstile.breakerTripped(), "one caller must not stop the sign-in of everybody")
	assert.False(t, *called)
}

// ALTCHA sends no request to a provider, so there is nothing to limit. A limit would only
// refuse a person whose address sent junk before.
func TestVerificationLimit_DoesNotApplyToAltcha(t *testing.T) {
	t.Parallel()
	e := newTestManager(t, false, WithVerificationLimit(func(context.Context) (func(bool), error) {
		return nil, errors.New("the limit of this address is used up")
	}))
	payload := freshVerifiedPayload(t, e)
	require.ErrorIs(t, e.m.Verify(t.Context(), "login", "junk"), ErrVerificationFailed)
	require.NoError(t, e.m.Verify(t.Context(), "login", payload))
}

// A caller must not make the Hub upload a large token. A provider that refuses the size,
// or that is still reading at the timeout, would count as an outage.
func TestVerify_RefusesAnOversizedToken(t *testing.T) {
	t.Parallel()
	stub := newSiteverifyStub(t)
	stub.body = `{"success":true,"action":"login"}`
	_, client := limitedTurnstile(t, stub)
	for range 3 {
		err := loginWithToken(t, client, strings.Repeat("x", 8<<10+1))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "it costs nothing, so it does not count")
	}
	assert.Zero(t, stub.requests.Load())

	require.NoError(t, loginWithToken(t, client, strings.Repeat("x", 8<<10)))
	assert.EqualValues(t, 1, stub.requests.Load())
}

// failingTransactionStore answers every transaction with err when err is set.
type failingTransactionStore struct {
	store.Store
	err error
}

func (s *failingTransactionStore) RunInTransaction(ctx context.Context, fn func(tx store.Store) error) error {
	if s.err != nil {
		return s.err
	}
	return s.Store.RunInTransaction(ctx, fn)
}

// Only the answer of the limit may replace the uniform denial. An error of a lower layer
// could tell the caller what is wrong inside the Hub, also when it is a Connect error.
func TestInterceptorHidesAConnectErrorOfTheStore(t *testing.T) {
	inner := newTestManager(t, false)
	failing := &failingTransactionStore{Store: inner.st}
	e := newTestManagerOver(t, failing, inner.ks, testPublicURL, false)
	failing.err = connect.NewError(connect.CodeUnavailable, "the database at 10.0.0.1 is gone")
	client, called := newLoginClient(t, NewInterceptor(e.m))

	err := loginWithToken(t, client, "tok")
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.ErrorContains(t, err, ErrVerificationFailed.Error())
	assert.NotContains(t, err.Error(), "10.0.0.1")
	assert.False(t, *called)
}
