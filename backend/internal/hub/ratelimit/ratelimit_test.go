package ratelimit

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

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/captcha"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// fakeNow backs m.now so window-expiry tests can advance the clock without
// sleeping. Tests in this package run sequentially (no t.Parallel).
var fakeNow = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// newTestManager builds a manager over an in-memory store. It takes no mode:
// the per-user stand-down reads the CALLER, so a test states solo by giving
// its caller `Solo: true` rather than by building a different manager.
func newTestManager(t *testing.T) *Manager {
	t.Helper()
	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	set := settings.NewManager(st, SettingsDescriptors())
	require.NoError(t, set.Load(context.Background()))
	m := NewManager(set)
	m.now = func() time.Time { return fakeNow }
	return m
}

func upsertLimit(t *testing.T, m *Manager, op Operation, enabled bool, maxAttempts, windowSeconds int64) {
	t.Helper()
	key, ok := LimitKey(op)
	require.True(t, ok)
	require.NoError(t, key.Set(context.Background(), m.set, LimitValue{
		Enabled:       enabled,
		MaxAttempts:   maxAttempts,
		WindowSeconds: windowSeconds,
	}))
}

func wrongPasswordError() error {
	return connect.NewError(connect.CodeUnauthenticated, auth.ErrInvalidCurrentPassword.Error()).WithCause(auth.ErrInvalidCurrentPassword)
}

// elevateSessionClient wires a one-procedure ElevateSession handler behind
// the rate-limit interceptor, with a fixed authenticated user injected by
// the surrounding HTTP middleware (the auth interceptor's job in the real
// chain). handlerCalled reports whether the protected handler ran.
func elevateSessionClient(t *testing.T, m *Manager, handlerErr error, authenticated bool) (leapmuxv1connect.UserServiceClient, *int) {
	return elevateSessionClientAs(t, m, handlerErr, authenticated, false)
}

// elevateSessionClientAs is elevateSessionClient with the caller's identity
// stated: `solo` marks the identity the solo rung admitted, which is the one
// the per-user stand-down exempts.
func elevateSessionClientAs(t *testing.T, m *Manager, handlerErr error, authenticated, solo bool) (leapmuxv1connect.UserServiceClient, *int) {
	t.Helper()
	handlerCalls := 0
	connectServer := connect.NewServer(NewInterceptor(m))
	connectServer.Register(connect.Method{
		Spec: connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: leapmuxv1connect.UserServiceElevateSessionProcedure},
		Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
			var req leapmuxv1.ElevateSessionRequest
			if err := stream.Receive(&req); err != nil {
				return err
			}
			handlerCalls++
			if handlerErr != nil {
				return handlerErr
			}
			return stream.Send(&leapmuxv1.ElevateSessionResponse{})
		},
	})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authenticated {
			r = r.WithContext(auth.WithUser(r.Context(), &auth.UserInfo{ID: userid.MustNew("usr_test123"), Solo: solo}))
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), &handlerCalls
}

func rejectedAssertionError() error {
	return connect.NewError(connect.CodeUnauthenticated, auth.ErrInvalidElevationAssertion.Error()).WithCause(auth.ErrInvalidElevationAssertion)
}

// finishPasskeyElevationClient is the passkey path's twin of
// elevateSessionClient. The two paths share ONE budget, which is what stops
// an attacker doubling their attempts by alternating between them.
func finishPasskeyElevationClient(t *testing.T, m *Manager, handlerErr error, authenticated bool) (leapmuxv1connect.UserServiceClient, *int) {
	t.Helper()
	handlerCalls := 0
	connectServer := connect.NewServer(NewInterceptor(m))
	connectServer.Register(connect.Method{
		Spec: connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: leapmuxv1connect.UserServiceFinishPasskeyElevationProcedure},
		Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
			var req leapmuxv1.FinishPasskeyElevationRequest
			if err := stream.Receive(&req); err != nil {
				return err
			}
			handlerCalls++
			if handlerErr != nil {
				return handlerErr
			}
			return stream.Send(&leapmuxv1.ElevateSessionResponse{})
		},
	})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authenticated {
			r = r.WithContext(auth.WithUser(r.Context(), &auth.UserInfo{ID: userid.MustNew("usr_test123")}))
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), &handlerCalls
}

func tryFinishPasskeyElevation(t *testing.T, client leapmuxv1connect.UserServiceClient) error {
	t.Helper()
	_, err := client.FinishPasskeyElevation(context.Background(), &leapmuxv1.FinishPasskeyElevationRequest{
		Credential: &leapmuxv1.WebAuthnCredential{SessionId: "wa-1", CredentialJson: "{}"},
	})
	return err
}

func tryElevateSession(t *testing.T, client leapmuxv1connect.UserServiceClient) error {
	t.Helper()
	_, err := client.ElevateSession(context.Background(), &leapmuxv1.ElevateSessionRequest{
		CurrentPassword: "wrong",
	})
	return err
}

func TestLimiterAllowsBudgetThenDeniesWithoutCallingHandler(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 3, 900)

	client, calls := elevateSessionClient(t, m, wrongPasswordError(), true)
	for i := 1; i <= 3; i++ {
		err := tryElevateSession(t, client)
		require.Error(t, err, "attempt %d within budget", i)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "attempt %d ran the handler", i)
	}
	assert.Equal(t, 3, *calls)
	// 4th attempt: denied before the handler — no more Argon2 spend. The
	// retry window is measured on the manager's (here frozen) clock, so it
	// reports the full 900s window, not the real wall clock's past-tense 1s.
	err := tryElevateSession(t, client)
	require.Error(t, err)
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "try again")
	assert.Contains(t, err.Error(), "900 seconds")
	assert.Equal(t, 3, *calls, "denied attempt must not reach the handler")
}

func TestLimiterCountsOnlyCredentialFailures(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	// Weak-new-password validation errors must not count.
	weakClient, _ := elevateSessionClient(t, m, connect.NewError(connect.CodeInvalidArgument, "password too weak"), true)
	for i := 0; i < 5; i++ {
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(tryElevateSession(t, weakClient)))
	}
	// Internal errors must not count.
	internalClient, _ := elevateSessionClient(t, m, connect.NewError(connect.CodeInternal, "db down"), true)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(tryElevateSession(t, internalClient)))

	// Only genuine credential failures consume the budget.
	wrongClient, _ := elevateSessionClient(t, m, wrongPasswordError(), true)
	for i := 0; i < 2; i++ {
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, wrongClient)))
	}
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryElevateSession(t, wrongClient)))
}

func TestLimiterSuccessResetsWindow(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	wrongClient, _ := elevateSessionClient(t, m, wrongPasswordError(), true)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, wrongClient)))

	// A success clears the failure count while budget remains; the full
	// budget is available again afterwards.
	okClient, _ := elevateSessionClient(t, m, nil, true)
	require.NoError(t, tryElevateSession(t, okClient))
	for i := 0; i < 2; i++ {
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, wrongClient)))
	}
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryElevateSession(t, wrongClient)))
}

func TestLimiterWindowExpires(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 1, 900)

	client, _ := elevateSessionClient(t, m, wrongPasswordError(), true)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, client)))
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryElevateSession(t, client)))

	// Advance past the window; the counter self-expires.
	fakeNow = fakeNow.Add(901 * time.Second)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, client)))
}

// elevateSpec is the routing entry ElevateSession carries: the password path
// PROVES the credential the failure window counts, so a success there
// resets it. Tests that exercise the window itself use this one, because a
// non-proving entry can never reset and would pin nothing.
var elevateSpec = procedureSpec{op: OpElevation, provesCredential: true}

// beginElevationSpec is the routing entry BeginPasskeyElevation carries. It
// mints assertion options and verifies no secret, so it takes an in-flight
// slot, a spent window does not refuse it, and it must NEVER reset the window.
var beginElevationSpec = procedureSpec{op: OpElevation, slotOnly: true}

