package main

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// setUniqueSoloLocalListen scopes the hub's local IPC URL per-test so
// multiple tests running in the same process don't collide on the
// per-platform default endpoint (the Windows default embeds the current
// user's SID, which is identical across tests as the same user).
func setUniqueSoloLocalListen(t *testing.T) {
	t.Helper()
	// One local entry is the whole bind set: NoTCP drops the TCP half of any
	// default anyway, and the entry replaces the platform default socket.
	t.Setenv("LEAPMUX_HUB_LISTEN", locallistentest.UniqueListenURL(t, "leapmux-desktop-test"))
}

func TestApp_OpenChannelRelay_Solo(t *testing.T) {
	setUniqueSoloLocalListen(t)
	locallistentest.SandboxHome(t)

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	if err := app.ConnectSolo(context.Background()); err != nil {
		t.Fatalf("ConnectSolo() failed: %v", err)
	}

	if err := app.OpenChannelRelay(context.Background(), 1); err != nil {
		t.Fatalf("OpenChannelRelay() failed: %v", err)
	}

	if err := app.CloseChannelRelay(1); err != nil {
		t.Fatalf("CloseChannelRelay(1) failed: %v", err)
	}
}

func TestCanceledUserEventsRelayDoesNotEmitClose(t *testing.T) {
	serverRelease := make(chan struct{})
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"userevents-relay"}})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		<-serverRelease
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(context.Background())
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"userevents-relay"}})
	require.NoError(t, err)
	events := make(chan *desktoppb.Event, 1)
	relay := &UserEventsRelay{ws: ws, ctx: ctx, cancel: cancel, emit: func(event *desktoppb.Event) { events <- event }}
	done := make(chan struct{})
	go func() { relay.readLoop(); close(done) }()
	cancel()
	_ = ws.CloseNow()
	<-done
	close(serverRelease)
	select {
	case event := <-events:
		t.Fatalf("intentional cancellation emitted stale close event: %T", event.GetPayload())
	default:
	}
}

func TestChannelRelayPreservesAbnormalCloseDetails(t *testing.T) {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		_ = conn.Close(websocket.StatusInternalError, "worker failed")
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"channel-relay"}})
	require.NoError(t, err)
	events := make(chan *desktoppb.Event, 1)
	relay := &ChannelRelay{kind: controlRelayKind, ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(event *desktoppb.Event) { events <- event }}
	go relay.runReadLoop()

	select {
	case event := <-events:
		closeEvent := event.GetChannelClose()
		require.NotNil(t, closeEvent)
		require.Equal(t, uint32(websocket.StatusInternalError), closeEvent.GetCode())
		require.Equal(t, "worker failed", closeEvent.GetReason())
		require.False(t, closeEvent.GetWasClean())
	case <-time.After(time.Second):
		t.Fatal("channel relay did not emit its close event")
	}
	<-relay.done
}

// The shell tells channels apart by the id the sidecar reads from each frame,
// and sheds one channel when the renderer falls behind. A frame the sidecar
// cannot read is still relayed, with no id, so the shell treats it as a frame
// of no channel rather than as a frame of a wrong one.
func TestChannelRelayReadLoopReadsEachFrameChannel(t *testing.T) {
	payload, err := proto.Marshal(&leapmuxv1.ChannelMessage{ChannelId: "ch-1", Ciphertext: []byte("ciphertext")})
	require.NoError(t, err)
	framed := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	framed = append(framed, payload...)
	malformed := []byte{0, 0, 1}

	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		for _, frame := range [][]byte{framed, malformed} {
			if err := conn.Write(r.Context(), websocket.MessageBinary, frame); err != nil {
				return
			}
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+server.URL[len("http"):], &websocket.DialOptions{Subprotocols: []string{"channel-relay"}})
	require.NoError(t, err)
	events := make(chan *desktoppb.Event, 3)
	relay := &ChannelRelay{kind: controlRelayKind, ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(event *desktoppb.Event) { events <- event }}
	go relay.runReadLoop()

	next := func() *desktoppb.ChannelMessageEvent {
		t.Helper()
		select {
		case event := <-events:
			msg := event.GetChannelMessage()
			require.NotNil(t, msg, "expected a channel message, got %T", event.GetPayload())
			return msg
		case <-time.After(30 * time.Second):
			t.Fatal("the channel relay did not emit the frame")
			return nil
		}
	}
	first := next()
	assert.Equal(t, framed, first.GetData(), "the frame is relayed verbatim")
	assert.Equal(t, "ch-1", first.GetChannelId())
	second := next()
	assert.Equal(t, malformed, second.GetData(), "a malformed frame is still relayed")
	assert.Empty(t, second.GetChannelId())
	<-relay.done
}

