package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

type rollbackChannelService struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler

	// keys is the worker key set the handshake parameters announce. Its P521
	// key is real, so the initiator's message 1 builds.
	keys *leapmuxv1.WorkerPublicKeys

	mu            sync.Mutex
	closedChannel string
	closeAuth     string
	paramsAuth    string
	openAuth      string
	// omitMaxMessageSize leaves OpenChannelResponse.max_message_size unset so
	// tests can assert the client refuses a missing negotiation.
	omitMaxMessageSize bool
}

func (s *rollbackChannelService) GetWorkerHandshakeParams(
	ctx context.Context,
	req *leapmuxv1.GetWorkerHandshakeParamsRequest,
) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	s.mu.Lock()
	s.paramsAuth = requestAuth(ctx)
	s.mu.Unlock()
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           s.keys,
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
	}, nil
}

func (s *rollbackChannelService) OpenChannel(
	ctx context.Context,
	req *leapmuxv1.OpenChannelRequest,
) (*leapmuxv1.OpenChannelResponse, error) {
	s.mu.Lock()
	s.openAuth = requestAuth(ctx)
	s.mu.Unlock()
	resp := &leapmuxv1.OpenChannelResponse{
		ChannelId:        "registered-channel",
		HandshakePayload: []byte("invalid-handshake-response"),
		UserId:           "authenticated-user",
	}
	if !s.omitMaxMessageSize {
		resp.MaxMessageSize = uint64(contracts.MaxMessageSize)
	}
	return resp, nil
}

func (s *rollbackChannelService) CloseChannel(
	ctx context.Context,
	req *leapmuxv1.CloseChannelRequest,
) (*leapmuxv1.CloseChannelResponse, error) {
	s.mu.Lock()
	s.closedChannel = req.GetChannelId()
	s.closeAuth = requestAuth(ctx)
	s.mu.Unlock()
	return &leapmuxv1.CloseChannelResponse{}, nil
}

// requestAuth reads the Authorization header off the call's CallInfo:
// Connect v2 carries request headers there, not on the request message.
func requestAuth(ctx context.Context) string {
	info, _ := connect.CallInfoForServerContext(ctx)
	return info.RequestHeader().Get("Authorization")
}

// workerKeysOf returns the complete wire key set of key, as a hub announces it.
func workerKeysOf(t *testing.T, key *noiseutil.CompositeKeypair) *leapmuxv1.WorkerPublicKeys {
	t.Helper()
	keys, err := workerkeys.Of(key)
	require.NoError(t, err)
	return keys
}

// channelServiceMux serves service over Connect on a mux, which a caller may
// add its own routes to before serving (the channel relay, for one). Connect v2
// registers the service on a connect.Server and mounts it on a mux, instead of
// returning one mount path and handler.
func channelServiceMux(service leapmuxv1connect.ChannelServiceHandler) *http.ServeMux {
	mux := http.NewServeMux()
	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterChannelServiceHandler(connectServer, service)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	return mux
}

// channelServiceServer serves service over Connect on an httptest server.
func channelServiceServer(t *testing.T, service leapmuxv1connect.ChannelServiceHandler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(channelServiceMux(service))
	t.Cleanup(server.Close)
	return server
}

func TestStartInitiatorHandshakeFinishesWithTheSelectedMode(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	const mode = leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM
	params := &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           workerKeysOf(t, key),
		EncryptionMode: mode,
	}
	state, offer, err := startInitiatorHandshake("worker-test", params)
	require.NoError(t, err)
	defer state.Clear()
	reply, worker, err := noiseutil.ResponderHandshake(key, "worker-test", mode, offer)
	require.NoError(t, err)
	defer worker.Zero()
	client, err := state.Finish(reply)
	require.NoError(t, err)
	defer client.Zero()
	ciphertext, err := client.Encrypt(nil, nil, []byte("ping"))
	require.NoError(t, err)
	plaintext, err := worker.Decrypt(nil, ciphertext)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(plaintext))
}

// pinnedKeysChannelService answers the handshake parameters with a full key set
// and refuses OpenChannel, which it records. The pin tests need nothing past the
// pin check.
type pinnedKeysChannelService struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler
	keys       *leapmuxv1.WorkerPublicKeys
	openCalled chan struct{}
	mode       *leapmuxv1.EncryptionMode
}

func (s *pinnedKeysChannelService) GetWorkerHandshakeParams(context.Context, *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	mode := leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM
	if s.mode != nil {
		mode = *s.mode
	}
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           s.keys,
		EncryptionMode: mode,
	}, nil
}

func (s *pinnedKeysChannelService) OpenChannel(context.Context, *leapmuxv1.OpenChannelRequest) (*leapmuxv1.OpenChannelResponse, error) {
	select {
	case s.openCalled <- struct{}{}:
	default:
	}
	return nil, connect.NewError(connect.CodeUnavailable, "the test stops after the pin check")
}

// recordingKeyPin records the keys that OpenChannel asks it to resolve, and
// answers with err. A resolved pin returns a commit that publishes the way a
// durable store's commit does: it writes only under a live context, and a
// written pin stands even if cancellation lands before the commit returns.
// beforeWrite and afterWrite hold the commit at that edge of the write until
// the test releases the hold or the commit context dies, so a test lands its
// cancellation or peer close at a known point.
type recordingKeyPin struct {
	err       error
	commitErr error

	mu                  sync.Mutex
	workerID            string
	p521, mlkem, slhdsa []byte
	commitCalled        bool
	pinPublished        bool

	commitStarted chan struct{} // closes when the commit body begins
	publishedNow  chan struct{} // closes once the commit has published the pin
	beforeWrite   chan struct{} // holds the commit before the write
	afterWrite    chan struct{} // holds the commit after the write
}

func (p *recordingKeyPin) Resolve(_ context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) (func(context.Context) error, error) {
	p.mu.Lock()
	p.workerID = workerID
	p.p521 = append([]byte(nil), keys.GetP521()...)
	p.mlkem = append([]byte(nil), keys.GetMlkem()...)
	p.slhdsa = append([]byte(nil), keys.GetSlhdsa()...)
	refuse := p.err
	p.mu.Unlock()
	if refuse != nil {
		return nil, refuse
	}
	return p.commit, nil
}

// commit is the publication a resolved pin defers until a passed Ping.
func (p *recordingKeyPin) commit(commitCtx context.Context) error {
	p.mu.Lock()
	p.commitCalled = true
	started, published := p.commitStarted, p.publishedNow
	before, after := p.beforeWrite, p.afterWrite
	commitErr := p.commitErr
	p.mu.Unlock()
	if started != nil {
		close(started)
	}
	if before != nil {
		holdOrCancel(commitCtx, before)
	}
	// A store writes only under a live context: cancellation that lands before
	// the write persists nothing.
	if err := commitCtx.Err(); err != nil {
		return err
	}
	if commitErr != nil {
		return commitErr
	}
	p.mu.Lock()
	p.pinPublished = true
	p.mu.Unlock()
	if published != nil {
		close(published)
	}
	if after != nil {
		holdOrCancel(commitCtx, after)
	}
	return nil
}

// holdOrCancel holds on hold until the test releases it or commitCtx dies: a
// commit whose context is canceled stops waiting.
func holdOrCancel(commitCtx context.Context, hold <-chan struct{}) {
	select {
	case <-hold:
	case <-commitCtx.Done():
	}
}

// resolved reports the keys Resolve recorded, whatever the answer was.
func (p *recordingKeyPin) resolved() (workerID string, p521, mlkem, slhdsa []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.workerID, p.p521, p.mlkem, p.slhdsa
}

// wasCommitted reports whether the commit ran.
func (p *recordingKeyPin) wasCommitted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.commitCalled
}

// wasPublished reports whether the commit published the pin.
func (p *recordingKeyPin) wasPublished() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pinPublished
}

// The TOFU pin checks each key of the worker's key set in its own position. A
// mismatch aborts the open before the hub registers a channel. A match resolves
// eagerly and defers its commit until a passed Ping proves the session, so a
// handshake or Ping failure records no pin.
func TestOpenChannelVerifiesEachWorkerKeyAgainstThePin(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys := workerKeysOf(t, key)

	t.Run("a matching pin lets the open continue", func(t *testing.T) {
		service := &pinnedKeysChannelService{keys: keys, openCalled: make(chan struct{}, 1)}
		server := channelServiceServer(t, service)
		pin := &recordingKeyPin{}

		_, err := OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
			LifetimeContext: context.Background(),
			KeyPin:          pin,
		})
		require.Error(t, err, "the fake refuses OpenChannel")
		workerID, p521, mlkem, slhdsa := pin.resolved()
		assert.Equal(t, "worker-1", workerID)
		assert.Equal(t, keys.GetP521(), p521)
		assert.Equal(t, keys.GetMlkem(), mlkem)
		assert.Equal(t, keys.GetSlhdsa(), slhdsa)
		assert.False(t, pin.wasCommitted(),
			"the commit waits for a passed Ping, and this open stops before one")
		select {
		case <-service.openCalled:
		default:
			t.Fatal("a pin that matches must let the open reach the hub")
		}
	})

	t.Run("a matching pin commits its publication after a passed Ping", func(t *testing.T) {
		hub, hubURL := startPinFlowHub(t)
		pin := &recordingKeyPin{}
		results := startOpenChannel(testutil.DeadlineContext(t), testutil.DeadlineContext(t), hubURL, pin)

		hub.awaitRelay(t)
		correlationID, request := hub.readRequest(t)
		require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
		assert.False(t, pin.wasCommitted(), "the commit runs only after the Ping proves the session")
		assert.False(t, pin.wasPublished())
		hub.answerPing(t, correlationID)

		got := awaitOpen(t, results)
		require.NoError(t, got.err)
		require.NotNil(t, got.ch)
		t.Cleanup(got.ch.Close)
		assert.True(t, pin.wasCommitted())
		assert.True(t, pin.wasPublished())
		assert.Empty(t, hub.closedChannelID(), "a handed-out channel rolls nothing back")
	})

	t.Run("a mismatch aborts before the hub opens a channel", func(t *testing.T) {
		service := &pinnedKeysChannelService{keys: keys, openCalled: make(chan struct{}, 1)}
		server := channelServiceServer(t, service)

		_, err := OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
			LifetimeContext: context.Background(),
			KeyPin:          &recordingKeyPin{err: errors.New("key mismatch")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "worker key pin: key mismatch")
		select {
		case <-service.openCalled:
			t.Fatal("a mismatched pin must stop the open before the hub registers a channel")
		default:
		}
	})

	t.Run("a handshake failure resolves eagerly but never commits", func(t *testing.T) {
		service := &rollbackChannelService{keys: keys}
		server := channelServiceServer(t, service)
		path := filepath.Join(t.TempDir(), "pins.json")
		pins, err := tofupins.Open(tofupins.Options{Path: path, FileMode: 0o600})
		require.NoError(t, err)

		ch, err := OpenChannel(t.Context(), server.URL, "worker-1", &OpenChannelOptions{
			LifetimeContext: t.Context(),
			KeyPin:          pins,
		})
		require.ErrorContains(t, err, "handshake2")
		assert.Nil(t, ch)
		assert.NoFileExists(t, path)
		service.mu.Lock()
		defer service.mu.Unlock()
		assert.Equal(t, "registered-channel", service.closedChannel)
	})

	t.Run("a Ping failure records no pin", func(t *testing.T) {
		hub, hubURL := startPinFlowHub(t)
		pin := &recordingKeyPin{}
		results := startOpenChannel(testutil.DeadlineContext(t), testutil.DeadlineContext(t), hubURL, pin)

		hub.awaitRelay(t)
		correlationID, request := hub.readRequest(t)
		require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
		assert.False(t, pin.wasCommitted(), "the commit runs only after the Ping proves the session")
		hub.refusePing(t, correlationID)

		got := awaitOpen(t, results)
		require.Error(t, got.err)
		assert.Nil(t, got.ch)
		assert.Contains(t, got.err.Error(), "verify channel session")
		assert.False(t, pin.wasCommitted(), "a Ping failure must never commit the pin")
		assert.False(t, pin.wasPublished())
		assert.Equal(t, pinHubChannelID, hub.closedChannelID(),
			"the failed open still rolls the registration back")
	})
}

func TestOpenChannelRejectsUnsupportedModeBeforeThePin(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys := workerKeysOf(t, key)
	for _, mode := range []leapmuxv1.EncryptionMode{0, 100} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			service := &pinnedKeysChannelService{keys: keys, mode: &mode, openCalled: make(chan struct{}, 1)}
			server := channelServiceServer(t, service)
			pin := &recordingKeyPin{}
			_, err := OpenChannel(t.Context(), server.URL, "worker-1", &OpenChannelOptions{LifetimeContext: t.Context(), KeyPin: pin})
			assert.ErrorContains(t, err, "encryption mode")
			workerID, _, _, _ := pin.resolved()
			assert.Empty(t, workerID)
			assert.Zero(t, len(service.openCalled), "unsupported mode must stop before channel registration")
		})
	}
}

// The hub's key set is checked before any pin decision. A set that is absent,
// partial, wrongly sized, or off-curve refuses the open: the pin store never
// compares it or records it as a first-contact pin, and the Hub registers no
// channel. A pin store is optional, so the check must not depend on one.
func TestOpenChannelRefusesAnIncompleteKeySetBeforeThePin(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	valid := workerKeysOf(t, key)
	cases := map[string]struct {
		keys    *leapmuxv1.WorkerPublicKeys
		wantErr string
	}{
		"absent keys":  {keys: nil, wantErr: "the worker public keys are missing"},
		"an empty set": {keys: &leapmuxv1.WorkerPublicKeys{}, wantErr: "worker P-521 public key is 0 bytes"},
		"a short p521 key": {
			keys:    &leapmuxv1.WorkerPublicKeys{P521: valid.GetP521()[1:], Mlkem: valid.GetMlkem(), Slhdsa: valid.GetSlhdsa()},
			wantErr: "worker P-521 public key is 132 bytes",
		},
		"a bad p521 prefix": {
			keys:    &leapmuxv1.WorkerPublicKeys{P521: make([]byte, contracts.P521PublicKeySize), Mlkem: valid.GetMlkem(), Slhdsa: valid.GetSlhdsa()},
			wantErr: "P-521 public key must start with the uncompressed SEC 1 prefix",
		},
		"an off-curve p521 key": {
			keys: func() *leapmuxv1.WorkerPublicKeys {
				point := make([]byte, contracts.P521PublicKeySize)
				point[0] = 0x04
				return &leapmuxv1.WorkerPublicKeys{P521: point, Mlkem: valid.GetMlkem(), Slhdsa: valid.GetSlhdsa()}
			}(),
			wantErr: "invalid P-521 public key",
		},
		"no mlkem key": {
			keys:    &leapmuxv1.WorkerPublicKeys{P521: valid.GetP521(), Slhdsa: valid.GetSlhdsa()},
			wantErr: "worker mlkem public key is 0 bytes",
		},
		"a long slhdsa key": {
			keys:    &leapmuxv1.WorkerPublicKeys{P521: valid.GetP521(), Mlkem: valid.GetMlkem(), Slhdsa: append(append([]byte(nil), valid.GetSlhdsa()...), 0)},
			wantErr: "worker slhdsa public key is 65 bytes",
		},
	}
	for name, tc := range cases {
		for _, withPin := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, pin store %t", name, withPin), func(t *testing.T) {
				service := &pinnedKeysChannelService{keys: tc.keys, openCalled: make(chan struct{}, 1)}
				server := channelServiceServer(t, service)
				opts := &OpenChannelOptions{LifetimeContext: context.Background()}
				pin := &recordingKeyPin{}
				if withPin {
					opts.KeyPin = pin
				}

				_, err := OpenChannel(context.Background(), server.URL, "worker-1", opts)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				workerID, _, _, _ := pin.resolved()
				assert.Empty(t, workerID, "the pin store must never see an incomplete key set")
				select {
				case <-service.openCalled:
					t.Fatal("an incomplete key set must stop the open before the hub registers a channel")
				default:
				}
			})
		}
	}
}

