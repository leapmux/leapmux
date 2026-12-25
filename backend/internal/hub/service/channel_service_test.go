package service_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/sendq"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/mail"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

type channelTestEnv struct {
	channelClient   leapmuxv1connect.ChannelServiceClient
	connectorClient leapmuxv1connect.WorkerConnectorServiceClient
	mgmtClient      leapmuxv1connect.WorkerManagementServiceClient
	authClient      leapmuxv1connect.AuthServiceClient
	store           store.Store
	workerMgr       *workermgr.Manager
	channelMgr      *channelmgr.Manager
	pending         *workermgr.PendingRequests
	mux             *http.ServeMux
	server          *httptest.Server
	// clock drives the connector's hello deadline.
	clock *quartz.Mock
	reach *countingReachAuthorizer
}

type countingReachAuthorizer struct {
	delegate workermgr.ReachAuthorizer
	calls    atomic.Int64
}

func (a *countingReachAuthorizer) AuthorizeWorkerReach(ctx context.Context, user *auth.UserInfo, workerID string) error {
	a.calls.Add(1)
	return a.delegate.AuthorizeWorkerReach(ctx, user, workerID)
}

func setupChannelTestServer(t *testing.T) *channelTestEnv {
	t.Helper()

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	err = st.Migrator().Migrate(context.Background())
	require.NoError(t, err)

	hubtestutil.CreateTestAdmin(t, st)

	cfg := testConfig()
	set := servicetest.NewSettingsManager(t, st)
	clock := testutil.NewQuartzMock(t)
	reach := &countingReachAuthorizer{delegate: service.NewWorkerReachAuthorizer(st)}
	wMgr := workermgr.New(reach)
	cMgr := channelmgr.New(0)
	pendingReqs := workermgr.NewPendingRequests(func() time.Duration { return settings.DefaultTimeouts.APITimeout() })

	mux := http.NewServeMux()
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	t.Cleanup(sc.Stop)
	connectServer := connect.NewServer(interceptor)

	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, service.NewAuthService(servicetest.AuthServiceDeps(st, cfg, set, auth.NewCredentialLifecycleEffects(nil, nil, nil))))

	connector := service.NewWorkerConnectorService(service.WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
		Store:             st,
		WorkerManager:     wMgr,
		ChannelManager:    nil,
		PendingRequests:   nil,
		Notifier:          nil,
		LayoutEngine:      nil,
		QueuePool:         sendq.NewMaxBytesPoolForTest(),
		Clock:             clock,
		DeregisterEffects: service.NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           servicetest.CredentialNotices(),
		Approvals:         servicetest.RegistrationApprovals(),
	})
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(connectServer, connector)
	mux.Handle(channelwire.WSRouteWorker, service.NewWorkerStreamHandler(connector).WithForcedKeepaliveProbesForTest(make(chan time.Time), time.Second))

	leapmuxv1connect.RegisterWorkerManagementServiceHandler(connectServer,
		service.NewWorkerManagementService(st, hubtestutil.TestSecretHasher(), wMgr, nil, mail.NewStubSender(), mail.Renderer{}, set, servicetest.RegistrationApprovals()))

	channelSvc := service.NewChannelService(st, wMgr, cMgr, pendingReqs, sc)
	leapmuxv1connect.RegisterChannelServiceHandler(connectServer, channelSvc)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return &channelTestEnv{
		channelClient:   leapmuxv1connect.NewChannelServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))),
		connectorClient: workerhub.NewConnectorClient(server.Client(), server.URL),
		mgmtClient:      leapmuxv1connect.NewWorkerManagementServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))),
		authClient:      leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0)))),
		store:           st,
		workerMgr:       wMgr,
		channelMgr:      cMgr,
		pending:         pendingReqs,
		mux:             mux,
		server:          server,
		clock:           clock,
		reach:           reach,
	}
}

// postQuantumHello returns a valid hello with a key bundle derived from fill.
func postQuantumHello(fill byte) *leapmuxv1.WorkerHello {
	return &leapmuxv1.WorkerHello{
		Keys:           workerkeystest.Keys(fill),
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
	}
}

func helloRequest(hello *leapmuxv1.WorkerHello) *leapmuxv1.ConnectRequest {
	return &leapmuxv1.ConnectRequest{Payload: &leapmuxv1.ConnectRequest_Hello{Hello: hello}}
}

// requireHandshake asserts that GetWorkerHandshakeParams answers with exactly
// the keys and the mode of want.
func (e *channelTestEnv) requireHandshake(t *testing.T, ctx context.Context, token, workerID string, want *leapmuxv1.WorkerHello) {
	t.Helper()
	before := e.reach.calls.Load()
	resp, err := e.channelClient.GetWorkerHandshakeParams(authedReq(ctx,
		&leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: workerID}, token))
	require.NoError(t, err)
	assert.Equal(t, before+1, e.reach.calls.Load(), "one request must select and authorize one live connection")
	assert.True(t, proto.Equal(want.GetKeys(), resp.GetKeys()), "the keys must be the selected connection's")
	assert.Equal(t, want.GetEncryptionMode(), resp.GetEncryptionMode(), "the mode must be the selected connection's")
}

func (e *channelTestEnv) adminToken(t *testing.T) string {
	t.Helper()
	ctx, info := connect.NewClientContext(context.Background())
	_, err := e.authClient.Login(ctx, &leapmuxv1.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	require.NoError(t, err)
	return sessionFromCookie(t, info.ResponseHeader().Get("Set-Cookie"))
}

func (e *channelTestEnv) createWorker(t *testing.T, token string) string {
	t.Helper()
	return e.createWorkerWithKeys(t, token, workerkeystest.SeededWorkerFill)
}

// createWorkerWithKeys registers a Worker with an explicit key set, for the
// tests whose connection presents that set.
func (e *channelTestEnv) createWorkerWithKeys(t *testing.T, token string, fill byte) string {
	return e.registerWorkerWithKeys(t, token, fill).GetWorkerId()
}

func (e *channelTestEnv) registerWorkerWithKeys(t *testing.T, token string, fill byte) *leapmuxv1.RegisterResponse {
	t.Helper()
	ctx := context.Background()

	// An authenticated user mints a registration key, then the worker presents
	// it as a bearer credential. We exercise the actual RPC path here so the
	// auth interceptor allowlist and the consume transaction are covered
	// alongside the channel tests.
	createCtx, createReq := authedReq(ctx, &leapmuxv1.CreateRegistrationKeyRequest{}, token)
	createResp, err := e.mgmtClient.CreateRegistrationKey(createCtx, createReq)
	require.NoError(t, err)

	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+createResp.GetRegistrationKey())
	regResp, err := e.connectorClient.Register(ctx, &leapmuxv1.RegisterRequest{
		Keys:      workerkeystest.Keys(fill),
		AttemptId: testAttemptID(t),
	})
	require.NoError(t, err)

	return regResp
}