func TestUserEventsRelayPreservesAbnormalCloseDetails(t *testing.T) {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"userevents-relay"}})
		if err != nil {
			return
		}
		_ = conn.Close(websocket.StatusProtocolError, "bad frame")
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"userevents-relay"}})
	require.NoError(t, err)
	events := make(chan *desktoppb.Event, 1)
	relay := &UserEventsRelay{ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(event *desktoppb.Event) { events <- event }}
	go relay.runReadLoop()

	select {
	case event := <-events:
		closeEvent := event.GetUserEventsClose()
		require.NotNil(t, closeEvent)
		require.Equal(t, uint32(websocket.StatusProtocolError), closeEvent.GetCode())
		require.Equal(t, "bad frame", closeEvent.GetReason())
		require.False(t, closeEvent.GetWasClean())
	case <-time.After(time.Second):
		t.Fatal("userevents relay did not emit its close event")
	}
	<-relay.done
}

func TestUserEventsRelayPreservesGoingAwayCloseDetails(t *testing.T) {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"userevents-relay"}})
		if err != nil {
			return
		}
		_ = conn.Close(websocket.StatusGoingAway, "hub restart")
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"userevents-relay"}})
	require.NoError(t, err)
	events := make(chan *desktoppb.Event, 1)
	relay := &UserEventsRelay{ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(event *desktoppb.Event) { events <- event }}
	go relay.runReadLoop()

	select {
	case event := <-events:
		closeEvent := event.GetUserEventsClose()
		require.NotNil(t, closeEvent)
		require.Equal(t, uint32(websocket.StatusGoingAway), closeEvent.GetCode())
		require.Equal(t, "hub restart", closeEvent.GetReason())
		require.True(t, closeEvent.GetWasClean())
	case <-time.After(time.Second):
		t.Fatal("userevents relay did not emit its close event")
	}
	<-relay.done
}

// A read-loop failure cancels the relay's lifetime BEFORE it emits its close
// event, mirroring ChannelRelay.readLoop: the two relays share wsRelay.run /
// openRelay, so their emit/cancel order must stay identical. No userevents adopt
// path gates on ctx.Err()==nil today (OpenUserEventsRelay supersedes by owner id,
// not by ctx), but a future shared adopt-on-ctx path must not be able to adopt a
// relay whose read loop has already failed during the (potentially blocking)
// emit window -- so the cancel must precede the emit. The emit closure records
// ctx.Err() at the moment the close event fires; reading it after relay.done
// (the read loop has fully returned) is a happens-before edge, so no atomic is
// needed.
func TestUserEventsRelayCancelsBeforeEmittingClose(t *testing.T) {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"userevents-relay"}})
		if err != nil {
			return
		}
		_ = conn.Close(websocket.StatusProtocolError, "bad frame")
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"userevents-relay"}})
	require.NoError(t, err)

	var ctxErrAtEmit error
	events := make(chan *desktoppb.Event, 1)
	relay := &UserEventsRelay{ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(event *desktoppb.Event) {
		if event.GetUserEventsClose() != nil {
			ctxErrAtEmit = ctx.Err()
		}
		events <- event
	}}
	go relay.runReadLoop()

	select {
	case <-events:
	case <-time.After(time.Second):
		t.Fatal("userevents relay did not emit its close event")
	}
	<-relay.done

	require.Error(t, ctxErrAtEmit, "the close event must have been emitted")
	assert.ErrorIs(t, ctxErrAtEmit, context.Canceled,
		"the relay lifetime must be cancelled BEFORE the close event is emitted")
}

// parkRelayEmit configures a relay with a real WebSocket that sends one frame.
// The emit callback signals emitEntered and waits for releaseEmit. The caller
// runs the relay's read loop and closes readDone when it exits.
func parkRelayEmit(t *testing.T, relay *wsRelay, subprotocol string) (releaseEmit, emitEntered, readDone chan struct{}) {
	t.Helper()
	serverRelease := make(chan struct{})
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{subprotocol}})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		_ = conn.Write(r.Context(), websocket.MessageBinary, []byte("frame"))
		<-serverRelease
	}))
	t.Cleanup(func() {
		close(serverRelease)
		server.Close()
	})
	ctx, cancel := context.WithCancel(context.Background())
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{subprotocol}})
	require.NoError(t, err)
	emitEntered = make(chan struct{})
	releaseEmit = make(chan struct{})
	readDone = make(chan struct{})
	*relay = wsRelay{
		ws:     ws,
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
		emit: func(*desktoppb.Event) {
			close(emitEntered)
			<-releaseEmit
		},
	}
	return releaseEmit, emitEntered, readDone
}

