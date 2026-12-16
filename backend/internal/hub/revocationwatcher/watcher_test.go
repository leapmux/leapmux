package revocationwatcher_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/revocationwatcher"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func newBearerAuthHub(
	t *testing.T,
	st store.Store,
	validator *auth.TokenValidator,
) (leapmuxv1connect.AuthServiceClient, *auth.AuthContextRegistry) {
	t.Helper()
	mux := http.NewServeMux()
	interceptor, cache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, TokenValidator: validator})
	t.Cleanup(cache.Stop)
	authService := service.NewAuthService(servicetest.AuthServiceDeps(st, &config.Config{}, servicetest.NewSettingsManager(t, st), auth.NewCredentialLifecycleEffects(cache, nil, nil)))
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authService)
	connecthttp.Mount(mux, connectServer)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))), cache
}

func authenticateAPIBearer(
	ctx context.Context,
	client leapmuxv1connect.AuthServiceClient,
	bearer string,
) error {
	req := &leapmuxv1.GetCurrentUserRequest{}
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+bearer)
	_, err := client.GetCurrentUser(ctx, req)
	return err
}

type fakeCloser struct {
	mu                 sync.Mutex
	sessionClosed      []string
	bearerClosed       []string
	bearerRefs         []auth.BearerRef
	narrowedBearers    []string
	narrowedPolicyGens []int64
	userClosed         []string
	userGeneration     []int64
}

func (c *fakeCloser) CloseChannelsBySession(sessionID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sessionClosed = append(c.sessionClosed, sessionID)
	return 1
}

func (c *fakeCloser) CloseChannelsByBearer(ref auth.BearerRef) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bearerClosed = append(c.bearerClosed, ref.TokenID())
	c.bearerRefs = append(c.bearerRefs, ref)
	return 1
}

func (c *fakeCloser) CloseChannelsByBearerPolicyGeneration(ref auth.BearerRef, policyGen int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.narrowedBearers = append(c.narrowedBearers, ref.TokenID())
	c.narrowedPolicyGens = append(c.narrowedPolicyGens, policyGen)
	return 1
}

func (c *fakeCloser) CloseChannelsByUserRevocation(userID string, userAuthGeneration int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.userClosed = append(c.userClosed, userID)
	c.userGeneration = append(c.userGeneration, userAuthGeneration)
	return 1
}

func (*fakeCloser) RestampSessionGeneration(string, int64) {}

func (c *fakeCloser) sessionSnapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sessionClosed...)
}

func (c *fakeCloser) bearerSnapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.bearerClosed...)
}

func (c *fakeCloser) bearerRefSnapshot() []auth.BearerRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]auth.BearerRef(nil), c.bearerRefs...)
}

func (c *fakeCloser) narrowedBearerSnapshot() ([]string, []int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.narrowedBearers...), append([]int64(nil), c.narrowedPolicyGens...)
}

func (c *fakeCloser) userSnapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.userClosed...)
}

func (c *fakeCloser) userGenerationSnapshot() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.userGeneration...)
}

type envT struct {
	st       store.Store
	cache    *auth.AuthContextRegistry
	closer   *fakeCloser
	watcher  *revocationwatcher.Watcher
	userID   string
	workerID string
}

func setup(t *testing.T) *envT {
	return setupWithOptions(t)
}

func TestNewRequiresCredentialLifecycleEffects(t *testing.T) {
	assert.Panics(t, func() { revocationwatcher.New(nil, nil) })
}

func setupWithOptions(t *testing.T, opts ...revocationwatcher.Option) *envT {
	t.Helper()
	env := setupUnseededWithOptions(t, opts...)
	require.NoError(t, env.watcher.SeedCursor(context.Background()))
	t.Cleanup(func() {
		require.NoError(t, env.watcher.Close(context.Background()))
	})
	return env
}

func setupUnseeded(t *testing.T) *envT {
	return setupUnseededWithOptions(t)
}

func setupUnseededWithOptions(t *testing.T, opts ...revocationwatcher.Option) *envT {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	_, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(sc.Stop)

	closer := &fakeCloser{}
	opts = append([]revocationwatcher.Option{revocationwatcher.WithInterval(50 * time.Millisecond)}, opts...)
	w := revocationwatcher.New(st, auth.NewCredentialLifecycleEffects(sc, closer, nil), opts...)

	u, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)

	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(u.ID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	return &envT{
		st: st, cache: sc, closer: closer, watcher: w,
		userID: u.ID, workerID: workerID,
	}
}

func (e *envT) seedAPIToken(t *testing.T) string {
	t.Helper()
	tokenID := id.Generate()
	require.NoError(t, e.st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(e.userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "test",
		GrantedScopes:    authscope.NonAdminGrant().String(),
		SecretHash:       []byte("hash"),
	}))
	return tokenID
}

func (e *envT) seedDelegationToken(t *testing.T) string {
	t.Helper()
	tokenID := id.Generate()
	require.NoError(t, e.st.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            tokenID,
		UserID:        userid.MustNew(e.userID),
		WorkerID:      e.workerID,
		SecretHash:    []byte("hash"),
		ExpiresAt:     time.Now().Add(time.Hour),
	}))
	return tokenID
}