func registerOnlineWorker(t *testing.T, env *channelTestEnv, workerID string, hello *leapmuxv1.WorkerHello) {
	t.Helper()
	conn := workermgrtest.NewConnWithHello(t, workerID, hello, func(*leapmuxv1.ConnectResponse) error { return nil })
	requireWorkerConnectionRegistration(t, env.workerMgr, conn)
}

func TestGetWorkerHandshakeParams(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	workerID := env.createWorker(t, token)
	original := postQuantumHello(0x5a)
	registerOnlineWorker(t, env, workerID, original)
	env.requireHandshake(t, ctx, token, workerID, original)

	replacement := postQuantumHello(0x6b)
	// Only the registry fixture can install an unsupported mode. Distinct
	// modes let this test detect a response built from two connections.
	replacement.EncryptionMode = leapmuxv1.EncryptionMode(99)
	conn := workermgrtest.NewConnWithHello(t, workerID, replacement, func(*leapmuxv1.ConnectResponse) error { return nil })
	replaced, err := env.workerMgr.Register(conn)
	require.NoError(t, err)
	require.NotNil(t, replaced)
	env.requireHandshake(t, ctx, token, workerID, replacement)
}

// workerStreams registers a Worker and returns the HTTP server used to dial
// its stream.
func workerStreams(t *testing.T) (env *channelTestEnv, ctx context.Context, token, workerID, authToken string, server *httptest.Server) {
	t.Helper()
	return workerStreamsWithFill(t, workerkeystest.SeededWorkerFill)
}

// workerStreamsWithFill is workerStreams for a test whose hellos are filled with
// something else.
func workerStreamsWithFill(t *testing.T, fill byte) (env *channelTestEnv, ctx context.Context, token, workerID, authToken string, server *httptest.Server) {
	t.Helper()
	env = setupChannelTestServer(t)
	ctx = testutil.DeadlineContext(t)
	token = env.adminToken(t)
	registered := env.registerWorkerWithKeys(t, token, fill)
	return env, ctx, token, registered.GetWorkerId(), registered.GetAuthToken(), env.server
}

// connectWorker opens a stream, sends hello, and waits for the identity frame
// that proves the Hub registered the connection.
func connectWorker(t *testing.T, ctx context.Context, server *httptest.Server, authToken string, hello *leapmuxv1.WorkerHello) *workerTestPeer {
	t.Helper()
	stream := dialWorker(t, ctx, server, authToken)
	require.NoError(t, stream.Send(helloRequest(hello)))
	identity, err := stream.Receive()
	require.NoError(t, err)
	require.NotNil(t, identity.GetWorkerIdentity(), "the first frame after a valid hello is WorkerIdentity")
	return stream
}

func TestGetWorkerHandshakeParamsAnswersTheRegisteredConnectionUntilAReplacementSendsItsHello(t *testing.T) {
	t.Parallel()
	env, ctx, token, workerID, authToken, server := workerStreamsWithFill(t, 0xa1)

	helloA := postQuantumHello(0xa1)
	connectWorker(t, ctx, server, authToken, helloA)
	firstConn := env.workerMgr.ConnForTrustedPath(workerID)
	require.NotNil(t, firstConn)
	env.requireHandshake(t, ctx, token, workerID, helloA)

	// Connection B opens and withholds its hello. The hello timer proves B's
	// handler is running and waiting for it.
	newTimer, stopTimer := testutil.NewTimerTraps(t, env.clock, "worker-hello")
	streamB := dialWorker(t, ctx, server, authToken)
	testutil.WaitForTimer(t, ctx, newTimer)
	require.Same(t, firstConn, env.workerMgr.ConnForTrustedPath(workerID))
	env.requireHandshake(t, ctx, token, workerID, helloA)

	// Both streams must advertise the registered bundle and supported mode.
	// Observe the connection change once B receives its greeting.
	helloB := postQuantumHello(0xa1)
	require.NoError(t, streamB.Send(helloRequest(helloB)))
	stopTimer.MustWait(ctx).MustRelease(ctx)
	identityB, err := streamB.Receive()
	require.NoError(t, err)
	require.NotNil(t, identityB.GetWorkerIdentity())
	replacementConn := env.workerMgr.ConnForTrustedPath(workerID)
	require.NotNil(t, replacementConn)
	assert.NotSame(t, firstConn, replacementConn)
	env.requireHandshake(t, ctx, token, workerID, helloB)
}

// A replacement connection is invisible to GetWorkerHandshakeParams until the
// moment the registry selects it: after its hello is read and before it is
// registered, and after a refusal, the answer is still the current
// connection's.
func TestGetWorkerHandshakeParamsAnswersFromTheSelectedConnection(t *testing.T) {
	t.Parallel()
	env, ctx, token, workerID, authToken, server := workerStreamsWithFill(t, 0xa1)

	helloA := postQuantumHello(0xa1)
	connectWorker(t, ctx, server, authToken, helloA)
	firstConn := env.workerMgr.ConnForTrustedPath(workerID)
	require.NotNil(t, firstConn)

	// Gate B between its hello and its registration: receiveHello stops its
	// hello timer as it returns, and the trap parks it there.
	newTimer, stopTimer := testutil.NewTimerTraps(t, env.clock, "worker-hello")
	helloB := postQuantumHello(0xa1)
	streamB := dialWorker(t, ctx, server, authToken)
	require.NoError(t, streamB.Send(helloRequest(helloB)))
	testutil.WaitForTimer(t, ctx, newTimer)
	stop := stopTimer.MustWait(ctx)
	require.Same(t, firstConn, env.workerMgr.ConnForTrustedPath(workerID))
	env.requireHandshake(t, ctx, token, workerID, helloA)
	stop.MustRelease(ctx)
	identityB, err := streamB.Receive()
	require.NoError(t, err)
	require.NotNil(t, identityB.GetWorkerIdentity())
	replacementConn := env.workerMgr.ConnForTrustedPath(workerID)
	require.NotNil(t, replacementConn)
	assert.NotSame(t, firstConn, replacementConn)
	env.requireHandshake(t, ctx, token, workerID, helloB)
}