const (
	pinHubWorkerID  = "worker-1"
	pinHubChannelID = "pin-hub-channel"
)

// pinFlowHub is a fake Hub that completes a real signed hybrid Noise handshake and
// relays the channel WebSocket, so an open runs through its Ping and its pin
// commit. The test drives the peer end of the relay itself with readRequest and
// writeMessage.
type pinFlowHub struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler

	key  *noiseutil.CompositeKeypair
	keys *leapmuxv1.WorkerPublicKeys

	mu            sync.Mutex
	closedChannel string
	peerSession   *noiseutil.Session
	peerWS        *websocket.Conn

	wsAccepted chan struct{}
}

// startPinFlowHub serves a pinFlowHub over Connect and its channel relay route,
// and returns the hub with its URL.
func startPinFlowHub(t *testing.T) (*pinFlowHub, string) {
	t.Helper()
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	hub := &pinFlowHub{
		key:        key,
		keys:       workerKeysOf(t, key),
		wsAccepted: make(chan struct{}),
	}
	done := make(chan struct{})
	mux := channelServiceMux(hub)
	mux.HandleFunc(contracts.WSRouteChannel, func(w http.ResponseWriter, r *http.Request) {
		hub.serveRelay(w, r, done)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		// Release the parked relay handler before the server waits on it.
		close(done)
		hub.mu.Lock()
		peer := hub.peerWS
		hub.mu.Unlock()
		if peer != nil {
			_ = peer.CloseNow()
		}
		server.Close()
	})
	return hub, server.URL
}

func (h *pinFlowHub) GetWorkerHandshakeParams(context.Context, *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           h.keys,
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
	}, nil
}

func (h *pinFlowHub) OpenChannel(_ context.Context, req *leapmuxv1.OpenChannelRequest) (*leapmuxv1.OpenChannelResponse, error) {
	msg2, session, err := noiseutil.ResponderHandshake(h.key, pinHubWorkerID, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, req.GetHandshakePayload())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	h.mu.Lock()
	h.peerSession = session
	h.mu.Unlock()
	return &leapmuxv1.OpenChannelResponse{
		ChannelId:        pinHubChannelID,
		HandshakePayload: msg2,
		UserId:           "authenticated-user",
		MaxMessageSize:   uint64(contracts.MaxMessageSize),
	}, nil
}

func (h *pinFlowHub) CloseChannel(_ context.Context, req *leapmuxv1.CloseChannelRequest) (*leapmuxv1.CloseChannelResponse, error) {
	h.mu.Lock()
	h.closedChannel = req.GetChannelId()
	h.mu.Unlock()
	return &leapmuxv1.CloseChannelResponse{}, nil
}

// serveRelay accepts the open's channel WebSocket and holds it until the test
// ends. The test itself reads and writes the peer end.
func (h *pinFlowHub) serveRelay(w http.ResponseWriter, r *http.Request, done <-chan struct{}) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{contracts.WSSubprotocolChannelRelay},
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(channelwire.WSReadLimit)
	h.mu.Lock()
	h.peerWS = conn
	h.mu.Unlock()
	close(h.wsAccepted)
	<-done
}

// awaitRelay waits for the open's channel WebSocket to reach the relay.
func (h *pinFlowHub) awaitRelay(t *testing.T) {
	t.Helper()
	select {
	case <-h.wsAccepted:
	case <-time.After(eventWaitLimit):
		t.Fatal("the open never reached the channel relay")
	}
}

// closedChannelID reports the channel id the hub's rollback close carried, if
// any.
func (h *pinFlowHub) closedChannelID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closedChannel
}

// readRequest reads the next inner RPC request off the relay and returns its
// correlation id.
func (h *pinFlowHub) readRequest(t *testing.T) (uint64, *leapmuxv1.InnerRpcRequest) {
	t.Helper()
	h.mu.Lock()
	session, ws := h.peerSession, h.peerWS
	h.mu.Unlock()
	require.NotNil(t, session, "the relay must hold the responder session")
	return readPeerRequest(t, session, ws)
}

// writeMessage sends one inner message to the open's client on correlationID.
func (h *pinFlowHub) writeMessage(t *testing.T, correlationID uint64, envelope *leapmuxv1.InnerMessage) {
	t.Helper()
	h.mu.Lock()
	session, ws := h.peerSession, h.peerWS
	h.mu.Unlock()
	plaintext, err := proto.Marshal(envelope)
	require.NoError(t, err)
	frame, err := channelwire.SealChannelMessage(session, pinHubChannelID, correlationID, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, plaintext)
	require.NoError(t, err)
	require.NoError(t, channelwire.WriteChannelMessage(testutil.DeadlineContext(t), ws, frame))
}

// answerPing completes the open's session verification.
func (h *pinFlowHub) answerPing(t *testing.T, correlationID uint64) {
	t.Helper()
	h.writeMessage(t, correlationID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{Response: channelwire.NewPayloadResponse(nil)},
	})
}

// refusePing fails the open's session verification in band.
func (h *pinFlowHub) refusePing(t *testing.T, correlationID uint64) {
	t.Helper()
	h.writeMessage(t, correlationID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{Response: channelwire.NewErrorResponse(13, "ping refused")},
	})
}

// closePeer closes only the channel WebSocket from the peer side, leaving both
// open contexts alive.
func (h *pinFlowHub) closePeer(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	ws := h.peerWS
	h.mu.Unlock()
	require.NotNil(t, ws)
	_ = ws.CloseNow()
}

// openResult carries what one OpenChannel attempt returned.
type openResult struct {
	ch  *Channel
	err error
}

// startOpenChannel runs OpenChannel against hubURL on its own goroutine, so a
// test can drive the peer end while the open runs.
func startOpenChannel(openCtx, lifetimeCtx context.Context, hubURL string, pin KeyPinStore) <-chan openResult {
	results := make(chan openResult, 1)
	go func() {
		ch, err := OpenChannel(openCtx, hubURL, pinHubWorkerID, &OpenChannelOptions{
			LifetimeContext: lifetimeCtx,
			KeyPin:          pin,
		})
		results <- openResult{ch: ch, err: err}
	}()
	return results
}

// awaitOpen waits for a startOpenChannel attempt within the event budget.
func awaitOpen(t *testing.T, results <-chan openResult) openResult {
	t.Helper()
	select {
	case got := <-results:
		return got
	case <-time.After(eventWaitLimit):
		t.Fatal("OpenChannel never returned")
		return openResult{}
	}
}

// awaitSignal waits for a pin sync point the open must reach within the event
// budget.
func awaitSignal(t *testing.T, reached <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(eventWaitLimit):
		t.Fatalf("%s never happened", what)
	}
}

// Pin publication is an independent outcome of the open. The commit runs only
// after a passed Ping. A failed commit refuses the open. Cancellation that
// prevents handout preserves an already published pin.
func TestOpenChannelPinPublicationIsIndependentOfHandout(t *testing.T) {
	t.Run("a commit failure refuses the channel", func(t *testing.T) {
		hub, hubURL := startPinFlowHub(t)
		pin := &recordingKeyPin{commitErr: errors.New("pin store unavailable")}
		results := startOpenChannel(testutil.DeadlineContext(t), testutil.DeadlineContext(t), hubURL, pin)

		hub.awaitRelay(t)
		correlationID, request := hub.readRequest(t)
		require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
		hub.answerPing(t, correlationID)

		got := awaitOpen(t, results)
		require.Error(t, got.err, "a commit failure refuses the channel")
		assert.Nil(t, got.ch, "no channel is handed out on commit failure")
		assert.True(t, pin.wasCommitted())
		assert.False(t, pin.wasPublished(), "the failed commit persisted nothing")
		assert.NotEmpty(t, hub.closedChannelID(), "the channel registration is rolled back")
	})

	t.Run("cancellation before the write persists no pin", func(t *testing.T) {
		for name, cancelCase := range map[string]func(cancelOpen, cancelLifetime context.CancelFunc){
			"the open context":     func(cancelOpen, _ context.CancelFunc) { cancelOpen() },
			"the lifetime context": func(_ context.CancelFunc, cancelLifetime context.CancelFunc) { cancelLifetime() },
			"both contexts":        func(cancelOpen, cancelLifetime context.CancelFunc) { cancelOpen(); cancelLifetime() },
		} {
			t.Run(name, func(t *testing.T) {
				hub, hubURL := startPinFlowHub(t)
				pin := &recordingKeyPin{
					commitStarted: make(chan struct{}),
					beforeWrite:   make(chan struct{}),
				}
				openCtx, cancelOpen := context.WithCancel(testutil.DeadlineContext(t))
				defer cancelOpen()
				lifetimeCtx, cancelLifetime := context.WithCancel(testutil.DeadlineContext(t))
				defer cancelLifetime()
				results := startOpenChannel(openCtx, lifetimeCtx, hubURL, pin)

				hub.awaitRelay(t)
				correlationID, request := hub.readRequest(t)
				require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
				hub.answerPing(t, correlationID)
				awaitSignal(t, pin.commitStarted, "the pin commit")
				cancelCase(cancelOpen, cancelLifetime)

				got := awaitOpen(t, results)
				require.Error(t, got.err)
				assert.Nil(t, got.ch)
				assert.ErrorIs(t, got.err, context.Canceled)
				assert.False(t, pin.wasPublished(),
					"cancellation that lands before the write persists nothing")
				assert.Equal(t, pinHubChannelID, hub.closedChannelID(),
					"the aborted open rolls the registration back")
			})
		}
	})

	t.Run("cancellation after the write leaves the published pin", func(t *testing.T) {
		hub, hubURL := startPinFlowHub(t)
		pin := &recordingKeyPin{
			publishedNow: make(chan struct{}),
			afterWrite:   make(chan struct{}),
		}
		openCtx, cancelOpen := context.WithCancel(testutil.DeadlineContext(t))
		defer cancelOpen()
		lifetimeCtx, cancelLifetime := context.WithCancel(testutil.DeadlineContext(t))
		defer cancelLifetime()
		results := startOpenChannel(openCtx, lifetimeCtx, hubURL, pin)

		hub.awaitRelay(t)
		correlationID, request := hub.readRequest(t)
		require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
		hub.answerPing(t, correlationID)
		awaitSignal(t, pin.publishedNow, "the pin publication")
		cancelOpen()
		cancelLifetime()

		got := awaitOpen(t, results)
		require.Error(t, got.err)
		assert.Nil(t, got.ch)
		assert.ErrorIs(t, got.err, context.Canceled)
		assert.True(t, pin.wasPublished(),
			"a published pin survives cancellation that prevents the handout")
		assert.Equal(t, pinHubChannelID, hub.closedChannelID(),
			"the aborted open rolls the registration back")
	})
}

func TestOpenChannelRejectsPinPublicationWhenThePeerClosesBeforeTheWrite(t *testing.T) {
	hub, hubURL := startPinFlowHub(t)
	pin := &recordingKeyPin{
		commitStarted: make(chan struct{}),
		beforeWrite:   make(chan struct{}),
	}
	ctx := testutil.DeadlineContext(t)
	results := startOpenChannel(ctx, ctx, hubURL, pin)

	hub.awaitRelay(t)
	correlationID, request := hub.readRequest(t)
	require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
	hub.answerPing(t, correlationID)
	awaitSignal(t, pin.commitStarted, "the pin commit")
	hub.closePeer(t)

	got := awaitOpen(t, results)
	require.ErrorIs(t, got.err, context.Canceled)
	assert.ErrorContains(t, got.err, "commit worker key pin")
	assert.Nil(t, got.ch)
	assert.False(t, pin.wasPublished())
	assert.NoError(t, ctx.Err(), "only the relay should have closed")
	assert.Equal(t, pinHubChannelID, hub.closedChannelID())
}

type heldRelayClose struct {
	io.ReadWriteCloser
	started  chan struct{}
	release  chan struct{}
	finished chan struct{}
}

func (h *heldRelayClose) Close() error {
	close(h.started)
	<-h.release
	defer close(h.finished)
	return h.ReadWriteCloser.Close()
}

type heldRelayCloseTransport struct {
	started, release, finished chan struct{}
}

func (h heldRelayCloseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	socket, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		_ = response.Body.Close()
		return nil, errors.New("WebSocket upgrade did not return a duplex transport")
	}
	response.Body = &heldRelayClose{ReadWriteCloser: socket, started: h.started, release: h.release, finished: h.finished}
	return response, nil
}

func TestChannelCloseDoneWaitsForTheRelayTransport(t *testing.T) {
	hub, hubURL := startPinFlowHub(t)
	ctx := testutil.DeadlineContext(t)
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseClose := sync.OnceFunc(func() { close(release) })
	defer releaseClose()
	client := &http.Client{Transport: heldRelayCloseTransport{started: started, release: release, finished: finished}}
	results := make(chan openResult, 1)
	go func() {
		channel, err := OpenChannel(ctx, hubURL, pinHubWorkerID, &OpenChannelOptions{
			LifetimeContext:     ctx,
			WebSocketHTTPClient: client,
		})
		results <- openResult{ch: channel, err: err}
	}()
	hub.awaitRelay(t)
	correlationID, _ := hub.readRequest(t)
	hub.answerPing(t, correlationID)
	got := awaitOpen(t, results)
	require.NoError(t, got.err)
	require.NotNil(t, got.ch)

	// A graceful close from the peer makes the WebSocket reader start
	// releasing the transport before the Channel's first Close call.
	hub.mu.Lock()
	peer := hub.peerWS
	hub.mu.Unlock()
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		_ = peer.Close(websocket.StatusNormalClosure, "")
	}()
	awaitSignal(t, started, "the relay transport close")

	closeReturned := make(chan struct{})
	go func() {
		defer close(closeReturned)
		got.ch.Close()
		got.ch.Close()
	}()
	awaitSignal(t, closeReturned, "the Channel.Close calls")
	assert.True(t, got.ch.Closed())
	awaitSignal(t, got.ch.Context().Done(), "channel cancellation")
	select {
	case <-got.ch.CloseDone():
		t.Error("CloseDone signaled before the WebSocket transport closed")
	default:
	}

	releaseClose()
	awaitSignal(t, got.ch.CloseDone(), "channel close completion")
	select {
	case <-finished:
	default:
		t.Error("channel close completion preceded release of the WebSocket transport")
	}
	awaitSignal(t, peerDone, "the peer close")
}

// A pin the commit already published stands even when the channel dies before
// the handout: the open fails and rolls its registration back, but it never
// discards the pin. The peer closes only the channel; both open contexts stay
// alive.
func TestOpenChannelKeepsAPublishedPinWhenThePeerClosesTheChannel(t *testing.T) {
	hub, hubURL := startPinFlowHub(t)
	pin := &recordingKeyPin{
		publishedNow: make(chan struct{}),
		afterWrite:   make(chan struct{}),
	}
	results := startOpenChannel(testutil.DeadlineContext(t), testutil.DeadlineContext(t), hubURL, pin)

	hub.awaitRelay(t)
	correlationID, request := hub.readRequest(t)
	require.Equal(t, leapmuxv1connect.WorkerSystemServicePingProcedure, request.GetMethod())
	hub.answerPing(t, correlationID)
	awaitSignal(t, pin.publishedNow, "the pin publication")
	hub.closePeer(t)

	got := awaitOpen(t, results)
	require.Error(t, got.err)
	assert.Nil(t, got.ch)
	assert.Contains(t, got.err.Error(), "channel closed before handout")
	assert.True(t, pin.wasPublished(), "a pin the commit published is not discarded")
	assert.Equal(t, pinHubChannelID, hub.closedChannelID(),
		"the failed open rolls the registration back")
}

