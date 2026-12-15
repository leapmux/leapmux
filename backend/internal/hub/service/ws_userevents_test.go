package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/metrics"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	utiltest "github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

type testBearer struct {
	tv           *auth.TokenValidator
	sessionCache *auth.AuthContextRegistry
	kind         auth.BearerKind
	tokenID      string
	secret       string
}

func (b testBearer) authHeader() http.Header {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+auth.FormatBearer(b.kind, b.tokenID, b.secret))
	return hdr
}

func newBearerValidator(t *testing.T, st store.Store) (*auth.TokenValidator, *auth.AuthContextRegistry) {
	t.Helper()
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	_, sessionCache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher:  hubtestutil.TestSecretHasher(),
		Store:          st,
		TokenValidator: tv,
	})
	t.Cleanup(sessionCache.Stop)
	return tv, sessionCache
}

func newDelegationBearer(t *testing.T, st store.Store, userID string) testBearer {
	t.Helper()
	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	tv, sessionCache := newBearerValidator(t, st)
	tokenID := id.Generate()
	secret := auth.MintAccessSecret()
	require.NoError(t, st.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            tokenID,
		UserID:        userid.MustNew(userID),
		WorkerID:      workerID,
		SecretHash:    tv.HashSecret(secret),
		ExpiresAt:     time.Now().Add(time.Hour),
	}))
	return testBearer{
		tv:           tv,
		sessionCache: sessionCache,
		kind:         auth.BearerKindDelegation,
		tokenID:      tokenID,
		secret:       secret,
	}
}

func newScopedAPIBearer(t *testing.T, st store.Store, userID, grantedScopes string) testBearer {
	t.Helper()
	tv, sessionCache := newBearerValidator(t, st)
	tokenID := id.Generate()
	secret := auth.MintAccessSecret()
	expiresAt := time.Now().Add(time.Hour)
	require.NoError(t, st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		ID:               tokenID,
		UserID:           userid.MustNew(userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "scoped-test",
		GrantedScopes:    grantedScopes,
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		SecretHash:       tv.HashSecret(secret),
		ExpiresAt:        &expiresAt,
	}))
	return testBearer{
		tv:           tv,
		sessionCache: sessionCache,
		kind:         auth.BearerKindAPI,
		tokenID:      tokenID,
		secret:       secret,
	}
}

func dialUserEvents(t *testing.T, ctx context.Context, serverURL string, bearer testBearer, opts channelwire.UserEventsOptions) *websocket.Conn {
	t.Helper()
	wsURL, err := channelwire.UserEventsURL(serverURL, opts)
	require.NoError(t, err)
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
		HTTPHeader:   bearer.authHeader(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })
	return conn
}

func readWatchUserEvent(t *testing.T, ctx context.Context, conn *websocket.Conn) *leapmuxv1.WatchUserEvent {
	t.Helper()
	payload, err := channelwire.ReadFramedBytes(ctx, conn)
	require.NoError(t, err)
	var event leapmuxv1.WatchUserEvent
	require.NoError(t, proto.Unmarshal(payload, &event))
	return &event
}

func TestUserEvents_SubscriberClientIDCarriesNoSessionSecret(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, hubtestutil.TestAdminUsername, hubtestutil.TestAdminPassword)
	interceptor, contexts := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         env.store,
	})
	t.Cleanup(contexts.Stop)
	mux := http.NewServeMux()
	mux.Handle(contracts.WSRouteUserEvents, service.NewUserEventsHandler(
		env.store, hubtestutil.TestSecretHasher(), env.broadcaster, env.layoutEngine, contexts, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	))
	server := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterLayoutServiceHandler(server, service.NewLayoutService(env.store, env.layoutEngine, nil, nil))
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	header := http.Header{"Cookie": []string{auth.CookieName + "=" + token}}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+contracts.WSRouteUserEvents, &websocket.DialOptions{HTTPHeader: header})
	require.NoError(t, err)
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	event := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, event.GetBootstrap())

	client := leapmuxv1connect.NewLayoutServiceClient(connect.NewClient(connecthttp.NewTransport(httpServer.Client(), httpServer.URL)))
	snapshot, err := client.GetLayoutSnapshot(authedReq(ctx, &leapmuxv1.GetLayoutSnapshotRequest{}, token))
	require.NoError(t, err)
	for _, clientID := range []string{event.GetBootstrap().GetSubscriberClientId(), snapshot.GetSubscriberClientId()} {
		require.NotEmpty(t, clientID)
		require.True(t, strings.HasPrefix(clientID, "session:"))
		assert.NotContains(t, clientID, sessionCookieSecret(token))
	}
}