// relayKind.detachFrom must DETACH the relay (cancel + force-close) and
// return promptly under the lock rather than block for the read loop to drain: the
// blocking drain moved to the exported CloseChannelRelay, off the lock. Blocking here
// (the old behavior) froze every lifecycle reader for up to relayDrainTimeout when a
// read loop was wedged mid-emit.
func TestCloseChannelRelayDetachIsPromptUnderLock(t *testing.T) {
	relay := &ChannelRelay{kind: controlRelayKind}
	releaseEmit, emitEntered, readDone := parkRelayEmit(t, &relay.wsRelay, "channel-relay")
	go func() {
		defer close(readDone)
		relay.runReadLoop()
	}()
	<-emitEntered

	app := &App{connection: &desktopConnection{relay: relay}}
	returned := make(chan (<-chan struct{}), 1)
	go func() {
		app.lifecycleMu.Lock()
		drain := controlRelayKind.detachFrom(app.connection)
		app.lifecycleMu.Unlock()
		returned <- drain
	}()
	var drain <-chan struct{}
	select {
	case drain = <-returned:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("detachFrom blocked under the lock instead of detaching promptly")
	}
	require.NotNil(t, drain, "detach must return the relay's done channel to drain off the lock")
	require.Nil(t, app.connection.relay, "the relay slot must be cleared by detach")
	// The read loop is still parked in emit, so the drain channel must not be closed yet.
	select {
	case <-drain:
		t.Fatal("drain channel closed before the wedged read loop exited")
	default:
	}
	close(releaseEmit)
	<-readDone
	select {
	case <-drain:
	case <-time.After(time.Second):
		t.Fatal("drain channel never closed after the read loop exited")
	}
}

// The exported CloseChannelRelay drains the read loop OFF lifecycleMu, so a
// concurrent lifecycle reader (SidecarInfo takes the read lock) is not frozen for the
// drain window when a relay is wedged mid-emit. This is the availability fix: the
// old code held the write lock across the 5s drain.
func TestCloseChannelRelayDrainsOffLockWithoutFreezingReaders(t *testing.T) {
	relay := &ChannelRelay{kind: controlRelayKind}
	releaseEmit, emitEntered, readDone := parkRelayEmit(t, &relay.wsRelay, "channel-relay")
	relay.stampOwner(1)
	go func() {
		defer close(readDone)
		relay.runReadLoop()
	}()
	<-emitEntered

	app := &App{connection: &desktopConnection{relay: relay}}
	closeReturned := make(chan struct{})
	go func() {
		_ = app.CloseChannelRelay(1)
		close(closeReturned)
	}()

	// While CloseChannelRelay is draining the wedged read loop (off the lock),
	// SidecarInfo's RLock must be served promptly rather than frozen for the drain.
	sidecarReturned := make(chan struct{})
	go func() {
		_ = app.SidecarInfo()
		close(sidecarReturned)
	}()
	select {
	case <-sidecarReturned:
	case <-time.After(time.Second):
		t.Fatal("SidecarInfo was frozen behind a relay drain holding lifecycleMu")
	}

	// Releasing the parked emit lets the read loop exit, and only then does the
	// exported close return -- it still waits for the drain, just not under the lock.
	close(releaseEmit)
	<-readDone
	select {
	case <-closeReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("CloseChannelRelay never returned after the read loop drained")
	}
}

// The internal closeUserEventsRelay mirrors relayKind.detachFrom: it detaches promptly
// under the lock and hands the drain to the caller.
func TestCloseUserEventsRelayDetachIsPromptUnderLock(t *testing.T) {
	relay := &UserEventsRelay{}
	releaseEmit, emitEntered, readDone := parkRelayEmit(t, &relay.wsRelay, "userevents-relay")
	go func() {
		defer close(readDone)
		relay.runReadLoop()
	}()
	<-emitEntered

	app := &App{connection: &desktopConnection{userEventsRelay: relay}}
	returned := make(chan (<-chan struct{}), 1)
	go func() {
		app.lifecycleMu.Lock()
		drain := app.closeUserEventsRelay()
		app.lifecycleMu.Unlock()
		returned <- drain
	}()
	var drain <-chan struct{}
	select {
	case drain = <-returned:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("closeUserEventsRelay blocked under the lock instead of detaching promptly")
	}
	require.NotNil(t, drain, "detach must return the relay's done channel")
	require.Nil(t, app.connection.userEventsRelay, "the relay slot must be cleared by detach")
	close(releaseEmit)
	<-readDone
	select {
	case <-drain:
	case <-time.After(time.Second):
		t.Fatal("drain channel never closed after the read loop exited")
	}
}