func TestOpenChannelRollsBackRegisteredChannelAfterHandshakeFailure(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	service := &rollbackChannelService{keys: workerKeysOf(t, key)}
	// Connect v2 registers on a server instead of returning a mount
	// path; the generated procedure constants are what Mount serves.
	require.NotEmpty(t, leapmuxv1connect.ChannelServiceGetWorkerHandshakeParamsProcedure)
	server := channelServiceServer(t, service)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
		BearerToken:     "delegation-token",
	})
	require.ErrorContains(t, err, "handshake2")

	service.mu.Lock()
	defer service.mu.Unlock()
	assert.Equal(t, "registered-channel", service.closedChannel)
	assert.Equal(t, "Bearer delegation-token", service.closeAuth)
}

// EVERY Hub call an open makes must carry the caller's credential.
//
// The open touches the Hub four times -- handshake params, open, the /ws/channel
// upgrade, and the rollback close -- and each used to spell the header by hand. An
// omission does not fail at the call site: the request authenticates as nobody and
// comes back as a permission error from the Hub, which reads like an authorization
// bug rather than a missing header. This pins the three connect calls (the WS
// upgrade is covered by the integration test, which dials a real relay).
func TestOpenChannelSendsBearerOnEveryHubCall(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	service := &rollbackChannelService{keys: workerKeysOf(t, key)}
	server := channelServiceServer(t, service)

	// Fails at handshake2 (the fake returns a bogus payload), which is AFTER all
	// three connect calls have been made -- including the rollback close.
	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
		BearerToken:     "delegation-token",
	})
	require.ErrorContains(t, err, "handshake2")

	service.mu.Lock()
	defer service.mu.Unlock()
	assert.Equal(t, "Bearer delegation-token", service.paramsAuth,
		"GetWorkerHandshakeParams must carry the credential")
	assert.Equal(t, "Bearer delegation-token", service.openAuth,
		"OpenChannel must carry the credential")
	assert.Equal(t, "Bearer delegation-token", service.closeAuth,
		"the rollback CloseChannel must carry the credential")
}

// A caller that declares who it expects to be must not get a channel the Hub
// authenticated as someone else.
//
// The Hub's answer is authoritative and this never overrides it -- the open FAILS
// instead. What it catches is a silent disagreement: a caller that pools channels
// by identity (crossworker.Client keys on {worker, user, workspace}) would otherwise
// cache a channel authenticated as X under the key for Y, and every later call on it
// would run as X with nothing in the stack able to notice. The fake below
// authenticates every open as "authenticated-user".
func TestOpenChannelRejectsIdentityMismatch(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	service := &rollbackChannelService{keys: workerKeysOf(t, key)}
	server := channelServiceServer(t, service)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
		ExpectedUserID:  "someone-else",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "authenticated this channel as",
		"a channel the Hub authenticated as another user must not be handed out")

	// The registered channel is rolled back rather than stranded on the Worker.
	service.mu.Lock()
	defer service.mu.Unlock()
	assert.Equal(t, "registered-channel", service.closedChannel,
		"an open refused on identity must still roll back the Hub-registered channel")
}

// The matching case must proceed -- and the channel must report the Hub's identity,
// so a caller can reconcile against what the channel IS rather than what it asked
// for. (The open still fails at handshake2 against this fake; reaching that proves
// the identity check passed.)
func TestOpenChannelAcceptsMatchingExpectedUserID(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	service := &rollbackChannelService{keys: workerKeysOf(t, key)}
	server := channelServiceServer(t, service)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
		ExpectedUserID:  "authenticated-user",
	})
	require.ErrorContains(t, err, "handshake2",
		"a matching identity must pass the check and proceed to the handshake")
}

func TestOpenChannelRejectsMissingMaxMessageSize(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	service := &rollbackChannelService{keys: workerKeysOf(t, key), omitMaxMessageSize: true}
	server := channelServiceServer(t, service)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
	})
	require.ErrorContains(t, err, "no max_message_size")

	service.mu.Lock()
	defer service.mu.Unlock()
	assert.Equal(t, "registered-channel", service.closedChannel,
		"an open refused for a missing max_message_size must still roll back")
}

func TestOpenChannelRejectsOutOfBoundsMaxMessageSize(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	stub := &maxMessageSizeStub{
		rollbackChannelService: rollbackChannelService{keys: workerKeysOf(t, key)},
		size:                   1,
	}
	server := channelServiceServer(t, stub)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
	})
	require.ErrorContains(t, err, "max_message_size")
	require.NotContains(t, err.Error(), "handshake2")
}

func TestOpenChannelRejectsAboveCeilingMaxMessageSize(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	stub := &maxMessageSizeStub{
		rollbackChannelService: rollbackChannelService{keys: workerKeysOf(t, key)},
		size:                   uint64(contracts.MaxConfigurableMessageSize + 1),
	}
	server := channelServiceServer(t, stub)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
	})
	require.ErrorContains(t, err, "max_message_size")
	require.NotContains(t, err.Error(), "handshake2")
}

func TestOpenChannelAcceptsNonDefaultNegotiatedMaxMessageSize(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	stub := &maxMessageSizeStub{
		rollbackChannelService: rollbackChannelService{keys: workerKeysOf(t, key)},
		size:                   2 << 20,
	}
	server := channelServiceServer(t, stub)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
	})
	// Stub handshake payload cannot finish Noise; reaching handshake2 means
	// the negotiated size cleared the open-time bounds gate.
	require.ErrorContains(t, err, "handshake2")
	require.NotContains(t, err.Error(), "max_message_size")
}

type maxMessageSizeStub struct {
	rollbackChannelService
	size uint64
}

func (s *maxMessageSizeStub) OpenChannel(
	ctx context.Context,
	req *leapmuxv1.OpenChannelRequest,
) (*leapmuxv1.OpenChannelResponse, error) {
	resp, err := s.rollbackChannelService.OpenChannel(ctx, req)
	if err != nil {
		return nil, err
	}
	resp.MaxMessageSize = s.size
	return resp, nil
}

// A client with no credential must send no Authorization header at all, rather than
// an empty or malformed one -- solo/local callers are unauthenticated by design.
func TestOpenChannelOmitsAuthHeaderWithoutBearer(t *testing.T) {
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	service := &rollbackChannelService{keys: workerKeysOf(t, key)}
	server := channelServiceServer(t, service)

	_, err = OpenChannel(context.Background(), server.URL, "worker-1", &OpenChannelOptions{
		LifetimeContext: context.Background(),
	})
	require.ErrorContains(t, err, "handshake2")

	service.mu.Lock()
	defer service.mu.Unlock()
	assert.Empty(t, service.paramsAuth, "no bearer must mean no Authorization header")
	assert.Empty(t, service.openAuth, "no bearer must mean no Authorization header")
	assert.Empty(t, service.closeAuth, "no bearer must mean no Authorization header")
}

func TestOpenChannelRequiresExplicitLifetime(t *testing.T) {
	_, err := OpenChannel(context.Background(), "http://hub.invalid", "worker-1", nil)
	assert.ErrorContains(t, err, "lifetime context is required")
}

func TestDialTunnelRejectsNilChannel(t *testing.T) {
	require.NotPanics(t, func() {
		_, err := DialTunnel(nil, "example.test", 443)
		assert.ErrorContains(t, err, "channel is required")
	})
}

// A browser egress dial reaches the exported entry with options directly, so
// that entry refuses a missing context or channel as the plain one does,
// before it sends anything.
func TestDialTunnelContextWithOptionsRejectsAMissingContextOrChannel(t *testing.T) {
	opts := DialOptions{BrowserEgress: &leapmuxv1.BrowserTunnelEgress{}}
	require.NotPanics(t, func() {
		//nolint:staticcheck // SA1012: the nil context is the input under test.
		conn, err := DialTunnelContextWithOptions(nil, &Channel{}, "example.test", 443, opts)
		assert.ErrorContains(t, err, "operation context is required")
		assert.Nil(t, conn)
	})
	require.NotPanics(t, func() {
		conn, err := DialTunnelContextWithOptions(context.Background(), nil, "example.test", 443, opts)
		assert.ErrorContains(t, err, "channel is required")
		assert.Nil(t, conn)
	})
}

type canceledOpenChannel struct {
	ctx           context.Context
	cancel        context.CancelFunc
	closeRequests chan string
}

func (c *canceledOpenChannel) Context() context.Context { return c.ctx }
func (*canceledOpenChannel) UnregisterStream(uint64)    {}
func (c *canceledOpenChannel) SendRPCNoWait(
	_ context.Context,
	method string,
	payload []byte,
	handlers RPCHandlers,
) (uint64, error) {
	if method != leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure {
		var request leapmuxv1.CloseTunnelConnRequest
		if err := proto.Unmarshal(payload, &request); err != nil {
			return 0, err
		}
		c.closeRequests <- request.GetConnId()
		return 2, nil
	}
	var request leapmuxv1.OpenTunnelConnRequest
	if err := proto.Unmarshal(payload, &request); err != nil {
		return 0, err
	}
	openedPayload, err := proto.Marshal(&leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{}},
	})
	if err != nil {
		return 0, err
	}
	handlers.Stream(&leapmuxv1.InnerStreamMessage{Payload: openedPayload})
	c.cancel()
	return 1, nil
}

func TestDialTunnelDoesNotReturnConnectionAfterOperationCancellation(t *testing.T) {
	for range 32 {
		operationCtx, cancelOperation := context.WithCancel(context.Background())
		channelCtx, cancelChannel := context.WithCancel(context.Background())
		channel := &canceledOpenChannel{
			ctx:           channelCtx,
			cancel:        cancelOperation,
			closeRequests: make(chan string, 1),
		}

		conn, err := dialTunnelContext(operationCtx, channel, "example.test", 443, DialOptions{})
		if conn != nil {
			_ = conn.Close()
		}
		cancelChannel()
		assert.Nil(t, conn)
		assert.ErrorIs(t, err, context.Canceled)
		select {
		case connID := <-channel.closeRequests:
			assert.NotEmpty(t, connID)
		case <-time.After(time.Second):
			t.Fatal("canceled open did not issue a remote close")
		}
	}
}

type recordingChannel struct {
	ctx  context.Context
	mu   sync.Mutex
	sent []*leapmuxv1.SendTunnelDataRequest
}

func (c *recordingChannel) Context() context.Context { return c.ctx }
func (*recordingChannel) UnregisterStream(uint64)    {}
func (c *recordingChannel) SendRPCNoWait(_ context.Context, method string, payload []byte, _ RPCHandlers) (uint64, error) {
	if method == leapmuxv1connect.WorkerTunnelServiceSendTunnelDataProcedure {
		var r leapmuxv1.SendTunnelDataRequest
		if err := proto.Unmarshal(payload, &r); err != nil {
			return 0, err
		}
		c.mu.Lock()
		c.sent = append(c.sent, &r)
		c.mu.Unlock()
	}
	return 1, nil
}

// CloseWrite must forward a single half-close signal (SendTunnelData with
// CloseWrite=true and no data) so the desktop port-forward/SOCKS5 copy can
// propagate a client's write-half-close to the worker's target; repeated calls
// are no-ops, matching *net.TCPConn.CloseWrite.
func TestConnCloseWriteSendsHalfCloseFlag(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	require.NoError(t, tc.CloseWrite())
	require.NoError(t, tc.CloseWrite(), "CloseWrite must be idempotent")

	ch.mu.Lock()
	defer ch.mu.Unlock()
	require.Len(t, ch.sent, 1, "CloseWrite must send exactly one half-close frame")
	assert.True(t, ch.sent[0].GetCloseWrite(), "the frame must carry the close_write flag")
	assert.Equal(t, "conn-1", ch.sent[0].GetConnId())
	assert.Empty(t, ch.sent[0].GetData(), "a half-close frame carries no data")
}

// net.Conn.Write accepts a buffer of ANY size, so Write must split a large one
// across frames rather than hand the whole buffer to a single SendTunnelData.
// Framing the caller's buffer verbatim made the in-flight byte ceiling a property
// of the caller (fine for today's 32 KiB io.Copy, but a bufio.Writer or
// bytes.Buffer.WriteTo passes megabytes in one call), pinning up to
// tunnelflow.WriteWindowFrames * DefaultMaxReassembledMessageSize on the worker -- and a buffer
// past the channel's inner-message limit failed outright instead of chunking.
func TestConnWriteSplitsLargeBufferIntoWindowedChunks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	// Larger than one chunk and not a multiple of it, so the ragged tail is covered.
	payload := make([]byte, tunnelflow.MaxChunkBytes*2+7)
	for i := range payload {
		payload[i] = byte(i)
	}

	n, err := tc.Write(payload)
	require.NoError(t, err, "a large Write must chunk, not fail")
	require.Equal(t, len(payload), n, "Write reports every byte it accepted")

	ch.mu.Lock()
	defer ch.mu.Unlock()
	require.Len(t, ch.sent, 3, "the buffer splits into ceil(len/tunnelflow.MaxChunkBytes) frames")

	var reassembled []byte
	for i, frame := range ch.sent {
		require.LessOrEqual(t, len(frame.GetData()), tunnelflow.MaxChunkBytes,
			"no frame exceeds the chunk bound the send window is denominated in")
		assert.Equal(t, uint64(i), frame.GetSeq(), "chunks carry contiguous sequences")
		assert.False(t, frame.GetCloseWrite(), "a data chunk is not a half-close")
		reassembled = append(reassembled, frame.GetData()...)
	}
	assert.Equal(t, payload, reassembled, "the chunks reassemble to the original buffer in order")
}

// failThenRecordChannel fails the first n SendTunnelData sends, then records the
// rest -- standing in for a transient send failure (an expired write deadline, a
// momentarily-full send window) that a caller retries.
type failThenRecordChannel struct {
	ctx        context.Context
	mu         sync.Mutex
	failsLeft  int
	sent       []*leapmuxv1.SendTunnelDataRequest
	sendErrMsg string
}

func (c *failThenRecordChannel) Context() context.Context { return c.ctx }
func (*failThenRecordChannel) UnregisterStream(uint64)    {}
func (c *failThenRecordChannel) SendRPCNoWait(_ context.Context, method string, payload []byte, _ RPCHandlers) (uint64, error) {
	if method != leapmuxv1connect.WorkerTunnelServiceSendTunnelDataProcedure {
		return 1, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failsLeft > 0 {
		c.failsLeft--
		return 0, errors.New(c.sendErrMsg)
	}
	var r leapmuxv1.SendTunnelDataRequest
	if err := proto.Unmarshal(payload, &r); err != nil {
		return 0, err
	}
	c.sent = append(c.sent, &r)
	return 1, nil
}

func (c *failThenRecordChannel) frames() []*leapmuxv1.SendTunnelDataRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*leapmuxv1.SendTunnelDataRequest(nil), c.sent...)
}