// recordCredentialFailure runs one admitted try through complete with a
// countable failure, the equivalent of one rejected ElevateSession.
func recordCredentialFailure(t *testing.T, m *Manager, userID string) {
	t.Helper()
	a, allowed, _, err := m.allow(context.Background(), elevateSpec, userID)
	require.NoError(t, err)
	require.True(t, allowed)
	m.complete(a, wrongPasswordError())
}

// TestExpiredWindowEntryIsReclaimed pins the memory limit: an allow() that
// observes an expired window deletes the entry instead of leaving it inert
// in the map for the life of the process.
func TestExpiredWindowEntryIsReclaimed(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 1, 900)

	recordCredentialFailure(t, m, "usr_test123")
	m.windowMu.Lock()
	assert.Equal(t, 1, m.windows.Len())
	m.windowMu.Unlock()

	fakeNow = fakeNow.Add(901 * time.Second)
	_, _, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	m.windowMu.Lock()
	assert.Zero(t, m.windows.Len(), "expired window entries must be deleted on observation")
	m.windowMu.Unlock()
}

// TestExpiredWindowsAreSweptForAbsentUsers pins the other memory limit:
// a user who fails once and never returns still leaves the map, because
// the expiry-controlled sweep in allow() drops expired entries no same-key
// lazy delete would ever reach.
func TestExpiredWindowsAreSweptForAbsentUsers(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 1, 900)

	recordCredentialFailure(t, m, "usr_gone")
	recordCredentialFailure(t, m, "usr_back")
	m.windowMu.Lock()
	assert.Equal(t, 2, m.windows.Len())
	m.windowMu.Unlock()

	// Past the earliest window reset: any allow() now sweeps every
	// expired entry, including usr_gone's, which never returns.
	fakeNow = fakeNow.Add(901 * time.Second)
	_, _, _, err := m.allow(context.Background(), elevateSpec, "usr_back")
	require.NoError(t, err)
	m.windowMu.Lock()
	assert.Zero(t, m.windows.Len(), "the sweep must drop expired entries of users who never retry")
	m.windowMu.Unlock()
}

// TestConcurrentBurstCannotExceedBudget pins the reservation: allow()
// counts in-flight attempts against the budget, so a burst of parallel
// calls cannot all pass a failures-only check before any of them lands.
func TestConcurrentBurstCannotExceedBudget(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 3, 900)

	// Three concurrent in-flight attempts (allowed, not yet completed).
	inFlight := make([]*attempt, 0, 3)
	for i := 0; i < 3; i++ {
		a, allowed, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
		require.NoError(t, err)
		require.True(t, allowed, "attempt %d within budget", i+1)
		inFlight = append(inFlight, a)
	}
	// The fourth concurrent attempt is denied although no failure completed
	// yet; the zero retry duration is the in-flight limit, not an open
	// window.
	_, allowed, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "an in-flight burst must not exceed the budget")

	// Completing the burst with non-countable errors frees every
	// reservation without opening a failure window, so the next attempt
	// passes again.
	for _, a := range inFlight {
		m.complete(a, connect.NewError(connect.CodeInternal, "db down"))
	}
	m.windowMu.Lock()
	assert.Empty(t, m.inFlight, "completed attempts must release their reservations")
	assert.Zero(t, m.windows.Len(), "non-countable errors must not open a failure window")
	m.windowMu.Unlock()
	_, allowed, _, err = m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	assert.True(t, allowed, "released reservations restore the budget")
}

// TestInFlightDrivenDenialReportsZeroRetryAfter pins the denial reason's
// honest retry duration: when recorded failures alone do NOT exhaust
// the budget and in-flight reservations drive the denial, the reservations
// clear within one handler latency, so the caller owes no failure window —
// only a failures-driven denial reports the window remainder.
func TestInFlightDrivenDenialReportsZeroRetryAfter(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 3, 900)

	recordCredentialFailure(t, m, "usr_test123")
	recordCredentialFailure(t, m, "usr_test123")

	// A third attempt is admitted and stays in flight: 2 failures + 1
	// reservation fills the budget of 3.
	a3, allowed, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)

	_, allowed, retryAfter, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "the in-flight reservation must close the budget")
	assert.Zero(t, retryAfter, "an in-flight-driven denial owes no failure window")

	// Once the failure lands, the denial is failures-driven and reports the
	// window remainder measured on the frozen clock.
	m.complete(a3, wrongPasswordError())
	_, allowed, retryAfter, err = m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed)
	assert.Equal(t, 900*time.Second, retryAfter, "a failures-driven denial reports the window remainder")
}

// TestUnreservedAttemptCompletionReleasesNothing pins the reservation's
// ownership: an attempt admitted under a disabled policy never reserved a
// slot, so completing it must not release a slot a concurrent reserved
// attempt still holds.
func TestUnreservedAttemptCompletionReleasesNothing(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	reserved, allowed, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)

	// The policy flips to disabled mid-flight; the next attempt is admitted
	// without a reservation.
	upsertLimit(t, m, OpElevation, false, 2, 900)
	unreserved, allowed, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)

	m.complete(unreserved, wrongPasswordError())
	m.windowMu.Lock()
	assert.EqualValues(t, 1, m.inFlight[windowKey{OpElevation, "usr_test123"}],
		"an unreserved attempt's completion must not release another attempt's reservation")
	m.windowMu.Unlock()

	m.complete(reserved, connect.NewError(connect.CodeInternal, "db down"))
	m.windowMu.Lock()
	assert.Empty(t, m.inFlight, "the reserved attempt's completion releases its own reservation")
	m.windowMu.Unlock()
}

// TestNonProvingSuccessKeepsTheFailureWindow pins the guard that makes the
// guess cap real.
//
// Every procedure the operation routes takes an in-flight slot, and most of
// them verify no secret at all: BeginPasskeyElevation mints assertion
// options, ChangePassword runs on an already elevated session. If a success
// on one of those reset the window, an attacker holding a stolen session
// cookie would clear their own failure count between guesses -- guess,
// call Begin, guess again -- and the 5-per-window cap on the hub's only
// credential-guess surface would be unlimited.
func TestNonProvingSuccessKeepsTheFailureWindow(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	recordCredentialFailure(t, m, "usr_test123")

	// A success on the Begin leg: admitted, completed with no error.
	begin, allowed, _, err := m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)
	m.complete(begin, nil)

	m.windowMu.Lock()
	w := m.windows.Get(windowKey{OpElevation, "usr_test123"}, m.now())
	require.NotNil(t, w, "a success that proves nothing must not delete the window")
	assert.EqualValues(t, 1, w.Count, "the recorded failure must survive")
	m.windowMu.Unlock()

	// The budget of 2 is therefore spent by one more failure, not two.
	recordCredentialFailure(t, m, "usr_test123")
	_, allowed, _, err = m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "the cap must hold across a non-proving success")
}

// TestProvingSuccessResetsTheFailureWindow is the other half: a caller who
// really presented the secret makes the accumulated failures irrelevant, so
// the manager drops the window. Without this the guard above would be
// indistinguishable from
// "never reset", and a user who mistypes twice and then answers correctly
// would carry the failures for the rest of the window.
func TestProvingSuccessResetsTheFailureWindow(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	recordCredentialFailure(t, m, "usr_test123")

	proved, allowed, _, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)
	m.complete(proved, nil)

	m.windowMu.Lock()
	assert.Zero(t, m.windows.Len(), "a proven credential clears the accumulated failures")
	m.windowMu.Unlock()
}