func TestWatcher_APITokenRotationEvictsRemoteCacheWithoutClosingChannels(t *testing.T) {
	env := setupUnseeded(t)
	validator, err := auth.NewTokenValidator(env.st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	localClient, localCache := newBearerAuthHub(t, env.st, validator)
	remoteClient, remoteCache := newBearerAuthHub(t, env.st, validator)
	env.watcher = revocationwatcher.New(
		env.st, auth.NewCredentialLifecycleEffects(remoteCache, env.closer, nil),
		revocationwatcher.WithInterval(50*time.Millisecond),
	)
	require.NoError(t, env.watcher.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, env.watcher.Close(context.Background())) })

	tokenID := id.Generate()
	oldAccessSecret := auth.MintAccessSecret()
	oldRefreshSecret := auth.MintAccessSecret()
	expiresAt := time.Now().Add(time.Hour)
	refreshExpiresAt := time.Now().Add(24 * time.Hour)
	require.NoError(t, env.st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               tokenID,
		UserID:           userid.MustNew(env.userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "remote-cache-test",
		GrantedScopes:    authscope.NonAdminGrant().String(),
		SecretHash:       validator.HashSecret(oldAccessSecret),
		RefreshHash:      validator.HashSecret(oldRefreshSecret),
		ExpiresAt:        &expiresAt,
		RefreshExpiresAt: &refreshExpiresAt,
	}))
	oldBearer := auth.FormatBearer(auth.BearerKindAPI, tokenID, oldAccessSecret)
	require.NoError(t, authenticateAPIBearer(context.Background(), localClient, oldBearer))
	require.NoError(t, authenticateAPIBearer(context.Background(), remoteClient, oldBearer))
	leaseCtx, cancelLease := context.WithCancel(context.Background())
	leaseRelease, outcome := remoteCache.RegisterAuthenticatedLease(context.Background(), &auth.UserInfo{
		ID: userid.MustNew(env.userID), Credential: auth.APICredential(tokenID),
	}, cancelLease)
	require.Equal(t, auth.LeaseGranted, outcome)
	t.Cleanup(leaseRelease)

	newExpiresAt := time.Now().Add(time.Hour)
	newRefreshExpiresAt := time.Now().Add(24 * time.Hour)
	previousRefreshExpiresAt := time.Now().Add(auth.RefreshReuseGrace)
	rotated, err := env.st.APITokens().RotateRefresh(context.Background(), store.RotateAPITokenRefreshParams{
		ID:                       tokenID,
		NewSecretHash:            validator.HashSecret(auth.MintAccessSecret()),
		NewExpiresAt:             &newExpiresAt,
		NewRefreshHash:           validator.HashSecret(auth.MintAccessSecret()),
		NewRefreshExpiresAt:      &newRefreshExpiresAt,
		PreviousRefreshHash:      validator.HashSecret(oldRefreshSecret),
		PreviousRefreshExpiresAt: &previousRefreshExpiresAt,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), rotated)

	localCache.EvictBearer(auth.NewBearerRef(auth.BearerKindAPI, tokenID))
	err = authenticateAPIBearer(context.Background(), localClient, oldBearer)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	require.NoError(t, authenticateAPIBearer(context.Background(), remoteClient, oldBearer),
		"remote Hub should remain stale until its watcher consumes the rotation event")

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	err = authenticateAPIBearer(context.Background(), remoteClient, oldBearer)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.Empty(t, env.closer.bearerSnapshot(), "routine refresh rotation must preserve open channels")
	select {
	case <-leaseCtx.Done():
		t.Fatal("routine refresh rotation canceled an existing authenticated lease")
	default:
	}
}

type publishFailStore struct {
	store.Store
	events store.RevocationEventStore
}

func (s publishFailStore) RevocationEvents() store.RevocationEventStore {
	return s.events
}

type publishFailRevocationEvents struct {
	store.RevocationEventStore
}

func (s publishFailRevocationEvents) PublishPending(context.Context, int32) (int64, error) {
	return 0, errors.New("forced publish failure")
}

type delayedAcquireRevocationEvents struct {
	store.RevocationEventStore
	delay time.Duration
}

func (s delayedAcquireRevocationEvents) AcquireHubRuntimeLease(
	ctx context.Context,
	p store.AcquireHubRuntimeLeaseParams,
) (int64, error) {
	time.Sleep(s.delay)
	return s.RevocationEventStore.AcquireHubRuntimeLease(ctx, p)
}

type cancelablePublishRevocationEvents struct {
	store.RevocationEventStore
	entered chan struct{}
	exited  chan struct{}
}

type cancelableAcquireRevocationEvents struct {
	store.RevocationEventStore
	entered chan struct{}
	exited  chan struct{}
}

func (s *cancelableAcquireRevocationEvents) AcquireHubRuntimeLease(
	ctx context.Context,
	_ store.AcquireHubRuntimeLeaseParams,
) (int64, error) {
	close(s.entered)
	<-ctx.Done()
	close(s.exited)
	return 0, ctx.Err()
}

func (s *cancelablePublishRevocationEvents) PublishPending(ctx context.Context, _ int32) (int64, error) {
	close(s.entered)
	<-ctx.Done()
	close(s.exited)
	return 0, ctx.Err()
}

type releaseDeadlineRevocationEvents struct {
	store.RevocationEventStore
	releaseBudget chan time.Duration
}

func (s *releaseDeadlineRevocationEvents) ReleaseHubRuntimeLease(
	ctx context.Context,
	holderID string,
) (int64, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		s.releaseBudget <- 0
	} else {
		s.releaseBudget <- time.Until(deadline)
	}
	return s.RevocationEventStore.ReleaseHubRuntimeLease(ctx, holderID)
}

func TestWatcher_PublishesGaplessSeqAndAppliesEvents(t *testing.T) {
	env := setup(t)
	apiToken := env.seedAPIToken(t)
	delegationToken := env.seedDelegationToken(t)
	loginResult, _, err := auth.Login(context.Background(), env.st, hubtestutil.TestSecretHasher(), "admin", hubtestutil.TestAdminPassword, auth.DefaultSessionDuration)
	require.NoError(t, err)
	sessionID := hubtestutil.SessionIDFromCookie(t, loginResult.Token)

	_, err = env.st.APITokens().Revoke(context.Background(), apiToken)
	require.NoError(t, err)
	_, err = env.st.Users().RevokeUserTokens(context.Background(), userid.MustNew(env.userID))
	require.NoError(t, err)
	_, err = env.st.DelegationTokens().Revoke(context.Background(), delegationToken)
	require.NoError(t, err)
	_, err = env.st.Sessions().Delete(context.Background(), sessionID)
	require.NoError(t, err)

	published, err := env.st.RevocationEvents().PublishPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, int64(4), published)
	events, err := env.st.RevocationEvents().ListPublishedAfter(context.Background(), 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 4)
	var userAuthGeneration int64
	for i, event := range events {
		assert.Equal(t, int64(i+1), event.Seq)
		if event.Event.Kind == store.RevocationEventKindUserTokens {
			userAuthGeneration = event.Event.UserAuthGeneration
		}
	}
	require.Positive(t, userAuthGeneration)

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.Equal(t, []string{sessionID}, env.closer.sessionSnapshot())
	assert.ElementsMatch(t, []auth.BearerRef{
		auth.NewBearerRef(auth.BearerKindAPI, apiToken),
		auth.NewBearerRef(auth.BearerKindDelegation, delegationToken),
	}, env.closer.bearerRefSnapshot())
	assert.Equal(t, []string{env.userID}, env.closer.userSnapshot())
	assert.Equal(t, []int64{userAuthGeneration}, env.closer.userGenerationSnapshot())
}