// A CloseWrite whose send FAILS must report that failure and leave the half-close
// unsent-but-retryable: it must not consume its once-only latch. Latching on
// entry (as a sync.Once does, which marks the once consumed even when its body
// fails) made a retry after a transient failure return nil while no close_write
// frame was ever emitted -- so the target never saw the read-EOF and a
// request/response peer (HTTP/1.0, SSH, `nc -N`) hung forever waiting for a
// response it would never send.
func TestConnCloseWriteRetriesAfterFailedSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &failThenRecordChannel{ctx: ctx, failsLeft: 1, sendErrMsg: "transient send failure"}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	require.Error(t, tc.CloseWrite(), "a failed send must surface to the caller")
	require.Empty(t, ch.frames(), "the failed CloseWrite put no frame on the wire")

	require.NoError(t, tc.CloseWrite(), "a retry after a transient failure must send the half-close")
	frames := ch.frames()
	require.Len(t, frames, 1, "the retry emits exactly one half-close frame")
	assert.True(t, frames[0].GetCloseWrite(), "the retried frame carries the close_write flag")

	require.NoError(t, tc.CloseWrite(), "CloseWrite is idempotent once the frame is on the wire")
	assert.Len(t, ch.frames(), 1, "a successful half-close is never re-sent")
}

// CloseWrite on an already-closed conn returns net.ErrClosed without putting a
// frame on the wire -- the closed-check gates entry before sendFrameLocked would
// acquire a window slot, matching *net.TCPConn.CloseWrite on a closed conn.
func TestConnCloseWriteAfterCloseReturnsErrClosed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)
	close(tc.closed) // simulate Close() without driving a real remote-close RPC

	require.ErrorIs(t, tc.CloseWrite(), net.ErrClosed)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Empty(t, ch.sent, "a closed conn must not send a half-close frame")
}

// seqRecordingChannel is a tunnelRPCChannel fake that fails the first failSends
// SendTunnelData sends (simulating a per-request send failure on a still-alive
// channel) and records every later one, so tests can assert the per-conn write
// sequence the worker observes stays contiguous across a failed send.
type seqRecordingChannel struct {
	ctx       context.Context
	mu        sync.Mutex
	failSends int
	sent      []*leapmuxv1.SendTunnelDataRequest
}

func (c *seqRecordingChannel) Context() context.Context {
	if c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}
func (*seqRecordingChannel) UnregisterStream(uint64) {}
func (c *seqRecordingChannel) SendRPCNoWait(_ context.Context, method string, payload []byte, handlers RPCHandlers) (uint64, error) {
	if method != leapmuxv1connect.WorkerTunnelServiceSendTunnelDataProcedure {
		return 1, nil
	}
	c.mu.Lock()
	if c.failSends > 0 {
		c.failSends--
		c.mu.Unlock()
		return 0, errors.New("simulated send failure")
	}
	var r leapmuxv1.SendTunnelDataRequest
	if err := proto.Unmarshal(payload, &r); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	c.sent = append(c.sent, &r)
	c.mu.Unlock()
	// Simulate the worker's per-write ACK so the client's send-window releases
	// (respCh is buffered, so this never blocks the caller).
	if handlers.Response != nil {
		handlers.Response <- &leapmuxv1.InnerRpcResponse{}
	}
	return 1, nil
}

// windowTestChannel captures each SendTunnelData's ACK channel so a test can
// release send-window slots on demand, exercising the write flow-control gate.
type windowTestChannel struct {
	ctx  context.Context
	mu   sync.Mutex
	acks []chan<- *leapmuxv1.InnerRpcResponse
}

func (c *windowTestChannel) Context() context.Context { return c.ctx }
func (*windowTestChannel) UnregisterStream(uint64)    {}
func (c *windowTestChannel) SendRPCNoWait(_ context.Context, method string, _ []byte, handlers RPCHandlers) (uint64, error) {
	if method == leapmuxv1connect.WorkerTunnelServiceSendTunnelDataProcedure && handlers.Response != nil {
		c.mu.Lock()
		c.acks = append(c.acks, handlers.Response)
		c.mu.Unlock()
	}
	return 1, nil
}

// ackOne delivers the ACK for the oldest outstanding send, freeing one window
// slot. Returns false when nothing is outstanding.
func (c *windowTestChannel) ackOne() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.acks) == 0 {
		return false
	}
	ack := c.acks[0]
	c.acks = c.acks[1:]
	ack <- &leapmuxv1.InnerRpcResponse{}
	return true
}

func (c *windowTestChannel) pendingAcks() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.acks)
}

// nakOne delivers an error ACK for the oldest outstanding send -- the worker's
// NAK when its write to the target failed -- freeing one window slot. Returns
// false when nothing is outstanding.
func (c *windowTestChannel) nakOne(code int32, message string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.acks) == 0 {
		return false
	}
	ack := c.acks[0]
	c.acks = c.acks[1:]
	ack <- channelwire.NewErrorResponse(code, message)
	return true
}

// Write must block once tunnelflow.WriteWindowFrames frames are unacknowledged (end-to-end
// write flow control), and resume as soon as the worker acks one -- so a slow
// target backpressures the client instead of letting the worker buffer without
// bound.
func TestConnWriteBlocksWhenSendWindowFull(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	for range tunnelflow.WriteWindowFrames {
		n, err := tc.Write([]byte("x"))
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	require.Equal(t, tunnelflow.WriteWindowFrames, ch.pendingAcks(), "the full window is outstanding")

	writeDone := make(chan error, 1)
	go func() {
		_, err := tc.Write([]byte("blocked"))
		writeDone <- err
	}()
	select {
	case err := <-writeDone:
		t.Fatalf("Write returned even though the send window was full: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	require.True(t, ch.ackOne(), "one outstanding frame is acked to free a slot")
	select {
	case err := <-writeDone:
		require.NoError(t, err, "Write proceeds once a window slot is freed")
	case <-time.After(time.Second):
		t.Fatal("Write did not resume after a window slot was freed")
	}
}

// A worker NAK for a SendTunnelData frame (its write to the target failed) must
// surface on a subsequent Write and CloseWrite -- the way TCP surfaces EPIPE on
// a later write -- instead of Write reporting success for bytes the worker
// silently drops. The first frame still reaches the wire (its NAK arrives
// asynchronously), so it is the LATER write that fails, matching TCP.
func TestConnWriteSurfacesTargetWriteError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	n, err := tc.Write([]byte("x"))
	require.NoError(t, err, "the frame reaches the wire; the worker NAK arrives asynchronously")
	require.Equal(t, 1, n)
	require.True(t, ch.nakOne(13, "write: broken pipe"), "the worker NAKs the outstanding frame")

	// runAckLoop latches the error on its own goroutine; wait for it, then the
	// next Write / CloseWrite must observe it and fail.
	require.Eventually(t, func() bool { return tc.writeErr.Err() != nil }, time.Second, time.Millisecond,
		"the NAK must latch a terminal write error")

	_, err = tc.Write([]byte("y"))
	require.Error(t, err, "a Write after a NAK must fail instead of silently dropping")
	assert.Contains(t, err.Error(), "broken pipe")

	assert.ErrorContains(t, tc.CloseWrite(), "broken pipe",
		"CloseWrite must surface the broken target rather than send a doomed frame")
}

// A worker NAK for the close_write frame ITSELF (the target's write-half-close
// failed) must latch a terminal write error, exactly as a data-frame NAK does.
// The half-close rides the same send-window + ack path as data (it occupies a
// window slot and registers an ack handler), so the worker's error is surfaced
// on a subsequent write the way TCP surfaces EPIPE rather than being dropped and
// the FIN reported to the caller as delivered.
func TestConnCloseWriteSurfacesTargetCloseError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	require.NoError(t, tc.CloseWrite(), "the half-close frame reaches the wire; the NAK arrives asynchronously")
	require.Equal(t, 1, ch.pendingAcks(),
		"CloseWrite must register an ack handler, so it occupies a send-window slot like data")
	require.True(t, ch.nakOne(13, "close_write: broken pipe"), "the worker NAKs the half-close")

	require.Eventually(t, func() bool { return tc.writeErr.Err() != nil }, time.Second, time.Millisecond,
		"a NAK on the half-close must latch a terminal write error")
	assert.ErrorContains(t, tc.writeErr.Err(), "broken pipe",
		"the latched error must carry the worker's reason, not a generic one")

	// The write half is closed either way, so a subsequent Write fails with
	// net.ErrClosed (what *net.TCPConn returns for a write after CloseWrite)
	// rather than the NAK -- what matters is that it does not silently drop.
	_, err := tc.Write([]byte("y"))
	assert.ErrorIs(t, err, net.ErrClosed,
		"a write after the half-close must fail instead of silently dropping")
}

// Close must unblock a Write parked on a full send window rather than leaking
// the goroutine until the channel dies.
func TestConnWriteWindowUnblocksOnClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)
	for range tunnelflow.WriteWindowFrames {
		_, err := tc.Write([]byte("x"))
		require.NoError(t, err)
	}

	writeDone := make(chan error, 1)
	go func() {
		_, err := tc.Write([]byte("blocked"))
		writeDone <- err
	}()
	select {
	case err := <-writeDone:
		t.Fatalf("Write returned even though the send window was full: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	// Prevent the fixture from attempting a real encrypted close RPC.
	close(tc.closed)
	select {
	case err := <-writeDone:
		require.ErrorIs(t, err, net.ErrClosed)
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock the window-parked Write")
	}
}

// A Write whose send fails while the channel stays alive must NOT advance the
// per-conn write sequence: the worker's exact-turn gate (waitWriteTurn) would
// otherwise wait forever for the never-delivered seq, stranding every later
// write/close for the conn. The next Write reuses the seq, keeping the sequence
// the worker sees contiguous.
func TestConnWriteDoesNotConsumeSeqOnSendFailure(t *testing.T) {
	ch := &seqRecordingChannel{failSends: 1}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	_, err := tc.Write([]byte("dropped"))
	require.Error(t, err, "the simulated send failure must surface to the caller")

	n, err := tc.Write([]byte("delivered"))
	require.NoError(t, err)
	assert.Equal(t, len("delivered"), n)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	require.Len(t, ch.sent, 1, "only the successful write reaches the wire")
	assert.Equal(t, uint64(0), ch.sent[0].GetSeq(),
		"the dropped write must not consume seq 0, so the delivered write reuses it")
	assert.Equal(t, "delivered", string(ch.sent[0].GetData()))
}

// CloseWrite shares Write's per-conn sequence, so after a failed data Write the
// half-close reuses the seq the failed write left unconsumed -- a hole here
// would strand the worker's graceful-close flush too.
func TestConnCloseWriteReusesSeqAfterFailedWrite(t *testing.T) {
	ch := &seqRecordingChannel{failSends: 1}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	_, err := tc.Write([]byte("dropped"))
	require.Error(t, err)

	require.NoError(t, tc.CloseWrite())

	ch.mu.Lock()
	defer ch.mu.Unlock()
	require.Len(t, ch.sent, 1)
	assert.True(t, ch.sent[0].GetCloseWrite(), "the recorded frame is the half-close")
	assert.Equal(t, uint64(0), ch.sent[0].GetSeq(),
		"the half-close reuses the seq the failed write did not consume")
}

// A shared-transport write failure cancels ch.ctx (ch.cancel) before recvLoop's
// deferred Close sets `closed`. Closed() must report the channel dead in that
// window so a pooled/cached caller re-resolves a fresh channel instead of
// dialing through one whose next SendRPCNoWait fails "channel closed".
func TestChannelClosedReflectsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := &Channel{ctx: ctx, cancel: cancel}
	require.False(t, ch.Closed(), "a live channel is not closed")
	cancel()
	assert.True(t, ch.Closed(),
		"a cancelled lifetime context makes the channel unusable, so Closed() must be true")
}

// creditRecordingChannel records the credit carried by each GrantTunnelReadCredit
// the client sends, so a test can assert Read replenishes the worker's read
// window as it drains readBuf.
type creditRecordingChannel struct {
	ctx context.Context
	// blockSend, when non-nil, wedges every send until it is closed -- standing in
	// for a stalled shared send permit or WebSocket write.
	blockSend chan struct{}
	mu        sync.Mutex
	grants    []uint64
}

func (c *creditRecordingChannel) Context() context.Context { return c.ctx }
func (*creditRecordingChannel) UnregisterStream(uint64)    {}
func (c *creditRecordingChannel) SendRPCNoWait(ctx context.Context, method string, payload []byte, _ RPCHandlers) (uint64, error) {
	if c.blockSend != nil {
		select {
		case <-c.blockSend:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if method == leapmuxv1connect.WorkerTunnelServiceGrantTunnelReadCreditProcedure {
		var r leapmuxv1.GrantTunnelReadCreditRequest
		if err := proto.Unmarshal(payload, &r); err == nil {
			c.mu.Lock()
			c.grants = append(c.grants, r.GetCredit())
			c.mu.Unlock()
		}
	}
	return 1, nil
}

func (c *creditRecordingChannel) totalGranted() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var total uint64
	for _, g := range c.grants {
		total += g
	}
	return total
}

// The client must enforce the per-frame chunk bound on INBOUND data itself, not
// trust the worker to have chunked -- the mirror of the worker's own
// TestSendTunnelData_RejectsOversizeFrame.
//
// The worker frames at its 32 KiB read buffer, which is what makes InitialReadWindow
// a BYTE bound (InitialReadWindow * MaxChunkBytes). But that is the SENDER's
// convention. A worker that does not chunk is otherwise capped only by the channel's
// inner-message limit, and readBuf holds ReadBufFrames (256) of them: an
// unchecked client admits over 4 GiB pinned per conn, against a 4 MiB
// design target. The bound has to hold at BOTH receivers or it is not a property of
// the protocol, only of the peer's good manners.
func TestConnRejectsOversizeInboundFrame(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &creditRecordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalTunnelEvent(t, &leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Data{Data: make([]byte, tunnelflow.MaxChunkBytes+1)},
	})})

	buf := make([]byte, 8)
	_, err := tc.Read(buf)
	require.Error(t, err, "an oversize inbound frame must fail the conn, not be buffered")
	assert.Contains(t, err.Error(), "chunk bound")
}

// A frame exactly AT the bound is legitimate and must still be delivered: the check
// is > not >=, so the boundary the worker is allowed to send is not rejected.
func TestConnAcceptsInboundFrameAtChunkBound(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &creditRecordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalTunnelEvent(t, &leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Data{Data: make([]byte, tunnelflow.MaxChunkBytes)},
	})})

	buf := make([]byte, tunnelflow.MaxChunkBytes)
	n, err := tc.Read(buf)
	require.NoError(t, err, "a frame exactly at the chunk bound is legitimate")
	assert.Equal(t, tunnelflow.MaxChunkBytes, n)
}

// Read must replenish the worker's read-send window as it drains readBuf: after
// consuming a full tunnelflow.ReadCreditBatch of frames the client sends one batched
// GrantTunnelReadCredit covering them, so the worker can send more inbound data.
func TestConnReadGrantsReadCreditAsItConsumes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &creditRecordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	for range tunnelflow.ReadCreditBatch {
		tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalTunnelEvent(t, &leapmuxv1.TunnelConnEvent{
			Event: &leapmuxv1.TunnelConnEvent_Data{Data: []byte("x")},
		})})
	}
	assert.Zero(t, ch.totalGranted(), "no credit is granted before frames are consumed")

	buf := make([]byte, 8)
	for range tunnelflow.ReadCreditBatch {
		n, err := tc.Read(buf)
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	// The grant is sent by creditLoop, not inline by Read: Read must never park on
	// the shared send path (see grantReadCredit), so the batch replenishment is
	// observable only asynchronously.
	require.Eventually(t, func() bool { return ch.totalGranted() == uint64(tunnelflow.ReadCreditBatch) },
		2*time.Second, 5*time.Millisecond,
		"consuming a full batch replenishes the worker's read window")
	// Hold past the first grant to prove the batch is sent exactly once rather
	// than once per consumed frame.
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, uint64(tunnelflow.ReadCreditBatch), ch.totalGranted(),
		"consuming a full batch replenishes the worker's read window exactly once")
}