// TestEveryRoutedProcedureReservesASlot pins the OTHER budget the routing
// carries. The failure window counts only a wrong secret, but every routed
// procedure runs work that is expensive to repeat -- an Argon2 hash, or a
// ceremony write that takes SQLite's single writer lock -- so each one must
// take an in-flight slot. A procedure routed with provesCredential unset
// still reserves; only the RESET is restricted.
func TestEveryRoutedProcedureReservesASlot(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	first, allowed, _, err := m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)
	second, allowed, _, err := m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)

	_, allowed, _, err = m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "a non-proving procedure must still reserve against the budget")

	m.complete(first, nil)
	m.complete(second, nil)
	m.windowMu.Lock()
	assert.Empty(t, m.inFlight, "completed attempts release their reservations")
	m.windowMu.Unlock()
}

// TestExpensiveMutationsAreRouted pins the set of procedures that must take
// an in-flight slot, and which of them prove a credential.
//
// The map is the whole mechanism: a sensitive procedure that nobody routes
// runs its Argon2 hash or its ceremony write with no per-user concurrency
// cap at all, and that is invisible until somebody measures the hub under
// load. Listing the set here makes a removal fail the suite.
func TestExpensiveMutationsAreRouted(t *testing.T) {
	proving := map[string]bool{
		leapmuxv1connect.UserServiceElevateSessionProcedure:         true,
		leapmuxv1connect.UserServiceFinishPasskeyElevationProcedure: true,
		// Everything below runs on an already elevated session, or mints
		// options, so none of them verifies a secret.
		leapmuxv1connect.UserServiceBeginPasskeyElevationProcedure:     false,
		leapmuxv1connect.UserServiceChangePasswordProcedure:            false,
		leapmuxv1connect.UserServiceBeginPasskeyRegistrationProcedure:  false,
		leapmuxv1connect.UserServiceFinishPasskeyRegistrationProcedure: false,
		leapmuxv1connect.UserServiceRenamePasskeyProcedure:             false,
		leapmuxv1connect.UserServiceDeletePasskeyProcedure:             false,
		leapmuxv1connect.UserServiceDeactivatePasskeyAuthProcedure:     false,
	}
	// +3: the mail RPC, Login, and the solo first-password setup, each
	// asserted on its own below. +4: the request for a Worker registration and the
	// three procedures that look its code up. The service tests
	// TestRegistrationApproval_Limits… drive those against their handlers.
	assert.Len(t, procedureOperations, len(proving)+3+4,
		"a procedure added to or removed from the routing map must be reflected here")
	for procedure, provesCredential := range proving {
		spec, ok := procedureOperations[procedure]
		require.True(t, ok, "%s must be routed, or its expensive work runs uncapped", procedure)
		assert.Equal(t, OpElevation, spec.op, "%s", procedure)
		assert.Equal(t, provesCredential, spec.provesCredential, "%s", procedure)
	}

	// The one mail RPC on its own budget: no captcha, no secret to guess,
	// and its abuse loop SUCCEEDS per request, so it counts the requests
	// that reached the mail machinery rather than failures or admissions.
	emailChangeSpec, routed := procedureOperations[leapmuxv1connect.UserServiceRequestEmailChangeProcedure]
	require.True(t, routed, "RequestEmailChange drives an SMTP send per call; it must take a budget")
	assert.Equal(t, OpEmailChange, emailChangeSpec.op)
	assert.False(t, emailChangeSpec.provesCredential)
	assert.True(t, defaults[OpEmailChange].spends(nil),
		"the email-change loop succeeds per request, so failures would never count it")

	// The one UNAUTHENTICATED procedure with a secret to guess. It is the
	// only routed procedure keyed by address, and it must stay that way: keyed
	// by user it would count nothing, because a caller that has not signed in
	// has no user -- and Login is the request that decides whether it gets one.
	loginSpec, routed := procedureOperations[leapmuxv1connect.AuthServiceLoginProcedure]
	require.True(t, routed, "Login verifies a password with no captcha on a solo hub; it must take a budget")
	assert.Equal(t, OpLoginAnonymous, loginSpec.op)
	assert.True(t, loginSpec.provesCredential, "a wrong password is a guess and must consume the window")
	assert.True(t, defaults[OpLoginAnonymous].keyByAddress, "an unauthenticated caller has no user to key on")
	assert.False(t, defaults[OpLoginAnonymous].hiddenInSolo,
		"a solo hub has no captcha in front of Login, so this budget is the only thing limiting it")

	// The other UNAUTHENTICATED procedure that runs an Argon2 hash. It proves
	// nothing -- the caller chooses the password -- so a failures window would
	// never fill and only a proceeded-request count caps it.
	setupSpec, routed := procedureOperations[leapmuxv1connect.AuthServiceSetInitialSoloPasswordProcedure]
	require.True(t, routed,
		"SetInitialSoloPassword is public and runs Argon2; unrouted it hashes at request speed")
	assert.Equal(t, OpSoloPasswordSetup, setupSpec.op)
	assert.False(t, setupSpec.provesCredential, "the caller chooses this password rather than guessing it")
	assert.True(t, defaults[OpSoloPasswordSetup].keyByAddress, "an unauthenticated caller has no user to key on")
	assert.False(t, defaults[OpSoloPasswordSetup].hiddenInSolo,
		"solo is the only mode that serves this procedure, so hiding the key in solo hides it everywhere")
	// The pre-hash refusals cost nothing and must not spend the window, or a
	// caller could exhaust the operator's budget with garbage that never
	// hashed.
	spends := defaults[OpSoloPasswordSetup].spends
	assert.False(t, spends(connect.NewError(connect.CodeFailedPrecondition, "already set")),
		"a refusal before the hash costs nothing")
	assert.False(t, spends(connect.NewError(connect.CodeInvalidArgument, "weak password")),
		"a password the validator rejects never reaches the hash")
	assert.True(t, spends(nil), "a success ran the hash, and no answer here can be wrong")
	assert.True(t, spends(connect.NewError(connect.CodeInternal, "store failed")),
		"a failure after the hash still paid for it")
	assert.True(t, spends(errHandlerPanicked), "a panic can follow the hash")

	// The negative half, and it is the half OpElevation's doc has to keep
	// true. UnlinkOAuthProvider is an elevation-admitted mutation, so a
	// reader who took "every mutation an elevation admits" literally would
	// look for it above -- and it is deliberately absent, because it runs
	// no Argon2 and no ceremony write.
	_, routed = procedureOperations[leapmuxv1connect.UserServiceUnlinkOAuthProviderProcedure]
	assert.False(t, routed,
		"UserServiceUnlinkOAuthProvider is not expensive to repeat; routing it means OpElevation's doc must say so too")
}

// TestPanickingHandlerReleasesReservation pins the panic path: net/http
// recovers a handler panic per connection, so the interceptor must close
// the reservation on the unwind — a leaked slot would deny the user's
// every later attempt until hub restart, because nothing sweeps inFlight.
func TestPanickingHandlerReleasesReservation(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 1, 900)

	connectServer := connect.NewServer(NewInterceptor(m))
	connectServer.Register(connect.Method{
		Spec: connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: leapmuxv1connect.UserServiceElevateSessionProcedure},
		Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
			var req leapmuxv1.ElevateSessionRequest
			if err := stream.Receive(&req); err != nil {
				return err
			}
			panic("boom")
		},
	})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(auth.WithUser(r.Context(), &auth.UserInfo{ID: userid.MustNew("usr_test123")}))
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := leapmuxv1connect.NewUserServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0))))

	require.Error(t, tryElevateSession(t, client), "the aborted connection surfaces as an error to the client")

	m.windowMu.Lock()
	assert.Empty(t, m.inFlight, "a panicking handler must not leak its reservation")
	assert.Zero(t, m.windows.Len(), "a panic is not a credential failure and must not open a window")
	m.windowMu.Unlock()

	// The budget is whole again: the next attempt reaches the handler
	// instead of failing with ResourceExhausted.
	wrongClient, calls := elevateSessionClient(t, m, wrongPasswordError(), true)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, wrongClient)),
		"the released reservation must re-open the budget")
	assert.Equal(t, 1, *calls)
}

