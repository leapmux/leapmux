package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/lifecycle"
	tunnelpkg "github.com/leapmux/leapmux/tunnel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/version"
	"github.com/leapmux/leapmux/worker"
	"github.com/leapmux/leapmux/worker/busywork"
)

type blockingWriteCloser struct {
	started chan struct{}
	closed  chan struct{}
}

func newBlockingWriteCloser() *blockingWriteCloser {
	return &blockingWriteCloser{
		started: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (w *blockingWriteCloser) Write([]byte) (int, error) {
	select {
	case <-w.started:
	default:
		close(w.started)
	}
	<-w.closed
	return 0, net.ErrClosed
}

func (w *blockingWriteCloser) Close() error {
	select {
	case <-w.closed:
	default:
		close(w.closed)
	}
	return nil
}

func TestIsBenignSessionReadError(t *testing.T) {
	t.Run("eof", func(t *testing.T) {
		if !isBenignSessionReadError(io.EOF) {
			t.Fatal("expected io.EOF to be benign")
		}
	})

	t.Run("unexpected eof", func(t *testing.T) {
		if !isBenignSessionReadError(io.ErrUnexpectedEOF) {
			t.Fatal("expected io.ErrUnexpectedEOF to be benign")
		}
	})

	t.Run("wrapped eof", func(t *testing.T) {
		// A wrapped EOF must still be classified benign. == comparison would miss
		// it and flip a clean peer-disconnect to a non-zero sidecar exit.
		err := fmt.Errorf("read frame: %w", io.EOF)
		if !isBenignSessionReadError(err) {
			t.Fatal("expected wrapped io.EOF to be benign")
		}
	})

	t.Run("wrapped net err closed", func(t *testing.T) {
		err := fmt.Errorf("read frame: %w", net.ErrClosed)
		if !isBenignSessionReadError(err) {
			t.Fatal("expected wrapped net.ErrClosed to be benign")
		}
	})

	t.Run("closed connection string", func(t *testing.T) {
		err := errors.New("read unix /tmp/test.sock->: use of closed network connection")
		if !isBenignSessionReadError(err) {
			t.Fatal("expected closed network connection string to be benign")
		}
	})

	t.Run("other error", func(t *testing.T) {
		if isBenignSessionReadError(errors.New("boom")) {
			t.Fatal("did not expect arbitrary error to be benign")
		}
	})
}

func TestTerminalSessionError(t *testing.T) {
	require.NoError(t, completedSessionError(io.EOF))
	require.NoError(t, completedSessionError(context.Canceled))
	protocolErr := errors.New("malformed protobuf")
	require.ErrorIs(t, completedSessionError(protocolErr), protocolErr)
}

func TestRelayEventsCarryTheEmittingOwnerOnTheWire(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	app.SetEventSink(session.emitEvent)
	var relay wsRelay
	emit := app.emitForOwner(&relay)
	events := []*desktoppb.Event{
		{Payload: &desktoppb.Event_ChannelMessage{ChannelMessage: &desktoppb.ChannelMessageEvent{Data: []byte("channel")}}},
		{Payload: &desktoppb.Event_ChannelClose{ChannelClose: &desktoppb.ChannelCloseEvent{Code: 1000}}},
		{Payload: &desktoppb.Event_UserEventsMessage{UserEventsMessage: &desktoppb.UserEventsMessageEvent{Data: []byte("bootstrap")}}},
		{Payload: &desktoppb.Event_UserEventsClose{UserEventsClose: &desktoppb.UserEventsCloseEvent{Code: 1000}}},
	}
	for i, event := range events {
		owner := uint64(i + 1)
		relay.stampOwner(owner)
		emit(event)

		frame, err := ReadFrame(&output)
		require.NoError(t, err)
		assert.Equal(t, owner, frame.GetEvent().GetRelayId(), "relay owner for %T", event.GetPayload())
	}
}

func TestHandleCreateTunnelRejectsMissingConfig(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	require.NotPanics(t, func() {
		session.handleRequest(context.Background(), &desktoppb.Request{
			Id: 1,
			Method: &desktoppb.Request_CreateTunnel{
				CreateTunnel: &desktoppb.CreateTunnelRequest{},
			},
		}, nil)
	})
	response, err := ReadFrame(&output)
	require.NoError(t, err)
	require.ErrorContains(t, errors.New(response.GetResponse().GetError()), "config is required")
}

func TestRPCCreateTunnelClassifiesOnlyListenerBindFailures(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = occupied.Close() })

	for _, tc := range []struct {
		name        string
		channelErr  error
		listenerErr error
		wantReason  desktoppb.TunnelBindFailureReason
		wantError   string
	}{
		{
			name:       "occupied TCP port",
			wantReason: desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_IN_USE,
		},
		{
			name:        "address unavailable",
			listenerErr: syscall.EADDRNOTAVAIL,
			wantReason:  desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_UNAVAILABLE,
		},
		{
			name:        "protocol not supported",
			listenerErr: syscall.EPROTONOSUPPORT,
			wantReason:  desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_UNAVAILABLE,
		},
		{
			name:        "Winsock protocol unavailable",
			listenerErr: winsockProtocolUnsupported,
			wantReason:  desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_UNAVAILABLE,
		},
		{
			name:        "Winsock family unavailable",
			listenerErr: winsockFamilyUnsupported,
			wantReason:  desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_UNAVAILABLE,
		},
		{
			name:        "Winsock address unavailable",
			listenerErr: winsockAddressUnavailable,
			wantReason:  desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_UNAVAILABLE,
		},
		{
			name:        "Winsock port occupied",
			listenerErr: winsockAddressInUse,
			wantReason:  desktoppb.TunnelBindFailureReason_TUNNEL_BIND_FAILURE_REASON_ADDRESS_IN_USE,
		},
		{
			name:        "listener permission denied",
			listenerErr: syscall.EACCES,
			wantError:   "bind 127.0.0.1:",
		},
		{
			name:       "channel open returns the same errno",
			channelErr: syscall.EADDRINUSE,
			wantError:  "open channel to worker",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &App{ctx: t.Context(), tunnels: NewTunnelManager()}
			connection := installTestConnection(app, mustNewProxy(t, "http://localhost"), nil, "")
			t.Cleanup(connection.stop)
			t.Cleanup(app.tunnels.CloseAll)
			app.tunnels.pool.openCh = func(context.Context, string, string, *tunnelpkg.OpenChannelOptions) (*managedChannel, error) {
				if tc.channelErr != nil {
					return nil, tc.channelErr
				}
				channel, _ := newTestManagedChannel()
				return channel, nil
			}
			if tc.listenerErr != nil {
				app.tunnels.listen = func(network, _ string) (net.Listener, error) {
					return nil, &net.OpError{Op: "listen", Net: network, Err: tc.listenerErr}
				}
			}
			var output bytes.Buffer
			session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
			session.handleRequest(t.Context(), &desktoppb.Request{
				Id: 1,
				Method: &desktoppb.Request_CreateTunnel{
					CreateTunnel: &desktoppb.CreateTunnelRequest{Config: &desktoppb.TunnelConfig{
						WorkerId: "worker", Type: tunnelTypeSocks5,
						BindAddr: "127.0.0.1", BindPort: int32(occupied.Addr().(*net.TCPAddr).Port),
						ExpectedUserId: testTunnelOwner, ExpectedWorkerKeysHex: testExpectedWorkerKeysHex,
						ChannelEpoch: app.tunnels.currentEpoch(),
					}},
				},
			}, nil)
			frame, err := ReadFrame(&output)
			require.NoError(t, err)
			response := frame.GetResponse()
			require.NotNil(t, response)
			assert.Empty(t, listTunnelRows(t, app.tunnels, testTunnelOwner))
			if tc.wantError != "" {
				assert.Nil(t, response.GetCreateTunnel())
				assert.Contains(t, response.GetError(), tc.wantError)
				return
			}
			require.Empty(t, response.GetError())
			failure := response.GetCreateTunnel().GetBindFailure()
			require.NotNil(t, failure)
			assert.Equal(t, tc.wantReason, failure.GetReason())
			assert.Contains(t, failure.GetMessage(), "bind "+occupied.Addr().String())
		})
	}
}