// Read must not block on the shared channel send path: it runs under readMu and,
// by the time credit is accrued, has already copied bytes into the caller's
// buffer. A grant sent inline would park the consumer's read goroutine on the
// channel-wide send permit -- which honours neither the read deadline nor
// Conn.Close -- withholding bytes Read already holds until the whole channel
// tore down. This pins that Read returns promptly even when every credit send is
// wedged.
func TestConnReadDoesNotBlockOnWedgedCreditSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	ch := &creditRecordingChannel{ctx: ctx, blockSend: release}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	for range tunnelflow.ReadCreditBatch {
		tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalTunnelEvent(t, &leapmuxv1.TunnelConnEvent{
			Event: &leapmuxv1.TunnelConnEvent_Data{Data: []byte("x")},
		})})
	}

	buf := make([]byte, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range tunnelflow.ReadCreditBatch {
			if _, err := tc.Read(buf); err != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Read blocked on the wedged credit send instead of returning buffered bytes")
	}
}

// A conn abandoned by a FAILED dial must release its credit goroutine. Such a
// conn is never returned to a caller and so is never Closed -- only unregistered
// -- so tying the release to Close alone leaked one goroutine per failed dial for
// the shared channel's entire lifetime (a channel outlives many dials).
func TestConnFailedDialReleasesCreditLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	// The dial failure paths abandon the conn via unregister, without Close.
	tc.unregister()

	select {
	case <-tc.credit.done():
	case <-time.After(2 * time.Second):
		t.Fatal("an abandoned conn leaked its credit-loop goroutine until the channel died")
	}
}

// alwaysFailSendChannel fails every SendRPCNoWait, so dialTunnelContext exits on
// its open-send failure path -- before tc.reqID is assigned.
type alwaysFailSendChannel struct{ ctx context.Context }

func (c *alwaysFailSendChannel) Context() context.Context { return c.ctx }
func (*alwaysFailSendChannel) UnregisterStream(uint64)    {}
func (*alwaysFailSendChannel) SendRPCNoWait(context.Context, string, []byte, RPCHandlers) (uint64, error) {
	return 0, errors.New("send failed")
}

// A dial whose OPEN SEND fails must also release the credit goroutine newConn
// spawned. This path cannot route through unregister() -- tc.reqID is not
// assigned yet, so it would target reqID 0, an id allocateReqIDLocked never hands
// out -- which is why dialTunnelContext guards every pre-open exit with its own
// deferred release. Each failed dial otherwise parked a goroutine for the shared channel's
// whole lifetime, and a retrying port-forward dials repeatedly.
func TestDialTunnelSendFailureReleasesCreditLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &alwaysFailSendChannel{ctx: ctx}

	settled := func() int {
		runtime.GC()
		return runtime.NumGoroutine()
	}
	// Let any goroutines from earlier tests retire before sampling the baseline.
	time.Sleep(50 * time.Millisecond)
	baseline := settled()

	const dials = 20
	for range dials {
		conn, err := dialTunnelContext(ctx, ch, "example.test", 443, DialOptions{})
		require.Error(t, err, "the dial fails when its open frame cannot be sent")
		require.Nil(t, conn)
	}

	// Each abandoned dial must retire its creditLoop; a leak parks one goroutine
	// per dial for the shared channel's whole lifetime.
	require.Eventually(t, func() bool { return settled() < baseline+dials/2 },
		2*time.Second, 10*time.Millisecond,
		"dials abandoned before their open was sent leaked creditLoop goroutines")
}

// An abandoned dial must also release runAckLoop (started in newConn alongside
// the credit loop). endLife on the failure path is what retires both.
func TestDialTunnelAbandonedReleasesAckLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &alwaysFailSendChannel{ctx: ctx}

	settled := func() int {
		runtime.GC()
		return runtime.NumGoroutine()
	}
	time.Sleep(50 * time.Millisecond)
	baseline := settled()

	const dials = 20
	for range dials {
		conn, err := dialTunnelContext(ctx, ch, "example.test", 443, DialOptions{})
		require.Error(t, err)
		require.Nil(t, conn)
	}

	require.Eventually(t, func() bool { return settled() < baseline+dials/2 },
		2*time.Second, 10*time.Millisecond,
		"dials abandoned before open was sent leaked runAckLoop goroutines")
}

func newReassemblyTestChannel(t *testing.T) *Channel {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
}

// A partial reassembly buffer must not outlive the request that owns it.
// Reassembly state exists only to feed a registered handler, so once the request
// is unregistered (its RPC timed out, its caller gave up, its conn closed) the
// partial can never be completed: leaving it behind pinned up to
// DefaultMaxReassembledMessageSize AND consumed a slot of the incomplete-chunked cap for the
// channel's whole life, so four abandoned partials permanently rejected every
// subsequent chunked message on an otherwise healthy channel.
func TestChannelUnregisterDropsPartialReassembly(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.pending[7] = respCh
	ch.reassembly[7] = &channelwire.ChunkBuffer{Parts: [][]byte{[]byte("partial")}, Total: 7}

	ch.UnregisterPending(7)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.NotContains(t, ch.reassembly, uint64(7),
		"unregistering the last handler drops the partial it could have fed")
}

// A partial must survive while ANY handler for its id is still live: a tunnel
// conn registers both a response and a stream handler under one id, so dropping
// the response handler alone must not discard a stream's in-flight reassembly.
func TestChannelUnregisterKeepsPartialWhileStreamHandlerLives(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.pending[7] = respCh
	ch.streamCbs[7] = newStreamCallback(func(*leapmuxv1.InnerStreamMessage) {}, failOnRejection(t), ch.ctx.Done())
	t.Cleanup(func() { ch.streamCbs[7].stop() })
	ch.reassembly[7] = &channelwire.ChunkBuffer{Parts: [][]byte{[]byte("partial")}, Total: 7}

	ch.UnregisterPending(7)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Contains(t, ch.reassembly, uint64(7),
		"the stream handler can still consume the partial, so it must be kept")
}

// The correlation-id allocator must never hand out 0 (which keeps a zero-valued
// correlation id distinguishable from an allocated one) nor an id whose handler is
// still registered. A bare incrementing counter wraps at 2^32 and then silently
// collides -- clobbering a live tunnel Conn's stream registration and misrouting
// its responses, which the duplicate-response guard cannot even detect. A tunnel
// burns an id per Write, so wrap is reachable on a long-lived transfer.
func TestAllocateReqIDSkipsReservedAndLiveIDs(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	ch.pending[1] = make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.streamCbs[2] = newStreamCallback(func(*leapmuxv1.InnerStreamMessage) {}, failOnRejection(t), ch.ctx.Done())
	t.Cleanup(func() { ch.streamCbs[2].stop() })

	// Poised at the counter's ceiling: the next bare increment would yield 0, then
	// 1, then 2 -- the skipped zero and both live registrations. uint64 makes this
	// unreachable in production (see channel.proto's correlation_id), but the skip
	// must still hold at the boundary rather than depending on never reaching it.
	ch.nextReqID = ^uint64(0)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	first := ch.allocateReqIDLocked()
	assert.NotZero(t, first, "id 0 is never allocated, so a zero correlation id stays distinguishable")
	assert.NotContains(t, []uint64{1, 2}, first, "a live registration is never reused")
	assert.Equal(t, uint64(3), first)

	second := ch.allocateReqIDLocked()
	assert.Equal(t, uint64(4), second, "allocation continues past the skipped ids")

	assert.NotNil(t, ch.pending[1], "the live response handler is untouched")
	assert.NotNil(t, ch.streamCbs[2], "the live stream handler is untouched")
}

// deliverResponse delivers with a non-blocking send, so an unbuffered response
// channel would have its ONLY response silently dropped. The convention was
// documented but unenforced; reject it at the call so a future caller fails
// loudly instead of losing a response.
func TestSendRPCNoWaitRejectsUnbufferedResponseChannel(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	unbuffered := make(chan *leapmuxv1.InnerRpcResponse)

	_, err := ch.SendRPCNoWait(context.Background(), "Method", nil, RPCHandlers{Response: unbuffered})
	require.ErrorContains(t, err, "must be buffered")

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Empty(t, ch.pending, "a rejected call registers no handler")
}

// A rejection must reach a handler, or the stream's consumer waits until its own
// context ends. SendRPCNoWait refuses handlers that lose a rejection before it
// registers anything or sends a byte, and accepts a stream beside a Response
// handler, which takes the rejection.
func TestSendRPCNoWaitChecksThatARejectionHasAHandler(t *testing.T) {
	onMessage := func(*leapmuxv1.InnerStreamMessage) {}
	refused := map[string]struct {
		handlers RPCHandlers
		wantErr  string
	}{
		"a stream with no handler for a rejection": {
			handlers: RPCHandlers{Stream: onMessage},
			wantErr:  "must set StreamRejected",
		},
		"StreamRejected with no stream": {
			handlers: RPCHandlers{StreamRejected: func(error) {}},
			wantErr:  "requires a Stream handler",
		},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			ch := newReassemblyTestChannel(t)

			_, err := ch.SendRPCNoWait(context.Background(), "Method", nil, tc.handlers)
			require.ErrorContains(t, err, tc.wantErr)

			ch.mu.Lock()
			defer ch.mu.Unlock()
			assert.Empty(t, ch.streamCbs, "a refused call registers no stream handler")
			assert.Empty(t, ch.pending, "a refused call registers no response handler")
		})
	}

	t.Run("a stream beside a response handler", func(t *testing.T) {
		ch := newReassemblyTestChannel(t)

		_, err := ch.SendRPCNoWait(context.Background(), "Method", nil, RPCHandlers{
			Response: make(chan *leapmuxv1.InnerRpcResponse, 1),
			Stream:   onMessage,
		})
		require.NoError(t, err)

		ch.mu.Lock()
		defer ch.mu.Unlock()
		assert.Len(t, ch.streamCbs, 1)
		assert.Len(t, ch.pending, 1)
	})
}

// A request with a Response handler takes a rejection there, as an error
// response, and its stream handler sees nothing. That response ends the request,
// so a later rejection of the same id has no reader: the channel drops it
// instead of calling a StreamRejected handler that the request never set.
func TestDeliverRPCErrorPrefersTheResponseHandlerOfAStream(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	const reqID = 7
	responses := make(chan *leapmuxv1.InnerRpcResponse, 1)
	frames := make(chan *leapmuxv1.InnerStreamMessage, 1)
	ch.pending[reqID] = responses
	stream := newStreamCallback(func(msg *leapmuxv1.InnerStreamMessage) { frames <- msg }, nil, ch.ctx.Done())
	ch.streamCbs[reqID] = stream
	t.Cleanup(stream.stop)

	ch.deliverRPCError(reqID, errCodeResourceExhausted, "message too large")
	select {
	case resp := <-responses:
		assert.Equal(t, errCodeResourceExhausted, resp.GetError().GetCode())
		assert.Equal(t, "message too large", resp.GetError().GetMessage())
	default:
		t.Fatal("the rejection must reach the Response handler")
	}

	ch.deliverRPCError(reqID, errCodeResourceExhausted, "message too large again")

	// The stream queue is first in, first out, so anything that the two
	// rejections queued would run before this barrier.
	barrier := &leapmuxv1.InnerStreamMessage{Payload: []byte("barrier")}
	require.True(t, ch.deliverStream(reqID, barrier))
	select {
	case msg := <-frames:
		assert.Same(t, barrier, msg, "no rejection reaches the stream handler as a frame")
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the barrier frame never arrived")
	}
}

// A latchedErr's ZERO VALUE must be a usable, unlatched latch.
//
// Its sibling primitive in this same change (ctxutil.Mutex) documents
// the same property, and for the same reason: a constructor returning the latch by
// value copies a sync.Once into its destination, and a zero value that merely LOOKS
// usable is a landmine -- with an eagerly-created done channel, a Conn field or
// struct literal that forgot the constructor would panic on the first stream error
// (close of a nil channel) and block forever in Read (a nil Done never fires).
func TestLatchedErrZeroValueIsUsable(t *testing.T) {
	var l latchedErr
	require.NoError(t, l.Err(), "an unlatched latch reports no error")
	select {
	case <-l.Done():
		t.Fatal("an unlatched latch must not be done")
	default:
	}

	l.Set(io.EOF)
	select {
	case <-l.Done():
	case <-time.After(time.Second):
		t.Fatal("Set must close Done")
	}
	assert.Equal(t, io.EOF, l.Err())

	// Done must hand back the SAME channel every call, not a fresh one per read.
	assert.Equal(t, l.Done(), l.Done(), "Done must be stable across calls")
}

// First-wins: later Sets are no-ops, so the surfaced cause stays stable when several
// concurrent failures report the same underlying broken target.
func TestLatchedErrKeepsFirstError(t *testing.T) {
	var l latchedErr
	l.Set(io.EOF)
	l.Set(errors.New("a later, different failure"))
	assert.Equal(t, io.EOF, l.Err(), "the first error sticks")
}

func newReadTestConn(t *testing.T) *Conn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	t.Cleanup(cancel)
	return newOpenedConn(ch, "conn-1", "example.test", 1234)
}

func readResultWithin(t *testing.T, tc *Conn, timeout time.Duration) (int, error) {
	t.Helper()
	type result struct {
		n   int
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		buf := make([]byte, 32)
		n, err := tc.Read(buf)
		resultCh <- result{n: n, err: err}
	}()
	select {
	case result := <-resultCh:
		return result.n, result.err
	case <-time.After(timeout):
		return 0, errors.New("read did not complete")
	}
}

func TestConnReadDeadlineInterruptsBlockedRead(t *testing.T) {
	tc := newReadTestConn(t)
	require.NoError(t, tc.SetReadDeadline(time.Now().Add(20*time.Millisecond)))

	n, err := readResultWithin(t, tc, 250*time.Millisecond)
	assert.Zero(t, n)
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
}

func TestConnReadDeadlineUpdateInterruptsExistingRead(t *testing.T) {
	tc := newReadTestConn(t)
	require.NoError(t, tc.SetReadDeadline(time.Now().Add(time.Hour)))

	resultCh := make(chan error, 1)
	go func() {
		_, err := tc.Read(make([]byte, 1))
		resultCh <- err
	}()
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, tc.SetReadDeadline(time.Now().Add(20*time.Millisecond)))
	select {
	case err := <-resultCh:
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	case <-time.After(250 * time.Millisecond):
		t.Fatal("updated read deadline did not interrupt blocked read")
	}
}

func TestConnWriteDeadlineInterruptsSendPermitWait(t *testing.T) {
	tc := newReadTestConn(t)
	channel := tc.ch.(*Channel)
	// Hold the gate's frame permit with a concurrent Send that blocks inside
	// sendChunk, so Write parks on frame-permit acquisition (the same path a
	// contended multi-chunk send leaves other senders waiting on).
	held := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_ = channel.sendGate.Send(context.Background(), channel.ctx, 0, []byte("hold"),
			func([]byte, leapmuxv1.ChannelMessageFlags) error {
				close(held)
				<-release
				return nil
			})
	}()
	select {
	case <-held:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking send never acquired the frame permit")
	}
	t.Cleanup(func() { close(release) })

	require.NoError(t, tc.SetWriteDeadline(time.Now().Add(20*time.Millisecond)))

	// The deadline firing is proven by the ERROR, not by elapsed time: a Write
	// that parked forever would never return one. So the only thing left to
	// guard is a hang, and that is a generous completion timeout rather than a
	// 250ms budget sitting close to the 20ms deadline it is measuring.
	type writeResult struct {
		n   int
		err error
	}
	wrote := make(chan writeResult, 1)
	go func() {
		n, err := tc.Write([]byte("blocked"))
		wrote <- writeResult{n, err}
	}()
	select {
	case got := <-wrote:
		assert.Zero(t, got.n)
		assert.ErrorIs(t, got.err, os.ErrDeadlineExceeded)
	case <-time.After(5 * time.Second):
		t.Fatal("Write parked past its deadline instead of returning ErrDeadlineExceeded")
	}
}

