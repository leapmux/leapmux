package cmd

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/tunnel"
)

// feedHarness runs one workerFeed against a fakeEventsPrivateTransport.
type feedHarness struct {
	t     *testing.T
	ctx   context.Context
	clock *quartz.Mock
	priv  *fakeEventsPrivateTransport
	feed  *workerFeed
	out   chan feedOutput
	// openErrs fails the next opens of the transport, one error each.
	mu       sync.Mutex
	openErrs []error
}

func startFeedHarness(t *testing.T, filter streamevents.PrivateStreamFilter, configure func(*feedHarness)) *feedHarness {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	var wg sync.WaitGroup
	// Registered first, so it runs after the cleanups of the traps.
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	h := &feedHarness{
		t:     t,
		ctx:   ctx,
		clock: testutil.NewQuartzMock(t),
		priv:  newFakeEventsPrivateTransport(),
		out:   make(chan feedOutput, 64),
	}
	if configure != nil {
		configure(h)
	}
	h.feed = newWorkerFeed("worker-A", workerFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if len(h.openErrs) > 0 {
				err := h.openErrs[0]
				h.openErrs = h.openErrs[1:]
				return nil, nil, err
			}
			return h.priv, func() {}, nil
		},
		filter: filter,
		clock:  h.clock,
	}, h.out)
	h.feed.start(ctx, &wg)
	return h
}

// next waits for the next output of the feed.
func (h *feedHarness) next() feedOutput {
	h.t.Helper()
	return receive(h.t, h.ctx, h.out)
}

func (h *feedHarness) requireNoOutput() {
	h.t.Helper()
	select {
	case out := <-h.out:
		h.t.Fatalf("unexpected output %+v", out)
	default:
	}
}

// workerFeed forwards the upfront filter to WatchWorkerPrivateEvents, delivers
// bootstrap state updates and live events in wire order, and emits
// feedBootstrapComplete once per session.
func TestWorkerFeed_DeliversBootstrapAndLiveEventsInWireOrder(t *testing.T) {
	t.Parallel()
	filter := streamevents.PrivateStreamFilter{
		Domains: []leapmuxv1.WorkerStateDomain{
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS,
		},
		AgentIDs:    []string{"a-1"},
		TerminalIDs: []string{"t-1"},
	}
	h := startFeedHarness(t, filter, nil)

	started := h.next()
	assert.Equal(t, feedSessionStarted, started.kind)
	assert.Equal(t, 1, started.session)

	req := receive(t, h.ctx, h.priv.opened)
	assert.Equal(t, filter.Domains, req.GetDomains())
	assert.Equal(t, []string{"a-1"}, req.GetAgentIds())
	assert.Equal(t, []string{"t-1"}, req.GetTerminalIds())

	h.priv.push(privateStateEvent(agentStateLevelUpdate("a-1", statusActive, working)))
	h.priv.push(bootstrapCompleteEvent())
	// A duplicate BootstrapComplete in the same session must not emit again.
	h.priv.push(bootstrapCompleteEvent())
	h.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{AgentId: "a-1", PublishedActivityState: idle}))
	h.priv.push(terminalBellPrivateEvent("t-1"))

	initial := h.next()
	assert.Equal(t, feedEvent, initial.kind)
	assert.Equal(t, 1, initial.session)
	assert.Equal(t, working, initial.event.GetStateUpdate().GetAgentState().GetPublishedActivityState())

	boot := h.next()
	assert.Equal(t, feedBootstrapComplete, boot.kind)
	assert.Equal(t, 1, boot.session)

	change := h.next()
	assert.Equal(t, feedEvent, change.kind)
	assert.Equal(t, idle, change.event.GetStateUpdate().GetAgentState().GetPublishedActivityState())

	bell := h.next()
	assert.Equal(t, feedEvent, bell.kind)
	assert.NotNil(t, bell.event.GetCommand().GetTerminalSignal().GetBell())
	h.requireNoOutput()
}