func TestHandleResetTunnelsAcksOK(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	before := app.tunnels.currentEpoch()
	session.handleRequest(context.Background(), &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_ResetTunnels{
			ResetTunnels: &desktoppb.ResetTunnelsRequest{ChannelEpoch: before},
		},
	}, nil)
	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Empty(t, response.GetError())
	require.True(t, response.GetBoolValue().GetValue(), "a successful reset acks with the shared void-method OK")
	require.NotEqual(t, before, app.tunnels.currentEpoch(),
		"the dispatch arm must actually route to App.ResetTunnels")
	successor := app.tunnels.currentEpoch()

	// A replay that specifies the epoch the reset above retired is a REPLAY: it acks OK
	// without touching the successor state.
	session.handleRequest(context.Background(), &desktoppb.Request{
		Id: 2,
		Method: &desktoppb.Request_ResetTunnels{
			ResetTunnels: &desktoppb.ResetTunnelsRequest{ChannelEpoch: before},
		},
	}, nil)
	frame, err = ReadFrame(&output)
	require.NoError(t, err)
	response = frame.GetResponse()
	require.Empty(t, response.GetError())
	require.True(t, response.GetBoolValue().GetValue(), "a replay of a retired epoch acks OK")
	require.Equal(t, successor, app.tunnels.currentEpoch(),
		"a replay must not rotate the successor epoch")
}

func TestHandleOldCreateTunnelCannotReachChannelOrBindAfterReset(t *testing.T) {
	app := &App{ctx: t.Context(), tunnels: NewTunnelManager()}
	connection := installTestConnection(app, mustNewProxy(t, "http://localhost"), nil, "")
	t.Cleanup(connection.stop)
	epoch := app.tunnels.currentEpoch()
	app.tunnels.pool.openCh = func(_ context.Context, _, _ string, _ *tunnelpkg.OpenChannelOptions) (*managedChannel, error) {
		t.Error("a stale RPC create opened a channel")
		return nil, errors.New("unexpected channel open")
	}
	app.tunnels.listen = func(_, _ string) (net.Listener, error) {
		t.Error("a stale RPC create bound a listener")
		return nil, errors.New("unexpected listener bind")
	}

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	received, dispatch := make(chan struct{}), make(chan struct{})
	request := &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_CreateTunnel{
			CreateTunnel: &desktoppb.CreateTunnelRequest{Config: &desktoppb.TunnelConfig{
				WorkerId: "worker", Type: tunnelTypeSocks5, BindPort: 18082,
				ExpectedUserId: testTunnelOwner, ExpectedWorkerKeysHex: testExpectedWorkerKeysHex,
				ChannelEpoch: epoch,
			}},
		},
	}
	created := make(chan struct{})
	go func() {
		defer close(created)
		close(received)
		<-dispatch
		session.handleRequest(t.Context(), request, nil)
	}()
	<-received
	session.handleRequest(t.Context(), &desktoppb.Request{
		Id: 2,
		Method: &desktoppb.Request_ResetTunnels{
			ResetTunnels: &desktoppb.ResetTunnelsRequest{ChannelEpoch: epoch},
		},
	}, nil)
	close(dispatch)
	<-created

	reset, err := ReadFrame(&output)
	require.NoError(t, err)
	require.EqualValues(t, 2, reset.GetResponse().GetId())
	require.True(t, reset.GetResponse().GetBoolValue().GetValue())
	create, err := ReadFrame(&output)
	require.NoError(t, err)
	require.EqualValues(t, 1, create.GetResponse().GetId())
	assert.Contains(t, create.GetResponse().GetError(), "stale channel epoch")
	assert.Empty(t, listTunnelRows(t, app.tunnels, testTunnelOwner))
}