type admissionTestStream struct {
	receive func(any) error
}

func (s admissionTestStream) Receive(msg any) error { return s.receive(msg) }
func (admissionTestStream) SendHeaders() error      { return nil }
func (admissionTestStream) Send(any) error          { return nil }

func callLimitedLogin(ctx context.Context, m *Manager, stream connect.ServerStream, handler func() error) error {
	return NewInterceptor(m)(func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
		if err := stream.Receive(&leapmuxv1.LoginRequest{}); err != nil {
			return err
		}
		return handler()
	})(ctx, connect.Spec{Procedure: leapmuxv1connect.AuthServiceLoginProcedure, StreamType: connect.StreamTypeUnary}, stream)
}

func TestInterceptorDoesNotReserveWhileReceivingTheRequest(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 1, 900)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	ctx = peer.WithClientIP(ctx, "192.0.2.1")
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finishReceive := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(finishReceive)
	done := make(chan error, 1)
	go func() {
		done <- callLimitedLogin(ctx, m, admissionTestStream{receive: func(any) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}, func() error { return nil })
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	otherCalled := false
	err := callLimitedLogin(ctx, m, admissionTestStream{receive: func(any) error { return nil }}, func() error {
		otherCalled = true
		return nil
	})
	assert.NoError(t, err, "an incomplete request must not consume another login's allowance")
	assert.True(t, otherCalled, "the complete request must reach its handler")
	finishReceive()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Empty(t, m.inFlight)
}

func TestKnownOperationsSortedAndEffectiveLimitsOverlay(t *testing.T) {
	assert.Equal(t, []Operation{OpCaptcha, OpElevation, OpEmailChange, OpLoginAnonymous, OpOAuthAnonymous, OpSoloPasswordSetup, OpWorkerApproval, OpWorkerRegistration}, KnownOperations())

	// No row: defaults, enabled.
	m := newTestManager(t)
	key, ok := LimitKey(OpElevation)
	require.True(t, ok)
	v := key.Of(m.set.Snapshot(context.Background()))
	assert.True(t, v.Enabled)
	assert.EqualValues(t, 5, v.MaxAttempts)
	assert.EqualValues(t, 900, v.WindowSeconds)

	// Stored document: fields it omits keep the defaults (a disabled row
	// with a partial budget still reports its numbers).
	require.NoError(t, m.set.Update(context.Background(), key, json.RawMessage(
		`{"enabled":false,"window_seconds":120}`)))
	v = key.Of(m.set.Snapshot(context.Background()))
	assert.False(t, v.Enabled)
	assert.EqualValues(t, 5, v.MaxAttempts, "an omitted attempts count keeps the default")
	assert.EqualValues(t, 120, v.WindowSeconds)

	// Unknown operation: no key, no defaults.
	_, ok = LimitKey(Operation("nope"))
	assert.False(t, ok)
	limits, ok := DefaultLimits(Operation("nope"))
	assert.False(t, ok)
	assert.Equal(t, Limits{}, limits)
}

// A disabled key admits every attempt, and so does the identity the solo rung
// admitted -- but a REAL session on a solo hub is budgeted like any other.
//
// The stand-down reads the CALLER, not the hub's mode, and this is the case
// that difference exists for: a solo hub that holds a password signs its
// network callers in with an ordinary session, and ElevateSession verifies
// that password. Keyed on the mode, the budget was nothing there.
func TestLimiterDisabledAndSoloBypass(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, false, 1, 900)
	client, _ := elevateSessionClient(t, m, wrongPasswordError(), true)
	for i := 0; i < 10; i++ {
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, client)))
	}

	// The solo rung's own caller: one account, admitted with nothing
	// presented, so there is no per-user surface to budget.
	solo := newTestManager(t)
	soloRung, _ := elevateSessionClientAs(t, solo, wrongPasswordError(), true, true)
	for i := 0; i < 10; i++ {
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, soloRung)))
	}

	// A session that SIGNED IN on the same hub. It spends the default budget
	// of five and is refused after it.
	signedIn := newTestManager(t)
	upsertLimit(t, signedIn, OpElevation, true, 2, 900)
	soloSession, _ := elevateSessionClientAs(t, signedIn, wrongPasswordError(), true, false)
	for i := 0; i < 2; i++ {
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, soloSession)))
	}
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryElevateSession(t, soloSession)),
		"a real session on a solo hub guesses a password like anybody else, and must run out")
}

func TestLimiterDefaultsApplyWithoutRow(t *testing.T) {
	m := newTestManager(t)
	limits, ok := DefaultLimits(OpElevation)
	require.True(t, ok)
	assert.EqualValues(t, 5, limits.MaxAttempts)
	assert.EqualValues(t, 900, limits.WindowSeconds)

	client, _ := elevateSessionClient(t, m, wrongPasswordError(), true)
	for i := 0; i < 5; i++ {
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, client)))
	}
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryElevateSession(t, client)))
}

func TestLimiterUnauthenticatedCallsPassThrough(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 1, 900)

	// No user in context: the limiter stands down (in the real chain the
	// auth interceptor already rejected the call).
	client, _ := elevateSessionClient(t, m, nil, false)
	for i := 0; i < 3; i++ {
		require.NoError(t, tryElevateSession(t, client))
	}
}

// httpRoutedOperations are the operations reached through AllowHTTP or
// ReserveCaptcha rather than through the Connect interceptor, each with what
// spends them.
//
// They exist because procedureOperations cannot express them: the OAuth
// authorization server's anonymous legs are MUX ROUTES, so no interceptor sees
// them. Listing them here keeps the "catalogued implies enforced" half of the
// tripwire honest -- an operation in neither map is one the admin CLI
// configures and nothing enforces.
var httpRoutedOperations = map[Operation]string{
	OpOAuthAnonymous: "/oauth/device-authorization, /oauth/token and /oauth/register, via AllowHTTP",
	OpCaptcha:        "every captcha verification, via ReserveCaptcha",
}

// TestProcedureRoutingAndCatalogueAgree pins the two hand-maintained maps
// that must change together: every routed operation must be catalogued
// (an uncatalogued op fails closed with CodeUnavailable on every call),
// and every catalogued operation must be routed (KnownOperations advertises
// it to the admin CLI, which would configure a budget nothing enforces).
func TestProcedureRoutingAndCatalogueAgree(t *testing.T) {
	assert.NotEmpty(t, procedureOperations, "no procedures are routed; the tripwire is vacuous")
	for proc, spec := range procedureOperations {
		serviceName, methodName, ok := strings.Cut(strings.TrimPrefix(proc, "/"), "/")
		require.True(t, ok, "a routed procedure must identify its service and method")
		descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(serviceName))
		require.NoError(t, err)
		service, ok := descriptor.(protoreflect.ServiceDescriptor)
		require.True(t, ok)
		method := service.Methods().ByName(protoreflect.Name(methodName))
		require.NotNil(t, method)
		assert.False(t, method.IsStreamingClient(), "%s must have one request to admit", proc)
		assert.False(t, method.IsStreamingServer(), "%s must finish its reservation with one response", proc)
		assert.Containsf(t, defaults, spec.op,
			"procedure %q routes to operation %q with no defaults entry; every call would fail closed with CodeUnavailable", proc, spec.op)
	}
	for op, catalogued := range defaults {
		assert.NotEmptyf(t, catalogued.unit, "operation %q does not say what it counts", op)
		_, viaHTTP := httpRoutedOperations[op]
		assert.Equalf(t, viaHTTP, catalogued.spends == nil,
			"complete() asks operation %q what its outcomes spend, exactly when a procedure routes to it", op)
		routed := viaHTTP
		for _, spec := range procedureOperations {
			if spec.op == op {
				routed = true
				break
			}
		}
		assert.Truef(t, routed,
			"operation %q is catalogued but nothing routes to it; the admin CLI configures it but nothing enforces it -- add a procedureOperations entry, or an httpRoutedOperations entry naming the routes", op)
	}
	for op, where := range httpRoutedOperations {
		assert.Containsf(t, defaults, op,
			"operation %q is listed as HTTP-routed (%s) but has no defaults entry", op, where)
		assert.NotEmptyf(t, where, "operation %q has an empty routing note", op)
	}
}