func TestUserEventsHandler_RevokingTheBearerClosesTheSubscription(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "revoke-sub-owner")
	bearer := newDelegationBearer(t, st, user.ID)
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{})
	boot := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, boot.GetBootstrap())

	bearer.sessionCache.EvictBearer(auth.NewBearerRef(bearer.kind, bearer.tokenID))
	_, err := channelwire.ReadFramedBytes(ctx, conn)
	require.Error(t, err)
}

func TestUserEventsHandler_RefusesBeyondThePerUserConnectionCap(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "conn-cap-owner")
	bearer := newDelegationBearer(t, st, user.ID)
	bearer.sessionCache.SetMaxConnectionsPerUser(1)
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	first := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{})
	require.NotNil(t, readWatchUserEvent(t, ctx, first).GetBootstrap())

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + contracts.WSRouteUserEvents
	second, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
		HTTPHeader:   bearer.authHeader(),
	})
	require.NoError(t, err)
	defer func() { _ = second.CloseNow() }()
	_, err = channelwire.ReadFramedBytes(ctx, second)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
	assert.Contains(t, err.Error(), "too_many_connections")
}

func TestUserEventsHandler_RefusesTheConnectWhenTheBudgetCannotHoldTheBootstrap(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "tiny-budget-owner")
	ownerUID := userid.MustNew(user.ID)
	wsSvc := service.NewWorkspaceService(st, nil)
	for i := range 20 {
		_, err := wsSvc.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{
			Title: strings.Repeat("W", 100) + string(rune('a'+i)),
		})
		require.NoError(t, err)
	}
	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	tinyPool := sendq.NewPool(sendq.PoolConfig{Capacity: 128, MinFloor: 128, MaxFloor: 128})
	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, tinyPool,
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{})
	_, err := channelwire.ReadFramedBytes(ctx, conn)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
}

func TestUserEventsHandler_LayoutJournalTopic(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "journal-topic-owner")
	ownerUID := userid.MustNew(user.ID)
	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	wsSvc := service.NewWorkspaceService(st, nil).WithBroadcaster(broadcaster)
	ownerCtx := auth.WithUser(t.Context(), &auth.UserInfo{ID: ownerUID})
	created, err := wsSvc.CreateWorkspace(ownerCtx, &leapmuxv1.CreateWorkspaceRequest{Title: "Journaled"})
	require.NoError(t, err)
	wsID := created.GetWorkspaceId()
	start, err := wsSvc.ReadLayoutEvents(ownerCtx, &leapmuxv1.ReadLayoutEventsRequest{WorkspaceId: wsID})
	require.NoError(t, err)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		Topics:            []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL},
		LayoutWorkspaceID: wsID,
		LayoutAfterCursor: start.GetCursor(),
	})

	_, err = wsSvc.RenameWorkspace(ownerCtx, &leapmuxv1.RenameWorkspaceRequest{WorkspaceId: wsID, Title: "Renamed"})
	require.NoError(t, err)

	evt := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, evt.GetLayoutEvents())
	require.Len(t, evt.GetLayoutEvents().GetRecords(), 1)
	assert.Equal(t, "Renamed", evt.GetLayoutEvents().GetRecords()[0].GetFact().GetWorkspace().GetTitle())
}

