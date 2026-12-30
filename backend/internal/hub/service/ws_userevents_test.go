package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/sections"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/mysql"
	"github.com/leapmux/leapmux/internal/hub/store/postgres"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	hubwebauthn "github.com/leapmux/leapmux/internal/hub/webauthn"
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

func issueScopedAPIBearer(t *testing.T, st store.Store, tv *auth.TokenValidator, sessionCache *auth.AuthContextRegistry, userID, grantedScopes string) testBearer {
	t.Helper()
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

func newScopedAPIBearer(t *testing.T, st store.Store, userID, grantedScopes string) testBearer {
	t.Helper()
	tv, sessionCache := newBearerValidator(t, st)
	return issueScopedAPIBearer(t, st, tv, sessionCache, userID, grantedScopes)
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
	for range 20 {
		_, err := wsSvc.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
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

func TestUserEvents_LayoutSyncIncludesReplacementCloseFact(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "replace-sync-owner")
	owner := userid.MustNew(user.ID)
	workerID := id.Generate()
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID: workerID, AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy: owner, PublicKeys: storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	wsSvc := service.NewWorkspaceService(st, nil)
	created, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, sessionCaller(user.ID)), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	wsID := created.GetWorkspace().GetId()
	publication := func(tabID string) *leapmuxv1.TabPublication {
		return &leapmuxv1.TabPublication{
			TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
			InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			Creation: &leapmuxv1.TabCreation{
				TabId: tabID,
				Placement: &leapmuxv1.TabPlacement{
					WorkspaceId: wsID,
					Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
					Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				},
			},
		}
	}
	source, successor := id.Generate(), id.Generate()
	published, err := engine.PublishTab(ctx, owner, workerID, publication(source), nil)
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished())

	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read worker:read")
	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{LayoutSync: "full", ClientID: "replacement-client"})
	require.NotNil(t, readWatchUserEvent(t, ctx, conn).GetBootstrap().GetLayoutSync())

	replaced, err := engine.ReplacePublishedTab(ctx, owner, workerID, &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId: source, Publication: publication(successor),
	})
	require.NoError(t, err)
	delta := readWatchUserEvent(t, ctx, conn).GetDelta()
	require.NotNil(t, delta.GetLayoutSync())
	facts := delta.GetTabReplacements()
	require.Len(t, facts, 1)
	assert.Equal(t, leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_CLOSED, facts[0].GetKind())
	assert.Equal(t, source, facts[0].GetTab().GetTabId())
	assert.Equal(t, successor, facts[0].GetReplacementTab().GetTabId())
	assert.Equal(t, replaced.GetTab().GetTileId(), facts[0].GetBefore().GetTileId())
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
	created, err := wsSvc.CreateWorkspace(ownerCtx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	wsID := created.GetWorkspace().GetId()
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

	opened, err := layout.MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{{Event: &leapmuxv1.LayoutEventFact_Tab{Tab: &leapmuxv1.LayoutTabChange{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "script-tab"}, Kind: leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_OPENED,
		After: &leapmuxv1.LayoutTabPlacement{WorkspaceId: wsID, TileId: "tile", WorkerId: "worker"},
	}}}})
	require.NoError(t, err)
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		return layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), ownerUID, 100, opened, "")
	}))
	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 100, Domains: syncbus.DomainLayoutJournal})

	evt := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, evt.GetLayoutEvents())
	require.Len(t, evt.GetLayoutEvents().GetRecords(), 1)
	change := evt.GetLayoutEvents().GetRecords()[0].GetFact().GetTab()
	assert.Equal(t, leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_OPENED, change.GetKind())
	assert.Equal(t, wsID, change.GetAfter().GetWorkspaceId())
}

