package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

// teardownEnv stands up a hub configured with bearer auth + the
// channelService→delegationHandler closer wiring so the
// "revoke a delegation token, watch the channel die" tests are
// faithful end-to-end.
type teardownEnv struct {
	store         store.Store
	validator     *auth.TokenValidator
	cache         *auth.AuthContextRegistry
	server        *httptest.Server
	channelMgr    *channelmgr.Manager
	channelSvc    *service.ChannelService
	workerMgr     *workermgr.Manager
	userID        string
	workerID      string
	workerAuthTok string
	// tabID is a tab that the worker hosts for the user, which a renewal must
	// state.
	tabID string
}

func setupTeardownEnv(t *testing.T) *teardownEnv {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)

	pepper := []byte("0123456789abcdef0123456789abcdef")
	tv, err := auth.NewTokenValidator(st, pepper)
	require.NoError(t, err)

	wMgr := workermgr.New(service.NewWorkerReachAuthorizer(st))
	cMgr := channelmgr.New(0)
	pendingReqs := workermgr.NewPendingRequests(func() time.Duration { return settings.DefaultTimeouts.APITimeout() })

	mux := http.NewServeMux()
	_, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, TokenValidator: tv})
	t.Cleanup(sc.Stop)

	channelSvc := service.NewChannelService(st, wMgr, cMgr, pendingReqs, sc)

	// The channel manager is the rescheduler, as in the hub's own wiring. A
	// renewal moves the expiry of a channel only through it.
	delegationHandler := service.NewWorkerDelegationHandler(
		st, tv, auth.NewCredentialLifecycleEffects(sc, channelSvc, cMgr))
	// A refused renewal polls for its tab until this deadline.
	delegationHandler.TabPropagationTimeout = 50 * time.Millisecond
	delegationHandler.TabPropagationStep = 5 * time.Millisecond
	delegationHandler.RegisterRoutes(mux)

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// Seed the user and the worker that the delegation rows belong to.
	ctx := context.Background()
	userID := id.Generate()
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "td-user-" + id.Generate()[:6],
	}))

	workerID := id.Generate()
	workerAuthTok := id.Generate()
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(workerAuthTok),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	_, tabID := seedHostedTab(t, st, userID, workerID)

	return &teardownEnv{
		store:         st,
		validator:     tv,
		cache:         sc,
		server:        srv,
		channelMgr:    cMgr,
		channelSvc:    channelSvc,
		workerMgr:     wMgr,
		userID:        userID,
		workerID:      workerID,
		workerAuthTok: workerAuthTok,
		tabID:         tabID,
	}
}

func (e *teardownEnv) seedDelegationRow(t *testing.T) (tokenID string) {
	t.Helper()
	return e.seedDelegationRowExpiringAt(t, time.Now().Add(time.Hour))
}

func (e *teardownEnv) seedDelegationRowExpiringAt(t *testing.T, expiresAt time.Time) (tokenID string) {
	t.Helper()
	tokenID = id.Generate()
	secret := auth.MintAccessSecret()
	require.NoError(t, e.store.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            tokenID,
		UserID:        userid.MustNew(e.userID),
		WorkerID:      e.workerID,
		SecretHash:    e.validator.HashSecret(secret),
		ExpiresAt:     expiresAt,
	}))
	return tokenID
}

// registerExpiringChannel registers a channel that a delegation bearer opened
// and schedules its expiry, as OpenChannel does after a handshake.
func (e *teardownEnv) registerExpiringChannel(t *testing.T, tokenID string, expiresAt time.Time) (channelID string) {
	t.Helper()
	channelID = id.Generate()
	deadline := auth.DeadlineAt(expiresAt)
	e.channelMgr.RegisterForWorkerConn(channelID, e.workerID, 0, e.userID, channelmgr.AuthInfo{
		Credential:          auth.DelegationCredential(tokenID, "worker-mint"),
		CredentialExpiresAt: deadline,
	}, nil)
	require.True(t, e.channelMgr.ScheduleExpiry(channelID, deadline, func(channelmgr.ClosedChannel) {}))
	return channelID
}

// channelExpiry reads the expiry that the channel manager holds for a channel.
func (e *teardownEnv) channelExpiry(t *testing.T, channelID string) time.Time {
	t.Helper()
	info, ok := e.channelMgr.GetChannelInfo(channelID)
	require.True(t, ok, "channel %s must exist", channelID)
	at, finite := info.AuthInfo.CredentialExpiresAt.At()
	require.True(t, finite, "channel %s must carry a finite expiry", channelID)
	return at
}

// renew posts a renewal of tokenID for the env's tab, with the given worker
// auth token.
func (e *teardownEnv) renew(t *testing.T, workerAuthTok, tokenID string) *http.Response {
	t.Helper()
	return postDelegationRoute(t, e.server.URL, "renew", workerAuthTok, map[string]string{"token_id": tokenID, "issued_for_tab_id": e.tabID})
}

