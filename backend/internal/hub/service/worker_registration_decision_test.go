package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func (e *regKeyEnv) approve(code, token string) error {
	_, err := e.mgmtClient.ApproveRegistration(authedReq(context.Background(), &leapmuxv1.ApproveRegistrationRequest{UserCode: code}, token))
	return err
}

func (e *regKeyEnv) deny(code, token string) error {
	_, err := e.mgmtClient.DenyRegistration(authedReq(context.Background(), &leapmuxv1.DenyRegistrationRequest{UserCode: code}, token))
	return err
}

func pollApproval(client leapmuxv1connect.WorkerConnectorServiceClient, key string) (*leapmuxv1.PollRegistrationApprovalResponse, error) {
	return client.PollRegistrationApproval(bearerReq(context.Background(), &leapmuxv1.PollRegistrationApprovalRequest{}, key))
}

func requireApprovedBy(t *testing.T, client leapmuxv1connect.WorkerConnectorServiceClient, key, username string) {
	t.Helper()
	polled, err := pollApproval(client, key)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_APPROVED, polled.GetState())
	assert.Equal(t, username, polled.GetApprovedBy())
}

// lostCommitStore reports an unknown commit outcome for one transaction, as PostgreSQL does
// when the client ends its request during the commit.
type lostCommitStore struct {
	store.TestableStore
	lose *atomic.Bool
	// rollBack ends that transaction without a commit.
	rollBack bool
}

func (s lostCommitStore) losing(run func(finish func(error) error) error) error {
	lost := s.lose.CompareAndSwap(true, false)
	err := run(func(err error) error {
		if err == nil && lost && s.rollBack {
			return context.Canceled
		}
		return err
	})
	if lost && (err == nil || s.rollBack) {
		return store.TransactionCommitResult(context.Canceled)
	}
	return err
}

func (s lostCommitStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.losing(func(finish func(error) error) error {
		return s.TestableStore.RunInTransaction(ctx, func(tx store.Store) error { return finish(fn(tx)) })
	})
}

func (s lostCommitStore) RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(store.Store) error) error {
	return s.losing(func(finish func(error) error) error {
		return s.TestableStore.RunInUserAuthTransaction(ctx, userID, func(tx store.Store) error { return finish(fn(tx)) })
	})
}

// The answer to an approval can get lost, and the user then clicks again. That repeat must
// not count as a wrong code, and it must not fail because the machine was faster.
func TestRegistrationApproval_TheSameUserApprovesAgain(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{rateLimits: true})
	token := env.login(t, "admin", "admin123")
	hubtestutil.CreateTestUser(t, env.store, "other", "secret-password")
	other := env.login(t, "other", "secret-password")
	limits, ok := ratelimit.DefaultLimits(ratelimit.OpWorkerApproval)
	require.True(t, ok)
	key := id.Generate()
	code := env.requestApproval(t, key).GetUserCode()

	for range limits.MaxAttempts + 1 {
		require.NoError(t, env.approve(code, token))
	}
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(env.approve(code, other)), "one code admits one account")
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(env.deny(code, token)), "a denial after the approval must not claim success")
	_, err := env.mgmtClient.GetRegistrationApproval(authedReq(context.Background(), &leapmuxv1.GetRegistrationApprovalRequest{UserCode: code}, token))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	requireApprovedBy(t, env.connectorClient, key, "admin")

	_, err = env.registerWithKey(t, key)
	require.NoError(t, err)
	require.NoError(t, env.approve(code, token))
	_, err = pollApproval(env.connectorClient, key)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "a used key waits for nothing")
}

// The Hub can commit the approval although the user got an error. The machine continues
// then, and a second approval succeeds.
func TestRegistrationApproval_ALostCommitAnswerStillApproves(t *testing.T) {
	t.Parallel()
	lose := new(atomic.Bool)
	st := lostCommitStore{TestableStore: hubtestutil.OpenTestStore(t).(store.TestableStore), lose: lose}
	env := regKeyEnvFromStore(t, st, testConfig(), nil, regKeyEnvOptions{}, nil)
	token := env.login(t, "admin", "admin123")
	key := id.Generate()
	code := env.requestApproval(t, key).GetUserCode()

	lose.Store(true)
	require.Error(t, env.approve(code, token))
	require.False(t, lose.Load(), "precondition: the approval lost its commit answer")
	requireApprovedBy(t, env.connectorClient, key, "admin")
	require.NoError(t, env.approve(code, token))
}

// slowWriteStore runs a hook before each write of a user.
type slowWriteStore struct {
	store.TestableStore
	beforeWrite func()
}

func (s *slowWriteStore) RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(store.Store) error) error {
	if s.beforeWrite != nil {
		s.beforeWrite()
	}
	return s.TestableStore.RunInUserAuthTransaction(ctx, userID, fn)
}