func TestUserEventsHandler_LayoutJournalTopicClosesOnWorkspaceEnd(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "journal-end-owner")
	ownerUID := userid.MustNew(user.ID)
	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read worker:read")
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	wsSvc := service.NewWorkspaceService(st, nil).WithBroadcaster(broadcaster)
	ownerCtx := auth.WithUser(t.Context(), &auth.UserInfo{ID: ownerUID})
	created, err := wsSvc.CreateWorkspace(ownerCtx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	wsID := created.GetWorkspace().GetId()
	start, err := wsSvc.ReadLayoutEvents(ownerCtx, &leapmuxv1.ReadLayoutEventsRequest{WorkspaceId: wsID})
	require.NoError(t, err)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv).
		WithWorkerSnapshotter(func(_ context.Context, _ userid.UserID) ([]*leapmuxv1.Worker, error) {
			return []*leapmuxv1.Worker{{Id: "w-keepalive", Online: true}}, nil
		})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	journalOnlyConn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		Topics:            []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL},
		LayoutWorkspaceID: wsID,
		LayoutAfterCursor: start.GetCursor(),
	})
	journalAndWorkersConn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		Topics: []leapmuxv1.UserEventTopic{
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL,
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
		},
		LayoutWorkspaceID: wsID,
		LayoutAfterCursor: start.GetCursor(),
	})

	_, err = wsSvc.DeleteWorkspace(ownerCtx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: wsID})
	require.NoError(t, err)

	readUntilEnd := func(conn *websocket.Conn) {
		t.Helper()
		for {
			evt := readWatchUserEvent(t, ctx, conn)
			if evt.GetLayoutEvents().GetEnd() != nil {
				return
			}
		}
	}

	// Single-topic layout_journal stream writes the workspace End frame and
	// then closes cleanly with StatusNormalClosure instead of hanging on syncCh.
	readUntilEnd(journalOnlyConn)
	closeCtx, closeCancel := context.WithTimeout(ctx, 2*time.Second)
	defer closeCancel()
	_, err = channelwire.ReadFramedBytes(closeCtx, journalOnlyConn)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusNormalClosure, websocket.CloseStatus(err))

	// Multi-topic layout_journal+workers stream stays open after workspace End
	// and continues delivering WorkersDelta frames.
	readUntilEnd(journalAndWorkersConn)
	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 99, Domains: syncbus.DomainWorkers})
	workersEvt := readWatchUserEvent(t, ctx, journalAndWorkersConn)
	require.NotNil(t, workersEvt.GetDelta().GetWorkers())
	require.Len(t, workersEvt.GetDelta().GetWorkers().GetWorkers(), 1)
	assert.Equal(t, "w-keepalive", workersEvt.GetDelta().GetWorkers().GetWorkers()[0].GetId())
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

	// A malformed value must fail even when the other value would request a valid compact bootstrap.
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	ctx := utiltest.WallClockContext(t)
	socketURL := "ws" + strings.TrimPrefix(server.URL, "http") + contracts.WSRouteUserEvents + "?layout_sync=full&layout_sync=%ZZ"
	conn, resp, err := websocket.Dial(ctx, socketURL, &websocket.DialOptions{
		HTTPHeader:   fullBearer.authHeader(),
		Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
	})
	if conn != nil {
		defer func() { assert.NoError(t, conn.CloseNow()) }()
	}
	assert.Error(t, err)
	if assert.NotNil(t, resp) {
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	}

	// Missing required scope returns 403 even with an invalid cursor parameter.
	noScopeHandler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, noScopeBearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(noScopeBearer.tv)
	for _, cursor := range []string{"!!!", "%ZZ"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/ws/userevents?topics=layout_journal&layout_after_cursor="+cursor, nil)
		req.Header = noScopeBearer.authHeader()
		noScopeHandler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	}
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
	ws1Resp, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	ws2Resp, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	ws1, ws2 := ws1Resp.GetWorkspace().GetId(), ws2Resp.GetWorkspace().GetId()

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

	for _, ws := range []string{ws1, ws2} {
		require.NoError(t, st.Layout().MarkLocationsArranged(ctx, ownerUID, ws))
		require.NoError(t, st.Layout().InsertLocationRank(ctx, store.LocationRank{UserID: ownerUID, WorkspaceID: ws, WorkerID: workerID, LocationID: make([]byte, 32)}))
	}
	checkSections := func(delta *leapmuxv1.SectionsDelta) {
		t.Helper()
		list, err := service.NewSectionService(st).ListSections(auth.WithUser(ctx, sessionCaller(user.ID)), &leapmuxv1.ListSectionsRequest{})
		require.NoError(t, err)
		require.True(t, proto.Equal(delta, &leapmuxv1.SectionsDelta{Rev: list.Rev, Sections: list.Sections, Items: list.Items}))
	}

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
	checkSections(boot.Sections)

	require.NotNil(t, boot.GetUserSettings())
	assert.NotEmpty(t, boot.GetUserSettings().GetValues())
	require.NotNil(t, boot.GetWorkers())
	require.Len(t, boot.GetWorkers().GetWorkers(), 1)
	assert.True(t, boot.GetWorkers().GetWorkers()[0].GetOnline())

	limited := dialUserEvents(t, ctx, srv.URL, narrowBearer, channelwire.UserEventsOptions{LayoutSync: "full", WorkspaceIDs: []string{ws1}})
	narrow := readWatchUserEvent(t, ctx, limited).GetBootstrap()
	require.NotNil(t, narrow.GetLayoutSync())
	require.Len(t, narrow.LayoutSync.GetRecords().GetWorkspaces(), 1)
	assert.Equal(t, ws1, narrow.LayoutSync.GetRecords().Workspaces[0].WorkspaceId)

	summary := narrow.LayoutSync.GetRecords().Workspaces[0]
	require.True(t, summary.LocationsArranged)
	require.Len(t, summary.LocationRanks, 1)
	assert.Equal(t, workerID, summary.LocationRanks[0].WorkerId)
	assert.Equal(t, make([]byte, 32), summary.LocationRanks[0].LocationId)
	require.Len(t, narrow.GetSections().Items, 1)
	assert.Equal(t, ws1, narrow.Sections.Items[0].WorkspaceId)
	assert.Nil(t, narrow.GetWorkers())
	assert.Nil(t, narrow.GetUserSettings())
	require.NoError(t, limited.CloseNow())
	// Mutate sections with lane-scoped client_id and client_seq -> UserSyncDelta echoes ack.
	secSvc := service.NewSectionService(st).WithBroadcaster(broadcaster)
	_, err = secSvc.MoveSection(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.MoveSectionRequest{
		SectionId: boot.GetSections().GetSections()[0].GetId(),
		Position:  "x",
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
	checkSections(delta.Sections)
	assert.Greater(t, delta.Sections.Rev, boot.Sections.Rev)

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
	created, err := wsSvc1.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	wsID := created.GetWorkspace().GetId()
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

func TestUserEvents_AccountSettingsAndSectionsSync(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	user := storetest.SeedUser(t, st, "acct-settings-sections-owner")
	ownerUID := userid.MustNew(user.ID)
	ownerCtx := auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID})

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	tv, sessionCache := newBearerValidator(t, st)
	bearer := issueScopedAPIBearer(t, st, tv, sessionCache, user.ID, "workspace:read workspace:write account:read")

	setMgr := servicetest.NewSettingsManager(t, st)
	lifecycle := auth.NewCredentialLifecycleEffects(sessionCache, nil, nil)
	userSvc := service.NewUserService(service.UserServiceDeps{
		Store:       st,
		Config:      &config.Config{},
		Settings:    setMgr,
		Lifecycle:   lifecycle,
		Broadcaster: broadcaster,
	})
	secSvc := service.NewSectionService(st).WithBroadcaster(broadcaster)

	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	// Invalid client_id values on /ws/userevents return HTTP 400.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "colon", raw: "tabA:prefs"},
		{name: "nul", raw: "tabA%00bad"},
		{name: "invalid_utf8", raw: "%FF"},
		{name: "too_long", raw: strings.Repeat("a", channelwire.MaxUserEventsClientIDBytes+1)},
	} {
		t.Run("ws_invalid_client_id_"+tc.name, func(t *testing.T) {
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

	// Invalid client_id (>255 bytes, NUL, invalid UTF-8) and client_seq > math.MaxInt64
	// are rejected with InvalidArgument across UserService and SectionService RPCs.
	const overflowSeq = uint64(math.MaxInt64) + 1
	invalidMeta := []struct {
		name      string
		clientID  string
		clientSeq uint64
	}{
		{name: "too_long_client_id", clientID: strings.Repeat("x", 256), clientSeq: 1},
		{name: "nul_client_id", clientID: "tabA\x00prefs", clientSeq: 1},
		{name: "invalid_utf8_client_id", clientID: "tabA\xff", clientSeq: 1},
		{name: "overflow_client_seq", clientID: "tabA:prefs", clientSeq: overflowSeq},
	}
	for _, tc := range invalidMeta {
		_, err := userSvc.UpdateUserSetting(ownerCtx, &leapmuxv1.UpdateUserSettingRequest{
			Key:         contracts.SettingKeyExpandAgentThoughts,
			PartialJson: "true",
			ClientId:    tc.clientID,
			ClientSeq:   tc.clientSeq,
		})
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "UpdateUserSetting %s", tc.name)

		_, err = userSvc.ResetUserSetting(ownerCtx, &leapmuxv1.ResetUserSettingRequest{
			Key:       contracts.SettingKeyExpandAgentThoughts,
			ClientId:  tc.clientID,
			ClientSeq: tc.clientSeq,
		})
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "ResetUserSetting %s", tc.name)

		_, err = secSvc.MoveSection(ownerCtx, &leapmuxv1.MoveSectionRequest{
			SectionId: "nonexistent",
			Sidebar:   leapmuxv1.Sidebar_SIDEBAR_RIGHT,
			Position:  "m",
			ClientId:  tc.clientID,
			ClientSeq: tc.clientSeq,
		})
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "MoveSection %s", tc.name)

	}

	// Client A subscribes with client_id="tabA"; Client B subscribes with empty client_id.
	// Read each opening bootstrap before dialing the next so a single-slot test
	// bootstrapGate never rejects overlapping handshakes under load.
	connA := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{ClientID: "tabA"})
	bootA := readWatchUserEvent(t, ctx, connA).GetBootstrap()
	require.NotNil(t, bootA)
	connB := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{})
	bootB := readWatchUserEvent(t, ctx, connB).GetBootstrap()
	require.NotNil(t, bootB)
	assert.Empty(t, bootB.GetAckedClientSeqs(), "empty WS client_id must skip prefix scan")

	findSetting := func(values []*leapmuxv1.SettingValue, key string) *leapmuxv1.SettingValue {
		for _, v := range values {
			if v.GetKey() == key {
				return v
			}
		}
		return nil
	}
	findSection := func(secs []*leapmuxv1.Section, sectionID string) *leapmuxv1.Section {
		for _, s := range secs {
			if s.GetId() == sectionID {
				return s
			}
		}
		return nil
	}

	prevRev := bootA.GetRev()

	// Dismiss only the other client's invitation. The next frame for
	// tabA must still be the settings delta below.
	for _, id := range []string{"", "tabA:prefs", strings.Repeat("a", channelwire.MaxUserEventsClientIDBytes+1)} {
		_, err := userSvc.DismissDevtoolsInvitation(ownerCtx, &leapmuxv1.DismissDevtoolsInvitationRequest{ClientId: id})
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
	_, mismatch := userSvc.DismissDevtoolsInvitation(ownerCtx, &leapmuxv1.DismissDevtoolsInvitationRequest{
		ExpectedUserId: "other", ClientId: "tabA",
	})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(mismatch))
	_, dismissErr := userSvc.DismissDevtoolsInvitation(ownerCtx, &leapmuxv1.DismissDevtoolsInvitationRequest{
		ExpectedUserId: user.ID, ClientId: "tabA",
	})
	require.NoError(t, dismissErr)
	require.Equal(t, leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_DEVTOOLS_INVITATION_DISMISSED,
		readWatchUserEvent(t, ctx, connB).GetAccountStateChanged().GetDomain())

	// 1. UpdateUserSetting on lane "tabA:prefs" seq=2.
	_, err := userSvc.UpdateUserSetting(ownerCtx, &leapmuxv1.UpdateUserSettingRequest{
		Key:         contracts.SettingKeyExpandAgentThoughts,
		PartialJson: "true",
		ClientId:    "tabA:prefs",
		ClientSeq:   2,
	})
	require.NoError(t, err)

	deltaA := readWatchUserEvent(t, ctx, connA).GetDelta()
	deltaB := readWatchUserEvent(t, ctx, connB).GetDelta()
	require.NotNil(t, deltaA)
	require.NotNil(t, deltaB)
	assert.Greater(t, deltaA.GetRev(), prevRev)
	assert.Equal(t, deltaA.GetRev(), deltaB.GetRev())
	prevRev = deltaA.GetRev()
	assert.Equal(t, map[string]uint64{"prefs": 2}, deltaA.GetAckedClientSeqs())
	assert.Empty(t, deltaB.GetAckedClientSeqs(), "empty WS client_id must not receive acked_client_seqs")
	valB := findSetting(deltaB.GetUserSettings().GetValues(), contracts.SettingKeyExpandAgentThoughts)
	require.NotNil(t, valB)
	assert.True(t, valB.GetCustomized())
	assert.JSONEq(t, "true", valB.GetEffectiveJson())

	// Move a built-in panel on the independent sections lane.
	require.NotEmpty(t, bootA.GetSections().GetSections())
	secID := bootA.GetSections().GetSections()[0].GetId()
	_, err = secSvc.MoveSection(ownerCtx, &leapmuxv1.MoveSectionRequest{
		SectionId: secID,
		Sidebar:   leapmuxv1.Sidebar_SIDEBAR_RIGHT,
		Position:  "z",
		ClientId:  "tabA:sections",
		ClientSeq: 7,
	})
	require.NoError(t, err)

	deltaA = readWatchUserEvent(t, ctx, connA).GetDelta()
	deltaB = readWatchUserEvent(t, ctx, connB).GetDelta()
	require.NotNil(t, deltaA)
	require.NotNil(t, deltaB)
	assert.Greater(t, deltaA.GetRev(), prevRev)
	prevRev = deltaA.GetRev()
	assert.Equal(t, map[string]uint64{"prefs": 2, "sections": 7}, deltaA.GetAckedClientSeqs())
	gotSecB := findSection(deltaB.GetSections().GetSections(), secID)
	require.NotNil(t, gotSecB)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, gotSecB.GetSidebar())
	assert.Equal(t, "z", gotSecB.GetPosition())

	// Reset the preference without advancing the sections lane.
	_, err = userSvc.ResetUserSetting(ownerCtx, &leapmuxv1.ResetUserSettingRequest{
		Key:       contracts.SettingKeyExpandAgentThoughts,
		ClientId:  "tabA:prefs",
		ClientSeq: 3,
	})
	require.NoError(t, err)

	deltaA = readWatchUserEvent(t, ctx, connA).GetDelta()
	deltaB = readWatchUserEvent(t, ctx, connB).GetDelta()
	require.NotNil(t, deltaA)
	require.NotNil(t, deltaB)
	assert.Greater(t, deltaA.GetRev(), prevRev)
	assert.Equal(t, map[string]uint64{"prefs": 3, "sections": 7}, deltaA.GetAckedClientSeqs())
	assert.Empty(t, deltaB.GetAckedClientSeqs())
	valB = findSetting(deltaB.GetUserSettings().GetValues(), contracts.SettingKeyExpandAgentThoughts)
	require.NotNil(t, valB)
	assert.False(t, valB.GetCustomized())

	// Fresh connection with empty client_id skips prefix scan on bootstrap too.
	connEmpty := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{})
	bootEmpty := readWatchUserEvent(t, ctx, connEmpty).GetBootstrap()
	require.NotNil(t, bootEmpty)
	assert.Empty(t, bootEmpty.GetAckedClientSeqs())
}