func TestApp_SidecarLogEvents_EmittedAfterSoloStart(t *testing.T) {
	setUniqueSoloLocalListen(t)
	locallistentest.SandboxHome(t)

	var mu sync.Mutex
	var events []*desktoppb.SidecarLogEvent
	emitFunc := func(event *desktoppb.Event) {
		if log := event.GetSidecarLog(); log != nil {
			mu.Lock()
			events = append(events, log)
			mu.Unlock()
		}
	}

	app := NewApp("")
	app.SetEventSink(emitFunc)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	require.NoError(t, app.ConnectSolo(context.Background()))
	require.NoError(t, app.OpenChannelRelay(context.Background(), 1))

	// Give the hub a moment to process the WebSocket upgrade and log.
	time.Sleep(100 * time.Millisecond)

	require.NoError(t, app.CloseChannelRelay(1))

	// Wait for disconnect log.
	time.Sleep(100 * time.Millisecond)

	mu.Lock()
	captured := append([]*desktoppb.SidecarLogEvent(nil), events...)
	mu.Unlock()

	// We should have at least "channel relay connected" emitted.
	require.NotEmpty(t, captured, "expected sidecar:log events to be emitted")

	var messages []string
	for _, e := range captured {
		messages = append(messages, e.Message)
	}
	assert.Contains(t, messages, "channel relay connected")
}

// TestApp_OpenChannelRelay_ReusesAliveRelay reproduces the dev-refresh bug:
// when the persistent sidecar is asked to open the channel relay again, it
// must reuse the existing live relay rather than churning the connection.
// Churning would tear down the hub's relay binding and (combined with the
// race in UnregisterUnboundByUser) wipe channels the new page just opened.
func TestApp_OpenChannelRelay_ReusesAliveRelay(t *testing.T) {
	setUniqueSoloLocalListen(t)
	locallistentest.SandboxHome(t)

	var mu sync.Mutex
	var connectCount, disconnectCount int
	emitFunc := func(event *desktoppb.Event) {
		log := event.GetSidecarLog()
		if log == nil {
			return
		}
		mu.Lock()
		switch log.Message {
		case "channel relay connected":
			connectCount++
		case "channel relay disconnected":
			disconnectCount++
		}
		mu.Unlock()
	}

	app := NewApp("")
	app.SetEventSink(emitFunc)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	require.NoError(t, app.ConnectSolo(context.Background()))
	require.NoError(t, app.OpenChannelRelay(context.Background(), 1))
	time.Sleep(100 * time.Millisecond)

	firstRelay := app.connection.relay
	require.NotNil(t, firstRelay)

	// Second OpenChannelRelay simulates the page-refresh path. It must
	// reuse the existing relay rather than opening a new one.
	require.NoError(t, app.OpenChannelRelay(context.Background(), 1))
	time.Sleep(100 * time.Millisecond)

	assert.Same(t, firstRelay, app.connection.relay, "relay must be reused across OpenChannelRelay calls")

	mu.Lock()
	gotConnects := connectCount
	gotDisconnects := disconnectCount
	mu.Unlock()
	assert.Equal(t, 1, gotConnects, "hub should see exactly one relay connect")
	assert.Equal(t, 0, gotDisconnects, "hub should not see a disconnect")

	require.NoError(t, app.CloseChannelRelay(1))
}

// A slow relay dial must not block lifecycle readers (SidecarInfo/ProxyHTTP),
// which take lifecycleMu.RLock(). Before the lock was released across the dial
// (and before the distributed hub path gained a dial deadline), a non-responsive
// hub could wedge all frontend hub traffic for the handshake duration.
func TestOpenChannelRelayDoesNotBlockLifecycleReadersDuringDial(t *testing.T) {
	accepted := make(chan struct{})
	release := make(chan struct{})
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(accepted)
		<-release // hold the WebSocket handshake in flight
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		_ = conn.CloseNow()
	}))
	t.Cleanup(func() { close(release); server.Close() })

	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	relayDone := make(chan error, 1)
	go func() { relayDone <- app.OpenChannelRelay(context.Background(), 1) }()
	<-accepted

	// SidecarInfo takes lifecycleMu.RLock(); it must complete while the dial is
	// still in flight (the write lock is NOT held across the dial).
	readerDone := make(chan struct{})
	go func() {
		_ = app.SidecarInfo()
		close(readerDone)
	}()
	select {
	case <-readerDone:
	case <-time.After(time.Second):
		t.Fatal("SidecarInfo blocked behind the in-flight relay dial")
	}
}