// A Worker that does not deliver BootstrapComplete before watchBootstrapTimeout
// emits feedDown while keeping the stream open so a late BootstrapComplete
// still brings the feed live.
func TestWorkerFeed_BootstrapTimeoutReportsDownAndLateBootstrapRecovers(t *testing.T) {
	t.Parallel()
	var bootTimer *quartz.Trap
	h := startFeedHarness(t, streamevents.PrivateStreamFilter{}, func(h *feedHarness) {
		bootTimer = trapNewTimer(t, h.clock, feedBootstrapTimerTag)
	})
	assert.Equal(t, feedSessionStarted, h.next().kind)
	assert.Equal(t, watchBootstrapTimeout, testutil.WaitForTimer(t, h.ctx, bootTimer))
	receive(t, h.ctx, h.priv.opened)
	h.requireNoOutput()

	h.clock.Advance(watchBootstrapTimeout).MustWait(h.ctx)
	down := h.next()
	assert.Equal(t, feedDown, down.kind)
	assert.True(t, down.retrying)
	assert.ErrorIs(t, down.err, errNoWatchBootstrap)

	h.priv.push(bootstrapCompleteEvent())
	boot := h.next()
	assert.Equal(t, feedBootstrapComplete, boot.kind)
	assert.Equal(t, 1, boot.session)

	h.priv.push(terminalBellPrivateEvent("t-1"))
	assert.Equal(t, feedEvent, h.next().kind)
	select {
	case <-h.priv.opened:
		t.Fatal("late bootstrap recovery must reuse the open session")
	default:
	}
}

// A session that ends before bootstrap delivers any frames received so far,
// reports feedDown, waits for backoff, and starts session 2.
func TestWorkerFeed_SessionEndsBeforeBootstrapRetriesAfterBackoff(t *testing.T) {
	t.Parallel()
	var reconnect *quartz.Trap
	h := startFeedHarness(t, streamevents.PrivateStreamFilter{}, func(h *feedHarness) {
		reconnect = trapNewTimer(t, h.clock, feedReconnectTimerTag)
	})
	assert.Equal(t, feedSessionStarted, h.next().kind)
	receive(t, h.ctx, h.priv.opened)

	h.priv.push(agentTurnEndPrivateEvent("a-1"))
	h.priv.endStreamWithErr(connect.NewError(connect.CodeUnavailable, "worker disconnected"))

	held := h.next()
	assert.Equal(t, feedEvent, held.kind, "an event before disconnect still goes out")
	down := h.next()
	assert.Equal(t, feedDown, down.kind)
	assert.True(t, down.retrying)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(down.err), "the end reason of the stream")

	wait := testutil.WaitForTimer(t, h.ctx, reconnect)
	assert.Equal(t, activityReconnectInitial, wait, "a session that delivered resets backoff to initial")
	h.clock.Advance(wait).MustWait(h.ctx)

	started2 := h.next()
	assert.Equal(t, feedSessionStarted, started2.kind)
	assert.Equal(t, 2, started2.session)
	receive(t, h.ctx, h.priv.opened)
	h.priv.push(privateStateEvent(agentStateLevelUpdate("a-1", statusActive, working)))
	h.priv.push(bootstrapCompleteEvent())

	ev2 := h.next()
	assert.Equal(t, feedEvent, ev2.kind)
	assert.Equal(t, 2, ev2.session)
	boot2 := h.next()
	assert.Equal(t, feedBootstrapComplete, boot2.kind)
	assert.Equal(t, 2, boot2.session)
}

// A refusal for good ends the feed without a reconnect.
func TestWorkerFeed_EndsWhenTheWorkerRefusesForGood(t *testing.T) {
	h := startFeedHarness(t, streamevents.PrivateStreamFilter{}, func(h *feedHarness) {
		h.openErrs = []error{&codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodePermissionDenied, "no access to the worker")}}
	})
	assert.Equal(t, feedSessionStarted, h.next().kind)
	refused := h.next()
	assert.Equal(t, feedRefused, refused.kind)
	assert.Equal(t, cli.CodePermissionDenied, cli.FromError(refused.err).Code)
	h.requireNoOutput()
}