func TestWatcher_ConsumesAlreadyPublishedEventsWhenPublishFails(t *testing.T) {
	env := setupUnseeded(t)
	env.watcher = revocationwatcher.New(
		publishFailStore{
			Store:  env.st,
			events: publishFailRevocationEvents{RevocationEventStore: env.st.RevocationEvents()},
		},
		auth.NewCredentialLifecycleEffects(env.cache, env.closer, nil),
	)
	require.NoError(t, env.watcher.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, env.watcher.Close(context.Background())) })
	apiToken := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), apiToken)
	require.NoError(t, err)
	published, err := env.st.RevocationEvents().PublishPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), published)

	require.NoError(t, env.watcher.RunOnce(context.Background()))

	assert.Equal(t, []string{apiToken}, env.closer.bearerSnapshot())
}

func TestWatcher_LargeBurstIsProcessedInBoundedPages(t *testing.T) {
	env := setupWithOptions(t,
		revocationwatcher.WithPageSize(2),
		revocationwatcher.WithMaxEventsPerRun(5),
	)

	tokens := make([]string, 7)
	for i := range tokens {
		tokens[i] = env.seedAPIToken(t)
		_, err := env.st.APITokens().Revoke(context.Background(), tokens[i])
		require.NoError(t, err)
	}

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	firstRun := env.closer.bearerSnapshot()
	require.Len(t, firstRun, 5)

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.ElementsMatch(t, tokens, env.closer.bearerSnapshot())
}

func TestWatcher_SeedCursorPublishesAndSkipsPreStartEvents(t *testing.T) {
	env := setupUnseeded(t)
	historical := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), historical)
	require.NoError(t, err)

	require.NoError(t, env.watcher.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, env.watcher.Close(context.Background())) })
	maxSeq, err := env.st.RevocationEvents().MaxPublishedSeq(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(1), maxSeq)

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	require.Empty(t, env.closer.bearerSnapshot())

	fresh := env.seedAPIToken(t)
	_, err = env.st.APITokens().Revoke(context.Background(), fresh)
	require.NoError(t, err)
	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.Equal(t, []string{fresh}, env.closer.bearerSnapshot())
}

func TestWatcher_SeedCursorBoundsPublicationAndPreservesPostFenceEvents(t *testing.T) {
	env := setupUnseededWithOptions(t,
		revocationwatcher.WithPageSize(1),
		revocationwatcher.WithMaxEventsPerRun(2),
	)

	for range 5 {
		tokenID := env.seedAPIToken(t)
		_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
		require.NoError(t, err)
	}

	require.NoError(t, env.watcher.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, env.watcher.Close(context.Background())) })
	maxSeq, err := env.st.RevocationEvents().MaxPublishedSeq(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), maxSeq)

	fresh := env.seedAPIToken(t)
	_, err = env.st.APITokens().Revoke(context.Background(), fresh)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, env.watcher.RunOnce(context.Background()))
	}
	assert.Contains(t, env.closer.bearerSnapshot(), fresh)
}

func TestWatcher_SeedCursorRejectsSecondActiveHub(t *testing.T) {
	env := setupUnseeded(t)
	first := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(env.cache, env.closer, nil),
		revocationwatcher.WithLeaseDuration(time.Hour))
	require.NoError(t, first.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, first.Close(context.Background())) })

	second := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(nil, nil, nil),
		revocationwatcher.WithLeaseDuration(time.Hour))
	err := second.SeedCursor(context.Background())
	if err == nil {
		t.Cleanup(func() { require.NoError(t, second.Close(context.Background())) })
	}
	require.ErrorIs(t, err, store.ErrHubAlreadyRunning,
		"a live Hub lease must reject a second active Hub")

	require.NoError(t, first.Close(context.Background()))
	require.NoError(t, second.SeedCursor(context.Background()),
		"clean shutdown must allow immediate Hub handoff")
	t.Cleanup(func() { require.NoError(t, second.Close(context.Background())) })
}

func TestWatcher_StartLoopFiresOnSchedule(t *testing.T) {
	env := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env.watcher.StartLoop(ctx)

	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		s := env.closer.bearerSnapshot()
		return len(s) == 1 && s[0] == tokenID
	}, 2*time.Second, 25*time.Millisecond)
}