// A write deadline SET AFTER a Write parks on a full send window must wake the
// parked writer -- net.Conn requires a deadline to apply to already-pending I/O.
// conn.go's own comment (~line 133) records that a Write parked on a full send
// window once came to miss a later SetWriteDeadline; TestConnWriteDeadlineInterrupts
// SendPermitWait covers the permit-acquire wait with a PRE-SET deadline, but nothing
// pinned the window-park case, which is the one the deadline watcher exists for.
func TestConnWriteDeadlineSetAfterParkWakesWindowParkedWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)
	fillSendWindow(t, tc, ch)

	done := make(chan error, 1)
	go func() {
		_, err := tc.Write([]byte("blocked"))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Write returned even though the send window was full: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	require.NoError(t, tc.SetWriteDeadline(time.Now().Add(20*time.Millisecond)))
	select {
	case err := <-done:
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded,
			"a deadline set after a Write parked on a full window must wake it")
	case <-time.After(2 * time.Second):
		t.Fatal("a write deadline set after the Write parked never woke it")
	}
}

func TestConnTerminalErrorIsOrderedAndPersistent(t *testing.T) {
	tc := newReadTestConn(t)
	tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalTunnelEvent(t, &leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Data{Data: []byte("before EOF")},
	})})
	tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalTunnelEvent(t, &leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Eof{Eof: &leapmuxv1.TunnelConnEof{}},
	})})

	buf := make([]byte, 32)
	n, err := tc.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "before EOF", string(buf[:n]))

	n, err = readResultWithin(t, tc, 250*time.Millisecond)
	assert.Zero(t, n)
	assert.ErrorIs(t, err, io.EOF)

	n, err = readResultWithin(t, tc, 250*time.Millisecond)
	assert.Zero(t, n)
	assert.ErrorIs(t, err, io.EOF)
}

func TestConnCloseWakesBlockedReadPersistently(t *testing.T) {
	tc := newReadTestConn(t)
	resultCh := make(chan error, 1)
	go func() {
		_, err := tc.Read(make([]byte, 1))
		resultCh <- err
	}()

	// Prevent the unit fixture from attempting a real encrypted close RPC.
	tc.ch.(*Channel).closed.Store(true)
	require.NoError(t, tc.Close())
	assert.ErrorIs(t, <-resultCh, net.ErrClosed)
	_, err := tc.Read(make([]byte, 1))
	assert.ErrorIs(t, err, net.ErrClosed)
}

// newOpenedConn returns a conn in the state dialTunnelContext hands to a
// caller: built by newConn, with the worker's `opened` event already consumed.
// A test that feeds data frames needs it, because data before `opened` is a
// protocol error.
func newOpenedConn(ch tunnelRPCChannel, connID, targetAddr string, targetPort uint32) *Conn {
	tc := newConn(ch, connID, targetAddr, targetPort)
	payload, err := proto.Marshal(&leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{}},
	})
	if err != nil {
		panic(err)
	}
	tc.onStreamMessage(&leapmuxv1.InnerStreamMessage{Payload: payload})
	if err := <-tc.openResult; err != nil {
		panic(err)
	}
	return tc
}

func mustMarshalTunnelEvent(t *testing.T, event *leapmuxv1.TunnelConnEvent) []byte {
	t.Helper()
	payload, err := proto.Marshal(event)
	require.NoError(t, err)
	return payload
}

func TestStreamCallbackPreservesOrderWithoutBlockingDelivery(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	delivered := make(chan string, 2)
	stream := newStreamCallback(func(message *leapmuxv1.InnerStreamMessage) {
		value := string(message.GetPayload())
		if value == "first" {
			close(firstStarted)
			<-releaseFirst
		}
		delivered <- value
	}, failOnRejection(t), make(chan struct{}))
	t.Cleanup(stream.stop)
	stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("first")})
	<-firstStarted

	// "deliver does not block behind the in-flight callback", asserted as a
	// COMPLETION rather than a 50ms budget. The budget measured the same thing
	// only as long as the machine was idle; this fails when deliver actually
	// blocks and is otherwise immune to load, because the timeout is orders of
	// magnitude above the microseconds a non-blocking enqueue takes.
	delivered2 := make(chan struct{})
	go func() {
		defer close(delivered2)
		stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("second")})
	}()
	select {
	case <-delivered2:
	case <-time.After(5 * time.Second):
		t.Fatal("deliver blocked behind the in-flight callback instead of queueing behind it")
	}
	close(releaseFirst)
	assert.Equal(t, "first", <-delivered)
	assert.Equal(t, "second", <-delivered)
}

func TestStreamCallbackAppliesBackpressureWhenQueueFull(t *testing.T) {
	// A full stream queue must block (backpressure) instead of dropping the
	// message or tearing down the channel. The blocked deliver resumes once the
	// consumer drains or the callback is stopped.
	firstStarted := make(chan struct{})
	releaseConsumer := make(chan struct{})
	var once sync.Once
	stream := newStreamCallback(func(message *leapmuxv1.InnerStreamMessage) {
		once.Do(func() { close(firstStarted) })
		<-releaseConsumer
	}, failOnRejection(t), make(chan struct{}))
	t.Cleanup(stream.stop)

	// First message is picked up by the dispatcher and stalls the callback.
	stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("first")})
	<-firstStarted

	// Fill the buffered queue (capacity streamCallbackQueueSize) while the
	// callback is stalled on the first message.
	for i := 0; i < streamCallbackQueueSize; i++ {
		stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("queued")})
	}

	// The next deliver must block: the queue is full and the consumer is stalled.
	overflowDelivered := make(chan struct{})
	go func() {
		stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("overflow")})
		close(overflowDelivered)
	}()
	select {
	case <-overflowDelivered:
		t.Fatal("deliver did not apply backpressure when the queue was full")
	case <-time.After(50 * time.Millisecond):
	}

	// Releasing the consumer drains the queue, which unblocks the overflow deliver.
	close(releaseConsumer)
	select {
	case <-overflowDelivered:
	case <-time.After(time.Second):
		t.Fatal("overflow deliver did not complete after the consumer drained")
	}
}

// A deliver blocked on a saturated consumer must unblock when the owning
// channel's lifetime ends, so a channel-wide cancel (a peer write failure or
// Close) can still wind recvLoop down instead of pinning a "healthy" channel
// forever with leaked goroutines.
func TestStreamCallbackDeliverUnblocksOnChannelDone(t *testing.T) {
	chDone := make(chan struct{})
	releaseConsumer := make(chan struct{})
	stream := newStreamCallback(func(*leapmuxv1.InnerStreamMessage) {
		<-releaseConsumer
	}, failOnRejection(t), chDone)
	t.Cleanup(stream.stop)

	// Stall the dispatcher on the first message, then fill the queue.
	stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("first")})
	for i := 0; i < streamCallbackQueueSize; i++ {
		stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("queued")})
	}

	// The next deliver blocks: the queue is full and the consumer is stalled.
	blockedDeliver := make(chan struct{})
	go func() {
		stream.deliver(&leapmuxv1.InnerStreamMessage{Payload: []byte("overflow")})
		close(blockedDeliver)
	}()
	select {
	case <-blockedDeliver:
		t.Fatal("deliver did not block on the saturated queue")
	case <-time.After(50 * time.Millisecond):
	}

	// Ending the channel's lifetime must unblock the wedged deliver.
	close(chDone)
	select {
	case <-blockedDeliver:
	case <-time.After(time.Second):
		t.Fatal("deliver stayed blocked after the channel's lifetime ended")
	}
	close(releaseConsumer)
}

// deliverRPCError is the per-request error path recvLoop uses for chunked
// cap/oversize violations: it must notify only the registered pending handler
// (so a single oversized message fails its own RPC instead of tearing down
// the shared channel for every in-flight operation) and be a non-blocking
// no-op for a correlation ID with no handler.
func TestDeliverRPCError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}

	t.Run("registered handler receives error", func(t *testing.T) {
		respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
		const reqID = 42
		ch.pending[reqID] = respCh
		t.Cleanup(func() { delete(ch.pending, reqID) })

		ch.deliverRPCError(reqID, errCodeResourceExhausted, "too many incomplete chunked messages")

		select {
		case resp := <-respCh:
			require.NotNil(t, resp.GetError())
			assert.Equal(t, errCodeResourceExhausted, resp.GetError().GetCode())
			assert.Contains(t, resp.GetError().GetMessage(), "too many incomplete")
		case <-time.After(time.Second):
			t.Fatal("registered handler did not receive the error")
		}
	})

	t.Run("unregistered id is a non-blocking no-op", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			ch.deliverRPCError(9999, errCodeResourceExhausted, "no handler")
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("deliverRPCError blocked for an unregistered correlation ID")
		}
	})
}

// deliverResponse must ALWAYS deliver the first (and only legitimate) response
// for a correlation id -- the buffered send never drops it, even for a caller
// that has not drained the channel yet -- while a second response for the same
// id finds no registration (delivery takes-and-deletes) and is dropped rather
// than wedging recvLoop, and the real first response is preserved intact.
func TestDeliverResponseNeverDropsTheFirstResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	const reqID = 3
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.pending[reqID] = respCh

	require.True(t, ch.deliverResponse(reqID, channelwire.NewPayloadResponse([]byte("first"))),
		"a registered pending handler must be reported as delivered")

	ch.mu.Lock()
	_, stillRegistered := ch.pending[reqID]
	ch.mu.Unlock()
	assert.False(t, stillRegistered, "delivery retires the one-shot pending registration")

	// A duplicate response for the same id must not block (the wedge this guards
	// against) and must not evict the real first response the caller is about to
	// read -- there is no registration left to send into.
	done := make(chan struct{})
	go func() {
		assert.False(t, ch.deliverResponse(reqID, channelwire.NewPayloadResponse([]byte("duplicate"))),
			"a second response finds no registration")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("deliverResponse wedged instead of dropping the unregistered duplicate")
	}

	got := <-respCh
	assert.Equal(t, []byte("first"), got.GetPayload(),
		"the first response must be preserved -- never overwritten or dropped by a duplicate")
	select {
	case extra := <-respCh:
		t.Fatalf("a duplicate response was delivered instead of dropped: %v", extra)
	default:
	}
}

// deliverRPCError must reach a request that has only a stream handler -- a
// tunnel Conn, whose OpenTunnelConn is server-streaming -- so its Conn.Read gets
// a final error instead of blocking until the whole channel dies. The error
// reaches StreamRejected as a *channelwire.RPCError, never Stream as a frame:
// the worker refused nothing, and a frame would read as the worker's refusal.
func TestDeliverRPCErrorFallsBackToStreamHandler(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	const reqID = 7
	frames := make(chan *leapmuxv1.InnerStreamMessage, 1)
	rejections := make(chan error, 1)
	stream := newStreamCallback(func(msg *leapmuxv1.InnerStreamMessage) { frames <- msg },
		func(err error) { rejections <- err }, ch.ctx.Done())
	ch.streamCbs[reqID] = stream
	t.Cleanup(stream.stop)

	ch.deliverRPCError(reqID, errCodeResourceExhausted, "message too large")

	select {
	case err := <-rejections:
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, errCodeResourceExhausted, rpcErr.Code)
		assert.Equal(t, "message too large", rpcErr.Message)
	case <-time.After(time.Second):
		t.Fatal("stream-only request never received the final error")
	}
	// The stream queue is first in, first out, so a frame that the rejection
	// produced would arrive before this barrier.
	barrier := &leapmuxv1.InnerStreamMessage{Payload: []byte("barrier")}
	require.True(t, ch.deliverStream(reqID, barrier))
	select {
	case msg := <-frames:
		assert.Same(t, barrier, msg, "the rejection must not reach Stream as a frame")
	case <-time.After(time.Second):
		t.Fatal("the barrier frame never arrived")
	}
}

// routeResponse gives a worker's InnerRpcResponse to the handler that can read
// it. A request with a pending response handler gets the response itself. A
// request with only a stream handler gets an error response as a stream error
// frame, and a non-error response is dropped, because a stream handler cannot
// read a unary payload.
func TestRouteResponse(t *testing.T) {
	const reqID = 7
	streamHandler := func(t *testing.T, ch *Channel) <-chan *leapmuxv1.InnerStreamMessage {
		got := make(chan *leapmuxv1.InnerStreamMessage, 1)
		stream := newStreamCallback(func(msg *leapmuxv1.InnerStreamMessage) { got <- msg }, failOnRejection(t), ch.ctx.Done())
		ch.streamCbs[reqID] = stream
		t.Cleanup(stream.stop)
		return got
	}

	t.Run("an error on a stream-only request reaches the stream handler", func(t *testing.T) {
		ch := newReassemblyTestChannel(t)
		got := streamHandler(t, ch)

		ch.routeResponse(reqID, channelwire.NewErrorResponseWithDetails(
			12, "unknown method",
			leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
			leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED,
		))

		select {
		case msg := <-got:
			require.NotNil(t, msg.GetError())
			assert.Equal(t, int32(12), msg.GetError().GetCode())
			assert.Equal(t, "unknown method", msg.GetError().GetMessage())
			assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, msg.GetError().GetDomain(),
				"the stream error frame must preserve the unary error's domain")
			assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED, msg.GetError().GetReason(),
				"the stream error frame must preserve the unary error's reason")
			assert.True(t, msg.GetEnd(), "the error frame ends the stream")
		case <-testutil.DeadlineContext(t).Done():
			t.Fatal("the stream handler never received the error")
		}
	})

	t.Run("a non-error response on a stream-only request is dropped", func(t *testing.T) {
		ch := newReassemblyTestChannel(t)
		got := streamHandler(t, ch)

		ch.routeResponse(reqID, channelwire.NewPayloadResponse([]byte("unreadable")))
		// The stream handler's queue is first in, first out, so a frame that the
		// response produced would arrive before this barrier.
		barrier := &leapmuxv1.InnerStreamMessage{Payload: []byte("barrier")}
		require.True(t, ch.deliverStream(reqID, barrier))

		select {
		case msg := <-got:
			assert.Same(t, barrier, msg, "the non-error response must not reach the stream handler")
		case <-testutil.DeadlineContext(t).Done():
			t.Fatal("the stream handler never received the barrier frame")
		}
	})

	t.Run("a request with a pending handler gets the response, not its stream", func(t *testing.T) {
		ch := newReassemblyTestChannel(t)
		streamed := streamHandler(t, ch)
		respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
		ch.pending[reqID] = respCh

		ch.routeResponse(reqID, channelwire.NewErrorResponse(5, "not found"))

		select {
		case resp := <-respCh:
			assert.Equal(t, int32(5), resp.GetError().GetCode())
		default:
			t.Fatal("the pending handler did not receive the response")
		}
		// The stream handler's queue is first in, first out, so a frame that the
		// response produced would arrive before this barrier.
		barrier := &leapmuxv1.InnerStreamMessage{Payload: []byte("barrier")}
		require.True(t, ch.deliverStream(reqID, barrier))
		select {
		case msg := <-streamed:
			assert.Same(t, barrier, msg, "a response that a pending handler took must not also reach the stream")
		case <-testutil.DeadlineContext(t).Done():
			t.Fatal("the stream handler never received the barrier frame")
		}
	})

	t.Run("a response for an unknown request is dropped", func(t *testing.T) {
		ch := newReassemblyTestChannel(t)
		assert.NotPanics(t, func() {
			ch.routeResponse(reqID, channelwire.NewErrorResponse(12, "unknown method"))
		})
		assert.False(t, ch.deliverStream(reqID, &leapmuxv1.InnerStreamMessage{}), "no stream handler exists")
	})
}