// An offline Worker is down, and wakeUp ends the wait for the next session.
func TestWorkerFeed_WakeUpEndsTheBackoff(t *testing.T) {
	var reconnect *quartz.Trap
	h := startFeedHarness(t, streamevents.PrivateStreamFilter{}, func(h *feedHarness) {
		reconnect = trapNewTimer(t, h.clock, feedReconnectTimerTag)
		h.openErrs = []error{&codedRPCError{Code: stageChannelOpenFailed, Cause: errors.New("the worker is offline")}}
	})
	assert.Equal(t, feedSessionStarted, h.next().kind)
	down := h.next()
	assert.Equal(t, feedDown, down.kind)
	assert.True(t, down.retrying)
	assert.Equal(t, cli.CodeWorkerOffline, cli.FromError(down.err).Code)
	assert.Equal(t, activityReconnectInitial, testutil.WaitForTimer(t, h.ctx, reconnect))

	h.feed.wakeUp()
	started2 := h.next()
	assert.Equal(t, feedSessionStarted, started2.kind)
	assert.Equal(t, 2, started2.session)
	receive(t, h.ctx, h.priv.opened)
	h.priv.push(bootstrapCompleteEvent())
	boot := h.next()
	assert.Equal(t, feedBootstrapComplete, boot.kind)
	assert.Equal(t, 2, boot.session)
}

// A wake that arrives while a session runs is no news for the wait after
// it: that wait lasts its backoff.
func TestWorkerFeed_AWakeDuringASessionDoesNotCutTheNextWait(t *testing.T) {
	var reconnect *quartz.Trap
	h := startFeedHarness(t, streamevents.PrivateStreamFilter{}, func(h *feedHarness) {
		reconnect = trapNewTimer(t, h.clock, feedReconnectTimerTag)
	})
	assert.Equal(t, feedSessionStarted, h.next().kind)
	receive(t, h.ctx, h.priv.opened)
	h.priv.push(bootstrapCompleteEvent())
	assert.Equal(t, feedBootstrapComplete, h.next().kind)
	h.feed.wakeUp()
	h.priv.endStreamWithErr(nil)
	down := h.next()
	assert.Equal(t, feedDown, down.kind)
	assert.ErrorIs(t, down.err, errWatchEnded)
	wait := testutil.WaitForTimer(t, h.ctx, reconnect)
	select {
	case <-h.priv.opened:
		t.Fatal("a wake from before the drop ended the backoff")
	default:
	}
	h.clock.Advance(wait).MustWait(h.ctx)
	assert.Equal(t, feedSessionStarted, h.next().kind)
	receive(t, h.ctx, h.priv.opened)
}

func TestRefusedForGood(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		good bool
	}{
		{nil, false},
		{errors.New("connection reset"), false},
		{connect.NewError(connect.CodeUnavailable, "down"), false},
		{&codedRPCError{Code: stageChannelOpenFailed, Cause: errors.New("offline")}, false},
		{errWatchEnded, false},
		{errNoWatchBootstrap, false},
		{connect.NewError(connect.CodePermissionDenied, "no"), true},
		{connect.NewError(connect.CodeUnauthenticated, "expired"), true},
		{connect.NewError(connect.CodeUnimplemented, "old worker"), true},
		{connect.NewError(connect.CodeNotFound, "no worker"), true},
		{&codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodePermissionDenied, "no")}, true},
	} {
		assert.Equal(t, tc.good, refusedForGood(tc.err), "%v", tc.err)
	}
	// The transports record an in-band refusal as it arrived, with its gRPC
	// code: 7 is PermissionDenied, and 14 is Unavailable.
	require.True(t, refusedForGood(&channelwire.RPCError{Code: 7, Message: "refused"}), "an in-band refusal keeps its code")
	require.False(t, refusedForGood(&channelwire.RPCError{Code: 14, Message: "shutting down"}))
}

// When noReconnect is true, a retryable error emits a non-retrying feedDown
// and exits cleanly without leaking goroutines.
func TestWorkerFeed_NoReconnectEmitsNonRetryingDownAndExits(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	priv := newFakeEventsPrivateTransport()
	out := make(chan feedOutput, 8)
	feed := newWorkerFeed("worker-A", workerFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) {
			return priv, func() {}, nil
		},
		clock: testutil.NewQuartzMock(t),
	}, out)
	feed.noReconnect = true

	var wg sync.WaitGroup
	feed.start(ctx, &wg)
	require.Equal(t, feedSessionStarted, receive(t, ctx, out).kind)
	receive(t, ctx, priv.opened)
	priv.push(bootstrapCompleteEvent())
	require.Equal(t, feedBootstrapComplete, receive(t, ctx, out).kind)

	priv.endStreamWithErr(connect.NewError(connect.CodeUnavailable, "worker restarting"))
	down := receive(t, ctx, out)
	assert.Equal(t, feedDown, down.kind)
	assert.False(t, down.retrying, "noReconnect must report retrying=false")
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(down.err))

	// connect must exit on its own without canceling ctx.
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	receive(t, ctx, done)
}