func TestWatcher_StartLoopContinuesAfterSaturatedBatch(t *testing.T) {
	env := setupWithOptions(t,
		revocationwatcher.WithPageSize(1),
		revocationwatcher.WithMaxEventsPerRun(2),
		revocationwatcher.WithInterval(time.Hour),
	)

	tokens := make([]string, 3)
	for i := range tokens {
		tokens[i] = env.seedAPIToken(t)
		_, err := env.st.APITokens().Revoke(context.Background(), tokens[i])
		require.NoError(t, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env.watcher.StartLoop(ctx)

	require.Eventually(t, func() bool {
		return len(env.closer.bearerSnapshot()) == len(tokens)
	}, time.Second, 10*time.Millisecond)
	assert.ElementsMatch(t, tokens, env.closer.bearerSnapshot())
}

func TestWatcher_NoOpsOnEmptyStream(t *testing.T) {
	env := setup(t)
	require.NoError(t, env.watcher.RunOnce(context.Background()))
	assert.Empty(t, env.closer.bearerSnapshot())
	assert.Empty(t, env.closer.userSnapshot())
}

type injectedRevocationStore struct {
	store.Store
	events store.RevocationEventStore
}

func (s injectedRevocationStore) RevocationEvents() store.RevocationEventStore { return s.events }

type unknownKindRevocationEvents struct {
	store.RevocationEventStore
	afterSeqs []int64
}

func (s *unknownKindRevocationEvents) ListPublishedAfter(
	_ context.Context,
	afterSeq int64,
	_ int32,
) ([]store.PublishedRevocationEvent, error) {
	s.afterSeqs = append(s.afterSeqs, afterSeq)
	if afterSeq >= 1 {
		// The lone unknown-kind event at seq 1 has been consumed; stream drained.
		return nil, nil
	}
	return []store.PublishedRevocationEvent{{
		Seq: 1,
		Event: store.RevocationEvent{
			ID: "future-event", Kind: 999, // an ordinal no RevocationEventKind declares
		},
	}}, nil
}

// RenewHubRuntimeLease always succeeds: this mock fabricates events that don't
// exist in the durable log, so persisting the post-skip cursor advance through
// the real store's renew (which reconciles cursor against the actual log) would
// spuriously report the lease lost. Stubbing it keeps the test focused on the
// unknown-kind SKIP without a fake events store implementing every lease method.
func (s *unknownKindRevocationEvents) RenewHubRuntimeLease(_ context.Context, _ store.RenewHubRuntimeLeaseParams) (bool, error) {
	return true, nil
}

func TestWatcher_SkipsUnknownEventKind(t *testing.T) {
	env := setupUnseeded(t)
	events := &unknownKindRevocationEvents{RevocationEventStore: env.st.RevocationEvents()}
	w := revocationwatcher.New(
		injectedRevocationStore{Store: env.st, events: events},
		auth.NewCredentialLifecycleEffects(nil, nil, nil),
	)
	require.NoError(t, w.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, w.Close(context.Background())) })

	// An unrecognized event kind is logged and skipped, NOT fatal: RunOnce
	// succeeds and the cursor advances past the bad row so the sole Hub keeps
	// serving instead of taking a full outage on one unprocessable event. The
	// first RunOnce reads the short (sub-limit) page and stops without a trailing
	// empty fetch (the drain short-circuit), having advanced the cursor to seq 1;
	// the SECOND RunOnce therefore lists from afterSeq == 1 -- proving the cursor
	// moved past the skip and the bad row is not re-processed.
	require.NoError(t, w.RunOnce(context.Background()))
	select {
	case err := <-w.Errors():
		t.Fatalf("unknown event kind must not signal a fatal watcher error, got %v", err)
	default:
	}
	require.NoError(t, w.RunOnce(context.Background()))
	require.Contains(t, events.afterSeqs, int64(1), "cursor must advance past the skipped unknown event")
}

func TestWatcher_TolerantOfNilCacheAndCloser(t *testing.T) {
	env := setupUnseeded(t)
	w := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(nil, nil, nil))
	require.NoError(t, w.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, w.Close(context.Background())) })

	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	require.NotPanics(t, func() {
		require.NoError(t, w.RunOnce(context.Background()))
	})
}

func TestWatcher_AdvancesDurableCursorAfterApplyingPage(t *testing.T) {
	env := setup(t)
	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	require.NoError(t, env.watcher.RunOnce(context.Background()))
	require.Equal(t, []string{tokenID}, env.closer.bearerSnapshot())

	deleted, err := env.st.Cleanup().CompactPublishedRevocationEvents(
		context.Background(),
		store.CompactRevocationEventsParams{
			Cutoff: time.Now().UTC().Add(time.Hour),
		},
	)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)
}

// A renewal that advances no row must self-fence the Hub when the lease cannot
// be taken back. ReacquireHubRuntimeLease reports ErrHubAlreadyRunning -- a
// rival holder, not this watcher's own still-live row. The lease-renewal
// heartbeat runs independently of event processing, so the self-fence fires even
// when the processing interval is far longer than the lease.
func TestWatcher_LeaseLossIsFatal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := &virtualLeaseEvents{refuseRenewal: true}
		w := revocationwatcher.New(injectedRevocationStore{events: events}, auth.NewCredentialLifecycleEffects(nil, nil, nil),
			revocationwatcher.WithLeaseDuration(time.Hour), revocationwatcher.WithInterval(24*time.Hour))
		require.NoError(t, w.SeedCursor(context.Background()))
		defer func() { require.NoError(t, w.Close(context.Background())) }()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.StartLoop(ctx)
		synctest.Wait()
		time.Sleep(time.Hour / 2)
		synctest.Wait()
		select {
		case err := <-w.Errors():
			require.ErrorIs(t, err, revocationwatcher.ErrLeaseLost)
		default:
			t.Fatal("watcher did not refuse the rival lease holder")
		}
		state := events.snapshot()
		assert.Positive(t, state.renewalAttempts)
		assert.Equal(t, 1, state.reacquisitions)
	})
}

// suspendedLeaseRevocationEvents shortens ONLY the durable lease the seed
// acquires, so the row in the database lapses while the watcher's in-memory
// deadline stays far in the future.
//
// That split is what a laptop suspend does for real. Go's monotonic clock is
// mach_absolute_time on darwin (CLOCK_MONOTONIC on Linux), and neither advances
// while the machine is asleep, so every local deadline and every time.Ticker
// freezes with the process. The database compares lease_expires_at against its
// own wall clock, which does not freeze. The machine wakes holding a local
// deadline that says the lease is live and a durable row that expired hours ago.
//
// Faking the clock instead is not possible here: the watcher's deadlines come
// from time.Now and its heartbeat from time.Ticker, and the durable side is
// SQLite's strftime('now'), which no Go-level seam can move.
type suspendedLeaseRevocationEvents struct {
	store.RevocationEventStore
	durableLease time.Duration
}

func (s suspendedLeaseRevocationEvents) AcquireHubRuntimeLease(
	ctx context.Context,
	p store.AcquireHubRuntimeLeaseParams,
) (int64, error) {
	p.LeaseDuration = s.durableLease
	return s.RevocationEventStore.AcquireHubRuntimeLease(ctx, p)
}

// suspendedLeaseDuration is the durable lease the suspend cases outlive. It is
// the same order as storetest's expiringLeaseDuration: long enough to survive
// the acquiring write, short enough to lapse inside the test.
const suspendedLeaseDuration = 25 * time.Millisecond