// A refused replacement leaves the registered connection's answer unchanged.
func TestGetWorkerHandshakeParamsIgnoresARefusedReplacement(t *testing.T) {
	t.Parallel()
	env, ctx, token, workerID, authToken, server := workerStreamsWithFill(t, 0xa1)

	helloA := postQuantumHello(0xa1)
	connectWorker(t, ctx, server, authToken, helloA)
	firstConn := env.workerMgr.ConnForTrustedPath(workerID)
	require.NotNil(t, firstConn)

	// A malformed hello: refused before the pin is even compared.
	bad := postQuantumHello(0xc3)
	bad.Keys.P521 = bad.Keys.P521[:16]
	streamC := dialWorker(t, ctx, server, authToken)
	require.NoError(t, streamC.Send(helloRequest(bad)))
	_, err := streamC.Receive()
	require.Error(t, err)
	requireWorkerClose(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage)
	require.Same(t, firstConn, env.workerMgr.ConnForTrustedPath(workerID))
	env.requireHandshake(t, ctx, token, workerID, helloA)

	// A complete key set that is not the pinned one: refused by the pin.
	other := postQuantumHello(0xc3)
	streamD := dialWorker(t, ctx, server, authToken)
	require.NoError(t, streamD.Send(helloRequest(other)))
	_, err = streamD.Receive()
	require.Error(t, err)
	requireWorkerClose(t, err, websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonKeysDiffer)
	require.Same(t, firstConn, env.workerMgr.ConnForTrustedPath(workerID))
	env.requireHandshake(t, ctx, token, workerID, helloA)
}

// The Hub refuses every first message that is not a usable hello, before it
// registers anything.
func TestConnectRefusesAnUnusableFirstMessage(t *testing.T) {
	t.Parallel()
	env, ctx, token, workerID, authToken, server := workerStreams(t)

	short := postQuantumHello(0x01)
	short.Keys.P521 = short.Keys.P521[:31]
	unspecified := postQuantumHello(0x02)
	unspecified.EncryptionMode = leapmuxv1.EncryptionMode_ENCRYPTION_MODE_UNSPECIFIED
	pqNoMlkem := postQuantumHello(0x03)
	pqNoMlkem.Keys.Mlkem = nil
	pqNoSlhdsa := postQuantumHello(0x04)
	pqNoSlhdsa.Keys.Slhdsa = nil
	shortMlkem := postQuantumHello(0x05)
	shortMlkem.Keys.Mlkem = bytes.Repeat([]byte{0x05}, 100)
	unknown := postQuantumHello(0x06)
	unknown.EncryptionMode = leapmuxv1.EncryptionMode(99)

	for name, first := range map[string]*leapmuxv1.ConnectRequest{
		"a tab inventory":                     {Payload: &leapmuxv1.ConnectRequest_WorkerTabInventory{WorkerTabInventory: &leapmuxv1.WorkerTabInventory{Complete: true}}},
		"a hello with no keys":                helloRequest(&leapmuxv1.WorkerHello{EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM}),
		"an unspecified mode":                 helloRequest(unspecified),
		"a short p521 key":                    helloRequest(short),
		"a post-quantum hello with no mlkem":  helloRequest(pqNoMlkem),
		"a post-quantum hello with no slhdsa": helloRequest(pqNoSlhdsa),
		"a short mlkem key":                   helloRequest(shortMlkem),
		"an unknown mode":                     helloRequest(unknown),
	} {
		t.Run(name, func(t *testing.T) {
			stream := dialWorker(t, ctx, server, authToken)
			require.NoError(t, stream.Send(first))
			_, err := stream.Receive()
			require.Error(t, err)
			requireWorkerClose(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage)
		})
	}
	_, err := env.channelClient.GetWorkerHandshakeParams(authedReq(ctx,
		&leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: workerID}, token))
	require.Error(t, err, "no refused connection may be listed online")
}

// A hello that never arrives ends the stream at the hello deadline.
func TestConnectEndsAStreamWhoseHelloNeverArrives(t *testing.T) {
	t.Parallel()
	env, ctx, _, _, authToken, server := workerStreams(t)

	newTimer, stopTimer := testutil.NewTimerTraps(t, env.clock, "worker-hello")
	stream := dialWorker(t, ctx, server, authToken)
	delay := testutil.WaitForTimer(t, ctx, newTimer)
	testutil.AdvanceAndAwaitStop(t, ctx, env.clock, delay, stopTimer)

	_, err := stream.Receive()
	require.Error(t, err)
	requireWorkerClose(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonHelloTimeout)
}

// A worker that hangs up before its hello closes the stream without error,
// and the Hub never lists it online.
func TestConnectEndsQuietlyWhenTheWorkerClosesBeforeItsHello(t *testing.T) {
	t.Parallel()
	env, ctx, token, workerID, authToken, server := workerStreams(t)

	stream := dialWorker(t, ctx, server, authToken)
	require.NoError(t, stream.Close())
	_, err := stream.Receive()
	require.ErrorIs(t, err, net.ErrClosed, "a hang-up before the hello is no protocol error")

	_, err = env.channelClient.GetWorkerHandshakeParams(authedReq(ctx,
		&leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: workerID}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err), "a connection with no hello is never registered")
}

// The stream has one receive pump, which starts before the hello and reads ahead
// during the pin check. A message that follows the hello at once must still
// reach the main loop, after the identity frame.
func TestConnectProcessesAMessageThatFollowsTheHelloAtOnce(t *testing.T) {
	t.Parallel()
	_, ctx, _, _, authToken, server := workerStreamsWithFill(t, 0x22)

	stream := dialWorker(t, ctx, server, authToken)
	require.NoError(t, stream.Send(helloRequest(postQuantumHello(0x22))))
	require.NoError(t, stream.Send(&leapmuxv1.ConnectRequest{
		RequestId: "r1", Payload: &leapmuxv1.ConnectRequest_WorkerTabInventory{WorkerTabInventory: &leapmuxv1.WorkerTabInventory{Complete: true}},
	}))

	first, err := stream.Receive()
	require.NoError(t, err)
	require.NotNil(t, first.GetWorkerIdentity(), "the identity frame stays first")
	second, err := stream.Receive()
	require.NoError(t, err)
	assert.NotNil(t, second.GetWorkerTabInventoryResp(), "the main loop answers the message the pump read ahead")
	assert.Equal(t, "r1", second.GetRequestId())
}

// A second hello on one stream is a protocol error.
func TestConnectRefusesASecondHello(t *testing.T) {
	t.Parallel()
	_, ctx, _, _, authToken, server := workerStreamsWithFill(t, 0x21)

	stream := connectWorker(t, ctx, server, authToken, postQuantumHello(0x21))
	require.NoError(t, stream.Send(helloRequest(postQuantumHello(0x21))))
	for {
		_, err := stream.Receive()
		if err != nil {
			requireWorkerClose(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage)
			return
		}
	}
}