// CloseChannelRelay must return within relayDrainTimeout even when the read
// loop's emit is permanently stalled (a peer that stopped draining the shell
// pipe). The drain runs off the lock now, but it is still bounded so the close
// (and thus the frontend's close RPC) cannot hang forever on a stalled emit.
func TestCloseChannelRelayBoundedByDrainTimeout(t *testing.T) {
	original := relayDrainTimeout
	relayDrainTimeout = 20 * time.Millisecond
	t.Cleanup(func() { relayDrainTimeout = original })

	ctx, cancel := context.WithCancel(context.Background())
	stallRelease := make(chan struct{})
	t.Cleanup(func() { close(stallRelease) })
	ws := newStalledEmitRelayWS(t)
	relay := &ChannelRelay{kind: controlRelayKind, ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(*desktoppb.Event) { <-stallRelease }}
	relay.stampOwner(1)
	go relay.runReadLoop()

	app := &App{connection: &desktopConnection{relay: relay}}
	started := time.Now()
	require.NoError(t, app.CloseChannelRelay(1))
	elapsed := time.Since(started)
	require.Less(t, elapsed, time.Second, "CloseChannelRelay blocked past the drain timeout on a stalled emit")
}

// newStalledEmitRelayWS returns a WebSocket whose Reads block until context
// cancel/CloseNow so runReadLoop stays in emit (the test's select{} callback).
func newStalledEmitRelayWS(t *testing.T) *websocket.Conn {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		// Keep feeding bytes so the read loop keeps calling emit (which stalls).
		for r.Context().Err() == nil {
			if err := conn.Write(r.Context(), websocket.MessageBinary, []byte("frame")); err != nil {
				return
			}
		}
		_ = conn.CloseNow()
	}))
	t.Cleanup(server.Close)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{Subprotocols: []string{"channel-relay"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

// TestSendChannelMessageRequestCancelDoesNotForceCloseRelay guards the shared
// relay against the regression where SendChannelMessage bound the WebSocket
// write to the per-RPC request context: coder/websocket force-closes the
// connection for any cancellable context passed to Write that cancels, so a
// single cancelled request tore down the relay for every subscriber. The write
// must run under the relay's lifetime context (mirroring tunnel.Channel's
// sendInnerContext); the request context may only gate entry.
func TestSendChannelMessageRequestCancelDoesNotForceCloseRelay(t *testing.T) {
	received := make(chan []byte, 4)
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				_ = conn.CloseNow()
				return
			}
			select {
			case received <- data:
			case <-r.Context().Done():
				_ = conn.CloseNow()
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"channel-relay"}})
	require.NoError(t, err)

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	relay := &ChannelRelay{kind: controlRelayKind, ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), emit: func(*desktoppb.Event) {}}
	relay.stampOwner(1)
	go relay.runReadLoop()
	connCtx, connStop := context.WithCancel(app.ctx)
	app.connection = &desktopConnection{ctx: connCtx, stop: connStop, relay: relay}

	// A request whose context is already cancelled must be rejected at the
	// entry gate without ever writing under a request-bound context.
	cancelledCtx, cancelReq := context.WithCancel(context.Background())
	cancelReq()
	require.Error(t, app.SendChannelMessage(cancelledCtx, 1, []byte("first")))
	require.ErrorContains(t, app.SendChannelMessage(context.Background(), 2, []byte("stale")), "owner changed")

	// The shared relay survived: a fresh request still delivers its message.
	require.NoError(t, app.SendChannelMessage(context.Background(), 1, []byte("second")))
	select {
	case data := <-received:
		require.Equal(t, []byte("second"), data)
	case <-time.After(time.Second):
		t.Fatal("second message never arrived; the cancelled request force-closed the shared relay")
	}
}