// A lease that lapsed while the process was suspended must be reacquired, not
// treated as a takeover. Nothing else holds the lease, so fencing the Hub here
// kills a desktop app that only went to sleep.
func TestWatcher_ReacquiresLeaseLapsedDuringSuspend(t *testing.T) {
	env := setupUnseeded(t)
	w := newSuspendedLeaseWatcher(t, env)
	t.Cleanup(func() { _ = w.Close(context.Background()) })

	// The suspend. The durable row lapses; the local deadline (a full
	// DefaultLeaseDuration out) does not, so the watcher wakes believing it
	// still holds the lease.
	time.Sleep(4 * suspendedLeaseDuration)

	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	require.NoError(t, w.RunOnce(context.Background()),
		"a lapsed lease that no rival holds must be reacquired, not fenced")
	select {
	case err := <-w.Errors():
		t.Fatalf("a suspend must not fence the Hub, got: %v", err)
	default:
	}
	assert.Equal(t, []string{tokenID}, env.closer.bearerSnapshot(),
		"the revocation published after the wake must still be applied")

	// The reacquired lease must be durable, not a local fiction: a rival can
	// only be refused if the row is live and held by this watcher again.
	_, err = env.st.RevocationEvents().AcquireHubRuntimeLease(
		context.Background(),
		store.AcquireHubRuntimeLeaseParams{HolderID: "rival", PublishLimit: 10, LeaseDuration: time.Hour},
	)
	require.ErrorIs(t, err, store.ErrHubAlreadyRunning,
		"recovery must re-take the durable lease, not just extend the local deadline")
}

// A recovery that leaves no breadcrumb is why the original bug report was a
// dead end: the only log line was the Hub stopping, and the holder ID it named
// appeared nowhere else. Pin the fields that make the next report diagnosable in
// one pass -- the acquisition that anchors the holder ID, and the two clock
// readings whose disagreement IS the suspend.
func TestWatcher_LogsTheLeaseLifecycleAndTheSuspendSignature(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	env := setupUnseeded(t)
	w := newSuspendedLeaseWatcher(t, env)

	require.Contains(t, logs.String(), "acquired the Hub runtime lease",
		"the holder ID must be anchored before it can appear in a fatal error")

	time.Sleep(4 * suspendedLeaseDuration)
	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)
	require.NoError(t, w.RunOnce(context.Background()))

	out := logs.String()
	assert.Contains(t, out, "reacquired a lease that lapsed")
	assert.Contains(t, out, "monotonic_remaining=",
		"both clock readings must be logged; their disagreement is what names a suspend")
	assert.Contains(t, out, "wall_remaining=")
	assert.Contains(t, out, "cursor=", "the cursor says which revocations were still owed")

	require.NoError(t, w.Close(context.Background()))
	assert.Contains(t, logs.String(), "released the Hub runtime lease",
		"a missing release is what fences the next launch until the lease TTL")
}

// A second Hub that took the lease during the lapse must still fence this one.
// That Hub owns the stream and may have consumed past this cursor, so recovery
// is refused and the Hub stops -- the distinction that keeps the suspend repair
// from also papering over a genuine takeover.
func TestWatcher_LeaseTakenDuringSuspendIsFatal(t *testing.T) {
	env := setupUnseeded(t)
	w := newSuspendedLeaseWatcher(t, env)
	t.Cleanup(func() { _ = w.Close(context.Background()) })

	time.Sleep(4 * suspendedLeaseDuration)

	// A rival Hub starts while this one is suspended and takes the lapsed lease.
	_, err := env.st.RevocationEvents().AcquireHubRuntimeLease(
		context.Background(),
		store.AcquireHubRuntimeLeaseParams{HolderID: "rival", PublishLimit: 10, LeaseDuration: time.Hour},
	)
	require.NoError(t, err)

	tokenID := env.seedAPIToken(t)
	_, err = env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	err = w.RunOnce(context.Background())
	require.ErrorIs(t, err, revocationwatcher.ErrLeaseLost,
		"a lease another Hub holds must not be reacquired")
	select {
	case fatal := <-w.Errors():
		require.ErrorIs(t, fatal, revocationwatcher.ErrLeaseLost)
	default:
		t.Fatal("a takeover must be signaled so the server fences")
	}
}

// Recovery keeps the cursor, so it must also prove the cursor is still
// replayable. When the events between the cursor and the surviving stream were
// compacted away, this Hub would silently never apply those revocations --
// worse than fencing. Fence.
func TestWatcher_CompactedGapAfterLapseIsFatal(t *testing.T) {
	// The local lease outlives the durable one by design, so the wake finds the
	// row gone while the local deadline is merely PAST ITS HALF-LIFE. That is
	// what makes the drained sweep below renew at all -- the renewal the database
	// refuses is this test's route into recovery, since the events it needs
	// compacted away are exactly the events that would otherwise drive one.
	//
	// A slow machine that overruns the sleep past the whole local lease reaches
	// the same recovery through checkLeaseLocked instead, so the assertions hold
	// either way.
	const localLease = time.Second
	env := setupUnseeded(t)
	w := newSuspendedLeaseWatcher(t, env, revocationwatcher.WithLeaseDuration(localLease))
	t.Cleanup(func() { _ = w.Close(context.Background()) })

	time.Sleep(localLease * 3 / 5)

	// While this watcher is suspended, revocations are published and then
	// compacted away -- what a rival Hub that consumed them and released its
	// lease leaves behind. The lease row is gone, so nothing blocks the
	// reacquisition; only the missing seq 1 reveals the loss.
	for range 2 {
		tokenID := env.seedAPIToken(t)
		_, revokeErr := env.st.APITokens().Revoke(context.Background(), tokenID)
		require.NoError(t, revokeErr)
	}
	_, err := env.st.RevocationEvents().PublishPending(context.Background(), 10)
	require.NoError(t, err)
	deleted, err := env.st.Cleanup().CompactPublishedRevocationEvents(
		context.Background(),
		store.CompactRevocationEventsParams{Cutoff: time.Now().UTC().Add(time.Hour)},
	)
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted, "the expired lease must stop bounding compaction")

	err = w.RunOnce(context.Background())
	require.ErrorIs(t, err, revocationwatcher.ErrLeaseLost,
		"a cursor that can no longer replay must fence rather than skip revocations")
	assert.Empty(t, env.closer.bearerSnapshot(), "no event may be applied from an unverified cursor")
	select {
	case fatal := <-w.Errors():
		require.ErrorIs(t, fatal, revocationwatcher.ErrLeaseLost)
	default:
		t.Fatal("a compacted gap must be signaled so the server fences")
	}
}

// blockingCloser blocks the first CloseChannelsByBearer until released, standing
// in for a wedged worker/frontend that stalls a channel teardown.
type blockingCloser struct {
	*fakeCloser
	entered     chan struct{}
	enterOnce   sync.Once
	block       chan struct{}
	releaseOnce sync.Once
}

func newBlockingCloser() *blockingCloser {
	return &blockingCloser{fakeCloser: &fakeCloser{}, entered: make(chan struct{}), block: make(chan struct{})}
}