func TestUserEvents_AccountStateChangedDomainsAndIsolation(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	newElevatedUser := func(username string, isAdmin bool) (userID, sessionToken string) {
		t.Helper()
		hash, err := password.Hash("password123")
		require.NoError(t, err)
		u, err := service.CreateUser(ctx, st, service.CreateUserParams{
			Username:              username,
			PasswordHash:          hash,
			DisplayName:           username,
			FirstCredentialExempt: true,
			IsAdmin:               isAdmin,
		})
		require.NoError(t, err)
		sess, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), username, "password123", auth.DefaultSessionDuration)
		hubtestutil.ElevateSession(t, st, hubtestutil.SessionIDFromCookie(t, sess.Token), u.ID)
		return u.ID, sess.Token
	}

	adminID, adminSession := newElevatedUser("domain-admin", true)
	userBID, userBSession := newElevatedUser("domain-user-b", false)
	userCID, _ := newElevatedUser("domain-user-c", false)

	adminUID := userid.MustNew(adminID)
	userBUID := userid.MustNew(userBID)
	userCUID := userid.MustNew(userCID)

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	interceptor, sessionCache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher:  hubtestutil.TestSecretHasher(),
		Store:          st,
		TokenValidator: tv,
	})
	t.Cleanup(sessionCache.Stop)

	setMgr := servicetest.NewSettingsManager(t, st)
	require.NoError(t, settings.KeyPublicURL.Set(ctx, setMgr, passkeyRegistrationOrigin))
	lifecycle := auth.NewCredentialLifecycleEffects(sessionCache, nil, nil)

	userSvc := service.NewUserService(service.UserServiceDeps{
		Store:            st,
		Config:           &config.Config{},
		Settings:         setMgr,
		Lifecycle:        lifecycle,
		WebAuthnSessions: hubwebauthn.NewSessionStore(),
		Broadcaster:      broadcaster,
	})
	appSvc := service.NewAppService(st, setMgr, tv, lifecycle, nil).WithBroadcaster(broadcaster)
	adminSettingsSvc := service.NewAdminSettingsService(setMgr, &config.Config{}, st).WithBroadcaster(broadcaster)

	mux := http.NewServeMux()
	connectSrv := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterUserServiceHandler(connectSrv, userSvc)
	leapmuxv1connect.RegisterAppServiceHandler(connectSrv, appSvc)
	leapmuxv1connect.RegisterAdminSettingsServiceHandler(connectSrv, adminSettingsSvc)
	connecthttp.Mount(mux, connectSrv, connecthttp.WithReadMaxBytes(0))
	mux.Handle(contracts.WSRouteUserEvents, service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(tv))

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	transport := connecthttp.NewTransport(srv.Client(), srv.URL, connecthttp.WithReadMaxBytes(0))
	userClient := leapmuxv1connect.NewUserServiceClient(connect.NewClient(transport))
	appClient := leapmuxv1connect.NewAppServiceClient(connect.NewClient(transport))
	adminSettingsClient := leapmuxv1connect.NewAdminSettingsServiceClient(connect.NewClient(transport))

	adminFullBearer := issueScopedAPIBearer(t, st, tv, sessionCache, adminID, "workspace:read account:read admin:read admin:apps")
	adminNoAdminReadBearer := issueScopedAPIBearer(t, st, tv, sessionCache, adminID, "workspace:read account:read")
	userBBearer := issueScopedAPIBearer(t, st, tv, sessionCache, userBID, "workspace:read account:read")
	userBWithAdminScopeBearer := issueScopedAPIBearer(t, st, tv, sessionCache, userBID, "workspace:read account:read admin:read")
	userCBearer := issueScopedAPIBearer(t, st, tv, sessionCache, userCID, "workspace:read account:read")

	dialBootstrapped := func(bearer testBearer) *websocket.Conn {
		t.Helper()
		c := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{})
		require.NotNil(t, readWatchUserEvent(t, ctx, c).GetBootstrap())
		return c
	}
	adminFullConn := dialBootstrapped(adminFullBearer)
	adminNoAdminReadConn := dialBootstrapped(adminNoAdminReadBearer)
	userBConn := dialBootstrapped(userBBearer)
	userBAdminScopeConn := dialBootstrapped(userBWithAdminScopeBearer)
	userCConn := dialBootstrapped(userCBearer)

	readAccountDomains := func(conn *websocket.Conn, n int) []leapmuxv1.AccountStateDomain {
		t.Helper()
		got := make([]leapmuxv1.AccountStateDomain, 0, n)
		for range n {
			evt := readWatchUserEvent(t, ctx, conn)
			require.NotNil(t, evt.GetAccountStateChanged(), "expected AccountStateChanged frame, got %T", evt.GetEvent())
			got = append(got, evt.GetAccountStateChanged().GetDomain())
		}
		return got
	}

	// assertNoUnexpectedAccountEvents publishes a DomainSections sentinel for
	// targetUID and asserts the very next frame on each conn is a Sections
	// delta (no AccountStateChanged preceded it).
	assertNoUnexpectedAccountEvents := func(targetUID userid.UserID, conns ...*websocket.Conn) {
		t.Helper()
		broadcaster.Publish(targetUID, syncbus.Notification{Domains: syncbus.DomainSections})
		for _, c := range conns {
			evt := readWatchUserEvent(t, ctx, c)
			require.Nil(t, evt.GetAccountStateChanged(), "unexpected AccountStateChanged domain %v", evt.GetAccountStateChanged().GetDomain())
			require.NotNil(t, evt.GetDelta().GetSections())
		}
	}

	registerPasskeyFor := func(sessionToken, friendlyName string) string {
		t.Helper()
		callCtx := func() context.Context {
			c, info := clientCallInfo(ctx)
			info.RequestHeader().Set("Cookie", auth.CookieName+"="+sessionToken)
			info.RequestHeader().Set("Origin", passkeyRegistrationOrigin)
			return c
		}
		begin, err := userClient.BeginPasskeyRegistration(callCtx(), &leapmuxv1.BeginPasskeyRegistrationRequest{})
		require.NoError(t, err)
		ceremony := newPasskeyCeremony()
		ceremony.rp.Origin = passkeyRegistrationOrigin
		credJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
		require.NoError(t, err)
		finish, err := userClient.FinishPasskeyRegistration(callCtx(), &leapmuxv1.FinishPasskeyRegistrationRequest{
			Credential: &leapmuxv1.WebAuthnCredential{
				SessionId:      begin.GetChallenge().GetSessionId(),
				CredentialJson: credJSON,
			},
			FriendlyName: friendlyName,
		})
		require.NoError(t, err)
		return finish.GetPasskey().GetId()
	}

	// Other accounts never receive a dismissal. An account without
	// account:read must not receive one either.
	workspaceOnly := issueScopedAPIBearer(t, st, tv, sessionCache, userBID, "workspace:read")
	withoutAccount := dialBootstrapped(workspaceOnly)
	_, err = userClient.DismissDevtoolsInvitation(authedReq(ctx, &leapmuxv1.DismissDevtoolsInvitationRequest{
		ExpectedUserId: userBID, ClientId: "browser",
	}, userBSession))
	require.NoError(t, err)
	for _, peer := range []*websocket.Conn{userBConn, userBAdminScopeConn} {
		assert.Equal(t, []leapmuxv1.AccountStateDomain{
			leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_DEVTOOLS_INVITATION_DISMISSED,
		}, readAccountDomains(peer, 1))
	}
	assertNoUnexpectedAccountEvents(userBUID, withoutAccount, userBConn, userBAdminScopeConn)
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 1. PROFILE update reaches only the owner.
	_, err = userClient.UpdateProfile(authedReq(ctx, &leapmuxv1.UpdateProfileRequest{
		Username:    "domain-user-b",
		DisplayName: "User B Updated",
	}, userBSession))
	require.NoError(t, err)
	assert.Equal(t, []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE,
	}, readAccountDomains(userBConn, 1))
	assert.Equal(t, []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE,
	}, readAccountDomains(userBAdminScopeConn, 1))
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 2. FinishPasskeyRegistration emits BOTH PROFILE and CREDENTIALS to owner only.
	passkey1ID := registerPasskeyFor(userBSession, "Key One")
	wantProfileAndCreds := []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE,
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_CREDENTIALS,
	}
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBConn, 2))
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBAdminScopeConn, 2))
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 3. RenamePasskey emits CREDENTIALS only (not PROFILE).
	_, err = userClient.RenamePasskey(authedReq(ctx, &leapmuxv1.RenamePasskeyRequest{
		Id:           passkey1ID,
		FriendlyName: "Key One Renamed",
	}, userBSession))
	require.NoError(t, err)
	assert.Equal(t, []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_CREDENTIALS,
	}, readAccountDomains(userBConn, 1))
	assert.Equal(t, []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_CREDENTIALS,
	}, readAccountDomains(userBAdminScopeConn, 1))
	assertNoUnexpectedAccountEvents(userBUID, userBConn, userBAdminScopeConn)

	// 4. DeletePasskey emits BOTH PROFILE and CREDENTIALS.
	_ = registerPasskeyFor(userBSession, "Key Two")
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBConn, 2))
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBAdminScopeConn, 2))

	_, err = userClient.DeletePasskey(authedReq(ctx, &leapmuxv1.DeletePasskeyRequest{
		Id: passkey1ID,
	}, userBSession))
	require.NoError(t, err)
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBConn, 2))
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBAdminScopeConn, 2))

	// 5. DeactivatePasskeyAuth emits BOTH PROFILE and CREDENTIALS.
	_, err = userClient.DeactivatePasskeyAuth(authedReq(ctx, &leapmuxv1.DeactivatePasskeyAuthRequest{}, userBSession))
	require.NoError(t, err)
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBConn, 2))
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBAdminScopeConn, 2))

	// 6. Hub-wide APPS (OwnerUserID == "") reaches ALL connected subscribers.
	_, err = appClient.RegisterApp(authedReq(ctx, &leapmuxv1.RegisterAppRequest{
		ClientName:   "Hub Wide App",
		RedirectUris: []string{"https://hubapp.example.com/callback"},
		Scopes:       []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_WORKSPACE_READ},
		Visibility:   leapmuxv1.AppVisibility_APP_VISIBILITY_HUB_WIDE,
		ClientType:   leapmuxv1.AppClientType_APP_CLIENT_TYPE_PUBLIC,
	}, adminSession))
	require.NoError(t, err)
	wantApps := []leapmuxv1.AccountStateDomain{leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_APPS}
	for _, c := range []*websocket.Conn{adminFullConn, adminNoAdminReadConn, userBConn, userBAdminScopeConn, userCConn} {
		assert.Equal(t, wantApps, readAccountDomains(c, 1))
	}

	// 7. Private APPS registered by userB reaches userB only (never admin or unrelated userC).
	privateApp, err := appClient.RegisterApp(authedReq(ctx, &leapmuxv1.RegisterAppRequest{
		ClientName:   "User B Private App",
		RedirectUris: []string{"https://private.example.com/callback"},
		Scopes:       []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_WORKSPACE_READ},
		Visibility:   leapmuxv1.AppVisibility_APP_VISIBILITY_PRIVATE,
		ClientType:   leapmuxv1.AppClientType_APP_CLIENT_TYPE_PUBLIC,
	}, userBSession))
	require.NoError(t, err)
	assert.Equal(t, wantApps, readAccountDomains(userBConn, 1))
	assert.Equal(t, wantApps, readAccountDomains(userBAdminScopeConn, 1))
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 8. Admin verifying userB's private app notifies userB (owner) and admin (caller),
	// but NEVER unrelated userC.
	_, err = appClient.VerifyApp(authedReq(ctx, &leapmuxv1.VerifyAppRequest{
		ClientId: privateApp.GetApp().GetClientId(),
		Verified: true,
	}, adminSession))
	require.NoError(t, err)
	assert.Equal(t, wantApps, readAccountDomains(userBConn, 1))
	assert.Equal(t, wantApps, readAccountDomains(userBAdminScopeConn, 1))
	assert.Equal(t, wantApps, readAccountDomains(adminFullConn, 1))
	assert.Equal(t, wantApps, readAccountDomains(adminNoAdminReadConn, 1))
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 9. ADMIN_SETTINGS reaches ONLY connected admins holding admin:read.
	_, err = adminSettingsClient.UpdateSettings(authedReq(ctx, &leapmuxv1.UpdateSettingsRequest{
		Writes: []*leapmuxv1.SettingWrite{{Key: "signup_enabled", PartialJson: "false"}},
	}, adminSession))
	require.NoError(t, err)
	assert.Equal(t, []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_ADMIN_SETTINGS,
	}, readAccountDomains(adminFullConn, 1))
	// Admin without admin:read, non-admin even with admin:read scope, and ordinary userC must NOT receive ADMIN_SETTINGS.
	assertNoUnexpectedAccountEvents(adminUID, adminNoAdminReadConn)
	// Drain the sentinel from adminFullConn too so both admin conns stay aligned.
	require.NotNil(t, readWatchUserEvent(t, ctx, adminFullConn).GetDelta().GetSections())
	assertNoUnexpectedAccountEvents(userBUID, userBConn, userBAdminScopeConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 10. RevokeMyAPIToken emits CREDENTIALS and APPS to owner only.
	revokableBearer := issueScopedAPIBearer(t, st, tv, sessionCache, userBID, "workspace:read")
	_, err = userClient.RevokeMyAPIToken(authedReq(ctx, &leapmuxv1.RevokeMyAPITokenRequest{
		Id: revokableBearer.tokenID,
	}, userBSession))
	require.NoError(t, err)
	wantCredsAndApps := []leapmuxv1.AccountStateDomain{
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_CREDENTIALS,
		leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_APPS,
	}
	assert.Equal(t, wantCredsAndApps, readAccountDomains(userBConn, 2))
	assert.Equal(t, wantCredsAndApps, readAccountDomains(userBAdminScopeConn, 2))
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 11. The end of another session emits CREDENTIALS to the owner only, so
	// the list of sessions in every other window refetches.
	endedSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userBID),
		auth.SessionCreationOptions{Lifetime: auth.DefaultSessionDuration, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)
	_, err = userClient.RevokeMySession(authedReq(ctx, &leapmuxv1.RevokeMySessionRequest{Id: endedSession.ID}, userBSession))
	require.NoError(t, err)
	wantCreds := []leapmuxv1.AccountStateDomain{leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_CREDENTIALS}
	assert.Equal(t, wantCreds, readAccountDomains(userBConn, 1))
	assert.Equal(t, wantCreds, readAccountDomains(userBAdminScopeConn, 1))
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)

	// 12. ChangePassword emits BOTH PROFILE and CREDENTIALS to the surviving
	// acting session (other credentials like API bearer tokens are revoked).
	wsURL, err := channelwire.UserEventsURL(srv.URL, channelwire.UserEventsOptions{})
	require.NoError(t, err)
	sessionHeader := http.Header{}
	sessionHeader.Set("Cookie", auth.CookieName+"="+userBSession)
	userBSessionConn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
		HTTPHeader:   sessionHeader,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = userBSessionConn.CloseNow() })
	require.NotNil(t, readWatchUserEvent(t, ctx, userBSessionConn).GetBootstrap())

	_, err = userClient.ChangePassword(authedReq(ctx, &leapmuxv1.ChangePasswordRequest{
		NewPassword: "new-password-123!",
	}, userBSession))
	require.NoError(t, err)
	assert.Equal(t, wantProfileAndCreds, readAccountDomains(userBSessionConn, 2))
	assertNoUnexpectedAccountEvents(adminUID, adminFullConn, adminNoAdminReadConn)
	assertNoUnexpectedAccountEvents(userCUID, userCConn)
}