// The ListTunnels dispatch arm must map the manager's listing through
// tunnelInfosToProto -- every field the shell renders rides this mapping, and
// the arm was previously uncovered (only App.ListTunnels itself was tested).
func TestHandleListTunnelsMapsTunnelInfos(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	app.tunnels.mu.Lock()
	app.tunnels.tunnels["t-1"] = &tunnel{
		info: TunnelInfo{
			ID: "t-1", WorkerID: "w1", Type: "port_forward",
			BindAddr: "127.0.0.1", BindPort: ln.Addr().(*net.TCPAddr).Port,
			TargetAddr: "10.0.0.9", TargetPort: 8080,
		},
		expect:    channelExpectation{userID: testTunnelOwner},
		listeners: []net.Listener{ln},
		cancel:    cancel,
	}
	app.tunnels.mu.Unlock()

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	session.handleRequest(context.Background(), &desktoppb.Request{
		Id:     7,
		Method: &desktoppb.Request_ListTunnels{ListTunnels: &desktoppb.ListTunnelsRequest{ExpectedUserId: testTunnelOwner}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	resp := frame.GetResponse()
	require.Empty(t, resp.GetError())
	assert.NotEmpty(t, resp.GetListTunnels().GetChannelEpoch(), "the listing reports the current channel epoch")
	tunnels := resp.GetListTunnels().GetTunnels()
	require.Len(t, tunnels, 1)
	assert.Equal(t, "t-1", tunnels[0].GetId())
	assert.Equal(t, "w1", tunnels[0].GetWorkerId())
	assert.Equal(t, "10.0.0.9", tunnels[0].GetTargetAddr())
	assert.Equal(t, int32(8080), tunnels[0].GetTargetPort())
	assert.Nil(t, tunnels[0].GetKeyMismatch(), "an active row carries no mismatch detail")
}

// A stopped row keeps reporting its Worker key mismatch through the listing,
// and a listing is scoped to the owner's rows -- the same type the create
// result carries.
func TestHandleListTunnelsReportsStoppedKeyMismatchRows(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	app.tunnels.mu.Lock()
	app.tunnels.tunnels["t-stopped"] = &tunnel{
		info: TunnelInfo{
			ID: "t-stopped", WorkerID: "w1", Type: "port_forward",
			BindAddr: "127.0.0.1", BindPort: 1234,
			KeyMismatch: &TunnelKeyMismatch{
				ExpectedPublicKeyHex:  testExpectedWorkerKeysHex,
				PresentedPublicKeyHex: testOtherWorkerKeysHex,
			},
		},
		expect: channelExpectation{userID: testTunnelOwner},
		state:  tunnelStoppingForMismatch,
	}
	app.tunnels.tunnels["t-other-owner"] = &tunnel{
		info:   TunnelInfo{ID: "t-other-owner", WorkerID: "w2", Type: "port_forward"},
		expect: channelExpectation{userID: "user-b"},
	}
	app.tunnels.mu.Unlock()

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	session.handleRequest(context.Background(), &desktoppb.Request{
		Id:     9,
		Method: &desktoppb.Request_ListTunnels{ListTunnels: &desktoppb.ListTunnelsRequest{ExpectedUserId: testTunnelOwner}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	resp := frame.GetResponse()
	require.Empty(t, resp.GetError())
	tunnels := resp.GetListTunnels().GetTunnels()
	require.Len(t, tunnels, 1, "a listing only reports the requesting owner's rows")
	require.NotNil(t, tunnels[0].GetKeyMismatch())
	assert.Equal(t, testExpectedWorkerKeysHex, tunnels[0].GetKeyMismatch().GetExpectedPublicKeyHex())
	assert.Equal(t, testOtherWorkerKeysHex, tunnels[0].GetKeyMismatch().GetPresentedPublicKeyHex())

	// A listing that specifies no user is refused rather than answered for one owner.
	output.Reset()
	session.handleRequest(context.Background(), &desktoppb.Request{
		Id:     10,
		Method: &desktoppb.Request_ListTunnels{ListTunnels: &desktoppb.ListTunnelsRequest{}},
	}, nil)
	frame, err = ReadFrame(&output)
	require.NoError(t, err)
	assert.Contains(t, frame.GetResponse().GetError(), "expectedUserId is required")
}

// The ListExternalApps dispatch arm must map the registry's listing through
// externalAppsToProto; previously uncovered like ListTunnels above.
func TestHandleListExternalAppsMapsTheListing(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	app.externalApps.mu.Lock()
	app.externalApps.cached = true
	app.externalApps.cache = []ExternalApp{
		{ID: "vscode", DisplayName: "VS Code"},
		{ID: "file-manager", DisplayName: "Finder"},
	}
	app.externalApps.mu.Unlock()

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	session.handleRequest(context.Background(), &desktoppb.Request{
		Id:     8,
		Method: &desktoppb.Request_ListExternalApps{ListExternalApps: &desktoppb.ListExternalAppsRequest{Refresh: false}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	resp := frame.GetResponse()
	require.Empty(t, resp.GetError())
	apps := resp.GetListExternalApps().GetApps()
	require.Len(t, apps, 2)
	assert.Equal(t, "vscode", apps[0].GetId())
	assert.Equal(t, "VS Code", apps[0].GetDisplayName())
	assert.Equal(t, "file-manager", apps[1].GetId())
	assert.Equal(t, "Finder", apps[1].GetDisplayName())
}

func TestSwitchModeResponseCarriesLauncherStateWithCleanupError(t *testing.T) {
	setTestHome(t)
	wantErr := errors.New("lease release failed")
	app := NewApp("")
	t.Cleanup(func() { _ = app.Shutdown() })
	installTestConnection(app, mustNewProxy(t, "http://localhost"), failingSoloInstance{err: wantErr}, "")
	app.config.Mode = "solo"
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	session.handleRequest(context.Background(), &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_SwitchMode{
			SwitchMode: &desktoppb.SwitchModeRequest{},
		},
	}, nil)
	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Empty(t, response.GetError())
	result := response.GetLifecycle()
	require.Len(t, result.GetCleanupErrors(), 1)
	require.ErrorContains(t, errors.New(result.GetCleanupErrors()[0]), wantErr.Error())
	require.Equal(t, desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_LAUNCHER, result.GetSidecarInfo().GetShellMode())
}

func TestSwitchModePersistenceFailureReturnsOnlyTopLevelError(t *testing.T) {
	makeConfigUnwritable(t)
	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, "https://hub.example"), &recordingSoloInstance{}, "https://hub.example")
	app.config.Mode = "solo"
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	session.handleRequest(context.Background(), &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_SwitchMode{
			SwitchMode: &desktoppb.SwitchModeRequest{},
		},
	}, nil)
	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.NotEmpty(t, response.GetError())
	require.Nil(t, response.GetResult(), "a failed transition must not be encoded as a successful result")

	app.config = &DesktopConfig{}
	require.NoError(t, app.Shutdown())
}

func TestShutdownResponseReportsCleanupError(t *testing.T) {
	wantErr := errors.New("lease release failed")
	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, "http://localhost"), failingSoloInstance{err: wantErr}, "")
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	session.handleRequest(context.Background(), &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_Shutdown{
			Shutdown: &desktoppb.ShutdownRequest{},
		},
	}, nil)
	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Empty(t, response.GetError())
	require.Len(t, response.GetLifecycle().GetCleanupErrors(), 1)
	require.ErrorContains(t, errors.New(response.GetLifecycle().GetCleanupErrors()[0]), wantErr.Error())
}

// The Shutdown handler must deliver its LifecycleResult through the Run loop.
// App.Shutdown cancels app.ctx before native cleanup ends, so Run starts its drain during cleanup.
// The controlled deadline expires before cleanup ends and must not discard its response.
func TestShutdownResponseSurvivesSlowTeardownThroughRunLoop(t *testing.T) {
	setTestHome(t)
	wantErr := errors.New("lease release failed")
	app := NewApp("")
	cleanup := controlledWorkerCleanup{
		entered: make(chan struct{}), release: make(chan struct{}),
		finished: make(chan struct{}),
		err:      wantErr,
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(cleanup.release) }) }
	t.Cleanup(release)
	installTestConnection(app, mustNewProxy(t, "http://localhost"), cleanup, "")

	clientConn, sidecarConn := net.Pipe()
	t.Cleanup(func() {
		release()
		_ = clientConn.Close()
		_ = sidecarConn.Close()
		require.ErrorIs(t, app.Shutdown(), wantErr)
	})

	session := NewRPCSession(app, sidecarConn, sidecarConn, nil)
	control := newControlledHandlerDrain()
	session.handlerDrain = control.policy()
	runDone := make(chan error, 1)
	go func() { runDone <- session.Run() }()

	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     42,
			Method: &desktoppb.Request_Shutdown{Shutdown: &desktoppb.ShutdownRequest{}},
		}},
	}))
	select {
	case <-cleanup.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the desktop did not start native cleanup")
	}
	first := control.next(t)
	close(first.expire)
	control.nextCleanup(t)

	frameCh := make(chan *desktoppb.Frame, 1)
	errCh := make(chan error, 1)
	go func() {
		frame, err := ReadFrame(bufio.NewReader(clientConn))
		if err != nil {
			errCh <- err
			return
		}
		frameCh <- frame
	}()
	release()

	select {
	case frame := <-frameCh:
		response := frame.GetResponse()
		require.Equal(t, uint64(42), response.GetId())
		require.Empty(t, response.GetError())
		require.Len(t, response.GetLifecycle().GetCleanupErrors(), 1,
			"the shutdown's cleanup error must reach the shell")
		require.Contains(t, response.GetLifecycle().GetCleanupErrors()[0], wantErr.Error())
	case err := <-errCh:
		t.Fatalf("shutdown reply lost -- the writer was interrupted under its own handler: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for the shutdown reply")
	}

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
}

// Ordinary handlers share one handlerDrainTimeout across both drain phases.
// Separate deadlines would double the wait before the sidecar accepts another connection.
func TestDrainHandlersSharesOneBudgetAcrossBothPhases(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	clientConn, sidecarConn := net.Pipe()
	t.Cleanup(func() { _ = clientConn.Close(); _ = sidecarConn.Close() })
	session := NewRPCSession(app, sidecarConn, sidecarConn, nil)
	control := newControlledHandlerDrain()
	session.handlerDrain = control.policy()

	// The handler ignores sessionCtx and remains active through both wait limits.
	var handlers drain.Counter
	handlers.Add()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	go func() {
		defer handlers.Done()
		<-release
	}()

	start := control.now()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		session.drainHandlers(&handlers, nil)
	}()
	first := control.next(t)
	require.Equal(t, handlerDrainTimeout, first.timeout)
	close(first.expire)
	second := control.next(t)
	require.Equal(t, handlerInterruptGrace, second.timeout)
	close(second.expire)
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("the drain did not abandon the stuck ordinary handler")
	}
	elapsed := control.now().Sub(start)

	assert.Less(t, elapsed, 2*session.handlerDrain.timeout,
		"both phases must come out of one budget, not one each")
	assert.GreaterOrEqual(t, elapsed, session.handlerDrain.timeout,
		"the drain must still spend its budget waiting for the straggler")
}

// TestDrainHandlersDoesNotLeakWaiterOnAbandonedStraggler is the drainHandlers
// side of the #297 reproducer -- the path the leak was actually reported on
// (one timed-out handler drain per webview reconnect in dev-socket mode).
// drain_test.go's TestDrainDoesNotLeakWaiterOnAbandonedStraggler covers the
// operationGate side; both drains share drain.Counter today, but only a per-path
// test catches a future divergence that reintroduces a spawn-waiter on one
// side alone.
func TestDrainHandlersDoesNotLeakWaiterOnAbandonedStraggler(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { _ = app.Shutdown() })
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	session.handlerDrain.timeout = time.Millisecond
	session.handlerDrain.interruptGrace = time.Millisecond

	// A handler that never returns until Cleanup: every drain against it times
	// out and abandons it, exactly the straggler that leaked one parked waiter
	// per drain pre-fix.
	var handlers drain.Counter
	handlers.Add()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	go func() {
		defer handlers.Done()
		<-release
	}()

	const drains = 8
	for range drains {
		session.drainHandlers(&handlers, nil)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		dump := allGoroutineStacks()
		leaked := countDrainWaiterFrames(dump)
		if leaked == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected no drain waiter goroutines after %d abandoned handler drains; found %d\n%s",
				drains, leaked, dump)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An event frame that cannot be delivered must tear down its RELAY and tell the