func TestClassifyWatchRejection(t *testing.T) {
	t.Parallel()
	disp, err := classifyWatchRejection("agent", "ag-1", leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED)
	assert.Equal(t, watchRejectionRetry, disp)
	assert.NoError(t, err)

	disp, err = classifyWatchRejection("terminal", "tm-1", leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND)
	assert.Equal(t, watchRejectionNotFound, disp)
	assert.NoError(t, err)

	disp, err = classifyWatchRejection("agent", "ag-1", leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_FORBIDDEN)
	assert.Equal(t, watchRejectionFailed, disp)
	require.Error(t, err)
	assert.Equal(t, cli.CodePermissionDenied, cli.FromError(err).Code)
	assert.Contains(t, err.Error(), "agent ag-1")

	disp, err = classifyWatchRejection("terminal", "tm-2", leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_UNSPECIFIED)
	assert.Equal(t, watchRejectionFailed, disp)
	require.Error(t, err)
	assert.Equal(t, cli.CodeInternal, cli.FromError(err).Code)
	assert.Contains(t, err.Error(), "terminal tm-2")
}

// testEventsChannelHub runs a minimal in-process ChannelService + /ws/channel
// relay backed by a real channel.Manager so tests can verify shared E2EE
// channel multiplexing over real tunnel.Channel instances.
type testEventsChannelHub struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler
	ctx      context.Context
	key      *noiseutil.CompositeKeypair
	keys     *leapmuxv1.WorkerPublicKeys
	manager  *channel.Manager
	opens    atomic.Int32
	mu       sync.Mutex
	relays   map[string]*websocket.Conn
	channels map[string]bool
	url      string
}

func startTestEventsChannelHub(t *testing.T, register func(*channel.Dispatcher)) (*testEventsChannelHub, *control.HubClient) {
	t.Helper()
	clearRemoteEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "")
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())

	key, keys := sharedHarnessCompositeKeypair(t)

	h := &testEventsChannelHub{
		ctx:      t.Context(),
		key:      key,
		keys:     keys,
		relays:   make(map[string]*websocket.Conn),
		channels: make(map[string]bool),
	}
	dispatcher := channel.NewDispatcher()
	dispatcher.Handle(leapmuxv1connect.WorkerSystemServicePingProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			_ = w.SendResponse(channelwire.NewPayloadResponse(nil))
		})
	register(dispatcher)
	h.manager = channel.NewManager("worker-A", key, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
		h.sendToClient, func(msg *leapmuxv1.ConnectRequest) bool { return h.sendToClient(msg) == nil }, 0, 0)
	h.manager.SetDispatcher(dispatcher)
	t.Cleanup(h.manager.CloseAll)

	srv := connect.NewServer()
	leapmuxv1connect.RegisterChannelServiceHandler(srv, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv, connecthttp.WithReadMaxBytes(0))
	mux.HandleFunc(contracts.WSRouteChannel, h.relayFrames)
	h.url = hubtransporttest.NewServer(t, mux).URL

	require.NoError(t, control.SaveCredentials(h.url, control.CredentialFile{
		HubURL: h.url, AccessToken: "lmx_test_secret", UserID: hubChannelUser,
	}))
	client, err := control.NewClient(h.url)
	require.NoError(t, err)
	return h, client
}

func (h *testEventsChannelHub) sendToClient(msg *leapmuxv1.ConnectRequest) error {
	frame := msg.GetChannelMessageResp()
	if frame == nil {
		return nil
	}
	h.mu.Lock()
	ws := h.relays[frame.GetChannelId()]
	h.mu.Unlock()
	if ws == nil {
		return errors.New("no relay socket")
	}
	return channelwire.WriteChannelMessage(h.ctx, ws, frame)
}