func (c *blockingCloser) release() { c.releaseOnce.Do(func() { close(c.block) }) }

func (c *blockingCloser) CloseChannelsByBearer(ref auth.BearerRef) int {
	c.enterOnce.Do(func() { close(c.entered) })
	<-c.block
	return c.fakeCloser.CloseChannelsByBearer(ref)
}

// The revocation watcher must not hold its lease hostage to channel teardown: a
// wedged teardown (blocking well past the lease duration) must NOT self-fence
// the Hub, and the event must still complete once teardown unblocks. Before the
// decoupling, runOnce held w.lease.mu across teardown so the lease could not be
// renewed and the Hub self-fenced.
func TestWatcher_SlowTeardownDoesNotSelfFence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const leaseDuration = time.Hour
		events := &virtualLeaseEvents{}
		blocking := newBlockingCloser()
		w := revocationwatcher.New(injectedRevocationStore{events: events}, auth.NewCredentialLifecycleEffects(nil, blocking, nil),
			revocationwatcher.WithLeaseDuration(leaseDuration), revocationwatcher.WithInterval(24*time.Hour))
		require.NoError(t, w.SeedCursor(context.Background()))
		defer func() { blocking.release(); require.NoError(t, w.Close(context.Background())) }()
		const tokenID = "slow-teardown-token"
		events.publish(store.PublishedRevocationEvent{Seq: 1, Event: store.RevocationEvent{
			ID: "event-1", Kind: store.RevocationEventKindAPIToken, SubjectID: tokenID,
		}})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.StartLoop(ctx)
		synctest.Wait()
		select {
		case <-blocking.entered:
		default:
			t.Fatal("teardown never started")
		}
		time.Sleep(3 * leaseDuration)
		synctest.Wait()
		state := events.snapshot()
		assert.Positive(t, state.successfulRenewals, "heartbeat must renew while teardown is blocked")
		assert.Zero(t, state.reacquisitions, "a live heartbeat must not need lapse recovery")
		select {
		case err := <-w.Errors():
			t.Fatalf("watcher lost its lease: %v", err)
		default:
		}
		_, err := events.AcquireHubRuntimeLease(context.Background(), store.AcquireHubRuntimeLeaseParams{
			HolderID: "rival", PublishLimit: 10, LeaseDuration: time.Hour,
		})
		require.ErrorIs(t, err, store.ErrHubAlreadyRunning)
		blocking.release()
		synctest.Wait()
		assert.Equal(t, []string{tokenID}, blocking.bearerSnapshot())
		assert.EqualValues(t, 1, events.snapshot().cursor)
	})
}

func TestWatcher_CloseDuringSlowTeardownPreventsPostCloseRenewal(t *testing.T) {
	env := setupUnseeded(t)
	blocking := newBlockingCloser()
	w := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(env.cache, blocking, nil),
		revocationwatcher.WithLeaseDuration(time.Second),
		revocationwatcher.WithInterval(10*time.Millisecond),
	)
	require.NoError(t, w.SeedCursor(context.Background()))

	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)
	w.StartLoop(context.Background())

	select {
	case <-blocking.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("teardown never started")
	}

	closeCtx, cancelClose := context.WithCancel(context.Background())
	cancelClose()
	require.ErrorIs(t, w.Close(closeCtx), context.Canceled)
	blocking.release()

	select {
	case err := <-w.Errors():
		t.Fatalf("watcher touched the released lease after Close returned: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestWatcher_CloseCancelsPublicRunOnceWithoutWaiting(t *testing.T) {
	env := setupUnseeded(t)
	events := &cancelablePublishRevocationEvents{
		RevocationEventStore: env.st.RevocationEvents(),
		entered:              make(chan struct{}),
		exited:               make(chan struct{}),
	}
	w := revocationwatcher.New(
		injectedRevocationStore{Store: env.st, events: events},
		auth.NewCredentialLifecycleEffects(env.cache, env.closer, nil),
	)
	require.NoError(t, w.SeedCursor(context.Background()))

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	runErr := make(chan error, 1)
	go func() { runErr <- w.RunOnce(runCtx) }()
	select {
	case <-events.entered:
	case <-time.After(time.Second):
		t.Fatal("RunOnce never reached the store")
	}

	closeCtx, cancelClose := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancelClose()
	// Close cancels the RunOnce through operationsCtx and returns WITHOUT waiting
	// for the in-flight store mutation: only the owned loop is drained via
	// stopLoop, and a directly-invoked RunOnce (no production caller) unwinds on
	// its own via the cancelled context.
	require.NoError(t, w.Close(closeCtx))

	// The mutation unwinds (its context was cancelled) and RunOnce reports the
	// error -- but only after Close has already returned.
	require.Error(t, <-runErr)
	select {
	case <-events.exited:
	case <-time.After(time.Second):
		t.Fatal("RunOnce store mutation did not unwind after Close cancelled it")
	}
}

func TestWatcher_CloseCancelsAndDrainsConcurrentSeed(t *testing.T) {
	env := setupUnseeded(t)
	events := &cancelableAcquireRevocationEvents{
		RevocationEventStore: env.st.RevocationEvents(),
		entered:              make(chan struct{}),
		exited:               make(chan struct{}),
	}
	w := revocationwatcher.New(
		injectedRevocationStore{Store: env.st, events: events},
		auth.NewCredentialLifecycleEffects(env.cache, env.closer, nil),
	)

	seedErr := make(chan error, 1)
	go func() { seedErr <- w.SeedCursor(context.Background()) }()
	select {
	case <-events.entered:
	case <-time.After(time.Second):
		t.Fatal("SeedCursor never reached the store")
	}

	closeCtx, cancelClose := context.WithTimeout(context.Background(), time.Second)
	defer cancelClose()
	require.NoError(t, w.Close(closeCtx))
	select {
	case <-events.exited:
	default:
		t.Fatal("Close returned while lease acquisition was still running")
	}
	require.Error(t, <-seedErr)
}

func TestWatcher_CloseGivesLeaseReleaseFreshBudgetAfterSweepDrain(t *testing.T) {
	env := setupUnseeded(t)
	blocking := newBlockingCloser()
	events := &releaseDeadlineRevocationEvents{
		RevocationEventStore: env.st.RevocationEvents(),
		releaseBudget:        make(chan time.Duration, 1),
	}
	w := revocationwatcher.New(
		injectedRevocationStore{Store: env.st, events: events},
		auth.NewCredentialLifecycleEffects(env.cache, blocking, nil),
	)
	require.NoError(t, w.SeedCursor(context.Background()))

	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)
	runErr := make(chan error, 1)
	go func() { runErr <- w.RunOnce(context.Background()) }()
	select {
	case <-blocking.entered:
	case <-time.After(time.Second):
		t.Fatal("RunOnce never reached the lifecycle effect")
	}

	time.AfterFunc(75*time.Millisecond, blocking.release)
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelClose()
	require.NoError(t, w.Close(closeCtx))
	require.Error(t, <-runErr)

	remaining := <-events.releaseBudget
	require.Greater(t, remaining, 4*time.Second,
		"lease deletion needs a fresh cleanup budget after waiting for the sweep")
}