// frontend, not be logged and dropped -- and not kill the whole session.
//
// A relay stream is ordered and gap-intolerant: `channel:message` carries Noise
// ciphertext whose nonce counter advances per message, so one dropped frame
// permanently desyncs every later decrypt on a relay that still looks healthy.
// Closing the relay routes the failure into the one recovery the frontend already
// implements (reconnect + re-handshake). Killing the SESSION instead would strand
// the Tauri shell, which has no sidecar respawn and awaits every request without a
// timeout -- one bad frame would wedge the whole UI.
func TestRPCSessionClosesRelayOnUndeliverableEventFrame(t *testing.T) {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		<-r.Context().Done()
		_ = conn.CloseNow()
	}))
	t.Cleanup(server.Close)

	app := NewApp("")
	t.Cleanup(func() { _ = app.Shutdown() })
	installTestConnection(app, mustNewProxy(t, "http://localhost"), nil, "")

	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{Subprotocols: []string{"channel-relay"}})
	require.NoError(t, err)
	relayCtx, relayCancel := context.WithCancel(app.ctx)
	t.Cleanup(relayCancel)
	relay := &ChannelRelay{
		kind: controlRelayKind,
		ws:   ws, ctx: relayCtx, cancel: relayCancel, done: make(chan struct{}), emit: app.EmitEvent,
	}
	relay.stampOwner(1) // the wrapper id this relay was installed under
	go relay.runReadLoop()
	app.connection.relay = relay

	var mu sync.Mutex
	var closeEvents []*desktoppb.Event
	app.SetEventSink(func(event *desktoppb.Event) {
		if ev := event.GetChannelClose(); ev != nil {
			mu.Lock()
			closeEvents = append(closeEvents, event)
			mu.Unlock()
		}
	})

	// Stand in for a frame the sidecar could not put on the wire (one past the
	// frame budget, or a short write): the ordered stream now has a hole. The
	// emitter's owner id (1) matches the installed relay, so the close fires.
	app.CloseRelayForUndeliverableEvent(&desktoppb.Event{
		RelayId: 1,
		Payload: &desktoppb.Event_ChannelMessage{
			ChannelMessage: &desktoppb.ChannelMessageEvent{Data: []byte("frame that never made it")},
		},
	})

	app.lifecycleMu.RLock()
	installed := app.connection.relay
	app.lifecycleMu.RUnlock()
	assert.Nil(t, installed, "the relay whose frame was lost is torn down, not left silently desynced")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, closeEvents, 1, "the frontend is told, so it reconnects instead of going quiet")
	assert.Equal(t, uint64(1), closeEvents[0].GetRelayId())
	assert.False(t, closeEvents[0].GetChannelClose().GetWasClean(), "an undeliverable frame is not a clean close")
	assert.Contains(t, closeEvents[0].GetChannelClose().GetReason(), "could not deliver")
}

// TestCloseRelayForUndeliverableEvent_LeavesSuccessorRelayAlone pins WRAPPERS-1:
// the undeliverable close is spawned on its own goroutine, so by the time it
// acquires lifecycleMu a successor wrapper's open may have installed a new relay.
// The close uses the event's owner id to leave the successor's relay alone.
func TestCloseRelayForUndeliverableEvent_LeavesSuccessorRelayAlone(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() {
		// Detach the synthetic nil-ws relay before Shutdown calls detachRelays.
		app.lifecycleMu.Lock()
		if app.connection != nil {
			app.connection.relay = nil
		}
		app.lifecycleMu.Unlock()
		_ = app.Shutdown()
	})
	installTestConnection(app, mustNewProxy(t, "http://localhost"), nil, "")

	// Install the successor relay (owner 2) the way a later open would. The
	// emitter (owner 1) is no longer installed -- its undeliverable close runs
	// AFTER the supersede, exactly the race the gate exists for.
	successor := &ChannelRelay{
		kind:   controlRelayKind,
		ws:     nil, // no real socket; this relay only needs to survive the gate
		ctx:    app.ctx,
		cancel: func() {},
		done:   make(chan struct{}),
		emit:   app.EmitEvent,
	}
	successor.stampOwner(2)
	app.lifecycleMu.Lock()
	app.connection.relay = successor
	app.lifecycleMu.Unlock()

	var mu sync.Mutex
	var closeEvents []*desktoppb.ChannelCloseEvent
	app.SetEventSink(func(event *desktoppb.Event) {
		if ev := event.GetChannelClose(); ev != nil {
			mu.Lock()
			closeEvents = append(closeEvents, ev)
			mu.Unlock()
		}
	})

	// The emitter's close carries owner 1; the installed relay's owner is 2, so
	// the gate must refuse the close rather than tearing the successor down.
	app.CloseRelayForUndeliverableEvent(&desktoppb.Event{
		RelayId: 1,
		Payload: &desktoppb.Event_ChannelMessage{
			ChannelMessage: &desktoppb.ChannelMessageEvent{Data: []byte("frame from the superseded relay")},
		},
	})

	app.lifecycleMu.RLock()
	installed := app.connection.relay
	app.lifecycleMu.RUnlock()
	assert.Same(t, successor, installed,
		"the successor relay (owner 2) must survive the superseded emitter's (owner 1) undeliverable close")

	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, closeEvents,
		"no close event is emitted for a close that the ownership gate refused -- the successor never saw the failing frame")
}

func TestRPCSessionWaitsForAdmittedHandlers(t *testing.T) {
	setTestHome(t)
	blocking := blockingSoloInstance{entered: make(chan struct{}), release: make(chan struct{})}
	app := NewApp("")
	t.Cleanup(func() { _ = app.Shutdown() })
	installTestConnection(app, mustNewProxy(t, "http://localhost"), blocking, "")
	app.config.Mode = "solo"
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()
	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     1,
			Method: &desktoppb.Request_SwitchMode{SwitchMode: &desktoppb.SwitchModeRequest{}},
		}},
	}))
	<-blocking.entered
	require.NoError(t, clientConn.Close())
	select {
	case err := <-runDone:
		t.Fatalf("Run returned before an admitted handler completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(blocking.release)
	require.NoError(t, <-runDone)
}

func TestRPCSessionDisconnectInterruptsBlockedResponseWriter(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	reader, input := io.Pipe()
	t.Cleanup(func() {
		_ = reader.Close()
		_ = input.Close()
	})
	writer := newBlockingWriteCloser()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, reader, writer, nil).Run() }()
	require.NoError(t, WriteFrame(input, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     1,
			Method: &desktoppb.Request_GetConfig{GetConfig: &desktoppb.GetConfigRequest{}},
		}},
	}))
	<-writer.started
	require.NoError(t, input.Close())

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(250 * time.Millisecond):
		_ = writer.Close()
		assert.NoError(t, <-runDone)
		t.Fatal("RPC session did not interrupt a response writer after read-side EOF")
	}
}

func TestRPCSessionBurstDoesNotHidePeerDisconnect(t *testing.T) {
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)

	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, upstream.URL), nil, upstream.URL)
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()

	// A burst of in-flight proxy handlers (each blocked upstream) must not stop
	// the session from observing a peer disconnect. There is no admission cap,
	// so every request is admitted; Run still returns when the peer closes.
	const burst = 65
	for i := range burst {
		require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
			Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
				RequestId: fmt.Sprintf("burst-%d", i),
				Id:        uint64(i + 1),
				Method: &desktoppb.Request_ProxyHttp{ProxyHttp: &desktoppb.ProxyHttpRequest{
					Method: http.MethodGet,
					Path:   "/blocked",
				}},
			}},
		}))
	}
	require.NoError(t, clientConn.Close())

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.NoError(t, app.Shutdown())
		assert.NoError(t, <-runDone)
		t.Fatal("RPC saturation prevented the session from observing peer disconnect")
	}
	require.NoError(t, app.Shutdown())
}