// A close for a relay that has since been handed to a successor must be IGNORED.
//
// The frontend dispatches open and close as separate RPCs and RPCSession runs each
// on its own goroutine with no ordering, so a close sent while wrapper A owned the
// relay can execute after wrapper B's open adopted it. Without the ownership fence
// that close tears down the relay B is using -- and because shutdown cancels the
// relay context before the read loop can emit, no channel relay close ever reaches the
// frontend: B sits at readyState OPEN forever with every send failing, and nothing
// reopens it until the page reloads.
//
// The wrapper-id claim in JS orders the two REQUESTS but has no say over when the
// sidecar runs them, so the fence has to live here.
func TestApp_CloseChannelRelay_IgnoresStaleOwner(t *testing.T) {
	setUniqueSoloLocalListen(t)
	locallistentest.SandboxHome(t)

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	require.NoError(t, app.ConnectSolo(context.Background()))

	// Wrapper A opens and owns the relay.
	require.NoError(t, app.OpenChannelRelay(context.Background(), 1))

	// Wrapper B adopts the same live relay (the reuse path a reconnect takes).
	require.NoError(t, app.OpenChannelRelay(context.Background(), 2))

	app.lifecycleMu.RLock()
	relayBefore := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relayBefore, "the relay must be live after B adopted it")
	require.Equal(t, uint64(2), relayBefore.ownerNow(), "adopting the relay must transfer ownership to B")

	// A's close arrives late. It must not touch B's relay.
	require.NoError(t, app.CloseChannelRelay(1), "a stale close is satisfied, not an error")

	app.lifecycleMu.RLock()
	relayAfter := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relayAfter, "a stale close must not tear down the successor's relay")
	assert.Same(t, relayBefore, relayAfter, "the relay B adopted must survive A's late close")
	assert.NoError(t, relayAfter.ctx.Err(), "the surviving relay must still be live")

	// B's own close still works.
	require.NoError(t, app.CloseChannelRelay(2))
	app.lifecycleMu.RLock()
	relayFinal := app.connection.relay
	app.lifecycleMu.RUnlock()
	assert.Nil(t, relayFinal, "the owner's close must tear the relay down")
}

// Ownership dies with the relay it named, so a later close from that owner cannot
// reach a relay opened afterwards.
func TestApp_CloseChannelRelay_DropsOwnerOnTeardown(t *testing.T) {
	setUniqueSoloLocalListen(t)
	locallistentest.SandboxHome(t)

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	require.NoError(t, app.ConnectSolo(context.Background()))

	require.NoError(t, app.OpenChannelRelay(context.Background(), 7))
	require.NoError(t, app.CloseChannelRelay(7))

	app.lifecycleMu.RLock()
	torndown := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.Nil(t, torndown, "the owner's close must tear the relay down")

	// A fresh relay for a new wrapper must not be closable by the previous owner.
	require.NoError(t, app.OpenChannelRelay(context.Background(), 8))
	require.NoError(t, app.CloseChannelRelay(7), "the stale owner's close must be a no-op")

	app.lifecycleMu.RLock()
	relay := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relay, "a stale owner must not close a relay opened after its own")
	assert.Equal(t, uint64(8), relay.ownerNow(), "the fresh relay belongs to the wrapper that opened it")
}

// channelRelayTestServer accepts channel-relay WebSockets and holds each open until
// the test ends, so a relay dialed against it stays live for ownership assertions.
func channelRelayTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	return server
}

// blockFirstChannelRelayDial makes the FIRST channel-relay dial wait until the
// returned release channel is closed, and reports (via dialing) when it has entered.
// Later dials run straight through. This is the seam that makes the adopt-vs-supersede
// window -- otherwise a race no test could pin down -- deterministic. Mirrors
// blockFirstUserEventsDial.
func blockFirstChannelRelayDial(t *testing.T) (dialing chan struct{}, release chan struct{}) {
	t.Helper()
	dialing = make(chan struct{})
	release = make(chan struct{})
	original := dialChannelRelay
	t.Cleanup(func() { dialChannelRelay = original })
	var blocked atomic.Bool
	dialChannelRelay = func(ctx context.Context, proxy *HubProxy) (*websocket.Conn, error) {
		if blocked.CompareAndSwap(false, true) {
			close(dialing)
			<-release
		}
		return original(ctx, proxy)
	}
	return dialing, release
}

// An open whose connection is swapped out mid-dial (a mode transition landing
// while the lock is released) must abandon itself at the post-dial re-check
// rather than installing a relay onto the replaced connection. This is
// reacquireConnectionForInstall's connection-changed branch; the success
// branch hands the caller the unlock it now owes.
func TestApp_OpenChannelRelay_AbandonsWhenConnectionSwappedDuringDial(t *testing.T) {
	server := channelRelayTestServer(t)
	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	dialing, release := blockFirstChannelRelayDial(t)
	relayDone := make(chan error, 1)
	go func() { relayDone <- app.OpenChannelRelay(context.Background(), 1) }()
	<-dialing

	// A mode transition swaps the connection while the dial is parked.
	swapped := installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)

	close(release)
	err := <-relayDone
	require.ErrorContains(t, err, "connection changed during relay setup")

	app.lifecycleMu.RLock()
	defer app.lifecycleMu.RUnlock()
	require.Nil(t, swapped.relay, "the abandoned open must not install onto the replacement connection")
}