func (h *testEventsChannelHub) relayFrames(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contracts.WSSubprotocolChannelRelay}})
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(channelwire.WSReadLimit)
	var channelID string
	defer func() {
		if channelID != "" {
			h.manager.HandleClose(channelID)
		}
	}()
	for {
		frame, err := channelwire.ReadChannelMessage(h.ctx, ws)
		if err != nil {
			return
		}
		if channelID == "" {
			channelID = frame.GetChannelId()
			h.mu.Lock()
			h.relays[channelID] = ws
			ok := h.channels[channelID]
			h.mu.Unlock()
			if !ok {
				return
			}
		}
		h.manager.HandleMessage(frame)
	}
}

func (h *testEventsChannelHub) GetWorkerHandshakeParams(context.Context, *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           h.keys,
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
	}, nil
}

func (h *testEventsChannelHub) OpenChannel(_ context.Context, req *leapmuxv1.OpenChannelRequest) (*leapmuxv1.OpenChannelResponse, error) {
	channelID := "ch-" + strconv.Itoa(int(h.opens.Add(1)))
	chClass := req.GetChannelClass()
	if chClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_UNSPECIFIED {
		chClass = leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL
	}
	opened := h.manager.HandleOpen(&leapmuxv1.ChannelOpenRequest{
		ChannelId:        channelID,
		UserId:           hubChannelUser,
		HandshakePayload: req.GetHandshakePayload(),
		MaxMessageSize:   uint64(contracts.MaxMessageSize),
		GrantedScopes:    []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_ALL},
		ChannelClass:     chClass,
	})
	if reason := opened.GetError(); reason != "" {
		return nil, connect.NewError(connect.CodeInternal, reason)
	}
	h.mu.Lock()
	h.channels[channelID] = true
	h.mu.Unlock()
	return &leapmuxv1.OpenChannelResponse{
		ChannelId:        channelID,
		HandshakePayload: opened.GetHandshakePayload(),
		UserId:           hubChannelUser,
		MaxMessageSize:   opened.GetMaxMessageSize(),
	}, nil
}

func (h *testEventsChannelHub) CloseChannel(_ context.Context, req *leapmuxv1.CloseChannelRequest) (*leapmuxv1.CloseChannelResponse, error) {
	h.mu.Lock()
	delete(h.channels, req.GetChannelId())
	h.mu.Unlock()
	h.manager.HandleClose(req.GetChannelId())
	return &leapmuxv1.CloseChannelResponse{}, nil
}