// An oversize chunked message must be errored ONCE and its remaining chunks
// dropped, not re-buffered from scratch.
//
// This is the stream-handler case: deliverTooLarge routes to the stream handler when
// the request has no pending handler (a tunnel Conn, which registers only a stream
// handler), and Conn.onStreamMessage only latches the error in its terminal field
// -- it never unregisters. So
// the id keeps a live handler, and simply DELETING the buffer on the violation let
// the very next MORE chunk allocate a fresh one and re-accumulate to the
// ceiling, over and over, for as long as the peer kept sending: allocate-and-discard
// cycles on the channel's sole receive goroutine, stalling every other RPC, stream
// and tunnel multiplexed on it.
func TestReassembleDropsChunksAfterOversizeInsteadOfReBuffering(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		channelID:      "ch-1",
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	const reqID = 7
	// A stream-only handler: the shape that never unregisters on error.
	errors := make(chan error, 8)
	stream := newStreamCallback(func(*leapmuxv1.InnerStreamMessage) {},
		func(err error) { errors <- err }, ch.ctx.Done())
	ch.streamCbs[reqID] = stream
	t.Cleanup(stream.stop)

	// Drive the message past the channel's reassembled ceiling.
	chunk := make([]byte, 1<<20) // 1 MiB
	more := leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
	for range (ch.maxReassembled / len(chunk)) + 1 {
		payload, complete := ch.reassemble(reqID, more, chunk)
		require.False(t, complete)
		require.Nil(t, payload)
	}

	select {
	case err := <-errors:
		assert.Contains(t, err.Error(), "too large")
	case <-time.After(2 * time.Second):
		t.Fatal("an oversize chunked message must error its request")
	}

	ch.mu.Lock()
	buf, present := ch.reassembly[reqID]
	ch.mu.Unlock()
	require.True(t, present, "the id must stay marked so later chunks are recognised")
	require.True(t, buf.Poisoned, "the buffer must be poisoned, not deleted")
	assert.Zero(t, buf.Total, "poisoning must release the accumulated parts")
	assert.Empty(t, buf.Parts)

	// The peer keeps sending. Every further chunk must be dropped without
	// re-accumulating, and must NOT error the request again.
	for range 32 {
		payload, complete := ch.reassemble(reqID, more, chunk)
		require.False(t, complete)
		require.Nil(t, payload)
	}

	ch.mu.Lock()
	buf = ch.reassembly[reqID]
	ch.mu.Unlock()
	assert.Zero(t, buf.Total,
		"chunks after the violation must be dropped, not re-buffered toward the ceiling again")
	assert.Empty(t, errors, "the request must be errored once, not once per re-accumulation cycle")

	// The message's final chunk clears the marker, so the id is not held forever.
	payload, complete := ch.reassemble(reqID, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, chunk)
	assert.False(t, complete, "a poisoned message never completes")
	assert.Nil(t, payload)
	ch.mu.Lock()
	_, stillPresent := ch.reassembly[reqID]
	ch.mu.Unlock()
	assert.False(t, stillPresent, "the final chunk must clear the poisoned marker")
}

// An out-of-spec flags value (a combined MORE|CLOSE, an unknown integer) is a
// protocol violation dropped whole -- NOT read as a final chunk, which would
// deliver a truncated assembly to proto.Unmarshal, and NOT buffered, which
// would leave phantom reassembly state for an id the peer never terminates.
func TestReassembleDropsOutOfSpecFlags(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		channelID:      "ch-flags",
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	const reqID = 9

	payload, complete := ch.reassemble(reqID, leapmuxv1.ChannelMessageFlags(3), []byte("garbage"))
	assert.False(t, complete, "an out-of-spec frame must not complete a message")
	assert.Nil(t, payload)
	ch.mu.Lock()
	assert.Empty(t, ch.reassembly, "a dropped out-of-spec frame must leave no reassembly state")
	ch.mu.Unlock()
}

// A first chunk whose correlation id has no handler is dropped either way. The
// next two tests pin the LEVEL of the log line. An id that this client allocated
// and then retired -- a CallRPC that timed out, a stream that CancelStream
// released -- still receives the worker's late reply or the data that was in
// flight, which is expected traffic and logs at debug. An id that this client
// never allocated is a protocol violation and keeps the warning.
func TestReassembleLogsLateChunkForRetiredIDAtDebug(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	ch := newReassemblyTestChannel(t)
	ch.mu.Lock()
	reqID := ch.allocateReqIDLocked()
	ch.pending[reqID] = make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.mu.Unlock()
	// The call timed out, so CallRPC's deferred UnregisterPending retired the id.
	ch.UnregisterPending(reqID)

	more := leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
	payload, complete := ch.reassemble(reqID, more, []byte("late"))

	assert.False(t, complete, "a chunk for a retired id must not complete a message")
	assert.Nil(t, payload)
	ch.mu.Lock()
	assert.Empty(t, ch.reassembly, "a chunk for a retired id must buffer nothing")
	ch.mu.Unlock()
	out := logs.String()
	assert.Contains(t, out, `level=DEBUG msg="tunnel channel dropped a late chunk for a retired correlation id"`)
	assert.NotContains(t, out, "level=WARN", "a late reply to a retired request is expected traffic")
}

func TestReassembleDropsFinalChunkAfterRequestRetires(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	ch := newReassemblyTestChannel(t)
	ch.mu.Lock()
	id := ch.allocateReqIDLocked()
	ch.pending[id] = make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.mu.Unlock()
	_, complete := ch.reassemble(id, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, []byte{0x12})
	require.False(t, complete)
	ch.UnregisterPending(id)
	payload, complete := ch.reassemble(id, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte{0xff})
	assert.False(t, complete, "a retired request must not send a fragment to the decoder")
	assert.Nil(t, payload)
	assert.Empty(t, ch.reassembly)
	assert.NotContains(t, logs.String(), "level=WARN")
	assert.Contains(t, logs.String(), "dropped a late chunk for a retired correlation id")
}

func TestReassembleAdmitsChunkedRekeyReplies(t *testing.T) {
	for _, tc := range []struct {
		name    string
		message *leapmuxv1.InnerMessage
	}{
		{name: "ack", message: &leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_RekeyAck{RekeyAck: &leapmuxv1.RekeyAck{DhPub: []byte{1, 2, 0xff}}}}},
		{name: "reject", message: &leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_RekeyReject{RekeyReject: &leapmuxv1.RekeyReject{RetryAfterMs: 123}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := newReassemblyTestChannel(t)
			ch.nextReqID = 2
			ch.rekey.rekeyReqID = 2
			ch.rekey.rekeyWaiters = []chan rekeyOutcome{make(chan rekeyOutcome, 1)}
			plaintext, err := proto.Marshal(tc.message)
			require.NoError(t, err)
			_, complete := ch.reassemble(2, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, nil)
			require.False(t, complete)
			require.Contains(t, ch.reassembly, uint64(2), "an empty first chunk still starts reassembly")
			assert.Empty(t, ch.reassembly[2].Parts)
			_, complete = ch.reassemble(2, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, plaintext)
			require.False(t, complete)
			payload, complete := ch.reassemble(2, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, nil)
			require.True(t, complete)
			assert.Equal(t, plaintext, payload)
			assert.Empty(t, ch.reassembly)
			payload, complete = ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, plaintext)
			assert.False(t, complete, "a previous rekey has no consumer")
			assert.Nil(t, payload)
		})
	}
}

func TestRecvLoopDropsRetiredFragmentsBeforeDecoding(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	ch, peer, peerWS, _ := pairedRekeyChannel(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	retired, err := ch.SendRPCNoWait(ctx, "Late", nil, RPCHandlers{Response: make(chan *leapmuxv1.InnerRpcResponse, 1)})
	require.NoError(t, err)
	ch.UnregisterPending(retired)
	responses := make(chan *leapmuxv1.InnerRpcResponse, 1)
	live, err := ch.SendRPCNoWait(ctx, "Live", nil, RPCHandlers{Response: responses})
	require.NoError(t, err)
	send := func(id uint64, flags leapmuxv1.ChannelMessageFlags, plaintext []byte) {
		frame, encryptErr := channelwire.SealChannelMessage(peer, ch.channelID, id, flags, plaintext)
		require.NoError(t, encryptErr)
		require.NoError(t, channelwire.WriteChannelMessage(ctx, peerWS, frame))
	}
	send(retired, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, []byte{0xff})
	send(retired, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte{0xff})
	plaintext, err := proto.Marshal(&leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_Response{Response: channelwire.NewPayloadResponse([]byte("live response"))}})
	require.NoError(t, err)
	send(live, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, plaintext)
	select {
	case response := <-responses:
		assert.Equal(t, []byte("live response"), response.GetPayload())
	case <-ctx.Done():
		t.Fatal("the live response did not arrive after the retired fragments")
	}
	assert.NotContains(t, logs.String(), "tunnel channel unmarshal error")
	assert.False(t, ch.Closed())
}

func TestReassembleClassifiesChunkWithNoHandlerByAllocation(t *testing.T) {
	const (
		retired        = `level=DEBUG msg="tunnel channel dropped a late chunk for a retired correlation id"`
		neverAllocated = `level=WARN msg="tunnel channel dropped a chunk for a correlation id that it never allocated"`
	)
	for _, tc := range []struct {
		name          string
		nextReqID     uint64
		correlationID uint64
		want          string
	}{
		{name: "the last allocated id", nextReqID: 4, correlationID: 4, want: retired},
		{name: "the first allocated id", nextReqID: 4, correlationID: 1, want: retired},
		{name: "the id after the last allocated one", nextReqID: 4, correlationID: 5, want: neverAllocated},
		{name: "id zero, which the allocator skips", nextReqID: 4, correlationID: 0, want: neverAllocated},
		{name: "any id before the first allocation", nextReqID: 0, correlationID: 1, want: neverAllocated},
		{name: "the largest id", nextReqID: 4, correlationID: ^uint64(0), want: neverAllocated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := testutil.CaptureDefaultLogger(t)
			ch := newReassemblyTestChannel(t)
			ch.nextReqID = tc.nextReqID

			for _, flags := range []leapmuxv1.ChannelMessageFlags{
				leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE,
				leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED,
			} {
				logs.Reset()
				payload, complete := ch.reassemble(tc.correlationID, flags, []byte("stray"))
				assert.False(t, complete)
				assert.Nil(t, payload)
				assert.Empty(t, ch.reassembly)
				out := logs.String()
				assert.Contains(t, out, tc.want)
				for _, other := range []string{retired, neverAllocated} {
					if other != tc.want {
						assert.NotContains(t, out, other)
					}
				}
			}
		})
	}
}

// The ordinary path must still work: chunks reassemble into the original message.
func TestReassembleJoinsChunks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	const reqID = 3
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.pending[reqID] = respCh

	more := leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
	payload, complete := ch.reassemble(reqID, more, []byte("hello "))
	require.False(t, complete)
	require.Nil(t, payload)

	payload, complete = ch.reassemble(reqID, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte("world"))
	require.True(t, complete, "the final chunk completes the message")
	assert.Equal(t, "hello world", string(payload))

	ch.mu.Lock()
	_, present := ch.reassembly[reqID]
	ch.mu.Unlock()
	assert.False(t, present, "a completed message must release its buffer")
}

// A non-chunked message passes straight through.
func TestReassemblePassesThroughUnchunked(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	ch.pending[1] = make(chan *leapmuxv1.InnerRpcResponse, 1)
	payload, complete := ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte("solo"))
	require.True(t, complete)
	assert.Equal(t, "solo", string(payload))
}

func TestReassemblePreservesEmptyChunkTransitions(t *testing.T) {
	for _, body := range []string{"", "payload"} {
		t.Run(body, func(t *testing.T) {
			ch := newReassemblyTestChannel(t)
			ch.pending[1] = make(chan *leapmuxv1.InnerRpcResponse, 1)
			for range 1024 {
				_, complete := ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, nil)
				require.False(t, complete)
			}
			require.Contains(t, ch.reassembly, uint64(1))
			assert.Empty(t, ch.reassembly[1].Parts)
			_, complete := ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, []byte(body))
			require.False(t, complete)
			payload, complete := ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, nil)
			require.True(t, complete)
			assert.Equal(t, body, string(payload))
			assert.Empty(t, ch.reassembly)

			ch.mu.Lock()
			ch.poisonReassemblyLocked(1)
			ch.mu.Unlock()
			_, complete = ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, nil)
			assert.False(t, complete)
			assert.Empty(t, ch.reassembly[1].Parts)
			_, complete = ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, nil)
			assert.False(t, complete)
			assert.Empty(t, ch.reassembly)
		})
	}
}

// newStreamErrorChannel builds a reassembly-only Channel plus a stream-only
// handler for correlationID -- the shape that latches its error WITHOUT
// unregistering, so every further chunk for the id keeps reaching reassemble.
// It returns the channel and the queue that the handler's rejections land in.
func newStreamErrorChannel(t *testing.T, correlationID uint64) (*Channel, chan error) {
	t.Helper()
	ch := newReassemblyTestChannel(t)
	ch.channelID = "ch-1"
	errs := make(chan error, 512)
	stream := newStreamCallback(func(*leapmuxv1.InnerStreamMessage) {},
		func(err error) { errs <- err }, ch.ctx.Done())
	ch.streamCbs[correlationID] = stream
	t.Cleanup(stream.stop)
	return ch, errs
}

// An id rejected for breaching the incomplete-chunked CAP must be tombstoned,
// exactly as an oversize one is: without an entry to recognise them, chunks
// 2..N of the rejected message each re-entered the cap branch and errored the
// request AGAIN (a stream handler latches its error without unregistering, so
// the chunks never stop arriving), storming the channel's sole receive goroutine
// and stalling every unrelated RPC ack on it -- including the tunnel
// send-window releases unrelated writes are parked on. The commit's own
// invariant is that an id whose message breached a limit is errored ONCE and its
// remaining chunks dropped.
func TestReassembleErrorsOverCapIDOnceAndDropsItsRemainingChunks(t *testing.T) {
	const overCapID = 99
	ch, errs := newStreamErrorChannel(t, overCapID)
	more := leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE

	// Fill the cap with live, in-flight chunked messages on other ids.
	for i := range uint64(contracts.DefaultMaxIncompleteChunked) {
		reqID := 1 + i
		ch.pending[reqID] = make(chan *leapmuxv1.InnerRpcResponse, 1)
		payload, complete := ch.reassemble(reqID, more, []byte("live"))
		require.False(t, complete)
		require.Nil(t, payload)
	}
	ch.mu.Lock()
	require.Equal(t, contracts.DefaultMaxIncompleteChunked, ch.liveReassemblyLocked(), "the cap is full of live buffers")
	ch.mu.Unlock()

	// A further id's first chunk breaches the cap and is errored.
	payload, complete := ch.reassemble(overCapID, more, []byte("first"))
	require.False(t, complete)
	require.Nil(t, payload)
	select {
	case err := <-errs:
		assert.Contains(t, err.Error(), "too many incomplete chunked messages")
	case <-time.After(2 * time.Second):
		t.Fatal("an over-cap chunked message must error its request")
	}

	ch.mu.Lock()
	buf, present := ch.reassembly[overCapID]
	ch.mu.Unlock()
	require.True(t, present, "the rejected id must be tombstoned so its later chunks are recognised")
	assert.True(t, buf.Poisoned)

	// The peer keeps sending. Every further chunk must be dropped silently.
	for range 200 {
		payload, complete := ch.reassemble(overCapID, more, []byte("more"))
		require.False(t, complete)
		require.Nil(t, payload)
	}
	ch.mu.Lock()
	buf = ch.reassembly[overCapID]
	ch.mu.Unlock()
	assert.Zero(t, buf.Total, "chunks after the violation must be dropped, not buffered")
	assert.Empty(t, buf.Parts)
	assert.Empty(t, errs, "the request must be errored ONCE, not once per chunk")

	// The message's final chunk reaps the tombstone, so the id is not held forever.
	payload, complete = ch.reassemble(overCapID, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte("last"))
	assert.False(t, complete, "a rejected message never completes")
	assert.Nil(t, payload)
	ch.mu.Lock()
	_, stillPresent := ch.reassembly[overCapID]
	ch.mu.Unlock()
	assert.False(t, stillPresent, "the final chunk must reap the tombstone")
}