// The code can expire while the store writes the key. The machine must not give up then,
// because the user reads that the approval succeeded.
func TestRegistrationApproval_AnExpiryDuringTheWriteStillApproves(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	st := &slowWriteStore{TestableStore: hubtestutil.OpenTestStore(t).(store.TestableStore)}
	env := regKeyEnvFromStore(t, st, testConfig(), nil, regKeyEnvOptions{}, clock)
	token := env.login(t, "admin", "admin123")
	key := id.Generate()
	code := env.requestApproval(t, key).GetUserCode()
	var during leapmuxv1.RegistrationApprovalState
	var duringErr error
	st.beforeWrite = func() {
		clock.Advance(service.RegistrationApprovalTTL)
		polled, err := pollApproval(env.connectorClient, key)
		during, duringErr = polled.GetState(), err
	}

	require.NoError(t, env.approve(code, token))
	require.NoError(t, duringErr)
	assert.Equal(t, leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING, during)
	requireApprovedBy(t, env.connectorClient, key, "admin")
}

// The list of waiting machines lives in memory, and an approval lives in the store.
func TestRegistrationApproval_SurvivesARestartOfTheHub(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{})
	approved, waiting := id.Generate(), id.Generate()
	env.requestApproval(t, waiting)
	require.NoError(t, env.approve(env.requestApproval(t, approved).GetUserCode(), env.login(t, "admin", "admin123")))

	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(connectServer, service.NewWorkerConnectorService(service.WorkerConnectorServiceDeps{
		Store: env.store, Hasher: hubtestutil.TestSecretHasher(), Clock: quartz.NewReal(), QueuePool: sendq.NewMaxBytesPoolForTest(),
		DeregisterEffects: service.NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           servicetest.CredentialNotices(), Approvals: servicetest.RegistrationApprovals(),
	}))
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	restarted := workerhub.NewConnectorClient(server.Client(), server.URL)

	requireApprovedBy(t, restarted, approved, "admin")
	_, err := pollApproval(restarted, waiting)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// The machine must stop at once when its approval ends. It could only fail later, when it
// presents the key.
func TestRegistrationApproval_ARevokedKeyEndsTheWait(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{})
	key := id.Generate()
	require.NoError(t, env.approve(env.requestApproval(t, key).GetUserCode(), env.login(t, "admin", "admin123")))
	row, err := env.store.RegistrationKeys().GetByKeyHash(t.Context(), hubtestutil.TestSecretHasher().Hash(key))
	require.NoError(t, err)
	_, err = env.store.RegistrationKeys().AdminSoftDelete(t.Context(), row.ID)
	require.NoError(t, err)
	_, err = pollApproval(env.connectorClient, key)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// Two users approve one code and one of them denies it, all at once. Exactly one decision
// succeeds, and the machine reads that one.
func TestRegistrationApproval_ConcurrentDecisions(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), nil, regKeyEnvOptions{})
	hubtestutil.CreateTestUser(t, env.store, "other", "secret-password")
	admin, other := env.login(t, "admin", "admin123"), env.login(t, "other", "secret-password")
	for range 20 {
		key := id.Generate()
		code := env.requestApproval(t, key).GetUserCode()
		decisions := map[string]func() error{
			"admin": func() error { return env.approve(code, admin) },
			"other": func() error { return env.approve(code, other) },
			"":      func() error { return env.deny(code, admin) },
		}
		var mu sync.Mutex
		var succeeded []string
		var wg sync.WaitGroup
		for approver, decide := range decisions {
			wg.Go(func() {
				err := decide()
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					succeeded = append(succeeded, approver)
				} else {
					assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%v", err)
				}
			})
		}
		wg.Wait()
		require.Len(t, succeeded, 1)
		polled, err := pollApproval(env.connectorClient, key)
		require.NoError(t, err)
		want := leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_APPROVED
		if succeeded[0] == "" {
			want = leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_DENIED
		}
		require.Equal(t, want, polled.GetState())
		require.Equal(t, succeeded[0], polled.GetApprovedBy())
	}
}

// The Worker can exist although the store could not confirm its commit. The owner must
// learn about it in that case too, and only in that case.
func TestRegister_EmailsTheOwnerAfterALostCommitAnswer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rollBack bool
		emails   int
	}{
		"the Worker exists":     {false, 1},
		"the Worker is missing": {true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lose := new(atomic.Bool)
			env := newRegKeyEnv(t, testConfig(), seedSMTP, regKeyEnvOptions{connectorStore: func(st store.Store) store.Store {
				return lostCommitStore{TestableStore: st.(store.TestableStore), lose: lose, rollBack: tc.rollBack}
			}})
			require.NoError(t, env.store.Users().UpdateEmail(context.Background(), store.UpdateUserEmailParams{
				Email: "admin@example.com", EmailVerified: true, ID: env.adminID(t),
			}))
			created, err := env.mgmtClient.CreateRegistrationKey(authedReq(context.Background(), &leapmuxv1.CreateRegistrationKeyRequest{}, env.login(t, "admin", "admin123")))
			require.NoError(t, err)

			lose.Store(true)
			registered, err := env.connectorClient.Register(bearerReq(context.Background(), &leapmuxv1.RegisterRequest{
				Keys: workerkeystest.Keys(0x31), AttemptId: testAttemptID(t),
			}, created.GetRegistrationKey()))
			require.False(t, lose.Load(), "precondition: the registration lost its commit answer")
			if tc.rollBack {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				hubtestutil.RequireWorkerToken(t, env.store, registered.GetWorkerId(), registered.GetAuthToken())
			}
			require.True(t, env.notices.Wait(10*time.Second, "the notice did not end"))
			assert.Len(t, env.mailer.snapshot(), tc.emails)
		})
	}
}