func TestUserEventsHandler_RejectsInvalidTopicsAndEnforcesAuthBeforeValidation(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "invalid-topics-owner")
	fullBearer := newScopedAPIBearer(t, st, user.ID, "workspace:read worker:read")
	noScopeBearer := newScopedAPIBearer(t, st, user.ID, "account:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, fullBearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(fullBearer.tv)

	// Invalid topic returns 400.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ws/userevents?topics=bogus", nil)
	req.Header = fullBearer.authHeader()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// layout_workspace_id without layout_journal topic returns 400.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ws/userevents?topics=workers&layout_workspace_id=ws1", nil)
	req.Header = fullBearer.authHeader()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Missing required scope returns 403 even with invalid cursor param.
	noScopeHandler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, noScopeBearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(noScopeBearer.tv)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ws/userevents?topics=layout_journal&layout_after_cursor=!!!", nil)
	req.Header = noScopeBearer.authHeader()
	noScopeHandler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestUserEventsHandler_CountsLightweightConnectsAndRefusals(t *testing.T) {
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "lw-metrics-owner")
	bearer := newScopedAPIBearer(t, st, user.ID, "worker:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	beforeOK := testutil.ToFloat64(metrics.UserEventsSubscribeTotal.WithLabelValues("lightweight", "no_state"))
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		Topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS},
	})
	broadcaster.Publish(userid.MustNew(user.ID), syncbus.Notification{Rev: 1, Domains: syncbus.DomainWorkers})
	evt := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, evt.GetDelta().GetWorkers())
	assert.Equal(t, beforeOK+1, testutil.ToFloat64(metrics.UserEventsSubscribeTotal.WithLabelValues("lightweight", "no_state")))
}

func TestUserEvents_ClientIDValidation(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "client-id-validation-owner")
	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	invalidClientIDs := []struct {
		name string
		raw  string
	}{
		{name: "colon", raw: "tab-1:prefs"},
		{name: "nul", raw: "tab-1%00bad"},
		{name: "invalid_utf8", raw: "%FF%FE"},
		{name: "too_long", raw: strings.Repeat("a", channelwire.MaxUserEventsClientIDBytes+1)},
	}
	for _, tc := range invalidClientIDs {
		t.Run(tc.name, func(t *testing.T) {
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + contracts.WSRouteUserEvents + "?" + contracts.WSParamClientID + "=" + tc.raw
			_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
				Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
				HTTPHeader:   bearer.authHeader(),
			})
			require.Error(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		})
	}
}