func TestUserEventsBootstrapSeedsInitialPresence(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "presence-seed-user")
	userUID := userid.MustNew(user.ID)

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)

	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	engine.Presence().Heartbeat(userUID, "client-active-1")

	tv, sessionCache := newBearerValidator(t, st)
	bearer := issueScopedAPIBearer(t, st, tv, sessionCache, user.ID, "workspace:read")

	wsSrv := httptest.NewServer(service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(tv))
	t.Cleanup(wsSrv.Close)

	conn := dialUserEvents(t, ctx, wsSrv.URL, bearer, channelwire.UserEventsOptions{ClientID: "tab-seed"})
	boot := readWatchUserEvent(t, ctx, conn).GetBootstrap()
	require.NotNil(t, boot)
	assert.True(t, strings.HasSuffix(boot.GetSubscriberClientId(), ":tab-seed"))
	assert.Equal(t, "client-active-1", boot.GetActiveClientId(), "bootstrap must carry initial user presence")
}

func TestUserEventsSameCredentialTabsDistinctPresenceAndCleanCloseHandover(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "presence-tabs-user")

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	tv, sessionCache := newBearerValidator(t, st)
	bearer := issueScopedAPIBearer(t, st, tv, sessionCache, user.ID, "workspace:read")

	wsSrv := httptest.NewServer(service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(tv))
	t.Cleanup(wsSrv.Close)

	connA := dialUserEvents(t, ctx, wsSrv.URL, bearer, channelwire.UserEventsOptions{ClientID: "tab-a"})
	bootA := readWatchUserEvent(t, ctx, connA).GetBootstrap()
	require.NotNil(t, bootA)
	idA := bootA.GetSubscriberClientId()
	assert.True(t, strings.HasSuffix(idA, ":tab-a"))
	assert.Equal(t, idA, bootA.GetActiveClientId(), "first tab auto-elects on connect")

	connB := dialUserEvents(t, ctx, wsSrv.URL, bearer, channelwire.UserEventsOptions{ClientID: "tab-b"})
	bootB := readWatchUserEvent(t, ctx, connB).GetBootstrap()
	require.NotNil(t, bootB)
	idB := bootB.GetSubscriberClientId()
	assert.True(t, strings.HasSuffix(idB, ":tab-b"))
	assert.NotEqual(t, idA, idB, "tabs sharing one credential must get distinct presence IDs")
	assert.Equal(t, idA, bootB.GetActiveClientId(), "second tab must not steal presence on connect")

	// Cleanly closing tab A immediately promotes surviving tab B without waiting for PresenceClearGrace.
	require.NoError(t, connA.Close(websocket.StatusNormalClosure, "tab closed"))
	handover := readWatchUserEvent(t, ctx, connB).GetPresence()
	require.NotNil(t, handover)
	assert.Equal(t, idB, handover.GetActiveClientId())
}

func TestUserEvents_WorkerSocketReplacementBroadcastsPresence(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	// Seed a non-admin Worker owner so admin deregistration also proves the
	// WorkersDelta reaches the Worker's owner, not only the admin caller.
	ownerHash, err := password.Hash("ownerpass123")
	require.NoError(t, err)
	ownerUser, err := service.CreateUser(ctx, env.store, service.CreateUserParams{
		Username:              "worker-presence-owner",
		PasswordHash:          ownerHash,
		DisplayName:           "Worker Owner",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	require.NoError(t, err)
	ownerUID := userid.MustNew(ownerUser.ID)
	ownerSession := env.login(t, "worker-presence-owner", "ownerpass123")

	createResp, err := env.mgmtClient.CreateRegistrationKey(authedReq(ctx,
		&leapmuxv1.CreateRegistrationKeyRequest{}, ownerSession))
	require.NoError(t, err)
	regResp, err := env.registerWithKey(t, createResp.GetRegistrationKey())
	require.NoError(t, err)
	workerID := regResp.GetWorkerId()

	// Mount /ws/userevents wired with the real WorkerManagementService.SnapshotWorkers
	// against env's shared store, broadcaster, and WorkerManager.
	mgmtSvc := service.NewWorkerManagementService(
		env.store, hubtestutil.TestSecretHasher(), env.wMgr,
		service.NewWorkerDeregisterEffects(nil, env.notifier, env.broadcaster),
		env.mailer, mail.Renderer{}, servicetest.NewSettingsManager(t, env.store),
		servicetest.RegistrationApprovals(),
	)
	tv, sessionCache := newBearerValidator(t, env.store)
	ownerBearer := issueScopedAPIBearer(t, env.store, tv, sessionCache, ownerUser.ID, "workspace:read worker:read")
	wsHandler := service.NewUserEventsHandler(
		env.store, hubtestutil.TestSecretHasher(), env.broadcaster, env.layoutEngine,
		sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(tv).WithWorkerSnapshotter(mgmtSvc.SnapshotWorkers)
	wsSrv := httptest.NewServer(wsHandler)
	t.Cleanup(wsSrv.Close)

	// Subscribe both a full /ws/userevents stream and a lightweight topics=WORKERS stream.
	fullConn := dialUserEvents(t, ctx, wsSrv.URL, ownerBearer, channelwire.UserEventsOptions{})
	workersOnlyConn := dialUserEvents(t, ctx, wsSrv.URL, ownerBearer, channelwire.UserEventsOptions{
		Topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS},
	})

	boot := readWatchUserEvent(t, ctx, fullConn).GetBootstrap()
	require.NotNil(t, boot)
	require.Len(t, boot.GetWorkers().GetWorkers(), 1)
	assert.Equal(t, workerID, boot.GetWorkers().GetWorkers()[0].GetId())
	assert.False(t, boot.GetWorkers().GetWorkers()[0].GetOnline())

	connectStream := func() *workerTestPeer {
		t.Helper()
		stream := dialWorker(t, ctx, env.server, regResp.GetAuthToken())
		t.Cleanup(func() { _ = stream.Close() })
		require.NoError(t, stream.Send(helloRequest(postQuantumHello(0x31))))
		identity, err := stream.Receive()
		require.NoError(t, err)
		require.NotNil(t, identity.GetWorkerIdentity())
		return stream
	}

	readWorkersDelta := func(conn *websocket.Conn) []*leapmuxv1.Worker {
		t.Helper()
		evt := readWatchUserEvent(t, ctx, conn)
		require.NotNil(t, evt.GetDelta().GetWorkers(), "expected WorkersDelta frame, got %+v", evt)
		return evt.GetDelta().GetWorkers().GetWorkers()
	}

	// 1. Initial Worker connection broadcasts online WorkersDelta.
	first := connectStream()
	for _, c := range []*websocket.Conn{fullConn, workersOnlyConn} {
		workers := readWorkersDelta(c)
		require.Len(t, workers, 1)
		assert.Equal(t, workerID, workers[0].GetId())
		assert.True(t, workers[0].GetOnline())
	}

	// 2. Replacement /ws/worker connection broadcasts online WorkersDelta, and
	// closing the superseded old socket does NOT broadcast offline.
	second := connectStream()
	for _, c := range []*websocket.Conn{fullConn, workersOnlyConn} {
		workers := readWorkersDelta(c)
		require.Len(t, workers, 1)
		assert.Equal(t, workerID, workers[0].GetId())
		assert.True(t, workers[0].GetOnline())
	}
	for {
		if _, err := first.Receive(); err != nil {
			break
		}
	}
	assert.True(t, env.wMgr.OnlineForTrustedPath(workerID))

	// A DomainSections sentinel arrives on fullConn with Workers == nil, proving
	// superseded socket teardown did not publish an offline DomainWorkers wake.
	env.broadcaster.Publish(ownerUID, syncbus.Notification{Domains: syncbus.DomainSections})
	sentinel := readWatchUserEvent(t, ctx, fullConn)
	require.NotNil(t, sentinel.GetDelta().GetSections())
	assert.Nil(t, sentinel.GetDelta().GetWorkers(), "closing superseded socket must not broadcast offline WorkersDelta")

	// 3. Closing the active replacement socket takes the Worker offline.
	require.NoError(t, second.Close())
	for _, c := range []*websocket.Conn{fullConn, workersOnlyConn} {
		workers := readWorkersDelta(c)
		require.Len(t, workers, 1)
		assert.Equal(t, workerID, workers[0].GetId())
		assert.False(t, workers[0].GetOnline())
	}

	// 4. Admin deregisters the offline Worker -> owner receives updated WorkersDelta with worker removed.
	adminEffects := service.NewWorkerDeregisterEffects(auth.NewDelegationScopeCache(env.store), env.notifier, env.broadcaster)
	adminWorkerSvc := service.NewAdminWorkerService(env.store, env.wMgr, adminEffects)
	_, err = adminWorkerSvc.DeregisterWorker(ctx, &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{Id: workerID})
	require.NoError(t, err)

	for _, c := range []*websocket.Conn{fullConn, workersOnlyConn} {
		workers := readWorkersDelta(c)
		assert.Empty(t, workers, "admin deregister must push updated WorkersDelta removing the worker")
	}
}

type postgresTxAbortStore struct {
	store.Store
	inTx            bool
	aborted         *atomic.Bool
	txSectionWrites *atomic.Int64
	sectionReads    *atomic.Int64
	raceConflict    *atomic.Bool
}

func (s *postgresTxAbortStore) childTxStore(tx store.Store) *postgresTxAbortStore {
	aborted := s.aborted
	if !s.inTx || aborted == nil {
		aborted = &atomic.Bool{}
	}
	return &postgresTxAbortStore{
		Store:           tx,
		inTx:            true,
		aborted:         aborted,
		txSectionWrites: s.txSectionWrites,
		sectionReads:    s.sectionReads,
		raceConflict:    s.raceConflict,
	}
}

func (s *postgresTxAbortStore) RunInTransaction(ctx context.Context, fn func(tx store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		return fn(s.childTxStore(tx))
	})
}

func (s *postgresTxAbortStore) RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(tx store.Store) error) error {
	return s.Store.RunInUserAuthTransaction(ctx, userID, func(tx store.Store) error {
		return fn(s.childTxStore(tx))
	})
}

func (s *postgresTxAbortStore) isAborted() bool {
	return s.inTx && s.aborted != nil && s.aborted.Load()
}

func (s *postgresTxAbortStore) markAborted() {
	if s.inTx && s.aborted != nil {
		s.aborted.Store(true)
	}
}

func guardTx[T any](parent *postgresTxAbortStore, fn func() (T, error)) (T, error) {
	var zero T
	if parent.isAborted() {
		return zero, errSimulatedPostgresTxAborted
	}
	v, err := fn()
	if err != nil {
		parent.markAborted()
	}
	return v, err
}

func guardErr(parent *postgresTxAbortStore, fn func() error) error {
	if parent.isAborted() {
		return errSimulatedPostgresTxAborted
	}
	err := fn()
	if err != nil {
		parent.markAborted()
	}
	return err
}

func (s *postgresTxAbortStore) WorkspaceSections() store.WorkspaceSectionStore {
	return &postgresTxAbortSectionStore{
		WorkspaceSectionStore: s.Store.WorkspaceSections(),
		parent:                s,
	}
}