// A tombstone holds no bytes and must therefore hold no cap slot. Charging it
// one would let four protocol violations permanently reject every subsequent
// chunked message on an otherwise healthy channel -- the exact denial of service
// the cap exists to prevent. Assert a legitimate new chunked message can start
// as soon as a LIVE one completes, even while tombstones linger.
func TestReassembleTombstoneDoesNotConsumeCapSlot(t *testing.T) {
	const overCapID = 99
	ch, errs := newStreamErrorChannel(t, overCapID)
	more := leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE

	for i := range uint64(contracts.DefaultMaxIncompleteChunked) {
		reqID := 1 + i
		ch.pending[reqID] = make(chan *leapmuxv1.InnerRpcResponse, 1)
		_, complete := ch.reassemble(reqID, more, []byte("live"))
		require.False(t, complete)
	}
	_, complete := ch.reassemble(overCapID, more, []byte("first"))
	require.False(t, complete)
	select {
	case err := <-errs:
		assert.Contains(t, err.Error(), "too many incomplete chunked messages")
	case <-time.After(2 * time.Second):
		t.Fatal("the over-cap id must be errored")
	}
	ch.mu.Lock()
	require.Contains(t, ch.reassembly, uint64(overCapID), "the tombstone is present")
	require.Equal(t, contracts.DefaultMaxIncompleteChunked, ch.liveReassemblyLocked(),
		"the tombstone must not be counted against the cap")
	ch.mu.Unlock()

	// One live message completes, freeing exactly one slot.
	payload, complete := ch.reassemble(1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte("done"))
	require.True(t, complete)
	assert.Equal(t, "livedone", string(payload))

	// A legitimate new chunked message must now be able to start, despite the
	// lingering tombstone.
	const freshID = 500
	ch.pending[freshID] = make(chan *leapmuxv1.InnerRpcResponse, 1)
	_, complete = ch.reassemble(freshID, more, []byte("fresh"))
	require.False(t, complete)
	ch.mu.Lock()
	fresh, started := ch.reassembly[freshID]
	ch.mu.Unlock()
	require.True(t, started, "a tombstone must not block a legitimate chunked message from starting")
	assert.False(t, fresh.Poisoned)
	assert.Equal(t, len("fresh"), fresh.Total, "the fresh message accumulates normally")
}

// unregisterRequest reaps a tombstone as it does a live buffer, and the derived
// live count must stay right either way: because liveReassemblyLocked counts
// non-tombstone entries rather than maintaining a running total, reaping a
// tombstone cannot mis-adjust a slot -- the whole class of counter drift the
// derive forecloses.
func TestUnregisterDroppingTombstoneKeepsCapAccountingStraight(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	ch.pending[7] = make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.pending[8] = make(chan *leapmuxv1.InnerRpcResponse, 1)

	ch.mu.Lock()
	ch.startReassemblyLocked(7)
	ch.startReassemblyLocked(8)
	ch.poisonReassemblyLocked(7) // 7 breached a limit: live -> tombstone
	require.Equal(t, 1, ch.liveReassemblyLocked(), "only 8 is still live")
	ch.mu.Unlock()

	ch.UnregisterPending(7) // reaps the tombstone

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.NotContains(t, ch.reassembly, uint64(7))
	assert.Equal(t, 1, ch.liveReassemblyLocked(),
		"reaping a tombstone must not decrement the live count it never incremented")
}

// poisonReassemblyLocked must be idempotent: a second poison of an already-
// poisoned entry leaves it a tombstone, and the derived live count excludes it
// regardless of how many times it was poisoned.
func TestPoisonReassemblyIsIdempotent(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.startReassemblyLocked(7)
	require.Equal(t, 1, ch.liveReassemblyLocked())
	ch.poisonReassemblyLocked(7)
	ch.poisonReassemblyLocked(7)
	assert.Zero(t, ch.liveReassemblyLocked(), "a tombstone is not counted, no matter how many times it was poisoned")
	assert.True(t, ch.reassembly[7].Poisoned)
}

func TestSendStreamRequestReusesStreamReqID(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	_, err := ch.SendRPCNoWait(context.Background(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("open"), RPCHandlers{
		Stream:         func(*leapmuxv1.InnerStreamMessage) {},
		StreamRejected: failOnRejection(t),
	})
	require.NoError(t, err)

	ch.mu.Lock()
	require.Len(t, ch.streamCbs, 1)
	var reqID uint64
	for id := range ch.streamCbs {
		reqID = id
	}
	ch.mu.Unlock()

	_ = ch.SendStreamRequest(context.Background(), reqID, []byte("update"))

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Len(t, ch.streamCbs, 1, "SendStreamRequest must not allocate a new handler")
	assert.NotContains(t, ch.pending, reqID, "SendStreamRequest must not register a unary pending handler")
}

func TestCancelStreamUnregistersHandler(t *testing.T) {
	ch := newReassemblyTestChannel(t)
	_, err := ch.SendRPCNoWait(context.Background(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("open"), RPCHandlers{
		Stream:         func(*leapmuxv1.InnerStreamMessage) {},
		StreamRejected: failOnRejection(t),
	})
	require.NoError(t, err)

	ch.mu.Lock()
	var reqID uint64
	for id := range ch.streamCbs {
		reqID = id
	}
	ch.mu.Unlock()

	_ = ch.CancelStream(context.Background(), reqID)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Empty(t, ch.streamCbs, "CancelStream must drop the stream handler")
}

// CallRPC returns an error that the worker answers in-band as a
// *channelwire.RPCError, so a caller keeps the worker's code.
func TestCallRPCReturnsTheWorkersErrorWithItsCode(t *testing.T) {
	ch, peer, peerWS, _ := pairedRekeyChannel(t)
	ctx := testutil.DeadlineContext(t)
	called := make(chan error, 1)
	go func() {
		_, err := ch.CallRPC(ctx, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, nil)
		called <- err
	}()

	correlationID, request := readPeerRequest(t, peer, peerWS)
	require.Equal(t, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request.GetMethod())
	writePeerMessage(t, peer, peerWS, correlationID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{Response: channelwire.NewErrorResponse(5, "agent not found")},
	})

	select {
	case err := <-called:
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(5), rpcErr.Code)
		assert.Equal(t, "agent not found", rpcErr.Message)
		assert.EqualError(t, err, "rpc error (code 5): agent not found")
	case <-ctx.Done():
		t.Fatal("CallRPC never returned the worker's error")
	}
}

// CallRequest sends the request as the caller built it, so a Worker that
// relays a call states its source on the wire, and the answer arrives as
// CallRPC's does.
func TestCallRequestSendsTheWholeRequest(t *testing.T) {
	ch, peer, peerWS, _ := pairedRekeyChannel(t)
	ctx := testutil.DeadlineContext(t)
	want := &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure,
		Payload: []byte("payload"),
		Source:  &leapmuxv1.CallSource{TabId: "agent-on-A", Agents: []*leapmuxv1.CallingAgent{{AgentId: "agent-on-A", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}},
	}
	called := make(chan *leapmuxv1.InnerRpcResponse, 1)
	go func() {
		resp, err := ch.CallRequest(ctx, want)
		assert.NoError(t, err)
		called <- resp
	}()

	correlationID, request := readPeerRequest(t, peer, peerWS)
	assert.True(t, proto.Equal(want, request), "request: %v", request)
	writePeerMessage(t, peer, peerWS, correlationID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{Response: channelwire.NewPayloadResponse([]byte("ok"))},
	})

	select {
	case resp := <-called:
		assert.Equal(t, []byte("ok"), resp.GetPayload())
	case <-ctx.Done():
		t.Fatal("CallRequest never returned")
	}
}

// failOnRejection is the StreamRejected handler of a test stream that no frame
// is rejected for. A rejection fails the test.
func failOnRejection(t *testing.T) func(error) {
	return func(err error) {
		t.Errorf("unexpected stream rejection: %v", err)
	}
}

func TestRecvLoopClosesOnAChangedEnvelope(t *testing.T) {
	ch, peer, peerWS, _ := pairedRekeyChannel(t)
	ctx, cancel := context.WithTimeout(context.Background(), eventWaitLimit)
	defer cancel()
	callResult := make(chan error, 1)
	go func() {
		_, err := ch.CallRPC(ctx, "Test", nil)
		callResult <- err
	}()
	requestFrame, err := channelwire.ReadChannelMessage(ctx, peerWS)
	require.NoError(t, err)
	correlationID, _, err := channelwire.OpenChannelMessage(peer, requestFrame)
	require.NoError(t, err)
	plaintext, err := proto.Marshal(&leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_Response{
		Response: channelwire.NewPayloadResponse([]byte("response")),
	}})
	require.NoError(t, err)
	responseFrame, err := channelwire.SealChannelMessage(peer, ch.channelID, correlationID, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, plaintext)
	require.NoError(t, err)
	responseFrame.Flags = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST
	require.NoError(t, channelwire.WriteChannelMessage(context.Background(), peerWS, responseFrame))
	select {
	case err := <-callResult:
		require.Error(t, err, "the pending call must receive the channel error, not the response")
	case <-ctx.Done():
		t.Fatal("the changed envelope did not close the pending call")
	}
	assert.True(t, ch.Closed())
}

func TestCallRequest_PreservesExplicitDeadlineAndAppliesFallbackWithoutDeadline(t *testing.T) {
	t.Run("default fallback timeout is 30s", func(t *testing.T) {
		assert.Equal(t, 30*time.Second, defaultCallRPCTimeout)
	})

	t.Run("preserves explicit caller deadline longer than fallback timeout", func(t *testing.T) {
		ch, peer, peerWS, _ := pairedRekeyChannel(t)
		mockClock := testutil.NewQuartzMock(t)
		ch.callClock = mockClock

		callCtx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		type outcome struct {
			resp *leapmuxv1.InnerRpcResponse
			err  error
		}
		done := make(chan outcome, 1)
		go func() {
			resp, err := ch.CallRequest(callCtx, &leapmuxv1.InnerRpcRequest{Method: "TestSlow"})
			done <- outcome{resp: resp, err: err}
		}()

		correlationID, _ := readPeerRequest(t, peer, peerWS)
		// Because callCtx already carries an explicit deadline, CallRequest must
		// not arm the 30s fallback timer at all; advancing the mock clock past
		// defaultCallRPCTimeout must leave the call waiting for the peer reply.
		_, armed := mockClock.Peek()
		assert.False(t, armed, "CallRequest must not arm fallback timer when caller context has a deadline")
		mockClock.Advance(defaultCallRPCTimeout * 2).MustWait(testutil.DeadlineContext(t))
		select {
		case got := <-done:
			t.Fatalf("CallRequest returned before explicit deadline: resp=%v err=%v", got.resp, got.err)
		default:
		}

		writePeerMessage(t, peer, peerWS, correlationID, &leapmuxv1.InnerMessage{
			Kind: &leapmuxv1.InnerMessage_Response{Response: channelwire.NewPayloadResponse([]byte("late-ok"))},
		})

		select {
		case got := <-done:
			require.NoError(t, got.err)
			assert.Equal(t, []byte("late-ok"), got.resp.GetPayload())
		case <-callCtx.Done():
			t.Fatal("CallRequest did not return after response arrived")
		}
	})

	t.Run("applies fallback timeout when caller context has no deadline", func(t *testing.T) {
		ch, peer, peerWS, _ := pairedRekeyChannel(t)
		mockClock := testutil.NewQuartzMock(t)
		ch.callClock = mockClock
		newTimer, stopTimer := testutil.NewTimerTraps(t, mockClock, callRequestTimeoutTag)
		dctx := testutil.DeadlineContext(t)

		errCh := make(chan error, 1)
		go func() {
			_, err := ch.CallRequest(context.Background(), &leapmuxv1.InnerRpcRequest{Method: "TestNoDeadline"})
			errCh <- err
		}()

		// Consume request and wait deterministically for CallRequest to arm its
		// 30s fallback timer before advancing the mock clock.
		_, _ = readPeerRequest(t, peer, peerWS)
		delay := testutil.WaitForTimer(t, dctx, newTimer)
		assert.Equal(t, defaultCallRPCTimeout, delay)

		testutil.AdvanceAndAwaitStop(t, dctx, mockClock, defaultCallRPCTimeout, stopTimer)

		select {
		case err := <-errCh:
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Contains(t, err.Error(), "rpc timeout")
		case <-dctx.Done():
			t.Fatal("CallRequest with no deadline did not time out via fallback")
		}
	})
}

func TestExecuteProcessInputSurvivesRPCFallbackWhileOutputContinues(t *testing.T) {
	ch, peer, peerWS, _ := pairedRekeyChannel(t)
	clock := testutil.NewQuartzMock(t)
	ch.callClock = clock
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const method = leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure

	input, err := proto.Marshal(&leapmuxv1.ExecuteProcessRequest{Id: "session", Input: []byte("bytes")})
	require.NoError(t, err)
	inputDone := make(chan error, 1)
	go func() {
		_, err := ch.CallRPC(ctx, method, input)
		inputDone <- err
	}()
	inputID, _ := readPeerRequest(t, peer, peerWS)
	output, err := proto.Marshal(&leapmuxv1.ExecuteProcessRequest{Id: "session"})
	require.NoError(t, err)
	ack := &leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_Response{
		Response: channelwire.NewPayloadResponse(nil),
	}}
	deadline := testutil.DeadlineContext(t)
	for range 5 {
		outputDone := make(chan error, 1)
		go func() {
			_, err := ch.CallRPC(ctx, method, output)
			outputDone <- err
		}()
		outputID, _ := readPeerRequest(t, peer, peerWS)
		clock.Advance(10 * time.Second).MustWait(deadline)
		writePeerMessage(t, peer, peerWS, outputID, ack)
		select {
		case err := <-outputDone:
			require.NoError(t, err)
		case <-deadline.Done():
			t.Fatal("output read did not finish")
		}
	}
	writePeerMessage(t, peer, peerWS, inputID, ack)
	select {
	case err := <-inputDone:
		require.NoError(t, err, "process stdin must still accept its acknowledgement after output reads across 50 seconds")
	case <-deadline.Done():
		t.Fatal("input write did not finish")
	}
}