// TestElevationBudgetIsSharedByBothFactorPaths pins that the password path
// and the passkey path spend ONE budget. Two budgets would let an attacker
// take 2N guesses by alternating, which is the whole reason elevation is a
// single operation rather than one per procedure.
func TestElevationBudgetIsSharedByBothFactorPaths(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)

	passwordClient, passwordCalls := elevateSessionClient(t, m, wrongPasswordError(), true)
	passkeyClient, passkeyCalls := finishPasskeyElevationClient(t, m, rejectedAssertionError(), true)

	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryElevateSession(t, passwordClient)))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(tryFinishPasskeyElevation(t, passkeyClient)))
	assert.Equal(t, 1, *passwordCalls)
	assert.Equal(t, 1, *passkeyCalls)

	// The budget of 2 is spent -- by one attempt on EACH path.
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryElevateSession(t, passwordClient)))
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(tryFinishPasskeyElevation(t, passkeyClient)))
	assert.Equal(t, 1, *passwordCalls, "a denied attempt must not reach the handler")
	assert.Equal(t, 1, *passkeyCalls, "a denied attempt must not reach the handler")
}

// credentialBearingFields lists every request field, by name, through which a
// user presents a password the hub VERIFIES or hashes. Each one is a guess an
// attacker can repeat, so a procedure carrying one must be rate limited.
//
// `password` and `new_password` are on the list because a procedure that
// ACCEPTS a password hashes it, and an Argon2 hash is expensive to repeat
// whether or not the caller had to guess the value. SetInitialSoloPassword
// shipped unrouted because the walk covered `user.proto` alone and matched
// neither name.
var credentialBearingFields = map[string]bool{
	"current_password": true,
	"password":         true,
	"new_password":     true,
}

// credentialBearingMessages lists the message types that carry a WebAuthn
// assertion or attestation: a request field of one of these types is
// credential-bearing whatever the field is called. Every passkey ceremony
// finishes with a WebAuthnCredential. Without this entry the walk covers
// ElevateSession alone -- and it would say so silently, because a shorter
// walk still passes.
var credentialBearingMessages = map[protoreflect.FullName]bool{
	"leapmux.v1.WebAuthnCredential": true,
}

// isCredentialBearing reports whether one request field carries something the
// hub verifies.
func isCredentialBearing(field protoreflect.FieldDescriptor) bool {
	if credentialBearingFields[string(field.Name())] {
		return true
	}
	return field.Message() != nil && credentialBearingMessages[field.Message().FullName()]
}

// credentialWalkFiles are the proto files the walk covers. Each carries
// procedures that verify or hash a secret, or the hub's account-independent
// surface beside them, and a file left out of this list is a whole service
// the tripwire cannot see. `auth.proto` was missing, which is how
// SetInitialSoloPassword shipped unrouted.
var credentialWalkFiles = []string{"leapmux/v1/user.proto", "leapmux/v1/auth.proto", "leapmux/v1/system.proto"}

// ceremonyFinishExemptions are the credential-bearing procedures that neither
// a budget nor a captcha guards, and the reason each one needs neither.
//
// All of them are the FINISH stage of a ceremony. A Finish can only spend a
// short-lived session that its own Begin minted, and the Begin carries the
// captcha, so the toll is already paid upstream and a Finish an attacker
// repeats has nothing to spend. The captcha package states the same
// exemptions in captchaExemptRationale; this map is the rate-limit side of
// the same decision, and a NEW credential-bearing procedure still fails the
// walk unless somebody adds it here on purpose.
var ceremonyFinishExemptions = map[string]string{
	leapmuxv1connect.AuthServiceFinishPasskeyLoginProcedure:           "consumes a short-lived ceremony session that the captcha'd Begin minted, so each captcha pays for one signature check",
	leapmuxv1connect.AuthServiceFinishPasskeySignUpProcedure:          "consumes a short-lived ceremony session; the captcha'd Begin did the expensive work",
	leapmuxv1connect.AuthServiceFinishAccountRecoveryPasskeyProcedure: "consumes a short-lived ceremony session the captcha'd Begin minted",
}

// TestCredentialConsumingProceduresAreRouted walks the live user.proto
// descriptor: every UserService method whose request carries something the
// hub verifies must have a procedureOperations entry. The routing map is
// hand-maintained; a new credential-consuming RPC that ships unrouted keeps
// unlimited retries while its siblings are capped, and only a descriptor
// walk catches the forgotten direction.
func TestCredentialConsumingProceduresAreRouted(t *testing.T) {
	covered := 0
	for _, path := range credentialWalkFiles {
		fd, err := protoregistry.GlobalFiles.FindFileByPath(path)
		require.NoErrorf(t, err, "%s descriptor must be registered; import the generated pb package", path)
		services := fd.Services()
		require.Equalf(t, 1, services.Len(), "expected exactly one service in %s", path)
		service := services.Get(0)
		methods := service.Methods()
		for i := 0; i < methods.Len(); i++ {
			method := methods.Get(i)
			consumesSecret := false
			fields := method.Input().Fields()
			for j := 0; j < fields.Len(); j++ {
				if isCredentialBearing(fields.Get(j)) {
					consumesSecret = true
					break
				}
			}
			if !consumesSecret {
				continue
			}
			covered++
			procedure := "/" + string(service.FullName()) + "/" + string(method.Name())
			_, routed := procedureOperations[procedure]
			// A BUDGET, a CAPTCHA, or a written ceremony-Finish exemption.
			// The first two stop a caller repeating the work; the third
			// records why repeating it costs nothing. Demanding a budget
			// alone would report every captcha'd procedure.
			_, exempt := ceremonyFinishExemptions[procedure]
			assert.Truef(t, routed || captcha.IsProtected(procedure) || exempt,
				"%s.%s carries a credential but has no procedureOperations entry, no captcha, and no written exemption; it ships with unlimited retries (procedure %q)",
				service.Name(), method.Name(), procedure)
		}
	}
	// Non-vacuity: a walk that matched nothing would pass while covering
	// nothing, which is what a renamed field would silently produce.
	assert.GreaterOrEqual(t, covered, 8,
		"the walk found fewer credential-bearing procedures than exist; check credentialBearingFields, credentialBearingMessages and credentialWalkFiles against the protos")
}

func TestValidateLimits(t *testing.T) {
	assert.NoError(t, ValidateLimits(Limits{MaxAttempts: 5, WindowSeconds: 900}))
	assert.Error(t, ValidateLimits(Limits{MaxAttempts: 0, WindowSeconds: 900}))
	assert.Error(t, ValidateLimits(Limits{MaxAttempts: 5000, WindowSeconds: 900}))
	assert.Error(t, ValidateLimits(Limits{MaxAttempts: 5, WindowSeconds: 30}))
	assert.Error(t, ValidateLimits(Limits{MaxAttempts: 5, WindowSeconds: 100000}))
}

// TestElevationRefusalDoesNotSpendTheBudget pins the polarity that matters
// most after the step-up moved off the per-request secret: being UN-elevated
// is a precondition failure, not a wrong guess. If it counted, a user whose
// window simply lapsed would lock themselves out of the very prompt that
// would fix it.
func TestElevationRefusalDoesNotSpendTheBudget(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 1, 900)

	refusal := connect.NewError(connect.CodeFailedPrecondition, "this action needs a recent sign-in")
	client, calls := elevateSessionClient(t, m, refusal, true)
	for i := 0; i < 5; i++ {
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(tryElevateSession(t, client)))
	}
	assert.Equal(t, 5, *calls, "every attempt must reach the handler; none counted against the budget")
}