// captureWorker registers a fake online worker that records every
// ConnectResponse the hub sends; tests assert the ChannelClose
// notification fires after a delegation revoke.
func (e *teardownEnv) captureWorker(t *testing.T) chan *leapmuxv1.ConnectResponse {
	t.Helper()
	ch := make(chan *leapmuxv1.ConnectResponse, 16)
	conn := workermgrtest.NewConnWithWrite(t, e.workerID, func(msg *leapmuxv1.ConnectResponse) error {
		ch <- msg
		return nil
	})
	_, _ = e.workerMgr.Register(conn)
	return ch
}

// TestWorkerDelegationRevoke_TearsDownOpenChannels is the headline
// test for the plan's "channel teardown on delegation revocation"
// hardening: an open channel that was authenticated by a delegation
// bearer must be removed the moment that bearer is revoked, and the
// owning worker must receive a ChannelClose notification — same
// payload it would see for a user-initiated CloseChannel.
func TestWorkerDelegationRevoke_TearsDownOpenChannels(t *testing.T) {
	t.Parallel()

	env := setupTeardownEnv(t)
	tokenID := env.seedDelegationRow(t)

	// Register a channel "as if" OpenChannel had succeeded for this
	// bearer. Going through the full OpenChannel flow would need a
	// running fake worker; the post-condition we care about is that
	// a registered bearer-keyed channel is dropped on revoke.
	channelID := id.Generate()
	env.channelMgr.RegisterForWorkerConn(channelID, env.workerID, 0, env.userID, channelmgr.AuthInfo{
		Credential: auth.DelegationCredential(tokenID, "worker-mint"),
	}, nil)
	require.True(t, env.channelMgr.Exists(channelID))

	workerSent := env.captureWorker(t)

	// Hit the revoke endpoint as the worker that minted the bearer.
	resp := postDelegationRoute(t, env.server.URL, "revoke", env.workerAuthTok, map[string]string{"token_id": tokenID})
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	// Channel is gone.
	assert.False(t, env.channelMgr.Exists(channelID), "channel must be torn down on bearer revoke")

	// Worker received a ChannelClose for the dropped channel.
	select {
	case msg := <-workerSent:
		cc := msg.GetChannelClose()
		require.NotNil(t, cc, "worker must receive ChannelCloseNotification")
		assert.Equal(t, channelID, cc.GetChannelId())
	case <-time.After(time.Second):
		require.Fail(t, "expected ChannelClose notification on the worker channel")
	}
}

// A renewal of a delegation token must move the expiry of each channel that the
// token opened. Without that, the hub closes the channel at the first expiry
// of the token, although the token itself stays valid.
func TestWorkerDelegationRenew_ExtendsOpenChannels(t *testing.T) {
	t.Parallel()

	env := setupTeardownEnv(t)
	firstExpiry := time.Now().Add(10 * time.Minute)
	tokenID := env.seedDelegationRowExpiringAt(t, firstExpiry)
	channelID := env.registerExpiringChannel(t, tokenID, firstExpiry)

	resp := env.renew(t, env.workerAuthTok, tokenID)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.True(t, env.channelMgr.Exists(channelID), "a renewal must keep the channel open")
	assert.WithinDuration(t, time.Now().Add(auth.DelegationTokenTTL), env.channelExpiry(t, channelID), time.Minute,
		"the channel must carry the renewed expiry, not the one of its handshake")
}