func TestUserEvents_UnifiedBootstrapAndCoalescedDeltas(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	user := storetest.SeedUser(t, st, "acct-sync-owner")
	ownerUID := userid.MustNew(user.ID)
	wsSvc := service.NewWorkspaceService(st, nil)
	ws1Resp, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{Title: "Alpha"})
	require.NoError(t, err)
	ws2Resp, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{Title: "Beta"})
	require.NoError(t, err)
	ws1, ws2 := ws1Resp.GetWorkspaceId(), ws2Resp.GetWorkspaceId()

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	fullBearer := newScopedAPIBearer(t, st, user.ID, "workspace:read workspace:write account:read worker:read")
	narrowBearer := newScopedAPIBearer(t, st, user.ID, "workspace:read")

	var workerOnline atomic.Bool
	workerOnline.Store(true)
	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  ownerUID,
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, fullBearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(fullBearer.tv).
		WithWorkerSnapshotter(func(_ context.Context, uid userid.UserID) ([]*leapmuxv1.Worker, error) {
			return []*leapmuxv1.Worker{{
				Id:           workerID,
				Online:       workerOnline.Load(),
				RegisteredBy: uid.String(),
			}}, nil
		})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	// Full-scope subscriber with client_id receives unified UserSyncBootstrap.
	conn := dialUserEvents(t, ctx, srv.URL, fullBearer, channelwire.UserEventsOptions{
		ClientID: "tab-sync-1",
	})
	first := readWatchUserEvent(t, ctx, conn)
	boot := first.GetBootstrap()
	require.NotNil(t, boot)
	assert.Equal(t, user.ID, boot.GetUserId())
	require.NotNil(t, boot.GetLayout())
	assert.Len(t, boot.GetLayout().GetWorkspaces(), 2)
	require.NotNil(t, boot.GetWorkspaces())
	assert.Len(t, boot.GetWorkspaces().GetWorkspaces(), 2)
	require.NotNil(t, boot.GetSections())
	assert.NotEmpty(t, boot.GetSections().GetSections())
	require.NotNil(t, boot.GetUserSettings())
	assert.NotEmpty(t, boot.GetUserSettings().GetValues())
	require.NotNil(t, boot.GetWorkers())
	require.Len(t, boot.GetWorkers().GetWorkers(), 1)
	assert.True(t, boot.GetWorkers().GetWorkers()[0].GetOnline())

	// Mutate sections with lane-scoped client_id and client_seq -> UserSyncDelta echoes ack.
	secSvc := service.NewSectionService(st).WithBroadcaster(broadcaster)
	_, err = secSvc.CreateSection(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateSectionRequest{
		Name:      "Pinned",
		Sidebar:   leapmuxv1.Sidebar_SIDEBAR_LEFT,
		ClientId:  "tab-sync-1:sections",
		ClientSeq: 4,
	})
	require.NoError(t, err)

	deltaEvt := readWatchUserEvent(t, ctx, conn)
	delta := deltaEvt.GetDelta()
	require.NotNil(t, delta)
	assert.Positive(t, delta.GetRev())
	assert.Equal(t, uint64(4), delta.GetAckedClientSeqs()["sections"])
	assert.Nil(t, delta.GetLayout(), "unchanged layout domain must be omitted")
	assert.Nil(t, delta.GetWorkspaces(), "unchanged workspaces domain must be omitted")
	require.NotNil(t, delta.GetSections())
	assert.Nil(t, delta.GetUserSettings(), "unchanged settings domain must be omitted")
	assert.Nil(t, delta.GetWorkers(), "unchanged workers domain must be omitted")

	// Profile & AdminSettings notifications respect scope & IsAdmin.
	broadcaster.Publish(ownerUID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainProfile | syncbus.AccountDomainAdminSettings,
	})
	acctChanged := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, acctChanged.GetAccountStateChanged())
	assert.Equal(t, leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE, acctChanged.GetAccountStateChanged().GetDomain())

	// Narrow subscriber (workspace:read only, filtered to ws1) omits user_settings & workers and filters workspaces & layout.
	narrowHandler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, narrowBearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(narrowBearer.tv)
	narrowSrv := httptest.NewServer(narrowHandler)
	t.Cleanup(narrowSrv.Close)

	narrowConn := dialUserEvents(t, ctx, narrowSrv.URL, narrowBearer, channelwire.UserEventsOptions{
		WorkspaceIDs: []string{ws1},
	})
	narrowBoot := readWatchUserEvent(t, ctx, narrowConn).GetBootstrap()
	require.NotNil(t, narrowBoot)
	require.NotNil(t, narrowBoot.GetLayout())
	var narrowLayoutWS []string
	for _, ws := range narrowBoot.GetLayout().GetWorkspaces() {
		narrowLayoutWS = append(narrowLayoutWS, ws.GetWorkspaceId())
	}
	assert.Contains(t, narrowLayoutWS, ws1)
	assert.NotContains(t, narrowLayoutWS, ws2)
	require.NotNil(t, narrowBoot.GetWorkspaces())
	require.Len(t, narrowBoot.GetWorkspaces().GetWorkspaces(), 1)
	assert.Equal(t, ws1, narrowBoot.GetWorkspaces().GetWorkspaces()[0].GetId())
	assert.Nil(t, narrowBoot.GetUserSettings(), "without account:read, user_settings must be omitted")
	assert.Nil(t, narrowBoot.GetWorkers(), "without worker:read, workers must be omitted")
}

func TestUserEvents_LightweightWorkersTopicBroadcasterAndShutdown(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "workers-broadcaster-owner")
	ownerUID := userid.MustNew(user.ID)
	bearer := newScopedAPIBearer(t, st, user.ID, "worker:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv).
		WithWorkerSnapshotter(func(_ context.Context, _ userid.UserID) ([]*leapmuxv1.Worker, error) {
			return []*leapmuxv1.Worker{{Id: "w-1", Online: true}}, nil
		})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		Topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS},
	})

	// Non-worker domains are ignored on topics=WORKERS.
	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 1, Domains: syncbus.DomainSections})
	// Worker domain delivers UserSyncDelta{Workers} without emitting a bootstrap frame.
	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 2, Domains: syncbus.DomainWorkers})
	evt := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, evt.GetDelta())
	require.NotNil(t, evt.GetDelta().GetWorkers())
	require.Len(t, evt.GetDelta().GetWorkers().GetWorkers(), 1)
	assert.Equal(t, "w-1", evt.GetDelta().GetWorkers().GetWorkers()[0].GetId())

	// Closing broadcaster closes WebSocket with StatusNormalClosure and zero spurious frames.
	broadcaster.Close()
	_, err := channelwire.ReadFramedBytes(ctx, conn)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusNormalClosure, websocket.CloseStatus(err))
}