func TestGetWorkerHandshakeParams_NotFound(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	_, err := env.channelClient.GetWorkerHandshakeParams(authedReq(ctx,
		&leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: "nonexistent"}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestGetWorkerHandshakeParams_EmptyWorkerID(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	_, err := env.channelClient.GetWorkerHandshakeParams(authedReq(ctx,
		&leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: ""}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestGetWorkerHandshakeParams_WorkerOffline(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	// Worker exists with a public key but is not registered as online.
	workerID := env.createWorker(t, token)

	_, err := env.channelClient.GetWorkerHandshakeParams(authedReq(ctx,
		&leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: workerID}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
}

func TestGetWorkerHandshakeParams_RejectsStaleAuthGeneration(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	checker := &freshnessAfterNCalls{staleAfter: 0}
	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, checker)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{
		ID: userid.MustNew(env.user.ID), Username: env.user.Username, AuthGeneration: 0,
	})

	_, err := channelSvc.GetWorkerHandshakeParams(ctx, &leapmuxv1.GetWorkerHandshakeParamsRequest{
		WorkerId: env.workerID,
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.Equal(t, int32(1), checker.calls.Load(), "handshake params should reject stale auth before worker lookup")
}

func TestOpenChannel_WorkerOffline(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	workerID := env.createWorker(t, token)

	_, err := env.channelClient.OpenChannel(authedReq(ctx,
		&leapmuxv1.OpenChannelRequest{
			WorkerId:         workerID,
			HandshakePayload: []byte("handshake-msg-1"),
		}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
}

func TestOpenChannel_EmptyFields(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	// Empty worker_id.
	_, err := env.channelClient.OpenChannel(authedReq(ctx,
		&leapmuxv1.OpenChannelRequest{
			WorkerId:         "",
			HandshakePayload: []byte("data"),
		}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestOpenChannel_WithMockWorker(t *testing.T) {
	t.Parallel()
	env := setupChannelTestServer(t)
	token := env.adminToken(t)
	workerID := env.createWorker(t, token)
	sent, capture := captureChannelOpenFrames()
	conn := workermgrtest.NewConnWithWrite(t, workerID, capture)
	requireWorkerConnectionRegistration(t, env.workerMgr, conn)
	sentMsg := env.openChannelUntilForwarded(t, token, &leapmuxv1.OpenChannelRequest{
		WorkerId: workerID, HandshakePayload: []byte("handshake-msg-1"),
	}, sent)
	assert.Equal(t, uint64(contracts.MaxMessageSize), sentMsg.GetChannelOpen().GetMaxMessageSize(),
		"hub must announce its resolved max_message_size on ChannelOpenRequest")
	assert.Empty(t, sentMsg.GetChannelOpen().GetRelayWorkerId(),
		"a credential that no Worker minted states no relay, so its requests cannot state a call source")
}

func captureChannelOpenFrames() (<-chan *leapmuxv1.ConnectResponse, func(*leapmuxv1.ConnectResponse) error) {
	captured := make(chan *leapmuxv1.ConnectResponse, 1)
	return captured, func(frame *leapmuxv1.ConnectResponse) error {
		if frame.GetChannelOpen() != nil {
			select {
			case captured <- frame:
			default:
			}
		}
		return nil
	}
}

func requireWorkerConnectionRegistration(t *testing.T, manager *workermgr.Manager, conn *workermgr.Conn) {
	t.Helper()
	_, err := manager.Register(conn)
	require.NoError(t, err)
}

func (e *channelTestEnv) openChannelUntilForwarded(t *testing.T, token string, request *leapmuxv1.OpenChannelRequest, forwarded <-chan *leapmuxv1.ConnectResponse) *leapmuxv1.ConnectResponse {
	t.Helper()
	deadline := testutil.DeadlineContext(t)
	ctx, cancel := context.WithCancel(deadline)
	result := make(chan error, 1)
	rpcDone := make(chan struct{})
	go func() {
		defer close(rpcDone)
		_, err := e.channelClient.OpenChannel(authedReq(ctx, request, token))
		result <- err
	}()
	defer func() { cancel(); <-rpcDone }()
	var frame *leapmuxv1.ConnectResponse
	select {
	case frame = <-forwarded:
	case err := <-result:
		t.Fatalf("OpenChannel finished before forwarding to the worker: %v", err)
	case <-deadline.Done():
		t.Fatalf("the worker did not receive ChannelOpen: %v", deadline.Err())
	}
	require.NotNil(t, frame.GetChannelOpen())
	assert.Equal(t, request.GetHandshakePayload(), frame.GetChannelOpen().GetHandshakePayload())
	cancel()
	select {
	case err := <-result:
		require.Error(t, err)
		assert.Equal(t, connect.CodeCanceled, connect.CodeOf(err), "the unacknowledged request must end through explicit cancellation")
	case <-deadline.Done():
		t.Fatal("OpenChannel did not return after cancellation")
	}
	return frame
}

type freshnessAfterNCalls struct {
	calls      atomic.Int32
	staleAfter int32
}

type allowAllAuthFreshness struct{}

func (allowAllAuthFreshness) IsAuthContextCurrent(*auth.UserInfo) bool { return true }

func (allowAllAuthFreshness) CurrentCredentialExpiry(_ context.Context, u *auth.UserInfo) auth.CredentialDeadline {
	if u == nil {
		return auth.UnsetDeadline()
	}
	return u.CredentialExpiresAt
}

func TestNewChannelServiceRequiresAuthFreshnessChecker(t *testing.T) {
	t.Parallel()

	require.Panics(t, func() {
		service.NewChannelService(nil, nil, nil, nil, nil)
	})
	var typedNil *auth.AuthContextRegistry
	require.Panics(t, func() {
		service.NewChannelService(nil, nil, nil, nil, typedNil)
	})
}

func (c *freshnessAfterNCalls) IsAuthContextCurrent(*auth.UserInfo) bool {
	return c.calls.Add(1) <= c.staleAfter
}

func (c *freshnessAfterNCalls) CurrentCredentialExpiry(_ context.Context, u *auth.UserInfo) auth.CredentialDeadline {
	if u == nil {
		return auth.UnsetDeadline()
	}
	return u.CredentialExpiresAt
}

type directOpenChannelEnv struct {
	store       store.Store
	user        *store.User
	workerID    string
	workspaceID string
	worker      *workermgr.Manager
	channels    *channelmgr.Manager
	pending     *workermgr.PendingRequests
	sent        chan *leapmuxv1.ConnectResponse
}

func setupDirectOpenChannelEnv(t *testing.T) *directOpenChannelEnv {
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)

	user, err := st.Users().GetByUsername(context.Background(), hubtestutil.TestAdminUsername)
	require.NoError(t, err)

	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(user.ID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: userid.MustNew(user.ID), SealedMeta: sealtest.WorkspaceMeta(t, user.ID, workspaceID, "ws"), RootNodeID: id.Generate(),
	}))

	wMgr := workermgr.New(service.NewWorkerReachAuthorizer(st))
	cMgr := channelmgr.New(0)
	// Generous, because no test on this env asserts the deadline: every one of
	// them either completes the request from the conn's write callback or fails
	// before the request is ever issued. A short default is then a wall-clock
	// race the whole file runs against -- at 100ms, a `-race` run of the package
	// crossed it often enough to fail an assertion with CodeUnavailable, blaming
	// the error-code mapping for a timeout. Matches workermgr's own pending
	// tests. Handshake forwarding tests cancel explicitly after observing the
	// worker receive ChannelOpen, so a short setup deadline cannot hide admission.
	pendingReqs := workermgr.NewPendingRequests(func() time.Duration { return 30 * time.Second })
	sent := make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, workerID, func(msg *leapmuxv1.ConnectResponse) error {
		sent <- msg
		return nil

	})
	requireWorkerConnectionRegistration(t, wMgr, conn)
	return &directOpenChannelEnv{
		store:       st,
		user:        user,
		workerID:    workerID,
		workspaceID: workspaceID,
		worker:      wMgr,
		channels:    cMgr,
		pending:     pendingReqs,
		sent:        sent,
	}
}

func (e *directOpenChannelEnv) channelOpenResponder(respond func(*leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse) func(*leapmuxv1.ConnectResponse) error {
	return func(msg *leapmuxv1.ConnectResponse) error {
		e.sent <- msg
		if open := msg.GetChannelOpen(); open != nil {
			e.pending.Complete(msg.GetRequestId(), &leapmuxv1.ConnectRequest{
				Payload: &leapmuxv1.ConnectRequest_ChannelOpenResp{ChannelOpenResp: respond(open)},
			})
		}
		return nil
	}
}

func (e *directOpenChannelEnv) openStandardChannel() (*leapmuxv1.OpenChannelResponse, error) {
	channelSvc := service.NewChannelService(e.store, e.worker, e.channels, e.pending, allowAllAuthFreshness{})
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(e.user.ID), Username: e.user.Username})
	return channelSvc.OpenChannel(ctx, &leapmuxv1.OpenChannelRequest{WorkerId: e.workerID, HandshakePayload: []byte("handshake")})
}

func TestOpenChannel_UnregistersWhenAuthRevokedDuringRegistration(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)

	checker := &freshnessAfterNCalls{staleAfter: 1}
	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, checker)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{
		ID: userid.MustNew(env.user.ID), Username: env.user.Username, AuthGeneration: 0,
	})

	_, err := channelSvc.OpenChannel(ctx, &leapmuxv1.OpenChannelRequest{
		WorkerId:         env.workerID,
		HandshakePayload: []byte("handshake"),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.Empty(t, env.channels.CloseByUserRevocation(env.user.ID, 1), "stale auth must not leave a registered channel")
	assert.Equal(t, int32(2), checker.calls.Load(), "OpenChannel should check before and after registration")
	select {
	case <-env.sent:
		require.Fail(t, "stale auth must be rejected before the worker handshake is sent")
	default:
	}
}

func TestOpenChannel_ClosesWorkerChannelWhenAuthRevokedDuringHandshake(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 2)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			HandshakePayload: []byte("worker-handshake"),
			MaxMessageSize:   open.GetMaxMessageSize(),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	checker := &freshnessAfterNCalls{staleAfter: 3}
	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, checker)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{
		ID: userid.MustNew(env.user.ID), Username: env.user.Username, AuthGeneration: 0,
	})

	_, err := channelSvc.OpenChannel(ctx, &leapmuxv1.OpenChannelRequest{
		WorkerId:         env.workerID,
		HandshakePayload: []byte("handshake"),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.Empty(t, env.channels.CloseByUserRevocation(env.user.ID, 1), "stale auth must not leave a registered channel")
	assert.Equal(t, int32(4), checker.calls.Load(), "OpenChannel should re-check after the worker opens the channel")

	var openedID string
	select {
	case sentMsg := <-env.sent:
		open := sentMsg.GetChannelOpen()
		require.NotNil(t, open, "first worker message should open the channel")
		openedID = open.GetChannelId()
	default:
		require.Fail(t, "expected ChannelOpen to be sent to worker")
	}
	select {
	case sentMsg := <-env.sent:
		closeMsg := sentMsg.GetChannelClose()
		require.NotNil(t, closeMsg, "revoked auth after worker open must send ChannelClose")
		assert.Equal(t, openedID, closeMsg.GetChannelId())
	case <-time.After(time.Second):
		require.Fail(t, "expected ChannelClose to compensate for worker-side open")
	}
}

func TestOpenChannel_ClosesLocalChannelWhenOpenWriteFails(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 2)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(msg *leapmuxv1.ConnectResponse) error {
		env.sent <- msg
		if msg.GetChannelOpen() != nil {
			return errors.New("worker stream reset")
		}
		return nil
	})
	requireWorkerConnectionRegistration(t, env.worker, conn)
	_, err := env.openStandardChannel()
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	open := <-env.sent
	require.NotNil(t, open.GetChannelOpen())
	// A write failure fences the conn, so ChannelClose compensation cannot be
	// delivered on the dead stream. The local channel must still be torn down.
	assert.False(t, env.channels.Exists(open.GetChannelOpen().GetChannelId()))
	select {
	case msg := <-env.sent:
		t.Fatalf("fenced conn must not deliver further frames, got %T", msg.GetPayload())
	case <-time.After(50 * time.Millisecond):
	}
}

func TestOpenChannel_MapsWorkerErrorCodes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		code leapmuxv1.ChannelOpenErrorCode
		want connect.Code
	}{
		{
			name: "invalid max message size",
			code: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_INVALID_MAX_MESSAGE_SIZE,
			want: connect.CodeInvalidArgument,
		},
		{
			name: "channel already active",
			code: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE,
			want: connect.CodeFailedPrecondition,
		},
		{
			name: "no authenticated user",
			code: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_NO_AUTHENTICATED_USER,
			want: connect.CodeInternal,
		},
		{
			name: "handshake failed",
			code: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_HANDSHAKE_FAILED,
			want: connect.CodeInvalidArgument,
		},
		{
			name: "worker handshake capacity exhausted",
			code: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RESOURCE_EXHAUSTED,
			want: connect.CodeResourceExhausted,
		},
		{
			name: "unspecified stays internal",
			code: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_UNSPECIFIED,
			want: connect.CodeInternal,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupDirectOpenChannelEnv(t)
			env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
			conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
				return &leapmuxv1.ChannelOpenResponse{
					ChannelId: open.GetChannelId(),
					Error:     "worker reject: " + tc.name,
					ErrorCode: tc.code,
				}
			}))
			requireWorkerConnectionRegistration(t, env.worker, conn)

			_, err := env.openStandardChannel()
			require.Error(t, err)
			assert.Equal(t, tc.want, connect.CodeOf(err), "code %v must map via channelwire.ConnectCodeFromChannelOpenError", tc.code)
		})
	}
}