// A renewal that the hub refuses must leave the channels of the token as they
// are.
func TestWorkerDelegationRenew_ARefusedRenewalExtendsNothing(t *testing.T) {
	t.Parallel()

	env := setupTeardownEnv(t)
	firstExpiry := time.Now().Add(10 * time.Minute)
	tokenID := env.seedDelegationRowExpiringAt(t, firstExpiry)
	channelID := env.registerExpiringChannel(t, tokenID, firstExpiry)

	otherAuthTok := id.Generate()
	require.NoError(t, env.store.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            id.Generate(),
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(otherAuthTok),
		RegisteredBy:  userid.MustNew(env.userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	resp := env.renew(t, otherAuthTok, tokenID)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	require.True(t, env.channelMgr.Exists(channelID))
	assert.True(t, firstExpiry.Equal(env.channelExpiry(t, channelID)),
		"a refused renewal must keep the expiry of the channel")
}

// TestWorkerDelegationRevoke_LeavesOtherChannelsUntouched verifies the
// teardown is bearer-precise: a second channel held by an unrelated
// bearer (or a cookie session) must NOT be dropped.
func TestWorkerDelegationRevoke_LeavesOtherChannelsUntouched(t *testing.T) {
	t.Parallel()

	env := setupTeardownEnv(t)
	revokedToken := env.seedDelegationRow(t)
	otherToken := env.seedDelegationRow(t)

	revokedCh := id.Generate()
	otherBearerCh := id.Generate()
	cookieCh := id.Generate()

	env.channelMgr.RegisterForWorkerConn(revokedCh, env.workerID, 0, env.userID, channelmgr.AuthInfo{
		Credential: auth.DelegationCredential(revokedToken, "worker-mint"),
	}, nil)
	env.channelMgr.RegisterForWorkerConn(otherBearerCh, env.workerID, 0, env.userID, channelmgr.AuthInfo{
		Credential: auth.DelegationCredential(otherToken, "worker-mint"),
	}, nil)
	env.channelMgr.RegisterForWorkerConn(cookieCh, env.workerID, 0, env.userID, channelmgr.AuthInfo{}, nil)

	env.captureWorker(t)

	resp := postDelegationRoute(t, env.server.URL, "revoke", env.workerAuthTok, map[string]string{"token_id": revokedToken})
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	assert.False(t, env.channelMgr.Exists(revokedCh))
	assert.True(t, env.channelMgr.Exists(otherBearerCh), "other bearer's channel must survive")
	assert.True(t, env.channelMgr.Exists(cookieCh), "cookie channel must survive")
}

// TestChannelService_CloseChannelsByUserRevocationNotifiesWorkers verifies
// generation-aware credential rotation closes old channels and notifies workers.
func TestChannelService_CloseChannelsByUserRevocationNotifiesWorkers(t *testing.T) {
	t.Parallel()

	env := setupTeardownEnv(t)
	tokenID := env.seedDelegationRow(t)

	// Two channels for the user across two workers, plus a third
	// worker hosting a different user's channel.
	otherUserID := id.Generate()
	require.NoError(t, env.store.Users().Create(context.Background(), store.CreateUserParams{
		ID: otherUserID, Username: "other-" + id.Generate()[:6],
	}))

	chA := id.Generate()
	chB := id.Generate()
	chOther := id.Generate()
	workerA := env.workerID
	workerB := id.Generate()
	require.NoError(t, env.store.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID: workerB, AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()), RegisteredBy: userid.MustNew(env.userID),
		PublicKeys: storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	env.channelMgr.RegisterForWorkerConn(chA, workerA, 0, env.userID, channelmgr.AuthInfo{
		Credential: auth.DelegationCredential(tokenID, "worker-mint"),
	}, nil)
	env.channelMgr.RegisterForWorkerConn(chB, workerB, 0, env.userID, channelmgr.AuthInfo{}, nil)
	env.channelMgr.RegisterForWorkerConn(chOther, workerA, 0, otherUserID, channelmgr.AuthInfo{}, nil)

	closesA := make(chan *leapmuxv1.ConnectResponse, 4)
	closesB := make(chan *leapmuxv1.ConnectResponse, 4)
	connA := workermgrtest.NewConnWithWrite(t, workerA, func(msg *leapmuxv1.ConnectResponse) error {
		if msg.GetChannelClose() != nil {
			closesA <- msg
		}
		return nil
	})
	_, _ = env.workerMgr.Register(connA)
	connB := workermgrtest.NewConnWithWrite(t, workerB, func(msg *leapmuxv1.ConnectResponse) error {
		if msg.GetChannelClose() != nil {
			closesB <- msg
		}
		return nil
	})
	_, _ = env.workerMgr.Register(connB)

	closed := env.channelSvc.CloseChannelsByUserRevocation(env.userID, 1)
	assert.Equal(t, 2, closed, "both of the user's channels should be torn down")
	assert.False(t, env.channelMgr.Exists(chA))
	assert.False(t, env.channelMgr.Exists(chB))
	assert.True(t, env.channelMgr.Exists(chOther), "other user's channel must survive")

	// Both workers must have received their respective close.
	select {
	case msg := <-closesA:
		assert.Equal(t, chA, msg.GetChannelClose().GetChannelId())
	case <-time.After(time.Second):
		require.Fail(t, "worker A did not receive close")
	}
	select {
	case msg := <-closesB:
		assert.Equal(t, chB, msg.GetChannelClose().GetChannelId())
	case <-time.After(time.Second):
		require.Fail(t, "worker B did not receive close")
	}
}

// TestChannelService_CloseChannelsByBearer_EmptyTokenIDIsNoop pins the
// safety check at the hub layer: a buggy revoke path that passes ""
// must NOT match every cookie channel.
func TestChannelService_CloseChannelsByBearer_EmptyTokenIDIsNoop(t *testing.T) {
	t.Parallel()

	env := setupTeardownEnv(t)
	chCookie := id.Generate()
	env.channelMgr.RegisterForWorkerConn(chCookie, env.workerID, 0, env.userID, channelmgr.AuthInfo{}, nil)
	assert.Equal(t, 0, env.channelSvc.CloseChannelsByBearer(auth.NewBearerRef(auth.BearerKindAPI, "")))
	assert.True(t, env.channelMgr.Exists(chCookie))
}