func (s *postgresTxAbortStore) WorkspaceSectionItems() store.WorkspaceSectionItemStore {
	return &postgresTxAbortSectionItemStore{
		WorkspaceSectionItemStore: s.Store.WorkspaceSectionItems(),
		parent:                    s,
	}
}

func (s *postgresTxAbortStore) Layout() store.LayoutStore {
	return &postgresTxAbortLayoutStore{
		LayoutStore: s.Store.Layout(),
		parent:      s,
	}
}

func (s *postgresTxAbortStore) Workspaces() store.WorkspaceStore {
	return &postgresTxAbortWorkspaceStore{
		WorkspaceStore: s.Store.Workspaces(),
		parent:         s,
	}
}

func (s *postgresTxAbortStore) UserSync() store.UserSyncStore {
	return &postgresTxAbortUserSyncStore{
		UserSyncStore: s.Store.UserSync(),
		parent:        s,
	}
}

func (s *postgresTxAbortStore) Users() store.UserStore {
	return &postgresTxAbortUserStore{
		UserStore: s.Store.Users(),
		parent:    s,
	}
}

type postgresTxAbortSectionStore struct {
	store.WorkspaceSectionStore
	parent *postgresTxAbortStore
}

var errSimulatedPostgresTxAborted = errors.New("ERROR: current transaction is aborted, commands ignored until end of transaction block (SQLSTATE 25P02)")

func (s *postgresTxAbortSectionStore) Create(ctx context.Context, p store.CreateWorkspaceSectionParams) error {
	if s.parent.inTx {
		s.parent.txSectionWrites.Add(1)
	}
	return guardErr(s.parent, func() error {
		// Simulate a concurrent peer inserting the exact same default section first so
		// the caller's Create hits idx_workspace_sections_user_default_type and returns
		// store.ErrConflict. On PostgreSQL, that 23505 inside a transaction poisons the
		// transaction (25P02) even when Go ignores store.ErrConflict.
		if s.parent.raceConflict.CompareAndSwap(true, false) {
			peerParams := p
			peerParams.ID = id.Generate()
			if err := s.WorkspaceSectionStore.Create(ctx, peerParams); err != nil {
				return err
			}
		}
		return s.WorkspaceSectionStore.Create(ctx, p)
	})
}

func (s *postgresTxAbortSectionStore) UpdateDefaultName(ctx context.Context, p store.UpdateDefaultWorkspaceSectionNameParams) error {
	if s.parent.inTx {
		s.parent.txSectionWrites.Add(1)
	}
	return guardErr(s.parent, func() error {
		return s.WorkspaceSectionStore.UpdateDefaultName(ctx, p)
	})
}

func (s *postgresTxAbortSectionStore) ListByUserID(ctx context.Context, userID userid.UserID) ([]store.WorkspaceSection, error) {
	if s.parent.sectionReads != nil {
		s.parent.sectionReads.Add(1)
	}
	return guardTx(s.parent, func() ([]store.WorkspaceSection, error) {
		return s.WorkspaceSectionStore.ListByUserID(ctx, userID)
	})
}

type postgresTxAbortSectionItemStore struct {
	store.WorkspaceSectionItemStore
	parent *postgresTxAbortStore
}

func (s *postgresTxAbortSectionItemStore) ListByUser(ctx context.Context, userID userid.UserID) ([]store.WorkspaceSectionItem, error) {
	return guardTx(s.parent, func() ([]store.WorkspaceSectionItem, error) {
		return s.WorkspaceSectionItemStore.ListByUser(ctx, userID)
	})
}

type postgresTxAbortLayoutStore struct {
	store.LayoutStore
	parent *postgresTxAbortStore
}

func (s *postgresTxAbortLayoutStore) ListNodesByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LayoutNode, error) {
	return guardTx(s.parent, func() ([]store.LayoutNode, error) {
		return s.LayoutStore.ListNodesByWorkspaces(ctx, userID, workspaceIDs)
	})
}

func (s *postgresTxAbortLayoutStore) ListFloatingWindowsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LayoutFloatingWindow, error) {
	return guardTx(s.parent, func() ([]store.LayoutFloatingWindow, error) {
		return s.LayoutStore.ListFloatingWindowsByWorkspaces(ctx, userID, workspaceIDs)
	})
}

func (s *postgresTxAbortLayoutStore) ListTabsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LayoutTab, error) {
	return guardTx(s.parent, func() ([]store.LayoutTab, error) {
		return s.LayoutStore.ListTabsByWorkspaces(ctx, userID, workspaceIDs)
	})
}

func (s *postgresTxAbortLayoutStore) ListCheckoutPinsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.WorkspaceCheckoutPin, error) {
	return guardTx(s.parent, func() ([]store.WorkspaceCheckoutPin, error) {
		return s.LayoutStore.ListCheckoutPinsByWorkspaces(ctx, userID, workspaceIDs)
	})
}

type postgresTxAbortWorkspaceStore struct {
	store.WorkspaceStore
	parent *postgresTxAbortStore
}

func (s *postgresTxAbortWorkspaceStore) ListAccessible(ctx context.Context, p store.ListAccessibleWorkspacesParams) ([]store.Workspace, error) {
	return guardTx(s.parent, func() ([]store.Workspace, error) {
		return s.WorkspaceStore.ListAccessible(ctx, p)
	})
}

func (s *postgresTxAbortWorkspaceStore) ListActive(ctx context.Context, p store.ListAccessibleWorkspacesParams) ([]store.Workspace, error) {
	return guardTx(s.parent, func() ([]store.Workspace, error) {
		return s.WorkspaceStore.ListActive(ctx, p)
	})
}

type postgresTxAbortUserSyncStore struct {
	store.UserSyncStore
	parent *postgresTxAbortStore
}

func (s *postgresTxAbortUserSyncStore) GetRev(ctx context.Context, userID userid.UserID) (uint64, error) {
	return guardTx(s.parent, func() (uint64, error) {
		return s.UserSyncStore.GetRev(ctx, userID)
	})
}

func (s *postgresTxAbortUserSyncStore) ListClientAcksByPrefix(ctx context.Context, userID userid.UserID, lower, upper string) ([]store.ClientAck, error) {
	return guardTx(s.parent, func() ([]store.ClientAck, error) {
		return s.UserSyncStore.ListClientAcksByPrefix(ctx, userID, lower, upper)
	})
}

type postgresTxAbortUserStore struct {
	store.UserStore
	parent *postgresTxAbortStore
}

func (s *postgresTxAbortUserStore) GetPrefs(ctx context.Context, id string) (string, error) {
	return guardTx(s.parent, func() (string, error) {
		return s.UserStore.GetPrefs(ctx, id)
	})
}

func TestUserEvents_SectionDefaultsBackfillRunsOutsideTransaction(t *testing.T) {
	t.Parallel()
	// Open a bare SQLite store (without storetest.NewDoubleRunStore) so a
	// simulated PostgreSQL 25P02 transaction abort on the first attempt fails
	// RunInTransaction directly instead of being masked by a rollback-and-retry.
	rawStore, err := sqlite.OpenTestable(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rawStore.Close()) })
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	user := storetest.SeedUser(t, rawStore, "pg-section-backfill-owner")
	ownerUID := userid.MustNew(user.ID)

	var txSectionWrites atomic.Int64
	var sectionReads atomic.Int64
	var raceConflict atomic.Bool
	raceConflict.Store(true)

	wrappedStore := &postgresTxAbortStore{
		Store:           rawStore,
		txSectionWrites: &txSectionWrites,
		sectionReads:    &sectionReads,
		raceConflict:    &raceConflict,
	}

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(wrappedStore, broadcaster, service.NewLayoutAuthChecker(wrappedStore))
	t.Cleanup(engine.Close)

	bearer := newScopedAPIBearer(t, rawStore, user.ID, "workspace:read")
	handler := service.NewUserEventsHandler(
		wrappedStore, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	// 1. Bootstrap must backfill default sections outside RunInTransaction so a
	// concurrent duplicate default-section insert does not abort the read tx.
	conn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		ClientID: "tab-pg-backfill-1",
	})
	first := readWatchUserEvent(t, ctx, conn)
	boot := first.GetBootstrap()
	require.NotNil(t, boot)
	require.NotNil(t, boot.GetSections())
	require.Len(t, boot.GetSections().GetSections(), sections.Count)
	assert.Zero(t, txSectionWrites.Load(), "bootstrap must backfill default sections outside RunInTransaction")
	assert.False(t, raceConflict.Load(), "expected concurrent default-section conflict race to be exercised during bootstrap")

	// 2. A live DomainSections delta when a built-in default section label has
	// drifted must also sync defaults outside RunInTransaction.
	var archivedID string
	for _, sec := range boot.GetSections().GetSections() {
		if sec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED {
			archivedID = sec.GetId()
			break
		}
	}
	require.NotEmpty(t, archivedID)
	require.NoError(t, rawStore.WorkspaceSections().UpdateDefaultName(ctx, store.UpdateDefaultWorkspaceSectionNameParams{
		ID:     archivedID,
		UserID: ownerUID,
		Name:   "Stale Archived Label",
	}))

	broadcaster.Publish(ownerUID, syncbus.Notification{Domains: syncbus.DomainSections})

	deltaEvt := readWatchUserEvent(t, ctx, conn)
	require.NotNil(t, deltaEvt.GetDelta())
	require.NotNil(t, deltaEvt.GetDelta().GetSections())
	assert.Len(t, deltaEvt.GetDelta().GetSections().GetSections(), sections.Count)
	var restoredArchivedName string
	for _, sec := range deltaEvt.GetDelta().GetSections().GetSections() {
		if sec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED {
			restoredArchivedName = sec.GetName()
			break
		}
	}
	assert.Equal(t, "Archived", restoredArchivedName, "DomainSections delta must reconcile drifted default section labels")
	assert.Zero(t, txSectionWrites.Load(), "DomainSections delta must reconcile default sections outside RunInTransaction")

	// 3. Steady-state bootstrap and DomainSections delta on an account that
	// already has canonical defaults must read WorkspaceSections().ListByUserID
	// once, not twice. Use an isolated second user so closing conn above cannot
	// race the broadcast count.
	steadyUser := storetest.SeedUser(t, rawStore, "pg-section-steady-owner")
	steadyUID := userid.MustNew(steadyUser.ID)
	require.NoError(t, sections.InitDefaults(ctx, rawStore, steadyUID))
	steadyBearer := issueScopedAPIBearer(t, rawStore, bearer.tv, bearer.sessionCache, steadyUser.ID, "workspace:read")

	sectionReads.Store(0)
	conn2 := dialUserEvents(t, ctx, srv.URL, steadyBearer, channelwire.UserEventsOptions{
		ClientID: "tab-pg-backfill-2",
	})
	boot2 := readWatchUserEvent(t, ctx, conn2).GetBootstrap()
	require.NotNil(t, boot2)
	assert.Equal(t, int64(1), sectionReads.Load(), "steady-state bootstrap must read workspace sections once")

	sectionReads.Store(0)
	broadcaster.Publish(steadyUID, syncbus.Notification{Domains: syncbus.DomainSections})
	require.NotNil(t, readWatchUserEvent(t, ctx, conn2).GetDelta())
	assert.Equal(t, int64(1), sectionReads.Load(), "steady-state DomainSections delta must read workspace sections once")
}