// TestEmailChangeCountsProceededRequests pins the counting mode the
// email-change budget needs: its abuse loop SUCCEEDS per request (mint,
// send, clear), so the window must spend on the requests that reached the
// mail machinery, and neither a handler success nor a pre-work refusal may
// reset or skip it. The refusals that answer without a mail -- the elevation
// prompt, validation, and a taken address where the change needs no
// verification -- spend nothing, which is what keeps the step-up retry (the
// transport resends once on FailedPrecondition) at one slot instead of two.
func TestEmailChangeCountsProceededRequests(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpEmailChange, true, 6, 900)
	spec, ok := procedureOperations[leapmuxv1connect.UserServiceRequestEmailChangeProcedure]
	require.True(t, ok)

	// Pre-work refusals spend nothing: an elevation prompt, an unchanged
	// address, and a taken address of an immediate change, each answered
	// without a mint or a send.
	for _, refusal := range []error{
		connect.NewError(connect.CodeFailedPrecondition, "elevation required"),
		connect.NewError(connect.CodeInvalidArgument, "address unchanged"),
		connect.NewError(connect.CodeAlreadyExists, "email already in use"),
	} {
		a, allowed, _, err := m.allow(context.Background(), spec, "usr_test123")
		require.NoError(t, err)
		require.True(t, allowed)
		m.complete(a, refusal)
	}
	probe, allowed, retryAfter, err := m.allow(context.Background(), spec, "usr_test123")
	require.NoError(t, err)
	assert.True(t, allowed, "pre-work refusals must not spend the window")
	assert.Zero(t, retryAfter)
	m.complete(probe, connect.NewError(connect.CodeFailedPrecondition, "elevation required"))

	for i := 0; i < 6; i++ {
		a, allowed, _, err := m.allow(context.Background(), spec, "usr_test123")
		require.NoError(t, err)
		require.Truef(t, allowed, "proceeded request %d of 6 must pass", i+1)
		// Alternate success with the two proceeded failure shapes: the
		// send the relay refused, and the mint the cooldown refused.
		var outcome error
		switch i % 3 {
		case 0:
			outcome = nil
		case 1:
			outcome = connect.NewError(connect.CodeUnavailable, "the hub could not send the verification email")
		default:
			outcome = connect.NewError(connect.CodeResourceExhausted, "the hub sent mail recently")
		}
		m.complete(a, outcome) // every one of them proceeded; none may reset the window
	}
	_, allowed, retryAfter, err = m.allow(context.Background(), spec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "six proceeded requests must spend the window")
	assert.Positive(t, retryAfter, "a proceeded-count denial reports the window left to wait out")

	// A disabled budget stands down entirely, the way every operation does.
	upsertLimit(t, m, OpEmailChange, false, 6, 900)
	_, allowed, _, err = m.allow(context.Background(), spec, "usr_test123")
	require.NoError(t, err)
	assert.True(t, allowed)
}

// TestSpentFailureWindowStillAdmitsTheProceduresThatVerifyNothing pins the
// polarity of the DENIAL, which is the other half of what one shared
// operation buys.
//
// One operation covers every path that can present a wrong secret, so an
// attacker cannot alternate between the password and the passkey to double
// their guess budget. But the same key routes seven procedures that give no
// answer to guess. Denying them on the failure count handed an attacker the
// account owner's whole remedy surface -- five wrong passwords locked the owner
// out of passkey elevation, passkey management and the password change for the
// window, renewably, from a stolen cookie the owner wants to defeat.
//
// The set comes from the live routing map. The count below makes a route that
// starts to escape the window visible in a review.
func TestSpentFailureWindowStillAdmitsTheProceduresThatVerifyNothing(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)
	recordCredentialFailure(t, m, "usr_test123")
	recordCredentialFailure(t, m, "usr_test123")

	// The precondition: the guess surface really is closed. Without this the
	// case below could pass on a window that was never spent.
	_, allowed, retryAfter, err := m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	require.False(t, allowed, "the budget must be spent before the admissions below mean anything")
	require.Positive(t, retryAfter, "a failure-driven denial reports the window the caller must wait out")

	slotOnly := 0
	for procedure, spec := range procedureOperations {
		if !spec.slotOnly {
			continue
		}
		slotOnly++
		assert.Equalf(t, OpElevation, spec.op, "%s must obey its window: only elevation shares one with procedures that give no answer to guess", procedure)
		assert.Falsef(t, spec.provesCredential, "%s gives an answer to guess, so a spent window must refuse it", procedure)
		a, allowed, _, err := m.allow(context.Background(), spec, "usr_test123")
		require.NoError(t, err)
		assert.Truef(t, allowed,
			"%s verifies no secret, so a wrong-password burst must not deny it", procedure)
		m.complete(a, nil)
	}
	require.Equal(t, 7, slotOnly,
		"only the Begin stage of the passkey elevation and the six mutations that an elevation admits escape a spent window")

	// And the window is untouched by those admissions: a procedure that
	// proves nothing must neither spend the budget nor clear it.
	_, allowed, _, err = m.allow(context.Background(), elevateSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "the guess cap must still hold after the admitted mutations ran")
}

// TestSpentFailureWindowStillCapsConcurrency is the limit the change above
// must NOT remove.
//
// The failure count and the in-flight reservation are separate budgets on one
// key. Only the first became conditional; every routed procedure runs an
// Argon2 hash or a ceremony write that takes SQLite's single writer lock, and
// that cost is what the concurrent cap protects, whatever the procedure
// proves.
func TestSpentFailureWindowStillCapsConcurrency(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpElevation, true, 2, 900)
	recordCredentialFailure(t, m, "usr_test123")
	recordCredentialFailure(t, m, "usr_test123")

	// Two admitted mutations, left IN FLIGHT.
	first, allowed, _, err := m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)
	second, allowed, _, err := m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)

	_, allowed, retryAfter, err := m.allow(context.Background(), beginElevationSpec, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed, "the concurrent cap stays unconditional")
	assert.Zero(t, retryAfter,
		"an in-flight denial owes no window: the reservations land within one handler latency")

	m.complete(first, nil)
	m.complete(second, nil)
	m.windowMu.Lock()
	assert.Empty(t, m.inFlight, "completed attempts release their reservations")
	m.windowMu.Unlock()
}

// The settings summary states what one unit of the budget is: an operator
// tuning email_change as a failures-only window would expect refused
// guesses to count, when every request that reaches the mail spends it (and
// oauth_anonymous counts admissions through allowWindowed for the same
// reason).
func TestLimitKeySummaryStatesTheCountedQuantity(t *testing.T) {
	t.Parallel()

	expected := map[Operation]string{
		OpElevation:          "failed attempts per window",
		OpEmailChange:        "mail-driving requests per window",
		OpOAuthAnonymous:     "admitted requests per window",
		OpWorkerRegistration: "admitted requests per window",
		OpWorkerApproval:     "wrong codes per window",
		OpCaptcha:            "captchas refused by reCAPTCHA v3 or Turnstile per window",
		OpLoginAnonymous:     "failed attempts per window",
		OpSoloPasswordSetup:  "attempts that reach the password hash per window",
	}
	for _, op := range KnownOperations() {
		want, recorded := expected[op]
		require.Truef(t, recorded, "state here what %q counts", op)
		key, ok := LimitKey(op)
		require.True(t, ok, "%s must have a settings key", op)
		assert.Contains(t, key.UI().Summary, want, string(op))
	}
}

