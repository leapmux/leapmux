package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/requestsource"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func (e *regKeyEnv) requestApproval(t *testing.T, key string) *leapmuxv1.RequestRegistrationApprovalResponse {
	t.Helper()
	resp, err := e.connectorClient.RequestRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.RequestRegistrationApprovalRequest{}, key))
	require.NoError(t, err)
	return resp
}

func (e *regKeyEnv) approvalState(t *testing.T, key string) leapmuxv1.RegistrationApprovalState {
	t.Helper()
	resp, err := e.connectorClient.PollRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.PollRegistrationApprovalRequest{}, key))
	require.NoError(t, err)
	return resp.GetState()
}

func TestRegistrationApproval_AnApprovedMachineRegisters(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, "admin", "admin123")
	key := id.Generate()

	asked := env.requestApproval(t, key)
	assert.Regexp(t, `^[A-Z0-9]{3}-[A-Z0-9]{3}$`, asked.GetUserCode())
	assert.Equal(t, env.server.URL+"/?registerWorker="+asked.GetUserCode(), asked.GetApprovalUrl())
	assert.InDelta(t, service.RegistrationApprovalTTL.Seconds(), asked.GetExpiresInSeconds(), 5)
	assert.EqualValues(t, service.RegistrationApprovalPollInterval.Seconds(), asked.GetPollIntervalSeconds())
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING, env.approvalState(t, key))
	_, err := env.registerWithKey(t, key)
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "a key must admit nothing before the approval")

	shown, err := env.mgmtClient.GetRegistrationApproval(authedReq(context.Background(), &leapmuxv1.GetRegistrationApprovalRequest{UserCode: asked.GetUserCode()}, token))
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", shown.GetIpAddress())
	assert.WithinDuration(t, time.Now(), shown.GetRequestedAt().AsTime(), time.Minute)

	approve := &leapmuxv1.ApproveRegistrationRequest{UserCode: asked.GetUserCode()}
	_, err = env.mgmtClient.ApproveRegistration(authedReq(context.Background(), approve, token))
	require.NoError(t, err)
	polled, err := env.connectorClient.PollRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.PollRegistrationApprovalRequest{}, key))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_APPROVED, polled.GetState())
	assert.Equal(t, "admin", polled.GetApprovedBy())
	registered, err := env.registerWithKey(t, key)
	require.NoError(t, err)
	worker, err := env.store.Workers().GetByID(context.Background(), registered.GetWorkerId())
	require.NoError(t, err)
	assert.Equal(t, env.adminID(t), worker.RegisteredBy)

	_, err = env.mgmtClient.ApproveRegistration(authedReq(context.Background(), approve, token))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// The user compares the origin with their own machine, so the Hub must not present a
// machine whose address it cannot read as its own computer. A client behind a proxy that
// appends to X-Forwarded-For can make its address unreadable.
func TestRegistrationApproval_ShowsWhereTheMachineAskedFrom(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), func(t *testing.T, set *settings.Manager) {
		require.NoError(t, set.Update(context.Background(), requestsource.KeyTrustedProxyRanges, []byte(`["127.0.0.1"]`)))
	}, regKeyEnvOptions{})
	token := env.login(t, "admin", "admin123")
	localSocket := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mux.ServeHTTP(w, r.WithContext(peer.WithLocalIPC(r.Context())))
	}))
	t.Cleanup(localSocket.Close)

	for name, tc := range map[string]struct {
		server          *httptest.Server
		forwardedFor    string
		ipAddress       string
		fromHubComputer bool
	}{
		"a proxy that forwards the address":          {env.server, "203.0.113.9", "203.0.113.9", false},
		"a proxy that forwards an unreadable header": {env.server, "garbage, 203.0.113.9", "", false},
		"the local socket":                           {localSocket, "", "", true},
	} {
		ctx, info := connect.NewClientContext(context.Background())
		info.RequestHeader().Set("Authorization", "Bearer "+id.Generate())
		if tc.forwardedFor != "" {
			info.RequestHeader().Set("X-Forwarded-For", tc.forwardedFor)
		}
		asked, err := workerhub.NewConnectorClient(tc.server.Client(), tc.server.URL).
			RequestRegistrationApproval(ctx, &leapmuxv1.RequestRegistrationApprovalRequest{})
		require.NoError(t, err, name)
		shown, err := env.mgmtClient.GetRegistrationApproval(authedReq(context.Background(), &leapmuxv1.GetRegistrationApprovalRequest{UserCode: asked.GetUserCode()}, token))
		require.NoError(t, err, name)
		assert.Equal(t, tc.ipAddress, shown.GetIpAddress(), name)
		assert.Equal(t, tc.fromHubComputer, shown.GetFromHubComputer(), name)
	}
}