// A stale open (a lower wrapper id) that reaches the adopt check AFTER its successor
// already owns the relay must abandon itself, not steal ownership back. Stealing would
// re-stamp owner to the stale id, and that wrapper's later Close would then tear the
// relay down out from under the active successor -- silently (shutdown cancels the
// relay context before the read loop can emit a channel relay close), stranding the page at
// readyState OPEN with every send failing until a reload.
//
// This exercises the pre-dial policy path: a successor is already installed when the
// stale open runs, so the stale open must refuse before it even dials.
func TestApp_OpenChannelRelay_StaleOpenDoesNotStealFromSuccessor(t *testing.T) {
	server := channelRelayTestServer(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)

	// Wrapper 2 opens and owns the relay.
	require.NoError(t, app.OpenChannelRelay(context.Background(), 2))
	app.lifecycleMu.RLock()
	relayBefore := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relayBefore)
	require.Equal(t, uint64(2), relayBefore.ownerNow())

	// Wrapper 1 -- an EARLIER request the sidecar ran late -- must not steal it.
	require.Error(t, app.OpenChannelRelay(context.Background(), 1),
		"a stale open whose successor already owns the relay must abandon itself")

	app.lifecycleMu.RLock()
	relayAfter := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relayAfter, "the successor's relay must survive the stale open")
	assert.Same(t, relayBefore, relayAfter, "the stale open must not have replaced the relay")
	assert.Equal(t, uint64(2), relayAfter.ownerNow(), "the stale open must not have re-stamped the owner")
	assert.NoError(t, relayAfter.ctx.Err(), "the surviving relay must still be live")
}

// The install path has the same window: a stale open that blocked in its dial while
// its successor installed must abandon its just-dialed socket instead of adopting the
// successor's relay (and re-stamping its owner) at install. Mirrors the userevents
// concurrent-open fence.
func TestApp_OpenChannelRelay_ConcurrentOpenDoesNotStealFromSuccessor(t *testing.T) {
	server := channelRelayTestServer(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)

	dialing, release := blockFirstChannelRelayDial(t)

	// Wrapper 1 opens first and blocks inside its dial.
	open1 := make(chan error, 1)
	go func() { open1 <- app.OpenChannelRelay(context.Background(), 1) }()
	<-dialing

	// Wrapper 2 -- a later attempt -- opens and installs while 1 is still dialing.
	require.NoError(t, app.OpenChannelRelay(context.Background(), 2))
	app.lifecycleMu.RLock()
	relay2 := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relay2, "wrapper 2's relay must be installed")
	require.Equal(t, uint64(2), relay2.ownerNow())

	close(release)
	require.Error(t, <-open1,
		"a superseded open must report that it lost, not adopt a relay its successor owns")

	app.lifecycleMu.RLock()
	relayAfter := app.connection.relay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relayAfter, "the successor's relay must survive the loser's install")
	assert.Same(t, relay2, relayAfter, "the loser must not have replaced the successor's relay")
	assert.Equal(t, uint64(2), relayAfter.ownerNow(), "the loser must not have re-stamped the owner")
	assert.NoError(t, relayAfter.ctx.Err(), "the surviving relay must still be live")
}