// A route that states nothing about the window obeys it. A new route to an operation that
// counts failures would otherwise record them and never refuse anybody.
func TestSpentWindowRefusesARouteThatStatesNothing(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpWorkerApproval, true, 1, 900)
	route := procedureSpec{op: OpWorkerApproval}

	attempt, allowed, _, err := m.allow(t.Context(), route, "usr_test123")
	require.NoError(t, err)
	require.True(t, allowed)
	m.complete(attempt, auth.ErrNoSuchRegistrationCode)

	_, allowed, retryAfter, err := m.allow(t.Context(), route, "usr_test123")
	require.NoError(t, err)
	assert.False(t, allowed)
	assert.Positive(t, retryAfter)
}

// TestBudgetKeyFor pins which budget an operation counts against, and which
// requests it counts at all.
//
// The address branch is the one that matters for a published solo hub: keyed
// by user it would count nothing, because Login is the request that decides
// whether the caller gets a user.
func TestBudgetKeyFor(t *testing.T) {
	loginSpec := procedureOperations[leapmuxv1connect.AuthServiceLoginProcedure]
	elevationSpec := procedureOperations[leapmuxv1connect.UserServiceElevateSessionProcedure]

	remote := peer.WithClientIP(context.Background(), "192.168.1.24")

	t.Run("an address-keyed operation counts an unauthenticated caller", func(t *testing.T) {
		key, ok := budgetKeyFor(remote, newTestManager(t), loginSpec)
		require.True(t, ok, "an absent user is this operation's normal state, not a reason to admit")
		assert.Equal(t, "anonymous:192.168.1.24", key)
	})

	t.Run("an address-keyed operation counts on a solo hub too", func(t *testing.T) {
		key, ok := budgetKeyFor(remote, newTestManager(t), loginSpec)
		require.True(t, ok, "solo publishes addresses like any other hub, and has no captcha in front of Login")
		assert.Equal(t, "anonymous:192.168.1.24", key)
	})

	t.Run("one verified client IP uses one budget", func(t *testing.T) {
		second := peer.WithClientIP(context.Background(), "192.168.1.24")
		first, _ := budgetKeyFor(remote, newTestManager(t), loginSpec)
		other, _ := budgetKeyFor(second, newTestManager(t), loginSpec)
		assert.Equal(t, first, other, "a fresh connection per guess must not mint a fresh budget")
	})

	t.Run("an unaddressed caller shares one named budget", func(t *testing.T) {
		key, ok := budgetKeyFor(context.Background(), newTestManager(t), loginSpec)
		require.True(t, ok)
		assert.Equal(t, "anonymous:unknown", key, "an unknown address must not mean an unlimited one")
	})

	t.Run("a user-keyed operation stands down without a user", func(t *testing.T) {
		_, ok := budgetKeyFor(remote, newTestManager(t), elevationSpec)
		assert.False(t, ok, "auth produces the error for an unauthenticated call")
	})

	// The stand-down reads the CALLER, not the hub's mode. Only the identity
	// the solo rung admitted has no per-user abuse surface: one account,
	// reached with no credential to guess.
	t.Run("a user-keyed operation stands down for the solo rung's caller", func(t *testing.T) {
		ctx := auth.WithUser(remote, &auth.UserInfo{ID: userid.MustNew("usr_1"), Solo: true})
		_, ok := budgetKeyFor(ctx, newTestManager(t), elevationSpec)
		assert.False(t, ok, "one account, admitted with nothing presented, is nothing to budget")
	})

	// And a REAL session on that same solo hub is budgeted. A password-holding
	// solo hub signs its network callers in with an ordinary session, and
	// those callers can guess the password at ElevateSession like anybody
	// else -- keying on the hub's mode left the budget at nothing for exactly
	// the deployment the network-access feature creates.
	t.Run("a user-keyed operation counts a real session on a solo hub", func(t *testing.T) {
		ctx := auth.WithUser(remote, &auth.UserInfo{ID: userid.MustNew("usr_1")})
		key, ok := budgetKeyFor(ctx, newTestManager(t), elevationSpec)
		require.True(t, ok, "a session that signed in is a per-user abuse surface")
		assert.Equal(t, "usr_1", key)
	})

	t.Run("a user-keyed operation counts the user elsewhere", func(t *testing.T) {
		ctx := auth.WithUser(remote, &auth.UserInfo{ID: userid.MustNew("usr_1")})
		key, ok := budgetKeyFor(ctx, newTestManager(t), elevationSpec)
		require.True(t, ok)
		assert.Equal(t, "usr_1", key)
	})
}

// A wrong password must consume the window and a right one must clear it, or
// a person who mistypes twice carries that against their next sign-in.
//
// The clearing half runs a SUCCESS through complete(), which is the only thing
// that reaches the provesCredential branch. Without it, dropping
// provesCredential from Login's routing left this test green while every
// mistype an operator ever made counted against them for fifteen minutes.
func TestLoginAnonymousCountsFailuresAndClearsOnSuccess(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 2, 900)
	spec := procedureOperations[leapmuxv1connect.AuthServiceLoginProcedure]
	const key = "anonymous:192.168.1.24"

	wrongPassword := connect.NewError(connect.CodeUnauthenticated, "invalid credentials")

	for range 2 {
		att, allowed, _, err := m.allow(context.Background(), spec, key)
		require.NoError(t, err)
		require.True(t, allowed)
		m.complete(att, wrongPassword)
	}

	_, allowed, retryAfter, err := m.allow(context.Background(), spec, key)
	require.NoError(t, err)
	assert.False(t, allowed, "the third guess must be refused")
	assert.Positive(t, retryAfter)

	// A different address keeps its own budget: one attacker must not lock
	// the owner out of their own hub.
	_, allowed, _, err = m.allow(context.Background(), spec, "anonymous:10.0.0.9")
	require.NoError(t, err)
	assert.True(t, allowed)

	// And the SUCCESS half, on a window with room left so the reservation is
	// real: one mistype, then a right password, then TWO more mistypes must
	// still fit. Without the clearing they would not -- one plus two is over
	// a budget of two.
	fresh := "anonymous:10.0.0.30"
	att, allowed, _, err := m.allow(context.Background(), spec, fresh)
	require.NoError(t, err)
	require.True(t, allowed)
	m.complete(att, wrongPassword)

	att, allowed, _, err = m.allow(context.Background(), spec, fresh)
	require.NoError(t, err)
	require.True(t, allowed)
	m.complete(att, nil)

	for i := range 2 {
		att, allowed, _, err := m.allow(context.Background(), spec, fresh)
		require.NoError(t, err)
		require.Truef(t, allowed, "attempt %d must fit a window a successful sign-in cleared", i+1)
		m.complete(att, wrongPassword)
	}
}

// Only a wrong password counts. A captcha refusal or an unreachable store
// carries a different code, and counting those would let an attacker exhaust
// a shared address's budget without ever guessing.
func TestLoginAnonymousCountsOnlyAWrongPassword(t *testing.T) {
	spec := defaults[OpLoginAnonymous]
	assert.True(t, spec.spends(
		connect.NewError(connect.CodeUnauthenticated, "invalid credentials")))
	assert.False(t, spec.spends(nil))
	assert.False(t, spec.spends(
		connect.NewError(connect.CodeResourceExhausted, "captcha required")))
	assert.False(t, spec.spends(
		connect.NewError(connect.CodeUnavailable, "store down")))
	assert.False(t, spec.spends(errors.New("plain error")))
}