// TestSharedWorkerChannels_MultiplexesStreamsAndIsolatesRefusal proves that
// concurrent WatchWorkerPrivateEvents consumers share ONE E2EE channel per
// Worker in hub mode, and that a PermissionDenied refusal on one stream leaves
// sibling streams undisturbed on the same channel.
func TestSharedWorkerChannels_MultiplexesStreamsAndIsolatesRefusal(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()

	worker := newEventsWorker(agentLevelRow("ag-1", statusActive, idle))
	hub, client := startTestEventsChannelHub(t, func(d *channel.Dispatcher) {
		d.Handle(leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, channel.Registration{}, worker.DispatchWith)
	})

	channels := newSharedWorkerChannels(client)
	feedOut := make(chan feedOutput, 16)
	siblingOut := make(chan feedOutput, 16)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()

	feed := newWorkerFeed("worker-A", workerFeedSourceWithChannels(client, "worker-A", channels), feedOut)
	feed.start(ctx, &wg)

	require.Equal(t, feedSessionStarted, receive(t, ctx, feedOut).kind)
	feedStream := receive(t, ctx, worker.privateStreams)
	initialEv := receive(t, ctx, feedOut)
	require.Equal(t, feedEvent, initialEv.kind)
	assert.Equal(t, "ag-1", initialEv.event.GetStateUpdate().GetAgentState().GetAgentId())
	require.Equal(t, feedBootstrapComplete, receive(t, ctx, feedOut).kind)

	siblingFeed := newWorkerFeed("worker-A", workerFeedSourceWithChannels(client, "worker-A", channels), siblingOut)
	siblingFeed.start(ctx, &wg)

	require.Equal(t, feedSessionStarted, receive(t, ctx, siblingOut).kind)
	siblingStream := receive(t, ctx, worker.privateStreams)
	// Drain bootstrap frames delivered to the sibling stream.
	require.Equal(t, feedEvent, receive(t, ctx, siblingOut).kind)
	require.Equal(t, feedBootstrapComplete, receive(t, ctx, siblingOut).kind)

	siblingStream.sendEvent(tabStatusPrivateEvent("ag-1", &leapmuxv1.TabStatus{Text: "Shared"}))
	privEv := receive(t, ctx, siblingOut)
	require.Equal(t, feedEvent, privEv.kind)
	assert.Equal(t, "Shared", privEv.event.GetStateUpdate().GetTabStatusChanged().GetStatus().GetText())
	assert.Equal(t, int32(1), hub.opens.Load(), "concurrent Worker streams must share one E2EE channel")

	// Refusing one stream with PermissionDenied must NOT close the shared
	// channel or disturb the sibling workerFeed.
	siblingStream.fail <- &leapmuxv1.RpcError{Code: int32(codes.PermissionDenied), Message: "private stream denied"}
	refused := receive(t, ctx, siblingOut)
	require.Equal(t, feedRefused, refused.kind)
	require.Error(t, refused.err)
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, refused.err, &rpcErr)
	assert.Equal(t, int32(codes.PermissionDenied), rpcErr.Code)

	feedStream.sendEvent(agentTurnEndPrivateEvent("ag-1"))
	ev := receive(t, ctx, feedOut)
	assert.Equal(t, feedEvent, ev.kind)
	assert.Equal(t, "ag-1", ev.event.GetCommand().GetAgentTurnEnd().GetAgentId())
	assert.Equal(t, int32(1), hub.opens.Load(), "workerFeed must stay on the same single channel after sibling refusal")
}