func TestUserEvents_ClampsMonotonicRevAcrossOutOfOrderNotifications(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	user := storetest.SeedUser(t, st, "monotonic-rev-owner")
	ownerUID := userid.MustNew(user.ID)
	wsSvc := service.NewWorkspaceService(st, nil)
	_, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: ownerUID}), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read worker:read")
	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv).
		WithWorkerSnapshotter(func(_ context.Context, uid userid.UserID) ([]*leapmuxv1.Worker, error) {
			return []*leapmuxv1.Worker{{Id: "w-mono", Online: true, RegisteredBy: uid.String()}}, nil
		})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	fullConn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{ClientID: "tab-mono-full"})
	boot := readWatchUserEvent(t, ctx, fullConn).GetBootstrap()
	require.NotNil(t, boot)

	compact := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{ClientID: "compact", LayoutSync: "full"})
	first := readWatchUserEvent(t, ctx, compact).GetBootstrap().GetLayoutSync()
	require.NotNil(t, first)
	lightConn := dialUserEvents(t, ctx, srv.URL, bearer, channelwire.UserEventsOptions{
		Topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS},
	})

	// Publish a higher rev first, then a stale lower rev (simulating out-of-order cross-Hub pubsub).
	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 10, Domains: syncbus.DomainLayout | syncbus.DomainWorkers})
	highFull := readWatchUserEvent(t, ctx, fullConn).GetDelta()
	require.NotNil(t, highFull)
	assert.Equal(t, uint64(10), highFull.GetRev())
	require.NotNil(t, highFull.GetLayout())
	assert.Equal(t, uint64(10), highFull.GetLayout().GetRev())

	compactDelta := readWatchUserEvent(t, ctx, compact).GetDelta()
	require.NotNil(t, compactDelta.GetLayoutSync())
	assert.Equal(t, uint64(10), compactDelta.Rev)
	assert.Equal(t, first.Rev, compactDelta.LayoutSync.Rev)
	assert.Equal(t, first.Rev, compactDelta.GetSections().GetRev())
	assert.Equal(t, first.Rev, highFull.GetSections().GetRev())

	assert.Equal(t, first.SnapshotId, compactDelta.LayoutSync.BaseId)
	assert.Empty(t, compactDelta.LayoutSync.GetRecords().GetGroups())
	highLight := readWatchUserEvent(t, ctx, lightConn).GetDelta()
	require.NotNil(t, highLight)
	assert.Equal(t, uint64(10), highLight.GetRev())

	// Out-of-order lower rev on workers-only and SQL-domain notifications must never regress rev.
	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 4, Domains: syncbus.DomainWorkers})
	staleWorkersFull := readWatchUserEvent(t, ctx, fullConn).GetDelta()
	require.NotNil(t, staleWorkersFull)
	assert.Equal(t, uint64(10), staleWorkersFull.GetRev())

	staleWorkersLight := readWatchUserEvent(t, ctx, lightConn).GetDelta()
	require.NotNil(t, staleWorkersLight)
	assert.Equal(t, uint64(10), staleWorkersLight.GetRev())

	broadcaster.Publish(ownerUID, syncbus.Notification{Rev: 5, Domains: syncbus.DomainLayout})
	staleLayoutFull := readWatchUserEvent(t, ctx, fullConn).GetDelta()
	require.NotNil(t, staleLayoutFull)
	assert.Equal(t, uint64(10), staleLayoutFull.GetRev())
	require.NotNil(t, staleLayoutFull.GetLayout())
	assert.Equal(t, uint64(10), staleLayoutFull.GetLayout().GetRev())
}

type pausedLayoutRead struct {
	store.Store
	pause   func()
	locked  *time.Time
	elapsed func(time.Duration)
}

func (s pausedLayoutRead) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	var locked time.Time
	err := s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		return fn(pausedLayoutRead{Store: tx, pause: s.pause, locked: &locked})
	})
	if !locked.IsZero() {
		s.elapsed(time.Since(locked))
	}
	return err
}

type timedRevision struct {
	store.UserSyncStore
	locked *time.Time
}

func (s timedRevision) EnsureAndLockRev(ctx context.Context, uid userid.UserID) (uint64, error) {
	rev, err := s.UserSyncStore.EnsureAndLockRev(ctx, uid)
	if err == nil && s.locked != nil {
		*s.locked = time.Now()
	}
	return rev, err
}

func (s pausedLayoutRead) UserSync() store.UserSyncStore {
	return timedRevision{s.Store.UserSync(), s.locked}
}

func (s pausedLayoutRead) Layout() store.LayoutStore {
	return pausedNodes{LayoutStore: s.Store.Layout(), pause: s.pause}
}

type pausedNodes struct {
	store.LayoutStore
	pause func()
}

func (s pausedNodes) ListNodesByWorkspaces(ctx context.Context, owner userid.UserID, ids []string) ([]store.LayoutNode, error) {
	rows, err := s.LayoutStore.ListNodesByWorkspaces(ctx, owner, ids)
	if err == nil {
		s.pause()
	}
	return rows, err
}

func TestUserEvents_LayoutSyncSerialization(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL and MySQL")
	}
	for _, server := range []storetest.SQLContainer{
		{Image: "postgres:17-alpine", Port: 5432, Driver: "pgx", Env: map[string]string{"POSTGRES_USER": "test", "POSTGRES_PASSWORD": "test", "POSTGRES_DB": "leapmux_test"}, ReadyDSN: func(host, port string) string {
			return fmt.Sprintf("postgres://test:test@%s:%s/leapmux_test?sslmode=disable", host, port)
		}},
		{Image: "mysql:8", Port: 3306, Driver: "mysql", Env: map[string]string{"MYSQL_ROOT_PASSWORD": "test", "MYSQL_DATABASE": "leapmux_test"}, ReadyDSN: func(host, port string) string {
			return fmt.Sprintf("root:test@tcp(%s:%s)/leapmux_test?parseTime=true", host, port)
		}},
	} {
		t.Run(server.Driver, func(t *testing.T) {
			host, port := server.Start(t)
			dsn := server.ReadyDSN(host, port)
			ctx := utiltest.WallClockContext(t)
			db, err := sql.Open(server.Driver, dsn)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			var st store.TestableStore
			var blocked string
			if server.Driver == "pgx" {
				st, err = postgres.OpenTestable(ctx, config.PostgresConfig{DSN: dsn})
				blocked = "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE cardinality(pg_blocking_pids(pid)) > 0)"
			} else {
				st, err = mysql.OpenTestable(config.MySQLConfig{DSN: dsn})
				blocked = "SELECT EXISTS(SELECT 1 FROM performance_schema.data_lock_waits)"
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			require.NoError(t, st.Migrator().Migrate(ctx))
			user := storetest.SeedUser(t, st, "compact-layout")
			uid := userid.MustNew(user.ID)
			bearer := newScopedAPIBearer(t, st, user.ID, "workspace:read workspace:write")
			bus := syncbus.NewMemoryBroadcaster()
			t.Cleanup(bus.Close)
			engine := layout.NewEngine(st, bus, service.NewLayoutAuthChecker(st))
			t.Cleanup(engine.Close)
			created, err := service.NewWorkspaceService(st, nil).CreateWorkspace(auth.WithUser(ctx, sessionCaller(user.ID)), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
			require.NoError(t, err)
			ws, err := st.Workspaces().GetByID(ctx, created.GetWorkspace().GetId())
			require.NoError(t, err)
			_, err = sections.EnsureDefaults(ctx, st, uid, nil)
			require.NoError(t, err)
			before, err := st.UserSync().GetRev(ctx, uid)
			require.NoError(t, err)
			paused, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			elapsed := make(chan time.Duration, 1)
			wrapped := pausedLayoutRead{Store: st, elapsed: func(d time.Duration) {
				select {
				case elapsed <- d:
				default:
				}
			}, pause: sync.OnceFunc(func() {
				close(paused)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})}
			h := service.NewUserEventsHandler(wrapped, hubtestutil.TestSecretHasher(), bus, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).WithTokenValidator(bearer.tv)
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			defer resume()
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/userevents?layout_sync=full&client_id=reader", &websocket.DialOptions{Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay}, HTTPHeader: bearer.authHeader()})
			require.NoError(t, err)
			defer func() { _ = conn.CloseNow() }()
			select {
			case <-paused:
			case <-ctx.Done():
				t.Fatal("no node read")
			}
			start := time.Now()
			written := make(chan error, 1)
			go func() {
				result, err := service.NewLayoutService(st, engine, nil, nil).ExecuteLayoutCommands(auth.WithUser(ctx, sessionCaller(user.ID)), &leapmuxv1.ExecuteLayoutCommandsRequest{
					ClientId: "reader:layout",
					Commands: []*leapmuxv1.LayoutCommandEnvelope{{
						IdempotencyKey: "split", ClientSeq: 7,
						Command: &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SplitTile{
							SplitTile: &leapmuxv1.SplitTileCommand{
								TileId: ws.RootNodeID, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
								ChildAId: "left", ChildBId: "right", Ratios: []float64{0.5, 0.5},
							},
						}},
					}},
				})
				if err == nil && result.GetAckedClientSeq() != 7 {
					err = errors.New("split was not committed")
				}
				written <- err
			}()
			var waiting bool
			for !waiting {
				select {
				case err := <-written:
					require.NoError(t, err)
					t.Fatal("split committed while the reader held an incomplete graph")
				default:
				}
				require.NoError(t, db.QueryRowContext(ctx, blocked).Scan(&waiting))
			}
			resume()
			require.NoError(t, <-written)
			t.Logf("writer %s, reader lock %s including the controlled pause", time.Since(start), <-elapsed)
			boot := readWatchUserEvent(t, ctx, conn).GetBootstrap()
			require.NotNil(t, boot.GetLayoutSync())
			assert.Nil(t, boot.Layout)
			assert.Equal(t, before, boot.LayoutSync.Rev)
			assert.Zero(t, boot.AckedClientSeqs["layout"])
			require.Len(t, boot.LayoutSync.GetRecords().GetNodes(), 1)
			assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, boot.LayoutSync.GetRecords().Nodes[0].Kind)
			delta := readWatchUserEvent(t, ctx, conn).GetDelta()
			require.NotNil(t, delta.GetLayoutSync())
			assert.Greater(t, delta.LayoutSync.Rev, before)
			assert.Equal(t, uint64(7), delta.AckedClientSeqs["layout"])
			assert.Len(t, delta.LayoutSync.GetRecords().GetNodes(), 3)
			for _, archived := range []bool{false, true} {
				t.Run(fmt.Sprintf("scoped snapshot archived=%t", archived), func(t *testing.T) {
					ownerCtx := auth.WithUser(ctx, sessionCaller(user.ID))
					made, err := service.NewWorkspaceService(st, nil).CreateWorkspace(ownerCtx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
					require.NoError(t, err)
					ids := []string{made.GetWorkspace().GetId()}
					workerID := storetest.SeedWorker(t, st, user.ID).ID
					rowIDs := []string{id.Generate(), id.Generate()}
					wsRow, err := st.Workspaces().GetByID(ctx, ids[0])
					require.NoError(t, err)
					for i, tabID := range rowIDs {
						require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{UserID: uid, WorkspaceID: ids[0], WorkerID: workerID, TileID: wsRow.RootNodeID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: tabID, Position: []string{"b", "n"}[i]}))
					}
					if archived {
						archive := sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
						_, err = service.NewWorkspaceService(st, nil).MoveWorkspace(ownerCtx, &leapmuxv1.MoveWorkspaceRequest{WorkspaceId: ids[0], SectionId: archive, ExpectedArchiveState: expectActive})
						require.NoError(t, err)
					}
					original, err := engine.GetSnapshot(ctx, uid, ids)
					require.NoError(t, err)
					require.Len(t, original.GetNodes(), 1)
					require.Len(t, original.Tabs, 2)
					require.False(t, original.Workspaces[0].LocationsArranged)
					require.Empty(t, original.Workspaces[0].LocationRanks)
					cmd := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SplitTile{
						SplitTile: &leapmuxv1.SplitTileCommand{TileId: wsRow.RootNodeID, ChildAId: "scoped-a", ChildBId: "scoped-b", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, Ratios: []float64{.5, .5}},
					}}
					first, second := make([]byte, 32), make([]byte, 32)
					second[0] = 1
					if archived {
						inventory := &leapmuxv1.SetLocationOrderCommand{WorkspaceId: ids[0]}
						for i, location := range [][]byte{first, second} {
							inventory.AddedLocations = append(inventory.AddedLocations, &leapmuxv1.SidebarLocationRank{WorkerId: workerID, LocationId: location})
							inventory.ExpectedRoots = append(inventory.ExpectedRoots, &leapmuxv1.LocationRoot{WorkerId: workerID, Tab: original.Tabs[i].Tab})
						}
						cmd.Kind = &leapmuxv1.LayoutCommand_MoveLocation{MoveLocation: &leapmuxv1.MoveLocationCommand{WorkspaceId: ids[0], LocationId: second, AnchorLocationId: first, MovableLocationIds: [][]byte{first, second}, Inventory: inventory}}
					}
					paused, release := make(chan struct{}), make(chan struct{})
					resume := sync.OnceFunc(func() { close(release) })
					defer resume()
					reader := layout.NewEngine(pausedLayoutRead{Store: st, elapsed: func(time.Duration) {}, pause: sync.OnceFunc(func() {
						close(paused)
						select {
						case <-release:
						case <-ctx.Done():
						}
					})}, bus, service.NewLayoutAuthChecker(st))
					t.Cleanup(reader.Close)
					var snapshot *leapmuxv1.LayoutStateSnapshot
					read := make(chan error, 1)
					go func() {
						var readErr error
						snapshot, readErr = reader.GetSnapshot(ctx, uid, ids)
						read <- readErr
					}()
					select {
					case <-paused:
					case readErr := <-read:
						require.Failf(t, "read ended before the pause", "%v", readErr)
					case <-ctx.Done():
						require.Failf(t, "context ended before the pause", "%v", ctx.Err())
					}
					written := make(chan error, 1)
					go func() {
						response, writeErr := service.NewLayoutService(st, engine, nil, nil).ExecuteLayoutCommands(ownerCtx, &leapmuxv1.ExecuteLayoutCommandsRequest{
							ClientId: ids[0] + ":layout", Commands: []*leapmuxv1.LayoutCommandEnvelope{{ClientSeq: 1, IdempotencyKey: ids[0], Command: cmd}},
						})
						if writeErr == nil && response.GetResults()[0].GetCommitted() == nil {
							writeErr = errors.New("the Hub refused the concurrent change")
						}
						written <- writeErr
					}()
					for waiting := false; !waiting; {
						select {
						case writeErr := <-written:
							resume()
							require.NoError(t, <-read)
							require.NoError(t, writeErr)
							require.Fail(t, "a change committed while the scoped snapshot was incomplete")
						default:
						}
						require.NoError(t, db.QueryRowContext(ctx, blocked).Scan(&waiting))
					}
					resume()
					require.NoError(t, <-read)
					require.NoError(t, <-written)
					assert.True(t, proto.Equal(original, snapshot))
					latest, err := engine.GetSnapshot(ctx, uid, ids)
					require.NoError(t, err)
					assert.Greater(t, latest.GetRev(), original.GetRev())
					if archived {
						summary := latest.Workspaces[0]
						require.True(t, summary.LocationsArranged)
						require.Len(t, summary.LocationRanks, 2)
						assert.Equal(t, second, summary.LocationRanks[0].LocationId)
						assert.Equal(t, first, summary.LocationRanks[1].LocationId)
					} else {
						assert.Len(t, latest.GetNodes(), 3)
						for _, tab := range latest.Tabs {
							assert.Equal(t, "scoped-a", tab.TileId)
						}
					}

				})
			}
		})
	}
}