// With no admission control, Shutdown is just another handler: it must
// proceed even when many proxy handlers are in flight (previously a full
// general pool could starve a reserved control-plane slot). The shutdown
// handler cancels app.ctx, which unwinds the blocked proxy handlers.
func TestRPCSessionShutdownProceedsWithInFlightProxyHandlers(t *testing.T) {
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)

	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, upstream.URL), nil, upstream.URL)
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()

	const inFlight = 65
	for i := range inFlight {
		require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
			Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
				RequestId: fmt.Sprintf("shutdown-%d", i),
				Id:        uint64(i + 1),
				Method: &desktoppb.Request_ProxyHttp{ProxyHttp: &desktoppb.ProxyHttpRequest{
					Method: http.MethodGet,
					Path:   "/blocked",
				}},
			}},
		}))
	}
	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     1000,
			Method: &desktoppb.Request_Shutdown{Shutdown: &desktoppb.ShutdownRequest{}},
		}},
	}))

	select {
	case <-app.ctx.Done():
	case <-time.After(time.Second):
		_ = clientConn.Close()
		require.NoError(t, app.Shutdown())
		assert.NoError(t, <-runDone)
		t.Fatal("in-flight proxy handlers blocked the shutdown request")
	}
	_ = clientConn.Close()
	require.NoError(t, <-runDone)
}

func TestRPCSessionShutdownIsAdmittedWhileSwitchModeRuns(t *testing.T) {
	setTestHome(t)
	blocking := blockingSoloInstance{entered: make(chan struct{}), release: make(chan struct{})}
	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, "http://localhost"), blocking, "")
	app.config.Mode = "solo"
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()

	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     1,
			Method: &desktoppb.Request_SwitchMode{SwitchMode: &desktoppb.SwitchModeRequest{}},
		}},
	}))
	<-blocking.entered
	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     2,
			Method: &desktoppb.Request_Shutdown{Shutdown: &desktoppb.ShutdownRequest{}},
		}},
	}))

	shutdownAdmitted := false
	select {
	case <-app.ctx.Done():
		shutdownAdmitted = true
	case <-time.After(250 * time.Millisecond):
	}
	close(blocking.release)
	_ = clientConn.Close()
	require.NoError(t, <-runDone)
	if !shutdownAdmitted {
		require.NoError(t, app.Shutdown())
		t.Fatal("an in-flight mode switch starved the shutdown request")
	}
}

func TestRPCSessionDisconnectCancelsBlockedProxyHandler(t *testing.T) {
	entered := make(chan struct{})
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)

	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, upstream.URL), nil, upstream.URL)
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()

	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			RequestId: "disconnect-blocked",
			Id:        1,
			Method: &desktoppb.Request_ProxyHttp{ProxyHttp: &desktoppb.ProxyHttpRequest{
				Method: http.MethodGet,
				Path:   "/blocked",
			}},
		}},
	}))
	<-entered
	require.NoError(t, clientConn.Close())

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.NoError(t, app.Shutdown())
		assert.NoError(t, <-runDone)
		t.Fatal("RPC session did not cancel its blocked handler after peer disconnect")
	}
	require.NoError(t, app.Shutdown())
}

func TestRequestRegistryHandlesCancellationBeforeAndAfterAdmission(t *testing.T) {
	var registry requestRegistry
	require.NoError(t, registry.cancel("before"))
	beforeCtx, beforeDone, err := registry.begin(t.Context(), "before")
	require.NoError(t, err)
	defer beforeDone()
	select {
	case <-beforeCtx.Done():
	default:
		t.Fatal("a cancellation received before admission must cancel the admitted request")
	}

	activeCtx, activeDone, err := registry.begin(t.Context(), "active")
	require.NoError(t, err)
	defer activeDone()
	require.NoError(t, registry.cancel("active"))
	select {
	case <-activeCtx.Done():
	default:
		t.Fatal("an active request must observe its correlated cancellation")
	}
}

func TestRequestRegistryReleasesConsumedEarlyCancellations(t *testing.T) {
	var registry requestRegistry
	for n := range precancelCapacity + 1 {
		id := fmt.Sprint(n)
		require.NoError(t, registry.cancel(id))
		ctx, finish, err := registry.begin(t.Context(), id)
		require.NoError(t, err)
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		finish()
	}
	assert.Empty(t, registry.precancelled)
	assert.Empty(t, registry.precancelOrder)
}

func TestRPCSessionCancelRequestCancelsTheHubRequest(t *testing.T) {
	deadline, cancelDeadline := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancelDeadline)
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cancelled)
	}))
	t.Cleanup(upstream.Close)

	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, upstream.URL), nil, upstream.URL)
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()
	responses := make(chan uint64, 2)
	go func() {
		reader := bufio.NewReader(clientConn)
		for range 2 {
			frame, err := ReadFrame(reader)
			if err != nil {
				return
			}
			if response := frame.GetResponse(); response != nil {
				responses <- response.Id
			}
		}
	}()

	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			RequestId: "request-1",
			Id:        1,
			Method: &desktoppb.Request_ProxyHttp{ProxyHttp: &desktoppb.ProxyHttpRequest{
				Method: http.MethodGet, Path: "/blocked",
			}},
		}},
	}))
	<-entered
	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id: 2,
			Method: &desktoppb.Request_CancelRequest{CancelRequest: &desktoppb.CancelRequest{
				RequestId: "request-1",
			}},
		}},
	}))

	select {
	case <-cancelled:
	case <-deadline.Done():
		t.Fatal("the Hub request did not observe renderer cancellation")
	}
	seen := map[uint64]bool{}
	for range 2 {
		select {
		case id := <-responses:
			seen[id] = true
		case <-deadline.Done():
			t.Fatal("the RPC session did not answer both proxy and cancel requests")
		}
	}
	assert.Equal(t, map[uint64]bool{1: true, 2: true}, seen)
	require.NoError(t, clientConn.Close())
	require.NoError(t, <-runDone)
	require.NoError(t, app.Shutdown())
}

func TestRPCSessionDisconnectCancelsDistributedProbe(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(upstream.Close)
	setTestHome(t)

	app := NewApp("")
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()

	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id: 1,
			Method: &desktoppb.Request_ConnectDistributed{ConnectDistributed: &desktoppb.ConnectDistributedRequest{
				HubUrl: upstream.URL,
			}},
		}},
	}))
	<-entered
	require.NoError(t, clientConn.Close())

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.NoError(t, app.Shutdown())
		assert.NoError(t, <-runDone)
		t.Fatal("RPC session did not cancel its distributed probe after peer disconnect")
	}
	require.NoError(t, app.Shutdown())
}

func TestRPCSessionDisconnectCancelsTunnelHandshake(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(upstream.Close)

	app := NewApp("")
	connection := installTestConnection(app, mustNewProxy(t, upstream.URL), nil, upstream.URL)
	app.applyProxyToTunnels(connection.proxy)
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()

	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id: 1,
			Method: &desktoppb.Request_CreateTunnel{CreateTunnel: &desktoppb.CreateTunnelRequest{
				Config: &desktoppb.TunnelConfig{
					WorkerId: "worker", Type: tunnelTypePortForward,
					TargetAddr: "127.0.0.1", TargetPort: 80,
					ExpectedUserId:        testTunnelOwner,
					ExpectedWorkerKeysHex: testExpectedWorkerKeysHex,
					ChannelEpoch:          app.tunnels.currentEpoch(),
				},
			}},
		}},
	}))
	<-entered
	require.NoError(t, clientConn.Close())

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.NoError(t, app.Shutdown())
		assert.NoError(t, <-runDone)
		t.Fatal("RPC session did not cancel its tunnel handshake after peer disconnect")
	}
	require.NoError(t, app.Shutdown())
}

func TestWriteResponseReplacesOversizedFrameWithError(t *testing.T) {
	var output bytes.Buffer
	session := NewRPCSession(NewApp(""), bytes.NewReader(nil), &output, nil)
	t.Cleanup(func() { require.NoError(t, session.app.Shutdown()) })

	session.writeResponse(&desktoppb.Response{
		Id: 42,
		Result: &desktoppb.Response_ProxyHttp{ProxyHttp: &desktoppb.ProxyHttpResponse{
			Body: make([]byte, maxFrameSize),
		}},
	})

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Equal(t, uint64(42), response.GetId())
	require.Contains(t, response.GetError(), "frame budget")
}