func TestSharedWorkerChannels_AcquireAndRelease(t *testing.T) {
	t.Run("empty workerID returns an error", func(t *testing.T) {
		p := &sharedWorkerChannels{entries: make(map[string]*sharedWorkerChannelEntry)}
		ch, release, err := p.acquire(testutil.DeadlineContext(t), "")
		require.Error(t, err)
		assert.Nil(t, ch)
		assert.Nil(t, release)
		assert.Contains(t, err.Error(), "worker_id required")
	})

	t.Run("concurrent waiter receives leader open error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			openEntered := make(chan struct{})
			releaseOpen := make(chan struct{})
			cause := errors.New("relay refused")
			var openCalls atomic.Int32
			p := &sharedWorkerChannels{
				entries: make(map[string]*sharedWorkerChannelEntry),
				open: func(context.Context, context.Context, string) (*tunnel.Channel, error) {
					openCalls.Add(1)
					close(openEntered)
					<-releaseOpen
					return nil, cause
				},
			}

			type result struct {
				ch      *tunnel.Channel
				release func()
				err     error
			}
			leaderRes := make(chan result, 1)
			go func() {
				ch, rel, err := p.acquire(t.Context(), "worker-A")
				leaderRes <- result{ch, rel, err}
			}()
			<-openEntered

			waiterRes := make(chan result, 1)
			go func() {
				ch, rel, err := p.acquire(t.Context(), "worker-A")
				waiterRes <- result{ch, rel, err}
			}()
			synctest.Wait()

			close(releaseOpen)
			gotLeader := <-leaderRes
			gotWaiter := <-waiterRes

			assert.Equal(t, int32(1), openCalls.Load(), "waiter must share the in-flight open instead of opening again")
			for _, got := range []result{gotLeader, gotWaiter} {
				assert.Nil(t, got.ch)
				assert.Nil(t, got.release)
				var coded *codedRPCError
				require.ErrorAs(t, got.err, &coded)
				assert.Equal(t, stageChannelOpenFailed, coded.Code)
				assert.ErrorIs(t, got.err, cause)
			}
		})
	})

	t.Run("leader context cancellation does not poison concurrent waiter", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		_, client := startTestEventsChannelHub(t, func(*channel.Dispatcher) {})
		realCh, err := client.OpenE2EEChannel(ctx, ctx, "worker-A")
		require.NoError(t, err)
		t.Cleanup(realCh.Close)

		var waiterRelease func()
		synctest.Test(t, func(t *testing.T) {
			open1Entered := make(chan struct{})
			var openCalls atomic.Int32
			p := &sharedWorkerChannels{
				entries: make(map[string]*sharedWorkerChannelEntry),
				open: func(opCtx, _ context.Context, _ string) (*tunnel.Channel, error) {
					if openCalls.Add(1) == 1 {
						close(open1Entered)
						<-opCtx.Done()
						return nil, opCtx.Err()
					}
					return realCh, nil
				},
			}

			leaderCtx, cancelLeader := context.WithCancel(t.Context())
			leaderErr := make(chan error, 1)
			go func() {
				_, _, err := p.acquire(leaderCtx, "worker-A")
				leaderErr <- err
			}()
			<-open1Entered

			type waiterOut struct {
				ch      *tunnel.Channel
				release func()
				err     error
			}
			waiterCh := make(chan waiterOut, 1)
			go func() {
				ch, rel, err := p.acquire(t.Context(), "worker-A")
				waiterCh <- waiterOut{ch, rel, err}
			}()
			synctest.Wait()

			cancelLeader()
			require.ErrorIs(t, <-leaderErr, context.Canceled)

			got := <-waiterCh
			require.NoError(t, got.err)
			assert.Same(t, realCh, got.ch)
			require.NotNil(t, got.release)
			waiterRelease = got.release
			assert.Equal(t, int32(2), openCalls.Load(), "waiter must retry p.open after leader cancels")
		})
		waiterRelease()
	})

	t.Run("canceled caller context closes newly opened channel", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		_, client := startTestEventsChannelHub(t, func(*channel.Dispatcher) {})
		callerCtx, cancelCaller := context.WithCancel(ctx)
		var openedCh *tunnel.Channel
		p := &sharedWorkerChannels{
			entries: make(map[string]*sharedWorkerChannelEntry),
			open: func(_ context.Context, lifeCtx context.Context, workerID string) (*tunnel.Channel, error) {
				ch, err := client.OpenE2EEChannel(ctx, lifeCtx, workerID)
				if err != nil {
					return nil, err
				}
				openedCh = ch
				cancelCaller()
				return ch, nil
			},
		}

		ch, release, err := p.acquire(callerCtx, "worker-A")
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, ch)
		assert.Nil(t, release)
		require.NotNil(t, openedCh)
		receive(t, ctx, openedCh.Context().Done())
		assert.Error(t, openedCh.Context().Err(), "newly opened channel must close when caller ctx is already canceled")

		p.mu.Lock()
		assert.Nil(t, p.entries["worker-A"])
		p.mu.Unlock()
	})

	t.Run("dead cached channel detaches without old release interfering with replacement", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		hub, client := startTestEventsChannelHub(t, func(*channel.Dispatcher) {})
		p := newSharedWorkerChannels(client)

		ch1, release1, err := p.acquire(ctx, "worker-A")
		require.NoError(t, err)
		require.Equal(t, int32(1), hub.opens.Load())

		ch1.Close()
		receive(t, ctx, ch1.Context().Done())

		ch2, release2, err := p.acquire(ctx, "worker-A")
		require.NoError(t, err)
		assert.NotSame(t, ch1, ch2)
		assert.NoError(t, ch2.Context().Err())
		assert.Equal(t, int32(2), hub.opens.Load())

		// Old holder's idempotent release must not disturb or remove the fresh channel.
		release1()
		release1()
		assert.NoError(t, ch2.Context().Err())

		ch2Again, release2Again, err := p.acquire(ctx, "worker-A")
		require.NoError(t, err)
		assert.Same(t, ch2, ch2Again)
		assert.Equal(t, int32(2), hub.opens.Load(), "fresh channel must remain cached after old holder releases")

		// Idempotent double release drops only one reference while the second holder remains.
		release2()
		release2()
		assert.NoError(t, ch2.Context().Err())

		release2Again()
		receive(t, ctx, ch2.Context().Done())
		assert.Error(t, ch2.Context().Err())

		p.mu.Lock()
		assert.Nil(t, p.entries["worker-A"])
		p.mu.Unlock()
	})
}