func TestOpenChannel_RejectsErrorCodeOnlyWithoutErrorString(t *testing.T) {
	t.Parallel()

	// Hub must fail closed when ErrorCode is set even if Error is empty, so a
	// buggy/hostile worker cannot fall through to the success path.
	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			ErrorCode:        leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE,
			MaxMessageSize:   uint64(contracts.MaxMessageSize),
			HandshakePayload: []byte("should-not-matter"),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	_, err := env.openStandardChannel()
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "worker rejected channel")
	assert.Contains(t, err.Error(), leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE.String(),
		"empty Error must fall back to the ErrorCode name so the reject is still attributable")
}

func TestOpenChannel_MapsInvalidMaxMessageSizeErrorCode(t *testing.T) {
	t.Parallel()

	// Kept as a focused alias of the table above for the original skew case.
	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId: open.GetChannelId(),
			Error:     "invalid hub max_message_size: below floor",
			ErrorCode: leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_INVALID_MAX_MESSAGE_SIZE,
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	_, err := env.openStandardChannel()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid hub max_message_size")
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err),
		"structured INVALID_MAX_MESSAGE_SIZE must map to InvalidArgument, not Internal")
}

func TestOpenChannel_UnspecifiedWorkerErrorStaysInternal(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId: open.GetChannelId(),
			Error:     "handshake failed: corrupt",
			// ErrorCode unspecified → Internal (retryable-looking
			// worker fault, not a client config mistake).
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	_, err := env.openStandardChannel()
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
}