// TestRPCSessionAdmitsEveryRequestWithoutExhaustion locks in the "no admission"
// contract: every desktop RPC is accepted and processed. A burst well beyond the
// old 64-request / 64 MiB caps must produce a response for every request (none
// rejected with an exhaustion error) and the session must stay up.
func TestRPCSessionAdmitsEveryRequestWithoutExhaustion(t *testing.T) {
	upstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, upstream.URL), nil, upstream.URL)
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- NewRPCSession(app, serverConn, serverConn, nil).Run() }()
	t.Cleanup(func() {
		_ = clientConn.Close()
		require.NoError(t, app.Shutdown())
		select {
		case err := <-runDone:
			assert.NoError(t, err)
		case <-time.After(30 * time.Second):
			t.Error("RPC session did not finish during cleanup")
		}
	})

	const burst = 128
	for i := range burst {
		require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
			Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
				RequestId: fmt.Sprintf("admit-%d", i),
				Id:        uint64(i + 1),
				Method: &desktoppb.Request_ProxyHttp{ProxyHttp: &desktoppb.ProxyHttpRequest{
					Method: http.MethodGet, Path: "/ok",
				}},
			}},
		}))
	}

	reader := bufio.NewReader(clientConn)
	seen := make(map[uint64]bool, burst)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range burst {
			frame, err := ReadFrame(reader)
			if err != nil {
				t.Errorf("read response %d: %v", i, err)
				return
			}
			resp := frame.GetResponse()
			if resp == nil {
				t.Errorf("response %d: expected a response frame", i)
				return
			}
			if resp.GetError() != "" {
				t.Errorf("request %d was rejected instead of admitted: %s", resp.GetId(), resp.GetError())
				return
			}
			seen[resp.GetId()] = true
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for all burst responses")
	}
	require.Len(t, seen, burst, "every request must receive a response")

	// The session survived the burst.
	select {
	case err := <-runDone:
		t.Fatalf("session tore down under a burst instead of admitting every request: %v", err)
	default:
	}
}

// TestRPCSessionDrainAbandonsHandlerIgnoringSessionContext verifies the hard
// handlerDrainTimeout cap: a handler that blocks without observing sessionCtx
// (here, solo.Stop wedged on a test channel) cannot hang session teardown. Run
// returns within the cap instead of waiting forever for the wedged handler.
func TestRPCSessionDrainAbandonsHandlerIgnoringSessionContext(t *testing.T) {
	setTestHome(t)

	blocking := blockingSoloInstance{entered: make(chan struct{}), release: make(chan struct{})}
	app := NewApp("")
	// Registered before release cleanup so LIFO releases the abandoned handler
	// first and then shuts down the app without waiting on operationDrainTimeout.
	t.Cleanup(func() { _ = app.Shutdown() })
	t.Cleanup(func() { close(blocking.release) }) // let the abandoned handler exit
	installTestConnection(app, mustNewProxy(t, "http://localhost"), blocking, "")
	app.config.Mode = "solo"
	serverConn, clientConn := net.Pipe()
	runDone := make(chan error, 1)
	session := NewRPCSession(app, serverConn, serverConn, nil)
	session.handlerDrain.timeout = 50 * time.Millisecond
	go func() { runDone <- session.Run() }()
	require.NoError(t, WriteFrame(clientConn, &desktoppb.Frame{
		Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
			Id:     1,
			Method: &desktoppb.Request_SwitchMode{SwitchMode: &desktoppb.SwitchModeRequest{}},
		}},
	}))
	<-blocking.entered
	// Close WITHOUT releasing the handler: it is blocked in solo.Stop and ignores
	// sessionCtx, so without the hard cap teardown would hang forever.
	require.NoError(t, clientConn.Close())
	select {
	case err := <-runDone:
		require.NoError(t, err)
		// Run returned within the hard cap instead of hanging on the wedged handler.
	case <-time.After(time.Second):
		t.Fatal("Run hung on a handler that ignores sessionCtx; the hard drain cap did not abandon it")
	}
}

// The second drain phase must wait for the handler that writer interruption releases.
// A poll after interruption can abandon the handler before its deferred cleanup ends.
func TestDrainHandlersJoinsHandlerReleasedByTheInterrupt(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	writer := newBlockingWriteCloser()
	t.Cleanup(func() { require.NoError(t, writer.Close()) })
	session := NewRPCSession(app, bytes.NewReader(nil), writer, nil)
	control := newControlledHandlerDrain()
	session.handlerDrain = control.policy()
	release := make(chan struct{})
	finishHandler := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finishHandler)

	var handlers drain.Counter
	handlers.Add()
	var finished atomic.Bool
	go func() {
		defer handlers.Done()
		// The response stays blocked until writer interruption.
		session.writeOK(1)
		// The test releases deferred cleanup after the second drain phase starts.
		<-release
		finished.Store(true)
	}()
	select {
	case <-writer.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the handler did not start its response")
	}
	drainFinished := make(chan struct{})
	go func() {
		defer close(drainFinished)
		session.drainHandlers(&handlers, nil)
	}()
	first := control.next(t)
	close(first.expire)
	second := control.next(t)
	require.Equal(t, handlerInterruptGrace, second.timeout)
	finishHandler()
	select {
	case <-drainFinished:
	case <-time.After(30 * time.Second):
		t.Fatal("the drain did not join the interrupted handler")
	}
	assert.True(t, finished.Load(),
		"a handler the interrupt released must be joined, not abandoned mid-write")
}