func TestWatcher_ClosedWatcherRejectsSeedAndStart(t *testing.T) {
	env := setupUnseeded(t)
	w := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(env.cache, env.closer, nil))
	require.NoError(t, w.Close(context.Background()))

	require.ErrorIs(t, w.SeedCursor(context.Background()), revocationwatcher.ErrClosed)
	require.ErrorIs(t, w.RunOnce(context.Background()), revocationwatcher.ErrClosed)
	w.StartLoop(context.Background())
	select {
	case err := <-w.Errors():
		t.Fatalf("StartLoop on a closed watcher must be a no-op, got: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWatcher_SeedRejectsRegistrationThatExceedsLocalLeaseBudget(t *testing.T) {
	env := setupUnseeded(t)
	delayedStore := publishFailStore{
		Store: env.st,
		events: delayedAcquireRevocationEvents{
			RevocationEventStore: env.st.RevocationEvents(),
			delay:                20 * time.Millisecond,
		},
	}
	w := revocationwatcher.New(delayedStore, auth.NewCredentialLifecycleEffects(nil, nil, nil),
		revocationwatcher.WithLeaseDuration(5*time.Millisecond))

	err := w.SeedCursor(context.Background())
	require.ErrorIs(t, err, revocationwatcher.ErrLeaseLost)

	replacement := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(nil, nil, nil))
	require.NoError(t, replacement.SeedCursor(context.Background()),
		"failed startup must release a lease it acquired before exceeding its local budget")
	t.Cleanup(func() { require.NoError(t, replacement.Close(context.Background())) })
}

func TestWatcher_CloseRemovesDurableConsumer(t *testing.T) {
	env := setupUnseeded(t)
	require.NoError(t, env.watcher.SeedCursor(context.Background()))
	t.Cleanup(func() { require.NoError(t, env.watcher.Close(context.Background())) })

	tokenID := env.seedAPIToken(t)
	_, err := env.st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)
	_, err = env.st.RevocationEvents().PublishPending(context.Background(), 10)
	require.NoError(t, err)
	compact := func() int64 {
		deleted, compactErr := env.st.Cleanup().CompactPublishedRevocationEvents(
			context.Background(),
			store.CompactRevocationEventsParams{Cutoff: time.Now().UTC().Add(time.Hour)},
		)
		require.NoError(t, compactErr)
		return deleted
	}

	require.Zero(t, compact(), "unacknowledged event must remain while the Hub lease is live")
	require.NoError(t, env.watcher.Close(context.Background()))
	require.Equal(t, int64(1), compact(), "graceful close must release the Hub cursor")
}

// --- AcquireLease: the retrying entry point a launch races a predecessor with ---

// acquireRivalRow takes the singleton lease for a rival holder, so a test can
// hold it against the watcher under test.
func acquireRivalRow(t *testing.T, st store.Store, duration time.Duration) {
	t.Helper()
	_, err := st.RevocationEvents().AcquireHubRuntimeLease(context.Background(), store.AcquireHubRuntimeLeaseParams{
		HolderID:      "rival-holder",
		LeaseDuration: duration,
	})
	require.NoError(t, err)
}

// A predecessor that releases while the wait runs must hand the lease over:
// AcquireLease acquires once the rival row is gone.
func TestAcquireLeaseGetsTheLeaseWhenTheRivalReleases(t *testing.T) {
	env := setupUnseeded(t)
	acquireRivalRow(t, env.st, time.Minute)
	release := func() { _, _ = env.st.RevocationEvents().ReleaseHubRuntimeLease(context.Background(), "rival-holder") }
	timer := time.AfterFunc(200*time.Millisecond, release)
	t.Cleanup(func() { timer.Stop(); release() })

	err := env.watcher.AcquireLease(context.Background(), 5*time.Second)

	require.NoError(t, err, "the released rival must hand the lease over")
}

// A predecessor's row that merely EXPIRES is not a holder any more: the
// acquisition succeeds once its TTL passes.
func TestAcquireLeaseGetsAnExpiredLease(t *testing.T) {
	env := setupUnseeded(t)
	acquireRivalRow(t, env.st, 300*time.Millisecond)

	err := env.watcher.AcquireLease(context.Background(), 5*time.Second)

	require.NoError(t, err, "the expired rival must hand the lease over")
}

// Zero and negative waits make ONE attempt: `leapmux hub`'s contract is to
// fail at once on a held lease, not to wait it out.
func TestAcquireLeaseWithNoWaitRefusesAtOnce(t *testing.T) {
	for _, wait := range []time.Duration{0, -time.Second} {
		env := setupUnseeded(t)
		acquireRivalRow(t, env.st, time.Minute)

		started := time.Now()
		err := env.watcher.AcquireLease(context.Background(), wait)

		require.ErrorIs(t, err, store.ErrHubAlreadyRunning)
		assert.Less(t, time.Since(started), time.Second,
			"a wait of %v must make one attempt, not retry", wait)
	}
}

// The wait budget is the give-up point: a rival that never releases ends in
// ErrHubAlreadyRunning.
func TestAcquireLeaseGivesUpAtTheDeadline(t *testing.T) {
	env := setupUnseeded(t)
	acquireRivalRow(t, env.st, time.Hour)

	err := env.watcher.AcquireLease(context.Background(), 300*time.Millisecond)

	require.ErrorIs(t, err, store.ErrHubAlreadyRunning)
}