func TestApp_MediaRelay_IsolatedFromControlRelay(t *testing.T) {
	t.Parallel()
	mediaReceived := make(chan []byte, 4)
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case contracts.WSRouteChannel:
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contracts.WSSubprotocolChannelRelay}})
			if err != nil {
				return
			}
			defer func() { _ = conn.CloseNow() }()
			<-r.Context().Done()
		case contracts.WSRouteChannelMedia:
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contracts.WSSubprotocolChannelMediaRelay}})
			if err != nil {
				return
			}
			defer func() { _ = conn.CloseNow() }()
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			mediaReceived <- data
			// Echo back a length-prefixed ChannelMessage so readLoop emits Event_MediaMessage.
			_ = conn.Write(r.Context(), websocket.MessageBinary, data)
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)

	events := make(chan *desktoppb.Event, 8)
	app.SetEventSink(func(ev *desktoppb.Event) { events <- ev })

	require.NoError(t, app.OpenChannelRelay(context.Background(), 1))
	require.NoError(t, app.OpenMediaRelay(context.Background(), 10))

	// Build a framed ChannelMessage for channel "ch-media".
	rawMsg, err := proto.Marshal(&leapmuxv1.ChannelMessage{
		ChannelId:  "ch-media",
		Ciphertext: []byte("media-cipher"),
	})
	require.NoError(t, err)
	frame := make([]byte, 4+len(rawMsg))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(rawMsg)))
	copy(frame[4:], rawMsg)

	// Cancelled requestCtx rejects before write without killing the media relay.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, app.SendMediaMessage(cancelledCtx, 10, frame))
	require.ErrorContains(t, app.SendMediaMessage(context.Background(), 11, frame), "owner changed")

	require.NoError(t, app.SendMediaMessage(context.Background(), 10, frame))
	select {
	case got := <-mediaReceived:
		assert.Equal(t, frame, got)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for media server to receive frame")
	}

	select {
	case ev := <-events:
		msg := ev.GetMediaMessage()
		require.NotNil(t, msg, "media relay must emit Event_MediaMessage")
		assert.Equal(t, uint64(10), ev.GetRelayId())
		assert.Equal(t, "ch-media", msg.GetChannelId())
		assert.Equal(t, frame, msg.GetData())
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Event_MediaMessage")
	}

	// Undeliverable media frame closes ONLY mediaRelay and emits MediaClose; control relay survives.
	app.CloseRelayForUndeliverableEvent(&desktoppb.Event{
		RelayId: 10,
		Payload: &desktoppb.Event_MediaMessage{
			MediaMessage: &desktoppb.MediaMessageEvent{ChannelId: "ch-media", Data: frame},
		},
	})
	select {
	case ev := <-events:
		closeEv := ev.GetMediaClose()
		require.NotNil(t, closeEv, "undeliverable media frame must emit MediaClose")
		assert.Equal(t, uint64(10), ev.GetRelayId())
		assert.Equal(t, uint32(websocket.StatusInternalError), closeEv.GetCode())
		assert.False(t, closeEv.GetWasClean())
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for MediaClose event")
	}

	app.lifecycleMu.RLock()
	ctrlAlive := app.connection.relay != nil && app.connection.relay.ctx.Err() == nil
	mediaCleared := app.connection.mediaRelay == nil
	app.lifecycleMu.RUnlock()
	assert.True(t, ctrlAlive, "control relay must survive media relay undeliverable teardown")
	assert.True(t, mediaCleared, "media relay slot must be cleared after undeliverable teardown")

	// Stale media close is a no-op; fresh open + explicit close succeeds cleanly.
	require.NoError(t, app.CloseMediaRelay(10))
	require.NoError(t, app.OpenMediaRelay(context.Background(), 12))
	require.NoError(t, app.CloseMediaRelay(12))
	require.NoError(t, app.CloseChannelRelay(1))
}

// A webview reload leaves the media relay of the dead page behind, and no page
// code runs that could close its streams. The Hub ends those streams when their
// socket closes, so the open of the new page must replace the relay. The control
// relay adopts instead (TestApp_OpenChannelRelay_ReusesAliveRelay).
func TestApp_OpenMediaRelay_ReplacesTheRelayOfAnEarlierPage(t *testing.T) {
	t.Parallel()
	hubSockets := make(chan (<-chan struct{}), 4)
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contracts.WSSubprotocolChannelMediaRelay}})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		closed := make(chan struct{})
		defer close(closed)
		hubSockets <- closed
		_, _, _ = conn.Read(r.Context())
	}))
	t.Cleanup(server.Close)
	nextHubSocket := func() <-chan struct{} {
		t.Helper()
		select {
		case closed := <-hubSockets:
			return closed
		case <-time.After(3 * time.Second):
			t.Fatal("the open reached no new Hub socket")
			return nil
		}
	}

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)
	events := make(chan *desktoppb.Event, 4)
	app.SetEventSink(func(event *desktoppb.Event) { events <- event })

	require.NoError(t, app.OpenMediaRelay(context.Background(), 1))
	firstSocket := nextHubSocket()
	require.NoError(t, app.OpenMediaRelay(context.Background(), 2))
	secondSocket := nextHubSocket()

	select {
	case <-firstSocket:
	case <-time.After(3 * time.Second):
		t.Fatal("the Hub socket of the earlier page stayed open")
	}

	require.ErrorContains(t, app.OpenMediaRelay(context.Background(), 1), "superseded",
		"a stale open must not replace the relay of a newer page")
	require.NoError(t, app.CloseMediaRelay(1), "a stale close is satisfied, not an error")
	app.lifecycleMu.RLock()
	relay := app.connection.mediaRelay
	app.lifecycleMu.RUnlock()
	require.NotNil(t, relay)
	assert.Equal(t, uint64(2), relay.ownerNow())
	assert.NoError(t, relay.ctx.Err(), "the relay of the newer page must stay live")
	select {
	case <-secondSocket:
		t.Fatal("the Hub socket of the newer page closed")
	default:
	}
	assert.Empty(t, events, "a replaced relay must not report a close to the newer page")
}