// A request dequeued under an already-cancelled session still gets a Response
// carrying its Id.
//
// readFrames cancels the session BEFORE it pushes the read error, so the last good
// frame is dequeued with no error under a session that is already dead; App.Shutdown
// cancels app.ctx the same way underneath a request that already passed Run's check.
// Skipping the handler there leaves the frame unanswered -- and the Tauri shell awaits
// every request without a timeout.
func TestDispatchAnswersRequestDequeuedUnderCancelledSession(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	sessionCtx, cancelSession := context.WithCancel(context.Background())
	cancelSession()
	session.dispatch(sessionCtx, &desktoppb.Request{
		Id:     7,
		Method: &desktoppb.Request_GetConfig{GetConfig: &desktoppb.GetConfigRequest{}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err, "the request must be answered, not dropped in silence")
	response := frame.GetResponse()
	require.Equal(t, uint64(7), response.GetId(), "the reply must name the request it answers")
	require.Contains(t, response.GetError(), "shutting down")
}

// The startup information carries the sidecar's build in the shared
// leapmux.v1.BuildInfo message, built by the helper the hub and the worker use.
func TestDispatchReportsTheBuildInStartupInfo(t *testing.T) {
	// A test binary carries no linker-stamped build, so every variable but the
	// version is empty. Distinct values per field make the test fail when the
	// dispatch drops a field or reports a build of its own.
	savedValue, savedHash, savedCommitTime, savedBuildTime, savedBranch := version.Value, version.CommitHash, version.CommitTime, version.BuildTime, version.Branch
	t.Cleanup(func() {
		version.Value, version.CommitHash, version.CommitTime, version.BuildTime, version.Branch = savedValue, savedHash, savedCommitTime, savedBuildTime, savedBranch
	})
	version.Value = "1.2.3"
	version.CommitHash = "abc1234"
	version.CommitTime = "2026-10-01T00:00:00Z"
	version.BuildTime = "2026-10-02T00:00:00Z"
	version.Branch = "feature/x"

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	session.dispatch(context.Background(), &desktoppb.Request{
		Id:     3,
		Method: &desktoppb.Request_GetStartupInfo{GetStartupInfo: &desktoppb.GetStartupInfoRequest{}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Equal(t, uint64(3), response.GetId())
	require.Empty(t, response.GetError())
	build := response.GetStartupInfo().GetBuildInfo()
	require.NotNil(t, build, "the startup information carries the build")
	assert.Equal(t, "1.2.3", build.GetVersion())
	assert.Equal(t, "abc1234", build.GetCommitHash())
	assert.Equal(t, "2026-10-01T00:00:00Z", build.GetCommitTime())
	assert.Equal(t, "2026-10-02T00:00:00Z", build.GetBuildTime())
	assert.Equal(t, "feature/x", build.GetBranch())
	assert.NotNil(t, response.GetStartupInfo().GetConfig(), "the startup information carries the config beside the build")
}

func TestRPCSessionInspectLocalBusyWork(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	installTestConnection(app, nil, &recordingSoloInstance{
		inspectBusyWork: func(context.Context) busywork.Snapshot {
			return busywork.Snapshot{
				Agents: []busywork.Agent{
					{
						TabID:                 "agent-1",
						Title:                 "Refactor auth",
						ActiveBackgroundTasks: []string{"Run unit tests"},
						ActiveChildAgents:     []string{"Codebase reviewer"},
					},
				},
				Terminals: []busywork.Terminal{
					{
						TabID: "term-1",
						Title: "Dev server",
						Processes: []busywork.TerminalProcess{
							{PID: 51234, Name: "node"},
							{PID: 51240, Name: "esbuild"},
						},
						TotalCount: 5,
					},
				},
				Computers: []busywork.Computer{{TabID: "screen", Title: "Virtual", Applications: true, Recording: true}},
				SideChats: []busywork.SideChat{{ChatID: "chat-1", Title: "Why does the retry wait twice?"}},
			}
		},
	}, "")

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	session.dispatch(context.Background(), &desktoppb.Request{
		Id:     9,
		Method: &desktoppb.Request_InspectLocalBusyWork{InspectLocalBusyWork: &desktoppb.InspectLocalBusyWorkRequest{}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Equal(t, uint64(9), response.GetId())
	require.Empty(t, response.GetError())

	busy := response.GetInspectLocalBusyWork()
	require.NotNil(t, busy)
	require.Len(t, busy.GetAgents(), 1)
	assert.Equal(t, "agent-1", busy.GetAgents()[0].GetTabId())
	assert.Equal(t, "Refactor auth", busy.GetAgents()[0].GetTitle())
	assert.Equal(t, []string{"Run unit tests"}, busy.GetAgents()[0].GetActiveBackgroundTasks())
	assert.Equal(t, []string{"Codebase reviewer"}, busy.GetAgents()[0].GetActiveChildAgents())

	require.Len(t, busy.GetTerminals(), 1)
	assert.Equal(t, "term-1", busy.GetTerminals()[0].GetTabId())
	assert.Equal(t, "Dev server", busy.GetTerminals()[0].GetTitle())
	assert.Equal(t, int32(5), busy.GetTerminals()[0].GetTotalCount())
	require.Len(t, busy.GetTerminals()[0].GetProcesses(), 2)
	assert.Equal(t, int32(51234), busy.GetTerminals()[0].GetProcesses()[0].GetPid())
	assert.Equal(t, "node", busy.GetTerminals()[0].GetProcesses()[0].GetName())
	assert.Equal(t, int32(51240), busy.GetTerminals()[0].GetProcesses()[1].GetPid())
	assert.Equal(t, "esbuild", busy.GetTerminals()[0].GetProcesses()[1].GetName())

	require.Len(t, busy.GetComputers(), 1)
	assert.Equal(t, "screen", busy.GetComputers()[0].GetTabId())
	assert.Equal(t, "Virtual", busy.GetComputers()[0].GetTitle())
	assert.True(t, busy.GetComputers()[0].GetApplications())
	assert.True(t, busy.GetComputers()[0].GetRecording())
	require.Len(t, busy.GetSideChats(), 1)
	assert.Equal(t, "chat-1", busy.GetSideChats()[0].GetChatId())
	assert.Equal(t, "Why does the retry wait twice?", busy.GetSideChats()[0].GetTitle())
}

func TestRPCSessionInspectLocalBusyWorkReturnsShutdownError(t *testing.T) {
	app := NewApp("")
	require.NoError(t, app.Shutdown())

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	session.dispatch(context.Background(), &desktoppb.Request{
		Id:     10,
		Method: &desktoppb.Request_InspectLocalBusyWork{InspectLocalBusyWork: &desktoppb.InspectLocalBusyWorkRequest{}},
	}, nil)

	frame, err := ReadFrame(&output)
	require.NoError(t, err)
	response := frame.GetResponse()
	require.Equal(t, uint64(10), response.GetId())
	assert.NotEmpty(t, response.GetError())
	assert.Nil(t, response.GetResult())
}

func TestRPCSessionLocalWorkerRoundTrip(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	workersDir := t.TempDir()
	app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

	hubSrv := newFakeLocalWorkerHub(t, "usr-rpc-1", "tok-rpc-1")
	proxy := newTestDistributedProxy(t, app, hubSrv.URL, "tok-rpc-1")

	handle := newFakeManagedWorker("wrk-rpc-1", busywork.Snapshot{
		Agents: []busywork.Agent{{TabID: "tab-dist", Title: "Local Distributed Agent"}},
	})
	var report func(worker.ConnectionState)
	app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		report = cfg.OnConnectionState
		report(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
		return handle, nil
	}

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	app.SetEventSink(session.emitEvent)

	readResponse := func(wantID uint64) (*desktoppb.Response, []*desktoppb.Event) {
		var events []*desktoppb.Event
		for {
			frame, err := ReadFrame(&output)
			require.NoError(t, err)
			if ev := frame.GetEvent(); ev != nil {
				events = append(events, ev)
				continue
			}
			resp := frame.GetResponse()
			require.NotNil(t, resp)
			require.Equal(t, wantID, resp.GetId())
			return resp, events
		}
	}

	// 1. GetLocalWorkerStatus
	session.dispatch(context.Background(), &desktoppb.Request{
		Id: 101,
		Method: &desktoppb.Request_GetLocalWorkerStatus{
			GetLocalWorkerStatus: &desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-rpc-1"},
		},
	}, nil)
	resp, _ := readResponse(101)
	require.Empty(t, resp.GetError())
	status := resp.GetGetLocalWorkerStatus().GetStatus()
	require.NotNil(t, status)
	assert.False(t, status.GetEnabled())
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, status.GetState())
	epoch := status.GetResetEpoch()
	require.NotZero(t, epoch)

	// 2. ReconcileLocalWorker (stays disabled when opt-in absent)
	session.dispatch(context.Background(), &desktoppb.Request{
		Id: 102,
		Method: &desktoppb.Request_ReconcileLocalWorker{
			ReconcileLocalWorker: &desktoppb.ReconcileLocalWorkerRequest{
				ExpectedUserId: "usr-rpc-1",
				ResetEpoch:     epoch,
			},
		},
	}, nil)
	resp, _ = readResponse(102)
	require.Empty(t, resp.GetError())
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, resp.GetReconcileLocalWorker().GetStatus().GetState())

	// 3. SetLocalWorkerEnabled(true) -> emits LocalWorkerStatusChangedEvent and updates SidecarInfo
	session.dispatch(context.Background(), &desktoppb.Request{
		Id: 103,
		Method: &desktoppb.Request_SetLocalWorkerEnabled{
			SetLocalWorkerEnabled: &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-rpc-1",
				ResetEpoch:     epoch,
				Enabled:        true,
			},
		},
	}, nil)
	resp, events := readResponse(103)
	require.Empty(t, resp.GetError())
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, resp.GetSetLocalWorkerEnabled().GetStatus().GetState())
	assert.Equal(t, "wrk-rpc-1", resp.GetSetLocalWorkerEnabled().GetStatus().GetWorkerId())
	require.NotEmpty(t, events)
	lastStatusEvt := events[len(events)-1].GetLocalWorkerStatusChanged()
	require.NotNil(t, lastStatusEvt)
	assert.Equal(t, "wrk-rpc-1", lastStatusEvt.GetStatus().GetWorkerId())

	// 4. GetSidecarInfo reflects local_worker_running and local_worker_id
	session.dispatch(context.Background(), &desktoppb.Request{
		Id:     104,
		Method: &desktoppb.Request_GetSidecarInfo{GetSidecarInfo: &desktoppb.GetSidecarInfoRequest{}},
	}, nil)
	resp, _ = readResponse(104)
	info := resp.GetSidecarInfo()
	require.NotNil(t, info)
	assert.True(t, info.GetLocalWorkerRunning())
	assert.Equal(t, "wrk-rpc-1", info.GetLocalWorkerId())

	// 5. InspectLocalBusyWork returns Distributed local Worker busy work
	session.dispatch(context.Background(), &desktoppb.Request{
		Id:     105,
		Method: &desktoppb.Request_InspectLocalBusyWork{InspectLocalBusyWork: &desktoppb.InspectLocalBusyWorkRequest{}},
	}, nil)
	resp, _ = readResponse(105)
	require.Empty(t, resp.GetError())
	require.Len(t, resp.GetInspectLocalBusyWork().GetAgents(), 1)
	assert.Equal(t, "tab-dist", resp.GetInspectLocalBusyWork().GetAgents()[0].GetTabId())

	instanceID := lastStatusEvt.GetStatus().GetInstanceId()
	wake := func(id uint64) (*desktoppb.Response, []*desktoppb.Event) {
		session.dispatch(t.Context(), &desktoppb.Request{
			Id: id,
			Method: &desktoppb.Request_WakeLocalWorkerReconnect{
				WakeLocalWorkerReconnect: &desktoppb.WakeLocalWorkerReconnectRequest{
					ExpectedUserId: "usr-rpc-1", ResetEpoch: epoch, WorkerId: "wrk-rpc-1", InstanceId: instanceID,
				},
			},
		}, nil)
		return readResponse(id)
	}
	report(worker.ConnectionState{})
	resp, events = wake(107)
	require.Empty(t, resp.GetError())
	require.NotEmpty(t, instanceID)
	require.Len(t, events, 1)
	reconnecting := resp.GetWakeLocalWorkerReconnect().GetStatus()
	require.NotNil(t, reconnecting)
	assert.Equal(t, "wrk-rpc-1", reconnecting.GetWorkerId())
	assert.Equal(t, instanceID, reconnecting.GetInstanceId())
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING, reconnecting.GetState())
	assert.Equal(t, instanceID, events[0].GetLocalWorkerStatusChanged().GetStatus().GetInstanceId())
	assert.EqualValues(t, 1, handle.wakeCount.Load())

	// SetLocalWorkerRefuseCalls reaches the same running instance and stops nothing.
	report(worker.ConnectionState{Connected: true})
	session.dispatch(t.Context(), &desktoppb.Request{Id: 110, Method: &desktoppb.Request_SetLocalWorkerRefuseCalls{
		SetLocalWorkerRefuseCalls: &desktoppb.SetLocalWorkerRefuseCallsRequest{ExpectedUserId: "usr-rpc-1", ResetEpoch: epoch, RefuseWorkerCalls: true},
	}}, nil)
	resp, events = readResponse(110)
	require.Empty(t, resp.GetError())
	refusing := resp.GetSetLocalWorkerRefuseCalls().GetStatus()
	assert.True(t, refusing.GetRefuseWorkerCalls())
	assert.Equal(t, instanceID, refusing.GetInstanceId())
	require.NotEmpty(t, events)
	assert.True(t, events[len(events)-1].GetLocalWorkerStatusChanged().GetStatus().GetRefuseWorkerCalls())
	assert.Equal(t, []bool{true}, handle.appliedRefusals())
	assert.Zero(t, handle.stopCalled.Load())

	// Guarded disable must verify the same connected instance over the RPC.
	session.dispatch(t.Context(), &desktoppb.Request{Id: 109, Method: &desktoppb.Request_SetLocalWorkerEnabled{
		SetLocalWorkerEnabled: &desktoppb.SetLocalWorkerEnabledRequest{ExpectedUserId: "usr-rpc-1", ResetEpoch: epoch, StopReview: &desktoppb.LocalWorkerStopReview{WorkerId: "wrk-rpc-1", InstanceId: instanceID, ReviewId: "review"}},
	}}, nil)
	resp, events = readResponse(109)
	require.Empty(t, resp.GetError())
	require.NotEmpty(t, events)
	require.EqualValues(t, 1, handle.validated.Load())
	require.EqualValues(t, 1, handle.stopCalled.Load())
	require.False(t, resp.GetSetLocalWorkerEnabled().GetStatus().GetEnabled())

	// ResetLocalWorker advances the epoch.
	_ = proxy
	session.dispatch(context.Background(), &desktoppb.Request{
		Id: 106,
		Method: &desktoppb.Request_ResetLocalWorker{
			ResetLocalWorker: &desktoppb.ResetLocalWorkerRequest{
				ResetEpoch: epoch,
			},
		},
	}, nil)
	resp, _ = readResponse(106)
	require.Empty(t, resp.GetError())
	assert.Greater(t, resp.GetResetLocalWorker().GetResetEpoch(), epoch)
	resp, events = wake(108)
	require.NotEmpty(t, resp.GetError())
	assert.Empty(t, events)
	assert.EqualValues(t, 1, handle.wakeCount.Load())
}

func TestRPCSession_OpenUserEventsRelay_ValidatesClientIDAndForwardsLayoutSync(t *testing.T) {
	layoutSyncQueries := make(chan []string, 3)
	server := userEventsTestServerWithHandshake(t, func(r *http.Request) {
		layoutSyncQueries <- r.URL.Query()[contracts.WSParamLayoutSync]
	})
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	installTestConnection(app, mustNewProxy(t, server.URL), nil, server.URL)

	var out bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &out, nil)

	session.dispatch(t.Context(), &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_OpenUserEventsRelay{
			OpenUserEventsRelay: &desktoppb.OpenUserEventsRelayRequest{
				RelayId:  1,
				ClientId: new("bad:colon"),
			},
		},
	}, nil)
	frame, err := ReadFrame(&out)
	require.NoError(t, err)
	assert.NotEmpty(t, frame.GetResponse().GetError(), "malformed client_id must be rejected")

	require.Empty(t, layoutSyncQueries, "malformed client_id must be rejected before dialing")

	for index, tc := range []struct {
		name       string
		layoutSync string
	}{
		{name: "full", layoutSync: "full"},
		{name: "resume", layoutSync: strings.Repeat("A", 48)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			relayID := uint64(index + 2)
			out.Reset()
			session.dispatch(t.Context(), &desktoppb.Request{
				Id: relayID,
				Method: &desktoppb.Request_OpenUserEventsRelay{
					OpenUserEventsRelay: &desktoppb.OpenUserEventsRelayRequest{
						RelayId:      relayID,
						WorkspaceIds: []string{"ws-1"},
						ClientId:     new("tab-inst-2"),
						LayoutSync:   &tc.layoutSync,
					},
				},
			}, nil)
			frame, err := ReadFrame(&out)
			require.NoError(t, err)
			require.Empty(t, frame.GetResponse().GetError(), "valid client_id must open the relay cleanly")
			require.Len(t, layoutSyncQueries, 1)
			assert.Equal(t, []string{tc.layoutSync}, <-layoutSyncQueries)
		})
	}
}