func TestRegistrationApproval_ADeniedMachineCannotRegister(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	// A denial needs no recently proven factor, because it only refuses access.
	session, _ := hubtestutil.LoginWithoutWindow(t, env.store, hubtestutil.TestSecretHasher(), "admin", "admin123", auth.DefaultSessionDuration)
	key := id.Generate()
	asked := env.requestApproval(t, key)

	_, err := env.mgmtClient.DenyRegistration(authedReq(context.Background(), &leapmuxv1.DenyRegistrationRequest{UserCode: asked.GetUserCode()}, session.Token))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_DENIED, env.approvalState(t, key))
	_, err = env.mgmtClient.ApproveRegistration(authedReq(context.Background(), &leapmuxv1.ApproveRegistrationRequest{UserCode: asked.GetUserCode()}, env.login(t, "admin", "admin123")))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = env.registerWithKey(t, key)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// A copied session cookie alone must not add a Worker, because a Worker outlives the
// session and a password change.
func TestAdmittingAWorkerNeedsAProvenFactor(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	session, _ := hubtestutil.LoginWithoutWindow(t, env.store, hubtestutil.TestSecretHasher(), "admin", "admin123", auth.DefaultSessionDuration)
	key := id.Generate()
	asked := env.requestApproval(t, key)
	create := func() (*connect.CallInfo, error) {
		ctx, info := connect.NewClientContext(context.Background())
		_, err := env.mgmtClient.CreateRegistrationKey(authedReq(ctx, &leapmuxv1.CreateRegistrationKeyRequest{}, session.Token))
		return info, err
	}
	approve := func() (*connect.CallInfo, error) {
		ctx, info := connect.NewClientContext(context.Background())
		_, err := env.mgmtClient.ApproveRegistration(authedReq(ctx, &leapmuxv1.ApproveRegistrationRequest{UserCode: asked.GetUserCode()}, session.Token))
		return info, err
	}

	info, err := create()
	assertElevationRequired(t, info, err)
	info, err = approve()
	assertElevationRequired(t, info, err)
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING, env.approvalState(t, key),
		"the refused approval must leave the machine waiting, so that the retry after the step-up works")

	session.Token = env.login(t, "admin", "admin123") // A new sign-in proves a factor.
	_, err = create()
	require.NoError(t, err)
	_, err = approve()
	require.NoError(t, err)
	_, err = env.registerWithKey(t, key)
	assert.NoError(t, err)
}

func TestRegistrationApproval_RefusesACallerWithoutAUsableKey(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	_, err := env.connectorClient.RequestRegistrationApproval(context.Background(), &leapmuxv1.RequestRegistrationApprovalRequest{})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = env.connectorClient.RequestRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.RequestRegistrationApprovalRequest{}, id.Generate()[:39]))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = env.connectorClient.PollRegistrationApproval(context.Background(), &leapmuxv1.PollRegistrationApprovalRequest{})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = env.connectorClient.PollRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.PollRegistrationApprovalRequest{}, id.Generate()))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestRegistrationApproval_TheDecisionNeedsASignedInUser(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	code := env.requestApproval(t, id.Generate()).GetUserCode()
	ctx := context.Background()
	_, err := env.mgmtClient.GetRegistrationApproval(ctx, &leapmuxv1.GetRegistrationApprovalRequest{UserCode: code})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = env.mgmtClient.ApproveRegistration(ctx, &leapmuxv1.ApproveRegistrationRequest{UserCode: code})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = env.mgmtClient.DenyRegistration(ctx, &leapmuxv1.DenyRegistrationRequest{UserCode: code})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestRegistrationApproval_AnUnknownOrEmptyCode(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, "admin", "admin123")
	env.requestApproval(t, id.Generate())
	for _, code := range []string{"", "-", "AAA-AA", "not a code"} {
		_, err := env.mgmtClient.GetRegistrationApproval(authedReq(context.Background(), &leapmuxv1.GetRegistrationApprovalRequest{UserCode: code}, token))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%q", code)
		_, err = env.mgmtClient.ApproveRegistration(authedReq(context.Background(), &leapmuxv1.ApproveRegistrationRequest{UserCode: code}, token))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%q", code)
	}
}

func TestRegister_EmailsTheOwnerAboutTheNewWorker(t *testing.T) {
	t.Parallel()
	for name, verified := range map[string]bool{"verified address": true, "unverified address": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := setupRegKeyEnv(t)
			require.NoError(t, env.store.Users().UpdateEmail(context.Background(), store.UpdateUserEmailParams{
				Email: "admin@example.com", EmailVerified: verified, ID: env.adminID(t),
			}))
			created, err := env.mgmtClient.CreateRegistrationKey(authedReq(context.Background(), &leapmuxv1.CreateRegistrationKeyRequest{}, env.login(t, "admin", "admin123")))
			require.NoError(t, err)
			_, err = env.registerWithKey(t, id.Generate())
			require.Error(t, err)
			registered, err := env.registerWithKey(t, created.GetRegistrationKey())
			require.NoError(t, err)
			require.True(t, env.notices.Wait(10*time.Second, "the notice did not end"))

			sent := env.mailer.snapshot()
			if !verified {
				assert.Empty(t, sent)
				return
			}
			require.Len(t, sent, 1, "one email for the registration, and none for the refused key")
			assert.Equal(t, "admin@example.com", sent[0].To)
			assert.Contains(t, sent[0].Body, registered.GetWorkerId())
			assert.Contains(t, sent[0].Body, "127.0.0.1")
		})
	}
}