func TestUserEvents_LayoutCheckpoint(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx := utiltest.WallClockContext(t)
	user := storetest.SeedUser(t, st, "layout-owner")
	other := storetest.SeedUser(t, st, "other")
	ws, err := service.NewWorkspaceService(st, nil).CreateWorkspace(auth.WithUser(ctx, sessionCaller(user.ID)), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	bus := syncbus.NewMemoryBroadcaster()
	t.Cleanup(bus.Close)
	engine := layout.NewEngine(st, bus, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	owner := newScopedAPIBearer(t, st, user.ID, "workspace:read worker:read")
	reduced := issueScopedAPIBearer(t, st, owner.tv, owner.sessionCache, user.ID, "workspace:read")
	foreign := issueScopedAPIBearer(t, st, owner.tv, owner.sessionCache, other.ID, "workspace:read worker:read")
	server := func() string {
		srv := httptest.NewServer(service.NewUserEventsHandler(st, hubtestutil.TestSecretHasher(), bus, engine, owner.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).WithTokenValidator(owner.tv))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	url := server()
	clientID := id.Generate()
	openBootstrap := func(hub string, bearer testBearer, base string, filter ...string) *leapmuxv1.UserSyncBootstrap {
		t.Helper()
		conn := dialUserEvents(t, ctx, hub, bearer, channelwire.UserEventsOptions{LayoutSync: base, ClientID: clientID, WorkspaceIDs: filter})
		boot := readWatchUserEvent(t, ctx, conn).GetBootstrap()
		require.NotEmpty(t, boot.GetSubscriberClientId())
		require.NotNil(t, boot.GetLayoutSync())
		return boot
	}
	open := func(hub string, bearer testBearer, base string, filter ...string) *leapmuxv1.LayoutSync {
		t.Helper()
		return openBootstrap(hub, bearer, base, filter...).GetLayoutSync()
	}
	ownerID := userid.MustNew(user.ID)
	require.NoError(t, st.UserSync().UpsertClientAck(ctx, ownerID, clientID+":layout", 7, time.Now()))
	firstBoot := openBootstrap(url, owner, "full")
	require.Equal(t, map[string]uint64{"layout": 7}, firstBoot.GetAckedClientSeqs())
	first := firstBoot.LayoutSync
	require.Len(t, first.GetRecords().Workspaces, 1)
	for _, s := range []*leapmuxv1.LayoutSync{open(url, owner, id.Generate()), open(url, reduced, first.SnapshotId), open(server(), owner, first.SnapshotId)} {
		assert.Empty(t, s.BaseId)
		assert.Len(t, s.GetRecords().Workspaces, 1)
	}
	for _, s := range []*leapmuxv1.LayoutSync{open(url, foreign, first.SnapshotId), open(url, owner, first.SnapshotId, id.Generate())} {
		assert.Empty(t, s.BaseId)
		assert.Zero(t, proto.Size(s.GetRecords()))
	}
	for _, seq := range []uint64{11, 15} {
		require.NoError(t, st.UserSync().UpsertClientAck(ctx, ownerID, clientID+":layout", seq, time.Now()))
		boot := openBootstrap(url, owner, first.SnapshotId)
		resumed := boot.LayoutSync
		assert.Equal(t, first.SnapshotId, resumed.BaseId)
		assert.NotEqual(t, first.SnapshotId, resumed.SnapshotId)
		assert.Zero(t, proto.Size(resumed.GetRecords()))
		assert.Equal(t, firstBoot.GetSubscriberClientId(), boot.GetSubscriberClientId())
		assert.Equal(t, map[string]uint64{"layout": seq}, boot.GetAckedClientSeqs())
	}
	extra := id.Generate()
	wsID := ws.GetWorkspace().GetId()
	filtered := open(url, owner, "full", wsID, extra)
	assert.Equal(t, filtered.SnapshotId, open(url, owner, filtered.SnapshotId, extra, wsID).BaseId)
	root := first.GetRecords().Workspaces[0].RootNodeId
	worker := storetest.SeedWorker(t, st, user.ID)
	execute := func(cmd *leapmuxv1.LayoutCommand) *leapmuxv1.LayoutCommandCommitted {
		t.Helper()
		result, err := engine.ExecuteCommands(ctx, layout.ExecuteInput{Owner: ownerID, PrincipalID: user.ID, CanArrangeSidebar: true, Commands: []*leapmuxv1.LayoutCommandEnvelope{{IdempotencyKey: id.Generate(), Command: cmd}}})
		require.NoError(t, err)
		require.NotNil(t, result.Results[0].GetCommitted(), result.Results[0].GetRejected())
		return result.Results[0].GetCommitted()
	}
	execute(&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SplitTile{SplitTile: &leapmuxv1.SplitTileCommand{TileId: root, ChildAId: "left", ChildBId: "right", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL}}})
	a, b := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a"}, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "b"}
	for i, tab := range []*leapmuxv1.TabIdent{a, b} {
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{UserID: ownerID, WorkspaceID: wsID, WorkerID: worker.ID, TileID: []string{"left", "right"}[i], TabID: tab.TabId, TabType: tab.TabType, Position: []string{"g", "n"}[i], CreatedRev: 1}))
	}
	// Keep a large unchanged floating group in the graph so the small patch
	// after the move costs less than sending the whole graph again.
	execute(&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
		WorkspaceId: wsID, WindowId: "float", RootNodeId: "floating", Width: 300, Height: 200, Opacity: 1,
	}}})
	for i := range 20 {
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: ownerID, WorkspaceID: wsID, TileID: "floating", WorkerID: worker.ID,
			TabID: id.Generate(), TabType: leapmuxv1.TabType_TAB_TYPE_FILE, Position: fmt.Sprintf("n%02d", i), CreatedRev: 1,
		}))
	}
	base := open(url, owner, "full")
	before, err := engine.GetSnapshot(ctx, ownerID, []string{wsID})
	require.NoError(t, err)
	baseGraph := service.ApplyLayoutSyncForTest(t, nil, base)
	service.AssertLayoutSyncGraphForTest(t, before, baseGraph)
	execute(&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_ReorderTabs{ReorderTabs: &leapmuxv1.ReorderTabsCommand{
		WorkspaceId: wsID, Source: &leapmuxv1.SidebarTabRef{Tab: b}, Anchor: &leapmuxv1.SidebarTabRef{Tab: a},
	}}})
	moved := execute(&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTabsAndClose{MoveTabsAndClose: &leapmuxv1.MoveTabsAndCloseCommand{
		WorkspaceId: wsID, Source: &leapmuxv1.MoveTabsAndCloseCommand_TileId{TileId: "left"}, TargetTileId: "right", Leaves: []*leapmuxv1.ReviewedLeaf{{TileId: "left", Tabs: []*leapmuxv1.TabIdent{a}}},
	}}})
	require.Equal(t, root, moved.Effects.DestinationTileId)
	want, err := engine.GetSnapshot(ctx, ownerID, []string{wsID})
	require.NoError(t, err)
	resumed := open(url, owner, base.SnapshotId)
	require.Equal(t, moved.Rev, resumed.Rev)
	require.Equal(t, base.SnapshotId, resumed.BaseId)
	assert.ElementsMatch(t, []string{"left", "right"}, resumed.GetRecords().RemovedNodeIds)
	require.Len(t, resumed.GetRecords().Groups, 1)
	group := resumed.GetRecords().Groups[0]
	require.Equal(t, root, group.TileId)
	require.Len(t, group.Tabs, 2)
	assert.Equal(t, "b", group.Tabs[0].Tab.TabId)
	assert.Equal(t, "a", group.Tabs[1].Tab.TabId)
	assert.Equal(t, uint64(1), group.Tabs[0].CreatedRev)
	service.AssertLayoutSyncGraphForTest(t, want, service.ApplyLayoutSyncForTest(t, baseGraph, resumed))

	replacement := open(url, owner, id.Generate())
	require.Equal(t, moved.Rev, replacement.Rev)
	require.Empty(t, replacement.BaseId)
	service.AssertLayoutSyncGraphForTest(t, want, service.ApplyLayoutSyncForTest(t, baseGraph, replacement))
}