func TestOpenChannel_RejectsWorkerEchoAboveHubMax(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	hubMax := 1 << 20 // 1 MiB — below the protocol default so an oversize echo is visible
	env.channels = channelmgr.New(hubMax)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			HandshakePayload: []byte("worker-handshake"),
			// Valid by itself, but above what this hub announced.
			MaxMessageSize: uint64(hubMax * 2),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	_, err := env.openStandardChannel()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "above hub max")
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err),
		"peer echo above hub max is a Hub↔Worker protocol fault, not a client InvalidArgument")
}

func TestOpenChannel_RejectsWorkerEchoInvalidMaxMessageSize(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		echo uint64
	}{
		{name: "zero", echo: 0},
		{name: "below floor", echo: 1},
		{name: "above ceiling", echo: uint64(contracts.MaxConfigurableMessageSize + 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupDirectOpenChannelEnv(t)
			env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
			conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
				return &leapmuxv1.ChannelOpenResponse{
					ChannelId:        open.GetChannelId(),
					HandshakePayload: []byte("worker-handshake"),
					MaxMessageSize:   tc.echo,
				}
			}))
			requireWorkerConnectionRegistration(t, env.worker, conn)

			_, err := env.openStandardChannel()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "max_message_size")
			assert.Equal(t, connect.CodeInternal, connect.CodeOf(err),
				"bad/missing worker echo is a peer/protocol fault, not a client InvalidArgument")
			if tc.echo == 0 {
				assert.Contains(t, err.Error(), "version skew")
			}
		})
	}
}

func TestOpenChannel_AdoptsWorkerLoweredMaxMessageSize(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	hubMax := 200_000
	lowered := 100_000
	env.channels = channelmgr.New(hubMax)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		assert.Equal(t, uint64(hubMax), open.GetMaxMessageSize(),
			"hub must announce its configured payload budget")
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			HandshakePayload: []byte("worker-handshake"),
			MaxMessageSize:   uint64(lowered),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	resp, err := env.openStandardChannel()
	require.NoError(t, err)
	assert.Equal(t, uint64(lowered), resp.GetMaxMessageSize())
	require.True(t, env.channels.Exists(resp.GetChannelId()))

	// Prove the per-channel tracker ceiling is MaxReassembledMessageSize(lowered):
	// past the bare payload must still fit (headroom), past the derived ceiling must not
	// (and must not silently keep the larger hub default).
	channelID := resp.GetChannelId()
	ceiling := channelwire.MaxReassembledMessageSize(lowered)
	chunkCiphertext := func(plaintext int) int {
		return plaintext + contracts.CorrelationIDBytes + contracts.NoiseAEADAuthTagSize
	}
	const (
		more = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
		last = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST
	)
	const piece = 40_000

	trackAccum := func(target int, final leapmuxv1.ChannelMessageFlags) error {
		total := 0
		for total+piece < target {
			if err := env.channels.AdmitFrame(channelID, channelmgr.FrontendToWorker, more, chunkCiphertext(piece)); err != nil {
				return err
			}
			total += piece
		}
		remain := target - total
		return env.channels.AdmitFrame(channelID, channelmgr.FrontendToWorker, final, chunkCiphertext(remain))
	}

	require.NoError(t, trackAccum(lowered+1, last),
		"reassembled ceiling must include envelope headroom past the bare payload")
	err = trackAccum(ceiling+1, more)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds max size")
}

func TestOpenChannel_ReturnsNegotiatedMaxMessageSize(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			HandshakePayload: []byte("worker-handshake"),
			MaxMessageSize:   open.GetMaxMessageSize(),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	resp, err := env.openStandardChannel()
	require.NoError(t, err)
	assert.Equal(t, uint64(contracts.MaxMessageSize), resp.GetMaxMessageSize(),
		"OpenChannelResponse must return the effective payload budget")
	assert.True(t, env.channels.Exists(resp.GetChannelId()))
}

// TestOpenChannel_PropagatesAuthenticatedUserId pins the user-owned model:
// OpenChannel must announce the authenticated principal both to the worker
// (ChannelOpenRequest.user_id) and back to the client (OpenChannelResponse.user_id).
func TestOpenChannel_PropagatesAuthenticatedUserId(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 1)
	var announcedToWorker string
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		announcedToWorker = open.GetUserId()
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			HandshakePayload: []byte("worker-handshake"),
			MaxMessageSize:   open.GetMaxMessageSize(),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	resp, err := env.openStandardChannel()
	require.NoError(t, err)
	assert.Equal(t, env.user.ID, announcedToWorker,
		"ChannelOpenRequest must carry the authenticated user id to the worker")
	assert.Equal(t, env.user.ID, resp.GetUserId(),
		"OpenChannelResponse must echo the authenticated user id to the client")
}