func TestRPCConnectSoloClassifiesAlreadyRunningByErrorType(t *testing.T) {
	for _, tc := range []struct {
		name               string
		startErr           error
		wantAlreadyRunning bool
		wantErrorSubstring string
	}{
		{
			name:               "wrapped ErrDirectoryInUse",
			startErr:           fmt.Errorf("acquire the solo data directory: %w: /tmp/solo", lifecycle.ErrDirectoryInUse),
			wantAlreadyRunning: true,
		},
		{
			name:               "wrapped ErrInstanceRunning",
			startErr:           fmt.Errorf("open runtime: %w", lifecycle.ErrInstanceRunning),
			wantAlreadyRunning: true,
		},
		{
			name:               "plain string with matching text is not classified as already running",
			startErr:           errors.New("the data directory is in use by another instance"),
			wantErrorSubstring: "the data directory is in use by another instance",
		},
		{
			name:               "unrelated startup failure",
			startErr:           errors.New("permission denied"),
			wantErrorSubstring: "permission denied",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.startSolo = func(context.Context) (*soloRuntime, error) {
				return nil, tc.startErr
			}
			var out bytes.Buffer
			session := NewRPCSession(app, bytes.NewReader(nil), &out, nil)
			session.handleRequest(t.Context(), &desktoppb.Request{
				Id:     1,
				Method: &desktoppb.Request_ConnectSolo{ConnectSolo: &desktoppb.ConnectSoloRequest{}},
			}, nil)

			frame, err := ReadFrame(&out)
			require.NoError(t, err)
			resp := frame.GetResponse()
			require.NotNil(t, resp)
			if tc.wantAlreadyRunning {
				require.Empty(t, resp.GetError())
				already := resp.GetConnectSolo().GetAlreadyRunning()
				require.NotNil(t, already)
				assert.Equal(t, "leapmux down", already.GetStopCommand())
				return
			}
			assert.Nil(t, resp.GetConnectSolo())
			assert.Contains(t, resp.GetError(), tc.wantErrorSubstring)
		})
	}
}