// A caller that cancels the acquisition ends with the context error, and the
// rival row keeps its holder: nobody took it from underneath.
func TestAcquireLeaseEndsOnCancel(t *testing.T) {
	env := setupUnseeded(t)
	acquireRivalRow(t, env.st, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	err := env.watcher.AcquireLease(ctx, time.Hour)

	require.ErrorIs(t, err, ctx.Err(),
		"the cancelled acquisition must carry the context's own error")
	assert.Equal(t, "held", readLeaseHeld(t, env.st), "the rival must keep its hold")
}

// A store failure that is not a held lease is returned after one attempt: a
// retry cannot heal a broken store, and a retry storm would only bury the
// cause.
func TestAcquireLeaseDoesNotRetryAStoreFailure(t *testing.T) {
	env := setupUnseeded(t)
	env.st = failingAcquireStore{Store: env.st}
	w := revocationwatcher.New(env.st, auth.NewCredentialLifecycleEffects(nil, &fakeCloser{}, nil),
		revocationwatcher.WithInterval(50*time.Millisecond))

	err := w.AcquireLease(context.Background(), time.Minute)

	require.Error(t, err)
	assert.NotErrorIs(t, err, store.ErrHubAlreadyRunning,
		"a store failure must surface as itself, not as a held lease")
}

// readLeaseHeld answers whether the singleton lease row is held: a second
// watcher either takes it (no row, or an expired one) or is refused by the
// live holder.
func readLeaseHeld(t *testing.T, st store.Store) string {
	t.Helper()
	rival := revocationwatcher.New(st, auth.NewCredentialLifecycleEffects(nil, &fakeCloser{}, nil))
	if err := rival.SeedCursor(context.Background()); err != nil {
		return "held"
	}
	_, _ = st.RevocationEvents().ReleaseHubRuntimeLease(context.Background(), rival.HolderIDForTest())
	return "free"
}

// failingAcquireStore fails every lease acquisition with a non-running error.
type failingAcquireStore struct {
	store.Store
}

func (s failingAcquireStore) RevocationEvents() store.RevocationEventStore {
	return failingAcquireEvents{RevocationEventStore: s.Store.RevocationEvents()}
}

type failingAcquireEvents struct {
	store.RevocationEventStore
}

func (s failingAcquireEvents) AcquireHubRuntimeLease(_ context.Context, _ store.AcquireHubRuntimeLeaseParams) (int64, error) {
	return 0, errors.New("the store is broken")
}

func newSuspendedLeaseWatcher(t *testing.T, env *envT, opts ...revocationwatcher.Option) *revocationwatcher.Watcher {
	t.Helper()
	injected := injectedRevocationStore{Store: env.st, events: suspendedLeaseRevocationEvents{RevocationEventStore: env.st.RevocationEvents(), durableLease: suspendedLeaseDuration}}
	opts = append([]revocationwatcher.Option{revocationwatcher.WithInterval(time.Hour)}, opts...)
	w := revocationwatcher.New(injected, auth.NewCredentialLifecycleEffects(env.cache, env.closer, nil), opts...)
	require.NoError(t, w.SeedCursor(t.Context()))
	return w
}

// virtualLeaseEvents models only the stream and lease operations these
// scheduling tests exercise. Every timestamp uses the bubble's Go clock.
type virtualLeaseEvents struct {
	store.RevocationEventStore
	mu                 sync.Mutex
	holder             string
	expiresAt          time.Time
	cursor             int64
	event              *store.PublishedRevocationEvent
	refuseRenewal      bool
	renewalAttempts    int
	successfulRenewals int
	reacquisitions     int
}
type virtualLeaseSnapshot struct {
	cursor                                              int64
	renewalAttempts, successfulRenewals, reacquisitions int
}

func (s *virtualLeaseEvents) snapshot() virtualLeaseSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return virtualLeaseSnapshot{s.cursor, s.renewalAttempts, s.successfulRenewals, s.reacquisitions}
}
func (s *virtualLeaseEvents) publish(event store.PublishedRevocationEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.event = &event
}
func (s *virtualLeaseEvents) maxSeqLocked() int64 {
	if s.event == nil {
		return 0
	}
	return s.event.Seq
}
func (*virtualLeaseEvents) PublishPending(context.Context, int32) (int64, error) { return 0, nil }
func (s *virtualLeaseEvents) AcquireHubRuntimeLease(ctx context.Context, p store.AcquireHubRuntimeLeaseParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if s.holder != "" && time.Now().Before(s.expiresAt) {
		return 0, store.ErrHubAlreadyRunning
	}
	s.holder, s.expiresAt, s.cursor = p.HolderID, time.Now().Add(p.LeaseDuration), s.maxSeqLocked()
	return s.cursor, nil
}
func (s *virtualLeaseEvents) RenewHubRuntimeLease(ctx context.Context, p store.RenewHubRuntimeLeaseParams) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.renewalAttempts++
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.refuseRenewal || s.holder != p.HolderID || !time.Now().Before(s.expiresAt) || p.CursorSeq < s.cursor || p.CursorSeq > s.maxSeqLocked() {
		return false, nil
	}
	s.cursor, s.expiresAt = p.CursorSeq, time.Now().Add(p.LeaseDuration)
	s.successfulRenewals++
	return true, nil
}
func (s *virtualLeaseEvents) ReacquireHubRuntimeLease(ctx context.Context, p store.ReacquireHubRuntimeLeaseParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reacquisitions++
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.refuseRenewal || (s.holder != "" && s.holder != p.HolderID) {
		return store.ErrHubAlreadyRunning
	}
	if p.CursorSeq < 0 || p.CursorSeq > s.maxSeqLocked() {
		return store.ErrNotFound
	}
	s.holder, s.cursor, s.expiresAt = p.HolderID, p.CursorSeq, time.Now().Add(p.LeaseDuration)
	return nil
}
func (s *virtualLeaseEvents) ReleaseHubRuntimeLease(_ context.Context, holderID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder != holderID {
		return 0, nil
	}
	s.holder = ""
	return 1, nil
}
func (s *virtualLeaseEvents) ListPublishedAfter(ctx context.Context, after int64, limit int32) ([]store.PublishedRevocationEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.event == nil || s.event.Seq <= after || limit <= 0 {
		return nil, nil
	}
	return []store.PublishedRevocationEvent{*s.event}, nil
}
func (s *virtualLeaseEvents) MaxPublishedSeq(context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxSeqLocked(), nil
}