// dropAfterCommitStore ends the request of the client as soon as a transaction commits.
type dropAfterCommitStore struct {
	store.Store
	dropClient context.CancelFunc
}

func (s dropAfterCommitStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	if err := s.Store.RunInTransaction(ctx, fn); err != nil {
		return err
	}
	s.dropClient()
	<-ctx.Done()
	return nil
}

// Whoever took over the account must not suppress the notice about their Worker by
// ending the request when the Worker exists.
func TestRegister_EmailsTheOwnerAlsoWhenTheClientDrops(t *testing.T) {
	t.Parallel()
	ctx, dropClient := context.WithCancel(context.Background())
	defer dropClient()
	env := newRegKeyEnv(t, testConfig(), seedSMTP, regKeyEnvOptions{connectorStore: func(st store.Store) store.Store {
		return dropAfterCommitStore{Store: st, dropClient: dropClient}
	}})
	require.NoError(t, env.store.Users().UpdateEmail(context.Background(), store.UpdateUserEmailParams{
		Email: "admin@example.com", EmailVerified: true, ID: env.adminID(t),
	}))
	created, err := env.mgmtClient.CreateRegistrationKey(authedReq(context.Background(), &leapmuxv1.CreateRegistrationKeyRequest{}, env.login(t, "admin", "admin123")))
	require.NoError(t, err)

	_, err = env.connectorClient.Register(bearerReq(ctx, &leapmuxv1.RegisterRequest{
		Keys: workerkeystest.Keys(0x31), AttemptId: testAttemptID(t),
	}, created.GetRegistrationKey()))
	require.Equal(t, connect.CodeCanceled, connect.CodeOf(err))
	env.server.Close() // Waits until the handler returns.
	require.True(t, env.notices.Wait(10*time.Second, "the notice did not end"))

	sent := env.mailer.snapshot()
	require.Len(t, sent, 1)
	assert.Equal(t, "admin@example.com", sent[0].To)
}

// A connector without the list, as in a test Hub, says so instead of a panic.
func TestRegistrationApproval_AConnectorWithoutTheList(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{withoutApprovals: true})
	_, err := env.connectorClient.RequestRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.RequestRegistrationApprovalRequest{}, id.Generate()))
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
	_, err = env.connectorClient.PollRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.PollRegistrationApprovalRequest{}, id.Generate()))
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
}

// Whoever approves a code gets a Worker on the machine that shows it. So a user must not
// be able to try many codes, on any of the three procedures, and a right code must not
// give them new attempts.
func TestRegistrationApproval_LimitsWrongCodes(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{rateLimits: true})
	token := env.login(t, "admin", "admin123")
	own := env.requestApproval(t, id.Generate()).GetUserCode()
	get := func(code string) error {
		_, err := env.mgmtClient.GetRegistrationApproval(authedReq(context.Background(), &leapmuxv1.GetRegistrationApprovalRequest{UserCode: code}, token))
		return err
	}
	attempts := []func(code string) error{
		get,
		func(code string) error {
			_, err := env.mgmtClient.ApproveRegistration(authedReq(context.Background(), &leapmuxv1.ApproveRegistrationRequest{UserCode: code}, token))
			return err
		},
		func(code string) error {
			_, err := env.mgmtClient.DenyRegistration(authedReq(context.Background(), &leapmuxv1.DenyRegistrationRequest{UserCode: code}, token))
			return err
		},
	}
	limits, ok := ratelimit.DefaultLimits(ratelimit.OpWorkerApproval)
	require.True(t, ok)
	for i := range limits.MaxAttempts {
		require.NoError(t, get(own), "a right code costs no attempt")
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(attempts[int(i)%len(attempts)]("wrong")))
	}
	for _, attempt := range attempts {
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(attempt(own)))
	}

	hubtestutil.CreateTestUser(t, env.store, "other", "secret-password")
	token = env.login(t, "other", "secret-password")
	assert.NoError(t, get(own), "the limit of one user must not stop another user")
}

func TestRegistrationApproval_LimitsTheRequestsOfOneAddress(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{rateLimits: true})
	limits, ok := ratelimit.DefaultLimits(ratelimit.OpWorkerRegistration)
	require.True(t, ok)
	key := id.Generate()
	for range limits.MaxAttempts {
		env.requestApproval(t, key)
	}
	_, err := env.connectorClient.RequestRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.RequestRegistrationApprovalRequest{}, key))
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING, env.approvalState(t, key),
		"a machine that already waits must still read its decision")
}