// TestUserEvents_MultiHubSharedSQLSync verifies multi-Hub readiness: Hub 1
// serves /ws/userevents while Hub 2 executes LayoutService.ExecuteLayoutCommands
// against the same SQL store and SyncBroadcaster. Because neither Hub caches
// mutable layout state in RAM, Hub 1 immediately streams the committed layout
// delta and acked client_seq without any sticky-routing requirement.
func TestUserEvents_MultiHubSharedSQLSync(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	user := storetest.SeedUser(t, st, "multihub-sync-owner")
	ownerUID := userid.MustNew(user.ID)
	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read workspace:write")

	// Shared SyncBroadcaster (stands in for Redis Pub/Sub / Postgres LISTEN in multi-Hub).
	sharedBroadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(sharedBroadcaster.Close)

	// Hub 1: owns its own LayoutEngine and UserEventsHandler.
	engine1 := layout.NewEngine(st, sharedBroadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine1.Close)
	wsSvc1 := service.NewWorkspaceService(st, nil).WithBroadcaster(sharedBroadcaster)
	created, err := wsSvc1.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{Title: "Shared WS"})
	require.NoError(t, err)
	wsID := created.GetWorkspaceId()
	wsRow, err := st.Workspaces().GetByID(ctx, wsID)
	require.NoError(t, err)

	hub1Handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), sharedBroadcaster, engine1, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	hub1Srv := httptest.NewServer(hub1Handler)
	t.Cleanup(hub1Srv.Close)

	// Hub 2: completely separate LayoutEngine and LayoutService instance sharing only SQL + SyncBroadcaster.
	engine2 := layout.NewEngine(st, sharedBroadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine2.Close)
	hub2LayoutSvc := service.NewLayoutService(st, engine2, nil, nil)

	// Client connects /ws/userevents to Hub 1.
	conn := dialUserEvents(t, ctx, hub1Srv.URL, bearer, channelwire.UserEventsOptions{
		ClientID: "browser-tab-1",
	})
	boot := readWatchUserEvent(t, ctx, conn).GetBootstrap()
	require.NotNil(t, boot)
	var bootRootKind leapmuxv1.NodeKind
	for _, n := range boot.GetLayout().GetNodes() {
		if n.GetNodeId() == wsRow.RootNodeID {
			bootRootKind = n.GetKind()
		}
	}
	require.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, bootRootKind)

	// Client sends SplitTile RPC to Hub 2 (non-sticky!).
	execResp, err := hub2LayoutSvc.ExecuteLayoutCommands(
		auth.WithUser(ctx, sessionCaller(user.ID)),
		&leapmuxv1.ExecuteLayoutCommandsRequest{
			ClientId: "browser-tab-1:layout",
			Commands: []*leapmuxv1.LayoutCommandEnvelope{{
				IdempotencyKey: "split-on-hub-2",
				ClientSeq:      7,
				Command: &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_SplitTile{
						SplitTile: &leapmuxv1.SplitTileCommand{
							TileId:    wsRow.RootNodeID,
							Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
							ChildAId:  "child-left",
							ChildBId:  "child-right",
							Ratios:    []float64{0.5, 0.5},
						},
					},
				},
			}},
		},
	)
	require.NoError(t, err)
	require.Len(t, execResp.GetResults(), 1)
	require.NotNil(t, execResp.GetResults()[0].GetCommitted())
	assert.Equal(t, uint64(7), execResp.GetAckedClientSeq())

	// Hub 1 immediately delivers the SQL-read UserSyncDelta with the split nodes and acked_client_seqs["layout"]=7!
	deltaEvt := readWatchUserEvent(t, ctx, conn)
	delta := deltaEvt.GetDelta()
	require.NotNil(t, delta)
	assert.Greater(t, delta.GetRev(), boot.GetRev())
	assert.Equal(t, uint64(7), delta.GetAckedClientSeqs()["layout"])
	require.NotNil(t, delta.GetLayout())
	deltaNodes := make(map[string]*leapmuxv1.LayoutNodeRecord, len(delta.GetLayout().GetNodes()))
	for _, n := range delta.GetLayout().GetNodes() {
		deltaNodes[n.GetNodeId()] = n
	}
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, deltaNodes[wsRow.RootNodeID].GetKind())
	assert.Contains(t, deltaNodes, "child-left")
	assert.Contains(t, deltaNodes, "child-right")
}