func TestOpenChannel_ClosesWhenCredentialExpires(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	env.sent = make(chan *leapmuxv1.ConnectResponse, 2)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
		return &leapmuxv1.ChannelOpenResponse{
			ChannelId:        open.GetChannelId(),
			HandshakePayload: []byte("worker-handshake"),
			MaxMessageSize:   open.GetMaxMessageSize(),
		}
	}))
	requireWorkerConnectionRegistration(t, env.worker, conn)

	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, allowAllAuthFreshness{})
	const sessionID = "channel-expiry-test"
	ctx := auth.WithUser(testutil.DeadlineContext(t), &auth.UserInfo{
		ID: userid.MustNew(env.user.ID), Username: env.user.Username,
		Credential: auth.SessionCredential(sessionID), CredentialExpiresAt: auth.NeverExpires(),
	})
	resp, err := channelSvc.OpenChannel(ctx, &leapmuxv1.OpenChannelRequest{
		WorkerId:         env.workerID,
		HandshakePayload: []byte("handshake"),
	})
	require.NoError(t, err)
	require.True(t, env.channels.Exists(resp.GetChannelId()))

	info, exists := env.channels.GetChannelInfo(resp.GetChannelId())
	require.True(t, exists)
	assert.Equal(t, auth.SessionCredential(sessionID), info.AuthInfo.Credential)
	assert.True(t, info.AuthInfo.CredentialExpiresAt.IsNever())
	env.channels.RescheduleExpiryBySession(sessionID, auth.DeadlineAt(time.Now().Add(-time.Minute)))
	for {
		select {
		case msg := <-env.sent:
			if closeMsg := msg.GetChannelClose(); closeMsg != nil {
				assert.Equal(t, resp.GetChannelId(), closeMsg.GetChannelId())
				assert.False(t, env.channels.Exists(resp.GetChannelId()))
				_, exists := env.channels.GetChannelInfo(resp.GetChannelId())
				assert.False(t, exists)
				return
			}
		case <-ctx.Done():
			t.Fatal("credential expiry must notify the Worker: ", ctx.Err())
		}
	}
}

func TestOpenChannel_UnboundDeadlineUsesWorkerTeardownAndRespectsFirstBind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		bindBefore bool
	}{
		{name: "unbound expiry", bindBefore: false},
		{name: "first bind", bindBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupDirectOpenChannelEnv(t)
			env.sent = make(chan *leapmuxv1.ConnectResponse, 4)
			conn := workermgrtest.NewConnWithWrite(t, env.workerID, env.channelOpenResponder(func(open *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
				return &leapmuxv1.ChannelOpenResponse{
					ChannelId:        open.GetChannelId(),
					HandshakePayload: []byte("worker-handshake"),
					MaxMessageSize:   open.GetMaxMessageSize(),
				}
			}))
			requireWorkerConnectionRegistration(t, env.worker, conn)

			const relayID = "existing-relay"
			env.channels.BindUser(env.user.ID, relayID, func(*leapmuxv1.ChannelMessage) error { return nil }, nil)
			var expire func()
			channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, allowAllAuthFreshness{}).
				WithUnboundSchedulerForTest(func(channelID string, delay time.Duration, onExpire func(channelmgr.ClosedChannel)) bool {
					assert.Equal(t, 30*time.Second, delay)
					expire = func() {
						closed := env.channels.CloseByIDIf(channelID, func(info channelmgr.ChannelInfo) bool {
							return info.ConnID == ""
						})
						for _, item := range closed {
							onExpire(item)
						}
					}
					return true
				})
			ctx := auth.WithUser(testutil.DeadlineContext(t), &auth.UserInfo{
				ID: userid.MustNew(env.user.ID), Username: env.user.Username,
			})
			resp, err := channelSvc.OpenChannel(ctx, &leapmuxv1.OpenChannelRequest{
				WorkerId: env.workerID, HandshakePayload: []byte("handshake"),
			})
			require.NoError(t, err)
			require.NotNil(t, expire)
			initial := <-env.sent
			require.NotNil(t, initial.GetChannelOpen())

			if tc.bindBefore {
				_, ok, bindErr := env.channels.UseAuthorizedChannel(resp.GetChannelId(), relayID, nil, nil)
				require.NoError(t, bindErr)
				require.True(t, ok)
			}
			expire()

			if tc.bindBefore {
				assert.True(t, env.channels.Exists(resp.GetChannelId()))
				env.channels.CloseByID(resp.GetChannelId())
				return
			}
			assert.False(t, env.channels.Exists(resp.GetChannelId()))
			select {
			case message := <-env.sent:
				require.NotNil(t, message.GetChannelClose())
				assert.Equal(t, resp.GetChannelId(), message.GetChannelClose().GetChannelId())
			case <-ctx.Done():
				t.Fatal("unbound expiry did not notify the owning Worker: ", ctx.Err())
			}
		})
	}
}

func TestCloseChannelsByBearer_DoesNotBlockOnWorkerSend(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	blocked := make(chan struct{})
	started := make(chan struct{})
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(msg *leapmuxv1.ConnectResponse) error {
		close(started)
		<-blocked
		return nil

	})
	requireWorkerConnectionRegistration(t, env.worker, conn)
	t.Cleanup(func() { close(blocked) })

	env.channels.RegisterForWorkerConn("blocked-close", env.workerID, 0, env.user.ID, channelmgr.AuthInfo{
		Credential: auth.APICredential("token-1"),
	}, nil)
	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, allowAllAuthFreshness{})

	returned := make(chan int, 1)
	go func() {
		returned <- channelSvc.CloseChannelsByBearer(auth.NewBearerRef(auth.BearerKindAPI, "token-1"))
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		require.Fail(t, "worker close send did not start")
	}
	select {
	case count := <-returned:
		assert.Equal(t, 1, count)
	case <-time.After(100 * time.Millisecond):
		require.Fail(t, "local channel teardown must not wait for a blocked worker stream")
	}
}