// archiveEventsEnv is a workspace environment with a live /ws/userevents endpoint.
type archiveEventsEnv struct {
	moveWorkspaceEnv
	broadcaster syncbus.SyncBroadcaster
	bearer      testBearer
	serverURL   string
	engine      *layout.Engine
	sections    leapmuxv1connect.SectionServiceClient
}

func newArchiveEventsEnv(t *testing.T, username, scopes string) archiveEventsEnv {
	t.Helper()
	e := newMoveWorkspaceEnv(t, username)
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(e.st, broadcaster, service.NewLayoutAuthChecker(e.st))
	t.Cleanup(engine.Close)
	bearer := newScopedAPIBearer(t, e.st, e.owner.String(), scopes)
	mux := http.NewServeMux()
	mux.Handle(contracts.WSRouteUserEvents, service.NewUserEventsHandler(
		e.st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv))
	interceptor, cache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{
		SessionHasher: hubtestutil.TestSecretHasher(), Store: e.st, TokenValidator: bearer.tv,
	})
	t.Cleanup(cache.Stop)
	server := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterSectionServiceHandler(server, service.NewSectionService(e.st))
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	sectionsClient := leapmuxv1connect.NewSectionServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	e.svc = e.svc.WithBroadcaster(broadcaster)
	return archiveEventsEnv{moveWorkspaceEnv: e, broadcaster: broadcaster, bearer: bearer, serverURL: srv.URL, engine: engine, sections: sectionsClient}
}

func workspaceIDs(delta *leapmuxv1.WorkspacesDelta) []string {
	return store.MapSlice(delta.GetWorkspaces(), (*leapmuxv1.Workspace).GetId)
}

func layoutWorkspaceIDs(snapshot *leapmuxv1.LayoutStateSnapshot) []string {
	return store.MapSlice(snapshot.GetWorkspaces(), (*leapmuxv1.WorkspaceLayoutSummary).GetWorkspaceId)
}

// sectionsOfItems maps each placed workspace to its section.
func sectionsOfItems(delta *leapmuxv1.SectionsDelta) map[string]string {
	out := make(map[string]string, len(delta.GetItems()))
	for _, item := range delta.GetItems() {
		out[item.GetWorkspaceId()] = item.GetSectionId()
	}
	return out
}

func TestUserEvents_ArchivedWorkspacesLeaveTheLiveSnapshot(t *testing.T) {
	t.Parallel()
	e := newArchiveEventsEnv(t, "archived-snapshot", "workspace:read")
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	var archived []string
	for range 50 {
		workspaceID := storetest.SeedWorkspace(t, e.st, e.owner.String())
		placeWorkspaceInSection(t, e.st, e.owner.String(), workspaceID, e.archivedID)
		archived = append(archived, workspaceID)
	}

	boot := readWatchUserEvent(t, ctx, dialUserEvents(t, ctx, e.serverURL, e.bearer, channelwire.UserEventsOptions{})).GetBootstrap()
	require.NotNil(t, boot)
	assert.Equal(t, []string{e.workspaceID}, workspaceIDs(boot.GetWorkspaces()))
	assert.Equal(t, []string{e.workspaceID}, layoutWorkspaceIDs(boot.GetLayout()))
	sections := sectionsOfItems(boot.GetSections())
	for _, workspaceID := range archived {
		assert.Equal(t, e.archivedID, sections[workspaceID], "a client tells an archived workspace from a deleted one by its item")
	}

	boot = readWatchUserEvent(t, ctx, dialUserEvents(t, ctx, e.serverURL, e.bearer, channelwire.UserEventsOptions{
		WorkspaceIDs: []string{archived[7]},
	})).GetBootstrap()
	require.NotNil(t, boot)
	require.Equal(t, []string{archived[7]}, workspaceIDs(boot.GetWorkspaces()))
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, boot.GetWorkspaces().GetWorkspaces()[0].GetArchiveState())
	assert.Equal(t, []string{archived[7]}, layoutWorkspaceIDs(boot.GetLayout()))
}

func TestUserEvents_ArchiveAndUnarchiveReachAConnectedClient(t *testing.T) {
	t.Parallel()
	e := newArchiveEventsEnv(t, "archive-delta", "workspace:read")
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	other := storetest.SeedWorkspace(t, e.st, e.owner.String())
	placeWorkspaceInSection(t, e.st, e.owner.String(), other, e.inProgressID)
	conn := dialUserEvents(t, ctx, e.serverURL, e.bearer, channelwire.UserEventsOptions{})
	boot := readWatchUserEvent(t, ctx, conn).GetBootstrap()
	require.ElementsMatch(t, []string{e.workspaceID, other}, layoutWorkspaceIDs(boot.GetLayout()))
	require.Len(t, boot.GetLayout().GetTabs(), 3)

	require.NoError(t, e.move(e.ownerCtx(), e.archivedID, "", expectActive))
	delta := readWatchUserEvent(t, ctx, conn).GetDelta()
	assert.Equal(t, []string{other}, workspaceIDs(delta.GetWorkspaces()))
	require.NotNil(t, delta.GetLayout(), "one delta removes the layout")
	assert.Equal(t, []string{other}, layoutWorkspaceIDs(delta.GetLayout()))
	assert.Empty(t, delta.GetLayout().GetTabs())
	assert.Equal(t, e.archivedID, sectionsOfItems(delta.GetSections())[e.workspaceID])
	for _, item := range delta.GetSections().Items {
		if item.WorkspaceId == e.workspaceID {
			assert.Equal(t, delta.Sections.Rev, item.ArchivedLayoutRev)
		}
	}

	require.NoError(t, e.move(e.ownerCtx(), e.inProgressID, "", expectArchived))
	delta = readWatchUserEvent(t, ctx, conn).GetDelta()
	assert.ElementsMatch(t, []string{e.workspaceID, other}, workspaceIDs(delta.GetWorkspaces()))
	require.NotNil(t, delta.GetLayout(), "one delta brings the layout back")
	assert.ElementsMatch(t, []string{e.workspaceID, other}, layoutWorkspaceIDs(delta.GetLayout()))
	assert.Len(t, delta.GetLayout().GetTabs(), 3)
	assert.Equal(t, e.inProgressID, sectionsOfItems(delta.GetSections())[e.workspaceID])
}

func TestUserEvents_ArchivedTabOrderSendsAnEmptyActivePatch(t *testing.T) {
	t.Parallel()
	e := newArchiveEventsEnv(t, "archive-order", "workspace:read worker:read")
	ctx := utiltest.WallClockContext(t)
	active := storetest.SeedWorkspace(t, e.st, e.owner.String())
	placeWorkspaceInSection(t, e.st, e.owner.String(), active, e.inProgressID)
	require.NoError(t, e.move(e.ownerCtx(), e.archivedID, "", expectActive))
	archivedBefore := e.item(t)
	require.NotZero(t, archivedBefore.ArchivedLayoutRev)
	conn := dialUserEvents(t, ctx, e.serverURL, e.bearer, channelwire.UserEventsOptions{LayoutSync: "full"})
	boot := readWatchUserEvent(t, ctx, conn).GetBootstrap().GetLayoutSync()
	require.NotNil(t, boot)
	graph := service.ApplyLayoutSyncForTest(t, nil, boot)
	require.Equal(t, []string{active}, layoutWorkspaceIDs(graph))
	require.Empty(t, graph.Tabs)

	result, err := e.engine.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner: e.owner, PrincipalID: e.owner.String(), CanArrangeSidebar: true,
		Commands: []*leapmuxv1.LayoutCommandEnvelope{{IdempotencyKey: id.Generate(), Command: &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReorderTabs{ReorderTabs: &leapmuxv1.ReorderTabsCommand{
				WorkspaceId: e.workspaceID,
				Source:      &leapmuxv1.SidebarTabRef{Tab: &leapmuxv1.TabIdent{TabId: "file-a", TabType: leapmuxv1.TabType_TAB_TYPE_FILE}},
				Anchor:      &leapmuxv1.SidebarTabRef{Tab: &leapmuxv1.TabIdent{TabId: "agent-a", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			}},
		}}},
	})
	require.NoError(t, err)
	require.Equal(t, archivedBefore.ArchivedLayoutRev, result.Results[0].GetCommitted().GetPreviousArchivedLayoutRev())
	delta := readWatchUserEvent(t, ctx, conn).GetDelta()
	patch := delta.GetLayoutSync()
	require.NotNil(t, patch)
	require.Equal(t, boot.SnapshotId, patch.BaseId)
	require.NotNil(t, patch.GetRecords())
	require.Zero(t, proto.Size(patch.GetRecords()))
	want, err := e.engine.GetSnapshot(ctx, e.owner, []string{active})
	require.NoError(t, err)
	service.AssertLayoutSyncGraphForTest(t, want, service.ApplyLayoutSyncForTest(t, graph, patch))

	findItem := func(items []*leapmuxv1.SectionItem) *leapmuxv1.SectionItem {
		t.Helper()
		for _, item := range items {
			if item.WorkspaceId == e.workspaceID {
				return item
			}
		}
		require.Fail(t, "archived workspace is missing from the section items")
		return nil
	}
	item := findItem(delta.GetSections().GetItems())
	require.Greater(t, item.ArchivedLayoutRev, archivedBefore.ArchivedLayoutRev)
	assert.Equal(t, result.Rev, item.ArchivedLayoutRev)
	assert.Equal(t, archivedBefore.SectionID, item.SectionId)
	httpCtx, request := connect.NewClientContext(ctx)
	request.RequestHeader().Set("Authorization", e.bearer.authHeader().Get("Authorization"))
	sections, err := e.sections.ListSections(httpCtx, &leapmuxv1.ListSectionsRequest{})
	require.NoError(t, err)
	assert.True(t, proto.Equal(item, findItem(sections.GetItems())))
}

// A read can see an archive that committed but did not publish its notification yet. The
// delta must then say where the workspace went, or a client takes it for a deletion.
func TestUserEvents_AWorkspacesDeltaCarriesTheSectionsOfAnUnpublishedArchive(t *testing.T) {
	t.Parallel()
	e := newArchiveEventsEnv(t, "archive-race", "workspace:read")
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()
	conn := dialUserEvents(t, ctx, e.serverURL, e.bearer, channelwire.UserEventsOptions{})
	require.NotNil(t, readWatchUserEvent(t, ctx, conn).GetBootstrap())

	silent := e.moveWorkspaceEnv
	silent.svc = service.NewWorkspaceService(e.st, nil)
	require.NoError(t, silent.move(e.ownerCtx(), e.archivedID, "", expectActive))
	rev, err := e.st.UserSync().GetRev(ctx, e.owner)
	require.NoError(t, err)
	e.broadcaster.Publish(e.owner, syncbus.Notification{Rev: rev, Domains: syncbus.DomainWorkspaces | syncbus.DomainLayoutJournal})
	delta := readWatchUserEvent(t, ctx, conn).GetDelta()
	require.NotNil(t, delta.GetWorkspaces())
	assert.Empty(t, delta.GetWorkspaces().GetWorkspaces())
	require.NotNil(t, delta.GetSections())
	assert.Equal(t, e.archivedID, sectionsOfItems(delta.GetSections())[e.workspaceID])
}