func TestInterceptorAdmitsOnceAndReleasesAfterTheHandler(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 1, 900)
	ctx := peer.WithClientIP(t.Context(), "192.0.2.1")
	spec := connect.Spec{Procedure: leapmuxv1connect.AuthServiceLoginProcedure, StreamType: connect.StreamTypeUnary}
	receives := 0
	stream := admissionTestStream{receive: func(any) error { receives++; return nil }}
	err := NewInterceptor(m)(func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
		for range 2 {
			require.NoError(t, stream.Receive(&leapmuxv1.LoginRequest{}))
			assert.EqualValues(t, 1, m.inFlight[windowKey{OpLoginAnonymous, anonymousBudgetKey(ctx)}])
		}
		otherCalled := false
		err := callLimitedLogin(ctx, m, admissionTestStream{receive: func(any) error { return nil }}, func() error {
			otherCalled = true
			return nil
		})
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
		assert.False(t, otherCalled)
		return connect.NewError(connect.CodeInvalidArgument, "invalid login")
	})(ctx, spec, stream)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Equal(t, 2, receives)
	assert.Empty(t, m.inFlight)
	require.NoError(t, callLimitedLogin(ctx, m, admissionTestStream{receive: func(any) error { return nil }}, func() error { return nil }))
}

func TestInterceptorDoesNotReserveForRejectedInput(t *testing.T) {
	for _, receiveErr := range []error{
		connect.NewError(connect.CodeInvalidArgument, "cannot decode request"),
		connect.NewError(connect.CodePermissionDenied, "captcha verification failed"),
	} {
		t.Run(receiveErr.Error(), func(t *testing.T) {
			m := newTestManager(t)
			upsertLimit(t, m, OpLoginAnonymous, true, 1, 900)
			called := false
			err := callLimitedLogin(peer.WithClientIP(t.Context(), "192.0.2.1"), m, admissionTestStream{receive: func(any) error {
				assert.Empty(t, m.inFlight, "decoding and verification must precede reservation")
				return receiveErr
			}}, func() error { called = true; return nil })
			assert.ErrorIs(t, err, receiveErr)
			assert.False(t, called)
			assert.Empty(t, m.inFlight)
			assert.Zero(t, m.windows.Len())
		})
	}
}

func TestInterceptorRetainsAnAdmissionDenial(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 1, 900)
	ctx := peer.WithClientIP(t.Context(), "192.0.2.1")
	held, allowed, _, err := m.allow(ctx, procedureOperations[leapmuxv1connect.AuthServiceLoginProcedure], anonymousBudgetKey(ctx))
	require.NoError(t, err)
	require.True(t, allowed)
	defer m.complete(held, nil)
	receives := 0
	err = NewInterceptor(m)(func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
		first := stream.Receive(&leapmuxv1.LoginRequest{})
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(first))
		assert.Same(t, first, stream.Receive(&leapmuxv1.LoginRequest{}))
		return first
	})(ctx, connect.Spec{Procedure: leapmuxv1connect.AuthServiceLoginProcedure, StreamType: connect.StreamTypeUnary}, admissionTestStream{receive: func(any) error { receives++; return nil }})
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	assert.Equal(t, 1, receives, "a refused call must not read another request")
	assert.EqualValues(t, 1, m.inFlight[windowKey{OpLoginAnonymous, anonymousBudgetKey(ctx)}])
}

func TestInterceptorPanicBeforeReceiveAcquiresNoReservation(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 1, 900)
	require.Panics(t, func() {
		_ = NewInterceptor(m)(func(context.Context, connect.Spec, connect.ServerStream) error { panic("before receive") })(
			peer.WithClientIP(t.Context(), "192.0.2.1"),
			connect.Spec{Procedure: leapmuxv1connect.AuthServiceLoginProcedure, StreamType: connect.StreamTypeUnary},
			admissionTestStream{receive: func(any) error { t.Fatal("unexpected receive"); return nil }})
	})
	assert.Empty(t, m.inFlight)
	assert.Zero(t, m.windows.Len())
}

// loginAs drives one sign-in through the real admission and completion. The
// budget counts one address, whatever username the caller gives.
func loginAs(t *testing.T, m *Manager, username string, outcome error) (allowed bool) {
	t.Helper()
	stream := admissionTestStream{receive: func(msg any) error {
		msg.(*leapmuxv1.LoginRequest).Username = username
		return nil
	}}
	err := callLimitedLogin(peer.WithClientIP(t.Context(), "192.0.2.24"), m, stream, func() error {
		allowed = true
		return outcome
	})
	if !allowed {
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	}
	return allowed
}

// An attacker with an account of their own must not buy new guesses at another
// account by signing in between them.
func TestLoginAnonymous_ASuccessForgivesOnlyItsOwnUsername(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 3, 900)
	wrong := connect.NewError(connect.CodeUnauthenticated, "invalid credentials")

	require.True(t, loginAs(t, m, "alice", wrong))
	require.True(t, loginAs(t, m, "mallory", nil))
	require.True(t, loginAs(t, m, "alice", wrong))
	require.True(t, loginAs(t, m, "mallory", nil))
	require.True(t, loginAs(t, m, "alice", wrong))
	assert.False(t, loginAs(t, m, "alice", nil), "three guesses at alice spend the budget, whatever mallory did between them")
	assert.False(t, loginAs(t, m, "mallory", nil), "the budget belongs to the address")
}

func TestLoginAnonymous_ASuccessForgivesItsOwnFailures(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpLoginAnonymous, true, 3, 900)
	wrong := connect.NewError(connect.CodeUnauthenticated, "invalid credentials")

	require.True(t, loginAs(t, m, "bob", wrong))
	require.True(t, loginAs(t, m, "alice", wrong))
	require.True(t, loginAs(t, m, " Alice", nil), "the letter case and the spaces around a username do not matter")
	require.True(t, loginAs(t, m, "alice", wrong))
	require.True(t, loginAs(t, m, "alice", wrong), "the failure before the sign-in is forgiven")
	assert.False(t, loginAs(t, m, "alice", wrong), "the failure of bob still counts")
}

// The window keeps the username of each failure, so its size must not depend on
// what the caller sends.
func TestLoginSubject_HasAFixedSize(t *testing.T) {
	t.Parallel()
	long := loginSubject(&leapmuxv1.LoginRequest{Username: strings.Repeat("a", 1<<20)})
	assert.Len(t, long, 32)
	assert.NotEqual(t, long, loginSubject(&leapmuxv1.LoginRequest{Username: "a"}))
	assert.Empty(t, loginSubject(&leapmuxv1.SignUpRequest{}))
}

func TestReserveCaptcha_LimitsFailuresOfOneAddress(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpCaptcha, true, 2, 900)
	ctx := peer.WithClientIP(t.Context(), "192.0.2.24")
	verify := func(ctx context.Context, failed bool) error {
		done, err := m.ReserveCaptcha(ctx)
		if err == nil {
			done(failed)
		}
		return err
	}
	for range 5 {
		require.NoError(t, verify(ctx, false), "a solved captcha never counts")
	}
	require.NoError(t, verify(ctx, true))
	require.NoError(t, verify(ctx, false))
	require.NoError(t, verify(ctx, true), "a solved captcha forgives nothing, so this is the second failure")
	err := verify(ctx, false)
	require.Error(t, err)
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	require.NoError(t, verify(peer.WithClientIP(t.Context(), "192.0.2.25"), false), "another address has its own budget")
}

// A burst must not pass before its first failure lands.
func TestReserveCaptcha_CountsVerificationsInFlight(t *testing.T) {
	m := newTestManager(t)
	upsertLimit(t, m, OpCaptcha, true, 2, 900)
	ctx := peer.WithClientIP(t.Context(), "192.0.2.24")
	first, err := m.ReserveCaptcha(ctx)
	require.NoError(t, err)
	second, err := m.ReserveCaptcha(ctx)
	require.NoError(t, err)
	_, err = m.ReserveCaptcha(ctx)
	require.Error(t, err)
	first(false)
	second(false)
	third, err := m.ReserveCaptcha(ctx)
	require.NoError(t, err, "both slots are free again")
	third(false)
}