func TestCloseChannelsByUserRevocation_BlockedWorkerDoesNotStarveHealthyWorker(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	blocked := make(chan struct{})
	blockedStarted := make(chan struct{}, 1)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(msg *leapmuxv1.ConnectResponse) error {
		select {
		case blockedStarted <- struct{}{}:
		default:
		}
		<-blocked
		return nil

	})
	requireWorkerConnectionRegistration(t, env.worker, conn)
	t.Cleanup(func() { close(blocked) })

	healthyWorkerID := id.Generate()
	healthySent := make(chan *leapmuxv1.ConnectResponse, 1)
	healthyConn := workermgrtest.NewConnWithWrite(t, healthyWorkerID, func(msg *leapmuxv1.ConnectResponse) error {
		healthySent <- msg
		return nil

	})
	requireWorkerConnectionRegistration(t, env.worker, healthyConn)

	for range 8 {
		env.channels.RegisterForWorkerConn(id.Generate(), env.workerID, 0, env.user.ID, channelmgr.AuthInfo{}, nil)
	}
	healthyChannelID := id.Generate()
	env.channels.RegisterForWorkerConn(healthyChannelID, healthyWorkerID, 0, env.user.ID, channelmgr.AuthInfo{}, nil)
	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, allowAllAuthFreshness{})

	assert.Equal(t, 9, channelSvc.CloseChannelsByUserRevocation(env.user.ID, 1))
	assert.Equal(t, 0, channelSvc.CloseChannelsByUserRevocation(env.user.ID, 1), "local teardown must finish before worker delivery")

	select {
	case <-blockedStarted:
	case <-time.After(time.Second):
		require.Fail(t, "blocked worker send did not start")
	}
	select {
	case msg := <-healthySent:
		require.NotNil(t, msg.GetChannelClose())
		assert.Equal(t, healthyChannelID, msg.GetChannelClose().GetChannelId())
	case <-time.After(time.Second):
		require.Fail(t, "blocked worker must not starve close delivery to a healthy worker")
	}
}

func TestCloseChannelsByUserRevocation_DoesNotBlockOnParkedWorkerWrites(t *testing.T) {
	t.Parallel()

	env := setupDirectOpenChannelEnv(t)
	blocked := make(chan struct{})
	var started atomic.Int32

	const workerCount = 20
	for range workerCount {
		workerID := id.Generate()
		conn := workermgrtest.NewConnWithWrite(t, workerID, func(*leapmuxv1.ConnectResponse) error {
			started.Add(1)
			<-blocked
			return nil
		})
		requireWorkerConnectionRegistration(t, env.worker, conn)
		env.channels.RegisterForWorkerConn(id.Generate(), workerID, 0, env.user.ID, channelmgr.AuthInfo{}, nil)
	}
	t.Cleanup(func() { close(blocked) })

	channelSvc := service.NewChannelService(env.store, env.worker, env.channels, env.pending, allowAllAuthFreshness{})
	returned := make(chan int, 1)
	go func() {
		returned <- channelSvc.CloseChannelsByUserRevocation(env.user.ID, 1)
	}()
	select {
	case count := <-returned:
		assert.Equal(t, workerCount, count, "local teardown must finish without waiting for drained writes")
	case <-time.After(time.Second):
		require.Fail(t, "revocation teardown blocked behind parked worker writes")
	}
	require.Eventually(t, func() bool { return started.Load() > 0 }, time.Second, time.Millisecond,
		"at least one close frame must still reach a worker drain")
}

func TestCloseChannel_NotFound(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	_, err := env.channelClient.CloseChannel(authedReq(ctx,
		&leapmuxv1.CloseChannelRequest{ChannelId: "nonexistent"}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestCloseChannel_EmptyChannelID(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	_, err := env.channelClient.CloseChannel(authedReq(ctx,
		&leapmuxv1.CloseChannelRequest{ChannelId: ""}, token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestCloseChannel_Success(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	token := env.adminToken(t)

	// Get admin user info.
	adminUser, err := env.store.Users().GetByUsername(ctx, "admin")
	require.NoError(t, err)

	workerID := env.createWorker(t, token)

	// Register a channel in the channel manager.
	channelID := id.Generate()
	env.channelMgr.RegisterForWorkerConn(channelID, workerID, 0, adminUser.ID, channelmgr.AuthInfo{
		Credential: auth.SessionCredential(hubtestutil.SessionIDFromCookie(t, token)),
	}, nil)

	// Close the channel.
	_, err = env.channelClient.CloseChannel(authedReq(ctx,
		&leapmuxv1.CloseChannelRequest{ChannelId: channelID}, token))
	require.NoError(t, err)

	// Verify channel is removed.
	assert.False(t, env.channelMgr.Exists(channelID))
}

func TestCloseChannel_WrongUser(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()
	adminToken := env.adminToken(t)

	workerID := env.createWorker(t, adminToken)

	// Get admin user info.
	adminUser, err := env.store.Users().GetByUsername(ctx, "admin")
	require.NoError(t, err)

	// Register a channel owned by admin in channel manager.
	channelID := id.Generate()
	env.channelMgr.RegisterForWorkerConn(channelID, workerID, 0, adminUser.ID, channelmgr.AuthInfo{}, nil)

	// Create a second user.
	_, user2Token := env.createSecondUser(t)

	// user2 should not be able to close admin's channel.
	_, err = env.channelClient.CloseChannel(authedReq(ctx,
		&leapmuxv1.CloseChannelRequest{ChannelId: channelID}, user2Token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestGetWorkerHandshakeParams_Unauthenticated(t *testing.T) {
	t.Parallel()

	env := setupChannelTestServer(t)
	ctx := context.Background()

	_, err := env.channelClient.GetWorkerHandshakeParams(ctx, &leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: "any"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestOpenChannel_PostQuantumHandshake(t *testing.T) {
	t.Parallel()
	env := setupChannelTestServer(t)
	token := env.adminToken(t)
	workerID := env.createWorker(t, token)
	sent, capture := captureChannelOpenFrames()
	conn := workermgrtest.NewConnWithHello(t, workerID, postQuantumHello(0x7c), capture)
	requireWorkerConnectionRegistration(t, env.workerMgr, conn)
	env.openChannelUntilForwarded(t, token, &leapmuxv1.OpenChannelRequest{
		WorkerId: workerID, HandshakePayload: []byte("pq-handshake-msg1"),
	}, sent)
}

func (e *channelTestEnv) createSecondUser(t *testing.T) (userID, token string) {
	t.Helper()
	ctx := context.Background()

	userID = id.Generate()
	hash, err := password.Hash("testpass2")
	require.NoError(t, err)
	require.NoError(t, e.store.Users().Create(ctx, store.CreateUserParams{
		ID:                    userID,
		Username:              "user2",
		PasswordHash:          hash,
		DisplayName:           "User 2",
		FirstCredentialExempt: true,
		IsAdmin:               false,
	}))
	sess, _ := hubtestutil.LoginWithoutWindow(t, e.store, hubtestutil.TestSecretHasher(), "user2", "testpass2", auth.DefaultSessionDuration)
	token = sess.Token
	return
}
